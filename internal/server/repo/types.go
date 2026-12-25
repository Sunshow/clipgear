package repo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"clipgear/internal/server/auth"
	"clipgear/pkg/crypto"
	"clipgear/pkg/syncproto"
)

// 仓储层领域错误定义
var (
	ErrInvalidInput        = errors.New("invalid repository input")
	ErrUserNotFound        = errors.New("user not found")
	ErrUsernameTaken       = errors.New("username already taken")
	ErrUserDisabled        = errors.New("user is disabled")
	ErrInvalidInviteCode   = errors.New("invalid or expired invite code")
	ErrInviteCodeExists    = errors.New("invite code already exists")
	ErrDeviceNotFound      = errors.New("device not found")
	ErrDeviceRevoked       = errors.New("device is revoked")
	ErrInvalidRefreshToken = errors.New("invalid or expired refresh token")
	ErrVaultEpochMismatch  = errors.New("vault epoch mismatch")
	ErrVaultKeyGenStale    = errors.New("vault ratchet key generation is stale")
	ErrRatchetConflict     = errors.New("vault ratchet entity snapshot conflict")
	ErrQuotaExceeded       = errors.New("storage quota exceeded")
	ErrMissingBlob         = errors.New("referenced blob missing or not ready")
)

// StaleKeyGenError 携带服务端当前活跃棘轮代数，并通过 Unwrap 兼容 errors.Is(err, ErrVaultKeyGenStale)。
type StaleKeyGenError struct {
	CurrentKeyGen int
}

func (e *StaleKeyGenError) Error() string {
	return fmt.Sprintf("%s (current keyGen=%d)", ErrVaultKeyGenStale.Error(), e.CurrentKeyGen)
}

func (e *StaleKeyGenError) Unwrap() error {
	return ErrVaultKeyGenStale
}

// MissingBlobsError 携带缺失或未就绪的 blob_id 列表，并通过 Unwrap 兼容 errors.Is(err, ErrMissingBlob)。
type MissingBlobsError struct {
	MissingBlobIDs []string
}

func (e *MissingBlobsError) Error() string {
	return fmt.Sprintf("%s: %s", ErrMissingBlob.Error(), strings.Join(e.MissingBlobIDs, ","))
}

func (e *MissingBlobsError) Unwrap() error {
	return ErrMissingBlob
}

// Blob 状态与默认维护窗口常量
const (
	BlobStatusPending = "pending"
	BlobStatusReady   = "ready"

	PendingQuotaWindow            = 15 * time.Minute
	DefaultPendingTimeout         = 2 * time.Hour
	DefaultOrphanBlobGrace        = 24 * time.Hour
	DefaultTombstoneRetentionDays = 60
)

// User 对应 users 表记录。
type User struct {
	ID           string
	Username     string
	PasswordHash string
	QuotaBytes   int64
	UsedBytes    int64
	IsDisabled   bool
	CreatedAt    int64
	UpdatedAt    int64
}

// InviteCode 对应 invite_codes 表记录。
type InviteCode struct {
	Code      string
	MaxUses   int
	UsedCount int
	ExpiresAt *int64
	CreatedAt int64
}

// Device 对应 user_devices 表记录。
type Device struct {
	UserID           string
	DeviceID         string
	DeviceName       string
	Platform         string
	RefreshTokenHash string
	RefreshExpiresAt int64
	LastIP           string
	LastSeenAt       int64
	CreatedAt        int64
	RevokedAt        *int64
}

// SyncBlob 对应 sync_blobs 表记录。
type SyncBlob struct {
	UserID      string
	BlobID      string
	VaultEpoch  int
	Kind        string
	CipherBytes int64
	S3Key       string
	Status      string
	CreatedAt   int64
	UpdatedAt   int64
}

// CreateUserParams 为直接创建用户（如 admin user create）的入参。
type CreateUserParams struct {
	ID           string
	Username     string
	PasswordHash string
	QuotaBytes   int64
	NowMs        int64
}

// UpsertDeviceParams 为登录或注册时创建/恢复激活设备会话的入参。
type UpsertDeviceParams struct {
	UserID           string
	DeviceID         string
	DeviceName       string
	Platform         string
	RefreshTokenHash string
	RefreshExpiresAt int64
	LastIP           string
	NowMs            int64
}

// RegisterUserParams 为客户端注册新账号并原子核销邀请码、建立首个设备会话的入参。
type RegisterUserParams struct {
	UserID        string
	Username      string
	PasswordHash  string
	QuotaBytes    int64
	ConsumeInvite bool
	InviteCode    string
	Device        UpsertDeviceParams
	NowMs         int64
}

// RotateRefreshParams 为轮换设备 RefreshToken 的入参。
type RotateRefreshParams struct {
	UserID       string
	DeviceID     string
	OldTokenHash string
	NewTokenHash string
	NewExpiresAt int64
	LastIP       string
	NowMs        int64
}

// ResetVaultResult 为重置零知识保险库后的返回结果（含待异步清理的旧 S3 Key）。
type ResetVaultResult struct {
	Vault         syncproto.VaultMetadata
	DeletedS3Keys []string
}

// PreparedBlobItem 为单个待直传加密对象的仓储层准备结果。
type PreparedBlobItem struct {
	BlobID      string
	Kind        string
	CipherBytes int64
	Exists      bool
	S3Key       string
}

// PrepareBlobsResult 为批量准备直传加密对象的返回结果。
type PrepareBlobsResult struct {
	Items          []PreparedBlobItem
	ReplacedS3Keys []string
	UsedBytes      int64
	QuotaBytes     int64
}

// ConfirmBlobsResult 为确认直传完成并结算用户存储配额的返回结果。
type ConfirmBlobsResult struct {
	UsedBytes  int64
	QuotaBytes int64
}

// PushResult 为增量推送实体的返回结果。
type PushResult struct {
	MaxSeq     int64
	Conflicts  []syncproto.SyncEntity
	UsedBytes  int64
	QuotaBytes int64
}

// ToProto 转换为 HTTP 响应 DTO。
func (r *PushResult) ToProto() syncproto.PushResponse {
	if r == nil {
		return syncproto.PushResponse{}
	}
	return syncproto.PushResponse{
		MaxSeq:     r.MaxSeq,
		Conflicts:  r.Conflicts,
		UsedBytes:  r.UsedBytes,
		QuotaBytes: r.QuotaBytes,
	}
}

// PullResult 为增量快照拉取的返回结果。
type PullResult struct {
	Items          []syncproto.SyncEntity
	NextSeq        int64
	HasMore        bool
	ResetRequired  bool
	MinRetainedSeq int64
	HighSeq        int64
	KeyGen         int
	UsedBytes      int64
	QuotaBytes     int64
}

// ToProto 转换为 HTTP 响应 DTO。
func (r *PullResult) ToProto() syncproto.PullResponse {
	if r == nil {
		return syncproto.PullResponse{}
	}
	return syncproto.PullResponse{
		Items:          r.Items,
		NextSeq:        r.NextSeq,
		HasMore:        r.HasMore,
		ResetRequired:  r.ResetRequired,
		MinRetainedSeq: r.MinRetainedSeq,
		HighSeq:        r.HighSeq,
		KeyGen:         r.KeyGen,
		UsedBytes:      r.UsedBytes,
		QuotaBytes:     r.QuotaBytes,
	}
}

// GCParams 配置后台垃圾回收参数。
type GCParams struct {
	NowMs                  int64
	PendingTimeout         time.Duration
	OrphanBlobGracePeriod  time.Duration
	TombstoneRetentionDays int
}

// GCResult 汇总单轮垃圾回收统计及需要从 S3 异步删除的对象 Key。
type GCResult struct {
	ExpiredPendingCount  int
	OrphanBlobCount      int
	ReclaimedBytes       int64
	DeletedS3Keys        []string
	OrphanLinkCount      int
	PurgedTombstoneCount int
	MinRetainedSeq       int64
}

// Repository 定义服务端数据持久化契约（由 MemoryRepo 与 PostgresRepo 严格等价实现）。
type Repository interface {
	Close() error

	// 邀请码管理
	CreateInviteCode(ctx context.Context, inv InviteCode) error
	GetInviteCode(ctx context.Context, code string) (*InviteCode, error)
	ConsumeInviteCode(ctx context.Context, code string, nowMs int64) error
	ListInviteCodes(ctx context.Context) ([]InviteCode, error)

	// 用户与运维管理
	CreateUser(ctx context.Context, p CreateUserParams) (*User, error)
	RegisterUser(ctx context.Context, p RegisterUserParams) (*User, *Device, error)
	GetUserByID(ctx context.Context, userID string) (*User, error)
	GetUserByUsername(ctx context.Context, username string) (*User, error)
	ListUsers(ctx context.Context) ([]User, error)
	SetUserQuota(ctx context.Context, userID string, quotaBytes int64, nowMs int64) (*User, error)
	SetUserDisabled(ctx context.Context, userID string, disabled bool, nowMs int64) (*User, error)

	// 设备与会话生命周期
	UpsertDeviceSession(ctx context.Context, p UpsertDeviceParams) (*Device, error)
	RotateRefreshToken(ctx context.Context, p RotateRefreshParams) (*Device, error)
	ListActiveDevices(ctx context.Context, userID string) ([]Device, error)
	RenameDevice(ctx context.Context, userID, deviceID, newName string, nowMs int64) error
	RevokeDevice(ctx context.Context, userID, deviceID string, nowMs int64) error
	GetDeviceAuthStatus(ctx context.Context, userID, deviceID string) (auth.DeviceStatus, error)

	// 零知识保险库元数据与前向安全棘轮演进
	GetVault(ctx context.Context, userID string) (syncproto.VaultMetadata, error)
	PutVault(ctx context.Context, userID string, req syncproto.PutVaultRequest, nowMs int64) (syncproto.VaultMetadata, error)
	ResetVault(ctx context.Context, userID string, req syncproto.ResetVaultRequest, nowMs int64) (*ResetVaultResult, error)
	GetRatchetHeaders(ctx context.Context, userID string, vaultEpoch int) (*syncproto.RatchetHeadersResponse, error)
	RatchetVault(ctx context.Context, userID string, req syncproto.RatchetVaultRequest, nowMs int64) (syncproto.VaultMetadata, error)

	// 两阶段加密 Blob 生命周期与配额管理
	PrepareBlobUploads(ctx context.Context, userID string, vaultEpoch int, items []syncproto.PresignUploadItem, nowMs int64) (*PrepareBlobsResult, error)
	GetBlobsByIDs(ctx context.Context, userID string, vaultEpoch int, blobIDs []string) ([]SyncBlob, error)
	DeletePendingBlob(ctx context.Context, userID, blobID, s3Key string) error
	ConfirmBlobUploads(ctx context.Context, userID string, vaultEpoch int, blobIDs []string, nowMs int64) (*ConfirmBlobsResult, error)
	GetDownloadBlobs(ctx context.Context, userID string, vaultEpoch int, blobIDs []string) (map[string]string, error)

	// 增量同步游标与快照拉取
	PushEntities(ctx context.Context, userID, originDeviceID string, vaultEpoch int, items []syncproto.PushEntityItem) (*PushResult, error)
	PullChanges(ctx context.Context, userID string, vaultEpoch int, afterSeq int64, limit int, opts syncproto.PullOptions) (*PullResult, error)

	// 后台孤儿回收与超期墓碑清理
	RunGarbageCollection(ctx context.Context, p GCParams) (*GCResult, error)
	GetMinRetainedSeq(ctx context.Context) (int64, error)
}

func ensureOrParseUserID(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if id, err := uuid.NewV7(); err == nil {
			return id.String(), nil
		}
		return uuid.NewString(), nil
	}
	parsed, err := uuid.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: invalid user uuid %q", ErrInvalidInput, raw)
	}
	return parsed.String(), nil
}

func parseLookupUserID(raw string) (string, bool) {
	parsed, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	return parsed.String(), true
}

func isValidEntityType(t string) bool {
	return syncproto.IsValidEntityType(t)
}

func isValidBlobKind(k string) bool {
	switch k {
	case syncproto.BlobKindThumb, syncproto.BlobKindBlob:
		return true
	default:
		return false
	}
}

func isValidBlobID(id string) bool {
	if len(id) < 2 || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		ch := id[i]
		isDigit := ch >= '0' && ch <= '9'
		isLower := ch >= 'a' && ch <= 'z'
		isUpper := ch >= 'A' && ch <= 'Z'
		if !isDigit && !isLower && !isUpper && ch != '_' && ch != '-' {
			return false
		}
	}
	return true
}

func addInt64Checked(a, b int64) (int64, bool) {
	if a < 0 || b < 0 {
		return 0, false
	}
	if a > math.MaxInt64-b {
		return 0, false
	}
	return a + b, true
}

func exceedsQuota(quotaBytes, effectiveUsed, otherActivePending, batchUpload int64) bool {
	if quotaBytes < 0 || effectiveUsed < 0 || otherActivePending < 0 || batchUpload < 0 {
		return true
	}
	sum1, ok := addInt64Checked(effectiveUsed, otherActivePending)
	if !ok {
		return true
	}
	total, ok := addInt64Checked(sum1, batchUpload)
	if !ok {
		return true
	}
	return total > quotaBytes
}

func buildUploadS3Key(userID string, vaultEpoch int, kind, blobID string) string {
	return fmt.Sprintf(
		"u/%s/e%d/%s/%s/%s_%s",
		userID,
		vaultEpoch,
		kind,
		strings.ToLower(blobID[:2]),
		blobID,
		uuid.NewString(),
	)
}

func pushWins(item syncproto.PushEntityItem, device string, updated int64, origin string, seq int64) bool {
	if item.EntityType == syncproto.EntityTypePhraseSlot && item.PhraseObservedSeq != nil && *item.PhraseObservedSeq != seq {
		return false
	}
	return lwwWins(item.ClientUpdatedAt, device, updated, origin)
}

func lwwWins(reqUpdatedAt int64, reqDeviceID string, existUpdatedAt int64, existDeviceID string) bool {
	if reqUpdatedAt != existUpdatedAt {
		return reqUpdatedAt > existUpdatedAt
	}
	return reqDeviceID >= existDeviceID
}

func normalizePullLimit(limit int) int {
	if limit <= 0 {
		return syncproto.DefaultPullLimit
	}
	if limit > syncproto.MaxPullLimit {
		return syncproto.MaxPullLimit
	}
	return limit
}

func normalizeGCParams(p GCParams) (nowMs, pendingCutoff, readyCutoff, tombstoneCutoff int64) {
	nowMs = p.NowMs
	if nowMs <= 0 {
		nowMs = time.Now().UnixMilli()
	}
	pendingTTL := p.PendingTimeout
	if pendingTTL <= 0 {
		pendingTTL = DefaultPendingTimeout
	}
	readyGrace := p.OrphanBlobGracePeriod
	if readyGrace <= 0 {
		readyGrace = DefaultOrphanBlobGrace
	}
	tombDays := p.TombstoneRetentionDays
	if tombDays <= 0 {
		tombDays = DefaultTombstoneRetentionDays
	}
	pendingCutoff = nowMs - pendingTTL.Milliseconds()
	readyCutoff = nowMs - readyGrace.Milliseconds()
	tombstoneCutoff = nowMs - int64(tombDays)*24*time.Hour.Milliseconds()
	return nowMs, pendingCutoff, readyCutoff, tombstoneCutoff
}

func dedupeNonEmptyStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func cloneInt64Ptr(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneUser(u User) User {
	return u
}

func cloneInviteCode(inv InviteCode) InviteCode {
	inv.ExpiresAt = cloneInt64Ptr(inv.ExpiresAt)
	return inv
}

func cloneDevice(d Device) Device {
	d.RevokedAt = cloneInt64Ptr(d.RevokedAt)
	return d
}

func cloneVaultMetadata(v syncproto.VaultMetadata) syncproto.VaultMetadata {
	v.VaultPubKey = bytes.Clone(v.VaultPubKey)
	v.VaultSalt = bytes.Clone(v.VaultSalt)
	v.WrappedVaultKey = bytes.Clone(v.WrappedVaultKey)
	v.WrappedChainKey = bytes.Clone(v.WrappedChainKey)
	return v
}

func validateVaultWriteShape(keyGen int, pubKey, wrappedVK, wrappedCK []byte) error {
	if keyGen < 0 {
		return fmt.Errorf("%w: negative keyGen", ErrInvalidInput)
	}
	if len(wrappedVK) != crypto.WrappedVaultKeyLen {
		return fmt.Errorf("%w: invalid wrappedVaultKey length", ErrInvalidInput)
	}
	if keyGen == 0 {
		if len(pubKey) != 0 || len(wrappedCK) != 0 {
			return fmt.Errorf("%w: invalid v1 vault fields", ErrInvalidInput)
		}
		return nil
	}
	if err := crypto.ValidateX25519PublicKey(pubKey); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if wrappedVK[0] != crypto.CipherVersionV2 {
		return fmt.Errorf("%w: v2 vault wrappedVaultKey must have version 0x02", ErrInvalidInput)
	}
	if len(wrappedCK) != crypto.WrappedChainKeyLen || wrappedCK[0] != crypto.CipherVersionV2 {
		return fmt.Errorf("%w: invalid v2 wrappedChainKey", ErrInvalidInput)
	}
	return nil
}

func cloneSyncBlob(b SyncBlob) SyncBlob {
	return b
}

func cloneSyncEntity(e syncproto.SyncEntity) syncproto.SyncEntity {
	out := syncproto.SyncEntity{
		EntityType:      e.EntityType,
		EntityID:        e.EntityID,
		VaultEpoch:      e.VaultEpoch,
		ClientUpdatedAt: e.ClientUpdatedAt,
		DeletedAt:       cloneInt64Ptr(e.DeletedAt),
		OriginDeviceID:  e.OriginDeviceID,
		ServerSeq:       e.ServerSeq,
	}
	if len(e.Ciphertext) > 0 {
		out.Ciphertext = bytes.Clone(e.Ciphertext)
	}
	if len(e.BlobIDs) > 0 {
		out.BlobIDs = append([]string(nil), e.BlobIDs...)
	}
	return out
}
