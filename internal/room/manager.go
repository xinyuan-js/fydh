package room

import (
	"crypto/rand"
	"encoding/hex"
	"sort"
	"sync"

	"fydh/internal/session"
)

type Manager struct {
	mu        sync.RWMutex
	rooms     map[string]*Room
	summaries map[string]Summary
	onChange  func([]Summary)
}

// NewManager 创建全局房间注册表。Manager 只管理房间引用和大厅摘要，
// 具体玩家与战斗状态仍由各房间自己的事件循环维护。
func NewManager() *Manager {
	return &Manager{
		rooms:     make(map[string]*Room),
		summaries: make(map[string]Summary),
	}
}

// SetOnChange 设置大厅房间列表变化回调。
func (m *Manager) SetOnChange(callback func([]Summary)) {
	m.mu.Lock()
	m.onChange = callback
	m.mu.Unlock()
}

// Create 创建房间并缓存首个摘要。摘要缓存使大厅列表查询无需阻塞房间 actor。
func (m *Manager) Create(name string, maxPlayers int, owner *session.Client) *Room {
	if maxPlayers < 2 || maxPlayers > 8 {
		maxPlayers = 4
	}
	id := newRoomID()
	r := newRoom(id, name, maxPlayers, owner, m.roomChanged)
	snapshot, err := r.Snapshot()
	if err != nil {
		panic(err)
	}
	m.mu.Lock()
	m.rooms[id] = r
	m.summaries[id] = summaryFromSnapshot(snapshot)
	m.mu.Unlock()
	m.notify()
	return r
}

// Get 根据 ID 查找房间句柄。
func (m *Manager) Get(id string) (*Room, bool) {
	m.mu.RLock()
	r, ok := m.rooms[id]
	m.mu.RUnlock()
	return r, ok
}

// List 返回按 ID 排序的大厅摘要副本，保证客户端展示顺序稳定。
func (m *Manager) List() []Summary {
	m.mu.RLock()
	summaries := make([]Summary, 0, len(m.summaries))
	for _, summary := range m.summaries {
		if summary.Local {
			continue
		}
		summaries = append(summaries, summary)
	}
	m.mu.RUnlock()

	sort.Slice(summaries, func(i, j int) bool { return summaries[i].ID < summaries[j].ID })
	return summaries
}

func (m *Manager) roomChanged(summary Summary) {
	m.mu.Lock()
	if summary.State == StateClosed {
		delete(m.rooms, summary.ID)
		delete(m.summaries, summary.ID)
	} else {
		m.summaries[summary.ID] = summary
	}
	m.mu.Unlock()
	m.notify()
}

func (m *Manager) notify() {
	m.mu.RLock()
	callback := m.onChange
	m.mu.RUnlock()
	if callback != nil {
		callback(m.List())
	}
}

func newRoomID() string {
	var value [5]byte
	if _, err := rand.Read(value[:]); err != nil {
		panic(err)
	}
	return "room-" + hex.EncodeToString(value[:])
}
