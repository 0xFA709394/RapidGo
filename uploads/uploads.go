// Package uploads 实现大文件分片上传：创建会话、并发/乱序上传分片、
// 断点续传查询、完整性校验、合并落库与过期清理。
package uploads

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rapidgo/rapidgo/uuid"

	"github.com/rapidgo/rapidgo/metrics"
	"github.com/rapidgo/rapidgo/storage"
)

var (
	ErrNotFound        = errors.New("uploads: session not found")
	ErrExpired         = errors.New("uploads: session expired")
	ErrIncomplete      = errors.New("uploads: chunks incomplete")
	ErrChunkSize       = errors.New("uploads: chunk size mismatch")
	ErrChecksum        = errors.New("uploads: checksum mismatch")
	ErrTooLarge        = errors.New("uploads: file too large")
	ErrInvalidChunk    = errors.New("uploads: invalid chunk")
	ErrInvalidRequest  = errors.New("uploads: invalid upload request")
	ErrScanFailed      = errors.New("uploads: content scan failed")
	ErrUnsupportedType = errors.New("uploads: unsupported content type")
	ErrUnsupportedExt  = errors.New("uploads: unsupported file extension")
)

// Scanner 在落库前检查完整文件内容；返回错误时 Complete 失败且不写入对象存储。
// 实现应流式读取 r，避免把大文件整体加载到内存。
type Scanner interface {
	Scan(ctx context.Context, r io.Reader) error
}

// Options 配置上传管理器。
type Options struct {
	Store        storage.Store
	Sessions     SessionStore  // 默认内存存储
	TempDir      string        // 默认系统临时目录下 rapidgo-uploads
	MaxSize      int64         // 默认 5 GiB
	ChunkSize    int64         // 默认 5 MiB
	MaxChunkSize int64         // 默认 64 MiB
	MaxChunks    int           // 默认 100000
	TTL          time.Duration // 默认 24h
	KeyPrefix    string        // 可选，拼接到最终对象 key 前
	Now          func() time.Time
	Scanner      Scanner  // 可选，落库前内容校验/病毒扫描
	AllowedTypes []string // 可选，允许的 MIME 类型（支持 image/*）
	AllowedExts  []string // 可选，允许的文件扩展名（如 .png/.jpg）
	Metrics      *metrics.Metrics
}

// CreateRequest 是创建上传会话参数。
type CreateRequest struct {
	Key       string `json:"key,omitempty"`
	Filename  string `json:"filename,omitempty"`
	Size      int64  `json:"size"`
	ChunkSize int64  `json:"chunk_size,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
}

// Session 是上传会话内部状态。
type Session struct {
	ID          string        `json:"id"`
	Key         string        `json:"key"`
	Filename    string        `json:"filename,omitempty"`
	Size        int64         `json:"size"`
	ChunkSize   int64         `json:"chunk_size"`
	TotalChunks int           `json:"total_chunks"`
	Received    map[int]int64 `json:"received"`
	CreatedAt   time.Time     `json:"created_at"`
	ExpiresAt   time.Time     `json:"expires_at"`
	SHA256      string        `json:"sha256,omitempty"`
}

// View 是返回给客户端的安全快照。
type View struct {
	ID          string    `json:"id"`
	Key         string    `json:"key"`
	Filename    string    `json:"filename,omitempty"`
	Size        int64     `json:"size"`
	ChunkSize   int64     `json:"chunk_size"`
	TotalChunks int       `json:"total_chunks"`
	Received    []int     `json:"received"`
	NextChunk   int       `json:"next_chunk"`
	CreatedAt   time.Time `json:"created_at"`
	ExpiresAt   time.Time `json:"expires_at"`
	SHA256      string    `json:"sha256,omitempty"`
}

// View 返回会话快照；NextChunk 为第一个未上传分片，全部完成时为 -1。
func (s Session) View() View {
	received := make([]int, 0, len(s.Received))
	for index := range s.Received {
		received = append(received, index)
	}
	sort.Ints(received)
	next := -1
	for i := 0; i < s.TotalChunks; i++ {
		if _, ok := s.Received[i]; !ok {
			next = i
			break
		}
	}
	return View{
		ID:          s.ID,
		Key:         s.Key,
		Filename:    s.Filename,
		Size:        s.Size,
		ChunkSize:   s.ChunkSize,
		TotalChunks: s.TotalChunks,
		Received:    received,
		NextChunk:   next,
		CreatedAt:   s.CreatedAt,
		ExpiresAt:   s.ExpiresAt,
		SHA256:      s.SHA256,
	}
}

// SessionStore 保存上传会话，便于接入 Redis 等共享存储。
type SessionStore interface {
	Create(ctx context.Context, session Session) error
	Get(ctx context.Context, id string) (Session, bool, error)
	Update(ctx context.Context, session Session) error
	Delete(ctx context.Context, id string) error
}

// Manager 上传管理器，可并发处理多个会话。
type Manager struct {
	store        storage.Store
	sessions     SessionStore
	tempDir      string
	maxSize      int64
	chunkSize    int64
	maxChunk     int64
	maxChunks    int
	ttl          time.Duration
	keyPrefix    string
	now          func() time.Time
	scanner      Scanner
	allowedTypes []string
	allowedExts  []string
	metrics      *metrics.Metrics
	locks        [64]sync.Mutex
}

// New 创建上传管理器。
func New(opts Options) (*Manager, error) {
	if opts.Store == nil {
		return nil, errors.New("uploads: storage store required")
	}
	if opts.Sessions == nil {
		opts.Sessions = NewMemorySessionStore()
	}
	if opts.TempDir == "" {
		opts.TempDir = filepath.Join(os.TempDir(), "rapidgo-uploads")
	}
	if opts.MaxSize <= 0 {
		opts.MaxSize = 5 << 30
	}
	if opts.ChunkSize <= 0 {
		opts.ChunkSize = 5 << 20
	}
	if opts.MaxChunkSize <= 0 {
		opts.MaxChunkSize = 64 << 20
	}
	if opts.ChunkSize > opts.MaxChunkSize {
		return nil, fmt.Errorf("uploads: default chunk size %d exceeds max %d", opts.ChunkSize, opts.MaxChunkSize)
	}
	if opts.MaxChunks <= 0 {
		opts.MaxChunks = 100000
	}
	if opts.TTL <= 0 {
		opts.TTL = 24 * time.Hour
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	opts.KeyPrefix = strings.Trim(opts.KeyPrefix, "/")
	if err := os.MkdirAll(opts.TempDir, 0o700); err != nil {
		return nil, fmt.Errorf("uploads: create temp dir: %w", err)
	}
	return &Manager{
		store:        opts.Store,
		sessions:     opts.Sessions,
		tempDir:      opts.TempDir,
		maxSize:      opts.MaxSize,
		chunkSize:    opts.ChunkSize,
		maxChunk:     opts.MaxChunkSize,
		maxChunks:    opts.MaxChunks,
		ttl:          opts.TTL,
		keyPrefix:    opts.KeyPrefix,
		now:          opts.Now,
		scanner:      opts.Scanner,
		allowedTypes: normalizeTypes(opts.AllowedTypes),
		allowedExts:  normalizeExts(opts.AllowedExts),
		metrics:      opts.Metrics,
	}, nil
}

// Create 创建上传会话。
func (m *Manager) Create(ctx context.Context, req CreateRequest) (View, error) {
	if err := ctxErr(ctx); err != nil {
		return View{}, err
	}
	if req.Size <= 0 || req.Size > m.maxSize {
		return View{}, fmt.Errorf("%w: size must be 1-%d", ErrTooLarge, m.maxSize)
	}
	if len(m.allowedExts) > 0 && !extensionAllowed(req.Filename, m.allowedExts) {
		return View{}, fmt.Errorf("%w: %s", ErrUnsupportedExt, filepath.Ext(req.Filename))
	}
	chunkSize := req.ChunkSize
	if chunkSize <= 0 {
		chunkSize = m.chunkSize
	}
	if chunkSize <= 0 || chunkSize > m.maxChunk {
		return View{}, fmt.Errorf("%w: chunk size must be 1-%d", ErrInvalidRequest, m.maxChunk)
	}
	total := int((req.Size + chunkSize - 1) / chunkSize)
	if total <= 0 || int64(total)*chunkSize < req.Size || total > m.maxChunks {
		return View{}, fmt.Errorf("%w: invalid chunk count", ErrInvalidRequest)
	}
	sha := strings.ToLower(strings.TrimSpace(req.SHA256))
	if sha != "" {
		if len(sha) != 64 {
			return View{}, fmt.Errorf("%w: sha256 must be 64 hex characters", ErrInvalidRequest)
		}
		if _, err := hex.DecodeString(sha); err != nil {
			return View{}, fmt.Errorf("%w: sha256 must be hex", ErrInvalidRequest)
		}
	}
	filename := strings.TrimSpace(req.Filename)
	if len(filename) > 255 || strings.ContainsAny(filename, "\r\n\x00") {
		return View{}, fmt.Errorf("%w: invalid filename", ErrInvalidRequest)
	}
	id := uuid.NewString()
	key := strings.TrimSpace(req.Key)
	if key == "" {
		key = "uploads/" + id
	}
	if m.keyPrefix != "" {
		key = m.keyPrefix + "/" + key
	}
	if err := validateKey(key); err != nil {
		return View{}, err
	}
	now := m.now()
	session := Session{
		ID:          id,
		Key:         key,
		Filename:    filename,
		Size:        req.Size,
		ChunkSize:   chunkSize,
		TotalChunks: total,
		Received:    map[int]int64{},
		CreatedAt:   now,
		ExpiresAt:   now.Add(m.ttl),
		SHA256:      sha,
	}
	if err := os.MkdirAll(m.sessionDir(id), 0o700); err != nil {
		return View{}, fmt.Errorf("uploads: create session dir: %w", err)
	}
	if err := m.sessions.Create(ctx, session); err != nil {
		_ = os.RemoveAll(m.sessionDir(id))
		return View{}, fmt.Errorf("uploads: save session: %w", err)
	}
	m.metrics.RecordUploadSession("created")
	return session.View(), nil
}

// UploadChunk 上传指定分片；同一分片可重复上传覆盖。
func (m *Manager) UploadChunk(ctx context.Context, id string, index int, reader io.Reader) (view View, err error) {
	defer func() { m.metrics.RecordUploadChunk(err) }()
	unlock := m.lock(id)
	defer unlock()
	if err := ctxErr(ctx); err != nil {
		return View{}, err
	}
	if reader == nil {
		return View{}, fmt.Errorf("%w: nil chunk", ErrInvalidChunk)
	}
	session, err := m.get(ctx, id)
	if err != nil {
		return View{}, err
	}
	if index < 0 || index >= session.TotalChunks {
		return View{}, fmt.Errorf("%w: index %d out of range", ErrInvalidChunk, index)
	}
	expected := m.chunkLength(session, index)
	dir := m.sessionDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return View{}, fmt.Errorf("uploads: create session dir: %w", err)
	}
	tmpPath := filepath.Join(dir, fmt.Sprintf(".chunk-%d.tmp", index))
	finalPath := filepath.Join(dir, fmt.Sprintf("chunk-%d", index))
	file, err := os.Create(tmpPath)
	if err != nil {
		return View{}, fmt.Errorf("uploads: create chunk: %w", err)
	}
	written, copyErr := io.Copy(file, io.LimitReader(&contextReader{ctx: ctx, reader: reader}, expected+1))
	closeErr := file.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return View{}, fmt.Errorf("uploads: write chunk: %w", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return View{}, fmt.Errorf("uploads: close chunk: %w", closeErr)
	}
	if written != expected {
		_ = os.Remove(tmpPath)
		return View{}, fmt.Errorf("%w: expected %d bytes, got %d", ErrChunkSize, expected, written)
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return View{}, fmt.Errorf("uploads: store chunk: %w", err)
	}
	session.Received[index] = written
	if err := m.sessions.Update(ctx, session); err != nil {
		return View{}, fmt.Errorf("uploads: update session: %w", err)
	}
	m.metrics.RecordUploadBytes(written)
	return session.View(), nil
}

// Complete 校验全部分片、合并并写入对象存储。
func (m *Manager) Complete(ctx context.Context, id string) (object storage.Object, err error) {
	defer func() {
		if err == nil {
			m.metrics.RecordUploadCompleted()
			m.metrics.RecordUploadSession("completed")
		}
	}()
	unlock := m.lock(id)
	defer unlock()
	if err := ctxErr(ctx); err != nil {
		return storage.Object{}, err
	}
	session, err := m.get(ctx, id)
	if err != nil {
		return storage.Object{}, err
	}
	if len(session.Received) != session.TotalChunks {
		return storage.Object{}, fmt.Errorf("%w: %d/%d chunks", ErrIncomplete, len(session.Received), session.TotalChunks)
	}
	files := make([]*os.File, 0, session.TotalChunks)
	defer func() {
		for _, file := range files {
			_ = file.Close()
		}
	}()
	readers := make([]io.Reader, 0, session.TotalChunks)
	for index := 0; index < session.TotalChunks; index++ {
		size, ok := session.Received[index]
		expected := m.chunkLength(session, index)
		if !ok || size != expected {
			return storage.Object{}, fmt.Errorf("%w: chunk %d", ErrIncomplete, index)
		}
		file, err := os.Open(filepath.Join(m.sessionDir(id), fmt.Sprintf("chunk-%d", index)))
		if err != nil {
			return storage.Object{}, fmt.Errorf("uploads: open chunk %d: %w", index, err)
		}
		files = append(files, file)
		readers = append(readers, file)
	}
	rewind := func() error {
		for _, file := range files {
			if _, err := file.Seek(0, io.SeekStart); err != nil {
				return fmt.Errorf("uploads: rewind chunk: %w", err)
			}
		}
		readers = readers[:0]
		for _, file := range files {
			readers = append(readers, file)
		}
		return nil
	}
	if len(m.allowedTypes) > 0 {
		var header [512]byte
		n, err := io.ReadFull(io.MultiReader(readers...), header[:])
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			return storage.Object{}, fmt.Errorf("uploads: read content type: %w", err)
		}
		contentType := http.DetectContentType(header[:n])
		if err := rewind(); err != nil {
			return storage.Object{}, err
		}
		if !contentTypeAllowed(contentType, m.allowedTypes) {
			return storage.Object{}, fmt.Errorf("%w: %s", ErrUnsupportedType, contentType)
		}
	}
	if m.scanner != nil {
		if err := m.scanner.Scan(ctx, io.MultiReader(readers...)); err != nil {
			return storage.Object{}, fmt.Errorf("%w: %v", ErrScanFailed, err)
		}
		if err := rewind(); err != nil {
			return storage.Object{}, err
		}
	}
	var hasher hash.Hash
	var content io.Reader = io.MultiReader(readers...)
	if session.SHA256 != "" {
		hasher = sha256.New()
		content = io.TeeReader(content, hasher)
	}
	object, err = m.store.Put(ctx, session.Key, content, session.Size)
	if err != nil {
		return storage.Object{}, fmt.Errorf("uploads: store object: %w", err)
	}
	for _, file := range files {
		_ = file.Close()
	}
	files = nil
	if hasher != nil {
		actual := hex.EncodeToString(hasher.Sum(nil))
		if actual != session.SHA256 {
			_ = m.store.Delete(ctx, session.Key)
			return storage.Object{}, fmt.Errorf("%w: expected %s, got %s", ErrChecksum, session.SHA256, actual)
		}
	}
	m.cleanup(ctx, session)
	return object, nil
}

// Status 返回会话状态；过期会话返回 ErrExpired。
func (m *Manager) Status(ctx context.Context, id string) (View, error) {
	unlock := m.lock(id)
	defer unlock()
	if err := ctxErr(ctx); err != nil {
		return View{}, err
	}
	session, err := m.get(ctx, id)
	if err != nil {
		return View{}, err
	}
	return session.View(), nil
}

// Abort 删除会话与临时分片。
func (m *Manager) Abort(ctx context.Context, id string) error {
	unlock := m.lock(id)
	defer unlock()
	if err := ctxErr(ctx); err != nil {
		return err
	}
	session, err := m.get(ctx, id)
	if err != nil {
		return err
	}
	m.cleanup(ctx, session)
	m.metrics.RecordUploadSession("aborted")
	return nil
}

// SessionLister 是可选接口，供定期清理任务枚举会话。
type SessionLister interface {
	List(ctx context.Context) ([]Session, error)
}

// Cleanup 删除已过期会话与临时分片，返回清理数量。
// 会话存储需实现 SessionLister（MemorySessionStore/RedisSessionStore 均支持）。
func (m *Manager) Cleanup(ctx context.Context) (int, error) {
	lister, ok := m.sessions.(SessionLister)
	if !ok {
		return 0, errors.New("uploads: session store does not support listing")
	}
	sessions, err := lister.List(ctx)
	if err != nil {
		return 0, fmt.Errorf("uploads: list sessions: %w", err)
	}
	now := m.now()
	cleaned := 0
	for _, session := range sessions {
		if now.Before(session.ExpiresAt) {
			continue
		}
		unlock := m.lock(session.ID)
		m.cleanup(ctx, session)
		unlock()
		m.metrics.RecordUploadSession("cleaned")
		cleaned++
	}
	return cleaned, nil
}

func (m *Manager) get(ctx context.Context, id string) (Session, error) {
	if !validSessionID(id) {
		return Session{}, ErrNotFound
	}
	session, ok, err := m.sessions.Get(ctx, id)
	if err != nil {
		return Session{}, fmt.Errorf("uploads: load session: %w", err)
	}
	if !ok {
		return Session{}, ErrNotFound
	}
	if !m.now().Before(session.ExpiresAt) {
		m.cleanup(ctx, session)
		m.metrics.RecordUploadSession("expired")
		return Session{}, ErrExpired
	}
	return session, nil
}

func (m *Manager) cleanup(ctx context.Context, session Session) {
	_ = os.RemoveAll(m.sessionDir(session.ID))
	_ = m.sessions.Delete(ctx, session.ID)
}

func normalizeTypes(types []string) []string {
	out := make([]string, 0, len(types))
	for _, value := range types {
		value = strings.ToLower(strings.TrimSpace(value))
		if value != "" {
			out = append(out, value)
		}
	}
	return out
}

func normalizeExts(exts []string) []string {
	out := make([]string, 0, len(exts))
	for _, value := range exts {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" {
			continue
		}
		if !strings.HasPrefix(value, ".") {
			value = "." + value
		}
		out = append(out, value)
	}
	return out
}

func extensionAllowed(filename string, allowed []string) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	if ext == "" {
		return false
	}
	for _, candidate := range allowed {
		if candidate == ext {
			return true
		}
	}
	return false
}

func contentTypeAllowed(contentType string, allowed []string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	}
	for _, candidate := range allowed {
		if candidate == mediaType || (strings.HasSuffix(candidate, "/*") && strings.HasPrefix(mediaType, strings.TrimSuffix(candidate, "*"))) {
			return true
		}
	}
	return false
}

func (m *Manager) chunkLength(session Session, index int) int64 {
	if index == session.TotalChunks-1 {
		return session.Size - int64(index)*session.ChunkSize
	}
	return session.ChunkSize
}

func (m *Manager) sessionDir(id string) string {
	return filepath.Join(m.tempDir, id)
}

func (m *Manager) lock(id string) func() {
	index := fnvHash(id) % uint32(len(m.locks))
	m.locks[index].Lock()
	return m.locks[index].Unlock
}

func fnvHash(value string) uint32 {
	var hash uint32 = 2166136261
	for i := 0; i < len(value); i++ {
		hash ^= uint32(value[i])
		hash *= 16777619
	}
	return hash
}

func validSessionID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if (r < '0' || r > '9') && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

func validateKey(key string) error {
	if key == "" || len(key) > 1024 || strings.HasPrefix(key, "/") || strings.ContainsRune(key, 0) {
		return fmt.Errorf("%w: invalid object key", ErrInvalidRequest)
	}
	for _, part := range strings.Split(key, "/") {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("%w: invalid object key", ErrInvalidRequest)
		}
	}
	return nil
}

func ctxErr(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	return ctx.Err()
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := ctxErr(r.ctx); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
