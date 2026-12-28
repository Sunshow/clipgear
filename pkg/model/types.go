package model

const (
	AppBundleID            = "com.sunshow.clipgear"
	SelfWriteMarkerUTI     = "com.sunshow.clipgear.internal"
	BenchmarkAppBundleID   = "dev.clipgear.benchmark"
	FileURLFormatUTI       = "public.file-url"
	SyncedFileFormatPrefix = "com.sunshow.clipgear.file-data:"
	MaxSnippetRunes        = 300
	MaxClipNoteRunes       = 1000
	InlineFormatMaxBytes   = 16 * 1024

	DefaultPanelOpacity   = 100
	MinPanelOpacity       = 40
	MaxPanelOpacity       = 100
	DefaultPanelFontScale = 100
	MinPanelFontScale     = 80
	MaxPanelFontScale     = 150
)

type PrimaryType string

const (
	TypeText     PrimaryType = "text"
	TypeRichText PrimaryType = "richtext"
	TypeLink     PrimaryType = "link"
	TypeColor    PrimaryType = "color"
	TypeImage    PrimaryType = "image"
	TypeFile     PrimaryType = "file"
)

type FilterTab string

const (
	FilterAll      FilterTab = "all"
	FilterPinned   FilterTab = "pinned"
	FilterFavorite FilterTab = "favorite"
	FilterToday    FilterTab = "today"
	FilterText     FilterTab = "text"
	FilterImage    FilterTab = "image"
	FilterLink     FilterTab = "link"
	FilterFile     FilterTab = "file"
	FilterColor    FilterTab = "color"
)

type PasteMode string

const (
	PasteOriginal  PasteMode = "original"
	PastePlainText PasteMode = "plaintext"
)

type SaveAsMode string

const (
	SaveAsSingleFile SaveAsMode = "single_file"
	SaveAsDirectory  SaveAsMode = "directory"
)

type SaveAsPlan struct {
	ItemID          string      `json:"itemId"`
	PrimaryType     PrimaryType `json:"primaryType"`
	Mode            SaveAsMode  `json:"mode"`
	DefaultFileName string      `json:"defaultFileName,omitempty"`
	FileCount       int         `json:"fileCount"`
}

type ListQuery struct {
	Filter       FilterTab `json:"filter"`
	CollectionID string    `json:"collectionId,omitempty"`
	Keyword      string    `json:"keyword,omitempty"`
	Cursor       string    `json:"cursor,omitempty"`
	BeforeCursor string    `json:"beforeCursor,omitempty"`
	Limit        int       `json:"limit"`
	IncludeTotal bool      `json:"includeTotal,omitempty"`
}

type ClipItemSummary struct {
	ID            string      `json:"id"`
	PrimaryType   PrimaryType `json:"primaryType"`
	Snippet       string      `json:"snippet"`
	Truncated     bool        `json:"truncated"`
	CharCount     int         `json:"charCount"`
	ByteSize      int64       `json:"byteSize"`
	PreviewMeta   string      `json:"previewMeta"`
	SourceAppID   string      `json:"sourceAppId"`
	SourceAppName string      `json:"sourceAppName"`
	IsPinned      bool        `json:"isPinned"`
	IsFavorite    bool        `json:"isFavorite"`
	Note          string      `json:"note,omitempty"`
	CollectionIDs []string    `json:"collectionIds"`
	CopyCount     int         `json:"copyCount"`
	LastCopiedAt  int64       `json:"lastCopiedAt"`
}

type ListResult struct {
	Items      []ClipItemSummary `json:"items"`
	PrevCursor string            `json:"prevCursor,omitempty"`
	HasPrev    bool              `json:"hasPrev,omitempty"`
	NextCursor string            `json:"nextCursor"`
	HasMore    bool              `json:"hasMore"`
	TotalCount int64             `json:"totalCount"`
}

type LocateResult struct {
	Items       []ClipItemSummary `json:"items"`
	TargetIndex int               `json:"targetIndex"`
	PrevCursor  string            `json:"prevCursor"`
	HasPrev     bool              `json:"hasPrev"`
	NextCursor  string            `json:"nextCursor"`
	HasMore     bool              `json:"hasMore"`
	TotalCount  int64             `json:"totalCount"`
}

type SyncedFileMeta struct {
	Name      string `json:"name"`
	ByteSize  int64  `json:"byteSize"`
	SHA256    string `json:"sha256"`
	UTI       string `json:"uti"`
	ModTimeMs int64  `json:"modTimeMs,omitempty"`
}

type LocalStagedFileMeta struct {
	Index     int    `json:"index"`
	Name      string `json:"name"`
	ByteSize  int64  `json:"byteSize"`
	SHA256    string `json:"sha256,omitempty"`
	ModTimeMs int64  `json:"modTimeMs,omitempty"`
}

type FileEntryStatus struct {
	Path     string `json:"path"`
	Name     string `json:"name"`
	ByteSize int64  `json:"byteSize,omitempty"`
	IsDir    bool   `json:"isDir"`
	Exists   bool   `json:"exists"`
	Synced   bool   `json:"synced,omitempty"`
	Cached   bool   `json:"cached,omitempty"`
}

type ClipItemDetail struct {
	ClipItemSummary
	ContentHash string            `json:"contentHash,omitempty"`
	PlainText   string            `json:"plainText"`
	Files       []FileEntryStatus `json:"files,omitempty"`
	CreatedAt   int64             `json:"createdAt"`
}

type Collection struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Icon      string `json:"icon"`
	SortOrder int    `json:"sortOrder"`
	ItemCount int64  `json:"itemCount"`
}

type StorageStats struct {
	TotalItems     int64 `json:"totalItems"`
	PinnedItems    int64 `json:"pinnedItems"`
	FavoriteItems  int64 `json:"favoriteItems"`
	BenchmarkItems int64 `json:"benchmarkItems"`
	DBBytes        int64 `json:"dbBytes"`
	BlobsBytes     int64 `json:"blobsBytes"`
	ThumbsBytes    int64 `json:"thumbsBytes"`
}

type SourceAppSummary struct {
	BundleID string `json:"bundleId"`
	Name     string `json:"name"`
}

type BenchmarkReport struct {
	GeneratedCount     int   `json:"generatedCount"`
	TrigramSearchP95Ms int64 `json:"trigramSearchP95Ms"`
	ShortSearchP95Ms   int64 `json:"shortSearchP95Ms"`
	FirstPageP95Ms     int64 `json:"firstPageP95Ms"`
}

type SyncState string

const (
	SyncStateDisabled      SyncState = "disabled"
	SyncStateVaultLocked   SyncState = "vault_locked"
	SyncStateIdle          SyncState = "idle"
	SyncStateSyncing       SyncState = "syncing"
	SyncStateOffline       SyncState = "offline"
	SyncStateQuotaExceeded SyncState = "quota_exceeded"
	SyncStateAuthExpired   SyncState = "auth_expired"
)

type SyncStatus struct {
	State              SyncState `json:"state"`
	Enabled            bool      `json:"enabled"`
	ServerURL          string    `json:"serverUrl"`
	UserID             string    `json:"userId"`
	Username           string    `json:"username"`
	VaultInitialized   bool      `json:"vaultInitialized"`
	VaultEpoch         int       `json:"vaultEpoch"`
	ForwardSecrecy     bool      `json:"forwardSecrecy,omitempty"`
	KeyGen             int       `json:"keyGen,omitempty"`
	UsedBytes          int64     `json:"usedBytes"`
	QuotaBytes         int64     `json:"quotaBytes"`
	LastSyncAt         int64     `json:"lastSyncAt"`
	PendingOutboxCount int64     `json:"pendingOutboxCount"`
	LastError          string    `json:"lastError,omitempty"`
}

type SyncAuthInput struct {
	ServerURL          string `json:"serverUrl"`
	Username           string `json:"username"`
	Password           string `json:"password"`
	InviteCode         string `json:"inviteCode,omitempty"`
	DeviceName         string `json:"deviceName,omitempty"`
	ClearLocalOnSwitch bool   `json:"clearLocalOnSwitch,omitempty"`
}

type SyncAccountSwitchCheck struct {
	NeedsConfirm   bool   `json:"needsConfirm"`
	BoundServerURL string `json:"boundServerUrl,omitempty"`
	BoundUsername  string `json:"boundUsername,omitempty"`
}

type DeviceInfo struct {
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	Platform   string `json:"platform"`
	LastSeenAt int64  `json:"lastSeenAt"`
	IsCurrent  bool   `json:"isCurrent"`
}

type UpdateState string

const (
	UpdateStateIdle        UpdateState = "idle"
	UpdateStateChecking    UpdateState = "checking"
	UpdateStateUpToDate    UpdateState = "up_to_date"
	UpdateStateAvailable   UpdateState = "available"
	UpdateStateDownloading UpdateState = "downloading"
	UpdateStateVerifying   UpdateState = "verifying"
	UpdateStateInstalling  UpdateState = "installing"
	UpdateStateError       UpdateState = "error"
)

type UpdateStatus struct {
	State           UpdateState `json:"state"`
	CurrentVersion  string      `json:"currentVersion"`
	LatestVersion   string      `json:"latestVersion,omitempty"`
	ReleaseNotes    string      `json:"releaseNotes,omitempty"`
	ReleaseURL      string      `json:"releaseUrl,omitempty"`
	PublishedAt     string      `json:"publishedAt,omitempty"`
	AssetName       string      `json:"assetName,omitempty"`
	AssetSize       int64       `json:"assetSize,omitempty"`
	DownloadedBytes int64       `json:"downloadedBytes,omitempty"`
	TotalBytes      int64       `json:"totalBytes,omitempty"`
	ProgressPercent int         `json:"progressPercent,omitempty"`
	CanAutoInstall  bool        `json:"canAutoInstall"`
	LastCheckedAt   int64       `json:"lastCheckedAt,omitempty"`
	LastError       string      `json:"lastError,omitempty"`
}

type ScreenshotWindowRect struct {
	ID      uint64 `json:"id"`
	AppName string `json:"appName,omitempty"`
	Title   string `json:"title,omitempty"`
	X       int    `json:"x"`
	Y       int    `json:"y"`
	W       int    `json:"w"`
	H       int    `json:"h"`
}

type ScreenshotSessionInfo struct {
	SessionID   string                 `json:"sessionId"`
	DisplayURL  string                 `json:"displayUrl"`
	PixelWidth  int                    `json:"pixelWidth"`
	PixelHeight int                    `json:"pixelHeight"`
	ScaleFactor float64                `json:"scaleFactor"`
	Windows     []ScreenshotWindowRect `json:"windows"`
}

type ScreenshotWindowLayerInfo struct {
	WindowID    uint64 `json:"windowId"`
	LayerURL    string `json:"layerUrl"`
	PixelWidth  int    `json:"pixelWidth"`
	PixelHeight int    `json:"pixelHeight"`
}

type ScreenshotSelectionInput struct {
	SessionID string `json:"sessionId"`
	Mode      string `json:"mode"`
	WindowID  uint64 `json:"windowId,omitempty"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
	W         int    `json:"w"`
	H         int    `json:"h"`
}

const (
	ColorFormatHEX = "hex"
	ColorFormatRGB = "rgb"
	ColorFormatHSL = "hsl"
)

type ColorPickerSessionInfo struct {
	SessionID   string  `json:"sessionId"`
	DisplayURL  string  `json:"displayUrl"`
	PixelWidth  int     `json:"pixelWidth"`
	PixelHeight int     `json:"pixelHeight"`
	ScaleFactor float64 `json:"scaleFactor"`
	Format      string  `json:"format"`
}

type ColorSample struct {
	X         int    `json:"x"`
	Y         int    `json:"y"`
	R         uint8  `json:"r"`
	G         uint8  `json:"g"`
	B         uint8  `json:"b"`
	HEX       string `json:"hex"`
	RGB       string `json:"rgb"`
	HSL       string `json:"hsl"`
	Formatted string `json:"formatted,omitempty"`
}

type ColorPickInput struct {
	SessionID string `json:"sessionId"`
	X         int    `json:"x"`
	Y         int    `json:"y"`
	Format    string `json:"format"`
}

type InputSourceInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	IsASCII bool   `json:"isAscii,omitempty"`
}

const (
	KeepAwakeModeDisplay = "display"
	KeepAwakeModeSystem  = "system"

	DefaultPhraseGroupID = "default"
	PhraseSlotCount      = 10
)

type KeepAwakeStatus struct {
	Active bool   `json:"active"`
	Mode   string `json:"mode"`
}

type PhraseSlot struct {
	GroupID   string `json:"groupId"`
	SlotNum   int    `json:"slotNum"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	UpdatedAt int64  `json:"updatedAt"`
}

type PhraseGroup struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	SortOrder int          `json:"sortOrder"`
	Slots     []PhraseSlot `json:"slots"`
	CreatedAt int64        `json:"createdAt"`
	UpdatedAt int64        `json:"updatedAt"`
}

const (
	DefaultScratchNoteID = "default-scratch"
	MaxScratchNoteBytes  = 512 * 1024
)

type ScratchNote struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Content   string `json:"content"`
	SortOrder int    `json:"sortOrder"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}

type WindowAction string

const (
	WindowActionMinimizeAllToggle WindowAction = "minimize_all_toggle"
	WindowActionMaximize          WindowAction = "maximize"
	WindowActionCenter            WindowAction = "center"
	WindowActionPrevMonitor       WindowAction = "prev_monitor"
	WindowActionNextMonitor       WindowAction = "next_monitor"
	WindowActionLeftHalf          WindowAction = "left_half"
	WindowActionRightHalf         WindowAction = "right_half"
	WindowActionTopHalf           WindowAction = "top_half"
	WindowActionBottomHalf        WindowAction = "bottom_half"
	WindowActionTopLeft           WindowAction = "top_left"
	WindowActionTopRight          WindowAction = "top_right"
	WindowActionBottomLeft        WindowAction = "bottom_left"
	WindowActionBottomRight       WindowAction = "bottom_right"

	DefaultWindowCenterWidthPct  = 70
	DefaultWindowCenterHeightPct = 70
	MinWindowCenterPct           = 20
	MaxWindowCenterPct           = 100
)

type WindowActionOptions struct {
	CenterWidthPct  int `json:"centerWidthPct"`
	CenterHeightPct int `json:"centerHeightPct"`
}

type WindowActionResult struct {
	Action         WindowAction `json:"action"`
	MinimizedCount int          `json:"minimizedCount,omitempty"`
	RestoredCount  int          `json:"restoredCount,omitempty"`
}

type GlobalShortcutBindingInfo struct {
	ID                 string `json:"id"`
	FullID             string `json:"fullId"`
	Description        string `json:"description"`
	TriggerDescription string `json:"triggerDescription"`
}

type GlobalShortcutsPortalStatus struct {
	ManagedByPortal       bool                        `json:"managedByPortal"`
	AppID                 string                      `json:"appId,omitempty"`
	PortalVersion         uint32                      `json:"portalVersion,omitempty"`
	CanConfigureShortcuts bool                        `json:"canConfigureShortcuts"`
	IsHyprland            bool                        `json:"isHyprland"`
	Shortcuts             []GlobalShortcutBindingInfo `json:"shortcuts,omitempty"`
}
