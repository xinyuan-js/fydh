package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

const (
	// 消息类型按“领域.动作”命名。客户端请求和服务端事件共用同一信封结构。
	TypeSessionJoin        = "session.join"
	TypeSessionJoined      = "session.joined"
	TypeHeartbeatPing      = "heartbeat.ping"
	TypeHeartbeatPong      = "heartbeat.pong"
	TypeLobbySubscribe     = "lobby.subscribe"
	TypeLobbyUnsubscribe   = "lobby.unsubscribe"
	TypeLobbySnapshot      = "lobby.snapshot"
	TypeRoomList           = "room.list"
	TypeRoomCreate         = "room.create"
	TypeRoomJoin           = "room.join"
	TypeRoomLeave          = "room.leave"
	TypeRoomReady          = "room.ready"
	TypeRoomStart          = "room.start"
	TypeRoomRestart        = "room.restart"
	TypeRoomLocalStart     = "room.local_start"
	TypeRoomSnapshot       = "room.snapshot"
	TypeGameStarted        = "game.started"
	TypeGameFire           = "game.fire"
	TypeGameMove           = "game.move"
	TypeGameCheat          = "game.cheat"
	TypeGameCheatActivated = "game.cheat_activated"
	TypeGamePlayerMoved    = "game.player_moved"
	TypeGameShotResolved   = "game.shot_resolved"
	TypeError              = "error"
)

// Message 是 WebSocket 统一消息信封。RequestID 用于关联请求与错误响应；
// 服务端主动广播的事件可以不带 RequestID。
type Message struct {
	Type      string          `json:"type"`
	RequestID string          `json:"request_id,omitempty"`
	Code      int             `json:"code,omitempty"`
	Message   string          `json:"message,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
}

// NewMessage 将领域对象提前编码为 RawMessage。
// data 均来自服务端内部类型，编码失败表示程序不变量被破坏，因此直接 panic。
func NewMessage(messageType, requestID string, data any) Message {
	raw, err := json.Marshal(data)
	if err != nil {
		panic(fmt.Sprintf("marshal protocol message: %v", err))
	}
	return Message{Type: messageType, RequestID: requestID, Data: raw}
}

func NewError(requestID string, code int, message string) Message {
	return Message{
		Type:      TypeError,
		RequestID: requestID,
		Code:      code,
		Message:   message,
	}
}

// DecodeData 严格解析消息数据：拒绝未知字段和尾随 JSON，防止客户端拼写错误
// 被静默忽略后产生难以定位的状态差异。
func DecodeData[T any](message Message) (T, error) {
	var value T
	if len(message.Data) == 0 {
		return value, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(message.Data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return value, fmt.Errorf("decode %s data: %w", message.Type, err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return value, fmt.Errorf("decode %s data: trailing JSON data", message.Type)
	}
	return value, nil
}
