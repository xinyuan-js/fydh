package game

import (
	"errors"
	"math"
	"math/rand"
	"sort"
	"time"
)

const (
	// 以下参数是服务端权威规则。客户端只用于表现，不得自行修改判定值。
	InitialHP              = 100
	MinFireAngle           = 5.0
	MaxFireAngle           = 85.0
	MinFirePower           = 1.0
	MaxFirePower           = 100.0
	Gravity                = 260.0
	PowerScale             = 4.8
	ProjectileRadius       = 5.0
	ExplosionRadius        = 72.0
	CraterRadius           = 58.0
	MaxDamage              = 60
	MysteryExplosionRadius = 118.0
	MysteryCraterRadius    = 86.0
	MysteryMaxDamage       = 100
	TurnDuration           = 30 * time.Second
	TurnMovePoints         = 120
	MoveStep               = 8.0
	MapMargin              = 35.0
	MaxMoveHeightGap       = 13.0

	simulationStep       = 1.0 / 90.0
	maxSimulationSteps   = 1080
	trajectorySampleRate = 3
	selfHitGraceSteps    = 25
	worldEscapeMargin    = 80.0
)

var (
	ErrBattleFinished   = errors.New("对局已经结束")
	ErrNotYourTurn      = errors.New("当前不是你的回合")
	ErrPlayerDead       = errors.New("玩家已经阵亡")
	ErrInvalidShot      = errors.New("发射角度、力度或方向不合法")
	ErrInvalidMove      = errors.New("移动方向不合法")
	ErrNoMovePoints     = errors.New("本回合移动力已经用完")
	ErrTerrainTooSteep  = errors.New("前方地形坡度过大")
	ErrInvalidCheat     = errors.New("神秘代码无效")
	ErrCheatAlreadyUsed = errors.New("本局已经使用过神秘外挂")
)

type BattleState string

const (
	BattleRunning  BattleState = "running"
	BattleFinished BattleState = "finished"
)

// Participant 是创建对局所需的最小玩家信息，避免游戏包依赖网络会话。
type Participant struct {
	ID   string
	Name string
}

// PlayerState 是可以安全发送给客户端的权威玩家状态。
type PlayerState struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	HP         int     `json:"hp"`
	Alive      bool    `json:"alive"`
	Direction  int     `json:"direction"`
	MovePoints int     `json:"move_points"`
}

// Snapshot 是加入或重连时使用的完整战斗快照。
type Snapshot struct {
	State        BattleState   `json:"state"`
	Terrain      Terrain       `json:"terrain"`
	Players      []PlayerState `json:"players"`
	CurrentTurn  string        `json:"current_turn"`
	TurnDeadline time.Time     `json:"turn_deadline"`
	Round        int           `json:"round"`
	WinnerID     string        `json:"winner_id,omitempty"`
}

// FireInput 表示客户端的发射意图，所有字段仍会在服务端校验。
type FireInput struct {
	Angle     float64 `json:"angle"`
	Power     float64 `json:"power"`
	Direction int     `json:"direction"`
}

type Damage struct {
	PlayerID  string `json:"player_id"`
	Amount    int    `json:"amount"`
	Remaining int    `json:"remaining"`
	Killed    bool   `json:"killed"`
}

type MovementResult struct {
	Player PlayerState `json:"player"`
}

// ShotResult 包含客户端重放一次发射所需的完整权威结果。
type ShotResult struct {
	ShooterID       string        `json:"shooter_id"`
	Trajectory      []Point       `json:"trajectory"`
	Explosion       *Point        `json:"explosion,omitempty"`
	ExplosionRadius float64       `json:"explosion_radius"`
	Damages         []Damage      `json:"damages"`
	Terrain         Terrain       `json:"terrain"`
	Players         []PlayerState `json:"players"`
	NextTurn        string        `json:"next_turn,omitempty"`
	TurnDeadline    time.Time     `json:"turn_deadline,omitempty"`
	Round           int           `json:"round"`
	GameOver        bool          `json:"game_over"`
	WinnerID        string        `json:"winner_id,omitempty"`
	OutOfBounds     bool          `json:"out_of_bounds"`
	Mystery         bool          `json:"mystery"`
}

// Engine 只由所属房间的事件循环访问，本身不再加锁。
type Engine struct {
	state        BattleState
	terrain      Terrain
	players      map[string]*PlayerState
	turnOrder    []string
	currentIndex int
	turnDeadline time.Time
	round        int
	winnerID     string
	mysteryArmed map[string]bool
	mysteryUsed  map[string]bool
}

// NewEngine 使用固定种子创建可复现的地形、出生点和行动顺序。
func NewEngine(seed int64, participants []Participant) (*Engine, error) {
	if len(participants) < 2 || len(participants) > 8 {
		return nil, errors.New("对局玩家数量必须在 2～8 之间")
	}
	ordered := append([]Participant(nil), participants...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ID < ordered[j].ID })
	rng := rand.New(rand.NewSource(seed))
	rng.Shuffle(len(ordered), func(i, j int) { ordered[i], ordered[j] = ordered[j], ordered[i] })

	terrain := GenerateTerrain(seed, "")
	spawns, err := GenerateSpawns(&terrain, len(ordered), seed)
	if err != nil {
		return nil, err
	}
	players := make(map[string]*PlayerState, len(ordered))
	turnOrder := make([]string, 0, len(ordered))
	for i, participant := range ordered {
		direction := 1
		if spawns[i].X > float64(terrain.Width)/2 {
			direction = -1
		}
		players[participant.ID] = &PlayerState{
			ID: participant.ID, Name: participant.Name,
			X: spawns[i].X, Y: spawns[i].Y, HP: InitialHP, Alive: true,
			Direction: direction, MovePoints: TurnMovePoints,
		}
		turnOrder = append(turnOrder, participant.ID)
	}

	return &Engine{
		state: BattleRunning, terrain: terrain, players: players, turnOrder: turnOrder,
		turnDeadline: time.Now().Add(TurnDuration), round: 1,
		mysteryArmed: make(map[string]bool), mysteryUsed: make(map[string]bool),
	}, nil
}

// ActivateMystery 使用隐藏代码为当前玩家装载一发神秘弹，每局仅能成功一次。
func (e *Engine) ActivateMystery(playerID, code string) error {
	if code != "aabb" {
		return ErrInvalidCheat
	}
	if _, err := e.activePlayer(playerID); err != nil {
		return err
	}
	if e.mysteryUsed[playerID] {
		return ErrCheatAlreadyUsed
	}
	e.mysteryUsed[playerID] = true
	e.mysteryArmed[playerID] = true
	return nil
}

// Move 在当前地形上移动一步，并校验回合、移动力、边界和坡度。
func (e *Engine) Move(playerID string, direction int) (MovementResult, error) {
	player, err := e.activePlayer(playerID)
	if err != nil {
		return MovementResult{}, err
	}
	if direction != -1 && direction != 1 {
		return MovementResult{}, ErrInvalidMove
	}
	if player.MovePoints < int(MoveStep) {
		return MovementResult{}, ErrNoMovePoints
	}
	newX := player.X + float64(direction)*MoveStep
	if newX < MapMargin || newX > float64(e.terrain.Width)-MapMargin {
		return MovementResult{}, ErrInvalidMove
	}
	oldSurface := e.terrain.SurfaceAt(player.X)
	newSurface := e.terrain.SurfaceAt(newX)
	if math.Abs(newSurface-oldSurface) > MaxMoveHeightGap {
		return MovementResult{}, ErrTerrainTooSteep
	}
	player.X = newX
	player.Y = newSurface - PlayerRadius
	player.Direction = direction
	player.MovePoints -= int(MoveStep)
	return MovementResult{Player: *player}, nil
}

// Snapshot 返回深拷贝，调用方无法修改引擎内部高度图。
func (e *Engine) Snapshot() Snapshot {
	return Snapshot{
		State: e.state, Terrain: cloneTerrain(e.terrain), Players: e.playerViews(),
		CurrentTurn: e.currentPlayerID(), TurnDeadline: e.turnDeadline,
		Round: e.round, WinnerID: e.winnerID,
	}
}

// CurrentTurn 返回当前行动角色 ID，供房间在本地双人模式中路由控制权。
func (e *Engine) CurrentTurn() string {
	return e.currentPlayerID()
}

// Fire 校验当前行动者并一次性完成弹道、碰撞、伤害、地形破坏和回合推进。
func (e *Engine) Fire(playerID string, input FireInput) (ShotResult, error) {
	player, err := e.activePlayer(playerID)
	if err != nil {
		return ShotResult{}, err
	}
	if input.Angle < MinFireAngle || input.Angle > MaxFireAngle || input.Power < MinFirePower || input.Power > MaxFirePower || (input.Direction != -1 && input.Direction != 1) {
		return ShotResult{}, ErrInvalidShot
	}
	player.Direction = input.Direction
	mystery := e.mysteryArmed[playerID]
	delete(e.mysteryArmed, playerID)
	explosionRadius := ExplosionRadius
	craterRadius := CraterRadius
	maxDamage := MaxDamage
	if mystery {
		explosionRadius = MysteryExplosionRadius
		craterRadius = MysteryCraterRadius
		maxDamage = MysteryMaxDamage
	}

	trajectory, impact, outOfBounds := e.simulate(*player, input)
	damages := make([]Damage, 0)
	if impact != nil {
		for _, target := range e.players {
			if !target.Alive {
				continue
			}
			distance := math.Hypot(target.X-impact.X, target.Y-impact.Y)
			if distance >= explosionRadius {
				continue
			}
			amount := int(math.Round(float64(maxDamage) * (1 - distance/explosionRadius)))
			amount = max(1, min(amount, target.HP))
			target.HP -= amount
			if target.HP == 0 {
				target.Alive = false
			}
			damages = append(damages, Damage{
				PlayerID: target.ID, Amount: amount, Remaining: target.HP, Killed: !target.Alive,
			})
		}
		e.terrain.Crater(*impact, craterRadius)
		e.settlePlayers()
	}

	e.advanceTurn()
	return ShotResult{
		ShooterID: playerID, Trajectory: trajectory, Explosion: impact,
		ExplosionRadius: explosionRadius, Damages: damages, Terrain: cloneTerrain(e.terrain),
		Players: e.playerViews(), NextTurn: e.currentPlayerID(), TurnDeadline: e.turnDeadline,
		Round: e.round, GameOver: e.state == BattleFinished,
		WinnerID: e.winnerID, OutOfBounds: outOfBounds, Mystery: mystery,
	}, nil
}

// Forfeit 将退出对局的玩家判负；若退出者正行动，则立即推进回合。
func (e *Engine) Forfeit(playerID string) bool {
	player := e.players[playerID]
	if player == nil || !player.Alive || e.state != BattleRunning {
		return false
	}
	wasCurrent := e.currentPlayerID() == playerID
	player.HP = 0
	player.Alive = false
	if wasCurrent {
		e.advanceTurn()
	} else {
		e.finishIfDecided()
	}
	return true
}

func (e *Engine) simulate(shooter PlayerState, input FireInput) ([]Point, *Point, bool) {
	radians := input.Angle * math.Pi / 180
	speed := input.Power * PowerScale
	velocityX := math.Cos(radians) * speed * float64(input.Direction)
	velocityY := -math.Sin(radians) * speed
	position := Point{
		X: shooter.X + float64(input.Direction)*(PlayerRadius+ProjectileRadius+2),
		Y: shooter.Y - 3,
	}
	trajectory := []Point{position}
	for step := 1; step <= maxSimulationSteps; step++ {
		velocityY += Gravity * simulationStep
		position.X += velocityX * simulationStep
		position.Y += velocityY * simulationStep
		if step%trajectorySampleRate == 0 {
			trajectory = append(trajectory, position)
		}

		if position.X < -worldEscapeMargin || position.X > float64(e.terrain.Width)+worldEscapeMargin || position.Y > float64(e.terrain.Height)+worldEscapeMargin {
			trajectory = appendFinalPoint(trajectory, position)
			return trajectory, nil, true
		}
		if position.Y < -180 {
			continue
		}
		for _, target := range e.players {
			if !target.Alive || (target.ID == shooter.ID && step < selfHitGraceSteps) {
				continue
			}
			if math.Hypot(position.X-target.X, position.Y-target.Y) <= PlayerRadius+ProjectileRadius {
				trajectory = appendFinalPoint(trajectory, position)
				impact := position
				return trajectory, &impact, false
			}
		}
		if e.terrain.HitsGround(position) {
			trajectory = appendFinalPoint(trajectory, position)
			impact := position
			return trajectory, &impact, false
		}
	}
	return trajectory, nil, true
}

func (e *Engine) activePlayer(playerID string) (*PlayerState, error) {
	if e.state != BattleRunning {
		return nil, ErrBattleFinished
	}
	player := e.players[playerID]
	if player == nil || !player.Alive {
		return nil, ErrPlayerDead
	}
	if e.currentPlayerID() != playerID {
		return nil, ErrNotYourTurn
	}
	return player, nil
}

func (e *Engine) settlePlayers() {
	for _, player := range e.players {
		if player.Alive {
			player.Y = e.terrain.SurfaceAt(player.X) - PlayerRadius
		}
	}
}

func (e *Engine) advanceTurn() {
	if e.finishIfDecided() {
		return
	}

	for attempts := 0; attempts < len(e.turnOrder); attempts++ {
		e.currentIndex = (e.currentIndex + 1) % len(e.turnOrder)
		if e.currentIndex == 0 {
			e.round++
		}
		if e.players[e.turnOrder[e.currentIndex]].Alive {
			break
		}
	}
	e.players[e.currentPlayerID()].MovePoints = TurnMovePoints
	e.turnDeadline = time.Now().Add(TurnDuration)
}

func (e *Engine) finishIfDecided() bool {
	alive := 0
	winner := ""
	for _, player := range e.players {
		if player.Alive {
			alive++
			winner = player.ID
		}
	}
	if alive <= 1 {
		e.state = BattleFinished
		e.winnerID = winner
		e.turnDeadline = time.Time{}
		return true
	}
	e.winnerID = ""
	return false
}

func (e *Engine) currentPlayerID() string {
	if e.state != BattleRunning || len(e.turnOrder) == 0 {
		return ""
	}
	return e.turnOrder[e.currentIndex]
}

func (e *Engine) playerViews() []PlayerState {
	players := make([]PlayerState, 0, len(e.turnOrder))
	for _, id := range e.turnOrder {
		players = append(players, *e.players[id])
	}
	return players
}

func cloneTerrain(source Terrain) Terrain {
	result := source
	result.Surface = append([]float64(nil), source.Surface...)
	return result
}

func appendFinalPoint(points []Point, point Point) []Point {
	if len(points) == 0 || points[len(points)-1] != point {
		return append(points, point)
	}
	return points
}
