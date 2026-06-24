package room

import (
	"testing"

	"fydh/internal/game"
	"fydh/internal/protocol"
	"fydh/internal/session"
)

func TestIndependentRoomsAndStart(t *testing.T) {
	manager := NewManager()
	ownerA := session.NewClient(nil)
	ownerA.SetName("房主 A")
	ownerB := session.NewClient(nil)
	ownerB.SetName("房主 B")

	roomA := manager.Create("房间 A", 2, ownerA)
	roomB := manager.Create("房间 B", 4, ownerB)
	if roomA.ID() == roomB.ID() {
		t.Fatal("room IDs must be unique")
	}
	if got := len(manager.List()); got != 2 {
		t.Fatalf("room count = %d, want 2", got)
	}

	guest := session.NewClient(nil)
	guest.SetName("玩家 A2")
	if _, err := roomA.Join(guest); err != nil {
		t.Fatal(err)
	}
	if _, err := roomA.SetReady(ownerA, true); err != nil {
		t.Fatal(err)
	}
	if _, err := roomA.SetReady(guest, true); err != nil {
		t.Fatal(err)
	}
	snapshot, err := roomA.Start(ownerA)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.State != StatePlaying {
		t.Fatalf("room A state = %q, want %q", snapshot.State, StatePlaying)
	}

	other, err := roomB.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if other.State != StateWaiting {
		t.Fatalf("room B state = %q, want %q", other.State, StateWaiting)
	}
}

func TestOwnerCanRestartFinishedBattle(t *testing.T) {
	owner := session.NewClient(nil)
	owner.SetName("房主")
	guest := session.NewClient(nil)
	guest.SetName("玩家二")
	battle, err := game.NewEngine(42, []game.Participant{
		{ID: owner.ID, Name: owner.Name()},
		{ID: guest.ID, Name: guest.Name()},
	})
	if err != nil {
		t.Fatal(err)
	}
	battle.Forfeit(guest.ID)

	recipients := make(map[string]int)
	r := &Room{
		maxPlayers: 2,
		send: func(client *session.Client, message protocol.Message) {
			if message.Type == protocol.TypeGameStarted {
				recipients[client.ID]++
			}
		},
	}
	state := roomState{
		state: StateFinished, ownerID: owner.ID,
		players: map[string]*session.Client{owner.ID: owner, guest.ID: guest},
		ready:   map[string]bool{owner.ID: true, guest.ID: true},
		battle:  battle,
	}
	if err := r.restart(&state, owner); err != nil {
		t.Fatal(err)
	}
	if state.state != StatePlaying || state.battle.Snapshot().State != game.BattleRunning {
		t.Fatal("restart did not create a running battle")
	}
	r.broadcastGameStarted(state, r.snapshot(state))
	if recipients[owner.ID] != 1 || recipients[guest.ID] != 1 {
		t.Fatalf("restart broadcast recipients = %#v, want every room member once", recipients)
	}
}

func TestLocalBattleRoutesOneClientToCurrentPlayer(t *testing.T) {
	manager := NewManager()
	owner := session.NewClient(nil)
	owner.SetName("本地玩家")
	r := manager.Create("单机双人", 2, owner)
	snapshot, err := r.StartLocal(owner)
	if err != nil {
		t.Fatal(err)
	}
	if !snapshot.Local || snapshot.Battle == nil || len(snapshot.Battle.Players) != 2 {
		t.Fatalf("invalid local battle snapshot: %#v", snapshot)
	}
	current := snapshot.Battle.CurrentTurn
	player := findPlayerState(t, snapshot.Battle.Players, current)
	movement, err := r.Move(owner, player.Direction)
	if err != nil {
		t.Fatal(err)
	}
	if movement.Player.ID != current {
		t.Fatalf("controlled player = %s, want current turn %s", movement.Player.ID, current)
	}
}

func findPlayerState(t *testing.T, players []game.PlayerState, id string) game.PlayerState {
	t.Helper()
	for _, player := range players {
		if player.ID == id {
			return player
		}
	}
	t.Fatalf("player %s not found", id)
	return game.PlayerState{}
}
