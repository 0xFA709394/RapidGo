package uploads

import (
	"context"
	"sync"
)

// MemorySessionStore 是进程内会话存储，适合单实例部署与测试。
type MemorySessionStore struct {
	mu       sync.Mutex
	sessions map[string]Session
}

// NewMemorySessionStore 创建内存会话存储。
func NewMemorySessionStore() *MemorySessionStore {
	return &MemorySessionStore{sessions: map[string]Session{}}
}

// Create 保存新会话；重复 ID 返回错误。
func (s *MemorySessionStore) Create(ctx context.Context, session Session) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sessions[session.ID]; ok {
		return ErrInvalidRequest
	}
	s.sessions[session.ID] = cloneSession(session)
	return nil
}

// Get 读取会话副本。
func (s *MemorySessionStore) Get(ctx context.Context, id string) (Session, bool, error) {
	if err := ctxErr(ctx); err != nil {
		return Session{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[id]
	if !ok {
		return Session{}, false, nil
	}
	return cloneSession(session), true, nil
}

// Update 覆盖已有会话。
func (s *MemorySessionStore) Update(ctx context.Context, session Session) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[session.ID] = cloneSession(session)
	return nil
}

// Delete 删除会话；不存在返回 nil。
func (s *MemorySessionStore) Delete(ctx context.Context, id string) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, id)
	return nil
}

// List 返回全部会话副本，供 Manager.Cleanup 使用。
func (s *MemorySessionStore) List(ctx context.Context) ([]Session, error) {
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Session, 0, len(s.sessions))
	for _, session := range s.sessions {
		out = append(out, cloneSession(session))
	}
	return out, nil
}

// Len 返回会话数量。
func (s *MemorySessionStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

func cloneSession(session Session) Session {
	if session.Received != nil {
		received := make(map[int]int64, len(session.Received))
		for index, size := range session.Received {
			received[index] = size
		}
		session.Received = received
	}
	return session
}
