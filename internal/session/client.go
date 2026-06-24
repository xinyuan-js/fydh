package session

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	"fydh/internal/protocol"

	"github.com/gorilla/websocket"
)

const (
	writeWait  = 10 * time.Second
	pongWait   = 60 * time.Second
	pingPeriod = 50 * time.Second
	maxMessage = 16 << 10
	sendBuffer = 64
)

type Client struct {
	ID    string
	Token string

	conn *websocket.Conn
	send chan protocol.Message
	done chan struct{}
	once sync.Once

	mu     sync.RWMutex
	name   string
	roomID string
}

// NewClient 为一个 WebSocket 连接创建独立会话。
// 每条连接只允许 WriteLoop 写数据，其他 goroutine 通过 Send 投递消息。
func NewClient(conn *websocket.Conn) *Client {
	return &Client{
		ID:    randomID("player-"),
		Token: randomID("session-"),
		conn:  conn,
		send:  make(chan protocol.Message, sendBuffer),
		done:  make(chan struct{}),
		name:  "游客",
	}
}

func (c *Client) Name() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.name
}

func (c *Client) SetName(name string) {
	c.mu.Lock()
	c.name = name
	c.mu.Unlock()
}

func (c *Client) RoomID() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.roomID
}

func (c *Client) SetRoomID(roomID string) {
	c.mu.Lock()
	c.roomID = roomID
	c.mu.Unlock()
}

func (c *Client) Send(message protocol.Message) bool {
	select {
	case <-c.done:
		return false
	case c.send <- message:
		return true
	default:
		// 慢客户端的发送队列写满时主动断开，不能让它阻塞整个房间事件循环。
		c.Close()
		return false
	}
}

func (c *Client) ReadLoop(handle func(protocol.Message)) error {
	c.conn.SetReadLimit(maxMessage)
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(pongWait))
	})

	for {
		var message protocol.Message
		if err := c.conn.ReadJSON(&message); err != nil {
			return err
		}
		handle(message)
	}
}

func (c *Client) WriteLoop() error {
	ticker := time.NewTicker(pingPeriod)
	defer ticker.Stop()

	for {
		select {
		case <-c.done:
			return nil
		case message := <-c.send:
			if err := c.conn.SetWriteDeadline(time.Now().Add(writeWait)); err != nil {
				return err
			}
			if err := c.conn.WriteJSON(message); err != nil {
				return err
			}
		case <-ticker.C:
			if err := c.conn.SetWriteDeadline(time.Now().Add(writeWait)); err != nil {
				return err
			}
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return err
			}
		}
	}
}

func (c *Client) Close() {
	c.once.Do(func() {
		close(c.done)
		if c.conn != nil {
			_ = c.conn.Close()
		}
	})
}

func randomID(prefix string) string {
	var value [12]byte
	if _, err := rand.Read(value[:]); err != nil {
		panic(fmt.Errorf("secure random source unavailable: %w", err))
	}
	return prefix + hex.EncodeToString(value[:])
}
