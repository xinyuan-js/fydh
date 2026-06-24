package room

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"sort"
	"strings"

	"fydh/internal/game"
	"fydh/internal/protocol"
	"fydh/internal/session"
)

var (
	ErrFull              = errors.New("房间人数已满")
	ErrPlaying           = errors.New("房间已经开始游戏")
	ErrNotMember         = errors.New("玩家不在该房间")
	ErrNotOwner          = errors.New("只有房主可以开始游戏")
	ErrNotEnough         = errors.New("至少需要两名玩家")
	ErrPlayersNotReady   = errors.New("仍有玩家未准备")
	ErrRoomClosed        = errors.New("房间已关闭")
	ErrBattleNotStarted  = errors.New("对局尚未开始")
	ErrBattleNotFinished = errors.New("当前对局尚未结束")
)

type State string

const (
	StateWaiting  State = "waiting"
	StatePlaying  State = "playing"
	StateFinished State = "finished"
	StateClosed   State = "closed"
)

type PlayerView struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Ready bool   `json:"ready"`
	Owner bool   `json:"owner"`
}

// Snapshot 是房间的完整权威状态；Battle 仅在对局创建后存在。
type Snapshot struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	State      State          `json:"state"`
	OwnerID    string         `json:"owner_id"`
	MaxPlayers int            `json:"max_players"`
	Players    []PlayerView   `json:"players"`
	Battle     *game.Snapshot `json:"battle,omitempty"`
	Local      bool           `json:"local"`
}

// Summary 是大厅列表使用的轻量房间摘要，不包含玩家和地形详情。
type Summary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	State       State  `json:"state"`
	PlayerCount int    `json:"player_count"`
	MaxPlayers  int    `json:"max_players"`
	Joinable    bool   `json:"joinable"`
	Local       bool   `json:"-"`
}

type commandKind uint8

const (
	commandSnapshot commandKind = iota
	commandJoin
	commandLeave
	commandReady
	commandStart
	commandLocalStart
	commandRestart
	commandFire
	commandMove
	commandCheat
)

type command struct {
	kind      commandKind
	client    *session.Client
	ready     bool
	fire      game.FireInput
	direction int
	code      string
	reply     chan result
}

type result struct {
	snapshot Snapshot
	shot     game.ShotResult
	movement game.MovementResult
	err      error
}

// Room 是 actor 风格的房间句柄。所有可变状态只在 run goroutine 内访问，
// 外部调用通过 commands 队列串行化，因此游戏引擎不需要额外加锁。
type Room struct {
	id         string
	name       string
	maxPlayers int
	commands   chan command
	done       chan struct{}
	onChange   func(Summary)
	send       func(*session.Client, protocol.Message)
}

type roomState struct {
	state   State
	ownerID string
	players map[string]*session.Client
	ready   map[string]bool
	battle  *game.Engine
	local   bool
}

func newRoom(id, name string, maxPlayers int, owner *session.Client, onChange func(Summary)) *Room {
	r := &Room{
		id:         id,
		name:       strings.TrimSpace(name),
		maxPlayers: maxPlayers,
		commands:   make(chan command, 64),
		done:       make(chan struct{}),
		onChange:   onChange,
		send: func(client *session.Client, message protocol.Message) {
			client.Send(message)
		},
	}
	if r.name == "" {
		r.name = owner.Name() + "的房间"
	}
	go r.run(owner)
	return r
}

func (r *Room) ID() string { return r.id }

// Join 将玩家加入等待中的房间。
func (r *Room) Join(client *session.Client) (Snapshot, error) {
	return r.call(command{kind: commandJoin, client: client})
}

func (r *Room) Leave(client *session.Client) (Snapshot, error) {
	return r.call(command{kind: commandLeave, client: client})
}

func (r *Room) SetReady(client *session.Client, ready bool) (Snapshot, error) {
	return r.call(command{kind: commandReady, client: client, ready: ready})
}

func (r *Room) Start(client *session.Client) (Snapshot, error) {
	return r.call(command{kind: commandStart, client: client})
}

// StartLocal 使用一个网络会话创建由同一客户端轮流控制的 1P/2P 对局。
func (r *Room) StartLocal(client *session.Client) (Snapshot, error) {
	return r.call(command{kind: commandLocalStart, client: client})
}

// Restart 由房主在结算后直接使用当前成员创建一场新对局。
func (r *Room) Restart(client *session.Client) (Snapshot, error) {
	return r.call(command{kind: commandRestart, client: client})
}

// Fire 将发射意图投递到房间事件循环，返回服务端权威结算结果。
func (r *Room) Fire(client *session.Client, input game.FireInput) (game.ShotResult, error) {
	value := r.callResult(command{kind: commandFire, client: client, fire: input})
	return value.shot, value.err
}

func (r *Room) Move(client *session.Client, direction int) (game.MovementResult, error) {
	value := r.callResult(command{kind: commandMove, client: client, direction: direction})
	return value.movement, value.err
}

func (r *Room) ActivateMystery(client *session.Client, code string) error {
	return r.callResult(command{kind: commandCheat, client: client, code: code}).err
}

func (r *Room) Snapshot() (Snapshot, error) {
	return r.call(command{kind: commandSnapshot})
}

func (r *Room) Summary() (Summary, bool) {
	snapshot, err := r.Snapshot()
	if err != nil {
		return Summary{}, false
	}
	return summaryFromSnapshot(snapshot), true
}

func (r *Room) call(cmd command) (Snapshot, error) {
	value := r.callResult(cmd)
	return value.snapshot, value.err
}

func (r *Room) callResult(cmd command) result {
	cmd.reply = make(chan result, 1)
	select {
	case <-r.done:
		return result{err: ErrRoomClosed}
	case r.commands <- cmd:
	}
	select {
	case <-r.done:
		select {
		case value := <-cmd.reply:
			return value
		default:
			return result{err: ErrRoomClosed}
		}
	case value := <-cmd.reply:
		return value
	}
}

func (r *Room) run(owner *session.Client) {
	defer close(r.done)
	state := roomState{
		state:   StateWaiting,
		ownerID: owner.ID,
		players: map[string]*session.Client{owner.ID: owner},
		ready:   map[string]bool{owner.ID: false},
	}
	owner.SetRoomID(r.id)

	for cmd := range r.commands {
		var err error
		var shot game.ShotResult
		var movement game.MovementResult
		roomChanged := false
		lobbyChanged := false
		battleChanged := false
		playerMoved := false
		gameStarted := false
		switch cmd.kind {
		case commandJoin:
			err = r.join(&state, cmd.client)
			roomChanged = err == nil
		case commandLeave:
			err = r.leave(&state, cmd.client)
			roomChanged = err == nil
		case commandReady:
			err = r.ready(&state, cmd.client, cmd.ready)
			roomChanged = err == nil
		case commandStart:
			err = r.start(&state, cmd.client)
			// 房间事件循环直接向成员广播，避免通过全局连接表二次查找。
			lobbyChanged = err == nil
			gameStarted = err == nil
		case commandLocalStart:
			err = r.startLocal(&state, cmd.client)
			lobbyChanged = err == nil
			gameStarted = err == nil
		case commandRestart:
			err = r.restart(&state, cmd.client)
			lobbyChanged = err == nil
			gameStarted = err == nil
		case commandFire:
			if state.battle == nil {
				err = ErrBattleNotStarted
			} else {
				shot, err = state.battle.Fire(r.controlledPlayerID(state, cmd.client), cmd.fire)
				battleChanged = err == nil
				if shot.GameOver {
					state.state = StateFinished
					// ShotResult already contains the final battle state. Do not send a
					// finished room snapshot before the client has played the projectile.
					lobbyChanged = true
				}
			}
		case commandMove:
			if state.battle == nil {
				err = ErrBattleNotStarted
			} else {
				movement, err = state.battle.Move(r.controlledPlayerID(state, cmd.client), cmd.direction)
				playerMoved = err == nil
			}
		case commandCheat:
			if state.battle == nil {
				err = ErrBattleNotStarted
			} else {
				err = state.battle.ActivateMystery(r.controlledPlayerID(state, cmd.client), cmd.code)
			}
		}

		snapshot := r.snapshot(state)
		if roomChanged {
			r.broadcastState(state, snapshot)
		}
		if battleChanged {
			r.broadcastShot(state, shot)
		}
		if playerMoved {
			r.broadcastMovement(state, movement)
		}
		if gameStarted {
			r.broadcastGameStarted(state, snapshot)
		}
		if roomChanged || lobbyChanged {
			r.changed(snapshot)
		}
		// 先完成状态广播和大厅摘要更新，再响应调用方，保证后续请求看到最新状态。
		cmd.reply <- result{snapshot: snapshot, shot: shot, movement: movement, err: err}
		if state.state == StateClosed {
			return
		}
	}
}

func (r *Room) join(state *roomState, client *session.Client) error {
	if state.state != StateWaiting {
		return ErrPlaying
	}
	if _, exists := state.players[client.ID]; exists {
		return nil
	}
	if len(state.players) >= r.maxPlayers {
		return ErrFull
	}
	state.players[client.ID] = client
	state.ready[client.ID] = false
	client.SetRoomID(r.id)
	return nil
}

func (r *Room) leave(state *roomState, client *session.Client) error {
	if _, exists := state.players[client.ID]; !exists {
		return ErrNotMember
	}
	delete(state.players, client.ID)
	delete(state.ready, client.ID)
	if state.battle != nil && state.battle.Forfeit(client.ID) {
		if state.battle.Snapshot().State == game.BattleFinished {
			state.state = StateFinished
		}
	}
	client.SetRoomID("")
	if len(state.players) == 0 {
		state.state = StateClosed
		return nil
	}
	if state.ownerID == client.ID {
		state.ownerID = firstPlayerID(state.players)
	}
	return nil
}

func (r *Room) ready(state *roomState, client *session.Client, ready bool) error {
	if state.state != StateWaiting {
		return ErrPlaying
	}
	if _, exists := state.players[client.ID]; !exists {
		return ErrNotMember
	}
	state.ready[client.ID] = ready
	return nil
}

func (r *Room) start(state *roomState, client *session.Client) error {
	if state.state != StateWaiting {
		return ErrPlaying
	}
	if state.ownerID != client.ID {
		return ErrNotOwner
	}
	if len(state.players) < 2 {
		return ErrNotEnough
	}
	for id := range state.players {
		if !state.ready[id] {
			return ErrPlayersNotReady
		}
	}
	return r.createBattle(state)
}

func (r *Room) restart(state *roomState, client *session.Client) error {
	if state.state != StateFinished {
		return ErrBattleNotFinished
	}
	if state.ownerID != client.ID {
		return ErrNotOwner
	}
	if (!state.local && len(state.players) < 2) || (state.local && len(state.players) != 1) {
		return ErrNotEnough
	}
	return r.createBattle(state)
}

func (r *Room) createBattle(state *roomState) error {
	participants := make([]game.Participant, 0, len(state.players))
	if state.local {
		owner := state.players[state.ownerID]
		participants = append(participants,
			game.Participant{ID: owner.ID + ":1p", Name: owner.Name() + " 1P"},
			game.Participant{ID: owner.ID + ":2p", Name: owner.Name() + " 2P"},
		)
	} else {
		for _, player := range state.players {
			participants = append(participants, game.Participant{ID: player.ID, Name: player.Name()})
		}
	}
	battle, err := game.NewEngine(randomSeed(), participants)
	if err != nil {
		return err
	}
	state.battle = battle
	state.state = StatePlaying
	return nil
}

func (r *Room) snapshot(state roomState) Snapshot {
	players := make([]PlayerView, 0, len(state.players))
	for id, client := range state.players {
		players = append(players, PlayerView{
			ID: id, Name: client.Name(), Ready: state.ready[id], Owner: id == state.ownerID,
		})
	}
	sort.Slice(players, func(i, j int) bool { return players[i].ID < players[j].ID })
	snapshot := Snapshot{
		ID: r.id, Name: r.name, State: state.state, OwnerID: state.ownerID,
		MaxPlayers: r.maxPlayers, Players: players, Local: state.local,
	}
	if state.battle != nil {
		battle := state.battle.Snapshot()
		snapshot.Battle = &battle
	}
	return snapshot
}

func (r *Room) startLocal(state *roomState, client *session.Client) error {
	if state.state != StateWaiting {
		return ErrPlaying
	}
	if state.ownerID != client.ID || len(state.players) != 1 {
		return ErrNotOwner
	}
	state.local = true
	return r.createBattle(state)
}

func (r *Room) controlledPlayerID(state roomState, client *session.Client) string {
	if state.local && client.ID == state.ownerID && state.battle != nil {
		return state.battle.CurrentTurn()
	}
	return client.ID
}

func (r *Room) broadcastState(state roomState, snapshot Snapshot) {
	message := protocol.NewMessage(protocol.TypeRoomSnapshot, "", snapshot)
	for _, client := range state.players {
		r.send(client, message)
	}
}

func (r *Room) broadcastShot(state roomState, shot game.ShotResult) {
	message := protocol.NewMessage(protocol.TypeGameShotResolved, "", shot)
	for _, client := range state.players {
		r.send(client, message)
	}
}

func (r *Room) broadcastMovement(state roomState, movement game.MovementResult) {
	message := protocol.NewMessage(protocol.TypeGamePlayerMoved, "", movement)
	for _, client := range state.players {
		r.send(client, message)
	}
}

func (r *Room) broadcastGameStarted(state roomState, snapshot Snapshot) {
	message := protocol.NewMessage(protocol.TypeGameStarted, "", map[string]any{"room": snapshot})
	for _, client := range state.players {
		r.send(client, message)
	}
}

func (r *Room) changed(snapshot Snapshot) {
	if r.onChange != nil {
		r.onChange(summaryFromSnapshot(snapshot))
	}
}

func summaryFromSnapshot(snapshot Snapshot) Summary {
	return Summary{
		ID:          snapshot.ID,
		Name:        snapshot.Name,
		State:       snapshot.State,
		PlayerCount: len(snapshot.Players),
		MaxPlayers:  snapshot.MaxPlayers,
		Joinable:    snapshot.State == StateWaiting && len(snapshot.Players) < snapshot.MaxPlayers,
		Local:       snapshot.Local,
	}
}

func randomSeed() int64 {
	var value [8]byte
	if _, err := rand.Read(value[:]); err != nil {
		panic(err)
	}
	return int64(binary.LittleEndian.Uint64(value[:]))
}

func firstPlayerID(players map[string]*session.Client) string {
	ids := make([]string, 0, len(players))
	for id := range players {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}
