package transport

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"fydh/internal/game"
	"fydh/internal/protocol"
	"fydh/internal/room"
	"fydh/internal/session"

	"github.com/gorilla/websocket"
)

type Server struct {
	logger    *slog.Logger
	rooms     *room.Manager
	staticDir string
	upgrader  websocket.Upgrader

	mu          sync.RWMutex
	clients     map[string]*session.Client
	subscribers map[string]*session.Client
}

// NewServer 组装 HTTP、WebSocket、会话注册表和房间管理器。
func NewServer(logger *slog.Logger, rooms *room.Manager, staticDir string) *Server {
	s := &Server{
		logger:      logger,
		rooms:       rooms,
		staticDir:   staticDir,
		clients:     make(map[string]*session.Client),
		subscribers: make(map[string]*session.Client),
	}
	s.upgrader = websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		CheckOrigin:     sameOrigin,
	}
	rooms.SetOnChange(s.broadcastLobby)
	return s
}

// Handler 返回完整 HTTP 路由。实时状态修改只通过 /ws 进入，HTTP 仅负责
// 静态资源和健康检查，避免出现两套状态写入口。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	mux.HandleFunc("GET /ws", s.handleWebSocket)
	mux.Handle("GET /", http.FileServer(http.Dir(s.staticDir)))
	return securityHeaders(mux)
}

func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		s.logger.Warn("websocket upgrade rejected", "error", err, "remote", r.RemoteAddr)
		return
	}

	client := session.NewClient(conn)
	s.mu.Lock()
	s.clients[client.ID] = client
	s.mu.Unlock()

	client.Send(protocol.NewMessage(protocol.TypeSessionJoined, "", map[string]string{
		"player_id": client.ID, "session_token": client.Token,
	}))
	s.logger.Info("client connected", "player_id", client.ID, "remote", r.RemoteAddr)

	// gorilla/websocket 要求同一连接最多一个并发写协程，因此所有业务消息
	// 都先进入 Client.send，再由 WriteLoop 统一写出。
	go func() {
		if err := client.WriteLoop(); err != nil {
			s.logger.Debug("websocket writer stopped", "player_id", client.ID, "error", err)
		}
		client.Close()
	}()

	if err := client.ReadLoop(func(message protocol.Message) { s.dispatch(client, message) }); err != nil {
		s.logger.Debug("websocket reader stopped", "player_id", client.ID, "error", err)
	}
	s.disconnect(client)
}

func (s *Server) dispatch(client *session.Client, message protocol.Message) {
	switch message.Type {
	case protocol.TypeSessionJoin:
		s.joinSession(client, message)
	case protocol.TypeHeartbeatPing:
		client.Send(protocol.NewMessage(protocol.TypeHeartbeatPong, message.RequestID, struct{}{}))
	case protocol.TypeLobbySubscribe:
		s.subscribeLobby(client, message.RequestID)
	case protocol.TypeLobbyUnsubscribe:
		s.mu.Lock()
		delete(s.subscribers, client.ID)
		s.mu.Unlock()
	case protocol.TypeRoomList:
		s.sendLobbySnapshot(client, message.RequestID)
	case protocol.TypeRoomCreate:
		s.createRoom(client, message)
	case protocol.TypeRoomJoin:
		s.joinRoom(client, message)
	case protocol.TypeRoomLeave:
		s.leaveRoom(client, message.RequestID)
	case protocol.TypeRoomReady:
		s.readyRoom(client, message)
	case protocol.TypeRoomStart:
		s.startRoom(client, message.RequestID)
	case protocol.TypeRoomLocalStart:
		s.startLocalRoom(client, message.RequestID)
	case protocol.TypeRoomRestart:
		s.restartRoom(client, message.RequestID)
	case protocol.TypeGameFire:
		s.fire(client, message)
	case protocol.TypeGameMove:
		s.move(client, message)
	case protocol.TypeGameCheat:
		s.activateCheat(client, message)
	default:
		s.fail(client, message.RequestID, 4000, "未知消息类型")
	}
}

func (s *Server) joinSession(client *session.Client, message protocol.Message) {
	data, err := protocol.DecodeData[struct {
		Name string `json:"name"`
	}](message)
	if err != nil {
		s.fail(client, message.RequestID, 4001, "消息格式错误")
		return
	}
	name := strings.TrimSpace(data.Name)
	if name == "" || len([]rune(name)) > 20 {
		s.fail(client, message.RequestID, 4002, "昵称长度必须为 1～20 个字符")
		return
	}
	client.SetName(name)
	client.Send(protocol.NewMessage(protocol.TypeSessionJoined, message.RequestID, map[string]string{
		"player_id": client.ID, "session_token": client.Token, "name": name,
	}))
}

func (s *Server) subscribeLobby(client *session.Client, requestID string) {
	s.mu.Lock()
	s.subscribers[client.ID] = client
	s.mu.Unlock()
	s.sendLobbySnapshot(client, requestID)
}

func (s *Server) createRoom(client *session.Client, message protocol.Message) {
	if client.RoomID() != "" {
		s.fail(client, message.RequestID, 4090, "请先退出当前房间")
		return
	}
	data, err := protocol.DecodeData[struct {
		Name       string `json:"name"`
		MaxPlayers int    `json:"max_players"`
	}](message)
	if err != nil || len([]rune(data.Name)) > 30 {
		s.fail(client, message.RequestID, 4003, "房间参数不合法")
		return
	}
	r := s.rooms.Create(data.Name, data.MaxPlayers, client)
	snapshot, err := r.Snapshot()
	if err != nil {
		s.fail(client, message.RequestID, 5000, err.Error())
		return
	}
	client.Send(protocol.NewMessage(protocol.TypeRoomSnapshot, message.RequestID, snapshot))
}

func (s *Server) joinRoom(client *session.Client, message protocol.Message) {
	if client.RoomID() != "" {
		s.fail(client, message.RequestID, 4090, "请先退出当前房间")
		return
	}
	data, err := protocol.DecodeData[struct {
		RoomID string `json:"room_id"`
	}](message)
	if err != nil || data.RoomID == "" {
		s.fail(client, message.RequestID, 4004, "缺少房间 ID")
		return
	}
	r, ok := s.rooms.Get(data.RoomID)
	if !ok {
		s.fail(client, message.RequestID, 4040, "房间不存在")
		return
	}
	snapshot, err := r.Join(client)
	if err != nil {
		s.fail(client, message.RequestID, 4091, err.Error())
		return
	}
	client.Send(protocol.NewMessage(protocol.TypeRoomSnapshot, message.RequestID, snapshot))
}

func (s *Server) leaveRoom(client *session.Client, requestID string) {
	r, ok := s.clientRoom(client)
	if !ok {
		s.fail(client, requestID, 4041, "当前不在房间中")
		return
	}
	if _, err := r.Leave(client); err != nil {
		s.fail(client, requestID, 4092, err.Error())
		return
	}
	s.sendLobbySnapshot(client, requestID)
}

func (s *Server) readyRoom(client *session.Client, message protocol.Message) {
	data, err := protocol.DecodeData[struct {
		Ready bool `json:"ready"`
	}](message)
	if err != nil {
		s.fail(client, message.RequestID, 4005, "准备状态格式错误")
		return
	}
	r, ok := s.clientRoom(client)
	if !ok {
		s.fail(client, message.RequestID, 4041, "当前不在房间中")
		return
	}
	if _, err := r.SetReady(client, data.Ready); err != nil {
		s.fail(client, message.RequestID, 4093, err.Error())
	}
}

func (s *Server) startRoom(client *session.Client, requestID string) {
	r, ok := s.clientRoom(client)
	if !ok {
		s.fail(client, requestID, 4041, "当前不在房间中")
		return
	}
	if _, err := r.Start(client); err != nil {
		s.fail(client, requestID, 4094, err.Error())
		return
	}
}

func (s *Server) startLocalRoom(client *session.Client, requestID string) {
	if client.RoomID() != "" {
		s.fail(client, requestID, 4090, "请先退出当前房间")
		return
	}
	r := s.rooms.Create("单机双人", 2, client)
	if _, err := r.StartLocal(client); err != nil {
		_, _ = r.Leave(client)
		s.fail(client, requestID, 4099, err.Error())
	}
}

func (s *Server) restartRoom(client *session.Client, requestID string) {
	r, ok := s.clientRoom(client)
	if !ok {
		s.fail(client, requestID, 4041, "当前不在房间中")
		return
	}
	if _, err := r.Restart(client); err != nil {
		s.fail(client, requestID, 4097, err.Error())
		return
	}
}

func (s *Server) fire(client *session.Client, message protocol.Message) {
	input, err := protocol.DecodeData[game.FireInput](message)
	if err != nil {
		s.fail(client, message.RequestID, 4006, "发射参数格式错误")
		return
	}
	r, ok := s.clientRoom(client)
	if !ok {
		s.fail(client, message.RequestID, 4041, "当前不在房间中")
		return
	}
	if _, err := r.Fire(client, input); err != nil {
		s.fail(client, message.RequestID, 4095, err.Error())
	}
}

func (s *Server) move(client *session.Client, message protocol.Message) {
	data, err := protocol.DecodeData[struct {
		Direction int `json:"direction"`
	}](message)
	if err != nil {
		s.fail(client, message.RequestID, 4007, "移动参数格式错误")
		return
	}
	r, ok := s.clientRoom(client)
	if !ok {
		s.fail(client, message.RequestID, 4041, "当前不在房间中")
		return
	}
	if _, err := r.Move(client, data.Direction); err != nil {
		s.fail(client, message.RequestID, 4096, err.Error())
	}
}

func (s *Server) activateCheat(client *session.Client, message protocol.Message) {
	data, err := protocol.DecodeData[struct {
		Code string `json:"code"`
	}](message)
	if err != nil {
		s.fail(client, message.RequestID, 4008, "神秘代码格式错误")
		return
	}
	r, ok := s.clientRoom(client)
	if !ok {
		s.fail(client, message.RequestID, 4041, "当前不在房间中")
		return
	}
	if err := r.ActivateMystery(client, data.Code); err != nil {
		s.fail(client, message.RequestID, 4098, err.Error())
		return
	}
	client.Send(protocol.NewMessage(protocol.TypeGameCheatActivated, message.RequestID, map[string]bool{
		"armed": true,
	}))
}

func (s *Server) clientRoom(client *session.Client) (*room.Room, bool) {
	id := client.RoomID()
	if id == "" {
		return nil, false
	}
	return s.rooms.Get(id)
}

func (s *Server) sendLobbySnapshot(client *session.Client, requestID string) {
	client.Send(protocol.NewMessage(protocol.TypeLobbySnapshot, requestID, map[string]any{
		"rooms": s.rooms.List(),
	}))
}

func (s *Server) broadcastLobby(summaries []room.Summary) {
	message := protocol.NewMessage(protocol.TypeLobbySnapshot, "", map[string]any{"rooms": summaries})
	// 锁内只复制订阅者，网络发送必须在锁外执行。
	s.mu.RLock()
	subscribers := make([]*session.Client, 0, len(s.subscribers))
	for _, client := range s.subscribers {
		subscribers = append(subscribers, client)
	}
	s.mu.RUnlock()
	for _, client := range subscribers {
		client.Send(message)
	}
}

func (s *Server) disconnect(client *session.Client) {
	if r, ok := s.clientRoom(client); ok {
		_, _ = r.Leave(client)
	}
	s.mu.Lock()
	delete(s.clients, client.ID)
	delete(s.subscribers, client.ID)
	s.mu.Unlock()
	client.Close()
	s.logger.Info("client disconnected", "player_id", client.ID)
}

func (s *Server) fail(client *session.Client, requestID string, code int, message string) {
	client.Send(protocol.NewError(requestID, code, message))
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	return err == nil && strings.EqualFold(parsed.Host, r.Host)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self' ws: wss:; img-src 'self' data:; style-src 'self'; script-src 'self'")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
