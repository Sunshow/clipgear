package syncproto

import (
	"strings"

	"clipgear/pkg/model"
)

// API 错误码常量
const (
	ErrCodeBadRequest         = "ERR_BAD_REQUEST"
	ErrCodeUnauthorized       = "ERR_UNAUTHORIZED"
	ErrCodeInvalidCredentials = "ERR_INVALID_CREDENTIALS"
	ErrCodeForbidden          = "ERR_FORBIDDEN"
	ErrCodeNotFound           = "ERR_NOT_FOUND"
	ErrCodeRegistrationClosed = "ERR_REGISTRATION_CLOSED"
	ErrCodeInvalidInviteCode  = "ERR_INVALID_INVITE_CODE"
	ErrCodeUsernameTaken      = "ERR_USERNAME_TAKEN"
	ErrCodeUserDisabled       = "ERR_USER_DISABLED"
	ErrCodeDeviceRevoked      = "ERR_DEVICE_REVOKED"
	ErrCodeAuthBusy           = "ERR_AUTH_BUSY"
	ErrCodeVaultEpochMismatch = "ERR_VAULT_EPOCH_MISMATCH"
	ErrCodeQuotaExceeded      = "ERR_QUOTA_EXCEEDED"
	ErrCodeBlobSizeMismatch   = "ERR_BLOB_SIZE_MISMATCH"
	ErrCodeMissingBlob        = "ERR_MISSING_BLOB"
	ErrCodeInternal           = "ERR_INTERNAL"
)

// 同步实体类型常量
const (
	EntityTypeClipItem       = "clip_item"
	EntityTypeCollection     = "collection"
	EntityTypeCollectionItem = "collection_item"
)

// 加密对象类型常量
const (
	BlobKindThumb = "thumb"
	BlobKindBlob  = "blob"
)

// WebSocket 控制帧类型常量
const (
	WSFramePoke          = "poke"
	WSFrameVaultReset    = "vault_reset"
	WSFrameDeviceRevoked = "device_revoked"
)

// 协议批处理上限常量
const (
	MaxPresignBatchSize = 50
	MaxPushBatchSize    = 100
	DefaultPullLimit    = 100
	MaxPullLimit        = 500
)

// MakeCollectionItemEntityID 构造收藏夹关联实体的确定性复合 ID (collectionID + ":" + itemID)。
func MakeCollectionItemEntityID(collectionID, itemID string) string {
	return collectionID + ":" + itemID
}

// SplitCollectionItemEntityID 解析收藏夹关联实体的复合 ID。
func SplitCollectionItemEntityID(entityID string) (collectionID, itemID string, ok bool) {
	colID, itmID, found := strings.Cut(entityID, ":")
	if !found || colID == "" || itmID == "" {
		return "", "", false
	}
	return colID, itmID, true
}

// ClipItemPayload 为 entity_type = "clip_item" 的加密前明文 JSON 载荷。
type ClipItemPayload struct {
	ID            string            `json:"id"`
	ContentHash   string            `json:"contentHash"`
	PrimaryType   model.PrimaryType `json:"primaryType"`
	PlainText     string            `json:"plainText"`
	CharCount     int               `json:"charCount"`
	ByteSize      int64             `json:"byteSize"`
	PreviewMeta   string            `json:"previewMeta"`
	SourceAppID   string            `json:"sourceAppId"`
	SourceAppName string            `json:"sourceAppName"`
	IsPinned      bool              `json:"isPinned"`
	CopyCount     int               `json:"copyCount"`
	LastCopiedAt  int64             `json:"lastCopiedAt"`
	CreatedAt     int64             `json:"createdAt"`
	Formats       []FormatPayload   `json:"formats"`
	ThumbPlainSHA string            `json:"thumbPlainSha,omitempty"`
	ThumbBlobID   string            `json:"thumbBlobId,omitempty"`
}

// FormatPayload 描述剪贴板条目的单个 UTI 格式载荷（<=16KB 内联，>16KB 外部内容寻址）。
type FormatPayload struct {
	UTIType      string `json:"utiType"`
	ByteSize     int64  `json:"byteSize"`
	InlineData   []byte `json:"inlineData,omitempty"`
	PlainBlobSHA string `json:"plainBlobSha,omitempty"`
	RemoteBlobID string `json:"remoteBlobId,omitempty"`
}

// CollectionPayload 为 entity_type = "collection" 的加密前明文 JSON 载荷。
type CollectionPayload struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Icon      string `json:"icon"`
	SortOrder int    `json:"sortOrder"`
	CreatedAt int64  `json:"createdAt"`
}

// CollectionItemPayload 为 entity_type = "collection_item" 的加密前明文 JSON 载荷。
type CollectionItemPayload struct {
	CollectionID string `json:"collectionId"`
	ItemID       string `json:"itemId"`
	AddedAt      int64  `json:"addedAt"`
}

// ErrorResponse 为服务端统一错误响应结构。
type ErrorResponse struct {
	Code           string   `json:"code"`
	Message        string   `json:"message"`
	MissingBlobIDs []string `json:"missingBlobIds,omitempty"`
}

// RegisterRequest 为 POST /api/v1/auth/register 请求体。
type RegisterRequest struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	InviteCode string `json:"inviteCode,omitempty"`
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	Platform   string `json:"platform"`
}

// LoginRequest 为 POST /api/v1/auth/login 请求体。
type LoginRequest struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	Platform   string `json:"platform"`
}

// RefreshRequest 为 POST /api/v1/auth/refresh 请求体。
type RefreshRequest struct {
	UserID       string `json:"userId"`
	DeviceID     string `json:"deviceId"`
	RefreshToken string `json:"refreshToken"`
}

// RefreshResponse 为 POST /api/v1/auth/refresh 响应体。
type RefreshResponse struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	ExpiresAt    int64  `json:"expiresAt"`
}

// AuthResponse 为注册与登录成功响应体。
type AuthResponse struct {
	UserID       string        `json:"userId"`
	Username     string        `json:"username"`
	AccessToken  string        `json:"accessToken"`
	RefreshToken string        `json:"refreshToken"`
	ExpiresAt    int64         `json:"expiresAt"`
	QuotaBytes   int64         `json:"quotaBytes"`
	UsedBytes    int64         `json:"usedBytes"`
	Vault        VaultMetadata `json:"vault"`
}

// RenameDeviceRequest 为 PATCH /api/v1/devices/{deviceId} 请求体。
type RenameDeviceRequest struct {
	DeviceName string `json:"deviceName"`
}

// VaultMetadata 描述用户的零知识保险库元数据。
type VaultMetadata struct {
	Initialized     bool   `json:"initialized"`
	VaultEpoch      int    `json:"vaultEpoch"`
	VaultSalt       []byte `json:"vaultSalt,omitempty"`
	KDFTime         int    `json:"kdfTime,omitempty"`
	KDFMemoryKB     int    `json:"kdfMemoryKB,omitempty"`
	KDFThreads      int    `json:"kdfThreads,omitempty"`
	WrappedVaultKey []byte `json:"wrappedVaultKey,omitempty"`
}

// PutVaultRequest 为 PUT /api/v1/vault 请求体（初始化或修改同步主密码重包 VaultKey）。
type PutVaultRequest struct {
	ExpectedEpoch   int    `json:"expectedEpoch"`
	VaultSalt       []byte `json:"vaultSalt"`
	KDFTime         int    `json:"kdfTime"`
	KDFMemoryKB     int    `json:"kdfMemoryKB"`
	KDFThreads      int    `json:"kdfThreads"`
	WrappedVaultKey []byte `json:"wrappedVaultKey"`
}

// ResetVaultRequest 为 POST /api/v1/vault/reset 请求体（重置云端保险库并递增 vault_epoch）。
type ResetVaultRequest struct {
	ExpectedEpoch   int    `json:"expectedEpoch"`
	VaultSalt       []byte `json:"vaultSalt"`
	KDFTime         int    `json:"kdfTime"`
	KDFMemoryKB     int    `json:"kdfMemoryKB"`
	KDFThreads      int    `json:"kdfThreads"`
	WrappedVaultKey []byte `json:"wrappedVaultKey"`
}

// PresignUploadItem 描述单个待上传加密 Blob 元信息。
type PresignUploadItem struct {
	BlobID      string `json:"blobId"`
	Kind        string `json:"kind"`
	CipherBytes int64  `json:"cipherBytes"`
}

// PresignUploadRequest 为 POST /api/v1/blobs/presign-upload 请求体。
type PresignUploadRequest struct {
	VaultEpoch int                 `json:"vaultEpoch"`
	Items      []PresignUploadItem `json:"items"`
}

// PresignUploadResultItem 为单个加密 Blob 预签名上传决策结果。
type PresignUploadResultItem struct {
	BlobID    string `json:"blobId"`
	Exists    bool   `json:"exists"`
	UploadURL string `json:"uploadUrl,omitempty"`
}

// PresignUploadResponse 为 POST /api/v1/blobs/presign-upload 响应体。
type PresignUploadResponse struct {
	Items []PresignUploadResultItem `json:"items"`
}

// ConfirmBlobsRequest 为 POST /api/v1/blobs/confirm 请求体。
type ConfirmBlobsRequest struct {
	VaultEpoch int      `json:"vaultEpoch"`
	BlobIDs    []string `json:"blobIds"`
}

// ConfirmBlobsResponse 为 POST /api/v1/blobs/confirm 响应体。
type ConfirmBlobsResponse struct {
	UsedBytes  int64 `json:"usedBytes"`
	QuotaBytes int64 `json:"quotaBytes"`
}

// PresignDownloadRequest 为 POST /api/v1/blobs/presign-download 请求体。
type PresignDownloadRequest struct {
	VaultEpoch int      `json:"vaultEpoch"`
	BlobIDs    []string `json:"blobIds"`
}

// PresignDownloadResponse 为 POST /api/v1/blobs/presign-download 响应体（blobId -> Presigned GET URL）。
type PresignDownloadResponse struct {
	URLs map[string]string `json:"urls"`
}

// PushEntityItem 为客户端推送的单条加密实体或软删除墓碑。
type PushEntityItem struct {
	EntityType      string   `json:"entityType"`
	EntityID        string   `json:"entityId"`
	Ciphertext      []byte   `json:"ciphertext,omitempty"`
	BlobIDs         []string `json:"blobIds,omitempty"`
	ClientUpdatedAt int64    `json:"clientUpdatedAt"`
	DeletedAt       *int64   `json:"deletedAt,omitempty"`
}

// PushRequest 为 POST /api/v1/sync/push 请求体。
type PushRequest struct {
	VaultEpoch int              `json:"vaultEpoch"`
	Items      []PushEntityItem `json:"items"`
}

// SyncEntity 为服务端存储与下发的加密实体记录（用于增量拉取与 Push LWW 冲突内联返回）。
type SyncEntity struct {
	EntityType      string   `json:"entityType"`
	EntityID        string   `json:"entityId"`
	VaultEpoch      int      `json:"vaultEpoch"`
	Ciphertext      []byte   `json:"ciphertext,omitempty"`
	BlobIDs         []string `json:"blobIds,omitempty"`
	ClientUpdatedAt int64    `json:"clientUpdatedAt"`
	DeletedAt       *int64   `json:"deletedAt,omitempty"`
	OriginDeviceID  string   `json:"originDeviceId"`
	ServerSeq       int64    `json:"serverSeq"`
}

// PushResponse 为 POST /api/v1/sync/push 响应体。
type PushResponse struct {
	MaxSeq     int64        `json:"maxSeq"`
	Conflicts  []SyncEntity `json:"conflicts,omitempty"`
	UsedBytes  int64        `json:"usedBytes"`
	QuotaBytes int64        `json:"quotaBytes"`
}

// PullResponse 为 GET /api/v1/sync/changes 响应体。
type PullResponse struct {
	Items          []SyncEntity `json:"items"`
	NextSeq        int64        `json:"nextSeq"`
	HasMore        bool         `json:"hasMore"`
	ResetRequired  bool         `json:"resetRequired,omitempty"`
	MinRetainedSeq int64        `json:"minRetainedSeq,omitempty"`
	HighSeq        int64        `json:"highSeq,omitempty"`
	UsedBytes      int64        `json:"usedBytes"`
	QuotaBytes     int64        `json:"quotaBytes"`
}

// WSControlFrame 为 GET /api/v1/sync/ws 下发的控制帧。
type WSControlFrame struct {
	Type         string `json:"type"`
	LatestSeq    int64  `json:"latestSeq,omitempty"`
	FromDeviceID string `json:"fromDeviceId,omitempty"`
	VaultEpoch   int    `json:"vaultEpoch,omitempty"`
}
