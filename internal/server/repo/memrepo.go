package repo

import (
	"bytes"
	"context"
	"crypto/subtle"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"clipgear/internal/server/auth"
	"clipgear/pkg/crypto"
	"clipgear/pkg/syncproto"
)

type entityKey struct {
	entityType string
	entityID   string
}

type memVaultRecord struct {
	meta      syncproto.VaultMetadata
	updatedAt int64
}

// MemoryRepo 提供与 PostgreSQL 强一致语义完全对齐的纯内存仓储实现：
// - 单用户串行互斥锁等价模拟 SELECT ... FROM users WHERE id = $1 FOR UPDATE；
// - RWMutex 读锁 + 全字段深拷贝等价模拟 REPEATABLE READ READ ONLY 快照隔离。
type MemoryRepo struct {
	userLocksMu sync.Mutex
	userLocks   map[string]*sync.Mutex

	mu             sync.RWMutex
	globalSeq      int64
	minRetainedSeq int64
	users          map[string]*User
	usernameIndex  map[string]string
	invites        map[string]*InviteCode
	devices        map[string]map[string]*Device
	vaults         map[string]*memVaultRecord
	blobs          map[string]map[string]*SyncBlob
	entities       map[string]map[entityKey]*syncproto.SyncEntity
}

var _ Repository = (*MemoryRepo)(nil)

// NewMemoryRepo 创建线程安全的内存同步仓储实例。
func NewMemoryRepo() *MemoryRepo {
	return &MemoryRepo{
		userLocks:     make(map[string]*sync.Mutex),
		users:         make(map[string]*User),
		usernameIndex: make(map[string]string),
		invites:       make(map[string]*InviteCode),
		devices:       make(map[string]map[string]*Device),
		vaults:        make(map[string]*memVaultRecord),
		blobs:         make(map[string]map[string]*SyncBlob),
		entities:      make(map[string]map[entityKey]*syncproto.SyncEntity),
	}
}

func (r *MemoryRepo) Close() error {
	return nil
}

// lockUser 获取指定 userID 的行级串行锁（必须在获取 r.mu 之前调用，严禁在持有 r.mu 期间调用）。
func (r *MemoryRepo) lockUser(userID string) func() {
	r.userLocksMu.Lock()
	uMu, ok := r.userLocks[userID]
	if !ok {
		uMu = &sync.Mutex{}
		r.userLocks[userID] = uMu
	}
	r.userLocksMu.Unlock()

	uMu.Lock()
	return uMu.Unlock
}

func resolveNowMs(nowMs int64) int64 {
	if nowMs <= 0 {
		return time.Now().UnixMilli()
	}
	return nowMs
}

func (r *MemoryRepo) CreateInviteCode(ctx context.Context, inv InviteCode) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	code := strings.TrimSpace(inv.Code)
	if code == "" || inv.MaxUses <= 0 {
		return fmt.Errorf("%w: invite code and positive maxUses are required", ErrInvalidInput)
	}
	createdAt := resolveNowMs(inv.CreatedAt)

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.invites[code]; exists {
		return ErrInviteCodeExists
	}
	stored := InviteCode{
		Code:      code,
		MaxUses:   inv.MaxUses,
		UsedCount: max(0, inv.UsedCount),
		ExpiresAt: cloneInt64Ptr(inv.ExpiresAt),
		CreatedAt: createdAt,
	}
	r.invites[code] = &stored
	return nil
}

func (r *MemoryRepo) GetInviteCode(ctx context.Context, code string) (*InviteCode, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(code)
	r.mu.RLock()
	defer r.mu.RUnlock()

	inv, ok := r.invites[trimmed]
	if !ok {
		return nil, ErrInvalidInviteCode
	}
	copied := cloneInviteCode(*inv)
	return &copied, nil
}

func (r *MemoryRepo) ConsumeInviteCode(ctx context.Context, code string, nowMs int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	nowMs = resolveNowMs(nowMs)
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return ErrInvalidInviteCode
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	inv, ok := r.invites[trimmed]
	if !ok {
		return ErrInvalidInviteCode
	}
	if inv.ExpiresAt != nil && *inv.ExpiresAt <= nowMs {
		return ErrInvalidInviteCode
	}
	if inv.UsedCount >= inv.MaxUses {
		return ErrInvalidInviteCode
	}
	inv.UsedCount++
	return nil
}

func (r *MemoryRepo) ListInviteCodes(ctx context.Context) ([]InviteCode, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]InviteCode, 0, len(r.invites))
	for _, inv := range r.invites {
		out = append(out, cloneInviteCode(*inv))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].Code < out[j].Code
	})
	return out, nil
}

func (r *MemoryRepo) CreateUser(ctx context.Context, p CreateUserParams) (*User, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	uid, err := ensureOrParseUserID(p.ID)
	if err != nil {
		return nil, err
	}
	username := strings.TrimSpace(p.Username)
	if username == "" || p.PasswordHash == "" || p.QuotaBytes <= 0 {
		return nil, fmt.Errorf("%w: username, passwordHash, and positive quotaBytes are required", ErrInvalidInput)
	}
	nowMs := resolveNowMs(p.NowMs)

	unlock := r.lockUser(uid)
	defer unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, taken := r.usernameIndex[username]; taken {
		return nil, ErrUsernameTaken
	}
	if _, exists := r.users[uid]; exists {
		return nil, fmt.Errorf("%w: duplicate user id %q", ErrInvalidInput, uid)
	}

	u := &User{
		ID:           uid,
		Username:     username,
		PasswordHash: p.PasswordHash,
		QuotaBytes:   p.QuotaBytes,
		UsedBytes:    0,
		IsDisabled:   false,
		CreatedAt:    nowMs,
		UpdatedAt:    nowMs,
	}
	r.users[uid] = u
	r.usernameIndex[username] = uid
	copied := cloneUser(*u)
	return &copied, nil
}

func (r *MemoryRepo) RegisterUser(ctx context.Context, p RegisterUserParams) (*User, *Device, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	uid, err := ensureOrParseUserID(p.UserID)
	if err != nil {
		return nil, nil, err
	}
	username := strings.TrimSpace(p.Username)
	devID := strings.TrimSpace(p.Device.DeviceID)
	if username == "" || p.PasswordHash == "" || p.QuotaBytes <= 0 || devID == "" || p.Device.RefreshTokenHash == "" || p.Device.RefreshExpiresAt <= 0 {
		return nil, nil, fmt.Errorf("%w: incomplete register parameters", ErrInvalidInput)
	}
	nowMs := resolveNowMs(p.NowMs)
	devName := strings.TrimSpace(p.Device.DeviceName)
	if devName == "" {
		devName = "Unknown Device"
	}
	platform := strings.TrimSpace(p.Device.Platform)
	if platform == "" {
		platform = "unknown"
	}

	unlock := r.lockUser(uid)
	defer unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	var targetInvite *InviteCode
	if p.ConsumeInvite {
		code := strings.TrimSpace(p.InviteCode)
		inv, ok := r.invites[code]
		if !ok {
			return nil, nil, ErrInvalidInviteCode
		}
		if inv.ExpiresAt != nil && *inv.ExpiresAt <= nowMs {
			return nil, nil, ErrInvalidInviteCode
		}
		if inv.UsedCount >= inv.MaxUses {
			return nil, nil, ErrInvalidInviteCode
		}
		targetInvite = inv
	}

	if _, taken := r.usernameIndex[username]; taken {
		return nil, nil, ErrUsernameTaken
	}
	if _, exists := r.users[uid]; exists {
		return nil, nil, fmt.Errorf("%w: duplicate user id %q", ErrInvalidInput, uid)
	}

	if targetInvite != nil {
		targetInvite.UsedCount++
	}

	u := &User{
		ID:           uid,
		Username:     username,
		PasswordHash: p.PasswordHash,
		QuotaBytes:   p.QuotaBytes,
		UsedBytes:    0,
		IsDisabled:   false,
		CreatedAt:    nowMs,
		UpdatedAt:    nowMs,
	}
	dev := &Device{
		UserID:           uid,
		DeviceID:         devID,
		DeviceName:       devName,
		Platform:         platform,
		RefreshTokenHash: p.Device.RefreshTokenHash,
		RefreshExpiresAt: p.Device.RefreshExpiresAt,
		LastIP:           p.Device.LastIP,
		LastSeenAt:       nowMs,
		CreatedAt:        nowMs,
		RevokedAt:        nil,
	}

	r.users[uid] = u
	r.usernameIndex[username] = uid
	r.devices[uid] = map[string]*Device{devID: dev}

	uCopy := cloneUser(*u)
	dCopy := cloneDevice(*dev)
	return &uCopy, &dCopy, nil
}

func (r *MemoryRepo) GetUserByID(ctx context.Context, userID string) (*User, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	u, exists := r.users[uid]
	if !exists {
		return nil, ErrUserNotFound
	}
	copied := cloneUser(*u)
	return &copied, nil
}

func (r *MemoryRepo) GetUserByUsername(ctx context.Context, username string) (*User, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(username)
	r.mu.RLock()
	defer r.mu.RUnlock()

	uid, ok := r.usernameIndex[trimmed]
	if !ok {
		return nil, ErrUserNotFound
	}
	u, exists := r.users[uid]
	if !exists {
		return nil, ErrUserNotFound
	}
	copied := cloneUser(*u)
	return &copied, nil
}

func (r *MemoryRepo) ListUsers(ctx context.Context) ([]User, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]User, 0, len(r.users))
	for _, u := range r.users {
		out = append(out, cloneUser(*u))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].Username < out[j].Username
	})
	return out, nil
}

func (r *MemoryRepo) SetUserQuota(ctx context.Context, userID string, quotaBytes int64, nowMs int64) (*User, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if quotaBytes <= 0 {
		return nil, fmt.Errorf("%w: quotaBytes must be positive", ErrInvalidInput)
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	nowMs = resolveNowMs(nowMs)

	unlock := r.lockUser(uid)
	defer unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	u, exists := r.users[uid]
	if !exists {
		return nil, ErrUserNotFound
	}
	u.QuotaBytes = quotaBytes
	u.UpdatedAt = nowMs
	copied := cloneUser(*u)
	return &copied, nil
}

func (r *MemoryRepo) SetUserDisabled(ctx context.Context, userID string, disabled bool, nowMs int64) (*User, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	nowMs = resolveNowMs(nowMs)

	unlock := r.lockUser(uid)
	defer unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	u, exists := r.users[uid]
	if !exists {
		return nil, ErrUserNotFound
	}
	u.IsDisabled = disabled
	u.UpdatedAt = nowMs
	copied := cloneUser(*u)
	return &copied, nil
}

func (r *MemoryRepo) UpsertDeviceSession(ctx context.Context, p UpsertDeviceParams) (*Device, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	uid, ok := parseLookupUserID(p.UserID)
	if !ok {
		return nil, ErrUserNotFound
	}
	devID := strings.TrimSpace(p.DeviceID)
	if devID == "" || p.RefreshTokenHash == "" || p.RefreshExpiresAt <= 0 {
		return nil, fmt.Errorf("%w: deviceID, refreshTokenHash, and refreshExpiresAt are required", ErrInvalidInput)
	}
	nowMs := resolveNowMs(p.NowMs)

	unlock := r.lockUser(uid)
	defer unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	u, exists := r.users[uid]
	if !exists {
		return nil, ErrUserNotFound
	}
	if u.IsDisabled {
		return nil, ErrUserDisabled
	}

	devMap, ok := r.devices[uid]
	if !ok {
		devMap = make(map[string]*Device)
		r.devices[uid] = devMap
	}

	devName := strings.TrimSpace(p.DeviceName)
	platform := strings.TrimSpace(p.Platform)

	existing, found := devMap[devID]
	if found {
		if devName != "" {
			existing.DeviceName = devName
		}
		if platform != "" {
			existing.Platform = platform
		}
		existing.RefreshTokenHash = p.RefreshTokenHash
		existing.RefreshExpiresAt = p.RefreshExpiresAt
		existing.LastIP = p.LastIP
		existing.LastSeenAt = nowMs
		existing.RevokedAt = nil // 凭密码重新登录自动清除吊销状态恢复激活
		copied := cloneDevice(*existing)
		return &copied, nil
	}

	if devName == "" {
		devName = "Unknown Device"
	}
	if platform == "" {
		platform = "unknown"
	}
	created := &Device{
		UserID:           uid,
		DeviceID:         devID,
		DeviceName:       devName,
		Platform:         platform,
		RefreshTokenHash: p.RefreshTokenHash,
		RefreshExpiresAt: p.RefreshExpiresAt,
		LastIP:           p.LastIP,
		LastSeenAt:       nowMs,
		CreatedAt:        nowMs,
		RevokedAt:        nil,
	}
	devMap[devID] = created
	copied := cloneDevice(*created)
	return &copied, nil
}

func (r *MemoryRepo) RotateRefreshToken(ctx context.Context, p RotateRefreshParams) (*Device, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	uid, ok := parseLookupUserID(p.UserID)
	if !ok {
		return nil, ErrUserNotFound
	}
	devID := strings.TrimSpace(p.DeviceID)
	if devID == "" || p.OldTokenHash == "" || p.NewTokenHash == "" || p.NewExpiresAt <= 0 {
		return nil, fmt.Errorf("%w: invalid rotate refresh token parameters", ErrInvalidInput)
	}
	nowMs := resolveNowMs(p.NowMs)

	unlock := r.lockUser(uid)
	defer unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	u, exists := r.users[uid]
	if !exists {
		return nil, ErrUserNotFound
	}
	if u.IsDisabled {
		return nil, ErrUserDisabled
	}

	dev, found := r.devices[uid][devID]
	if !found {
		return nil, ErrInvalidRefreshToken
	}
	if dev.RevokedAt != nil {
		return nil, ErrDeviceRevoked
	}
	if dev.RefreshExpiresAt <= nowMs || dev.RefreshTokenHash == "" {
		return nil, ErrInvalidRefreshToken
	}
	if subtle.ConstantTimeCompare([]byte(dev.RefreshTokenHash), []byte(p.OldTokenHash)) != 1 {
		return nil, ErrInvalidRefreshToken
	}

	dev.RefreshTokenHash = p.NewTokenHash
	dev.RefreshExpiresAt = p.NewExpiresAt
	dev.LastSeenAt = nowMs
	if p.LastIP != "" {
		dev.LastIP = p.LastIP
	}
	copied := cloneDevice(*dev)
	return &copied, nil
}

func (r *MemoryRepo) ListActiveDevices(ctx context.Context, userID string) ([]Device, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	if _, exists := r.users[uid]; !exists {
		return nil, ErrUserNotFound
	}
	devMap := r.devices[uid]
	out := make([]Device, 0, len(devMap))
	for _, dev := range devMap {
		if dev.RevokedAt != nil {
			continue
		}
		out = append(out, cloneDevice(*dev))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].LastSeenAt != out[j].LastSeenAt {
			return out[i].LastSeenAt > out[j].LastSeenAt
		}
		return out[i].DeviceID < out[j].DeviceID
	})
	return out, nil
}

func (r *MemoryRepo) RenameDevice(ctx context.Context, userID, deviceID, newName string, nowMs int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return ErrUserNotFound
	}
	trimmedName := strings.TrimSpace(newName)
	devID := strings.TrimSpace(deviceID)
	if devID == "" || trimmedName == "" {
		return fmt.Errorf("%w: deviceID and newName must not be empty", ErrInvalidInput)
	}
	_ = resolveNowMs(nowMs)

	unlock := r.lockUser(uid)
	defer unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.users[uid]; !exists {
		return ErrUserNotFound
	}
	dev, found := r.devices[uid][devID]
	if !found || dev.RevokedAt != nil {
		return ErrDeviceNotFound
	}
	dev.DeviceName = trimmedName
	return nil
}

func (r *MemoryRepo) RevokeDevice(ctx context.Context, userID, deviceID string, nowMs int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return ErrUserNotFound
	}
	devID := strings.TrimSpace(deviceID)
	if devID == "" {
		return ErrDeviceNotFound
	}
	nowMs = resolveNowMs(nowMs)

	unlock := r.lockUser(uid)
	defer unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.users[uid]; !exists {
		return ErrUserNotFound
	}
	dev, found := r.devices[uid][devID]
	if !found {
		return ErrDeviceNotFound
	}
	if dev.RevokedAt == nil {
		revTs := nowMs
		dev.RevokedAt = &revTs
	}
	dev.RefreshTokenHash = ""
	dev.RefreshExpiresAt = 0
	return nil
}

func (r *MemoryRepo) GetDeviceAuthStatus(ctx context.Context, userID, deviceID string) (auth.DeviceStatus, error) {
	if err := ctx.Err(); err != nil {
		return auth.DeviceStatus{}, err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return auth.DeviceStatus{}, ErrUserNotFound
	}
	devID := strings.TrimSpace(deviceID)

	r.mu.RLock()
	defer r.mu.RUnlock()

	u, exists := r.users[uid]
	if !exists {
		return auth.DeviceStatus{}, ErrUserNotFound
	}
	dev, found := r.devices[uid][devID]
	devRevoked := !found || dev.RevokedAt != nil
	return auth.DeviceStatus{
		UserDisabled:  u.IsDisabled,
		DeviceRevoked: devRevoked,
	}, nil
}

func (r *MemoryRepo) GetVault(ctx context.Context, userID string) (syncproto.VaultMetadata, error) {
	if err := ctx.Err(); err != nil {
		return syncproto.VaultMetadata{}, err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return syncproto.VaultMetadata{}, ErrUserNotFound
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	if _, exists := r.users[uid]; !exists {
		return syncproto.VaultMetadata{}, ErrUserNotFound
	}
	v, ok := r.vaults[uid]
	if !ok {
		return syncproto.VaultMetadata{Initialized: false, VaultEpoch: 0}, nil
	}
	return cloneVaultMetadata(v.meta), nil
}

func (r *MemoryRepo) PutVault(ctx context.Context, userID string, req syncproto.PutVaultRequest, nowMs int64) (syncproto.VaultMetadata, error) {
	if err := ctx.Err(); err != nil {
		return syncproto.VaultMetadata{}, err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return syncproto.VaultMetadata{}, ErrUserNotFound
	}
	if len(req.VaultSalt) == 0 || len(req.WrappedVaultKey) == 0 || req.KDFTime <= 0 || req.KDFMemoryKB <= 0 || req.KDFThreads <= 0 {
		return syncproto.VaultMetadata{}, fmt.Errorf("%w: invalid vault parameters", ErrInvalidInput)
	}
	nowMs = resolveNowMs(nowMs)

	unlock := r.lockUser(uid)
	defer unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.users[uid]; !exists {
		return syncproto.VaultMetadata{}, ErrUserNotFound
	}

	existing, initialized := r.vaults[uid]
	if !initialized {
		if req.ExpectedEpoch != 0 {
			return syncproto.VaultMetadata{}, ErrVaultEpochMismatch
		}
		if req.KeyGen > 1 {
			return syncproto.VaultMetadata{}, fmt.Errorf("%w: initial vault keyGen must be 0 or 1", ErrInvalidInput)
		}
		if err := validateVaultWriteShape(req.KeyGen, req.VaultPubKey, req.WrappedVaultKey, req.WrappedChainKey); err != nil {
			return syncproto.VaultMetadata{}, err
		}
		meta := syncproto.VaultMetadata{
			Initialized:     true,
			VaultEpoch:      1,
			KeyGen:          req.KeyGen,
			VaultPubKey:     bytes.Clone(req.VaultPubKey),
			VaultSalt:       bytes.Clone(req.VaultSalt),
			KDFTime:         req.KDFTime,
			KDFMemoryKB:     req.KDFMemoryKB,
			KDFThreads:      req.KDFThreads,
			WrappedVaultKey: bytes.Clone(req.WrappedVaultKey),
			WrappedChainKey: bytes.Clone(req.WrappedChainKey),
		}
		r.vaults[uid] = &memVaultRecord{meta: meta, updatedAt: nowMs}
		return cloneVaultMetadata(meta), nil
	}

	if req.ExpectedEpoch != existing.meta.VaultEpoch {
		return syncproto.VaultMetadata{}, ErrVaultEpochMismatch
	}
	effectiveKeyGen := existing.meta.KeyGen
	effectivePubKey := existing.meta.VaultPubKey
	effectiveWrappedCK := existing.meta.WrappedChainKey
	if existing.meta.KeyGen > 0 {
		// v2 前向安全保险库改密时保持当前公钥与当前棘轮封装 ChainKey 不变（禁止降级为 v1 或篡改公钥）
		if req.KeyGen != 0 && req.KeyGen != existing.meta.KeyGen {
			return syncproto.VaultMetadata{}, &StaleKeyGenError{CurrentKeyGen: existing.meta.KeyGen}
		}
		if len(req.VaultPubKey) > 0 && !bytes.Equal(req.VaultPubKey, existing.meta.VaultPubKey) {
			return syncproto.VaultMetadata{}, fmt.Errorf("%w: vault public key cannot change without reset", ErrInvalidInput)
		}
		if len(req.WrappedChainKey) > 0 {
			effectiveWrappedCK = req.WrappedChainKey
		}
	} else if req.KeyGen > 0 {
		effectiveKeyGen = req.KeyGen
		effectivePubKey = req.VaultPubKey
		effectiveWrappedCK = req.WrappedChainKey
	}
	if err := validateVaultWriteShape(effectiveKeyGen, effectivePubKey, req.WrappedVaultKey, effectiveWrappedCK); err != nil {
		return syncproto.VaultMetadata{}, err
	}

	meta := syncproto.VaultMetadata{
		Initialized:     true,
		VaultEpoch:      existing.meta.VaultEpoch,
		KeyGen:          effectiveKeyGen,
		VaultPubKey:     bytes.Clone(effectivePubKey),
		VaultSalt:       bytes.Clone(req.VaultSalt),
		KDFTime:         req.KDFTime,
		KDFMemoryKB:     req.KDFMemoryKB,
		KDFThreads:      req.KDFThreads,
		WrappedVaultKey: bytes.Clone(req.WrappedVaultKey),
		WrappedChainKey: bytes.Clone(effectiveWrappedCK),
	}
	existing.meta = meta
	existing.updatedAt = nowMs
	return cloneVaultMetadata(meta), nil
}

func (r *MemoryRepo) ResetVault(ctx context.Context, userID string, req syncproto.ResetVaultRequest, nowMs int64) (*ResetVaultResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	if len(req.VaultSalt) == 0 || len(req.WrappedVaultKey) == 0 || req.KDFTime <= 0 || req.KDFMemoryKB <= 0 || req.KDFThreads <= 0 {
		return nil, fmt.Errorf("%w: invalid reset vault parameters", ErrInvalidInput)
	}
	if req.KeyGen > 1 {
		return nil, fmt.Errorf("%w: reset vault initial keyGen must be 0 or 1", ErrInvalidInput)
	}
	if err := validateVaultWriteShape(req.KeyGen, req.VaultPubKey, req.WrappedVaultKey, req.WrappedChainKey); err != nil {
		return nil, err
	}
	nowMs = resolveNowMs(nowMs)

	unlock := r.lockUser(uid)
	defer unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	u, exists := r.users[uid]
	if !exists {
		return nil, ErrUserNotFound
	}

	currentEpoch := 0
	if existing, ok := r.vaults[uid]; ok {
		currentEpoch = existing.meta.VaultEpoch
	}
	if req.ExpectedEpoch != currentEpoch {
		return nil, ErrVaultEpochMismatch
	}
	newEpoch := currentEpoch + 1

	var deletedS3Keys []string
	if blobMap := r.blobs[uid]; len(blobMap) > 0 {
		deletedS3Keys = make([]string, 0, len(blobMap))
		for _, b := range blobMap {
			if b.S3Key != "" {
				deletedS3Keys = append(deletedS3Keys, b.S3Key)
			}
		}
	}
	delete(r.blobs, uid)
	delete(r.entities, uid)
	u.UsedBytes = 0
	u.UpdatedAt = nowMs

	meta := syncproto.VaultMetadata{
		Initialized:     true,
		VaultEpoch:      newEpoch,
		KeyGen:          req.KeyGen,
		VaultPubKey:     bytes.Clone(req.VaultPubKey),
		VaultSalt:       bytes.Clone(req.VaultSalt),
		KDFTime:         req.KDFTime,
		KDFMemoryKB:     req.KDFMemoryKB,
		KDFThreads:      req.KDFThreads,
		WrappedVaultKey: bytes.Clone(req.WrappedVaultKey),
		WrappedChainKey: bytes.Clone(req.WrappedChainKey),
	}
	r.vaults[uid] = &memVaultRecord{meta: meta, updatedAt: nowMs}

	return &ResetVaultResult{
		Vault:         cloneVaultMetadata(meta),
		DeletedS3Keys: deletedS3Keys,
	}, nil
}

func (r *MemoryRepo) GetRatchetHeaders(ctx context.Context, userID string, vaultEpoch int) (*syncproto.RatchetHeadersResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	if _, exists := r.users[uid]; !exists {
		return nil, ErrUserNotFound
	}
	v, initialized := r.vaults[uid]
	if !initialized || v.meta.VaultEpoch != vaultEpoch {
		return nil, ErrVaultEpochMismatch
	}
	if v.meta.KeyGen < 1 {
		return nil, fmt.Errorf("%w: vault is not forward-secure v2", ErrInvalidInput)
	}

	entMap := r.entities[uid]
	headers := make([]syncproto.RatchetEntityHeader, 0, len(entMap))
	for _, ent := range entMap {
		if ent.DeletedAt != nil {
			continue
		}
		hdr, _, bodySHA, _, splitErr := crypto.SplitEntityEnvelopeV2(ent.Ciphertext)
		if splitErr != nil {
			return nil, fmt.Errorf("%w: corrupt v2 entity envelope (%s/%s)", ErrInvalidInput, ent.EntityType, ent.EntityID)
		}
		headers = append(headers, syncproto.RatchetEntityHeader{
			EntityType: ent.EntityType,
			EntityID:   ent.EntityID,
			ServerSeq:  ent.ServerSeq,
			DekWrap:    hdr,
			BodySHA256: bodySHA,
		})
	}
	sort.Slice(headers, func(i, j int) bool {
		if headers[i].EntityType != headers[j].EntityType {
			return headers[i].EntityType < headers[j].EntityType
		}
		return headers[i].EntityID < headers[j].EntityID
	})

	return &syncproto.RatchetHeadersResponse{
		VaultEpoch: v.meta.VaultEpoch,
		KeyGen:     v.meta.KeyGen,
		Items:      headers,
	}, nil
}

func (r *MemoryRepo) RatchetVault(ctx context.Context, userID string, req syncproto.RatchetVaultRequest, nowMs int64) (syncproto.VaultMetadata, error) {
	if err := ctx.Err(); err != nil {
		return syncproto.VaultMetadata{}, err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return syncproto.VaultMetadata{}, ErrUserNotFound
	}
	if req.ExpectedKeyGen < 1 || req.NewKeyGen != req.ExpectedKeyGen+1 {
		return syncproto.VaultMetadata{}, fmt.Errorf("%w: newKeyGen must equal expectedKeyGen + 1", ErrInvalidInput)
	}
	if len(req.WrappedChainKey) != crypto.WrappedChainKeyLen || req.WrappedChainKey[0] != crypto.CipherVersionV2 {
		return syncproto.VaultMetadata{}, fmt.Errorf("%w: invalid wrappedChainKey", ErrInvalidInput)
	}
	nowMs = resolveNowMs(nowMs)

	seenUpd := make(map[entityKey]syncproto.RatchetEntityUpdate, len(req.Items))
	for _, upd := range req.Items {
		if !isValidEntityType(upd.EntityType) || strings.TrimSpace(upd.EntityID) == "" || upd.ExpectedSeq <= 0 {
			return syncproto.VaultMetadata{}, fmt.Errorf("%w: invalid ratchet entity update", ErrInvalidInput)
		}
		if len(upd.NewDekWrap) != crypto.EntityHeaderLenV2 {
			return syncproto.VaultMetadata{}, fmt.Errorf("%w: newDekWrap must be %d bytes", ErrInvalidInput, crypto.EntityHeaderLenV2)
		}
		_, hdrGen, err := crypto.InspectEntityHeaderV2(upd.NewDekWrap)
		if err != nil || hdrGen != req.NewKeyGen {
			return syncproto.VaultMetadata{}, fmt.Errorf("%w: newDekWrap keyGen mismatch", ErrInvalidInput)
		}
		ek := entityKey{entityType: upd.EntityType, entityID: upd.EntityID}
		if _, dup := seenUpd[ek]; dup {
			return syncproto.VaultMetadata{}, fmt.Errorf("%w: duplicate ratchet entity update", ErrInvalidInput)
		}
		seenUpd[ek] = upd
	}

	unlock := r.lockUser(uid)
	defer unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.users[uid]; !exists {
		return syncproto.VaultMetadata{}, ErrUserNotFound
	}
	v, initialized := r.vaults[uid]
	if !initialized || v.meta.VaultEpoch != req.VaultEpoch {
		return syncproto.VaultMetadata{}, ErrVaultEpochMismatch
	}
	if v.meta.KeyGen < 1 {
		return syncproto.VaultMetadata{}, fmt.Errorf("%w: vault is not forward-secure v2", ErrInvalidInput)
	}
	if v.meta.KeyGen != req.ExpectedKeyGen {
		return syncproto.VaultMetadata{}, &StaleKeyGenError{CurrentKeyGen: v.meta.KeyGen}
	}

	entMap := r.entities[uid]
	aliveCount := 0
	for ek, ent := range entMap {
		if ent.DeletedAt != nil {
			continue
		}
		aliveCount++
		upd, ok := seenUpd[ek]
		if !ok || upd.ExpectedSeq != ent.ServerSeq {
			return syncproto.VaultMetadata{}, ErrRatchetConflict
		}
		if len(ent.Ciphertext) < crypto.EntityHeaderLenV2+crypto.EntityMinBodyLenV2 {
			return syncproto.VaultMetadata{}, ErrRatchetConflict
		}
	}
	if aliveCount != len(seenUpd) {
		return syncproto.VaultMetadata{}, ErrRatchetConflict
	}

	for ek, upd := range seenUpd {
		ent := entMap[ek]
		newCT := make([]byte, len(ent.Ciphertext))
		copy(newCT[:crypto.EntityHeaderLenV2], upd.NewDekWrap)
		copy(newCT[crypto.EntityHeaderLenV2:], ent.Ciphertext[crypto.EntityHeaderLenV2:])
		ent.Ciphertext = newCT
	}

	v.meta.KeyGen = req.NewKeyGen
	v.meta.WrappedChainKey = bytes.Clone(req.WrappedChainKey)
	v.updatedAt = nowMs
	return cloneVaultMetadata(v.meta), nil
}

func (r *MemoryRepo) PrepareBlobUploads(
	ctx context.Context,
	userID string,
	vaultEpoch int,
	items []syncproto.PresignUploadItem,
	nowMs int64,
) (*PrepareBlobsResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	nowMs = resolveNowMs(nowMs)

	seenInReq := make(map[string]syncproto.PresignUploadItem, len(items))
	uniqueOrder := make([]string, 0, len(items))
	for _, it := range items {
		if !isValidBlobID(it.BlobID) || !isValidBlobKind(it.Kind) || it.CipherBytes <= 0 {
			return nil, fmt.Errorf("%w: invalid blob upload item %q", ErrInvalidInput, it.BlobID)
		}
		if prev, dup := seenInReq[it.BlobID]; dup {
			if prev.Kind != it.Kind || prev.CipherBytes != it.CipherBytes {
				return nil, fmt.Errorf("%w: conflicting duplicate blobId %q in batch", ErrInvalidInput, it.BlobID)
			}
			continue
		}
		seenInReq[it.BlobID] = it
		uniqueOrder = append(uniqueOrder, it.BlobID)
	}

	unlock := r.lockUser(uid)
	defer unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	u, exists := r.users[uid]
	if !exists {
		return nil, ErrUserNotFound
	}
	v, initialized := r.vaults[uid]
	if !initialized || v.meta.VaultEpoch != vaultEpoch {
		return nil, ErrVaultEpochMismatch
	}

	if len(items) == 0 {
		return &PrepareBlobsResult{
			Items:      []PreparedBlobItem{},
			UsedBytes:  u.UsedBytes,
			QuotaBytes: u.QuotaBytes,
		}, nil
	}

	blobMap := r.blobs[uid]
	if blobMap == nil {
		blobMap = make(map[string]*SyncBlob)
		r.blobs[uid] = blobMap
	}

	activePendingCutoff := nowMs - PendingQuotaWindow.Milliseconds()

	var otherActivePendingBytes int64
	for bid, b := range blobMap {
		if b.Status == BlobStatusPending && b.UpdatedAt > activePendingCutoff {
			if _, inReq := seenInReq[bid]; !inReq {
				nextPending, ok := addInt64Checked(otherActivePendingBytes, b.CipherBytes)
				if !ok {
					return nil, ErrQuotaExceeded
				}
				otherActivePendingBytes = nextPending
			}
		}
	}

	var batchUploadBytes int64
	var staleReadyReclaim int64
	for _, bid := range uniqueOrder {
		reqItem := seenInReq[bid]
		existing, found := blobMap[bid]
		if found && existing.Status == BlobStatusReady && existing.VaultEpoch == vaultEpoch {
			continue
		}
		if found && existing.Status == BlobStatusReady && existing.VaultEpoch != vaultEpoch {
			if nextReclaim, ok := addInt64Checked(staleReadyReclaim, existing.CipherBytes); ok {
				staleReadyReclaim = nextReclaim
			} else {
				staleReadyReclaim = math.MaxInt64
			}
		}
		if reqItem.CipherBytes > u.QuotaBytes {
			return nil, ErrQuotaExceeded
		}
		nextBatch, ok := addInt64Checked(batchUploadBytes, reqItem.CipherBytes)
		if !ok {
			return nil, ErrQuotaExceeded
		}
		batchUploadBytes = nextBatch
	}

	effectiveUsed := max(0, u.UsedBytes-staleReadyReclaim)
	if exceedsQuota(u.QuotaBytes, effectiveUsed, otherActivePendingBytes, batchUploadBytes) {
		return nil, ErrQuotaExceeded
	}

	if staleReadyReclaim > 0 {
		u.UsedBytes = effectiveUsed
		u.UpdatedAt = nowMs
	}

	preparedByID := make(map[string]PreparedBlobItem, len(uniqueOrder))
	var replacedS3Keys []string

	for _, bid := range uniqueOrder {
		reqItem := seenInReq[bid]
		existing, found := blobMap[bid]

		if found && existing.Status == BlobStatusReady && existing.VaultEpoch == vaultEpoch {
			existing.UpdatedAt = nowMs
			preparedByID[bid] = PreparedBlobItem{
				BlobID:      bid,
				Kind:        existing.Kind,
				CipherBytes: existing.CipherBytes,
				Exists:      true,
				S3Key:       existing.S3Key,
			}
			continue
		}

		if found &&
			existing.Status == BlobStatusPending &&
			existing.UpdatedAt > activePendingCutoff &&
			existing.VaultEpoch == vaultEpoch &&
			existing.Kind == reqItem.Kind &&
			existing.CipherBytes == reqItem.CipherBytes {
			existing.UpdatedAt = nowMs
			preparedByID[bid] = PreparedBlobItem{
				BlobID:      bid,
				Kind:        reqItem.Kind,
				CipherBytes: reqItem.CipherBytes,
				Exists:      false,
				S3Key:       existing.S3Key,
			}
			continue
		}

		newKey := buildUploadS3Key(uid, vaultEpoch, reqItem.Kind, bid)
		createdAt := nowMs
		if found {
			createdAt = existing.CreatedAt
			if existing.S3Key != "" {
				replacedS3Keys = append(replacedS3Keys, existing.S3Key)
			}
		}
		blobMap[bid] = &SyncBlob{
			UserID:      uid,
			BlobID:      bid,
			VaultEpoch:  vaultEpoch,
			Kind:        reqItem.Kind,
			CipherBytes: reqItem.CipherBytes,
			S3Key:       newKey,
			Status:      BlobStatusPending,
			CreatedAt:   createdAt,
			UpdatedAt:   nowMs,
		}
		preparedByID[bid] = PreparedBlobItem{
			BlobID:      bid,
			Kind:        reqItem.Kind,
			CipherBytes: reqItem.CipherBytes,
			Exists:      false,
			S3Key:       newKey,
		}
	}

	outItems := make([]PreparedBlobItem, len(items))
	for i, it := range items {
		outItems[i] = preparedByID[it.BlobID]
	}

	return &PrepareBlobsResult{
		Items:          outItems,
		ReplacedS3Keys: replacedS3Keys,
		UsedBytes:      u.UsedBytes,
		QuotaBytes:     u.QuotaBytes,
	}, nil
}

func (r *MemoryRepo) GetBlobsByIDs(ctx context.Context, userID string, vaultEpoch int, blobIDs []string) ([]SyncBlob, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	deduped := dedupeNonEmptyStrings(blobIDs)

	r.mu.RLock()
	defer r.mu.RUnlock()

	if _, exists := r.users[uid]; !exists {
		return nil, ErrUserNotFound
	}
	v, initialized := r.vaults[uid]
	if !initialized || v.meta.VaultEpoch != vaultEpoch {
		return nil, ErrVaultEpochMismatch
	}

	blobMap := r.blobs[uid]
	out := make([]SyncBlob, 0, len(deduped))
	for _, bid := range deduped {
		if b, found := blobMap[bid]; found && b.VaultEpoch == vaultEpoch {
			out = append(out, cloneSyncBlob(*b))
		}
	}
	return out, nil
}

func (r *MemoryRepo) DeletePendingBlob(ctx context.Context, userID, blobID, s3Key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return ErrUserNotFound
	}
	if blobID == "" || s3Key == "" {
		return nil
	}

	unlock := r.lockUser(uid)
	defer unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	if blobMap := r.blobs[uid]; blobMap != nil {
		if b, found := blobMap[blobID]; found && b.Status == BlobStatusPending && b.S3Key == s3Key {
			delete(blobMap, blobID)
		}
	}
	return nil
}

func (r *MemoryRepo) ConfirmBlobUploads(
	ctx context.Context,
	userID string,
	vaultEpoch int,
	blobIDs []string,
	nowMs int64,
) (*ConfirmBlobsResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	nowMs = resolveNowMs(nowMs)
	deduped := dedupeNonEmptyStrings(blobIDs)

	unlock := r.lockUser(uid)
	defer unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	u, exists := r.users[uid]
	if !exists {
		return nil, ErrUserNotFound
	}
	v, initialized := r.vaults[uid]
	if !initialized || v.meta.VaultEpoch != vaultEpoch {
		return nil, ErrVaultEpochMismatch
	}
	if len(deduped) == 0 {
		return &ConfirmBlobsResult{UsedBytes: u.UsedBytes, QuotaBytes: u.QuotaBytes}, nil
	}

	blobMap := r.blobs[uid]
	missing := make(map[string]struct{})
	var addedBytes int64
	addedOverflow := false
	for _, bid := range deduped {
		b, found := blobMap[bid]
		if !found || b.VaultEpoch != vaultEpoch {
			missing[bid] = struct{}{}
			continue
		}
		if b.Status == BlobStatusPending {
			if b.CipherBytes > u.QuotaBytes {
				addedOverflow = true
			} else if nextAdded, ok := addInt64Checked(addedBytes, b.CipherBytes); ok {
				addedBytes = nextAdded
			} else {
				addedOverflow = true
			}
		}
	}
	if len(missing) > 0 {
		return nil, &MissingBlobsError{MissingBlobIDs: sortedKeys(missing)}
	}
	if addedOverflow {
		return nil, ErrQuotaExceeded
	}
	var newUsedBytes int64
	if addedBytes > 0 {
		sumUsed, ok := addInt64Checked(u.UsedBytes, addedBytes)
		if !ok || sumUsed > u.QuotaBytes {
			return nil, ErrQuotaExceeded
		}
		newUsedBytes = sumUsed
	}

	for _, bid := range deduped {
		b := blobMap[bid]
		if b.Status == BlobStatusPending {
			b.Status = BlobStatusReady
			b.UpdatedAt = nowMs
		}
	}
	if addedBytes > 0 {
		u.UsedBytes = newUsedBytes
		u.UpdatedAt = nowMs
	}

	return &ConfirmBlobsResult{
		UsedBytes:  u.UsedBytes,
		QuotaBytes: u.QuotaBytes,
	}, nil
}

func (r *MemoryRepo) GetDownloadBlobs(ctx context.Context, userID string, vaultEpoch int, blobIDs []string) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	deduped := dedupeNonEmptyStrings(blobIDs)

	r.mu.RLock()
	defer r.mu.RUnlock()

	if _, exists := r.users[uid]; !exists {
		return nil, ErrUserNotFound
	}
	v, initialized := r.vaults[uid]
	if !initialized || v.meta.VaultEpoch != vaultEpoch {
		return nil, ErrVaultEpochMismatch
	}

	blobMap := r.blobs[uid]
	out := make(map[string]string, len(deduped))
	for _, bid := range deduped {
		if b, found := blobMap[bid]; found && b.Status == BlobStatusReady && b.VaultEpoch == vaultEpoch {
			out[bid] = b.S3Key
		}
	}
	return out, nil
}

func (r *MemoryRepo) PushEntities(
	ctx context.Context,
	userID, originDeviceID string,
	vaultEpoch int,
	items []syncproto.PushEntityItem,
) (*PushResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	devID := strings.TrimSpace(originDeviceID)
	if devID == "" {
		return nil, fmt.Errorf("%w: originDeviceID is required", ErrInvalidInput)
	}

	requiredBlobs := make(map[string]struct{})
	for _, it := range items {
		if !isValidEntityType(it.EntityType) || strings.TrimSpace(it.EntityID) == "" {
			return nil, fmt.Errorf("%w: invalid entity (%q, %q)", ErrInvalidInput, it.EntityType, it.EntityID)
		}
		if it.DeletedAt == nil {
			for _, bid := range it.BlobIDs {
				if !isValidBlobID(bid) {
					return nil, fmt.Errorf("%w: invalid blobId %q in entity %q", ErrInvalidInput, bid, it.EntityID)
				}
				requiredBlobs[bid] = struct{}{}
			}
		}
	}

	unlock := r.lockUser(uid)
	defer unlock()

	r.mu.Lock()
	defer r.mu.Unlock()

	u, exists := r.users[uid]
	if !exists {
		return nil, ErrUserNotFound
	}
	v, initialized := r.vaults[uid]
	if !initialized || v.meta.VaultEpoch != vaultEpoch {
		return nil, ErrVaultEpochMismatch
	}
	if v.meta.KeyGen >= 1 {
		for _, it := range items {
			if it.DeletedAt != nil {
				continue
			}
			_, _, _, itemGen, splitErr := crypto.SplitEntityEnvelopeV2(it.Ciphertext)
			if splitErr != nil {
				return nil, &StaleKeyGenError{CurrentKeyGen: v.meta.KeyGen}
			}
			if itemGen != v.meta.KeyGen {
				return nil, &StaleKeyGenError{CurrentKeyGen: v.meta.KeyGen}
			}
		}
	}

	if len(requiredBlobs) > 0 {
		blobMap := r.blobs[uid]
		missing := make(map[string]struct{})
		for bid := range requiredBlobs {
			b, found := blobMap[bid]
			if !found || b.Status != BlobStatusReady || b.VaultEpoch != vaultEpoch {
				missing[bid] = struct{}{}
			}
		}
		if len(missing) > 0 {
			return nil, &MissingBlobsError{MissingBlobIDs: sortedKeys(missing)}
		}
	}

	entMap := r.entities[uid]
	if entMap == nil {
		entMap = make(map[entityKey]*syncproto.SyncEntity)
		r.entities[uid] = entMap
	}

	var maxSeq int64
	var conflicts []syncproto.SyncEntity

	for _, it := range items {
		ek := entityKey{entityType: it.EntityType, entityID: it.EntityID}
		existing, found := entMap[ek]
		if found && !pushWins(it, devID, existing.ClientUpdatedAt, existing.OriginDeviceID, existing.ServerSeq) {
			conflicts = append(conflicts, cloneSyncEntity(*existing))
			continue
		}

		r.globalSeq++
		seq := r.globalSeq
		maxSeq = seq

		var cipherCopy []byte
		var blobIDsCopy []string
		var delCopy *int64
		if it.DeletedAt != nil {
			delCopy = cloneInt64Ptr(it.DeletedAt)
		} else {
			if len(it.Ciphertext) > 0 {
				cipherCopy = bytes.Clone(it.Ciphertext)
			}
			deduped := dedupeNonEmptyStrings(it.BlobIDs)
			if len(deduped) > 0 {
				blobIDsCopy = deduped
			}
		}

		entMap[ek] = &syncproto.SyncEntity{
			EntityType:      it.EntityType,
			EntityID:        it.EntityID,
			VaultEpoch:      vaultEpoch,
			Ciphertext:      cipherCopy,
			BlobIDs:         blobIDsCopy,
			ClientUpdatedAt: it.ClientUpdatedAt,
			DeletedAt:       delCopy,
			OriginDeviceID:  devID,
			ServerSeq:       seq,
		}
	}

	return &PushResult{
		MaxSeq:     maxSeq,
		Conflicts:  conflicts,
		UsedBytes:  u.UsedBytes,
		QuotaBytes: u.QuotaBytes,
	}, nil
}

func (r *MemoryRepo) PullChanges(
	ctx context.Context,
	userID string,
	vaultEpoch int,
	afterSeq int64,
	limit int,
	opts syncproto.PullOptions,
) (*PullResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	uid, ok := parseLookupUserID(userID)
	if !ok {
		return nil, ErrUserNotFound
	}
	if afterSeq < 0 {
		afterSeq = 0
	}
	limit = normalizePullLimit(limit)
	excludeDev := strings.TrimSpace(opts.ExcludeDeviceID)

	r.mu.RLock()
	defer r.mu.RUnlock()

	u, exists := r.users[uid]
	if !exists {
		return nil, ErrUserNotFound
	}
	v, initialized := r.vaults[uid]
	if !initialized || v.meta.VaultEpoch != vaultEpoch {
		return nil, ErrVaultEpochMismatch
	}

	entMap := r.entities[uid]
	var highSeq int64
	for _, ent := range entMap {
		if ent.ServerSeq > highSeq {
			highSeq = ent.ServerSeq
		}
	}

	minRetained := r.minRetainedSeq
	if opts.Snapshot == "" && afterSeq > 0 && afterSeq < minRetained {
		return &PullResult{
			Items:          []syncproto.SyncEntity{},
			ResetRequired:  true,
			MinRetainedSeq: minRetained,
			HighSeq:        highSeq,
			KeyGen:         v.meta.KeyGen,
			UsedBytes:      u.UsedBytes,
			QuotaBytes:     u.QuotaBytes,
		}, nil
	}

	filterSelf := afterSeq > 0 && excludeDev != ""
	matched := make([]syncproto.SyncEntity, 0)
	for _, ent := range entMap {
		if ent.ServerSeq <= afterSeq || ent.ServerSeq > highSeq {
			continue
		}
		if opts.Snapshot == syncproto.SnapshotPhrases && ent.EntityType != syncproto.EntityTypePhraseGroup && ent.EntityType != syncproto.EntityTypePhraseSlot {
			continue
		}
		if filterSelf && ent.OriginDeviceID == excludeDev {
			continue
		}
		matched = append(matched, cloneSyncEntity(*ent))
	}
	sort.Slice(matched, func(i, j int) bool {
		return matched[i].ServerSeq < matched[j].ServerSeq
	})

	hasMore := len(matched) > limit
	if hasMore {
		matched = matched[:limit]
	}

	var nextSeq int64
	if hasMore {
		nextSeq = matched[len(matched)-1].ServerSeq
	} else {
		nextSeq = max(afterSeq, highSeq)
	}

	return &PullResult{
		Items:          matched,
		NextSeq:        nextSeq,
		HasMore:        hasMore,
		ResetRequired:  false,
		MinRetainedSeq: minRetained,
		HighSeq:        highSeq,
		KeyGen:         v.meta.KeyGen,
		UsedBytes:      u.UsedBytes,
		QuotaBytes:     u.QuotaBytes,
	}, nil
}

func (r *MemoryRepo) RunGarbageCollection(ctx context.Context, p GCParams) (*GCResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	nowMs, pendingCutoff, readyCutoff, tombstoneCutoff := normalizeGCParams(p)

	r.mu.RLock()
	userIDs := make([]string, 0, len(r.users))
	for uid := range r.users {
		userIDs = append(userIDs, uid)
	}
	r.mu.RUnlock()

	res := &GCResult{}

	for _, uid := range userIDs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		unlock := r.lockUser(uid)
		r.mu.Lock()

		u, exists := r.users[uid]
		if !exists {
			r.mu.Unlock()
			unlock()
			continue
		}

		entMap := r.entities[uid]
		blobMap := r.blobs[uid]

		var maxPurgedSeq int64

		// 1. 清理超期软删除墓碑
		for ek, ent := range entMap {
			if ent.DeletedAt != nil && *ent.DeletedAt < tombstoneCutoff {
				if ent.ServerSeq > maxPurgedSeq {
					maxPurgedSeq = ent.ServerSeq
				}
				delete(entMap, ek)
				res.PurgedTombstoneCount++
			}
		}

		// 2. 清理指向已不存在或已软删父实体的存活孤儿 collection_item
		for ek, ent := range entMap {
			if ent.EntityType != syncproto.EntityTypeCollectionItem || ent.DeletedAt != nil {
				continue
			}
			colID, itemID, ok := syncproto.SplitCollectionItemEntityID(ent.EntityID)
			if !ok {
				if ent.ServerSeq > maxPurgedSeq {
					maxPurgedSeq = ent.ServerSeq
				}
				delete(entMap, ek)
				res.OrphanLinkCount++
				continue
			}
			colEnt, colFound := entMap[entityKey{entityType: syncproto.EntityTypeCollection, entityID: colID}]
			itmEnt, itmFound := entMap[entityKey{entityType: syncproto.EntityTypeClipItem, entityID: itemID}]
			if !colFound || colEnt.DeletedAt != nil || !itmFound || itmEnt.DeletedAt != nil {
				if ent.ServerSeq > maxPurgedSeq {
					maxPurgedSeq = ent.ServerSeq
				}
				delete(entMap, ek)
				res.OrphanLinkCount++
			}
		}

		if maxPurgedSeq > r.minRetainedSeq {
			r.minRetainedSeq = maxPurgedSeq
		}

		// 3. 汇总该用户当前所有存活实体引用的 blob_ids
		referencedBlobs := make(map[string]struct{})
		for _, ent := range entMap {
			if ent.DeletedAt != nil {
				continue
			}
			for _, bid := range ent.BlobIDs {
				referencedBlobs[bid] = struct{}{}
			}
		}

		// 4. 清理 2h 超时 pending 与 24h 无引用 ready Blob 并归还配额
		var userReclaimed int64
		for bid, b := range blobMap {
			switch b.Status {
			case BlobStatusPending:
				if b.UpdatedAt < pendingCutoff {
					if b.S3Key != "" {
						res.DeletedS3Keys = append(res.DeletedS3Keys, b.S3Key)
					}
					delete(blobMap, bid)
					res.ExpiredPendingCount++
				}
			case BlobStatusReady:
				if b.UpdatedAt < readyCutoff {
					if _, ref := referencedBlobs[bid]; !ref {
						if b.S3Key != "" {
							res.DeletedS3Keys = append(res.DeletedS3Keys, b.S3Key)
						}
						if nextReclaimed, ok := addInt64Checked(userReclaimed, b.CipherBytes); ok {
							userReclaimed = nextReclaimed
						} else {
							userReclaimed = math.MaxInt64
						}
						delete(blobMap, bid)
						res.OrphanBlobCount++
					}
				}
			}
		}

		if userReclaimed > 0 {
			u.UsedBytes = max(0, u.UsedBytes-userReclaimed)
			u.UpdatedAt = nowMs
			if nextTotal, ok := addInt64Checked(res.ReclaimedBytes, userReclaimed); ok {
				res.ReclaimedBytes = nextTotal
			} else {
				res.ReclaimedBytes = math.MaxInt64
			}
		}

		r.mu.Unlock()
		unlock()
	}

	r.mu.RLock()
	res.MinRetainedSeq = r.minRetainedSeq
	r.mu.RUnlock()

	return res, nil
}

func (r *MemoryRepo) GetMinRetainedSeq(ctx context.Context) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.minRetainedSeq, nil
}
