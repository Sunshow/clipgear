package auth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	DefaultMaxConcurrency = 4
	DefaultAcquireTimeout = 5 * time.Second

	AccessTokenTTL       = 15 * time.Minute
	RefreshTokenTTL      = 90 * 24 * time.Hour
	DeviceStatusCacheTTL = 30 * time.Second

	MinJWTSecretLen      = 32
	refreshTokenByteSize = 32
)

var (
	ErrBusy                = errors.New("auth worker busy")
	ErrEmptyPassword       = errors.New("password must not be empty")
	ErrPasswordMismatch    = errors.New("password mismatch")
	ErrInvalidPasswordHash = errors.New("invalid password hash format")
	ErrInvalidSecret       = errors.New("jwt secret must be at least 32 bytes")
	ErrInvalidToken        = errors.New("invalid access token")
	ErrTokenExpired        = errors.New("access token expired")
)

// Argon2Params 定义服务端账号登录密码的 Argon2id 哈希参数。
type Argon2Params struct {
	Time     uint32
	MemoryKB uint32
	Threads  uint8
	KeyLen   uint32
	SaltLen  int
}

// DefaultArgon2Params 遵循设计规范 3.1.1：time=2, memory=64MB, threads=4, keyLen=32, saltLen=16。
var DefaultArgon2Params = Argon2Params{
	Time:     2,
	MemoryKB: 64 * 1024,
	Threads:  4,
	KeyLen:   32,
	SaltLen:  16,
}

// HasherOption 配置 PasswordHasher。
type HasherOption func(*PasswordHasher)

// WithMaxConcurrency 设置 Argon2id 并发计算信号量容量（默认 4）。
func WithMaxConcurrency(n int) HasherOption {
	return func(h *PasswordHasher) {
		if n > 0 {
			h.sem = make(chan struct{}, n)
		}
	}
}

// WithAcquireTimeout 设置等待 Argon2id 信号量的超时时间（默认 5s）。
func WithAcquireTimeout(d time.Duration) HasherOption {
	return func(h *PasswordHasher) {
		if d > 0 {
			h.acquireTimeout = d
		}
	}
}

// WithArgon2Params 自定义 Argon2id 参数（主要用于单测加速）。
func WithArgon2Params(p Argon2Params) HasherOption {
	return func(h *PasswordHasher) {
		if p.Time > 0 && p.MemoryKB > 0 && p.Threads > 0 && p.KeyLen > 0 && p.SaltLen >= 8 {
			h.params = p
		}
	}
}

// WithComputeHook 注入在持有信号量期间执行的测试钩子（用于确定性测试并发满载超时）。
func WithComputeHook(fn func()) HasherOption {
	return func(h *PasswordHasher) {
		h.computeHook = fn
	}
}

// PasswordHasher 使用有界计数信号量限制并发 Argon2id 内存峰值，防止突发请求导致容器 OOM。
type PasswordHasher struct {
	params         Argon2Params
	sem            chan struct{}
	acquireTimeout time.Duration
	computeHook    func()
}

// NewPasswordHasher 创建带并发限流的密码哈希器。
func NewPasswordHasher(opts ...HasherOption) *PasswordHasher {
	h := &PasswordHasher{
		params:         DefaultArgon2Params,
		sem:            make(chan struct{}, DefaultMaxConcurrency),
		acquireTimeout: DefaultAcquireTimeout,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	return h
}

func (h *PasswordHasher) withSemaphore(ctx context.Context, fn func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	timer := time.NewTimer(h.acquireTimeout)
	defer timer.Stop()

	select {
	case h.sem <- struct{}{}:
		defer func() { <-h.sem }()
	case <-timer.C:
		return ErrBusy
	case <-ctx.Done():
		return ctx.Err()
	}

	if h.computeHook != nil {
		h.computeHook()
	}
	return fn()
}

// HashPassword 计算并返回 PHC 格式的 Argon2id 密码哈希。
func (h *PasswordHasher) HashPassword(ctx context.Context, password string) (string, error) {
	if password == "" {
		return "", ErrEmptyPassword
	}

	salt := make([]byte, h.params.SaltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return "", fmt.Errorf("generate password salt: %w", err)
	}

	var encoded string
	err := h.withSemaphore(ctx, func() error {
		key := argon2.IDKey(
			[]byte(password),
			salt,
			h.params.Time,
			h.params.MemoryKB,
			h.params.Threads,
			h.params.KeyLen,
		)
		encoded = fmt.Sprintf(
			"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
			argon2.Version,
			h.params.MemoryKB,
			h.params.Time,
			h.params.Threads,
			base64.RawStdEncoding.EncodeToString(salt),
			base64.RawStdEncoding.EncodeToString(key),
		)
		return nil
	})
	if err != nil {
		return "", err
	}
	return encoded, nil
}

// VerifyPassword 常量时间核验明文密码与 PHC 格式哈希是否匹配。
func (h *PasswordHasher) VerifyPassword(ctx context.Context, password, encodedHash string) error {
	if password == "" {
		return ErrPasswordMismatch
	}
	params, salt, expectedKey, err := parsePHCHash(encodedHash)
	if err != nil {
		return err
	}

	var matched bool
	if err := h.withSemaphore(ctx, func() error {
		computed := argon2.IDKey(
			[]byte(password),
			salt,
			params.Time,
			params.MemoryKB,
			params.Threads,
			uint32(len(expectedKey)),
		)
		matched = subtle.ConstantTimeCompare(computed, expectedKey) == 1
		return nil
	}); err != nil {
		return err
	}

	if !matched {
		return ErrPasswordMismatch
	}
	return nil
}

func parsePHCHash(encoded string) (Argon2Params, []byte, []byte, error) {
	// Expected format: $argon2id$v=19$m=65536,t=2,p=4$<salt>$<hash>
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return Argon2Params{}, nil, nil, ErrInvalidPasswordHash
	}

	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return Argon2Params{}, nil, nil, ErrInvalidPasswordHash
	}

	var mem uint32
	var timeCost uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &timeCost, &threads); err != nil {
		return Argon2Params{}, nil, nil, ErrInvalidPasswordHash
	}
	// Guard upper/lower bounds against corrupted or malicious DB entries.
	if timeCost < 1 || timeCost > 16 || mem < 1024 || mem > 512*1024 || threads < 1 || threads > 32 {
		return Argon2Params{}, nil, nil, ErrInvalidPasswordHash
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < 8 || len(salt) > 64 {
		return Argon2Params{}, nil, nil, ErrInvalidPasswordHash
	}
	key, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(key) < 16 || len(key) > 64 {
		return Argon2Params{}, nil, nil, ErrInvalidPasswordHash
	}

	return Argon2Params{
		Time:     timeCost,
		MemoryKB: mem,
		Threads:  threads,
		KeyLen:   uint32(len(key)),
		SaltLen:  len(salt),
	}, salt, key, nil
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
}

// AccessTokenClaims 为 HS256 JWT AccessToken 载荷。
type AccessTokenClaims struct {
	UserID    string `json:"sub"`
	DeviceID  string `json:"did"`
	IssuedAt  int64  `json:"iat"`
	ExpiresAt int64  `json:"exp"`
}

// ExpiresAtMilli 返回过期时间的毫秒级 Unix 时间戳，便于直接填充 API 响应 DTO。
func (c AccessTokenClaims) ExpiresAtMilli() int64 {
	return c.ExpiresAt * 1000
}

var hs256HeaderEncoded = base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))

// SignAccessToken 使用 HS256 签发短期 AccessToken。
func SignAccessToken(secret []byte, userID, deviceID string, now time.Time, ttl time.Duration) (string, error) {
	if len(secret) < MinJWTSecretLen {
		return "", ErrInvalidSecret
	}
	if strings.TrimSpace(userID) == "" || strings.TrimSpace(deviceID) == "" {
		return "", errors.New("userID and deviceID are required")
	}
	if ttl <= 0 {
		return "", errors.New("access token ttl must be positive")
	}

	claims := AccessTokenClaims{
		UserID:    userID,
		DeviceID:  deviceID,
		IssuedAt:  now.Unix(),
		ExpiresAt: now.Add(ttl).Unix(),
	}
	payloadBytes, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("marshal jwt claims: %w", err)
	}
	payloadEncoded := base64.RawURLEncoding.EncodeToString(payloadBytes)

	signingInput := hs256HeaderEncoded + "." + payloadEncoded
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(signingInput))
	sigEncoded := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))

	return signingInput + "." + sigEncoded, nil
}

// ParseAccessToken 校验 HS256 JWT 头部算法、HMAC 签名与过期时间并返回 Claims。
func ParseAccessToken(secret []byte, token string, now time.Time) (*AccessTokenClaims, error) {
	if len(secret) < MinJWTSecretLen {
		return nil, ErrInvalidSecret
	}
	headerB64, rest, ok := strings.Cut(token, ".")
	if !ok {
		return nil, ErrInvalidToken
	}
	payloadB64, sigB64, ok := strings.Cut(rest, ".")
	if !ok || strings.Contains(sigB64, ".") || headerB64 == "" || payloadB64 == "" || sigB64 == "" {
		return nil, ErrInvalidToken
	}

	headerBytes, err := base64.RawURLEncoding.DecodeString(headerB64)
	if err != nil {
		return nil, ErrInvalidToken
	}
	var hdr jwtHeader
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return nil, ErrInvalidToken
	}
	if hdr.Alg != "HS256" {
		return nil, ErrInvalidToken
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		return nil, ErrInvalidToken
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(headerB64))
	mac.Write([]byte("."))
	mac.Write([]byte(payloadB64))
	expectedSig := mac.Sum(nil)
	if !hmac.Equal(sigBytes, expectedSig) {
		return nil, ErrInvalidToken
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return nil, ErrInvalidToken
	}
	var claims AccessTokenClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, ErrInvalidToken
	}
	if claims.UserID == "" || claims.DeviceID == "" || claims.ExpiresAt <= 0 {
		return nil, ErrInvalidToken
	}
	if now.Unix() >= claims.ExpiresAt {
		return nil, ErrTokenExpired
	}
	return &claims, nil
}

// GenerateRefreshToken 生成密码学随机的客户端 RefreshToken 原文及其服务端存储用的 SHA-256 哈希。
func GenerateRefreshToken() (rawToken string, tokenHash string, err error) {
	buf := make([]byte, refreshTokenByteSize)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", "", fmt.Errorf("generate refresh token: %w", err)
	}
	rawToken = base64.RawURLEncoding.EncodeToString(buf)
	return rawToken, HashRefreshToken(rawToken), nil
}

// HashRefreshToken 计算 RefreshToken 的 64 位小写十六进制 SHA-256 摘要。
func HashRefreshToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

// DeviceStatus 描述用户账号启停与单设备吊销状态。
type DeviceStatus struct {
	UserDisabled  bool
	DeviceRevoked bool
}

// IsActive 当用户未禁用且设备未吊销时返回 true。
func (s DeviceStatus) IsActive() bool {
	return !s.UserDisabled && !s.DeviceRevoked
}

type deviceStatusEntry struct {
	status    DeviceStatus
	expiresAt time.Time
}

// CacheOption 配置 DeviceStatusCache。
type CacheOption func(*DeviceStatusCache)

// WithCacheClock 注入自定义时钟函数（主要用于单测精确控制 TTL 推进）。
func WithCacheClock(nowFn func() time.Time) CacheOption {
	return func(c *DeviceStatusCache) {
		if nowFn != nil {
			c.now = nowFn
		}
	}
}

// DeviceStatusCache 提供带 30s TTL 及按设备/按用户立即主动失效能力的线程安全状态缓存。
type DeviceStatusCache struct {
	mu      sync.RWMutex
	ttl     time.Duration
	now     func() time.Time
	ver     uint64
	entries map[string]map[string]deviceStatusEntry
}

// NewDeviceStatusCache 创建设备状态内存缓存（ttl <= 0 时默认 30s）。
func NewDeviceStatusCache(ttl time.Duration, opts ...CacheOption) *DeviceStatusCache {
	if ttl <= 0 {
		ttl = DeviceStatusCacheTTL
	}
	c := &DeviceStatusCache{
		ttl:     ttl,
		now:     time.Now,
		entries: make(map[string]map[string]deviceStatusEntry),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	return c
}

// Get 查询未过期的缓存状态。
func (c *DeviceStatusCache) Get(userID, deviceID string) (DeviceStatus, bool) {
	now := c.now()
	c.mu.RLock()
	defer c.mu.RUnlock()

	devMap, ok := c.entries[userID]
	if !ok {
		return DeviceStatus{}, false
	}
	entry, ok := devMap[deviceID]
	if !ok || !now.Before(entry.expiresAt) {
		return DeviceStatus{}, false
	}
	return entry.status, true
}

// Set 写入或刷新单个 (userID, deviceID) 的状态缓存。
func (c *DeviceStatusCache) Set(userID, deviceID string, status DeviceStatus) {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.setLocked(userID, deviceID, status, now)
}

func (c *DeviceStatusCache) setLocked(userID, deviceID string, status DeviceStatus, now time.Time) {
	if len(c.entries) > 2048 {
		for uid, dm := range c.entries {
			for did, e := range dm {
				if !now.Before(e.expiresAt) {
					delete(dm, did)
				}
			}
			if len(dm) == 0 {
				delete(c.entries, uid)
			}
		}
	}
	devMap, ok := c.entries[userID]
	if !ok {
		devMap = make(map[string]deviceStatusEntry)
		c.entries[userID] = devMap
	}
	devMap[deviceID] = deviceStatusEntry{
		status:    status,
		expiresAt: now.Add(c.ttl),
	}
}

// CheckOrLoad 优先读缓存；未命中时回源加载，并通过版本号防止回源期间发生的并发失效被旧结果覆盖。
func (c *DeviceStatusCache) CheckOrLoad(
	ctx context.Context,
	userID, deviceID string,
	loader func(ctx context.Context, userID, deviceID string) (DeviceStatus, error),
) (DeviceStatus, error) {
	now := c.now()
	c.mu.RLock()
	verBefore := c.ver
	if devMap, ok := c.entries[userID]; ok {
		if entry, ok := devMap[deviceID]; ok && now.Before(entry.expiresAt) {
			c.mu.RUnlock()
			return entry.status, nil
		}
	}
	c.mu.RUnlock()

	status, err := loader(ctx, userID, deviceID)
	if err != nil {
		return DeviceStatus{}, err
	}

	writeNow := c.now()
	c.mu.Lock()
	if c.ver == verBefore {
		c.setLocked(userID, deviceID, status, writeNow)
	}
	c.mu.Unlock()

	return status, nil
}

// InvalidateDevice 立即失效指定用户的单个设备缓存（踢设备或重新登录激活时调用）。
func (c *DeviceStatusCache) InvalidateDevice(userID, deviceID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ver++
	if devMap, ok := c.entries[userID]; ok {
		delete(devMap, deviceID)
		if len(devMap) == 0 {
			delete(c.entries, userID)
		}
	}
}

// InvalidateUser 立即失效指定用户名下所有设备的缓存（禁用/启用账号时调用）。
func (c *DeviceStatusCache) InvalidateUser(userID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ver++
	delete(c.entries, userID)
}

// Manager 聚合服务端密码哈希器、JWT 签发校验与设备状态缓存，便于 API 层一站式注入。
type Manager struct {
	jwtSecret     []byte
	accessTTL     time.Duration
	refreshTTL    time.Duration
	now           func() time.Time
	hasher        *PasswordHasher
	deviceCache   *DeviceStatusCache
}

// ManagerOption 配置 Manager。
type ManagerOption func(*Manager)

// WithPasswordHasher 注入自定义配置的 PasswordHasher。
func WithPasswordHasher(h *PasswordHasher) ManagerOption {
	return func(m *Manager) {
		if h != nil {
			m.hasher = h
		}
	}
}

// WithDeviceStatusCache 注入自定义配置的 DeviceStatusCache。
func WithDeviceStatusCache(c *DeviceStatusCache) ManagerOption {
	return func(m *Manager) {
		if c != nil {
			m.deviceCache = c
		}
	}
}

// WithClock 注入自定义时钟函数。
func WithClock(nowFn func() time.Time) ManagerOption {
	return func(m *Manager) {
		if nowFn != nil {
			m.now = nowFn
		}
	}
}

// NewManager 创建统一鉴权管理器。
func NewManager(jwtSecret []byte, opts ...ManagerOption) (*Manager, error) {
	if len(jwtSecret) < MinJWTSecretLen {
		return nil, ErrInvalidSecret
	}
	m := &Manager{
		jwtSecret:   bytes.Clone(jwtSecret),
		accessTTL:   AccessTokenTTL,
		refreshTTL:  RefreshTokenTTL,
		now:         time.Now,
		hasher:      NewPasswordHasher(),
		deviceCache: NewDeviceStatusCache(DeviceStatusCacheTTL),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m, nil
}

func (m *Manager) Hasher() *PasswordHasher         { return m.hasher }
func (m *Manager) DeviceCache() *DeviceStatusCache { return m.deviceCache }

func (m *Manager) HashPassword(ctx context.Context, password string) (string, error) {
	return m.hasher.HashPassword(ctx, password)
}

func (m *Manager) VerifyPassword(ctx context.Context, password, encodedHash string) error {
	return m.hasher.VerifyPassword(ctx, password, encodedHash)
}

func (m *Manager) IssueAccessToken(userID, deviceID string) (token string, expiresAtMs int64, err error) {
	now := m.now()
	tok, err := SignAccessToken(m.jwtSecret, userID, deviceID, now, m.accessTTL)
	if err != nil {
		return "", 0, err
	}
	return tok, now.Add(m.accessTTL).Unix() * 1000, nil
}

func (m *Manager) VerifyAccessToken(token string) (*AccessTokenClaims, error) {
	return ParseAccessToken(m.jwtSecret, token, m.now())
}

func (m *Manager) NextRefreshExpiryMilli() int64 {
	return m.now().Add(m.refreshTTL).UnixMilli()
}
