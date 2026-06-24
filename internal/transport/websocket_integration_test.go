package transport

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"fydh/internal/game"
	"fydh/internal/protocol"
	"fydh/internal/room"

	"github.com/gorilla/websocket"
)

func TestTwoClientBattleFlow(t *testing.T) {
	if os.Getenv("FYDH_INTEGRATION") != "1" {
		t.Skip("set FYDH_INTEGRATION=1 to run network integration tests")
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	server := httptest.NewServer(NewServer(logger, room.NewManager(), t.TempDir()).Handler())
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws?version=1"

	owner := dialClient(t, wsURL)
	defer owner.Close()
	guest := dialClient(t, wsURL)
	defer guest.Close()
	joinClient(t, owner, "房主")
	joinClient(t, guest, "玩家二")

	writeMessage(t, owner, protocol.TypeRoomCreate, map[string]any{"name": "集成测试", "max_players": 2})
	created := readData[room.Snapshot](t, owner, protocol.TypeRoomSnapshot)
	writeMessage(t, guest, protocol.TypeRoomJoin, map[string]any{"room_id": created.ID})
	readData[room.Snapshot](t, guest, protocol.TypeRoomSnapshot)

	writeMessage(t, owner, protocol.TypeRoomReady, map[string]any{"ready": true})
	readData[room.Snapshot](t, owner, protocol.TypeRoomSnapshot)
	writeMessage(t, guest, protocol.TypeRoomReady, map[string]any{"ready": true})
	readReadyRoom(t, guest)
	writeMessage(t, owner, protocol.TypeRoomStart, struct{}{})
	startedOwner := readData[struct {
		Room room.Snapshot `json:"room"`
	}](t, owner, protocol.TypeGameStarted)
	startedGuest := readData[struct {
		Room room.Snapshot `json:"room"`
	}](t, guest, protocol.TypeGameStarted)
	if startedOwner.Room.Battle == nil || startedGuest.Room.Battle == nil {
		t.Fatal("both clients must receive the initial battle snapshot")
	}
	if startedOwner.Room.Battle.Terrain.Seed != startedGuest.Room.Battle.Terrain.Seed {
		t.Fatal("clients received different terrain")
	}

	turn := startedOwner.Room.Battle.CurrentTurn
	shooter := owner
	if turn != startedOwner.Room.OwnerID {
		shooter = guest
	}
	player := findBattlePlayer(t, startedOwner.Room.Battle.Players, turn)
	writeMessage(t, shooter, protocol.TypeGameCheat, map[string]string{"code": "aabb"})
	activated := readData[map[string]bool](t, shooter, protocol.TypeGameCheatActivated)
	if !activated["armed"] {
		t.Fatal("mystery code was not armed")
	}
	writeMessage(t, shooter, protocol.TypeGameMove, map[string]int{"direction": player.Direction})
	ownerMove := readData[game.MovementResult](t, owner, protocol.TypeGamePlayerMoved)
	guestMove := readData[game.MovementResult](t, guest, protocol.TypeGamePlayerMoved)
	if ownerMove.Player.X != guestMove.Player.X || ownerMove.Player.MovePoints >= player.MovePoints {
		t.Fatal("movement result is inconsistent or did not consume move points")
	}
	player = ownerMove.Player
	writeMessage(t, shooter, protocol.TypeGameFire, game.FireInput{Angle: 45, Power: 60, Direction: player.Direction})
	ownerShot := readData[game.ShotResult](t, owner, protocol.TypeGameShotResolved)
	guestShot := readData[game.ShotResult](t, guest, protocol.TypeGameShotResolved)
	if len(ownerShot.Trajectory) < 2 || len(guestShot.Trajectory) != len(ownerShot.Trajectory) {
		t.Fatal("both clients must receive the same non-empty trajectory")
	}
	if ownerShot.ShooterID != guestShot.ShooterID || ownerShot.Round != guestShot.Round {
		t.Fatal("shot results are inconsistent between clients")
	}
	if !ownerShot.Mystery || !guestShot.Mystery || ownerShot.ExplosionRadius != game.MysteryExplosionRadius {
		t.Fatal("mystery shot was not broadcast consistently")
	}

	// 让双方轮流近距离发射，直到产生胜负，再验证房主重开会广播给所有成员。
	lastShot := ownerShot
	for attempts := 0; !lastShot.GameOver && attempts < 20; attempts++ {
		current := findBattlePlayer(t, lastShot.Players, lastShot.NextTurn)
		currentConnection := owner
		if current.ID != startedOwner.Room.OwnerID {
			currentConnection = guest
		}
		writeMessage(t, currentConnection, protocol.TypeGameFire, game.FireInput{
			Angle: 85, Power: 10, Direction: current.Direction,
		})
		lastShot = readData[game.ShotResult](t, owner, protocol.TypeGameShotResolved)
		guestResult := readData[game.ShotResult](t, guest, protocol.TypeGameShotResolved)
		if lastShot.GameOver != guestResult.GameOver || lastShot.WinnerID != guestResult.WinnerID {
			t.Fatal("clients received inconsistent game-over state")
		}
	}
	if !lastShot.GameOver {
		t.Fatal("battle did not finish within the expected number of shots")
	}

	oldSeed := startedOwner.Room.Battle.Terrain.Seed
	writeMessage(t, owner, protocol.TypeRoomRestart, struct{}{})
	restartedOwner := readData[struct {
		Room room.Snapshot `json:"room"`
	}](t, owner, protocol.TypeGameStarted)
	restartedGuest := readData[struct {
		Room room.Snapshot `json:"room"`
	}](t, guest, protocol.TypeGameStarted)
	if restartedOwner.Room.Battle == nil || restartedGuest.Room.Battle == nil {
		t.Fatal("restart must broadcast a battle snapshot to every room member")
	}
	if restartedOwner.Room.Battle.Terrain.Seed != restartedGuest.Room.Battle.Terrain.Seed {
		t.Fatal("room members received different restarted battles")
	}
	if restartedOwner.Room.Battle.Terrain.Seed == oldSeed {
		t.Fatal("restart should generate a new terrain seed")
	}
}

func TestSingleClientLocalBattleFlow(t *testing.T) {
	if os.Getenv("FYDH_INTEGRATION") != "1" {
		t.Skip("set FYDH_INTEGRATION=1 to run network integration tests")
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	server := httptest.NewServer(NewServer(logger, room.NewManager(), t.TempDir()).Handler())
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws?version=1"

	client := dialClient(t, wsURL)
	defer client.Close()
	joinClient(t, client, "本地玩家")
	writeMessage(t, client, protocol.TypeRoomLocalStart, struct{}{})
	started := readData[struct {
		Room room.Snapshot `json:"room"`
	}](t, client, protocol.TypeGameStarted)
	if !started.Room.Local || started.Room.Battle == nil || len(started.Room.Battle.Players) != 2 {
		t.Fatalf("invalid local battle: %#v", started.Room)
	}

	current := findBattlePlayer(t, started.Room.Battle.Players, started.Room.Battle.CurrentTurn)
	writeMessage(t, client, protocol.TypeGameMove, map[string]int{"direction": current.Direction})
	movement := readData[game.MovementResult](t, client, protocol.TypeGamePlayerMoved)
	if movement.Player.ID != current.ID {
		t.Fatalf("moved player = %s, want %s", movement.Player.ID, current.ID)
	}
	writeMessage(t, client, protocol.TypeGameFire, game.FireInput{Angle: 45, Power: 50, Direction: current.Direction})
	shot := readData[game.ShotResult](t, client, protocol.TypeGameShotResolved)
	if shot.ShooterID != current.ID || shot.NextTurn == current.ID {
		t.Fatalf("invalid local turn transition: %#v", shot)
	}
}

func readReadyRoom(t *testing.T, connection *websocket.Conn) room.Snapshot {
	t.Helper()
	for {
		snapshot := readData[room.Snapshot](t, connection, protocol.TypeRoomSnapshot)
		allReady := len(snapshot.Players) >= 2
		for _, player := range snapshot.Players {
			allReady = allReady && player.Ready
		}
		if allReady {
			return snapshot
		}
	}
}

func dialClient(t *testing.T, wsURL string) *websocket.Conn {
	t.Helper()
	connection, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	readData[map[string]string](t, connection, protocol.TypeSessionJoined)
	return connection
}

func joinClient(t *testing.T, connection *websocket.Conn, name string) {
	t.Helper()
	writeMessage(t, connection, protocol.TypeSessionJoin, map[string]string{"name": name})
	readData[map[string]string](t, connection, protocol.TypeSessionJoined)
}

func writeMessage(t *testing.T, connection *websocket.Conn, messageType string, data any) {
	t.Helper()
	if err := connection.WriteJSON(protocol.NewMessage(messageType, "integration", data)); err != nil {
		t.Fatal(err)
	}
}

func readData[T any](t *testing.T, connection *websocket.Conn, messageType string) T {
	t.Helper()
	if err := connection.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for {
		var message protocol.Message
		if err := connection.ReadJSON(&message); err != nil {
			t.Fatalf("waiting for %s: %v", messageType, err)
		}
		if message.Type == protocol.TypeError {
			t.Fatalf("server error %d: %s", message.Code, message.Message)
		}
		if message.Type != messageType {
			continue
		}
		var value T
		if err := json.Unmarshal(message.Data, &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
}

func findBattlePlayer(t *testing.T, players []game.PlayerState, id string) game.PlayerState {
	t.Helper()
	for _, player := range players {
		if player.ID == id {
			return player
		}
	}
	t.Fatalf("player %s not found", id)
	return game.PlayerState{}
}
