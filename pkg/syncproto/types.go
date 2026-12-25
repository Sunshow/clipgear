package syncproto

import (
	"strconv"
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
	ErrCodeVaultKeyGenStale   = "ERR_VAULT_KEY_GEN_STALE"
	ErrCodeRatchetConflict    = "ERR_RATCHET_CONFLICT"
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
	EntityTypePhraseGroup    = "phrase_group"
	EntityTypePhraseSlot     = "phrase_slot"
	EntityTypeUserSettings   = "user_settings"
	EntityTypeScratchNote    = "scratch_note"

	UserSettingsEntityID = "default"
)

// IsValidEntityType 校验同步实体类型是否在协议允许集合内。
func IsValidEntityType(entityType string) bool {
	switch entityType {
	case EntityTypeClipItem,
		EntityTypeCollection,
		EntityTypeCollectionItem,
		EntityTypePhraseGroup,
		EntityTypePhraseSlot,
		EntityTypeUserSettings,
		EntityTypeScratchNote:
		return true
	default:
		return false
	}
}

// 加密对象类型常量
const (
	BlobKindThumb = "thumb"
	BlobKindBlob  = "blob"
)

// WebSocket 控制帧类型常量
const (
	WSFramePoke          = "poke"
	WSFrameVaultReset    = "vault_reset"
	WSFrameVaultRatchet  = "vault_ratchet"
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

// MakePhraseSlotEntityID 构造快捷短语槽位实体的确定性复合 ID (groupID + ":" + slotNum)。
func MakePhraseSlotEntityID(groupID string, slotNum int) string {
	return groupID + ":" + strconv.Itoa(slotNum)
}

// SplitPhraseSlotEntityID 解析快捷短语槽位实体的复合 ID（槽位号范围 1..10）。
func SplitPhraseSlotEntityID(entityID string) (groupID string, slotNum int, ok bool) {
	grpID, rawSlot, found := strings.Cut(entityID, ":")
	if !found || strings.TrimSpace(grpID) == "" || rawSlot == "" {
		return "", 0, false
	}
	n, err := strconv.Atoi(rawSlot)
	if err != nil || n < 1 || n > model.PhraseSlotCount {
		return "", 0, false
	}
	return grpID, n, true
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
	IsFavorite    bool              `json:"isFavorite,omitempty"`
	Note          string            `json:"note,omitempty"`
	CopyCount     int               `json:"copyCount"`
	LastCopiedAt  int64             `json:"lastCopiedAt"`
	CreatedAt     int64             `json:"createdAt"`
	Formats       []FormatPayload   `json:"formats"`
	ThumbPlainSHA string            `json:"thumbPlainSha,omitempty"`
	ThumbBlobID   string            `json:"thumbBlobId,omitempty"`
	ThumbBlobDEK  []byte            `json:"thumbBlobDek,omitempty"`
}

// FormatPayload 描述剪贴板条目的单个 UTI 格式载荷（<=16KB 内联，>16KB 外部内容寻址）。
type FormatPayload struct {
	UTIType      string `json:"utiType"`
	ByteSize     int64  `json:"byteSize"`
	InlineData   []byte `json:"inlineData,omitempty"`
	PlainBlobSHA string `json:"plainBlobSha,omitempty"`
	RemoteBlobID string `json:"remoteBlobId,omitempty"`
	BlobDEK      []byte `json:"blobDek,omitempty"`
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

// PhraseGroupPayload 为 entity_type = "phrase_group" 的加密前明文 JSON 载荷。
type PhraseGroupPayload struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	SortOrder int    `json:"sortOrder"`
	CreatedAt int64  `json:"createdAt"`
}

// PhraseSlotPayload 为 entity_type = "phrase_slot" 的加密前明文 JSON 载荷。
type PhraseSlotPayload struct {
	EntryID         string `json:"entryId,omitempty"`
	ReplacesEntryID string `json:"replacesEntryID,omitempty"`
	GroupID         string `json:"groupId"`
	SlotNum         int    `json:"slotNum"`
	Title           string `json:"title"`
	Content         string `json:"content"`
	CreatedAt       int64  `json:"createdAt"`
}

// ScratchNotePayload 为 entity_type = "scratch_note" 的加密前明文 JSON 载荷。
type ScratchNotePayload struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	SortOrder int    `json:"sortOrder"`
	CreatedAt int64  `json:"createdAt"`
}

// OSSpecificSettings 描述按操作系统（darwin / windows）隔离同步的快捷键与输入法配置。
type OSSpecificSettings struct {
	GlobalShortcut         string `json:"globalShortcut"`
	QuickPhraseShortcut    string `json:"quickPhraseShortcut"`
	ScratchpadShortcut     string `json:"scratchpadShortcut,omitempty"`
	ScreenshotShortcut     string `json:"screenshotShortcut"`
	ColorPickerShortcut    string `json:"colorPickerShortcut,omitempty"`
	KeepAwakeShortcut      string `json:"keepAwakeShortcut"`
	WinMinimizeAllShortcut string `json:"winMinimizeAllShortcut,omitempty"`
	WinMaximizeShortcut    string `json:"winMaximizeShortcut,omitempty"`
	WinCenterShortcut      string `json:"winCenterShortcut,omitempty"`
	WinPrevMonitorShortcut string `json:"winPrevMonitorShortcut,omitempty"`
	WinNextMonitorShortcut string `json:"winNextMonitorShortcut,omitempty"`
	WinLeftHalfShortcut    string `json:"winLeftHalfShortcut,omitempty"`
	WinRightHalfShortcut   string `json:"winRightHalfShortcut,omitempty"`
	WinTopHalfShortcut     string `json:"winTopHalfShortcut,omitempty"`
	WinBottomHalfShortcut  string `json:"winBottomHalfShortcut,omitempty"`
	WinTopLeftShortcut     string `json:"winTopLeftShortcut,omitempty"`
	WinTopRightShortcut    string `json:"winTopRightShortcut,omitempty"`
	WinBottomLeftShortcut  string `json:"winBottomLeftShortcut,omitempty"`
	WinBottomRightShortcut string `json:"winBottomRightShortcut,omitempty"`
	PlainPasteShortcut     string `json:"plainPasteShortcut"`
	PrevTabShortcut        string `json:"prevTabShortcut"`
	NextTabShortcut        string `json:"nextTabShortcut"`
	ForcePopupInputSource  bool   `json:"forcePopupInputSource"`
	PopupInputSourceID     string `json:"popupInputSourceId"`
}

// CommonSyncedSettings 描述跨平台直接共享同步的通用偏好设置。
type CommonSyncedSettings struct {
	Theme                 string   `json:"theme"`
	PopupOpacity          int      `json:"popupOpacity,omitempty"`
	PhrasesOpacity        int      `json:"phrasesOpacity,omitempty"`
	ScratchpadOpacity     int      `json:"scratchpadOpacity,omitempty"`
	PopupFontScale        int      `json:"popupFontScale,omitempty"`
	PhrasesFontScale      int      `json:"phrasesFontScale,omitempty"`
	ScratchpadFontScale   int      `json:"scratchpadFontScale,omitempty"`
	PopupPosition         string   `json:"popupPosition"`
	MoveToTopOnPaste      bool     `json:"moveToTopOnPaste"`
	ScreenshotEnabled     bool     `json:"screenshotEnabled"`
	ColorPickerEnabled    bool     `json:"colorPickerEnabled,omitempty"`
	ColorPickerFormat     string   `json:"colorPickerFormat,omitempty"`
	KeepAwakeEnabled      bool     `json:"keepAwakeEnabled"`
	KeepAwakeMode         string   `json:"keepAwakeMode"`
	WindowMgmtEnabled     bool     `json:"windowMgmtEnabled,omitempty"`
	WindowCenterWidthPct  int      `json:"windowCenterWidthPct,omitempty"`
	WindowCenterHeightPct int      `json:"windowCenterHeightPct,omitempty"`
	RetentionDays         int      `json:"retentionDays"`
	MaxItems              int      `json:"maxItems"`
	MaxBlobSizeMB         int      `json:"maxBlobSizeMB"`
	MaxTextSizeMB         int      `json:"maxTextSizeMB"`
	IgnoreConcealed       bool     `json:"ignoreConcealed"`
	IgnoredAppBundleIDs   []string `json:"ignoredAppBundleIDs"`
	AutoRelayClipboard    bool     `json:"autoRelayClipboard"`
	AutoPrefetchMaxMB     int      `json:"autoPrefetchMaxMB"`
	SyncFilesEnabled      bool     `json:"syncFilesEnabled"`
	MaxFileSyncSizeMB     int      `json:"maxFileSyncSizeMB"`
	AutoPrefetchFileMaxMB int      `json:"autoPrefetchFileMaxMB"`
	AutoCheckUpdates      bool     `json:"autoCheckUpdates"`
}

// UserSettingsPayload 为 entity_type = "user_settings" (entity_id = "default") 的加密前明文 JSON 载荷。
type UserSettingsPayload struct {
	Common CommonSyncedSettings          `json:"common"`
	ByOS   map[string]OSSpecificSettings `json:"byOS,omitempty"`
}

// ErrorResponse 为服务端统一错误响应结构。
type ErrorResponse struct {
	Code           string   `json:"code"`
	Message        string   `json:"message"`
	MissingBlobIDs []string `json:"missingBlobIds,omitempty"`
	CurrentKeyGen  int      `json:"currentKeyGen,omitempty"`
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
	KeyGen          int    `json:"keyGen,omitempty"`
	VaultPubKey     []byte `json:"vaultPubKey,omitempty"`
	VaultSalt       []byte `json:"vaultSalt,omitempty"`
	KDFTime         int    `json:"kdfTime,omitempty"`
	KDFMemoryKB     int    `json:"kdfMemoryKB,omitempty"`
	KDFThreads      int    `json:"kdfThreads,omitempty"`
	WrappedVaultKey []byte `json:"wrappedVaultKey,omitempty"`
	WrappedChainKey []byte `json:"wrappedChainKey,omitempty"`
}

// PutVaultRequest 为 PUT /api/v1/vault 请求体（初始化或修改同步主密码重包保险库密钥）。
type PutVaultRequest struct {
	ExpectedEpoch   int    `json:"expectedEpoch"`
	KeyGen          int    `json:"keyGen,omitempty"`
	VaultPubKey     []byte `json:"vaultPubKey,omitempty"`
	VaultSalt       []byte `json:"vaultSalt"`
	KDFTime         int    `json:"kdfTime"`
	KDFMemoryKB     int    `json:"kdfMemoryKB"`
	KDFThreads      int    `json:"kdfThreads"`
	WrappedVaultKey []byte `json:"wrappedVaultKey"`
	WrappedChainKey []byte `json:"wrappedChainKey,omitempty"`
}

// ResetVaultRequest 为 POST /api/v1/vault/reset 请求体（重置云端保险库并递增 vault_epoch）。
type ResetVaultRequest struct {
	ExpectedEpoch   int    `json:"expectedEpoch"`
	KeyGen          int    `json:"keyGen,omitempty"`
	VaultPubKey     []byte `json:"vaultPubKey,omitempty"`
	VaultSalt       []byte `json:"vaultSalt"`
	KDFTime         int    `json:"kdfTime"`
	KDFMemoryKB     int    `json:"kdfMemoryKB"`
	KDFThreads      int    `json:"kdfThreads"`
	WrappedVaultKey []byte `json:"wrappedVaultKey"`
	WrappedChainKey []byte `json:"wrappedChainKey,omitempty"`
}

// RatchetEntityHeader 为 GET /api/v1/vault/ratchet-headers 返回的单条存活实体 78B DEK 头部快照（零载荷体下载）。
type RatchetEntityHeader struct {
	EntityType string `json:"entityType"`
	EntityID   string `json:"entityId"`
	ServerSeq  int64  `json:"serverSeq"`
	DekWrap    []byte `json:"dekWrap"`
	BodySHA256 []byte `json:"bodySha256"`
}

// RatchetHeadersResponse 为 GET /api/v1/vault/ratchet-headers 响应体。
type RatchetHeadersResponse struct {
	VaultEpoch int                   `json:"vaultEpoch"`
	KeyGen     int                   `json:"keyGen"`
	Items      []RatchetEntityHeader `json:"items"`
}

// RatchetEntityUpdate 为 POST /api/v1/vault/ratchet 提交的单条存活实体重包后的 78B DEK 头部。
type RatchetEntityUpdate struct {
	EntityType  string `json:"entityType"`
	EntityID    string `json:"entityId"`
	ExpectedSeq int64  `json:"expectedSeq"`
	NewDekWrap  []byte `json:"newDekWrap"`
}

// RatchetVaultRequest 为 POST /api/v1/vault/ratchet 请求体（原子推进前向安全棘轮代数并重包存活实体 DEK 头部）。
type RatchetVaultRequest struct {
	VaultEpoch      int                   `json:"vaultEpoch"`
	ExpectedKeyGen  int                   `json:"expectedKeyGen"`
	NewKeyGen       int                   `json:"newKeyGen"`
	WrappedChainKey []byte                `json:"wrappedChainKey"`
	Items           []RatchetEntityUpdate `json:"items,omitempty"`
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
	// For a phrase slot, return any unseen server version to the client before replacing it.
	PhraseObservedSeq *int64   `json:"phraseObservedSeq,omitempty"`
	EntityType        string   `json:"entityType"`
	EntityID          string   `json:"entityId"`
	Ciphertext        []byte   `json:"ciphertext,omitempty"`
	BlobIDs           []string `json:"blobIds,omitempty"`
	ClientUpdatedAt   int64    `json:"clientUpdatedAt"`
	DeletedAt         *int64   `json:"deletedAt,omitempty"`
}

// PullOptions selects an incremental feed or a paginated scan of current entities.
// Snapshot cursors enumerate live server rows even below the tombstone retention floor.
type PullOptions struct {
	ExcludeDeviceID string
	Snapshot        string
}

const (
	SnapshotAll     = "all"
	SnapshotPhrases = "phrases"
)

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
	KeyGen         int          `json:"keyGen,omitempty"`
	UsedBytes      int64        `json:"usedBytes"`
	QuotaBytes     int64        `json:"quotaBytes"`
}

// WSControlFrame 为 GET /api/v1/sync/ws 下发的控制帧。
type WSControlFrame struct {
	Type         string `json:"type"`
	LatestSeq    int64  `json:"latestSeq,omitempty"`
	FromDeviceID string `json:"fromDeviceId,omitempty"`
	VaultEpoch   int    `json:"vaultEpoch,omitempty"`
	KeyGen       int    `json:"keyGen,omitempty"`
}
