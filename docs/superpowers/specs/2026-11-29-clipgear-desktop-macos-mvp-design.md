# ClipGear 子项目 1 设计规范：桌面端核心与 macOS 原生体验

- **日期**：2026-11-29
- **状态**：Reviewed（已通过规范审查，待用户确认）
- **所属子项目**：子项目 1 / 共 3 个规划子项目
- **应用标识（Bundle ID）**：`com.sunshow.clipgear`

---

## 1. 背景与子项目演进边界

### 1.1 项目愿景与拆分策略

ClipGear 是一款面向高频开发者与重度用户的跨平台、本地优先剪贴板管理工具，交互体验对标 macOS 平台上的 PasteNow，架构选型为 **Go + Wails v3 + Vue 3 + SQLite**。

由于完整愿景横跨「桌面端核心体验」「多操作系统底层原生适配」「自托管端到端加密同步服务」三个独立子系统，项目按以下三个独立子项目依次推进（每个子项目独立完成「设计 → 计划 → 实现」闭环）：

1. **子项目 1（本规范范围）**：搭建 Monorepo 架构骨架，定义跨平台系统适配接口与预留同步元数据的本地存储模型，完整实现 **macOS 原生适配**、全格式采集与粘贴、自定义收藏分组、5 万~10 万级数据流畅检索及 PasteNow 风格紧凑竖向弹窗体验。
2. **子项目 2（后续独立规范）**：实现 `internal/platform/windows`（Win32 API / `SendInput`）与 `internal/platform/linux`（X11 / Wayland）原生适配器及跨平台构建分发。
3. **子项目 3（后续独立规范）**：实现 `cmd/server` 自托管同步服务端（Go + PostgreSQL + S3 兼容对象存储）与客户端 `XChaCha20-Poly1305` 端到端加密增量同步引擎。

### 1.2 子项目 1 明确目标（Goals）

- 在 macOS 上提供可日常替代 PasteNow 的完整本地剪贴板管理能力。
- 支持纯文本、富文本（RTF/HTML，保留前景/背景色预览与原格式粘贴）、图片、Finder 文件/目录引用，并自动识别链接与颜色色块。
- 支持 `↩` / `⌘1~9` 原格式自动粘贴到原焦点窗口，以及 `⇧↩` 剥离样式粘贴纯文本。
- 支持内置智能分类筛选标签（全部、置顶、今天、文本、图片、链接、文件、颜色）与用户手动创建的自定义收藏分组（`+`）。
- 自动过滤自身回写与密码管理器敏感内容（如 1Password、Bitwarden、系统钥匙串），支持应用黑名单与暂停记录。
- 在 **50,000 ~ 100,000 条** 历史记录规模下保持流畅检索与虚拟列表滚动，并提供内置压测数据生成与一键清理能力。

### 1.3 子项目 1 非目标（Non-Goals）

- 不实现 Windows 与 Linux 的 CGo/系统 API 适配（仅通过 `PlatformAdapter` 接口隔离保证核心层纯 Go 可编译单测）。
- 不实现云端同步客户端引擎、加密模块与 `cmd/server` 服务端（仅在数据表结构中预留 `UUIDv7`、`device_id`、`updated_at`、`deleted_at` 字段）。
- 不实现 PasteNow 私有本地数据库迁移导入器或基于正则规则的动态「智能列表」。
- 不实现底部横向大卡片抽屉视图（聚焦紧凑竖向单栏 + `Space` / `⌘Y` 快速预览浮层）。

---

## 2. 系统架构与模块接口契约

### 2.1 架构原则

1. **系统 API 严格下沉**：所有 Objective-C / CGo 调用（`AppKit`、`NSPasteboard`、`NSWorkspace`、`CoreGraphics`、`ApplicationServices`）100% 封装在 `internal/platform/darwin` 包内；其上所有核心业务包（`capture`、`history`、`store`、`blob`、`config`）保持纯 Go，无平台耦合，可在无 GUI 环境下独立运行单元测试。
2. **副作用单点收敛**：`capture` 仅做无磁盘副作用的内存过滤、类型识别与哈希预处理；所有数据库事务、`blobs/` 落盘、App 图标缓存、缩略图异步任务与前端事件通知统一由 `history.Service` 编排。
3. **预热常驻换取低延迟**：应用启动时即初始化隐藏的主悬浮窗（`420×760`），唤起时仅执行窗口定位、状态通知与显示，避免冷启动 WebView。
4. **元数据与重负载分离**：SQLite 仅保存结构化元数据、纯文本及 `≤ 16KB` 的小型格式片段；图片与大型富文本按 `SHA-256` 内容寻址存入本地文件系统，并通过自定义 HTTP 资源路由以二进制流直供前端 WebView，完全规避 Base64 JSON 编解码。

### 2.2 仓库目录结构

```text
clipgear/
├── cmd/
│   └── desktop/                  # Wails v3 桌面应用入口 main.go
├── pkg/
│   └── model/                    # 共享领域模型、枚举常量、查询参数与前后端 DTO
├── internal/
│   ├── config/                   # 本地 JSON 配置读写、默认值校验、线程安全快照与变更订阅
│   ├── platform/                 # 跨平台能力接口定义 + 测试用 Mock 实现
│   │   └── darwin/               # macOS CGo/Objective-C 原生实现（//go:build darwin）
│   ├── blob/                     # SHA-256 内容寻址文件存储、图片归一化与缩略图生成、孤儿文件 GC
│   ├── store/                    # SQLite WAL 连接管理、Schema 迁移、CRUD 与 FTS5 检索引擎
│   ├── capture/                  # 纯内存采集协调器：防回环、敏感拦截、类型分类、构造 IngestInput
│   ├── history/                  # 核心领域服务：入库去重、异步缩略图、粘贴编排、分组、清理与压测
│   └── app/                      # Wails v3 装配层：托盘与右键菜单、全局快捷键、窗口控制、前端 Binding、Asset 路由
└── frontend/                     # Vue 3 + TypeScript + Vite + Tailwind CSS + @tanstack/vue-virtual
    ├── index.html
    └── src/
        ├── App.vue               # 根据窗口 URL query (?view=popup | settings) 渲染对应视图
        ├── views/
        │   ├── PopupView.vue     # 420×760 主悬浮窗视图
        │   └── SettingsView.vue  # 640×480 独立偏好设置窗口视图
        ├── components/           # 搜索栏、筛选标签栏、虚拟卡片列表、卡片组件、快速预览编辑浮层
        ├── composables/          # 键盘导航、游标分页、Wails 事件订阅、主题同步
        └── types/                # 与 pkg/model 对齐的前端类型定义
```

### 2.3 模块公开接口与数据结构契约

#### (1) `pkg/model`（领域模型与前后端 DTO）

```go
package model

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
    FilterAll    FilterTab = "all"
    FilterPinned FilterTab = "pinned"
    FilterToday  FilterTab = "today"
    FilterText   FilterTab = "text"
    FilterImage  FilterTab = "image"
    FilterLink   FilterTab = "link"
    FilterFile   FilterTab = "file"
    FilterColor  FilterTab = "color"
)

type PasteMode string

const (
    PasteOriginal  PasteMode = "original"
    PastePlainText PasteMode = "plaintext"
)

// BenchmarkAppBundleID 用于标记内置压测生成的记录，支持精准一键清理
const BenchmarkAppBundleID = "dev.clipgear.benchmark"

// ListQuery 列表游标查询请求
type ListQuery struct {
    Filter       FilterTab `json:"filter"`
    CollectionID string    `json:"collectionId,omitempty"`
    Keyword      string    `json:"keyword,omitempty"`
    Cursor       string    `json:"cursor,omitempty"`       // 格式 "{lastCopiedAt}:{id}"，首页为空
    Limit        int       `json:"limit"`                  // 默认 50，上限 100
    IncludeTotal bool      `json:"includeTotal,omitempty"` // 仅首屏或切换筛选条件时传 true
}

// ClipItemSummary 列表卡片轻量 DTO（文本截断前 300 字符）
type ClipItemSummary struct {
    ID            string      `json:"id"`
    PrimaryType   PrimaryType `json:"primaryType"`
    Snippet       string      `json:"snippet"`       // plain_text 前 300 个 Unicode 字符
    Truncated     bool        `json:"truncated"`     // plain_text 超过 300 字符时为 true
    CharCount     int         `json:"charCount"`
    ByteSize      int64       `json:"byteSize"`
    PreviewMeta   string      `json:"previewMeta"`   // 原始 JSON 字符串（见 3.3 节）
    SourceAppID   string      `json:"sourceAppId"`
    SourceAppName string      `json:"sourceAppName"`
    IsPinned      bool        `json:"isPinned"`
    CollectionIDs []string    `json:"collectionIds"` // 当前所属有效收藏分组 ID 列表
    CopyCount     int         `json:"copyCount"`
    LastCopiedAt  int64       `json:"lastCopiedAt"`
}

// ListResult 列表分页响应
type ListResult struct {
    Items      []ClipItemSummary `json:"items"`
    NextCursor string            `json:"nextCursor"` // 无下一页时为空字符串
    HasMore    bool              `json:"hasMore"`
    TotalCount int64             `json:"totalCount"` // IncludeTotal=false 或 1~2 字短词截断时为 -1
}

// FileEntryStatus 详情视图中的单个文件状态
type FileEntryStatus struct {
    Path   string `json:"path"`
    Name   string `json:"name"`
    IsDir  bool   `json:"isDir"`
    Exists bool   `json:"exists"` // 带 200ms 超时保护探测得到
}

// ClipItemDetail 预览/编辑浮层按需加载的完整详情 DTO
type ClipItemDetail struct {
    ClipItemSummary
    PlainText string            `json:"plainText"`
    Files     []FileEntryStatus `json:"files,omitempty"`
    CreatedAt int64             `json:"createdAt"`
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
```

#### (2) `internal/config`（配置管理）

```go
package config

type AppConfig struct {
    GlobalShortcut      string   `json:"globalShortcut"`
    PopupPosition       string   `json:"popupPosition"` // "tray" | "cursor" | "center"
    LaunchAtLogin       bool     `json:"launchAtLogin"`
    MoveToTopOnPaste    bool     `json:"moveToTopOnPaste"`
    Theme               string   `json:"theme"` // "system" | "light" | "dark"
    PauseCapture        bool     `json:"pauseCapture"`
    RetentionDays       int      `json:"retentionDays"`
    MaxItems            int      `json:"maxItems"`
    MaxBlobSizeMB       int      `json:"maxBlobSizeMB"`
    MaxTextSizeMB       int      `json:"maxTextSizeMB"`
    IgnoreConcealed     bool     `json:"ignoreConcealed"`
    IgnoredAppBundleIDs []string `json:"ignoredAppBundleIDs"`
    DeviceID            string   `json:"deviceId"` // 首次启动自动生成的本机 UUIDv4
}

type Manager interface {
    Get() AppConfig
    Update(mutator func(*AppConfig) error) (AppConfig, error)
    Subscribe(listener func(oldCfg, newCfg AppConfig)) (unsubscribe func())
}
```

- **做什么**：原子读写 `config.json`（写临时文件再 `os.Rename`），维护内存快照，向监听者（快捷键重绑、托盘勾选态、前端主题）广播变更。
- **依赖什么**：仅标准库。

#### (3) `internal/platform`（系统原生能力抽象）

拆分为三个正交子接口：

```go
package platform

import "context"

type FormatData struct {
    UTI   string // public.utf8-plain-text, public.html, public.rtf, public.png, public.tiff
    Bytes []byte
}

type RawSnapshot struct {
    ChangeCount int64
    Formats     []FormatData
    FileURLs    []string // 解析自 public.file-url 的本地绝对路径列表
    IsSensitive bool     // 命中 ConcealedType / TransientType / AutoGeneratedType / 1Password 时为 true
    IsSelfWrite bool     // 命中 com.sunshow.clipgear.internal 标记时为 true
}

type AppInfo struct {
    BundleID string
    Name     string
}

type PopupPosition string

const (
    PositionTray   PopupPosition = "tray"
    PositionCursor PopupPosition = "cursor"
    PositionCenter PopupPosition = "center"
)

type ClipboardProvider interface {
    WatchChanges(ctx context.Context, pollIntervalMs int) (<-chan RawSnapshot, error)
    ReadCurrent() (*RawSnapshot, error)
    WriteFormats(formats []FormatData, fileURLs []string, markSelfWrite bool) error
}

type AppDetector interface {
    FrontmostApp() (*AppInfo, error)
    ExtractAppIconPNG(bundleID string) ([]byte, error)
}

type WindowIntegration interface {
    ConfigureFloatingPanel(nativeWindowPtr uintptr) error
    CapturePreviousApp(selfBundleID string) error // 若当前前台为 selfBundleID 则保留上一次外部应用记录
    ComputePopupOrigin(pos PopupPosition, winWidth, winHeight int) (x int, y int, err error)
    IsAccessibilityTrusted(promptUser bool) bool
    OpenAccessibilitySettings() error
    SetLaunchAtLogin(enabled bool) error
    RestoreFocusAndPaste(simulateCmdV bool) error
}
```

- **做什么**：隔离 macOS 系统调用。
- **依赖什么**：标准库；`darwin` 实现包依赖 macOS `Cocoa`、`ApplicationServices`、`ServiceManagement`。

#### (4) `internal/blob`（内容寻址文件与缩略图存储）

```go
package blob

type ImageMeta struct {
    BlobHash string // 归一化 PNG 的 SHA-256 hex
    Width    int
    Height   int
    ByteSize int64
}

type Manager interface {
    PutBytes(data []byte) (sha256Hex string, byteSize int64, err error)
    GetBytes(sha256Hex string) ([]byte, error)
    BlobPath(sha256Hex string) string
    SaveNormalizedImage(rawBytes []byte) (*ImageMeta, error) // 将 PNG/TIFF 解码并统一保存为标准 PNG
    GenerateThumbnail(blobHash string, maxHeightPx int) (thumbPath string, err error)
    ThumbPath(blobHash string) string // 固定规则：thumbs/<hash[0:2]>/<blobHash>_thumb.png
    HasAppIcon(bundleID string) bool
    SaveAppIcon(bundleID string, pngBytes []byte) (iconPath string, err error)
    IconPath(bundleID string) string
    DirSizes() (blobsBytes int64, thumbsBytes int64, err error)
    DeleteUnreferenced(referencedHashes map[string]struct{}) (deletedCount int, err error)
}
```

- **做什么**：管理 `blobs/`、`thumbs/`、`icons/` 文件生命周期；缩略图统一使用原图 `BlobHash` 寻址，不单独引入第二套哈希。
- **依赖什么**：标准库 `image`、`golang.org/x/image`。

#### (5) `internal/store`（SQLite 数据访问层）

```go
package store

import (
    "context"
    "clipgear/pkg/model"
)

type FormatRecord struct {
    UTIType    string
    ByteSize   int64
    InlineData []byte // ByteSize <= 16384 时非空
    BlobHash   string // ByteSize > 16384 或图片时非空
}

type UpsertRecord struct {
    ID            string
    ContentHash   string
    PrimaryType   model.PrimaryType
    PlainText     string
    CharCount     int
    ByteSize      int64
    PreviewMeta   string
    SourceAppID   string
    SourceAppName string
    DeviceID      string
    NowMs         int64
    Formats       []FormatRecord
}

type Store interface {
    UpsertClipItem(ctx context.Context, rec UpsertRecord) (itemID string, isDuplicate bool, err error)
    UpdateThumbReady(ctx context.Context, itemID string, previewMetaJSON string) error
    ListItems(ctx context.Context, q model.ListQuery, todayStartMs int64) (*model.ListResult, error)
    GetItemByID(ctx context.Context, id string) (*model.ClipItemDetail, []FormatRecord, error)
    UpdateItemText(ctx context.Context, id string, newText string, newHash string, newType model.PrimaryType, newMeta string, newFormat FormatRecord, nowMs int64) (survivingID string, err error)
    SetPinned(ctx context.Context, id string, pinned bool, nowMs int64) error
    TouchCopiedAt(ctx context.Context, id string, nowMs int64) error
    SoftDeleteItem(ctx context.Context, id string, nowMs int64) error
    ClearUnprotectedHistory(ctx context.Context, nowMs int64) (deletedCount int64, err error)

    ListCollections(ctx context.Context) ([]model.Collection, error)
    CreateCollection(ctx context.Context, id, name, icon string, nowMs int64) (*model.Collection, error)
    RenameCollection(ctx context.Context, id, name string, nowMs int64) error
    DeleteCollection(ctx context.Context, id string, nowMs int64) error
    SetItemCollections(ctx context.Context, itemID string, collectionIDs []string, nowMs int64) error

    ListRecentSourceApps(ctx context.Context, limit int) ([]model.SourceAppSummary, error)
    GetStorageStats(ctx context.Context) (*model.StorageStats, error)
    RunRetentionAndPurge(ctx context.Context, retentionDays int, maxItems int, tombstoneTTLms int64, nowMs int64) (referencedBlobs map[string]struct{}, err error)
    BulkInsertBenchmarkItems(ctx context.Context, items []UpsertRecord) error
    DeleteBenchmarkItems(ctx context.Context) (deletedCount int64, err error)
    Close() error
}
```

- **做什么**：封装全部 SQLite 读写事务、FTS5 检索、去重与编辑合并、分组关联及统计清理。
- **依赖什么**：`pkg/model`、`modernc.org/sqlite`。

#### (6) `internal/capture`（纯内存采集流水线）

```go
package capture

import (
    "context"
    "clipgear/internal/platform"
    "clipgear/pkg/model"
)

// IngestPayload 为经过过滤和分类后的纯内存待入库载荷
type IngestPayload struct {
    PrimaryType   model.PrimaryType
    PlainText     string
    PreviewMeta   map[string]any
    RawImageBytes []byte              // PrimaryType == TypeImage 时存放原始 PNG/TIFF 字节
    FileURLs      []string            // PrimaryType == TypeFile 时存放绝对路径列表
    ExtraFormats  []platform.FormatData // 文本/富文本附带的 HTML、RTF 等原始字节
    SourceApp     platform.AppInfo
}

type IngestSink interface {
    Ingest(ctx context.Context, payload IngestPayload) error
}

type Coordinator struct { /* ... */ }
func (c *Coordinator) Run(ctx context.Context) error
```

- **做什么**：监听 `ClipboardProvider.WatchChanges`，执行暂停状态、自写回环、敏感标记、应用黑名单及大小阈值检查，识别 `PrimaryType` 并提取富文本前景/背景色或链接/颜色元数据，组装 `IngestPayload` 交给 `IngestSink`（由 `history.Service` 实现）。**不直接读写磁盘或数据库**。
- **依赖什么**：`pkg/model`、`internal/config`、`internal/platform`。

#### (7) `internal/history`（核心领域编排服务）

```go
package history

type EventEmitter interface {
    Emit(eventName string, payload any)
}

type Service interface {
    capture.IngestSink
    ListItems(ctx context.Context, q model.ListQuery) (*model.ListResult, error)
    GetItemDetail(ctx context.Context, id string) (*model.ClipItemDetail, error)
    UpdateItemText(ctx context.Context, id string, newText string) (*model.ClipItemDetail, error)
    PasteItem(ctx context.Context, id string, mode model.PasteMode) error
    SetPinned(ctx context.Context, id string, pinned bool) error
    DeleteItem(ctx context.Context, id string) error
    ClearUnprotectedHistory(ctx context.Context) (int64, error)

    ListCollections(ctx context.Context) ([]model.Collection, error)
    CreateCollection(ctx context.Context, name string) (*model.Collection, error)
    RenameCollection(ctx context.Context, id, name string) error
    DeleteCollection(ctx context.Context, id string) error
    SetItemCollections(ctx context.Context, itemID string, collectionIDs []string) error

    GetStorageStats(ctx context.Context) (*model.StorageStats, error)
    ListRecentSourceApps(ctx context.Context) ([]model.SourceAppSummary, error)
    RunMaintenanceNow(ctx context.Context) error
    RunBenchmark(ctx context.Context, count int) (*model.BenchmarkReport, error)
    ClearBenchmarkData(ctx context.Context) (int64, error)
}
```

- **做什么**：统一编排 `store` 与 `blob` 落盘（如将原始图片交由 `blob.SaveNormalizedImage` 转标准 PNG 后再计算 `content_hash` 并入库、异步生成缩略图、首次遇到某 `BundleID` 时提取缓存应用图标）、组装粘贴内容并调用 `WindowIntegration.RestoreFocusAndPaste`、发送跨窗口事件。
- **依赖什么**：`pkg/model`、`internal/config`、`internal/platform`、`internal/blob`、`internal/store`、`internal/capture`。

#### (8) `internal/app`（Wails v3 前后端绑定契约与事件清单）

向前端 TypeScript 暴露单个清晰的门面服务 `ClipGearBinding`：

- **历史与粘贴**：`ListItems(q)`、`GetItemDetail(id)`、`UpdateItemText(id, newText)`、`PasteItem(id, mode)`、`SetPinned(id, pinned)`、`DeleteItem(id)`、`ClearUnprotectedHistory()`
- **收藏分组**：`ListCollections()`、`CreateCollection(name)`、`RenameCollection(id, name)`、`DeleteCollection(id)`、`SetItemCollections(itemID, collectionIDs)`
- **配置、窗口与系统权限**：
  - `GetConfig() AppConfig`
  - `UpdateConfig(patch AppConfig) error`（若全局快捷键重绑冲突，返回明确错误消息供设置页内联展示，并回退旧快捷键或保持无快捷键可用态）
  - `SetPauseCapture(paused bool) error`
  - `HidePopup()`、`OpenSettingsWindow()`、`QuitApp()`
  - `GetAccessibilityStatus() bool`、`RequestAccessibilityPermission()`
  - `OpenDataDirectory() error`
- **维护与压测**：`GetStorageStats()`、`ListRecentSourceApps()`、`RunMaintenanceNow()`、`RunBenchmark(count)`、`ClearBenchmarkData()`

**后端推送前端的 Wails 事件清单**：

| 事件名 | 载荷结构 | 触发时机与前端响应 |
| --- | --- | --- |
| `clip:changed` | `{"reason": "ingested" \| "updated" \| "deleted" \| "thumb_ready", "itemId": "..."}` | 条目新增/置顶/编辑/删除/缩略图就绪时，前端刷新当前可见页与分组计数 |
| `popup:shown` | `{"accessibilityTrusted": true}` | 主悬浮窗每次被唤起时，前端重置选中索引到第 0 项并更新权限引导条显示状态 |
| `config:changed` | `AppConfig` | 配置或托盘「暂停记录」切换时，主窗口与设置窗口同步主题、暂停指示点及快捷键状态 |
| `shortcut:conflict` | `{"shortcut": "...", "message": "..."}` | 启动时全局快捷键被其他软件占用时通知设置视图提示冲突 |
| `app:toast` | `{"level": "warn" \| "error", "message": "..."}` | 磁盘写失败或系统粘贴异常时向可见窗口弹出非阻塞提示 |

---

## 3. 数据存储与检索引擎设计

### 3.1 本地数据目录布局

默认根路径使用 `os.UserConfigDir()` 下的 `ClipGear` 目录（macOS 为 `~/Library/Application Support/ClipGear/`），可通过环境变量 `CLIPGEAR_DATA_DIR` 覆盖：

```text
~/Library/Application Support/ClipGear/
├── clipgear.db               # SQLite 主库（WAL 模式）
├── clipgear.db-wal
├── clipgear.db-shm
├── config.json               # 用户偏好配置
├── blobs/                    # 内容寻址原始负载：blobs/<hash[0:2]>/<sha256>
├── thumbs/                   # 图片缩略图：thumbs/<hash[0:2]>/<sha256>_thumb.png
├── icons/                    # 来源应用图标：icons/<bundle_id>.png
└── logs/                     # 滚动运行日志：clipgear.log
```

**SQLite 连接策略**：
- 写连接池 `SetMaxOpenConns(1)`，写事务串行排队，杜绝并发写入触发 `SQLITE_BUSY`。
- 读连接池 `SetMaxOpenConns(4)`，启用并发只读查询。
- 初始化 PRAGMA：`journal_mode = WAL`、`synchronous = NORMAL`、`foreign_keys = ON`、`busy_timeout = 5000`、`temp_store = MEMORY`、`cache_size = -20000`。

### 3.2 SQLite Schema 定义（`VACUUM` 安全 FTS5 设计）

为防止 SQLite 执行 `VACUUM` 时重排隐式 `rowid` 导致 FTS5 外部内容索引错位，`clip_items` 显式声明 `seq INTEGER PRIMARY KEY AUTOINCREMENT` 作为稳定的 `content_rowid`，同时对业务主键 `id TEXT` 建立 `NOT NULL UNIQUE` 约束供外键关联：

```sql
-- 1. 剪贴板主记录表
CREATE TABLE IF NOT EXISTS clip_items (
    seq             INTEGER PRIMARY KEY AUTOINCREMENT, -- 稳定物理行号，绑定 FTS5 content_rowid，VACUUM 永不重排
    id              TEXT NOT NULL UNIQUE,              -- UUIDv7 业务唯一标识（外键与跨端同步主键）
    content_hash    TEXT NOT NULL,                     -- 归一化内容 SHA-256 hex
    primary_type    TEXT NOT NULL,                     -- 'text' | 'richtext' | 'link' | 'color' | 'image' | 'file'
    plain_text      TEXT NOT NULL DEFAULT '',          -- 纯文本内容 / URL / 换行文件路径列表
    char_count      INTEGER NOT NULL DEFAULT 0,        -- plain_text Unicode 字符数
    byte_size       INTEGER NOT NULL DEFAULT 0,        -- 主负载字节数
    preview_meta    TEXT NOT NULL DEFAULT '{}',        -- JSON 扩展元数据（见 3.3 节）
    source_app_id   TEXT NOT NULL DEFAULT '',          -- 来源应用 Bundle ID
    source_app_name TEXT NOT NULL DEFAULT '',          -- 来源应用名称
    is_pinned       INTEGER NOT NULL DEFAULT 0,        -- 0 或 1
    copy_count      INTEGER NOT NULL DEFAULT 1,        -- 累计复制次数
    last_copied_at  INTEGER NOT NULL,                  -- 最新复制时间（Unix ms）
    created_at      INTEGER NOT NULL,                  -- 首次创建时间（Unix ms）
    updated_at      INTEGER NOT NULL,                  -- 最后变更时间（Unix ms，同步预留）
    deleted_at      INTEGER DEFAULT NULL,              -- 软删除时间戳（Unix ms，同步墓碑预留）
    device_id       TEXT NOT NULL DEFAULT ''           -- 本机设备 UUID（同步预留）
);

-- 唯一活跃哈希索引：未删除记录中同一 content_hash 唯一
CREATE UNIQUE INDEX IF NOT EXISTS idx_clip_items_active_hash
    ON clip_items(content_hash) WHERE deleted_at IS NULL;

-- 主时间轴游标分页索引
CREATE INDEX IF NOT EXISTS idx_clip_items_timeline
    ON clip_items(last_copied_at DESC, id DESC) WHERE deleted_at IS NULL;

-- 按类型筛选 + 时间轴复合索引
CREATE INDEX IF NOT EXISTS idx_clip_items_type_timeline
    ON clip_items(primary_type, last_copied_at DESC, id DESC) WHERE deleted_at IS NULL;

-- 置顶筛选索引
CREATE INDEX IF NOT EXISTS idx_clip_items_pinned_timeline
    ON clip_items(last_copied_at DESC, id DESC) WHERE is_pinned = 1 AND deleted_at IS NULL;

-- 来源应用索引（支持最近来源列表与压测数据精准清理）
CREATE INDEX IF NOT EXISTS idx_clip_items_source_app
    ON clip_items(source_app_id) WHERE deleted_at IS NULL;

-- 2. 多格式原始负载表（支撑原格式多 UTI 写回）
CREATE TABLE IF NOT EXISTS clip_formats (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    item_id     TEXT NOT NULL REFERENCES clip_items(id) ON DELETE CASCADE,
    uti_type    TEXT NOT NULL,                         -- public.utf8-plain-text, public.html, public.rtf, public.png, public.file-url
    byte_size   INTEGER NOT NULL,
    inline_data BLOB DEFAULT NULL,                     -- byte_size <= 16384 且非图片时内联保存
    blob_hash   TEXT DEFAULT NULL                      -- byte_size > 16384 或图片时指向 blobs/ 文件
);

CREATE INDEX IF NOT EXISTS idx_clip_formats_item ON clip_formats(item_id);
CREATE INDEX IF NOT EXISTS idx_clip_formats_blob ON clip_formats(blob_hash) WHERE blob_hash IS NOT NULL;

-- 3. 自定义收藏分组表
CREATE TABLE IF NOT EXISTS collections (
    id          TEXT PRIMARY KEY,                      -- UUIDv7
    name        TEXT NOT NULL,
    icon        TEXT NOT NULL DEFAULT 'folder',
    sort_order  INTEGER NOT NULL DEFAULT 0,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    deleted_at  INTEGER DEFAULT NULL
);

-- 4. 收藏分组与条目多对多关联表
CREATE TABLE IF NOT EXISTS collection_items (
    collection_id TEXT NOT NULL REFERENCES collections(id) ON DELETE CASCADE,
    item_id       TEXT NOT NULL REFERENCES clip_items(id) ON DELETE CASCADE,
    added_at      INTEGER NOT NULL,
    PRIMARY KEY (collection_id, item_id)
);

-- 反向索引：加速查询单条记录所属分组及清理豁免判断
CREATE INDEX IF NOT EXISTS idx_collection_items_item
    ON collection_items(item_id, collection_id);

-- 5. FTS5 全文检索虚拟表（显式绑定稳定列 seq）
CREATE VIRTUAL TABLE IF NOT EXISTS clip_fts USING fts5(
    plain_text,
    source_app_name,
    content='clip_items',
    content_rowid='seq',
    tokenize='trigram case_sensitive 0'
);

-- FTS5 自动同步触发器（仅在检索相关列变化时触发，避免置顶/缩略图/时间戳更新引发重分词）
CREATE TRIGGER IF NOT EXISTS trg_clip_items_ai AFTER INSERT ON clip_items
WHEN NEW.deleted_at IS NULL BEGIN
    INSERT INTO clip_fts(rowid, plain_text, source_app_name)
    VALUES (NEW.seq, NEW.plain_text, NEW.source_app_name);
END;

CREATE TRIGGER IF NOT EXISTS trg_clip_items_ad AFTER DELETE ON clip_items
WHEN OLD.deleted_at IS NULL BEGIN
    INSERT INTO clip_fts(clip_fts, rowid, plain_text, source_app_name)
    VALUES ('delete', OLD.seq, OLD.plain_text, OLD.source_app_name);
END;

CREATE TRIGGER IF NOT EXISTS trg_clip_items_au
AFTER UPDATE OF plain_text, source_app_name, deleted_at ON clip_items BEGIN
    INSERT INTO clip_fts(clip_fts, rowid, plain_text, source_app_name)
    SELECT 'delete', OLD.seq, OLD.plain_text, OLD.source_app_name
    WHERE OLD.deleted_at IS NULL;

    INSERT INTO clip_fts(rowid, plain_text, source_app_name)
    SELECT NEW.seq, NEW.plain_text, NEW.source_app_name
    WHERE NEW.deleted_at IS NULL;
END;
```

### 3.3 多格式存储约定与 `preview_meta` JSON 规范

#### 特殊格式的 `clip_formats` 落地规则

1. **图片归一化单份存储（消除 TIFF 膨胀与 GC 不一致）**：
   - 无论系统剪贴板提供的是 `public.png` 还是 `public.tiff`（macOS 原生截图默认为大体积 TIFF），`history.Service.Ingest` 均调用 `blob.SaveNormalizedImage` 解码并编码为唯一一份标准 PNG 存入 `blobs/<h[0:2]>/<blobHash>`。
   - `clip_formats` 中仅写入单条 `uti_type = "public.png"`、`blob_hash = <blobHash>` 记录（不保存原始 `public.tiff`），缩略图保存至 `thumbs/<h[0:2]>/<blobHash>_thumb.png`。因此 `clip_formats.blob_hash`、`preview_meta.blobHash`、`blobs/` 与 `thumbs/` 全链路严格共用同一个 `blobHash`。
2. **多文件 URL 序列化约定**：
   - `PrimaryType == TypeFile` 时，将排序去重后的本地绝对路径切片 `[]string` 序列化为 UTF-8 JSON 数组字节（例如 `["/Users/a/1.txt","/Users/a/2.txt"]`），以 `uti_type = "public.file-url"` 存入 `clip_formats`（`≤ 16KB` 存 `inline_data`，`> 16KB` 存 `blobs/`）。
   - 执行原格式粘贴时，反序列化该 JSON 数组还原为 `fileURLs []string` 传给 `ClipboardProvider.WriteFormats`。

#### `preview_meta` JSON 字段规范

- `richtext`：`{"textColor": "#F5F5F7", "bgColor": "#1E1E20"}`（解析 HTML 行内样式或 RTF 颜色表首段前景/背景色；非透明背景时卡片还原背景色与文字色）。
- `color`：`{"hex": "#0A84FF", "rgba": "rgba(10, 132, 255, 1)"}`。
- `link`：`{"host": "github.com", "scheme": "https"}`。
- `image`：`{"blobHash": "...", "thumbReady": true, "width": 1280, "height": 800, "format": "png"}`。
- `file`：`{"count": 2, "firstName": "report.pdf", "firstPath": "/Users/...", "isDir": false}`。
- `text`：`{}`。

### 3.4 主类型判定、去重归并与编辑冲突合并规则

#### 主类型判定优先级（由高到低）

1. **`file`**：快照包含 `public.file-url` 且解析出至少 1 个本地路径（优先于图片检查，避免将 Finder 文件附带的图标 `public.tiff` 误判为图片）。
2. **`image`**：快照包含 `public.png` 或 `public.tiff`，且 `public.utf8-plain-text` 为空。
3. **文本族细分**（`public.utf8-plain-text` 非空，设 `trimmed := strings.TrimSpace(plainText)`）：
   - 单行且严格匹配 `http://` 或 `https://` 合法 URL → **`link`**；
   - 单行且严格匹配十六进制颜色（`#RGB`、`#RRGGBB`、`#RRGGBBAA`）或 `rgb()` / `rgba()` / `hsl()` → **`color`**；
   - 同时包含 `public.html` 或 `public.rtf` → **`richtext`**；
   - 其余情况 → **`text`**。

#### 归一化 `content_hash` 与重复复制归并

- `file`：`SHA256("file:" + strings.Join(sortedFilePaths, "\n"))`。
- `image`：`SHA256("image:" + normalizedPNGBytes)`。
- `text` / `richtext` / `link` / `color`：`SHA256("text:" + plainText)`。
- **重复复制归并**：当未删除记录中已存在相同 `content_hash` 时，在单事务中更新原记录的 `last_copied_at = now`、`updated_at = now`、`copy_count = copy_count + 1`、`primary_type`、`preview_meta`、`source_app_id`、`source_app_name`，并用最新快照替换其 `clip_formats`；**原记录的 `id`、`is_pinned` 及 `collection_items` 分组归属保持不变**。

#### 预览浮层编辑文本时的重分类与哈希冲突合并

用户在预览浮层修改文本并保存时：
1. 后端对 `newText` 重新执行文本族细分规则（自动判定为 `link`、`color` 或 `text`），重算 `preview_meta` 与 `newHash = SHA256("text:" + newText)`。
2. 在单事务中检查是否存在另一条 `id != currentID AND deleted_at IS NULL AND content_hash = newHash` 的活跃记录 `conflictItem`：
   - 若不存在冲突：直接更新当前记录的 `plain_text`、`char_count`、`byte_size`、`content_hash`、`primary_type`、`preview_meta`、`updated_at`，并将 `clip_formats` 替换为单条 `public.utf8-plain-text`。
   - 若存在冲突记录 `conflictItem`：将 `conflictItem` 的置顶状态（`is_pinned = current.is_pinned OR conflict.is_pinned`）与 `collection_items` 关联迁移合并到当前记录 `currentID` 上，先将 `conflictItem` 软删除（`deleted_at = now`，释放唯一活跃哈希索引槽位），再完成 `currentID` 的文本与 `newHash` 更新。编辑操作始终成功且不丢失任何收藏关系。

### 3.5 双路径检索、收藏分组关联与计数规则

#### 查询与排序规则
所有列表查询（含内置筛选标签与自定义收藏分组视图）统一按 `clip_items.last_copied_at DESC, clip_items.id DESC` 游标分页（自定义分组通过 `EXISTS (SELECT 1 FROM collection_items ci JOIN collections c ON c.id = ci.collection_id WHERE ci.collection_id = :cid AND ci.item_id = clip_items.id AND c.deleted_at IS NULL)` 过滤，利用 `idx_clip_items_timeline` 顺序与 `(collection_id, item_id)` 主键精确查找）。

#### 检索路由与总数统计（`TotalCount`）规则

1. **何时统计总数**：仅当 `IncludeTotal == true`（首屏加载、切换筛选标签或搜索词变更的第一页）才计算总数；后续向下滚动翻页（`Cursor != ""`）一律跳过计数并返回 `TotalCount: -1`，前端复用首屏计数。
2. **无搜索词**：走对应复合索引分页，并在 `IncludeTotal == true` 时执行索引覆盖 `COUNT(*)`，返回精确 `TotalCount`。
3. **关键词 Unicode 字符数 ≥ 3**：将输入按空白拆分为多词（AND 关系），转义双引号后构造 FTS5 短语查询 `"word1" "word2"`，通过 `clip_fts.rowid = clip_items.seq` 关联过滤并分页；`IncludeTotal == true` 时通过 FTS5 关联查询返回精确匹配总数。
4. **关键词 Unicode 字符数 1 ~ 2**：沿 `idx_clip_items_timeline` 倒序扫描匹配 `(INSTR(LOWER(plain_text), LOWER(:kw)) > 0 OR INSTR(LOWER(source_app_name), LOWER(:kw)) > 0)`，**最多读取 `Limit + 1` 条（如 51 条）即立即停止扫描**：
   - 若命中数 `<= Limit`（未满一页），`HasMore = false`，`TotalCount` 返回实际精确条数；
   - 若命中数 `== Limit + 1`（超过一页），截取前 `Limit` 条返回，`HasMore = true`，`TotalCount = -1`（前端底部状态栏对 `TotalCount == -1 && HasMore == true` 展示为 `50+ 条匹配记录`，避免全表扫描大文本导致耗时劣化）。

---

## 4. 核心运行时流程与前端交互设计

### 4.1 后台剪贴板采集流水线

1. `darwin.ClipboardProvider` 每 `250ms` 比对 `[NSPasteboard generalPasteboard].changeCount`，未变化时直接返回。
2. 变化时原子读取剪贴板格式列表与当前 `NSWorkspace.frontmostApplication`。
3. `capture.Coordinator` 执行内存过滤（任一命中即丢弃）：
   - `config.PauseCapture == true`；
   - `snapshot.IsSelfWrite == true`（含 `com.sunshow.clipgear.internal`）；
   - `config.IgnoreConcealed == true && snapshot.IsSensitive == true`（含 `org.nspasteboard.ConcealedType`、`org.nspasteboard.TransientType`、`org.nspasteboard.AutoGeneratedType`、`com.agilebits.onepassword`）；
   - 来源 `BundleID` 命中 `config.IgnoredAppBundleIDs`（默认含 `com.apple.keychainaccess`、`com.1password.1password`、`com.bitwarden.desktop`）。
4. 超限熔断：单格式字节超过 `MaxBlobSizeMB`（默认 `50MB`）或纯文本超过 `MaxTextSizeMB`（默认 `5MB`）时跳过超限格式；若无剩余有效内容则整条跳过并记录 warn 日志。
5. `history.Service.Ingest` 执行持久化副作用：
   - 若为图片，调用 `blob.SaveNormalizedImage` 存为标准 PNG 并获取 `BlobHash` 与宽高；
   - 写入 SQLite 事务与大于 `16KB` 的文本格式 `blobs/` 文件；
   - 若 `!blob.HasAppIcon(bundleID)`，异步提取并缓存 `icons/<bundleId>.png`；
   - 若为图片，投递到有界后台缩略图队列生成 `240px` 高缩略图，完成后调用 `store.UpdateThumbReady` 并发送 `clip:changed`（`reason: "thumb_ready"`）。

### 4.2 系统托盘、悬浮窗焦点生命周期与自动粘贴

#### 菜单栏托盘与应用退出路径
应用以 `NSApplicationActivationPolicyAccessory` 模式运行（不占用 Dock 图标）：
- **左键点击菜单栏图标**：切换主悬浮窗显示/隐藏（等价全局快捷键）。
- **右键点击（或 `⌃`+左键）菜单栏图标**：弹出系统原生托盘菜单，包含：
  1. `显示 ClipGear`（附当前快捷键提示）
  2. `暂停剪贴板记录`（勾选切换态，与设置页和主窗顶部状态点实时同步）
  3. 分隔线
  4. `偏好设置...`（打开 `SettingsView` 窗口）
  5. `退出 ClipGear`（优雅关闭后台协程、SQLite 连接池并退出进程）
- 此外，`SettingsView` 窗口左下角常驻提供「退出 ClipGear」按钮，主悬浮窗支持 `⌘Q` 退出应用，确保任何使用习惯下均有明确退出入口。

#### 悬浮窗焦点与失焦自动收起规则
- 主悬浮窗配置为 macOS 浮动面板（`CanJoinAllSpaces | FullScreenAuxiliary`）。
- **失焦自动隐藏**：当主悬浮窗处于可见状态且失去键盘焦点（点击外部其他应用窗口，触发窗口 `blur` / `windowDidResignKey`）时自动隐藏，**但以下两种内部交互期间临时挂起失焦隐藏**：
  1. 从主悬浮窗点击齿轮或按 `⌘,` 打开 `SettingsView` 的切换瞬间（主悬浮窗主动隐藏并将焦点平滑移交 `SettingsView`）；
  2. 正在弹出窗口内原生右键菜单期间。

#### 唤起与自动粘贴闭环
1. 按下全局快捷键（默认 `⇧⌘V`）或左键点击托盘图标：
   - 若主弹窗可见则立即隐藏；
   - 若不可见：先调用 `CapturePreviousApp("com.sunshow.clipgear")`（若当前前台恰好是 ClipGear 的设置窗口，则保持此前记录的外部目标应用不被覆盖），计算窗口坐标（`tray` / `cursor` 自动贴边防越界 / `center`），显示主弹窗并发送 `popup:shown`。
2. 触发粘贴（`↩`、双击卡片、`⌘1`~`⌘9` 或 `⇧↩`）：
   - `original` 模式写回该条目全部 `clip_formats`（文件条目还原 `fileURLs`）并附带 `com.sunshow.clipgear.internal`；`plaintext` 模式仅写回 `plain_text` 并附带防回环标记；
   - 若 `MoveToTopOnPaste == true`，更新 `last_copied_at = now`；
   - 立即隐藏主弹窗；
   - 检测 `IsAccessibilityTrusted(false)`：已授权则恢复外部目标应用焦点并发送 `CGEvent` `⌘V`；未授权则仅恢复外部目标应用焦点（内容已在剪贴板中，可手动 `⌘V`），不中断流程。

### 4.3 前端界面与快捷键规格

#### 主悬浮窗（`PopupView`，`420 × 760`）四段式布局
1. **顶部工具栏**：搜索框（`120ms` 防抖）+ 暂停记录琥珀色指示徽标（点击可恢复）+ 偏好设置齿轮按钮。
2. **分类与分组标签栏**：固定标签（`全部`、`📌`、`今天`、`文本`、`图片`、`链接`、`文件`、`颜色`）+ 自定义收藏分组标签 + 末尾 `+` 新建按钮（右键自定义分组可重命名或删除）。
3. **虚拟卡片列表（`@tanstack/vue-virtual`）**：
   - 仅渲染可见区约 12~15 张卡片；
   - 卡片左侧渲染来源 App 图标，中间展示内容摘要/富文本着色/色块/缩略图/文件名摘要（注：**列表阶段不执行磁盘 `os.Stat`**，保证极端挂载盘场景下列表翻页恒定 `< 25ms`），右上角显示时间，右下角显示置顶标记与前 9 项 `⌘1`~`⌘9` 角标；
   - 卡片上下文菜单：粘贴、纯文本粘贴、预览/编辑、置顶/取消置顶、加入收藏分组（多选勾选）、删除。
4. **底部状态栏**：左侧显示总记录数（`47,907 条记录` 或短词多页时的 `50+ 条匹配记录`），右侧在未授予辅助功能权限时显示「开启自动粘贴权限」快捷入口。

#### 快速预览与编辑浮层（`Space` / `⌘Y`）
- 调用 `GetItemDetail(id)` 加载完整 `plain_text`；若为 `file` 类型，后端在 `GetItemDetail` 内对每个路径执行带 **`200ms` 超时隔离** 的异步 `os.Stat` 检测（防止失效的 `/Volumes/...` 网络挂载盘阻塞），在浮层文件列表中标注「文件已移除」状态。
- 支持文本编辑并保存（按 3.4 节规则重分类与合并冲突）及高清原图预览。

#### 快捷键完整定义

| 快捷键 | 触发条件与作用域 | 行为 |
| --- | --- | --- |
| `⇧⌘V`（可自定义） | 系统全局 | 切换主悬浮窗显示 / 隐藏 |
| `↑` / `↓` | 主悬浮窗（预览浮层关闭时） | 上下移动选中卡片 |
| 直接输入可见字符 / `⌘F` | 主悬浮窗（预览浮层关闭时） | 自动聚焦搜索框并输入检索词 |
| `Space` | 主悬浮窗且**搜索框文本为空**时 | 拦截空格输入，打开/关闭当前选中项预览浮层 |
| `⌘Y` | 主悬浮窗任意状态（含搜索框有词时） | 打开/关闭当前选中项预览浮层 |
| `Tab` / `⇧Tab` | 主悬浮窗（预览浮层关闭时） | 左右切换顶部筛选标签与自定义分组 |
| `↩` | 主悬浮窗 | 原格式粘贴当前选中项并关闭弹窗 |
| `⇧↩` | 主悬浮窗 | 纯文本粘贴当前选中项并关闭弹窗 |
| `⌘1` ~ `⌘9` | 主悬浮窗 | 直接原格式粘贴当前列表前 1~9 项 |
| `⌘P` | 主悬浮窗 | 切换当前选中项置顶（📌）状态 |
| `⌘⌫` | 主悬浮窗 | 软删除当前选中项 |
| `⌘,` | 主悬浮窗 | 打开偏好设置窗口 |
| `⌘Q` | 主悬浮窗 / 设置窗口 | 退出 ClipGear 应用 |
| `Esc` | 主悬浮窗 | 预览编辑中取消编辑 → 关闭预览浮层 → 清空非空搜索词 → 隐藏主弹窗 |

#### 独立偏好设置窗口（`SettingsView`，`640 × 480`）
包含四个标签页（底部常驻「退出 ClipGear」按钮）：
1. **通用与快捷键**：全局快捷键录制（冲突时红字内联提示）、唤起位置、开机自启、粘贴后移至顶部、主题切换、辅助功能权限状态与一键跳转授权。
2. **存储与清理**：保留天数、最大条数上限、单文件/文本体积上限、磁盘占用明细（数据库 / 原图 / 缩略图）、「立即执行维护清理」与「清空未收藏历史」按钮。
3. **隐私与过滤**：忽略敏感剪贴板内容开关、应用黑名单管理（支持从 `ListRecentSourceApps` 下拉点选添加或手动输入 Bundle ID；查询自动排除 `dev.clipgear.benchmark` 与自身 `com.sunshow.clipgear`）。
4. **关于与压测工具**：版本号、打开数据目录、一键生成 `50,000` / `100,000` 条压测数据（所有压测记录固定标记 `source_app_id = "dev.clipgear.benchmark"` 并返回 `BenchmarkReport` 实测 P95 耗时）及「一键清除压测数据」（精准删除 `source_app_id = "dev.clipgear.benchmark"` 的记录并执行孤儿 Blob GC，零误伤真实历史）。

### 4.4 自定义二进制资源服务（`AssetHandler`）

在 Wails v3 `AssetServer.Middleware` 中拦截 `/local-assets/` 前缀请求：
- `GET /local-assets/thumb/{hash}` → `thumbs/<h[0:2]>/<hash>_thumb.png`，`Cache-Control: public, max-age=31536000, immutable`；
- `GET /local-assets/blob/{hash}` → `blobs/<h[0:2]>/<hash>`，`Cache-Control: public, max-age=31536000, immutable`；
- `GET /local-assets/icon/{bundleId}` → `icons/<bundleId>.png`（缺失时返回内置默认应用 SVG 图标），`Cache-Control: public, max-age=86400`。
- **路径安全校验**：严格校验 `{hash}` 为 64 位小写十六进制字符，`{bundleId}` 仅匹配 `^[a-zA-Z0-9._-]+$` 且不含 `..`，非法请求直接返回 `400 Bad Request`。

---

## 5. 配置文件默认值与生命周期维护

### 5.1 `config.json` 默认值

```json
{
  "globalShortcut": "Shift+Super+V",
  "popupPosition": "tray",
  "launchAtLogin": false,
  "moveToTopOnPaste": true,
  "theme": "system",
  "pauseCapture": false,
  "retentionDays": 0,
  "maxItems": 0,
  "maxBlobSizeMB": 50,
  "maxTextSizeMB": 5,
  "ignoreConcealed": true,
  "ignoredAppBundleIDs": [
    "com.apple.keychainaccess",
    "com.1password.1password",
    "com.bitwarden.desktop"
  ],
  "deviceId": "<首次启动自动生成>"
}
```

### 5.2 分组删除、自动清理豁免与孤儿文件 GC

1. **删除自定义收藏分组（`DeleteCollection`）**：在单事务中设置 `collections.deleted_at = now`，并**物理删除 `collection_items` 中属于该 `collection_id` 的关联行**（原剪贴板条目本身保留在历史记录中，但不再因已删除的分组而永久豁免自动清理）。
2. **后台定期维护（启动后 1 分钟首次执行，之后每 6 小时执行一次）**：
   - **过期与超量软删除**：若 `retentionDays > 0` 或 `maxItems > 0`，仅对满足淘汰条件且满足 **`is_pinned = 0` 且不存在有效分组关联（`NOT EXISTS (SELECT 1 FROM collection_items ci JOIN collections c ON c.id = ci.collection_id WHERE ci.item_id = clip_items.id AND c.deleted_at IS NULL)`）** 的记录设置 `deleted_at = now`。
   - **过期墓碑物理清理**：物理删除 `deleted_at IS NOT NULL AND deleted_at < now - 7d` 的记录（级联删除其 `clip_formats`）。
   - **孤儿文件 GC**：汇总当前 `clip_formats` 表中所有非空 `blob_hash` 集合，调用 `blob.DeleteUnreferenced` 清理无引用的 `blobs/` 原文件与对应 `thumbs/` 缩略图。

---

## 6. 错误处理与异常降级矩阵

| 异常场景 | 处理与降级行为 |
| --- | --- |
| 未授予 macOS 辅助功能权限 | 不中断粘贴：内容照常写回系统剪贴板并恢复外部窗口焦点（用户手动按 `⌘V` 即可），主弹窗底部显示轻量授权入口 |
| 全局快捷键被其他软件占用 | 启动不崩溃，保留托盘点击唤起能力，触发 `shortcut:conflict` 事件并在设置页内联报错提示更换快捷键 |
| 剪贴板图片字节损坏无法解码 | 记录 warn 日志；若伴随未超限纯文本则降级保存为 `text`，否则安全丢弃该次快照 |
| Finder 引用的本地文件已被移除或位于离线挂载盘 | 列表查询不做磁盘 I/O；打开详情预览时带 `200ms` 超时探测，离线或缺失标记 `exists: false` 灰显提示，仍可复制路径文本 |
| 预览编辑修改后的文本与已有历史内容重复 | 自动合并已有冲突记录的置顶与收藏分组关系并软删除旧重复项，避免唯一索引报错 |
| 数据库写繁忙或磁盘空间不足 | 单写连接 + `busy_timeout = 5000` 消除锁竞争；磁盘写入错误捕获后发送 `app:toast` 提示用户，严禁 panic |

---

## 7. 测试策略与性能验收目标

### 7.1 自动化测试分层

1. **纯 Go 单元测试（`internal/capture`、`internal/store`、`internal/blob`、`internal/history`）**：
   - 使用临时目录 SQLite 与 `MockPlatformAdapter`，无 GUI 依赖；
   - 验证全部 6 种主类型分类优先级（含 Finder 文件携带 TIFF 图标防误判、图片统一转 PNG 单哈希存储）；
   - 验证自写防回环、敏感标记拦截、黑名单过滤、超限熔断；
   - 验证重复复制归并（保留置顶与收藏分组）及预览编辑文本撞哈希自动合并；
   - 验证 SQLite 执行 `VACUUM` 前后 FTS5 `trigram` 索引完整性不受影响；
   - 验证 FTS5 `trigram`（≥3 字符中英文、驼峰类名、引号转义）与 1~2 字符短词 `Limit+1` 截断检索；
   - 验证删除分组后豁免解除、过期/超量清理对置顶和有效收藏项 100% 豁免、压测数据精准清除及孤儿 Blob 回收。
2. **macOS 原生适配集成测试（`internal/platform/darwin`）**：
   - 验证多格式写回与读取闭环、多文件 URL 往返一致性、防回环标记识别及 `CapturePreviousApp` 自过滤逻辑。
3. **前端组件与交互测试（Vitest + Vue Test Utils）**：
   - 验证键盘上下导航、`Space`（空搜索框）与 `⌘Y`（任意态）预览切换、`⌘1~9` 速贴、`Esc` 四级返回栈与分组切换。

### 7.2 务实性能验收指标（基于 50,000 ~ 100,000 条混合压测数据集）

- **常规检索（关键词 ≥ 3 字符，FTS5 Trigram）**：P95 `< 80 ms`
- **短词检索（关键词 1 ~ 2 字符，索引流式匹配前 50 条）**：P95 `< 150 ms`
- **列表游标翻页（50 条/页，无关键词）**：P95 `< 25 ms`
- **预热悬浮窗快捷键唤起就绪**：P95 `< 80 ms`
- **后台静默监听空闲 CPU 占用**：`< 1.0%`
