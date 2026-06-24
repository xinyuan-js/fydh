package game

import "testing"

func TestEngineFireAdvancesTurn(t *testing.T) {
	engine, err := NewEngine(99, []Participant{{ID: "a", Name: "A"}, {ID: "b", Name: "B"}})
	if err != nil {
		t.Fatal(err)
	}
	before := engine.Snapshot()
	shooter := engine.players[before.CurrentTurn]
	result, err := engine.Fire(shooter.ID, FireInput{Angle: 45, Power: 60, Direction: shooter.Direction})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Trajectory) < 2 {
		t.Fatal("expected a simulated trajectory")
	}
	if !result.GameOver && result.NextTurn == shooter.ID {
		t.Fatal("turn did not advance")
	}
	if result.Round < 1 {
		t.Fatal("round must remain positive")
	}
}

func TestEngineRejectsOutOfTurnShot(t *testing.T) {
	engine, err := NewEngine(101, []Participant{{ID: "a", Name: "A"}, {ID: "b", Name: "B"}})
	if err != nil {
		t.Fatal(err)
	}
	current := engine.currentPlayerID()
	other := "a"
	if current == other {
		other = "b"
	}
	_, err = engine.Fire(other, FireInput{Angle: 45, Power: 60, Direction: 1})
	if err != ErrNotYourTurn {
		t.Fatalf("error = %v, want %v", err, ErrNotYourTurn)
	}
}

func TestCurrentPlayerCanMoveOnTerrain(t *testing.T) {
	engine, err := NewEngine(151, []Participant{{ID: "a", Name: "A"}, {ID: "b", Name: "B"}})
	if err != nil {
		t.Fatal(err)
	}
	player := engine.players[engine.currentPlayerID()]
	beforeX := player.X
	result, err := engine.Move(player.ID, player.Direction)
	if err != nil {
		t.Fatal(err)
	}
	if result.Player.X == beforeX {
		t.Fatal("player position did not change")
	}
	if result.Player.MovePoints >= TurnMovePoints {
		t.Fatal("movement did not consume move points")
	}
	if result.Player.Y != engine.terrain.SurfaceAt(result.Player.X)-PlayerRadius {
		t.Fatal("player is not standing on terrain after moving")
	}
}

func TestProjectileCollisionCausesDamageAndCrater(t *testing.T) {
	engine, err := NewEngine(303, []Participant{{ID: "a", Name: "A"}, {ID: "b", Name: "B"}})
	if err != nil {
		t.Fatal(err)
	}
	shooter := engine.players[engine.currentPlayerID()]
	var target *PlayerState
	for id, player := range engine.players {
		if id != shooter.ID {
			target = player
			break
		}
	}
	target.X = shooter.X + float64(shooter.Direction)*80
	target.Y = shooter.Y
	before := cloneTerrain(engine.terrain)

	result, err := engine.Fire(shooter.ID, FireInput{Angle: 5, Power: 50, Direction: shooter.Direction})
	if err != nil {
		t.Fatal(err)
	}
	if result.Explosion == nil {
		t.Fatal("expected the projectile to collide")
	}
	if len(result.Damages) == 0 {
		t.Fatal("expected explosion damage")
	}
	if result.Terrain.SurfaceAt(result.Explosion.X) <= before.SurfaceAt(result.Explosion.X) {
		t.Fatal("explosion should remove terrain at the impact point")
	}
}

func TestForfeitFinishesTwoPlayerBattle(t *testing.T) {
	engine, err := NewEngine(202, []Participant{{ID: "a", Name: "A"}, {ID: "b", Name: "B"}})
	if err != nil {
		t.Fatal(err)
	}
	loser := engine.currentPlayerID()
	if !engine.Forfeit(loser) {
		t.Fatal("forfeit should change a living player")
	}
	snapshot := engine.Snapshot()
	if snapshot.State != BattleFinished || snapshot.WinnerID == "" || snapshot.WinnerID == loser {
		t.Fatalf("unexpected result: state=%s winner=%s", snapshot.State, snapshot.WinnerID)
	}
}

func TestMysteryCodeStrengthensNextShotOnce(t *testing.T) {
	engine, err := NewEngine(404, []Participant{{ID: "a", Name: "A"}, {ID: "b", Name: "B"}})
	if err != nil {
		t.Fatal(err)
	}
	player := engine.players[engine.currentPlayerID()]
	if err := engine.ActivateMystery(player.ID, "wrong"); err != ErrInvalidCheat {
		t.Fatalf("invalid code error = %v, want %v", err, ErrInvalidCheat)
	}
	if err := engine.ActivateMystery(player.ID, "aabb"); err != nil {
		t.Fatal(err)
	}
	if err := engine.ActivateMystery(player.ID, "aabb"); err != ErrCheatAlreadyUsed {
		t.Fatalf("repeated code error = %v, want %v", err, ErrCheatAlreadyUsed)
	}
	result, err := engine.Fire(player.ID, FireInput{Angle: 45, Power: 60, Direction: player.Direction})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Mystery || result.ExplosionRadius != MysteryExplosionRadius {
		t.Fatalf("mystery result = %#v", result)
	}
}
