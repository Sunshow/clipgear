# ClipGear 子项目 1（桌面端核心与 macOS 原生体验）Implementation Plan

> **For agentic workers:** REQUIRED: Use superpowers:subagent-driven-development (if subagents available) or superpowers:executing-plans to implement this plan. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 构建基于 Go + Wails v3 + Vue 3 + SQLite 的 ClipGear 桌面剪贴板管理器（子项目 1），在 macOS 上完整实现全格式剪贴板监听、原格式/纯文本自动粘贴、自定义收藏分组、二进制缩略图直出以及 5 万~10 万级历史记录的流畅检索与虚拟列表体验。

**Architecture:** 采用单进程 Wails v3 常驻架构，所有 macOS CGo/Objective-C 调用（`NSPasteboard`、`NSWorkspace`、`NSPanel`、`CGEvent`）严格隔离于 `internal/platform/darwin`；上层 `capture`（纯内存过滤分类）、`history`（业务编排与异步缩略图）、`store`（SQLite WAL + `seq` 稳定行号绑定 FTS5 `trigram`）与 `blob`（SHA-256 内容寻址文件库）保持 100% 纯 Go 可独立单测；前端采用 Vue 3 + TanStack Virtual 游标分页，并通过自定义 HTTP `AssetHandler` 以二进制流加载缩略图与应用图标。

**Tech Stack:** Go 1.25+, Wails v3 (`github.com/wailsapp/wails/v3` v3.0.0), `modernc.org/sqlite`, `github.com/google/uuid` (UUIDv7), `golang.org/x/image`, macOS Cocoa/ApplicationServices/ServiceManagement (CGo), Vue 3.5+, TypeScript, Vite, Tailwind CSS v4, `@tanstack/vue-virtual`, Vitest.

**Spec Reference:** `docs/superpowers/specs/2026-11-29-clipgear-desktop-macos-mvp-design.md`

---

## File Structure Map

每个文件仅承担单一清晰职责，按领域边界组织：

```text
clipgear/
├── go.mod                                      # Go 模块定义与依赖声明
├── assets_embed.go                             # 生产构建内嵌 frontend/dist 静态资源 FS
├── cmd/desktop/
│   └── main.go                                 # 桌面端进程启动入口、日志初始化与依赖装配
├── pkg/model/
│   ├── types.go                                # 枚举、DTO、查询参数与共享常量
│   ├── hash.go                                 # 确定性 UUIDv7 生成与三类归一化 SHA-256 计算
│   └── hash_test.go                            # UUIDv7 时间序与归一化哈希单测
├── internal/config/
│   ├── paths.go                                # 数据根目录与子目录初始化（支持 CLIPGEAR_DATA_DIR）
│   ├── manager.go                              # AppConfig 默认值、原子 JSON 持久化与变更订阅
│   └── manager_test.go                         # 默认值填充、并发读取、原子更新与订阅通知单测
├── internal/blob/
│   ├── manager.go                              # 内容寻址文件读写、路径安全校验、目录统计与孤儿 GC
│   ├── image.go                                # PNG/TIFF 解码归一化为 PNG 与等比缩略图生成
│   └── manager_test.go                         # 内容寻址、TIFF->PNG 归一化、缩略图生成与孤儿 GC 单测
├── internal/store/
│   ├── db.go                                   # SQLite 单写池 + 并发读池初始化与 PRAGMA 配置
│   ├── schema.go                               # 建表 DDL、部分索引、FTS5(seq) 虚拟表与触发器
│   ├── items.go                                # 条目 Upsert 去重归并、详情查询、编辑撞哈希合并、删除
│   ├── collections.go                          # 自定义收藏分组 CRUD、多对多关联与删除解绑
│   ├── search.go                               # 无词分页、>=3字 FTS5 trigram、1~2字流式短词检索与计数
│   ├── maintenance.go                          # 过期/超量清理（置顶与有效分组豁免）、墓碑清理、压测批处理
│   ├── items_test.go                           # 条目去重归并、编辑撞哈希合并与收藏分组单测
│   └── search_test.go                          # 双路径检索、VACUUM 安全、清理豁免与压测批处理单测
├── internal/platform/
│   ├── adapter.go                              # ClipboardProvider / AppDetector / WindowIntegration 接口定义
│   └── mock.go                                 # 内存态 Mock 适配器（供 capture 与 history 单测复用）
├── internal/platform/darwin/
│   ├── bridge.h                                # Objective-C CGo 导出函数与结构体声明
│   ├── bridge.m                                # NSPasteboard、NSWorkspace、NSPanel、AX 权限与 CGEvent 实现
│   ├── pasteboard.go                           # ClipboardProvider 的 darwin 实现
│   ├── app_detector.go                         # AppDetector 的 darwin 实现
│   ├── window.go                               # WindowIntegration 的 darwin 实现（含自应用过滤与开机自启）
│   └── darwin_test.go                          # macOS 剪贴板防回环与自过滤集成测试
├── internal/capture/
│   ├── classify.go                             # 主类型优先级判定、URL/颜色识别与 HTML/RTF 色彩提取
│   ├── coordinator.go                          # Watch 循环、暂停/自写/敏感/黑名单/体积阈值拦截
│   └── coordinator_test.go                     # 分类优先级（含文件附带 TIFF 防误判）与四重拦截单测
├── internal/history/
│   ├── service.go                              # 核心入库、粘贴组装、分组管理、200ms 超时文件检测
│   ├── worker.go                               # 有界异步缩略图生成队列与 6 小时定时维护任务
│   ├── benchmark.go                            # 5万/10万条混合压测数据生成、P95 检索测速与精准清理
│   └── service_test.go                         # 端到端业务编排、异步缩略图、粘贴还原与压测清理单测
├── internal/app/
│   ├── assets.go                               # /local-assets/{thumb,blob,icon} 二进制流中间件与防穿越校验
│   ├── assets_test.go                          # 二进制流缓存头、默认 SVG 回退与路径穿越拦截单测
│   ├── binding.go                              # 暴露给前端的 ClipGearBinding 门面方法
│   └── desktop.go                              # Wails v3 实例、托盘左右键交互、全局快捷键与双窗口控制
└── frontend/
    ├── package.json                            # 前端依赖与构建测试脚本
    ├── vite.config.ts                          # Vite + Vue + Tailwind v4 配置
    ├── tsconfig.json                           # TypeScript 严格模式配置
    ├── index.html                              # WebView 宿主页面
    └── src/
        ├── main.ts                             # Vue 挂载入口
        ├── style.css                           # Tailwind 引入与自定义滚动条/毛玻璃样式
        ├── types/models.ts                     # 与 pkg/model 严格对应的 TS 接口
        ├── api/bridge.ts                       # @wailsio/runtime 调用与事件订阅薄封装（便于单测替换）
        ├── composables/useTheme.ts             # 系统/亮色/暗色主题响应
        ├── composables/useClipboardPopup.ts    # 游标分页状态、防抖检索、分组操作与全键盘状态机
        ├── components/SearchBar.vue            # 顶部搜索框、暂停状态徽标与设置入口
        ├── components/FilterTabs.vue           # 内置分类胶囊栏、自定义分组与 '+' 内联新建
        ├── components/ClipCard.vue             # 六种主类型卡片渲染、富文本着色与 ⌘1~9 角标
        ├── components/VirtualClipList.vue      # TanStack Virtual 动态高度虚拟滚动容器与右键菜单
        ├── components/QuickPreviewModal.vue    # Space/⌘Y 完整内容预览、文件存在状态与文本编辑器
        ├── views/PopupView.vue                 # 420x760 主悬浮窗组装与底部状态栏
        ├── views/SettingsView.vue              # 640x480 四标签页偏好设置与压测面板
        └── __tests__/popup.spec.ts             # 键盘导航、Space/⌘Y 预览切换与 Esc 多级返回单测
```

---

## Chunk 1: 工程初始化、共享模型与配置管理

### Task 1: 初始化 Go 模块与共享模型包 (`pkg/model`)

**Files:**
- Create: `go.mod`
- Create: `pkg/model/types.go`
- Create: `pkg/model/hash.go`
- Test: `pkg/model/hash_test.go`

- [ ] **Step 1: 初始化 `go.mod` 并拉取基础纯 Go 依赖**

Run:
```bash
go mod init clipgear
go get github.com/google/uuid@latest golang.org/x/image/draw@latest golang.org/x/image/tiff@latest golang.org/x/image/webp@latest modernc.org/sqlite@latest
```
Expected: 生成 `go.mod` 与 `go.sum`，退出码为 0。

- [ ] **Step 2: 编写 `pkg/model/hash_test.go` 失败单测**

Create `pkg/model/hash_test.go`:
```go
package model_test

import (
	"testing"
	"time"

	"clipgear/pkg/model"
)

func TestNewID_TimeOrdered(t *testing.T) {
	id1, err := model.NewID()
	if err != nil {
		t.Fatalf("NewID() error = %v", err)
	}
	time.Sleep(2 * time.Millisecond)
	id2, err := model.NewID()
	if err != nil {
		t.Fatalf("NewID() error = %v", err)
	}
	if !(id1 < id2) {
		t.Fatalf("expected UUIDv7 lexical order id1 < id2, got %q >= %q", id1, id2)
	}
}

func TestCanonicalHashes(t *testing.T) {
	// 文件哈希对输入顺序不敏感且去重
	h1 := model.HashFiles([]string{"/Users/a/b.txt", "/Users/a/a.txt", "/Users/a/b.txt"})
	h2 := model.HashFiles([]string{"/Users/a/a.txt", "/Users/a/b.txt"})
	if h1 != h2 || len(h1) != 64 {
		t.Fatalf("expected identical 64-hex file hash, got %q vs %q", h1, h2)
	}

	// 文本族统一按原样文本计算且与同字节图片哈希隔离命名空间
	ht := model.HashText("same-bytes")
	hi := model.HashImage([]byte("same-bytes"))
	if ht == hi {
		t.Fatalf("expected text hash and image hash namespaces to differ")
	}
}

func TestMakeSnippet(t *testing.T) {
	short, truncated := model.MakeSnippet("你好世界", 10)
	if truncated || short != "你好世界" {
		t.Fatalf("unexpected short snippet: %q, truncated=%v", short, truncated)
	}
	longText := "一二三四五六七八九十甲乙丙丁"
	got, truncated := model.MakeSnippet(longText, 10)
	if !truncated || got != "一二三四五六七八九十" {
		t.Fatalf("expected 10-rune snippet, got %q (truncated=%v)", got, truncated)
	}
}
```

- [ ] **Step 3: 运行测试确认失败**

Run: `go test ./pkg/model/... -v`
Expected: FAIL（找不到 `clipgear/pkg/model` 中的函数定义）。

- [ ] **Step 4: 实现 `pkg/model/types.go` 与 `pkg/model/hash.go`**

Create `pkg/model/types.go`:
```go
package model

const (
	AppBundleID          = "com.sunshow.clipgear"
	SelfWriteMarkerUTI   = "com.sunshow.clipgear.internal"
	BenchmarkAppBundleID = "dev.clipgear.benchmark"
	MaxSnippetRunes      = 300
	InlineFormatMaxBytes = 16 * 1024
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

type ListQuery struct {
	Filter       FilterTab `json:"filter"`
	CollectionID string    `json:"collectionId,omitempty"`
	Keyword      string    `json:"keyword,omitempty"`
	Cursor       string    `json:"cursor,omitempty"`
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
	CollectionIDs []string    `json:"collectionIds"`
	CopyCount     int         `json:"copyCount"`
	LastCopiedAt  int64       `json:"lastCopiedAt"`
}

type ListResult struct {
	Items      []ClipItemSummary `json:"items"`
	NextCursor string            `json:"nextCursor"`
	HasMore    bool              `json:"hasMore"`
	TotalCount int64             `json:"totalCount"`
}

type FileEntryStatus struct {
	Path   string `json:"path"`
	Name   string `json:"name"`
	IsDir  bool   `json:"isDir"`
	Exists bool   `json:"exists"`
}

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

Create `pkg/model/hash.go`:
```go
package model

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

func NewID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

func NewDeviceID() string {
	return uuid.NewString()
}

func NormalizeFilePaths(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		cleaned := filepath.Clean(trimmed)
		if _, ok := seen[cleaned]; ok {
			continue
		}
		seen[cleaned] = struct{}{}
		out = append(out, cleaned)
	}
	sort.Strings(out)
	return out
}

func HashFiles(paths []string) string {
	norm := NormalizeFilePaths(paths)
	h := sha256.New()
	h.Write([]byte("file:"))
	h.Write([]byte(strings.Join(norm, "\n")))
	return hex.EncodeToString(h.Sum(nil))
}

func HashImage(normalizedPNG []byte) string {
	h := sha256.New()
	h.Write([]byte("image:"))
	h.Write(normalizedPNG)
	return hex.EncodeToString(h.Sum(nil))
}

func HashText(plainText string) string {
	h := sha256.New()
	h.Write([]byte("text:"))
	h.Write([]byte(plainText))
	return hex.EncodeToString(h.Sum(nil))
}

func MakeSnippet(s string, maxRunes int) (snippet string, truncated bool) {
	if maxRunes <= 0 {
		return "", len(s) > 0
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s, false
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return s[:idx], true
		}
		count++
	}
	return s, false
}
```

- [ ] **Step 5: 运行测试确认通过并提交**

Run:
```bash
go test ./pkg/model/... -v
git add go.mod go.sum pkg/model/
git commit -m "feat: 初始化 Go 模块与共享剪贴板领域模型"
```
Expected: `PASS`，生成提交记录。

---

### Task 2: 实现数据目录解析与线程安全配置管理 (`internal/config`)

**Files:**
- Create: `internal/config/paths.go`
- Create: `internal/config/manager.go`
- Test: `internal/config/manager_test.go`

- [ ] **Step 1: 编写 `internal/config/manager_test.go` 失败单测**

Create `internal/config/manager_test.go`:
```go
package config_test

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"clipgear/internal/config"
)

func TestResolveDataPaths_EnvOverride(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("CLIPGEAR_DATA_DIR", tmp)

	paths, err := config.ResolveDataPaths()
	if err != nil {
		t.Fatalf("ResolveDataPaths() error = %v", err)
	}
	if paths.Root != tmp {
		t.Fatalf("expected Root=%q, got %q", tmp, paths.Root)
	}
	for _, dir := range []string{paths.BlobsDir, paths.ThumbsDir, paths.IconsDir, paths.LogsDir} {
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			t.Fatalf("expected subdir %q to exist, err=%v", dir, err)
		}
	}
}

func TestFileManager_DefaultsPersistenceAndSubscribe(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	mgr, err := config.NewFileManager(cfgPath)
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}

	got := mgr.Get()
	if got.GlobalShortcut != "Shift+Super+V" || got.MaxBlobSizeMB != 50 || got.DeviceID == "" {
		t.Fatalf("unexpected defaults: %+v", got)
	}

	var notified atomic.Int32
	unsub := mgr.Subscribe(func(oldCfg, newCfg config.AppConfig) {
		if !oldCfg.PauseCapture && newCfg.PauseCapture {
			notified.Add(1)
		}
	})
	defer unsub()

	updated, err := mgr.Update(func(c *config.AppConfig) error {
		c.PauseCapture = true
		c.RetentionDays = 30
		return nil
	})
	if err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if !updated.PauseCapture || notified.Load() != 1 {
		t.Fatalf("expected PauseCapture=true and listener called once, got notified=%d", notified.Load())
	}

	// 重新加载验证磁盘持久化且 DeviceID 保持稳定
	mgr2, err := config.NewFileManager(cfgPath)
	if err != nil {
		t.Fatalf("reload NewFileManager() error = %v", err)
	}
	reloaded := mgr2.Get()
	if reloaded.DeviceID != got.DeviceID || reloaded.RetentionDays != 30 || !reloaded.PauseCapture {
		t.Fatalf("reloaded config mismatch: %+v", reloaded)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/config/... -v`
Expected: FAIL（包 `clipgear/internal/config` 尚未实现）。

- [ ] **Step 3: 实现 `internal/config/paths.go` 与 `internal/config/manager.go`**

Create `internal/config/paths.go`:
```go
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type DataPaths struct {
	Root       string
	DBPath     string
	ConfigPath string
	BlobsDir   string
	ThumbsDir  string
	IconsDir   string
	LogsDir    string
}

func ResolveDataPaths() (*DataPaths, error) {
	root := strings.TrimSpace(os.Getenv("CLIPGEAR_DATA_DIR"))
	if root == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return nil, fmt.Errorf("resolve user config dir: %w", err)
		}
		root = filepath.Join(base, "ClipGear")
	}

	p := &DataPaths{
		Root:       root,
		DBPath:     filepath.Join(root, "clipgear.db"),
		ConfigPath: filepath.Join(root, "config.json"),
		BlobsDir:   filepath.Join(root, "blobs"),
		ThumbsDir:  filepath.Join(root, "thumbs"),
		IconsDir:   filepath.Join(root, "icons"),
		LogsDir:    filepath.Join(root, "logs"),
	}

	for _, d := range []string{p.Root, p.BlobsDir, p.ThumbsDir, p.IconsDir, p.LogsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, fmt.Errorf("mkdir %s: %w", d, err)
		}
	}
	return p, nil
}
```

Create `internal/config/manager.go`:
```go
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"clipgear/pkg/model"
)

type AppConfig struct {
	GlobalShortcut      string   `json:"globalShortcut"`
	PopupPosition       string   `json:"popupPosition"`
	LaunchAtLogin       bool     `json:"launchAtLogin"`
	MoveToTopOnPaste    bool     `json:"moveToTopOnPaste"`
	Theme               string   `json:"theme"`
	PauseCapture        bool     `json:"pauseCapture"`
	RetentionDays       int      `json:"retentionDays"`
	MaxItems            int      `json:"maxItems"`
	MaxBlobSizeMB       int      `json:"maxBlobSizeMB"`
	MaxTextSizeMB       int      `json:"maxTextSizeMB"`
	IgnoreConcealed     bool     `json:"ignoreConcealed"`
	IgnoredAppBundleIDs []string `json:"ignoredAppBundleIDs"`
	DeviceID            string   `json:"deviceId"`
}

func DefaultConfig() AppConfig {
	return AppConfig{
		GlobalShortcut:   "Shift+Super+V",
		PopupPosition:    "tray",
		LaunchAtLogin:    false,
		MoveToTopOnPaste: true,
		Theme:            "system",
		PauseCapture:     false,
		RetentionDays:    0,
		MaxItems:         0,
		MaxBlobSizeMB:    50,
		MaxTextSizeMB:    5,
		IgnoreConcealed:  true,
		IgnoredAppBundleIDs: []string{
			"com.apple.keychainaccess",
			"com.1password.1password",
			"com.bitwarden.desktop",
		},
		DeviceID: model.NewDeviceID(),
	}
}

type Manager interface {
	Get() AppConfig
	Update(mutator func(*AppConfig) error) (AppConfig, error)
	Subscribe(listener func(oldCfg, newCfg AppConfig)) (unsubscribe func())
}

type FileManager struct {
	path      string
	mu        sync.RWMutex
	cfg       AppConfig
	nextSubID int
	subs      map[int]func(oldCfg, newCfg AppConfig)
}

func NewFileManager(path string) (*FileManager, error) {
	m := &FileManager{
		path: path,
		cfg:  DefaultConfig(),
		subs: make(map[int]func(oldCfg, newCfg AppConfig)),
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read config %s: %w", path, err)
		}
		if err := m.saveLocked(); err != nil {
			return nil, err
		}
		return m, nil
	}

	loaded := DefaultConfig()
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	normalizeConfig(&loaded)
	m.cfg = loaded
	if err := m.saveLocked(); err != nil {
		return nil, err
	}
	return m, nil
}

func normalizeConfig(c *AppConfig) {
	if c.PopupPosition != "tray" && c.PopupPosition != "cursor" && c.PopupPosition != "center" {
		c.PopupPosition = "tray"
	}
	if c.Theme != "system" && c.Theme != "light" && c.Theme != "dark" {
		c.Theme = "system"
	}
	if c.MaxBlobSizeMB <= 0 {
		c.MaxBlobSizeMB = 50
	}
	if c.MaxTextSizeMB <= 0 {
		c.MaxTextSizeMB = 5
	}
	if c.RetentionDays < 0 {
		c.RetentionDays = 0
	}
	if c.MaxItems < 0 {
		c.MaxItems = 0
	}
	if c.DeviceID == "" {
		c.DeviceID = model.NewDeviceID()
	}
	if c.IgnoredAppBundleIDs == nil {
		c.IgnoredAppBundleIDs = []string{}
	}
}

func cloneConfig(c AppConfig) AppConfig {
	c.IgnoredAppBundleIDs = slices.Clone(c.IgnoredAppBundleIDs)
	return c
}

func (m *FileManager) Get() AppConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneConfig(m.cfg)
}

func (m *FileManager) Update(mutator func(*AppConfig) error) (AppConfig, error) {
	m.mu.Lock()
	oldCfg := cloneConfig(m.cfg)
	nextCfg := cloneConfig(m.cfg)
	if err := mutator(&nextCfg); err != nil {
		m.mu.Unlock()
		return oldCfg, err
	}
	normalizeConfig(&nextCfg)
	m.cfg = nextCfg
	if err := m.saveLocked(); err != nil {
		m.cfg = oldCfg
		m.mu.Unlock()
		return oldCfg, err
	}

	listeners := make([]func(AppConfig, AppConfig), 0, len(m.subs))
	for _, fn := range m.subs {
		listeners = append(listeners, fn)
	}
	m.mu.Unlock()

	for _, fn := range listeners {
		fn(cloneConfig(oldCfg), cloneConfig(nextCfg))
	}
	return cloneConfig(nextCfg), nil
}

func (m *FileManager) Subscribe(listener func(oldCfg, newCfg AppConfig)) func() {
	m.mu.Lock()
	id := m.nextSubID
	m.nextSubID++
	m.subs[id] = listener
	m.mu.Unlock()

	return func() {
		m.mu.Lock()
		delete(m.subs, id)
		m.mu.Unlock()
	}
}

func (m *FileManager) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(m.path), 0o755); err != nil {
		return fmt.Errorf("mkdir config dir: %w", err)
	}
	data, err := json.MarshalIndent(m.cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	tmpPath := m.path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o600); err != nil {
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := os.Rename(tmpPath, m.path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename config: %w", err)
	}
	return nil
}
```

- [ ] **Step 4: 运行测试确认通过并提交**

Run:
```bash
go test ./internal/config/... -v
git add internal/config/
git commit -m "feat: 实现本地数据目录解析与线程安全配置管理"
```
Expected: `PASS`，生成提交记录。

---

## Chunk 2: 内容寻址二进制文件库与图片处理 (`internal/blob`)

### Task 3: 实现内容寻址二进制存储、图片归一化与孤儿文件 GC (`internal/blob`)

**Files:**
- Create: `internal/blob/manager.go`
- Create: `internal/blob/image.go`
- Test: `internal/blob/manager_test.go`

- [ ] **Step 1: 编写 `internal/blob/manager_test.go` 失败单测**

Create `internal/blob/manager_test.go`:
```go
package blob_test

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/image/tiff"

	"clipgear/internal/blob"
)

func makeSampleImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 20, G: 120, B: 220, A: 255})
		}
	}
	return img
}

func TestBlobManager_TIFFNormalizeThumbnailAndOrphanGC(t *testing.T) {
	root := t.TempDir()
	mgr, err := blob.NewFSManager(
		filepath.Join(root, "blobs"),
		filepath.Join(root, "thumbs"),
		filepath.Join(root, "icons"),
	)
	if err != nil {
		t.Fatalf("NewFSManager() error = %v", err)
	}

	// 1. 构造 600x400 TIFF 输入（模拟 macOS 截图）
	srcImg := makeSampleImage(600, 400)
	var tiffBuf bytes.Buffer
	if err := tiff.Encode(&tiffBuf, srcImg, nil); err != nil {
		t.Fatalf("tiff.Encode() error = %v", err)
	}

	meta, err := mgr.SaveNormalizedImage(tiffBuf.Bytes())
	if err != nil {
		t.Fatalf("SaveNormalizedImage() error = %v", err)
	}
	if meta.Width != 600 || meta.Height != 400 || len(meta.BlobHash) != 64 {
		t.Fatalf("unexpected image meta: %+v", meta)
	}

	// 验证落盘内容已转为合法 PNG
	savedBytes, err := mgr.GetBytes(meta.BlobHash)
	if err != nil {
		t.Fatalf("GetBytes() error = %v", err)
	}
	if _, err := png.Decode(bytes.NewReader(savedBytes)); err != nil {
		t.Fatalf("expected stored blob to be valid PNG, err=%v", err)
	}

	// 2. 生成高度上限 240px 的缩略图
	thumbPath, err := mgr.GenerateThumbnail(meta.BlobHash, 240)
	if err != nil {
		t.Fatalf("GenerateThumbnail() error = %v", err)
	}
	thumbFile, err := os.Open(thumbPath)
	if err != nil {
		t.Fatalf("open thumb: %v", err)
	}
	cfg, err := png.DecodeConfig(thumbFile)
	_ = thumbFile.Close()
	if err != nil || cfg.Height != 240 || cfg.Width != 360 {
		t.Fatalf("expected 360x240 thumbnail, got %dx%d (err=%v)", cfg.Width, cfg.Height, err)
	}

	// 3. 写入第二个未引用的孤儿 blob，测试 DeleteUnreferenced 仅清理孤儿原图与缩略图
	orphanHash, _, err := mgr.PutBytes([]byte("orphan-rich-html-payload"))
	if err != nil {
		t.Fatalf("PutBytes() error = %v", err)
	}

	deleted, err := mgr.DeleteUnreferenced(map[string]struct{}{
		meta.BlobHash: {},
	})
	if err != nil {
		t.Fatalf("DeleteUnreferenced() error = %v", err)
	}
	if deleted != 1 {
		t.Fatalf("expected 1 orphan deleted, got %d", deleted)
	}
	if _, err := os.Stat(mgr.BlobPath(orphanHash)); !os.IsNotExist(err) {
		t.Fatalf("expected orphan blob removed")
	}
	if _, err := os.Stat(mgr.ThumbPath(meta.BlobHash)); err != nil {
		t.Fatalf("expected referenced thumbnail retained, err=%v", err)
	}

	// 4. 验证应用图标保存与目录体积统计
	if _, err := mgr.SaveAppIcon("com.google.antigravity", savedBytes); err != nil || !mgr.HasAppIcon("com.google.antigravity") {
		t.Fatalf("SaveAppIcon / HasAppIcon failed: err=%v", err)
	}
	bSize, tSize, err := mgr.DirSizes()
	if err != nil || bSize <= 0 || tSize <= 0 {
		t.Fatalf("expected positive DirSizes, got blobs=%d thumbs=%d err=%v", bSize, tSize, err)
	}
}

func TestValidateIdentifiers(t *testing.T) {
	if blob.IsValidSHA256Hex("../../etc/passwd") {
		t.Fatal("expected traversal string rejected")
	}
	if !blob.IsValidBundleID("com.google.antigravity-2") || blob.IsValidBundleID("../bad") {
		t.Fatal("bundleID validation failed")
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/blob/... -v`
Expected: FAIL（`clipgear/internal/blob` 尚未实现）。

- [ ] **Step 3: 实现 `internal/blob/manager.go` 与 `internal/blob/image.go`**

Create `internal/blob/manager.go`:
```go
package blob

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	ErrInvalidHash     = errors.New("invalid sha256 hex")
	ErrInvalidBundleID = errors.New("invalid bundle id")

	sha256HexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
	bundleIDRe  = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
)

func IsValidSHA256Hex(h string) bool {
	return sha256HexRe.MatchString(h)
}

func IsValidBundleID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.Contains(id, "..") && bundleIDRe.MatchString(id)
}

type ImageMeta struct {
	BlobHash    string
	ContentHash string
	Width       int
	Height      int
	ByteSize    int64
}

type Manager interface {
	PutBytes(data []byte) (sha256Hex string, byteSize int64, err error)
	GetBytes(sha256Hex string) ([]byte, error)
	BlobPath(sha256Hex string) string
	SaveNormalizedImage(rawBytes []byte) (*ImageMeta, error)
	GenerateThumbnail(blobHash string, maxHeightPx int) (thumbPath string, err error)
	ThumbPath(blobHash string) string
	HasAppIcon(bundleID string) bool
	SaveAppIcon(bundleID string, pngBytes []byte) (iconPath string, err error)
	IconPath(bundleID string) string
	DirSizes() (blobsBytes int64, thumbsBytes int64, err error)
	DeleteUnreferenced(referencedHashes map[string]struct{}) (deletedCount int, err error)
}

type FSManager struct {
	blobsDir  string
	thumbsDir string
	iconsDir  string
}

func NewFSManager(blobsDir, thumbsDir, iconsDir string) (*FSManager, error) {
	for _, d := range []string{blobsDir, thumbsDir, iconsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, fmt.Errorf("mkdir %s: %w", d, err)
		}
	}
	return &FSManager{
		blobsDir:  blobsDir,
		thumbsDir: thumbsDir,
		iconsDir:  iconsDir,
	}, nil
}

func (m *FSManager) BlobPath(sha256Hex string) string {
	if !IsValidSHA256Hex(sha256Hex) {
		return ""
	}
	return filepath.Join(m.blobsDir, sha256Hex[:2], sha256Hex)
}

func (m *FSManager) ThumbPath(blobHash string) string {
	if !IsValidSHA256Hex(blobHash) {
		return ""
	}
	return filepath.Join(m.thumbsDir, blobHash[:2], blobHash+"_thumb.png")
}

func (m *FSManager) IconPath(bundleID string) string {
	if !IsValidBundleID(bundleID) {
		return ""
	}
	return filepath.Join(m.iconsDir, bundleID+".png")
}

func (m *FSManager) PutBytes(data []byte) (string, int64, error) {
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	return m.putWithHash(hash, data)
}

func writeFileAtomic(target string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	_ = os.Chmod(tmpName, perm)
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func (m *FSManager) putWithHash(hash string, data []byte) (string, int64, error) {
	target := m.BlobPath(hash)
	if target == "" {
		return "", 0, ErrInvalidHash
	}
	if st, err := os.Stat(target); err == nil && st.Size() == int64(len(data)) {
		return hash, st.Size(), nil
	}
	if err := writeFileAtomic(target, data, 0o644); err != nil {
		return "", 0, fmt.Errorf("write blob: %w", err)
	}
	return hash, int64(len(data)), nil
}

func (m *FSManager) GetBytes(sha256Hex string) ([]byte, error) {
	target := m.BlobPath(sha256Hex)
	if target == "" {
		return nil, ErrInvalidHash
	}
	return os.ReadFile(target)
}

func (m *FSManager) HasAppIcon(bundleID string) bool {
	p := m.IconPath(bundleID)
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

func (m *FSManager) SaveAppIcon(bundleID string, pngBytes []byte) (string, error) {
	p := m.IconPath(bundleID)
	if p == "" {
		return "", ErrInvalidBundleID
	}
	if len(pngBytes) == 0 {
		return "", errors.New("empty icon bytes")
	}
	if err := writeFileAtomic(p, pngBytes, 0o644); err != nil {
		return "", err
	}
	return p, nil
}

func sumDirBytes(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, statErr := d.Info()
		if statErr == nil {
			total += info.Size()
		}
		return nil
	})
	return total, err
}

func (m *FSManager) DirSizes() (int64, int64, error) {
	blobsBytes, err := sumDirBytes(m.blobsDir)
	if err != nil {
		return 0, 0, err
	}
	thumbsBytes, err := sumDirBytes(m.thumbsDir)
	if err != nil {
		return 0, 0, err
	}
	return blobsBytes, thumbsBytes, nil
}

func (m *FSManager) DeleteUnreferenced(referenced map[string]struct{}) (int, error) {
	deleted := 0
	err := filepath.WalkDir(m.blobsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name := d.Name()
		if !IsValidSHA256Hex(name) {
			return nil
		}
		if _, ok := referenced[name]; ok {
			return nil
		}
		if rmErr := os.Remove(path); rmErr == nil {
			deleted++
		}
		_ = os.Remove(m.ThumbPath(name))
		return nil
	})
	if err != nil {
		return deleted, err
	}

	// 同时清理缺少原图或无引用的孤儿缩略图
	_ = filepath.WalkDir(m.thumbsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name := d.Name()
		if !strings.HasSuffix(name, "_thumb.png") {
			return nil
		}
		hash := strings.TrimSuffix(name, "_thumb.png")
		if !IsValidSHA256Hex(hash) {
			return nil
		}
		if _, ok := referenced[hash]; !ok {
			_ = os.Remove(path)
		}
		return nil
	})
	return deleted, nil
}
```

Create `internal/blob/image.go`:
```go
package blob

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"os"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"clipgear/pkg/model"
)

func (m *FSManager) SaveNormalizedImage(rawBytes []byte) (*ImageMeta, error) {
	img, format, err := image.Decode(bytes.NewReader(rawBytes))
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("invalid image dimensions %dx%d", w, h)
	}

	var pngBytes []byte
	if format == "png" {
		pngBytes = rawBytes
	} else {
		var buf bytes.Buffer
		enc := png.Encoder{CompressionLevel: png.DefaultCompression}
		if err := enc.Encode(&buf, img); err != nil {
			return nil, fmt.Errorf("encode normalized png: %w", err)
		}
		pngBytes = buf.Bytes()
	}

	sum := sha256.Sum256(pngBytes)
	hash := hex.EncodeToString(sum[:])
	if _, _, err := m.putWithHash(hash, pngBytes); err != nil {
		return nil, err
	}

	return &ImageMeta{
		BlobHash:    hash,
		ContentHash: model.HashImage(pngBytes),
		Width:       w,
		Height:      h,
		ByteSize:    int64(len(pngBytes)),
	}, nil
}

func (m *FSManager) GenerateThumbnail(blobHash string, maxHeightPx int) (string, error) {
	if maxHeightPx <= 0 {
		maxHeightPx = 240
	}
	thumbTarget := m.ThumbPath(blobHash)
	if thumbTarget == "" {
		return "", ErrInvalidHash
	}
	if _, err := os.Stat(thumbTarget); err == nil {
		return thumbTarget, nil
	}

	raw, err := m.GetBytes(blobHash)
	if err != nil {
		return "", fmt.Errorf("read source image blob: %w", err)
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", fmt.Errorf("decode source image blob: %w", err)
	}

	srcBounds := src.Bounds()
	srcW, srcH := srcBounds.Dx(), srcBounds.Dy()
	dstW, dstH := srcW, srcH
	if srcH > maxHeightPx {
		dstH = maxHeightPx
		dstW = max(1, int(float64(srcW)*float64(maxHeightPx)/float64(srcH)))
	}

	var outImg image.Image = src
	if dstW != srcW || dstH != srcH {
		dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, srcBounds, draw.Over, nil)
		outImg = dst
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, outImg); err != nil {
		return "", fmt.Errorf("encode thumbnail: %w", err)
	}
	if err := writeFileAtomic(thumbTarget, buf.Bytes(), 0o644); err != nil {
		return "", err
	}
	return thumbTarget, nil
}
```

- [ ] **Step 4: 运行测试确认通过并提交**

Run:
```bash
go test ./internal/blob/... -v
git add internal/blob/
git commit -m "feat: 实现内容寻址文件库、TIFF转PNG归一化与缩略图生成"
```
Expected: `PASS`，生成提交记录。

---

## Chunk 3: SQLite 核心存储、条目去重与收藏分组 (`internal/store` Part 1)

### Task 4: 实现 SQLite 双连接池、Schema 迁移、条目去重合并与收藏分组 (`internal/store`)

**Files:**
- Create: `internal/store/db.go`
- Create: `internal/store/schema.go`
- Create: `internal/store/items.go`
- Create: `internal/store/collections.go`
- Test: `internal/store/items_test.go`

- [ ] **Step 1: 编写 `internal/store/items_test.go` 失败单测（覆盖去重归并、编辑撞哈希合并与分组删除解绑）**

Create `internal/store/items_test.go`:
```go
package store_test

import (
	"context"
	"path/filepath"
	"testing"

	"clipgear/internal/store"
	"clipgear/pkg/model"
)

func newTestStore(t *testing.T) *store.SQLiteStore {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "clipgear.db")
	st, err := store.OpenSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteStore() error = %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestUpsertDedup_EditCollision_AndCollectionUnbind(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	// 1. 首次写入条目 A 并置顶 + 加入收藏分组
	idA, _ := model.NewID()
	gotID, isDup, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:            idA,
		ContentHash:   model.HashText("alpha"),
		PrimaryType:   model.TypeText,
		PlainText:     "alpha",
		CharCount:     5,
		ByteSize:      5,
		PreviewMeta:   "{}",
		SourceAppID:   "com.apple.Terminal",
		SourceAppName: "Terminal",
		DeviceID:      "dev-1",
		NowMs:         1000,
		Formats: []store.FormatRecord{
			{UTIType: "public.utf8-plain-text", ByteSize: 5, InlineData: []byte("alpha")},
		},
	})
	if err != nil || isDup || gotID != idA {
		t.Fatalf("first upsert failed: id=%q isDup=%v err=%v", gotID, isDup, err)
	}
	if err := st.SetPinned(ctx, idA, true, 1010); err != nil {
		t.Fatalf("SetPinned() error = %v", err)
	}

	colID, _ := model.NewID()
	if _, err := st.CreateCollection(ctx, colID, "常用命令", "folder", 1020); err != nil {
		t.Fatalf("CreateCollection() error = %v", err)
	}
	if err := st.SetItemCollections(ctx, idA, []string{colID}, 1030); err != nil {
		t.Fatalf("SetItemCollections() error = %v", err)
	}

	// 2. 再次复制相同文本 "alpha"（带 HTML 格式）：验证原 ID、置顶与收藏关系保留，copy_count 递增为 2
	newCandidateID, _ := model.NewID()
	gotID2, isDup2, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:            newCandidateID,
		ContentHash:   model.HashText("alpha"),
		PrimaryType:   model.TypeRichText,
		PlainText:     "alpha",
		CharCount:     5,
		ByteSize:      22,
		PreviewMeta:   `{"bgColor":"#1E1E20"}`,
		SourceAppID:   "com.google.Chrome",
		SourceAppName: "Chrome",
		DeviceID:      "dev-1",
		NowMs:         2000,
		Formats: []store.FormatRecord{
			{UTIType: "public.utf8-plain-text", ByteSize: 5, InlineData: []byte("alpha")},
			{UTIType: "public.html", ByteSize: 17, InlineData: []byte("<b>alpha</b>")},
		},
	})
	if err != nil || !isDup2 || gotID2 != idA {
		t.Fatalf("dedup upsert failed: gotID=%q isDup=%v err=%v", gotID2, isDup2, err)
	}

	detailA, formatsA, err := st.GetItemByID(ctx, idA)
	if err != nil {
		t.Fatalf("GetItemByID(A) error = %v", err)
	}
	if !detailA.IsPinned || detailA.CopyCount != 2 || len(formatsA) != 2 || len(detailA.CollectionIDs) != 1 {
		t.Fatalf("unexpected deduped item state: %+v, formats=%d", detailA, len(formatsA))
	}

	// 3. 新增条目 B ("beta")，随后将 B 的文本编辑为 "alpha"，验证撞哈希自动合并置顶与收藏分组且不报唯一约束错误
	idB, _ := model.NewID()
	if _, _, err := st.UpsertClipItem(ctx, store.UpsertRecord{
		ID:          idB,
		ContentHash: model.HashText("beta"),
		PrimaryType: model.TypeText,
		PlainText:   "beta",
		CharCount:   4,
		ByteSize:    4,
		PreviewMeta: "{}",
		NowMs:       3000,
		Formats:     []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 4, InlineData: []byte("beta")}},
	}); err != nil {
		t.Fatalf("insert B error = %v", err)
	}

	survivingID, err := st.UpdateItemText(
		ctx, idB, "alpha", model.HashText("alpha"), model.TypeText, "{}",
		store.FormatRecord{UTIType: "public.utf8-plain-text", ByteSize: 5, InlineData: []byte("alpha")},
		4000,
	)
	if err != nil || survivingID != idB {
		t.Fatalf("UpdateItemText collision merge failed: surviving=%q err=%v", survivingID, err)
	}

	detailB, _, err := st.GetItemByID(ctx, idB)
	if err != nil {
		t.Fatalf("GetItemByID(B) error = %v", err)
	}
	if !detailB.IsPinned || len(detailB.CollectionIDs) != 1 {
		t.Fatalf("expected B to inherit pin and collection from collided A, got %+v", detailB)
	}

	// 4. 删除收藏分组后，验证条目上的 CollectionIDs 被物理清除
	if err := st.DeleteCollection(ctx, colID, 5000); err != nil {
		t.Fatalf("DeleteCollection() error = %v", err)
	}
	detailAfterColDel, _, err := st.GetItemByID(ctx, idB)
	if err != nil || len(detailAfterColDel.CollectionIDs) != 0 {
		t.Fatalf("expected collection association cleared after DeleteCollection, got %+v (err=%v)", detailAfterColDel, err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/store/... -v`
Expected: FAIL（`clipgear/internal/store` 尚未实现）。

- [ ] **Step 3: 实现 `db.go`、`schema.go`、`items.go` 与 `collections.go`**

Create `internal/store/db.go`:
```go
package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"

	_ "modernc.org/sqlite"

	"clipgear/pkg/model"
)

type FormatRecord struct {
	UTIType    string
	ByteSize   int64
	InlineData []byte
	BlobHash   string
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
	Vacuum(ctx context.Context) error
	Close() error
}

type SQLiteStore struct {
	dbPath  string
	writeDB *sql.DB
	readDB  *sql.DB
}

func buildDSN(dbPath string, queryOnly bool) string {
	q := url.Values{}
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "temp_store(MEMORY)")
	q.Add("_pragma", "cache_size(-20000)")
	if queryOnly {
		q.Add("_pragma", "query_only(1)")
	}
	u := url.URL{
		Scheme:   "file",
		OmitHost: true,
		Path:     filepath.ToSlash(dbPath),
		RawQuery: q.Encode(),
	}
	return u.String()
}

func OpenSQLiteStore(dbPath string) (*SQLiteStore, error) {
	writeDB, err := sql.Open("sqlite", buildDSN(dbPath, false))
	if err != nil {
		return nil, fmt.Errorf("open write sqlite: %w", err)
	}
	writeDB.SetMaxOpenConns(1)
	writeDB.SetMaxIdleConns(1)

	if _, err := writeDB.Exec(schemaDDL); err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("apply schema DDL: %w", err)
	}

	readDB, err := sql.Open("sqlite", buildDSN(dbPath, true))
	if err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("open read sqlite: %w", err)
	}
	readDB.SetMaxOpenConns(4)
	readDB.SetMaxIdleConns(4)

	return &SQLiteStore{
		dbPath:  dbPath,
		writeDB: writeDB,
		readDB:  readDB,
	}, nil
}

func (s *SQLiteStore) Vacuum(ctx context.Context) error {
	_, err := s.writeDB.ExecContext(ctx, `VACUUM`)
	return err
}

func (s *SQLiteStore) Close() error {
	err1 := s.readDB.Close()
	err2 := s.writeDB.Close()
	if err1 != nil {
		return err1
	}
	return err2
}
```

Create `internal/store/schema.go`:
```go
package store

const schemaDDL = `
CREATE TABLE IF NOT EXISTS clip_items (
    seq             INTEGER PRIMARY KEY AUTOINCREMENT,
    id              TEXT NOT NULL UNIQUE,
    content_hash    TEXT NOT NULL,
    primary_type    TEXT NOT NULL,
    plain_text      TEXT NOT NULL DEFAULT '',
    char_count      INTEGER NOT NULL DEFAULT 0,
    byte_size       INTEGER NOT NULL DEFAULT 0,
    preview_meta    TEXT NOT NULL DEFAULT '{}',
    source_app_id   TEXT NOT NULL DEFAULT '',
    source_app_name TEXT NOT NULL DEFAULT '',
    is_pinned       INTEGER NOT NULL DEFAULT 0,
    copy_count      INTEGER NOT NULL DEFAULT 1,
    last_copied_at  INTEGER NOT NULL,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    deleted_at      INTEGER DEFAULT NULL,
    device_id       TEXT NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_clip_items_active_hash
    ON clip_items(content_hash) WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_clip_items_timeline
    ON clip_items(last_copied_at DESC, id DESC) WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_clip_items_type_timeline
    ON clip_items(primary_type, last_copied_at DESC, id DESC) WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_clip_items_pinned_timeline
    ON clip_items(last_copied_at DESC, id DESC) WHERE is_pinned = 1 AND deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_clip_items_source_app
    ON clip_items(source_app_id) WHERE deleted_at IS NULL;

CREATE TABLE IF NOT EXISTS clip_formats (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    item_id     TEXT NOT NULL REFERENCES clip_items(id) ON DELETE CASCADE,
    uti_type    TEXT NOT NULL,
    byte_size   INTEGER NOT NULL,
    inline_data BLOB DEFAULT NULL,
    blob_hash   TEXT DEFAULT NULL
);

CREATE INDEX IF NOT EXISTS idx_clip_formats_item ON clip_formats(item_id);
CREATE INDEX IF NOT EXISTS idx_clip_formats_blob ON clip_formats(blob_hash) WHERE blob_hash IS NOT NULL;

CREATE TABLE IF NOT EXISTS collections (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL,
    icon        TEXT NOT NULL DEFAULT 'folder',
    sort_order  INTEGER NOT NULL DEFAULT 0,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    deleted_at  INTEGER DEFAULT NULL
);

CREATE TABLE IF NOT EXISTS collection_items (
    collection_id TEXT NOT NULL REFERENCES collections(id) ON DELETE CASCADE,
    item_id       TEXT NOT NULL REFERENCES clip_items(id) ON DELETE CASCADE,
    added_at      INTEGER NOT NULL,
    PRIMARY KEY (collection_id, item_id)
);

CREATE INDEX IF NOT EXISTS idx_collection_items_item
    ON collection_items(item_id, collection_id);

CREATE VIRTUAL TABLE IF NOT EXISTS clip_fts USING fts5(
    plain_text,
    source_app_name,
    content='clip_items',
    content_rowid='seq',
    tokenize='trigram case_sensitive 0'
);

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
`
```

Create `internal/store/items.go`:
```go
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"unicode/utf8"

	"clipgear/pkg/model"
)

func insertFormatsTx(ctx context.Context, tx *sql.Tx, itemID string, formats []FormatRecord) error {
	for _, f := range formats {
		var blobHash sql.NullString
		if f.BlobHash != "" {
			blobHash = sql.NullString{String: f.BlobHash, Valid: true}
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO clip_formats(item_id, uti_type, byte_size, inline_data, blob_hash) VALUES (?, ?, ?, ?, ?)`,
			itemID, f.UTIType, f.ByteSize, f.InlineData, blobHash,
		); err != nil {
			return fmt.Errorf("insert format %s: %w", f.UTIType, err)
		}
	}
	return nil
}

func (s *SQLiteStore) UpsertClipItem(ctx context.Context, rec UpsertRecord) (string, bool, error) {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingID string
	err = tx.QueryRowContext(ctx,
		`SELECT id FROM clip_items WHERE content_hash = ? AND deleted_at IS NULL`,
		rec.ContentHash,
	).Scan(&existingID)

	if err == nil {
		if _, err := tx.ExecContext(ctx, `
			UPDATE clip_items
			SET primary_type = ?, plain_text = ?, char_count = ?, byte_size = ?, preview_meta = ?,
			    source_app_id = ?, source_app_name = ?, copy_count = copy_count + 1,
			    last_copied_at = ?, updated_at = ?
			WHERE id = ?`,
			string(rec.PrimaryType), rec.PlainText, rec.CharCount, rec.ByteSize, rec.PreviewMeta,
			rec.SourceAppID, rec.SourceAppName, rec.NowMs, rec.NowMs, existingID,
		); err != nil {
			return "", false, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM clip_formats WHERE item_id = ?`, existingID); err != nil {
			return "", false, err
		}
		if err := insertFormatsTx(ctx, tx, existingID, rec.Formats); err != nil {
			return "", false, err
		}
		if err := tx.Commit(); err != nil {
			return "", false, err
		}
		return existingID, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO clip_items(
			id, content_hash, primary_type, plain_text, char_count, byte_size, preview_meta,
			source_app_id, source_app_name, is_pinned, copy_count, last_copied_at, created_at, updated_at, device_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 1, ?, ?, ?, ?)`,
		rec.ID, rec.ContentHash, string(rec.PrimaryType), rec.PlainText, rec.CharCount, rec.ByteSize, rec.PreviewMeta,
		rec.SourceAppID, rec.SourceAppName, rec.NowMs, rec.NowMs, rec.NowMs, rec.DeviceID,
	); err != nil {
		return "", false, err
	}
	if err := insertFormatsTx(ctx, tx, rec.ID, rec.Formats); err != nil {
		return "", false, err
	}
	if err := tx.Commit(); err != nil {
		return "", false, err
	}
	return rec.ID, false, nil
}

func (s *SQLiteStore) UpdateThumbReady(ctx context.Context, itemID string, previewMetaJSON string) error {
	_, err := s.writeDB.ExecContext(ctx,
		`UPDATE clip_items SET preview_meta = ? WHERE id = ? AND deleted_at IS NULL`,
		previewMetaJSON, itemID,
	)
	return err
}

func (s *SQLiteStore) GetItemByID(ctx context.Context, id string) (*model.ClipItemDetail, []FormatRecord, error) {
	var d model.ClipItemDetail
	var pType string
	var pinnedInt int
	err := s.readDB.QueryRowContext(ctx, `
		SELECT id, primary_type, plain_text, char_count, byte_size, preview_meta,
		       source_app_id, source_app_name, is_pinned, copy_count, last_copied_at, created_at
		FROM clip_items
		WHERE id = ? AND deleted_at IS NULL`, id,
	).Scan(
		&d.ID, &pType, &d.PlainText, &d.CharCount, &d.ByteSize, &d.PreviewMeta,
		&d.SourceAppID, &d.SourceAppName, &pinnedInt, &d.CopyCount, &d.LastCopiedAt, &d.CreatedAt,
	)
	if err != nil {
		return nil, nil, err
	}
	d.PrimaryType = model.PrimaryType(pType)
	d.IsPinned = pinnedInt == 1
	d.Snippet, d.Truncated = model.MakeSnippet(d.PlainText, model.MaxSnippetRunes)

	colIDs, err := s.queryItemCollectionIDs(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	d.CollectionIDs = colIDs

	rows, err := s.readDB.QueryContext(ctx,
		`SELECT uti_type, byte_size, inline_data, COALESCE(blob_hash, '') FROM clip_formats WHERE item_id = ? ORDER BY id ASC`,
		id,
	)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	var formats []FormatRecord
	for rows.Next() {
		var f FormatRecord
		if err := rows.Scan(&f.UTIType, &f.ByteSize, &f.InlineData, &f.BlobHash); err != nil {
			return nil, nil, err
		}
		formats = append(formats, f)
	}
	return &d, formats, rows.Err()
}

func (s *SQLiteStore) UpdateItemText(
	ctx context.Context,
	id string,
	newText string,
	newHash string,
	newType model.PrimaryType,
	newMeta string,
	newFormat FormatRecord,
	nowMs int64,
) (string, error) {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	// 先校验目标条目存在且处于未软删除活跃态，防止误删撞哈希记录
	var activeCheck int
	if err := tx.QueryRowContext(ctx,
		`SELECT 1 FROM clip_items WHERE id = ? AND deleted_at IS NULL`,
		id,
	).Scan(&activeCheck); err != nil {
		return "", err
	}

	var conflictID string
	var conflictPinned int
	err = tx.QueryRowContext(ctx,
		`SELECT id, is_pinned FROM clip_items WHERE content_hash = ? AND id != ? AND deleted_at IS NULL`,
		newHash, id,
	).Scan(&conflictID, &conflictPinned)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}

	if conflictID != "" {
		if _, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO collection_items(collection_id, item_id, added_at)
			SELECT collection_id, ?, added_at FROM collection_items WHERE item_id = ?`,
			id, conflictID,
		); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM collection_items WHERE item_id = ?`, conflictID); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE clip_items SET deleted_at = ?, updated_at = ? WHERE id = ?`,
			nowMs, nowMs, conflictID,
		); err != nil {
			return "", err
		}
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE clip_items
		SET plain_text = ?, char_count = ?, byte_size = ?, content_hash = ?,
		    primary_type = ?, preview_meta = ?,
		    is_pinned = CASE WHEN is_pinned = 1 OR ? = 1 THEN 1 ELSE 0 END,
		    updated_at = ?
		WHERE id = ? AND deleted_at IS NULL`,
		newText, utf8.RuneCountInString(newText), newFormat.ByteSize, newHash,
		string(newType), newMeta, conflictPinned, nowMs, id,
	); err != nil {
		return "", err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM clip_formats WHERE item_id = ?`, id); err != nil {
		return "", err
	}
	if err := insertFormatsTx(ctx, tx, id, []FormatRecord{newFormat}); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return id, nil
}

func (s *SQLiteStore) SetPinned(ctx context.Context, id string, pinned bool, nowMs int64) error {
	val := 0
	if pinned {
		val = 1
	}
	_, err := s.writeDB.ExecContext(ctx,
		`UPDATE clip_items SET is_pinned = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		val, nowMs, id,
	)
	return err
}

func (s *SQLiteStore) TouchCopiedAt(ctx context.Context, id string, nowMs int64) error {
	_, err := s.writeDB.ExecContext(ctx,
		`UPDATE clip_items SET last_copied_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		nowMs, nowMs, id,
	)
	return err
}

func (s *SQLiteStore) SoftDeleteItem(ctx context.Context, id string, nowMs int64) error {
	_, err := s.writeDB.ExecContext(ctx,
		`UPDATE clip_items SET deleted_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		nowMs, nowMs, id,
	)
	return err
}
```

Create `internal/store/collections.go`:
```go
package store

import (
	"context"

	"clipgear/pkg/model"
)

func (s *SQLiteStore) queryItemCollectionIDs(ctx context.Context, itemID string) ([]string, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT ci.collection_id
		FROM collection_items ci
		JOIN collections c ON c.id = ci.collection_id
		WHERE ci.item_id = ? AND c.deleted_at IS NULL
		ORDER BY c.sort_order ASC, c.created_at ASC`,
		itemID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []string{}
	for rows.Next() {
		var cid string
		if err := rows.Scan(&cid); err != nil {
			return nil, err
		}
		out = append(out, cid)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) ListCollections(ctx context.Context) ([]model.Collection, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT c.id, c.name, c.icon, c.sort_order,
		       COUNT(i.id) AS item_count
		FROM collections c
		LEFT JOIN collection_items ci ON ci.collection_id = c.id
		LEFT JOIN clip_items i ON i.id = ci.item_id AND i.deleted_at IS NULL
		WHERE c.deleted_at IS NULL
		GROUP BY c.id
		ORDER BY c.sort_order ASC, c.created_at ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []model.Collection{}
	for rows.Next() {
		var col model.Collection
		if err := rows.Scan(&col.ID, &col.Name, &col.Icon, &col.SortOrder, &col.ItemCount); err != nil {
			return nil, err
		}
		out = append(out, col)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) CreateCollection(ctx context.Context, id, name, icon string, nowMs int64) (*model.Collection, error) {
	if icon == "" {
		icon = "folder"
	}
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var maxOrder int
	_ = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(sort_order), 0) FROM collections WHERE deleted_at IS NULL`).Scan(&maxOrder)
	order := maxOrder + 1

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO collections(id, name, icon, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		id, name, icon, order, nowMs, nowMs,
	); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &model.Collection{ID: id, Name: name, Icon: icon, SortOrder: order, ItemCount: 0}, nil
}

func (s *SQLiteStore) RenameCollection(ctx context.Context, id, name string, nowMs int64) error {
	_, err := s.writeDB.ExecContext(ctx,
		`UPDATE collections SET name = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		name, nowMs, id,
	)
	return err
}

func (s *SQLiteStore) DeleteCollection(ctx context.Context, id string, nowMs int64) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`UPDATE collections SET deleted_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		nowMs, nowMs, id,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM collection_items WHERE collection_id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) SetItemCollections(ctx context.Context, itemID string, collectionIDs []string, nowMs int64) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM collection_items WHERE item_id = ?`, itemID); err != nil {
		return err
	}
	for _, cid := range collectionIDs {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO collection_items(collection_id, item_id, added_at)
			 SELECT id, ?, ? FROM collections WHERE id = ? AND deleted_at IS NULL`,
			itemID, nowMs, cid,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}
```

- [ ] **Step 4: 运行测试确认通过并提交**

Run:
```bash
go mod tidy
go test ./internal/store/... -v
git add go.mod go.sum internal/store/
git commit -m "feat: 实现 SQLite 双连接池、条目去重合并与收藏分组存储"
```
Expected: `PASS`，生成提交记录。

---

## Chunk 4: 双路径全文检索引擎与生命周期清理 (`internal/store` Part 2)

### Task 5: 实现 SQLite 双路径检索、VACUUM 安全校验与自动维护任务 (`internal/store`)

**Files:**
- Create: `internal/store/search.go`
- Create: `internal/store/maintenance.go`
- Test: `internal/store/search_test.go`

- [ ] **Step 1: 编写 `internal/store/search_test.go` 失败单测（覆盖中文/驼峰 Trigram、1~2 字短词截断、VACUUM 安全、清理豁免与压测清理）**

Create `internal/store/search_test.go`:
```go
package store_test

import (
	"context"
	"fmt"
	"testing"

	"clipgear/internal/store"
	"clipgear/pkg/model"
)

func seedSearchItem(t *testing.T, st *store.SQLiteStore, id, text, appID, appName string, pType model.PrimaryType, ts int64) {
	t.Helper()
	_, _, err := st.UpsertClipItem(context.Background(), store.UpsertRecord{
		ID:            id,
		ContentHash:   model.HashText(fmt.Sprintf("%s-%d", text, ts)),
		PrimaryType:   pType,
		PlainText:     text,
		CharCount:     len([]rune(text)),
		ByteSize:      int64(len(text)),
		PreviewMeta:   "{}",
		SourceAppID:   appID,
		SourceAppName: appName,
		NowMs:         ts,
		Formats: []store.FormatRecord{
			{UTIType: "public.utf8-plain-text", ByteSize: int64(len(text)), InlineData: []byte(text)},
		},
	})
	if err != nil {
		t.Fatalf("seedSearchItem(%s) error = %v", id, err)
	}
}

func TestSearch_Trigram_ShortQuery_AndVacuumSafety(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	idHole, _ := model.NewID()
	seedSearchItem(t, st, idHole, "temporary row to create seq gap", "app.tmp", "Tmp", model.TypeText, 1000)

	idCN, _ := model.NewID()
	seedSearchItem(t, st, idCN, "【Seller-Node2】Listing 定时同步超时 scheduleId: 549130", "com.google.antigravity", "Antigravity", model.TypeText, 2000)

	idCode, _ := model.NewID()
	seedSearchItem(t, st, idCode, "SafeJacksonAutoMappingRequestParameterResolver", "com.jetbrains.goland", "GoLand", model.TypeText, 3000)

	// 制造物理行删除后执行 VACUUM，验证显式 seq 令 FTS5 外部内容索引保持完好
	if err := st.SoftDeleteItem(ctx, idHole, 3500); err != nil {
		t.Fatalf("SoftDeleteItem() error = %v", err)
	}
	if _, err := st.RunRetentionAndPurge(ctx, 0, 0, 100, 4000); err != nil {
		t.Fatalf("RunRetentionAndPurge() error = %v", err)
	}
	if err := st.Vacuum(ctx); err != nil {
		t.Fatalf("Vacuum() error = %v", err)
	}

	// >= 3 字符中文词组命中 FTS5 trigram
	resCN, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Keyword: "同步超时", Limit: 50, IncludeTotal: true}, 0)
	if err != nil || len(resCN.Items) != 1 || resCN.Items[0].ID != idCN || resCN.TotalCount != 1 {
		t.Fatalf("CJK trigram search failed after VACUUM: %+v (err=%v)", resCN, err)
	}

	// >= 3 字符驼峰中间子串命中（大小写不敏感）
	resCode, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Keyword: "automapping", Limit: 50, IncludeTotal: true}, 0)
	if err != nil || len(resCode.Items) != 1 || resCode.Items[0].ID != idCode {
		t.Fatalf("camelCase trigram search failed: %+v (err=%v)", resCode, err)
	}

	// 1~2 字符短词：插入 5 条含 "定时" 的记录，以 Limit=3 测试 Limit+1 截断且返回 TotalCount=-1
	for i := 0; i < 5; i++ {
		idShort, _ := model.NewID()
		seedSearchItem(t, st, idShort, fmt.Sprintf("定时任务-%d", i), "app.cron", "Cron", model.TypeText, int64(5000+i))
	}
	resShort, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Keyword: "定时", Limit: 3, IncludeTotal: true}, 0)
	if err != nil {
		t.Fatalf("short search error = %v", err)
	}
	if len(resShort.Items) != 3 || !resShort.HasMore || resShort.TotalCount != -1 || resShort.NextCursor == "" {
		t.Fatalf("expected short search Limit=3 HasMore=true TotalCount=-1, got %+v", resShort)
	}
	// 短词命中总数未超过 Limit 时返回精确 TotalCount（共 1 条早期中文 + 5 条定时任务 = 6 条）
	resShortAll, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Keyword: "定时", Limit: 20, IncludeTotal: true}, 0)
	if err != nil || resShortAll.HasMore || resShortAll.TotalCount != 6 {
		t.Fatalf("expected short search Limit=20 HasMore=false TotalCount=6, got %+v (err=%v)", resShortAll, err)
	}
}

func TestRetentionExemption_RecentAppsFilter_AndBenchmarkPurge(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	idPinned, _ := model.NewID()
	seedSearchItem(t, st, idPinned, "keep-pinned", "com.user.app", "UserApp", model.TypeText, 1000)
	_ = st.SetPinned(ctx, idPinned, true, 1000)

	idInCol, _ := model.NewID()
	seedSearchItem(t, st, idInCol, "keep-collection", model.AppBundleID, "ClipGear", model.TypeText, 1100)
	colID, _ := model.NewID()
	_, _ = st.CreateCollection(ctx, colID, "Protected", "folder", 1100)
	_ = st.SetItemCollections(ctx, idInCol, []string{colID}, 1100)

	idOld, _ := model.NewID()
	seedSearchItem(t, st, idOld, "evict-me", "com.user.app", "UserApp", model.TypeText, 1200)

	// 批量写入压测记录
	benchID, _ := model.NewID()
	err := st.BulkInsertBenchmarkItems(ctx, []store.UpsertRecord{{
		ID:            benchID,
		ContentHash:   model.HashText("bench-1"),
		PrimaryType:   model.TypeText,
		PlainText:     "bench-1",
		CharCount:     7,
		ByteSize:      7,
		PreviewMeta:   "{}",
		SourceAppID:   model.BenchmarkAppBundleID,
		SourceAppName: "Benchmark",
		NowMs:         9000,
		Formats:       []store.FormatRecord{{UTIType: "public.utf8-plain-text", ByteSize: 7, InlineData: []byte("bench-1")}},
	}})
	if err != nil {
		t.Fatalf("BulkInsertBenchmarkItems() error = %v", err)
	}

	// 验证最近来源应用自动排除自身 BundleID 与 BenchmarkAppBundleID
	apps, err := st.ListRecentSourceApps(ctx, 10)
	if err != nil || len(apps) != 1 || apps[0].BundleID != "com.user.app" {
		t.Fatalf("expected only com.user.app in recent source apps, got %+v (err=%v)", apps, err)
	}

	// 验证压测清理仅删除压测记录
	delBench, err := st.DeleteBenchmarkItems(ctx)
	if err != nil || delBench != 1 {
		t.Fatalf("expected 1 benchmark item deleted, got %d (err=%v)", delBench, err)
	}

	// 1) 执行按天数清理（retentionDays=1, maxItems=0）：验证置顶与收藏项豁免，普通旧记录被淘汰
	threeDaysMs := int64(3 * 24 * 3600 * 1000)
	if _, err := st.RunRetentionAndPurge(ctx, 1, 0, 7*24*3600*1000, 1200+threeDaysMs); err != nil {
		t.Fatalf("RunRetentionAndPurge(days) error = %v", err)
	}
	resAll, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 50, IncludeTotal: true}, 0)
	if err != nil || resAll.TotalCount != 2 {
		t.Fatalf("expected 2 protected items surviving, got %+v (err=%v)", resAll, err)
	}

	// 2) 执行按最大条数清理（maxItems=1）：新增 2 条未保护普通记录，验证仅保留最新 1 条未保护记录 + 2 条受保护记录 = 3 条
	idNew1, _ := model.NewID()
	seedSearchItem(t, st, idNew1, "unprotected-older", "com.user.app", "UserApp", model.TypeText, 20000)
	idNew2, _ := model.NewID()
	seedSearchItem(t, st, idNew2, "unprotected-newest", "com.user.app", "UserApp", model.TypeText, 21000)
	if _, err := st.RunRetentionAndPurge(ctx, 0, 1, 7*24*3600*1000, 22000); err != nil {
		t.Fatalf("RunRetentionAndPurge(maxItems) error = %v", err)
	}
	resAfterMax, err := st.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 50, IncludeTotal: true}, 0)
	if err != nil || resAfterMax.TotalCount != 3 {
		t.Fatalf("expected 3 items (2 protected + 1 newest unprotected), got %+v (err=%v)", resAfterMax, err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/store/... -v`
Expected: FAIL（缺少 `ListItems`、`RunRetentionAndPurge` 等实现）。

- [ ] **Step 3: 实现 `internal/store/search.go` 与 `internal/store/maintenance.go`**

Create `internal/store/search.go`:
```go
package store

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"clipgear/pkg/model"
)

func parseCursor(cursor string) (hasCursor bool, ts int64, id string) {
	if cursor == "" {
		return false, 0, ""
	}
	parts := strings.SplitN(cursor, ":", 2)
	if len(parts) != 2 {
		return false, 0, ""
	}
	parsedTs, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return false, 0, ""
	}
	return true, parsedTs, parts[1]
}

func formatCursor(ts int64, id string) string {
	return fmt.Sprintf("%d:%s", ts, id)
}

func buildFilterClauses(q model.ListQuery, todayStartMs int64, includeCursor bool) (clauses []string, args []any) {
	clauses = append(clauses, "i.deleted_at IS NULL")

	switch q.Filter {
	case model.FilterPinned:
		clauses = append(clauses, "i.is_pinned = 1")
	case model.FilterToday:
		clauses = append(clauses, "i.last_copied_at >= ?")
		args = append(args, todayStartMs)
	case model.FilterText:
		clauses = append(clauses, "i.primary_type IN ('text', 'richtext')")
	case model.FilterImage, model.FilterLink, model.FilterFile, model.FilterColor:
		clauses = append(clauses, "i.primary_type = ?")
		args = append(args, string(q.Filter))
	}

	if q.CollectionID != "" {
		clauses = append(clauses, `EXISTS (
			SELECT 1 FROM collection_items ci
			JOIN collections c ON c.id = ci.collection_id
			WHERE ci.collection_id = ? AND ci.item_id = i.id AND c.deleted_at IS NULL
		)`)
		args = append(args, q.CollectionID)
	}

	if includeCursor {
		if ok, curTs, curID := parseCursor(q.Cursor); ok {
			clauses = append(clauses, "(i.last_copied_at < ? OR (i.last_copied_at = ? AND i.id < ?))")
			args = append(args, curTs, curTs, curID)
		}
	}
	return clauses, args
}

func buildFTSMatchExpr(keyword string) string {
	words := strings.Fields(keyword)
	quoted := make([]string, 0, len(words))
	for _, w := range words {
		escaped := strings.ReplaceAll(w, `"`, `""`)
		quoted = append(quoted, `"`+escaped+`"`)
	}
	return strings.Join(quoted, " ")
}

func canUseTrigramFTS(keyword string) bool {
	words := strings.Fields(keyword)
	if len(words) == 0 {
		return false
	}
	for _, w := range words {
		if utf8.RuneCountInString(w) < 3 {
			return false
		}
	}
	return true
}

func (s *SQLiteStore) ListItems(ctx context.Context, q model.ListQuery, todayStartMs int64) (*model.ListResult, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	kw := strings.TrimSpace(q.Keyword)

	// 路由 1：短关键词（任一词 < 3 字符）采用索引流式扫描 Limit+1 条即停
	if kw != "" && !canUseTrigramFTS(kw) {
		return s.listShortKeyword(ctx, q, kw, limit, todayStartMs)
	}

	// 路由 2：无关键词或 >= 3 字符走索引 / FTS5 trigram
	fromClause := "clip_items i"
	baseClauses, baseArgs := buildFilterClauses(q, todayStartMs, false)
	if kw != "" {
		fromClause = "clip_fts f JOIN clip_items i ON i.seq = f.rowid"
		baseClauses = append([]string{"clip_fts MATCH ?"}, baseClauses...)
		baseArgs = append([]any{buildFTSMatchExpr(kw)}, baseArgs...)
	}

	var totalCount int64 = -1
	if q.IncludeTotal && q.Cursor == "" {
		countSQL := fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s", fromClause, strings.Join(baseClauses, " AND "))
		if err := s.readDB.QueryRowContext(ctx, countSQL, baseArgs...).Scan(&totalCount); err != nil {
			return nil, err
		}
	}

	pageClauses := append([]string{}, baseClauses...)
	pageArgs := append([]any{}, baseArgs...)
	if ok, curTs, curID := parseCursor(q.Cursor); ok {
		pageClauses = append(pageClauses, "(i.last_copied_at < ? OR (i.last_copied_at = ? AND i.id < ?))")
		pageArgs = append(pageArgs, curTs, curTs, curID)
	}
	pageArgs = append(pageArgs, limit+1)

	querySQL := fmt.Sprintf(`
		SELECT i.id, i.primary_type, SUBSTR(i.plain_text, 1, 301), i.char_count, i.byte_size,
		       i.preview_meta, i.source_app_id, i.source_app_name, i.is_pinned, i.copy_count, i.last_copied_at
		FROM %s
		WHERE %s
		ORDER BY i.last_copied_at DESC, i.id DESC
		LIMIT ?`,
		fromClause, strings.Join(pageClauses, " AND "),
	)

	items, hasMore, nextCursor, err := s.scanSummaryPage(ctx, querySQL, pageArgs, limit)
	if err != nil {
		return nil, err
	}
	return &model.ListResult{
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		TotalCount: totalCount,
	}, nil
}

func (s *SQLiteStore) listShortKeyword(ctx context.Context, q model.ListQuery, kw string, limit int, todayStartMs int64) (*model.ListResult, error) {
	clauses, args := buildFilterClauses(q, todayStartMs, true)
	for _, token := range strings.Fields(kw) {
		clauses = append(clauses, "(INSTR(LOWER(i.plain_text), LOWER(?)) > 0 OR INSTR(LOWER(i.source_app_name), LOWER(?)) > 0)")
		args = append(args, token, token)
	}
	args = append(args, limit+1)

	querySQL := fmt.Sprintf(`
		SELECT i.id, i.primary_type, SUBSTR(i.plain_text, 1, 301), i.char_count, i.byte_size,
		       i.preview_meta, i.source_app_id, i.source_app_name, i.is_pinned, i.copy_count, i.last_copied_at
		FROM clip_items i
		WHERE %s
		ORDER BY i.last_copied_at DESC, i.id DESC
		LIMIT ?`,
		strings.Join(clauses, " AND "),
	)

	items, hasMore, nextCursor, err := s.scanSummaryPage(ctx, querySQL, args, limit)
	if err != nil {
		return nil, err
	}

	var totalCount int64 = -1
	if q.IncludeTotal && q.Cursor == "" && !hasMore {
		totalCount = int64(len(items))
	}
	return &model.ListResult{
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		TotalCount: totalCount,
	}, nil
}

func (s *SQLiteStore) scanSummaryPage(ctx context.Context, querySQL string, args []any, limit int) ([]model.ClipItemSummary, bool, string, error) {
	rows, err := s.readDB.QueryContext(ctx, querySQL, args...)
	if err != nil {
		return nil, false, "", err
	}
	defer rows.Close()

	items := make([]model.ClipItemSummary, 0, limit)
	hasMore := false
	for rows.Next() {
		var it model.ClipItemSummary
		var pType, rawSub string
		var pinnedInt int
		if err := rows.Scan(
			&it.ID, &pType, &rawSub, &it.CharCount, &it.ByteSize,
			&it.PreviewMeta, &it.SourceAppID, &it.SourceAppName, &pinnedInt, &it.CopyCount, &it.LastCopiedAt,
		); err != nil {
			return nil, false, "", err
		}
		if len(items) == limit {
			hasMore = true
			break
		}
		it.PrimaryType = model.PrimaryType(pType)
		it.IsPinned = pinnedInt == 1
		it.Snippet, it.Truncated = model.MakeSnippet(rawSub, model.MaxSnippetRunes)
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, false, "", err
	}

	if err := s.populateCollectionIDs(ctx, items); err != nil {
		return nil, false, "", err
	}

	nextCursor := ""
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		nextCursor = formatCursor(last.LastCopiedAt, last.ID)
	}
	return items, hasMore, nextCursor, nil
}

func (s *SQLiteStore) populateCollectionIDs(ctx context.Context, items []model.ClipItemSummary) error {
	if len(items) == 0 {
		return nil
	}
	placeholders := make([]string, len(items))
	args := make([]any, len(items))
	idxByID := make(map[string]int, len(items))
	for i := range items {
		items[i].CollectionIDs = []string{}
		placeholders[i] = "?"
		args[i] = items[i].ID
		idxByID[items[i].ID] = i
	}

	rows, err := s.readDB.QueryContext(ctx, fmt.Sprintf(`
		SELECT ci.item_id, ci.collection_id
		FROM collection_items ci
		JOIN collections c ON c.id = ci.collection_id
		WHERE ci.item_id IN (%s) AND c.deleted_at IS NULL`,
		strings.Join(placeholders, ","),
	), args...)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var itemID, colID string
		if err := rows.Scan(&itemID, &colID); err != nil {
			return err
		}
		if idx, ok := idxByID[itemID]; ok {
			items[idx].CollectionIDs = append(items[idx].CollectionIDs, colID)
		}
	}
	return rows.Err()
}
```

Create `internal/store/maintenance.go`:
```go
package store

import (
	"context"
	"database/sql"
	"os"

	"clipgear/pkg/model"
)

const unprotectedFilterSQL = `
is_pinned = 0
AND NOT EXISTS (
    SELECT 1 FROM collection_items ci
    JOIN collections c ON c.id = ci.collection_id
    WHERE ci.item_id = clip_items.id AND c.deleted_at IS NULL
)`

func (s *SQLiteStore) ClearUnprotectedHistory(ctx context.Context, nowMs int64) (int64, error) {
	res, err := s.writeDB.ExecContext(ctx,
		`UPDATE clip_items SET deleted_at = ?, updated_at = ? WHERE deleted_at IS NULL AND `+unprotectedFilterSQL,
		nowMs, nowMs,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *SQLiteStore) RunRetentionAndPurge(
	ctx context.Context,
	retentionDays int,
	maxItems int,
	tombstoneTTLms int64,
	nowMs int64,
) (map[string]struct{}, error) {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if retentionDays > 0 {
		cutoffMs := nowMs - int64(retentionDays)*24*3600*1000
		if _, err := tx.ExecContext(ctx,
			`UPDATE clip_items SET deleted_at = ?, updated_at = ?
			 WHERE deleted_at IS NULL AND last_copied_at < ? AND `+unprotectedFilterSQL,
			nowMs, nowMs, cutoffMs,
		); err != nil {
			return nil, err
		}
	}

	if maxItems > 0 {
		if _, err := tx.ExecContext(ctx, `
			UPDATE clip_items SET deleted_at = ?, updated_at = ?
			WHERE id IN (
				SELECT id FROM clip_items
				WHERE deleted_at IS NULL AND `+unprotectedFilterSQL+`
				ORDER BY last_copied_at DESC, id DESC
				LIMIT -1 OFFSET ?
			)`,
			nowMs, nowMs, maxItems,
		); err != nil {
			return nil, err
		}
	}

	if tombstoneTTLms > 0 {
		purgeCutoff := nowMs - tombstoneTTLms
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM clip_items WHERE deleted_at IS NOT NULL AND deleted_at < ?`,
			purgeCutoff,
		); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	rows, err := s.readDB.QueryContext(ctx, `SELECT DISTINCT blob_hash FROM clip_formats WHERE blob_hash IS NOT NULL AND blob_hash != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	refs := make(map[string]struct{})
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		refs[h] = struct{}{}
	}
	return refs, rows.Err()
}

func (s *SQLiteStore) ListRecentSourceApps(ctx context.Context, limit int) ([]model.SourceAppSummary, error) {
	if limit <= 0 {
		limit = 30
	}
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT source_app_id, MAX(source_app_name)
		FROM clip_items
		WHERE deleted_at IS NULL
		  AND source_app_id != ''
		  AND source_app_id != ?
		  AND source_app_id != ?
		GROUP BY source_app_id
		ORDER BY MAX(last_copied_at) DESC
		LIMIT ?`,
		model.AppBundleID, model.BenchmarkAppBundleID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []model.SourceAppSummary{}
	for rows.Next() {
		var app model.SourceAppSummary
		if err := rows.Scan(&app.BundleID, &app.Name); err != nil {
			return nil, err
		}
		out = append(out, app)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) GetStorageStats(ctx context.Context) (*model.StorageStats, error) {
	var stats model.StorageStats
	err := s.readDB.QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN is_pinned = 1 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN source_app_id = ? THEN 1 ELSE 0 END), 0)
		FROM clip_items
		WHERE deleted_at IS NULL`,
		model.BenchmarkAppBundleID,
	).Scan(&stats.TotalItems, &stats.PinnedItems, &stats.BenchmarkItems)
	if err != nil {
		return nil, err
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if info, statErr := os.Stat(s.dbPath + suffix); statErr == nil {
			stats.DBBytes += info.Size()
		}
	}
	return &stats, nil
}

func (s *SQLiteStore) BulkInsertBenchmarkItems(ctx context.Context, items []UpsertRecord) error {
	const batchSize = 1000
	for start := 0; start < len(items); start += batchSize {
		end := min(start+batchSize, len(items))
		tx, err := s.writeDB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		stmtItem, err := tx.PrepareContext(ctx, `
			INSERT OR IGNORE INTO clip_items(
				id, content_hash, primary_type, plain_text, char_count, byte_size, preview_meta,
				source_app_id, source_app_name, is_pinned, copy_count, last_copied_at, created_at, updated_at, device_id
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 1, ?, ?, ?, ?)`)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		stmtFmt, err := tx.PrepareContext(ctx, `
			INSERT INTO clip_formats(item_id, uti_type, byte_size, inline_data, blob_hash)
			VALUES (?, ?, ?, ?, ?)`)
		if err != nil {
			_ = stmtItem.Close()
			_ = tx.Rollback()
			return err
		}

		for _, rec := range items[start:end] {
			res, err := stmtItem.ExecContext(ctx,
				rec.ID, rec.ContentHash, string(rec.PrimaryType), rec.PlainText, rec.CharCount, rec.ByteSize,
				rec.PreviewMeta, rec.SourceAppID, rec.SourceAppName, rec.NowMs, rec.NowMs, rec.NowMs, rec.DeviceID,
			)
			if err != nil {
				_ = stmtFmt.Close()
				_ = stmtItem.Close()
				_ = tx.Rollback()
				return err
			}
			if affected, _ := res.RowsAffected(); affected > 0 {
				for _, f := range rec.Formats {
					var bh sql.NullString
					if f.BlobHash != "" {
						bh = sql.NullString{String: f.BlobHash, Valid: true}
					}
					if _, err := stmtFmt.ExecContext(ctx, rec.ID, f.UTIType, f.ByteSize, f.InlineData, bh); err != nil {
						_ = stmtFmt.Close()
						_ = stmtItem.Close()
						_ = tx.Rollback()
						return err
					}
				}
			}
		}
		_ = stmtFmt.Close()
		_ = stmtItem.Close()
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLiteStore) DeleteBenchmarkItems(ctx context.Context) (int64, error) {
	res, err := s.writeDB.ExecContext(ctx,
		`DELETE FROM clip_items WHERE source_app_id = ?`,
		model.BenchmarkAppBundleID,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
```

- [ ] **Step 4: 运行测试确认通过并提交**

Run:
```bash
go test ./internal/store/... -v
git add internal/store/
git commit -m "feat: 实现双路径全文检索、VACUUM安全机制与生命周期清理"
```
Expected: `PASS`，生成提交记录。

---

## Chunk 5: 跨平台接口抽象与纯内存采集分类流水线 (`internal/platform` & `internal/capture`)

### Task 6: 实现平台抽象接口、内存 Mock 与剪贴板采集分类流水线

**Files:**
- Create: `internal/platform/adapter.go`
- Create: `internal/platform/mock.go`
- Create: `internal/capture/classify.go`
- Create: `internal/capture/coordinator.go`
- Test: `internal/capture/coordinator_test.go`

- [ ] **Step 1: 编写 `internal/capture/coordinator_test.go` 失败单测（覆盖 6 种主类型优先级、文件附带 TIFF 防误判、富文本色值提取与四重拦截）**

Create `internal/capture/coordinator_test.go`:
```go
package capture_test

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

type sliceSink struct {
	mu    sync.Mutex
	items []capture.IngestPayload
}

func (s *sliceSink) Ingest(_ context.Context, p capture.IngestPayload) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = append(s.items, p)
	return nil
}

func (s *sliceSink) snapshot() []capture.IngestPayload {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]capture.IngestPayload, len(s.items))
	copy(out, s.items)
	return out
}

func waitProcessed(t *testing.T, coord *capture.Coordinator, want int64) {
	t.Helper()
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if coord.ProcessedCount() >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for ProcessedCount=%d, got %d", want, coord.ProcessedCount())
}

func TestClassifySnapshot_PriorityAndMetadata(t *testing.T) {
	// 1. Finder 复制文件时同时附带图标 TIFF，必须优先识别为 TypeFile
	fileSnap := platform.RawSnapshot{
		FileURLs: []string{"/Users/sunshow/report.pdf"},
		Formats:  []platform.FormatData{{UTI: "public.tiff", Bytes: []byte("fake-icon-tiff")}},
	}
	resFile, ok, _ := capture.ClassifySnapshot(fileSnap, 50*1024*1024, 5*1024*1024)
	if !ok || resFile.PrimaryType != model.TypeFile || resFile.PreviewMeta["firstName"] != "report.pdf" {
		t.Fatalf("expected TypeFile for Finder copy with TIFF icon, got ok=%v %+v", ok, resFile)
	}

	// 2. 纯图片（无 utf8-plain-text，即使含 <img> HTML 也识别为 TypeImage）
	imgSnap := platform.RawSnapshot{
		Formats: []platform.FormatData{
			{UTI: "public.png", Bytes: []byte("png-raw")},
			{UTI: "public.html", Bytes: []byte(`<img src="https://example.com/a.png">`)},
		},
	}
	resImg, ok, _ := capture.ClassifySnapshot(imgSnap, 50*1024*1024, 5*1024*1024)
	if !ok || resImg.PrimaryType != model.TypeImage || string(resImg.RawImageBytes) != "png-raw" {
		t.Fatalf("expected TypeImage, got ok=%v %+v", ok, resImg)
	}

	// 3. 超限纯文本伴随附带 TIFF 时，绝不误判为 TypeImage，且返回 oversized=true
	oversizeTextSnap := platform.RawSnapshot{
		Formats: []platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte("exceeds-tiny-limit")},
			{UTI: "public.tiff", Bytes: []byte("tiny-tiff")},
		},
	}
	_, okOver, oversized := capture.ClassifySnapshot(oversizeTextSnap, 1024, 4)
	if okOver || !oversized {
		t.Fatalf("expected oversized text snapshot rejected (not misclassified as image), got ok=%v oversized=%v", okOver, oversized)
	}

	// 4. 链接与颜色识别（同时包含 hex 与 rgba，且多行颜色不误判）
	linkSnap := platform.RawSnapshot{
		Formats: []platform.FormatData{{UTI: "public.utf8-plain-text", Bytes: []byte("https://github.com/Sunshow/clipgear")}},
	}
	resLink, ok, _ := capture.ClassifySnapshot(linkSnap, 50*1024*1024, 5*1024*1024)
	if !ok || resLink.PrimaryType != model.TypeLink || resLink.PreviewMeta["host"] != "github.com" {
		t.Fatalf("expected TypeLink, got ok=%v %+v", ok, resLink)
	}

	colorSnap := platform.RawSnapshot{
		Formats: []platform.FormatData{{UTI: "public.utf8-plain-text", Bytes: []byte("#0A84FF")}},
	}
	resColor, ok, _ := capture.ClassifySnapshot(colorSnap, 50*1024*1024, 5*1024*1024)
	if !ok || resColor.PrimaryType != model.TypeColor || resColor.PreviewMeta["hex"] != "#0A84FF" || resColor.PreviewMeta["rgba"] != "rgba(10, 132, 255, 1)" {
		t.Fatalf("expected TypeColor with hex+rgba, got ok=%v %+v", ok, resColor)
	}

	// 5. HTML 富文本与纯 RTF 颜色表回退提取
	richSnap := platform.RawSnapshot{
		Formats: []platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte("Wails v3")},
			{UTI: "public.html", Bytes: []byte(`<span style="color: #f5f5f7; background-color: #1e1e20;">Wails v3</span>`)},
		},
	}
	resRich, ok, _ := capture.ClassifySnapshot(richSnap, 50*1024*1024, 5*1024*1024)
	if !ok || resRich.PrimaryType != model.TypeRichText || resRich.PreviewMeta["bgColor"] != "#1e1e20" {
		t.Fatalf("expected TypeRichText with HTML bgColor, got ok=%v %+v", ok, resRich)
	}

	rtfSample := `{\rtf1\ansi{\colortbl;\red245\green245\blue247;\red30\green30\blue32;}\cf1\cb2 Wails v3}`
	rtfSnap := platform.RawSnapshot{
		Formats: []platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte("Wails v3")},
			{UTI: "public.rtf", Bytes: []byte(rtfSample)},
		},
	}
	resRTF, ok, _ := capture.ClassifySnapshot(rtfSnap, 50*1024*1024, 5*1024*1024)
	if !ok || resRTF.PrimaryType != model.TypeRichText || resRTF.PreviewMeta["bgColor"] != "#1E1E20" || resRTF.PreviewMeta["textColor"] != "#F5F5F7" {
		t.Fatalf("expected TypeRichText with RTF colortbl colors, got ok=%v %+v", ok, resRTF)
	}
}

func TestCoordinator_FiltersSelfWriteSensitiveBlacklistAndPause(t *testing.T) {
	cfgMgr, err := config.NewFileManager(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("NewFileManager() error = %v", err)
	}
	mockPlat := platform.NewMockPlatform()
	sink := &sliceSink{}

	coord := capture.NewCoordinator(cfgMgr, mockPlat, mockPlat, sink, 10)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = coord.Run(ctx) }()

	// 1) 自写回环应被跳过
	mockPlat.SetFrontmostApp("com.apple.Terminal", "Terminal")
	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 1,
		IsSelfWrite: true,
		Formats:     []platform.FormatData{{UTI: "public.utf8-plain-text", Bytes: []byte("self")}},
	})
	waitProcessed(t, coord, 1)

	// 2) 敏感标记（密码管理器）应被跳过
	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 2,
		IsSensitive: true,
		Formats:     []platform.FormatData{{UTI: "public.utf8-plain-text", Bytes: []byte("secret-pwd")}},
	})
	waitProcessed(t, coord, 2)

	// 3) 黑名单应用（1Password）应被跳过（等待处理完再切换前台应用，杜绝测试竞态）
	mockPlat.SetFrontmostApp("com.1password.1password", "1Password")
	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 3,
		Formats:     []platform.FormatData{{UTI: "public.utf8-plain-text", Bytes: []byte("otp-123456")}},
	})
	waitProcessed(t, coord, 3)

	// 4) 暂停采集开关开启时应被跳过
	_, _ = cfgMgr.Update(func(c *config.AppConfig) error {
		c.PauseCapture = true
		return nil
	})
	mockPlat.SetFrontmostApp("com.google.antigravity", "Antigravity")
	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 4,
		Formats:     []platform.FormatData{{UTI: "public.utf8-plain-text", Bytes: []byte("while-paused")}},
	})
	waitProcessed(t, coord, 4)

	// 5) 恢复采集后正常前台应用正常放行
	_, _ = cfgMgr.Update(func(c *config.AppConfig) error {
		c.PauseCapture = false
		return nil
	})
	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 5,
		Formats:     []platform.FormatData{{UTI: "public.utf8-plain-text", Bytes: []byte("valid-clip")}},
	})
	waitProcessed(t, coord, 5)

	got := sink.snapshot()
	if len(got) != 1 || got[0].PlainText != "valid-clip" {
		t.Fatalf("expected exactly 1 valid clip ingested, got count=%d items=%+v", len(got), got)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/capture/... -v`
Expected: FAIL（`internal/platform` 与 `internal/capture` 尚未创建）。

- [ ] **Step 3: 实现 `internal/platform/adapter.go`、`mock.go` 与 `internal/capture/classify.go`、`coordinator.go`**

Create `internal/platform/adapter.go`:
```go
package platform

import "context"

type FormatData struct {
	UTI   string
	Bytes []byte
}

type RawSnapshot struct {
	ChangeCount int64
	Formats     []FormatData
	FileURLs    []string
	IsSensitive bool
	IsSelfWrite bool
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
	CapturePreviousApp(selfBundleID string) error
	ComputePopupOrigin(pos PopupPosition, winWidth, winHeight int) (x int, y int, err error)
	IsAccessibilityTrusted(promptUser bool) bool
	OpenAccessibilitySettings() error
	SetLaunchAtLogin(enabled bool) error
	RestoreFocusAndPaste(simulateCmdV bool) error
}
```

Create `internal/platform/mock.go`:
```go
package platform

import (
	"context"
	"slices"
	"sync"
)

type WrittenClipboard struct {
	Formats       []FormatData
	FileURLs      []string
	MarkSelfWrite bool
}

type MockPlatform struct {
	mu            sync.Mutex
	watchCh       chan RawSnapshot
	current       RawSnapshot
	frontmost     AppInfo
	accessibility bool
	LastWrite     WrittenClipboard
	PasteCalls    int
	SimulatedCmdV bool
}

func NewMockPlatform() *MockPlatform {
	return &MockPlatform{
		watchCh:       make(chan RawSnapshot, 32),
		frontmost:     AppInfo{BundleID: "com.apple.Terminal", Name: "Terminal"},
		accessibility: true,
	}
}

func (m *MockPlatform) SetFrontmostApp(bundleID, name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.frontmost = AppInfo{BundleID: bundleID, Name: name}
}

func (m *MockPlatform) SetAccessibilityTrusted(trusted bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.accessibility = trusted
}

func (m *MockPlatform) PushSnapshot(s RawSnapshot) {
	m.mu.Lock()
	m.current = s
	m.mu.Unlock()
	m.watchCh <- s
}

func (m *MockPlatform) WatchChanges(ctx context.Context, _ int) (<-chan RawSnapshot, error) {
	out := make(chan RawSnapshot, 32)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case snap := <-m.watchCh:
				out <- snap
			}
		}
	}()
	return out, nil
}

func (m *MockPlatform) ReadCurrent() (*RawSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := m.current
	return &cp, nil
}

func (m *MockPlatform) WriteFormats(formats []FormatData, fileURLs []string, markSelfWrite bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	clonedFormats := make([]FormatData, len(formats))
	for i, f := range formats {
		clonedFormats[i] = FormatData{UTI: f.UTI, Bytes: slices.Clone(f.Bytes)}
	}
	m.LastWrite = WrittenClipboard{
		Formats:       clonedFormats,
		FileURLs:      slices.Clone(fileURLs),
		MarkSelfWrite: markSelfWrite,
	}
	return nil
}

func (m *MockPlatform) FrontmostApp() (*AppInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := m.frontmost
	return &cp, nil
}

func (m *MockPlatform) ExtractAppIconPNG(_ string) ([]byte, error) {
	return nil, nil
}

func (m *MockPlatform) ConfigureFloatingPanel(_ uintptr) error { return nil }
func (m *MockPlatform) CapturePreviousApp(_ string) error      { return nil }
func (m *MockPlatform) ComputePopupOrigin(_ PopupPosition, _, _ int) (int, int, error) {
	return 100, 100, nil
}
func (m *MockPlatform) IsAccessibilityTrusted(_ bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.accessibility
}
func (m *MockPlatform) OpenAccessibilitySettings() error { return nil }
func (m *MockPlatform) SetLaunchAtLogin(_ bool) error    { return nil }
func (m *MockPlatform) RestoreFocusAndPaste(simulateCmdV bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.PasteCalls++
	m.SimulatedCmdV = simulateCmdV
	return nil
}
```

Create `internal/capture/classify.go`:
```go
package capture

import (
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

type IngestPayload struct {
	PrimaryType   model.PrimaryType
	PlainText     string
	PreviewMeta   map[string]any
	RawImageBytes []byte
	FileURLs      []string
	ExtraFormats  []platform.FormatData
	SourceApp     platform.AppInfo
}

var (
	hexColorRe     = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
	rgbColorRe     = regexp.MustCompile(`^rgba?\(\s*(\d{1,3})\s*,\s*(\d{1,3})\s*,\s*(\d{1,3})(?:\s*,\s*([01](?:\.\d+)?|\.\d+))?\s*\)$`)
	hslColorRe     = regexp.MustCompile(`^hsla?\(\s*(\d{1,3})\s*,\s*(\d{1,3})%\s*,\s*(\d{1,3})%(?:\s*,\s*([01](?:\.\d+)?|\.\d+))?\s*\)$`)
	cssBgRe        = regexp.MustCompile(`(?i)background(?:-color)?\s*:\s*(#[0-9a-fA-F]{3,8}|rgba?\([^;"]+\))`)
	cssFgRe        = regexp.MustCompile(`(?i)(?:^|[;"\s])color\s*:\s*(#[0-9a-fA-F]{3,8}|rgba?\([^;"]+\))`)
	rtfColorTblRe  = regexp.MustCompile(`\{\\colortbl([^}]*)\}`)
	rtfRGBEntryRe  = regexp.MustCompile(`\\red(\d+)\\green(\d+)\\blue(\d+)`)
	rtfFgIdxRe     = regexp.MustCompile(`\\cf(\d+)\b`)
	rtfBgIdxRe     = regexp.MustCompile(`\\(?:cb|chcbpat|highlight)(\d+)\b`)
)

func hslToRGB(h, s, l float64) (int, int, int) {
	s /= 100
	l /= 100
	c := (1 - math.Abs(2*l-1)) * s
	x := c * (1 - math.Abs(math.Mod(h/60.0, 2)-1))
	m := l - c/2
	var r1, g1, b1 float64
	switch {
	case h < 60:
		r1, g1, b1 = c, x, 0
	case h < 120:
		r1, g1, b1 = x, c, 0
	case h < 180:
		r1, g1, b1 = 0, c, x
	case h < 240:
		r1, g1, b1 = 0, x, c
	case h < 300:
		r1, g1, b1 = x, 0, c
	default:
		r1, g1, b1 = c, 0, x
	}
	return int(math.Round((r1 + m) * 255)), int(math.Round((g1 + m) * 255)), int(math.Round((b1 + m) * 255))
}

func parseColorLiteral(trimmed string) (map[string]any, bool) {
	if strings.ContainsAny(trimmed, "\r\n") {
		return nil, false
	}
	if hexColorRe.MatchString(trimmed) {
		rawHex := strings.ToUpper(trimmed[1:])
		var r, g, b uint64
		alpha := "1"
		switch len(rawHex) {
		case 3:
			r, _ = strconv.ParseUint(strings.Repeat(string(rawHex[0]), 2), 16, 8)
			g, _ = strconv.ParseUint(strings.Repeat(string(rawHex[1]), 2), 16, 8)
			b, _ = strconv.ParseUint(strings.Repeat(string(rawHex[2]), 2), 16, 8)
			rawHex = fmt.Sprintf("%02X%02X%02X", r, g, b)
		case 6:
			r, _ = strconv.ParseUint(rawHex[0:2], 16, 8)
			g, _ = strconv.ParseUint(rawHex[2:4], 16, 8)
			b, _ = strconv.ParseUint(rawHex[4:6], 16, 8)
		case 8:
			r, _ = strconv.ParseUint(rawHex[0:2], 16, 8)
			g, _ = strconv.ParseUint(rawHex[2:4], 16, 8)
			b, _ = strconv.ParseUint(rawHex[4:6], 16, 8)
			aByte, _ := strconv.ParseUint(rawHex[6:8], 16, 8)
			alpha = strconv.FormatFloat(math.Round((float64(aByte)/255.0)*100)/100, 'f', -1, 64)
		}
		return map[string]any{
			"hex":  "#" + rawHex[:6],
			"rgba": fmt.Sprintf("rgba(%d, %d, %d, %s)", r, g, b, alpha),
			"raw":  trimmed,
		}, true
	}
	if m := rgbColorRe.FindStringSubmatch(trimmed); len(m) == 5 {
		r, _ := strconv.Atoi(m[1])
		g, _ := strconv.Atoi(m[2])
		b, _ := strconv.Atoi(m[3])
		if r <= 255 && g <= 255 && b <= 255 {
			a := "1"
			if m[4] != "" {
				a = m[4]
			}
			return map[string]any{
				"hex":  fmt.Sprintf("#%02X%02X%02X", r, g, b),
				"rgba": fmt.Sprintf("rgba(%d, %d, %d, %s)", r, g, b, a),
				"raw":  trimmed,
			}, true
		}
	}
	if m := hslColorRe.FindStringSubmatch(trimmed); len(m) == 5 {
		h, _ := strconv.Atoi(m[1])
		s, _ := strconv.Atoi(m[2])
		l, _ := strconv.Atoi(m[3])
		if h <= 360 && s <= 100 && l <= 100 {
			r, g, b := hslToRGB(float64(h), float64(s), float64(l))
			a := "1"
			if m[4] != "" {
				a = m[4]
			}
			return map[string]any{
				"hex":  fmt.Sprintf("#%02X%02X%02X", r, g, b),
				"rgba": fmt.Sprintf("rgba(%d, %d, %d, %s)", r, g, b, a),
				"raw":  trimmed,
			}, true
		}
	}
	return nil, false
}

func ClassifyTextValue(plainText string) (model.PrimaryType, map[string]any) {
	trimmed := strings.TrimSpace(plainText)
	if trimmed != "" && !strings.ContainsAny(trimmed, " \t\r\n") {
		if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
			if u, err := url.Parse(trimmed); err == nil && u.Host != "" {
				return model.TypeLink, map[string]any{
					"host":   u.Host,
					"scheme": u.Scheme,
				}
			}
		}
	}
	if colorMeta, ok := parseColorLiteral(trimmed); ok {
		return model.TypeColor, colorMeta
	}
	return model.TypeText, map[string]any{}
}

func extractHTMLColors(htmlBytes []byte) map[string]any {
	meta := map[string]any{}
	s := string(htmlBytes)
	if m := cssFgRe.FindStringSubmatch(s); len(m) == 2 {
		meta["textColor"] = strings.TrimSpace(m[1])
	}
	if m := cssBgRe.FindStringSubmatch(s); len(m) == 2 {
		bg := strings.ToLower(strings.TrimSpace(m[1]))
		if bg != "transparent" && bg != "rgba(0, 0, 0, 0)" && bg != "rgba(0,0,0,0)" {
			meta["bgColor"] = strings.TrimSpace(m[1])
		}
	}
	return meta
}

func extractRTFColors(rtfBytes []byte) map[string]any {
	meta := map[string]any{}
	s := string(rtfBytes)
	tblMatch := rtfColorTblRe.FindStringSubmatch(s)
	if len(tblMatch) != 2 {
		return meta
	}
	parts := strings.Split(tblMatch[1], ";")
	palette := make([]string, 0, len(parts))
	for _, entry := range parts {
		if m := rtfRGBEntryRe.FindStringSubmatch(entry); len(m) == 4 {
			r, _ := strconv.Atoi(m[1])
			g, _ := strconv.Atoi(m[2])
			b, _ := strconv.Atoi(m[3])
			palette = append(palette, fmt.Sprintf("#%02X%02X%02X", r, g, b))
		} else {
			palette = append(palette, "")
		}
	}
	body := s[strings.Index(s, tblMatch[0])+len(tblMatch[0]):]
	if m := rtfFgIdxRe.FindStringSubmatch(body); len(m) == 2 {
		if idx, err := strconv.Atoi(m[1]); err == nil && idx >= 0 && idx < len(palette) && palette[idx] != "" {
			meta["textColor"] = palette[idx]
		}
	}
	if m := rtfBgIdxRe.FindStringSubmatch(body); len(m) == 2 {
		if idx, err := strconv.Atoi(m[1]); err == nil && idx >= 0 && idx < len(palette) && palette[idx] != "" {
			meta["bgColor"] = palette[idx]
		}
	}
	return meta
}

// ClassifySnapshot 执行纯内存分类，绝不触发任何磁盘 I/O
func ClassifySnapshot(snap platform.RawSnapshot, maxBlobBytes int64, maxTextBytes int64) (payload IngestPayload, ok bool, droppedOversize bool) {
	// 1. 最高优先级：Finder 文件引用（isDir 由下游 history.Service 带超时探测填充）
	normFiles := model.NormalizeFilePaths(snap.FileURLs)
	if len(normFiles) > 0 {
		first := normFiles[0]
		return IngestPayload{
			PrimaryType: model.TypeFile,
			PlainText:   strings.Join(normFiles, "\n"),
			FileURLs:    normFiles,
			PreviewMeta: map[string]any{
				"count":     len(normFiles),
				"firstName": filepath.Base(first),
				"firstPath": first,
				"isDir":     false,
			},
		}, true, false
	}

	var plainText string
	var hasPlain bool
	var sawNonEmptyRawText bool
	var imgBytes []byte
	var extraFormats []platform.FormatData
	var htmlBytes, rtfBytes []byte
	hasRich := false
	oversized := false

	for _, f := range snap.Formats {
		if len(f.Bytes) == 0 {
			continue
		}
		switch f.UTI {
		case "public.utf8-plain-text":
			if strings.TrimSpace(string(f.Bytes)) != "" {
				sawNonEmptyRawText = true
			}
			if int64(len(f.Bytes)) <= maxTextBytes {
				plainText = string(f.Bytes)
				hasPlain = true
			} else {
				oversized = true
			}
		case "public.png":
			if int64(len(f.Bytes)) <= maxBlobBytes {
				imgBytes = f.Bytes
			} else {
				oversized = true
			}
		case "public.tiff":
			if len(imgBytes) == 0 {
				if int64(len(f.Bytes)) <= maxBlobBytes {
					imgBytes = f.Bytes
				} else {
					oversized = true
				}
			}
		case "public.html":
			if int64(len(f.Bytes)) <= maxBlobBytes {
				hasRich = true
				htmlBytes = f.Bytes
				extraFormats = append(extraFormats, f)
			} else {
				oversized = true
			}
		case "public.rtf":
			if int64(len(f.Bytes)) <= maxBlobBytes {
				hasRich = true
				rtfBytes = f.Bytes
				extraFormats = append(extraFormats, f)
			} else {
				oversized = true
			}
		}
	}

	// 2. 第二优先级：纯图片（原始快照不存在非空文本时才判定为纯图片）
	if len(imgBytes) > 0 && !sawNonEmptyRawText {
		return IngestPayload{
			PrimaryType:   model.TypeImage,
			RawImageBytes: imgBytes,
			PreviewMeta:   map[string]any{},
		}, true, oversized
	}

	// 3. 文本族细分
	if hasPlain && strings.TrimSpace(plainText) != "" {
		tType, meta := ClassifyTextValue(plainText)
		if tType == model.TypeText && hasRich {
			tType = model.TypeRichText
			if len(htmlBytes) > 0 {
				meta = extractHTMLColors(htmlBytes)
			}
			if len(meta) == 0 && len(rtfBytes) > 0 {
				meta = extractRTFColors(rtfBytes)
			}
		}
		return IngestPayload{
			PrimaryType:  tType,
			PlainText:    plainText,
			PreviewMeta:  meta,
			ExtraFormats: extraFormats,
		}, true, oversized
	}

	return IngestPayload{}, false, oversized
}
```

Create `internal/capture/coordinator.go`:
```go
package capture

import (
	"context"
	"log/slog"
	"slices"
	"sync/atomic"

	"clipgear/internal/config"
	"clipgear/internal/platform"
)

type IngestSink interface {
	Ingest(ctx context.Context, payload IngestPayload) error
}

type Coordinator struct {
	cfgMgr    config.Manager
	clipboard platform.ClipboardProvider
	appDetect platform.AppDetector
	sink      IngestSink
	pollMs    int
	processed atomic.Int64
}

func NewCoordinator(
	cfgMgr config.Manager,
	clipboard platform.ClipboardProvider,
	appDetect platform.AppDetector,
	sink IngestSink,
	pollMs int,
) *Coordinator {
	if pollMs <= 0 {
		pollMs = 250
	}
	return &Coordinator{
		cfgMgr:    cfgMgr,
		clipboard: clipboard,
		appDetect: appDetect,
		sink:      sink,
		pollMs:    pollMs,
	}
}

func (c *Coordinator) Run(ctx context.Context) error {
	ch, err := c.clipboard.WatchChanges(ctx, c.pollMs)
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case snap, ok := <-ch:
			if !ok {
				return nil
			}
			c.handleSnapshot(ctx, snap)
		}
	}
}

func (c *Coordinator) ProcessedCount() int64 {
	return c.processed.Load()
}

func (c *Coordinator) handleSnapshot(ctx context.Context, snap platform.RawSnapshot) {
	defer c.processed.Add(1)

	cfg := c.cfgMgr.Get()
	if cfg.PauseCapture || snap.IsSelfWrite {
		return
	}
	if cfg.IgnoreConcealed && snap.IsSensitive {
		return
	}

	var srcApp platform.AppInfo
	if info, err := c.appDetect.FrontmostApp(); err == nil && info != nil {
		srcApp = *info
	}
	if srcApp.BundleID != "" && slices.Contains(cfg.IgnoredAppBundleIDs, srcApp.BundleID) {
		return
	}

	maxBlob := int64(cfg.MaxBlobSizeMB) * 1024 * 1024
	maxText := int64(cfg.MaxTextSizeMB) * 1024 * 1024
	payload, ok, droppedOversize := ClassifySnapshot(snap, maxBlob, maxText)
	if !ok {
		if droppedOversize {
			slog.Warn("clipboard snapshot skipped due to exceeding size limits",
				"maxBlobMB", cfg.MaxBlobSizeMB, "maxTextMB", cfg.MaxTextSizeMB)
		}
		return
	}
	if droppedOversize {
		slog.Warn("oversized secondary clipboard representation skipped")
	}
	payload.SourceApp = srcApp

	if err := c.sink.Ingest(ctx, payload); err != nil {
		slog.Warn("ingest clipboard snapshot failed", "err", err)
	}
}
```

- [ ] **Step 4: 运行测试确认通过并提交**

Run:
```bash
go test ./internal/capture/... -v
git add internal/platform/ internal/capture/
git commit -m "feat: 实现跨平台适配接口与剪贴板分类拦截流水线"
```
Expected: `PASS`，生成提交记录。

---

## Chunk 6: 核心领域编排服务、异步缩略图与压测引擎 (`internal/history`)

### Task 7: 实现历史编排服务、200ms 超时文件检测、异步 Worker 与基准压测器

**Files:**
- Create: `internal/history/service.go`
- Create: `internal/history/worker.go`
- Create: `internal/history/benchmark.go`
- Test: `internal/history/service_test.go`

- [ ] **Step 1: 编写 `internal/history/service_test.go` 失败单测（覆盖图片归一化+异步缩略图、多文件粘贴往返、权限降级粘贴、大文本编辑与压测生命周期）**

Create `internal/history/service_test.go`:
```go
package history_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/image/tiff"

	"clipgear/internal/blob"
	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/internal/store"
	"clipgear/pkg/model"
)

type recordingEmitter struct {
	mu     sync.Mutex
	events []string
}

func (e *recordingEmitter) Emit(name string, _ any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.events = append(e.events, name)
}

func (e *recordingEmitter) hasEvent(name string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, ev := range e.events {
		if ev == name {
			return true
		}
	}
	return false
}

func TestHistoryService_ImageAsyncThumb_FilePaste_LargeEdit_AndBenchmark(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tmp := t.TempDir()
	cfgMgr, _ := config.NewFileManager(filepath.Join(tmp, "config.json"))
	blobMgr, _ := blob.NewFSManager(filepath.Join(tmp, "blobs"), filepath.Join(tmp, "thumbs"), filepath.Join(tmp, "icons"))
	st, err := store.OpenSQLiteStore(filepath.Join(tmp, "clipgear.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteStore() error = %v", err)
	}
	defer st.Close()

	mockPlat := platform.NewMockPlatform()
	emitter := &recordingEmitter{}
	svc := history.NewService(cfgMgr, st, blobMgr, mockPlat, mockPlat, mockPlat, emitter)
	svc.StartBackgroundWorkers(ctx)

	// 1. 入库 TIFF 图片，验证归一化单 PNG 存储 + 异步缩略图最终就绪
	img := image.NewNRGBA(image.Rect(0, 0, 300, 300))
	img.SetNRGBA(10, 10, color.NRGBA{R: 255, A: 255})
	var tiffBuf bytes.Buffer
	_ = tiff.Encode(&tiffBuf, img, nil)

	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		RawImageBytes: tiffBuf.Bytes(),
		PreviewMeta:   map[string]any{},
		SourceApp:     platform.AppInfo{BundleID: "com.apple.Preview", Name: "Preview"},
	}); err != nil {
		t.Fatalf("Ingest image error = %v", err)
	}

	var imgItemID string
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		list, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterImage, Limit: 10})
		if len(list.Items) == 1 && strings.Contains(list.Items[0].PreviewMeta, `"thumbReady":true`) {
			imgItemID = list.Items[0].ID
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if imgItemID == "" {
		t.Fatal("expected image ingested and async thumbnail marked thumbReady:true")
	}
	// 再次入库同一张图片，验证保留原 ID 且已生成的缩略图状态 thumbReady 仍保持 true 不会回退为 false
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType:   model.TypeImage,
		RawImageBytes: tiffBuf.Bytes(),
		PreviewMeta:   map[string]any{},
		SourceApp:     platform.AppInfo{BundleID: "com.apple.Preview", Name: "Preview"},
	}); err != nil {
		t.Fatalf("re-ingest same image error = %v", err)
	}
	reList, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterImage, Limit: 10})
	if len(reList.Items) != 1 || reList.Items[0].ID != imgItemID || !strings.Contains(reList.Items[0].PreviewMeta, `"thumbReady":true`) {
		t.Fatalf("expected duplicate image re-ingest to keep same ID and thumbReady:true, got %+v", reList.Items)
	}

	// 2. 入库多文件引用（1 个存在，1 个不存在），验证详情探测与无辅助权限时的降级粘贴
	realFile := filepath.Join(tmp, "exists.txt")
	_ = os.WriteFile(realFile, []byte("ok"), 0o644)
	missingFile := filepath.Join(tmp, "missing.txt")

	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeFile,
		PlainText:   realFile + "\n" + missingFile,
		FileURLs:    []string{realFile, missingFile},
		PreviewMeta: map[string]any{"count": 2},
	}); err != nil {
		t.Fatalf("Ingest files error = %v", err)
	}

	fileList, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterFile, Limit: 10})
	detail, err := svc.GetItemDetail(ctx, fileList.Items[0].ID)
	if err != nil || len(detail.Files) != 2 || !detail.Files[0].Exists || detail.Files[1].Exists {
		t.Fatalf("unexpected file detail existence status: %+v (err=%v)", detail, err)
	}

	mockPlat.SetAccessibilityTrusted(false)
	if err := svc.PasteItem(ctx, detail.ID, model.PasteOriginal); err != nil {
		t.Fatalf("PasteItem(files) error = %v", err)
	}
	if len(mockPlat.LastWrite.FileURLs) != 2 || !mockPlat.LastWrite.MarkSelfWrite || mockPlat.SimulatedCmdV {
		t.Fatalf("expected fileURLs written with MarkSelfWrite=true and SimulatedCmdV=false, got %+v", mockPlat.LastWrite)
	}

	// 3. 验证编辑超过 16KB 的大文本自动走 blob_hash 存储且能以纯文本模式粘贴还原
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "small-initial",
		PreviewMeta: map[string]any{},
	}); err != nil {
		t.Fatalf("Ingest text error = %v", err)
	}
	txtList, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterText, Limit: 10})
	bigText := strings.Repeat("大文本编辑测试ABCD", 2000) // > 16KB
	updatedDetail, err := svc.UpdateItemText(ctx, txtList.Items[0].ID, bigText)
	if err != nil || updatedDetail.PlainText != bigText {
		t.Fatalf("UpdateItemText(>16KB) failed: err=%v", err)
	}
	_, storedFmts, err := st.GetItemByID(ctx, updatedDetail.ID)
	if err != nil || len(storedFmts) != 1 || storedFmts[0].BlobHash == "" || len(storedFmts[0].InlineData) != 0 {
		t.Fatalf("expected >16KB edited text stored via blob_hash, got %+v (err=%v)", storedFmts, err)
	}
	if err := svc.PasteItem(ctx, updatedDetail.ID, model.PasteOriginal); err != nil {
		t.Fatalf("PasteItem(>16KB original) error = %v", err)
	}
	if len(mockPlat.LastWrite.Formats) != 1 || string(mockPlat.LastWrite.Formats[0].Bytes) != bigText {
		t.Fatalf("expected >16KB blob restored on original paste")
	}
	if err := svc.PasteItem(ctx, updatedDetail.ID, model.PastePlainText); err != nil {
		t.Fatalf("PasteItem(>16KB plaintext) error = %v", err)
	}
	if string(mockPlat.LastWrite.Formats[0].Bytes) != bigText {
		t.Fatalf("expected >16KB plaintext paste match")
	}

	// 4. 压测生成与一键清理（不误删真实记录）
	report, err := svc.RunBenchmark(ctx, 200)
	if err != nil || report.GeneratedCount != 200 {
		t.Fatalf("RunBenchmark() failed: %+v (err=%v)", report, err)
	}
	cleared, err := svc.ClearBenchmarkData(ctx)
	if err != nil || cleared != 200 {
		t.Fatalf("ClearBenchmarkData() expected 200, got %d (err=%v)", cleared, err)
	}
	remaining, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10, IncludeTotal: true})
	if remaining.TotalCount != 3 {
		t.Fatalf("expected 3 user items intact after clearing benchmark, got %d", remaining.TotalCount)
	}
	if !emitter.hasEvent("clip:changed") {
		t.Fatal("expected clip:changed event emitted")
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/history/... -v`
Expected: FAIL（`internal/history` 尚未创建）。

- [ ] **Step 3: 实现 `internal/history/service.go`、`worker.go` 与 `benchmark.go`**

Create `internal/history/service.go`:
```go
package history

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"clipgear/internal/blob"
	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/platform"
	"clipgear/internal/store"
	"clipgear/pkg/model"
)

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

var _ Service = (*DefaultService)(nil)

type thumbJob struct {
	itemID   string
	blobHash string
	metaMap  map[string]any
}

type DefaultService struct {
	cfgMgr       config.Manager
	store        store.Store
	blobs        blob.Manager
	clipboard    platform.ClipboardProvider
	appDetect    platform.AppDetector
	win          platform.WindowIntegration
	events       EventEmitter
	thumbCh      chan thumbJob
	iconInFlight sync.Map
}

func NewService(
	cfgMgr config.Manager,
	st store.Store,
	blobs blob.Manager,
	clipboard platform.ClipboardProvider,
	appDetect platform.AppDetector,
	win platform.WindowIntegration,
	events EventEmitter,
) *DefaultService {
	return &DefaultService{
		cfgMgr:    cfgMgr,
		store:     st,
		blobs:     blobs,
		clipboard: clipboard,
		appDetect: appDetect,
		win:       win,
		events:    events,
		thumbCh:   make(chan thumbJob, 64),
	}
}

func (s *DefaultService) emitChanged(reason, itemID string) {
	if s.events != nil {
		s.events.Emit("clip:changed", map[string]any{
			"reason": reason,
			"itemId": itemID,
		})
	}
}

func (s *DefaultService) makeFormatRecord(uti string, data []byte) (store.FormatRecord, error) {
	if len(data) <= model.InlineFormatMaxBytes {
		return store.FormatRecord{
			UTIType:    uti,
			ByteSize:   int64(len(data)),
			InlineData: data,
		}, nil
	}
	hash, sz, err := s.blobs.PutBytes(data)
	if err != nil {
		return store.FormatRecord{}, err
	}
	return store.FormatRecord{
		UTIType:  uti,
		ByteSize: sz,
		BlobHash: hash,
	}, nil
}

func (s *DefaultService) readFormatBytes(f store.FormatRecord) ([]byte, error) {
	if f.BlobHash != "" {
		return s.blobs.GetBytes(f.BlobHash)
	}
	return f.InlineData, nil
}

func (s *DefaultService) Ingest(ctx context.Context, p capture.IngestPayload) error {
	id, err := model.NewID()
	if err != nil {
		return err
	}
	cfg := s.cfgMgr.Get()
	nowMs := time.Now().UnixMilli()

	var contentHash string
	var byteSize int64
	var formats []store.FormatRecord
	metaMap := p.PreviewMeta
	if metaMap == nil {
		metaMap = map[string]any{}
	}

	needsThumb := false
	switch p.PrimaryType {
	case model.TypeImage:
		imgMeta, err := s.blobs.SaveNormalizedImage(p.RawImageBytes)
		if err != nil {
			return fmt.Errorf("normalize image: %w", err)
		}
		_, thumbStatErr := os.Stat(s.blobs.ThumbPath(imgMeta.BlobHash))
		thumbExists := thumbStatErr == nil
		needsThumb = !thumbExists

		contentHash = imgMeta.ContentHash
		byteSize = imgMeta.ByteSize
		metaMap["blobHash"] = imgMeta.BlobHash
		metaMap["thumbReady"] = thumbExists
		metaMap["width"] = imgMeta.Width
		metaMap["height"] = imgMeta.Height
		metaMap["format"] = "png"
		formats = []store.FormatRecord{{
			UTIType:  "public.png",
			ByteSize: imgMeta.ByteSize,
			BlobHash: imgMeta.BlobHash,
		}}

	case model.TypeFile:
		normFiles := model.NormalizeFilePaths(p.FileURLs)
		if len(normFiles) > 0 {
			_, isDir := statWithTimeout(normFiles[0], 150*time.Millisecond)
			metaMap["isDir"] = isDir
		}
		contentHash = model.HashFiles(normFiles)
		rawJSON, err := json.Marshal(normFiles)
		if err != nil {
			return err
		}
		rec, err := s.makeFormatRecord("public.file-url", rawJSON)
		if err != nil {
			return err
		}
		byteSize = rec.ByteSize
		formats = []store.FormatRecord{rec}

	default:
		contentHash = model.HashText(p.PlainText)
		plainRec, err := s.makeFormatRecord("public.utf8-plain-text", []byte(p.PlainText))
		if err != nil {
			return err
		}
		byteSize = plainRec.ByteSize
		formats = append(formats, plainRec)
		for _, extra := range p.ExtraFormats {
			rec, err := s.makeFormatRecord(extra.UTI, extra.Bytes)
			if err != nil {
				return err
			}
			formats = append(formats, rec)
		}
	}

	metaBytes, _ := json.Marshal(metaMap)
	savedID, _, err := s.store.UpsertClipItem(ctx, store.UpsertRecord{
		ID:            id,
		ContentHash:   contentHash,
		PrimaryType:   p.PrimaryType,
		PlainText:     p.PlainText,
		CharCount:     utf8.RuneCountInString(p.PlainText),
		ByteSize:      byteSize,
		PreviewMeta:   string(metaBytes),
		SourceAppID:   p.SourceApp.BundleID,
		SourceAppName: p.SourceApp.Name,
		DeviceID:      cfg.DeviceID,
		NowMs:         nowMs,
		Formats:       formats,
	})
	if err != nil {
		if s.events != nil {
			s.events.Emit("app:toast", map[string]any{"level": "error", "message": "写入剪贴板历史失败: " + err.Error()})
		}
		return err
	}

	if p.SourceApp.BundleID != "" && !s.blobs.HasAppIcon(p.SourceApp.BundleID) {
		bundleID := p.SourceApp.BundleID
		if _, loaded := s.iconInFlight.LoadOrStore(bundleID, struct{}{}); !loaded {
			go func() {
				defer s.iconInFlight.Delete(bundleID)
				if pngBytes, err := s.appDetect.ExtractAppIconPNG(bundleID); err == nil && len(pngBytes) > 0 {
					_, _ = s.blobs.SaveAppIcon(bundleID, pngBytes)
				}
			}()
		}
	}

	if p.PrimaryType == model.TypeImage && needsThumb {
		if blobHash, ok := metaMap["blobHash"].(string); ok && blobHash != "" {
			clonedMeta := make(map[string]any, len(metaMap))
			for k, v := range metaMap {
				clonedMeta[k] = v
			}
			job := thumbJob{itemID: savedID, blobHash: blobHash, metaMap: clonedMeta}
			select {
			case s.thumbCh <- job:
			default:
				go s.processThumbJob(ctx, job)
			}
		}
	}

	s.emitChanged("ingested", savedID)
	return nil
}

func startOfLocalDayMs(now time.Time) int64 {
	y, m, d := now.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, now.Location()).UnixMilli()
}

func (s *DefaultService) ListItems(ctx context.Context, q model.ListQuery) (*model.ListResult, error) {
	return s.store.ListItems(ctx, q, startOfLocalDayMs(time.Now()))
}

func statWithTimeout(path string, timeout time.Duration) (exists bool, isDir bool) {
	type res struct {
		exists bool
		isDir  bool
	}
	ch := make(chan res, 1)
	go func() {
		st, err := os.Stat(path)
		if err != nil {
			ch <- res{exists: false}
			return
		}
		ch <- res{exists: true, isDir: st.IsDir()}
	}()
	select {
	case r := <-ch:
		return r.exists, r.isDir
	case <-time.After(timeout):
		return false, false
	}
}

func (s *DefaultService) GetItemDetail(ctx context.Context, id string) (*model.ClipItemDetail, error) {
	detail, formats, err := s.store.GetItemByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if detail.PrimaryType == model.TypeFile {
		var paths []string
		for _, f := range formats {
			if f.UTIType == "public.file-url" {
				if raw, err := s.readFormatBytes(f); err == nil {
					_ = json.Unmarshal(raw, &paths)
				}
			}
		}
		if len(paths) == 0 && detail.PlainText != "" {
			paths = strings.Split(detail.PlainText, "\n")
		}
		cleanPaths := make([]string, 0, len(paths))
		for _, p := range paths {
			if p != "" {
				cleanPaths = append(cleanPaths, p)
			}
		}
		entries := make([]model.FileEntryStatus, len(cleanPaths))
		var wg sync.WaitGroup
		for idx, p := range cleanPaths {
			wg.Add(1)
			go func(i int, targetPath string) {
				defer wg.Done()
				ex, dir := statWithTimeout(targetPath, 200*time.Millisecond)
				entries[i] = model.FileEntryStatus{
					Path:   targetPath,
					Name:   filepath.Base(targetPath),
					IsDir:  dir,
					Exists: ex,
				}
			}(idx, p)
		}
		wg.Wait()
		detail.Files = entries
	}
	return detail, nil
}

func (s *DefaultService) UpdateItemText(ctx context.Context, id string, newText string) (*model.ClipItemDetail, error) {
	newType, metaMap := capture.ClassifyTextValue(newText)
	metaJSON, _ := json.Marshal(metaMap)
	newHash := model.HashText(newText)
	fmtRec, err := s.makeFormatRecord("public.utf8-plain-text", []byte(newText))
	if err != nil {
		return nil, err
	}
	survivingID, err := s.store.UpdateItemText(ctx, id, newText, newHash, newType, string(metaJSON), fmtRec, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	s.emitChanged("updated", survivingID)
	return s.GetItemDetail(ctx, survivingID)
}

func (s *DefaultService) PasteItem(ctx context.Context, id string, mode model.PasteMode) error {
	detail, formats, err := s.store.GetItemByID(ctx, id)
	if err != nil {
		return err
	}

	if mode == model.PastePlainText {
		err = s.clipboard.WriteFormats([]platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte(detail.PlainText)},
		}, nil, true)
	} else if detail.PrimaryType == model.TypeFile {
		var fileURLs []string
		for _, f := range formats {
			if f.UTIType == "public.file-url" {
				raw, readErr := s.readFormatBytes(f)
				if readErr != nil {
					return readErr
				}
				if unmarshalErr := json.Unmarshal(raw, &fileURLs); unmarshalErr != nil {
					return unmarshalErr
				}
			}
		}
		err = s.clipboard.WriteFormats(nil, fileURLs, true)
	} else {
		outFormats := make([]platform.FormatData, 0, len(formats))
		for _, f := range formats {
			raw, readErr := s.readFormatBytes(f)
			if readErr != nil {
				return readErr
			}
			outFormats = append(outFormats, platform.FormatData{UTI: f.UTIType, Bytes: raw})
		}
		err = s.clipboard.WriteFormats(outFormats, nil, true)
	}
	if err != nil {
		if s.events != nil {
			s.events.Emit("app:toast", map[string]any{"level": "error", "message": "写入系统剪贴板失败: " + err.Error()})
		}
		return err
	}

	if s.cfgMgr.Get().MoveToTopOnPaste {
		_ = s.store.TouchCopiedAt(ctx, id, time.Now().UnixMilli())
		s.emitChanged("updated", id)
	}

	trusted := s.win.IsAccessibilityTrusted(false)
	if pasteErr := s.win.RestoreFocusAndPaste(trusted); pasteErr != nil {
		if s.events != nil {
			s.events.Emit("app:toast", map[string]any{"level": "error", "message": "恢复焦点或自动粘贴失败: " + pasteErr.Error()})
		}
		return pasteErr
	}
	return nil
}

func (s *DefaultService) SetPinned(ctx context.Context, id string, pinned bool) error {
	if err := s.store.SetPinned(ctx, id, pinned, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitChanged("updated", id)
	return nil
}

func (s *DefaultService) DeleteItem(ctx context.Context, id string) error {
	if err := s.store.SoftDeleteItem(ctx, id, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitChanged("deleted", id)
	return nil
}

func (s *DefaultService) ClearUnprotectedHistory(ctx context.Context) (int64, error) {
	n, err := s.store.ClearUnprotectedHistory(ctx, time.Now().UnixMilli())
	if err != nil {
		return 0, err
	}
	s.emitChanged("deleted", "")
	return n, nil
}

func (s *DefaultService) ListCollections(ctx context.Context) ([]model.Collection, error) {
	return s.store.ListCollections(ctx)
}

func (s *DefaultService) CreateCollection(ctx context.Context, name string) (*model.Collection, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return nil, fmt.Errorf("collection name cannot be empty")
	}
	id, err := model.NewID()
	if err != nil {
		return nil, err
	}
	col, err := s.store.CreateCollection(ctx, id, trimmed, "folder", time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	s.emitChanged("updated", "")
	return col, nil
}

func (s *DefaultService) RenameCollection(ctx context.Context, id, name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return fmt.Errorf("collection name cannot be empty")
	}
	if err := s.store.RenameCollection(ctx, id, trimmed, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitChanged("updated", "")
	return nil
}

func (s *DefaultService) DeleteCollection(ctx context.Context, id string) error {
	if err := s.store.DeleteCollection(ctx, id, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitChanged("updated", "")
	return nil
}

func (s *DefaultService) SetItemCollections(ctx context.Context, itemID string, collectionIDs []string) error {
	if err := s.store.SetItemCollections(ctx, itemID, collectionIDs, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitChanged("updated", itemID)
	return nil
}

func (s *DefaultService) GetStorageStats(ctx context.Context) (*model.StorageStats, error) {
	st, err := s.store.GetStorageStats(ctx)
	if err != nil {
		return nil, err
	}
	bBytes, tBytes, _ := s.blobs.DirSizes()
	st.BlobsBytes = bBytes
	st.ThumbsBytes = tBytes
	return st, nil
}

func (s *DefaultService) ListRecentSourceApps(ctx context.Context) ([]model.SourceAppSummary, error) {
	return s.store.ListRecentSourceApps(ctx, 30)
}
```

Create `internal/history/worker.go`:
```go
package history

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"
)

const tombstoneRetentionMs = 7 * 24 * 3600 * 1000

func (s *DefaultService) StartBackgroundWorkers(ctx context.Context) {
	go s.runThumbnailWorker(ctx)
	go s.runMaintenanceLoop(ctx)
}

func (s *DefaultService) processThumbJob(ctx context.Context, job thumbJob) {
	if _, err := s.blobs.GenerateThumbnail(job.blobHash, 240); err != nil {
		slog.Warn("generate thumbnail failed", "blob", job.blobHash, "err", err)
		return
	}
	job.metaMap["thumbReady"] = true
	metaBytes, _ := json.Marshal(job.metaMap)
	if err := s.store.UpdateThumbReady(ctx, job.itemID, string(metaBytes)); err == nil {
		s.emitChanged("thumb_ready", job.itemID)
	}
}

func (s *DefaultService) runThumbnailWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-s.thumbCh:
			s.processThumbJob(ctx, job)
		}
	}
}

func (s *DefaultService) runMaintenanceLoop(ctx context.Context) {
	initTimer := time.NewTimer(1 * time.Minute)
	defer initTimer.Stop()

	select {
	case <-ctx.Done():
		return
	case <-initTimer.C:
		_ = s.RunMaintenanceNow(ctx)
	}

	ticker := time.NewTicker(6 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = s.RunMaintenanceNow(ctx)
		}
	}
}

func (s *DefaultService) RunMaintenanceNow(ctx context.Context) error {
	cfg := s.cfgMgr.Get()
	refs, err := s.store.RunRetentionAndPurge(
		ctx,
		cfg.RetentionDays,
		cfg.MaxItems,
		tombstoneRetentionMs,
		time.Now().UnixMilli(),
	)
	if err != nil {
		return err
	}
	_, err = s.blobs.DeleteUnreferenced(refs)
	return err
}
```

Create `internal/history/benchmark.go`:
```go
package history

import (
	"context"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"clipgear/internal/store"
	"clipgear/pkg/model"
)

func computeP95(samples []int64) int64 {
	if len(samples) == 0 {
		return 0
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	idx := int(float64(len(sorted)-1) * 0.95)
	return sorted[idx]
}

func (s *DefaultService) RunBenchmark(ctx context.Context, count int) (*model.BenchmarkReport, error) {
	if count <= 0 {
		count = 50000
	}
	_, _ = s.store.DeleteBenchmarkItems(ctx)
	cfg := s.cfgMgr.Get()
	baseNow := time.Now().UnixMilli() - int64(count)*10
	records := make([]store.UpsertRecord, 0, count)

	for i := 0; i < count; i++ {
		id, err := model.NewID()
		if err != nil {
			return nil, err
		}
		var pType model.PrimaryType
		var text string
		var meta string

		switch i % 5 {
		case 0:
			pType = model.TypeText
			text = fmt.Sprintf("【Seller-Node%d】Listing 定时同步超时 scheduleId: %d trace=bench-%d", i%16, 5491300000+i, i)
			meta = "{}"
		case 1:
			pType = model.TypeText
			text = fmt.Sprintf("SafeJacksonAutoMappingRequestParameterResolver_%d_Handler", i)
			meta = "{}"
		case 2:
			pType = model.TypeLink
			text = fmt.Sprintf("https://github.com/Sunshow/clipgear/issues/%d", i+1)
			meta = `{"host":"github.com","scheme":"https"}`
		case 3:
			pType = model.TypeColor
			text = fmt.Sprintf("#%06X", (i*2654435761)&0xFFFFFF)
			meta = fmt.Sprintf(`{"hex":"%s","raw":"%s"}`, text, text)
		default:
			pType = model.TypeText
			text = fmt.Sprintf("/etc/nginx/ssl/rustfs-%d.wududu.com/fullchain.pem", i)
			meta = "{}"
		}

		records = append(records, store.UpsertRecord{
			ID:            id,
			ContentHash:   model.HashText(text),
			PrimaryType:   pType,
			PlainText:     text,
			CharCount:     utf8.RuneCountInString(text),
			ByteSize:      int64(len(text)),
			PreviewMeta:   meta,
			SourceAppID:   model.BenchmarkAppBundleID,
			SourceAppName: "ClipGear Benchmark",
			DeviceID:      cfg.DeviceID,
			NowMs:         baseNow + int64(i)*10,
			Formats: []store.FormatRecord{
				{UTIType: "public.utf8-plain-text", ByteSize: int64(len(text)), InlineData: []byte(text)},
			},
		})
	}

	if err := s.store.BulkInsertBenchmarkItems(ctx, records); err != nil {
		return nil, err
	}

	trigramQueries := []string{"同步超时", "AutoMapping", "wududu.com", "scheduleId", "clipgear/issues"}
	shortQueries := []string{"定时", "10", "Go", "ZZ"}
	var trigramTimes, shortTimes, pageTimes []int64

	for i := 0; i < 15; i++ {
		t0 := time.Now()
		_, _ = s.ListItems(ctx, model.ListQuery{
			Filter:       model.FilterAll,
			Keyword:      trigramQueries[i%len(trigramQueries)],
			Limit:        50,
			IncludeTotal: i == 0,
		})
		trigramTimes = append(trigramTimes, time.Since(t0).Milliseconds())

		t1 := time.Now()
		_, _ = s.ListItems(ctx, model.ListQuery{
			Filter:       model.FilterAll,
			Keyword:      shortQueries[i%len(shortQueries)],
			Limit:        50,
			IncludeTotal: true,
		})
		shortTimes = append(shortTimes, time.Since(t1).Milliseconds())

		t2 := time.Now()
		_, _ = s.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 50})
		pageTimes = append(pageTimes, time.Since(t2).Milliseconds())
	}

	s.emitChanged("ingested", "")
	return &model.BenchmarkReport{
		GeneratedCount:     count,
		TrigramSearchP95Ms: computeP95(trigramTimes),
		ShortSearchP95Ms:   computeP95(shortTimes),
		FirstPageP95Ms:     computeP95(pageTimes),
	}, nil
}

func (s *DefaultService) ClearBenchmarkData(ctx context.Context) (int64, error) {
	deleted, err := s.store.DeleteBenchmarkItems(ctx)
	if err != nil {
		return 0, err
	}
	// 仅统计当前存活引用并回收孤儿 Blob，绝不触发用户的按天数/条数淘汰策略
	if refs, refErr := s.store.RunRetentionAndPurge(ctx, 0, 0, 0, time.Now().UnixMilli()); refErr == nil {
		_, _ = s.blobs.DeleteUnreferenced(refs)
	}
	_ = s.store.Vacuum(ctx)
	s.emitChanged("deleted", "")
	return deleted, nil
}
```

- [ ] **Step 4: 运行测试确认通过并提交**

Run:
```bash
go test ./internal/history/... -v
git add internal/history/
git commit -m "feat: 实现历史领域编排服务、异步缩略图队列与基准压测器"
```
Expected: `PASS`，生成提交记录。

---

## Chunk 7: macOS 原生适配层 (`internal/platform/darwin`)

### Task 8: 实现 macOS CGo 桥接（NSPasteboard、NSWorkspace、NSPanel、焦点恢复与 CGEvent 粘贴）

**Files:**
- Create: `internal/platform/darwin/bridge.h`
- Create: `internal/platform/darwin/bridge.m`
- Create: `internal/platform/darwin/pasteboard.go`
- Create: `internal/platform/darwin/app_detector.go`
- Create: `internal/platform/darwin/window.go`
- Test: `internal/platform/darwin/darwin_test.go`

- [ ] **Step 1: 编写 `internal/platform/darwin/darwin_test.go` 集成测试**

Create `internal/platform/darwin/darwin_test.go`:
```go
//go:build darwin

package darwin_test

import (
	"os"
	"path/filepath"
	"testing"

	"clipgear/internal/platform"
	"clipgear/internal/platform/darwin"
	"clipgear/pkg/model"
)

func TestDarwinAdapter_SelfWriteRoundtripAndFrontmostApp(t *testing.T) {
	adapter := darwin.NewAdapter()

	// 1. 测试带自写标记的多格式写入与原子读取
	err := adapter.WriteFormats([]platform.FormatData{
		{UTI: "public.utf8-plain-text", Bytes: []byte("ClipGear Darwin Test")},
		{UTI: "public.html", Bytes: []byte("<b>ClipGear Darwin Test</b>")},
	}, nil, true)
	if err != nil {
		t.Fatalf("WriteFormats(text+html) error = %v", err)
	}

	snap, err := adapter.ReadCurrent()
	if err != nil {
		t.Fatalf("ReadCurrent() error = %v", err)
	}
	if !snap.IsSelfWrite {
		t.Fatalf("expected IsSelfWrite=true on snapshot written with markSelfWrite=true")
	}
	foundText := false
	for _, f := range snap.Formats {
		if f.UTI == "public.utf8-plain-text" && string(f.Bytes) == "ClipGear Darwin Test" {
			foundText = true
		}
	}
	if !foundText {
		t.Fatalf("expected utf8 plain text read back, got %+v", snap.Formats)
	}

	// 2. 测试多文件 URL（2 个文件）写回与路径还原
	tmpDir := t.TempDir()
	tmpFile1 := filepath.Join(tmpDir, "sample1.txt")
	tmpFile2 := filepath.Join(tmpDir, "sample2.txt")
	_ = os.WriteFile(tmpFile1, []byte("hello-1"), 0o644)
	_ = os.WriteFile(tmpFile2, []byte("hello-2"), 0o644)
	if err := adapter.WriteFormats(nil, []string{tmpFile1, tmpFile2}, true); err != nil {
		t.Fatalf("WriteFormats(fileURLs) error = %v", err)
	}
	fileSnap, err := adapter.ReadCurrent()
	if err != nil {
		t.Fatalf("ReadCurrent(file) error = %v", err)
	}
	if !fileSnap.IsSelfWrite || len(fileSnap.FileURLs) != 2 {
		t.Fatalf("expected 2 fileURLs with IsSelfWrite=true, got %+v", fileSnap)
	}

	// 3. 测试密码管理器敏感标记 ConcealedType 识别
	if err := adapter.WriteFormats([]platform.FormatData{
		{UTI: "public.utf8-plain-text", Bytes: []byte("top-secret")},
		{UTI: "org.nspasteboard.ConcealedType", Bytes: []byte("1")},
	}, nil, false); err != nil {
		t.Fatalf("WriteFormats(concealed) error = %v", err)
	}
	secSnap, err := adapter.ReadCurrent()
	if err != nil || !secSnap.IsSensitive || secSnap.IsSelfWrite {
		t.Fatalf("expected IsSensitive=true IsSelfWrite=false, got %+v (err=%v)", secSnap, err)
	}

	// 3. 测试前台应用读取与自过滤焦点捕获不崩溃
	_, _ = adapter.FrontmostApp()
	if err := adapter.CapturePreviousApp(model.AppBundleID); err != nil {
		t.Fatalf("CapturePreviousApp() error = %v", err)
	}
	_, _, err = adapter.ComputePopupOrigin(platform.PositionCenter, 420, 760)
	if err != nil {
		t.Fatalf("ComputePopupOrigin() error = %v", err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/platform/darwin/... -v`
Expected: FAIL（`internal/platform/darwin` 尚未实现）。

- [ ] **Step 3: 实现 Objective-C 桥接文件 `bridge.h`、`bridge.m` 与 Go 封装文件**

Create `internal/platform/darwin/bridge.h`:
```c
#ifndef CLIPGEAR_DARWIN_BRIDGE_H
#define CLIPGEAR_DARWIN_BRIDGE_H

#include <stdint.h>
#include <stddef.h>

typedef struct {
    char *uti;
    unsigned char *bytes;
    size_t len;
} CGFormatEntry;

typedef struct {
    long change_count;
    int is_sensitive;
    int is_self_write;
    CGFormatEntry *formats;
    size_t format_count;
    char **file_paths;
    size_t file_count;
} CGPasteboardSnapshot;

long cg_pasteboard_change_count(void);
CGPasteboardSnapshot cg_read_pasteboard(const char *self_marker_uti);
void cg_free_snapshot(CGPasteboardSnapshot snap);

int cg_write_pasteboard(
    const CGFormatEntry *formats,
    size_t format_count,
    const char **file_paths,
    size_t file_count,
    const char *self_marker_uti
);

void cg_frontmost_app(char **out_bundle_id, char **out_name);
unsigned char *cg_extract_app_icon_png(const char *bundle_id, size_t *out_len);

void cg_configure_floating_panel(uintptr_t ns_window_ptr);
void cg_set_accessory_policy(void);
void cg_capture_previous_app(const char *self_bundle_id);
void cg_compute_popup_origin(int mode, int win_w, int win_h, int *out_x, int *out_y);
int cg_is_accessibility_trusted(int prompt_user);
void cg_open_accessibility_settings(void);
int cg_set_launch_at_login(int enabled);
int cg_is_control_pressed(void);
void cg_restore_focus_and_paste(int simulate_cmd_v);

#endif
```

Create `internal/platform/darwin/bridge.m`:
```objc
#import "bridge.h"
#import <Cocoa/Cocoa.h>
#import <ApplicationServices/ApplicationServices.h>
#import <ServiceManagement/ServiceManagement.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

static NSRunningApplication *gPreviousExternalApp = nil;

static void run_on_main_sync(dispatch_block_t block) {
    if ([NSThread isMainThread] || NSApp == nil || ![NSApp isRunning]) {
        block();
    } else {
        dispatch_sync(dispatch_get_main_queue(), block);
    }
}

static char *dup_nsstring(NSString *s) {
    if (!s) return strdup("");
    const char *utf8 = [s UTF8String];
    return strdup(utf8 ? utf8 : "");
}

long cg_pasteboard_change_count(void) {
    __block long cnt = 0;
    run_on_main_sync(^{
        @autoreleasepool {
            cnt = (long)[[NSPasteboard generalPasteboard] changeCount];
        }
    });
    return cnt;
}

CGPasteboardSnapshot cg_read_pasteboard(const char *self_marker_uti) {
    __block CGPasteboardSnapshot out;
    memset(&out, 0, sizeof(CGPasteboardSnapshot));

    run_on_main_sync(^{
        @autoreleasepool {
            NSPasteboard *pb = [NSPasteboard generalPasteboard];
            out.change_count = (long)[pb changeCount];
            NSArray<NSPasteboardType> *types = [pb types];
            if (!types || [types count] == 0) {
                return;
            }

            NSString *selfMarker = self_marker_uti ? [NSString stringWithUTF8String:self_marker_uti] : @"";
            NSSet<NSString *> *sensitiveSet = [NSSet setWithArray:@[
                @"org.nspasteboard.ConcealedType",
                @"org.nspasteboard.TransientType",
                @"org.nspasteboard.AutoGeneratedType",
                @"com.agilebits.onepassword"
            ]];

            for (NSString *t in types) {
                if ([selfMarker length] > 0 && [t isEqualToString:selfMarker]) {
                    out.is_self_write = 1;
                }
                if ([sensitiveSet containsObject:t]) {
                    out.is_sensitive = 1;
                }
            }

            NSDictionary *urlOpts = @{NSPasteboardURLReadingFileURLsOnlyKey: @YES};
            NSArray<NSURL *> *urls = [pb readObjectsForClasses:@[[NSURL class]] options:urlOpts];
            if (urls && [urls count] > 0) {
                out.file_paths = (char **)calloc([urls count], sizeof(char *));
                size_t idx = 0;
                for (NSURL *u in urls) {
                    if ([u isFileURL] && u.path) {
                        out.file_paths[idx++] = dup_nsstring(u.path);
                    }
                }
                out.file_count = idx;
            }

            NSArray<NSString *> *wantedUTIs = @[
                @"public.utf8-plain-text",
                @"public.html",
                @"public.rtf",
                @"public.png",
                @"public.tiff"
            ];
            out.formats = (CGFormatEntry *)calloc([wantedUTIs count], sizeof(CGFormatEntry));
            size_t fIdx = 0;
            for (NSString *uti in wantedUTIs) {
                NSData *data = [pb dataForType:uti];
                if (data && [data length] > 0) {
                    size_t n = (size_t)[data length];
                    unsigned char *buf = (unsigned char *)malloc(n);
                    if (buf) {
                        memcpy(buf, [data bytes], n);
                        out.formats[fIdx].uti = dup_nsstring(uti);
                        out.formats[fIdx].bytes = buf;
                        out.formats[fIdx].len = n;
                        fIdx++;
                    }
                }
            }
            out.format_count = fIdx;
        }
    });
    return out;
}

void cg_free_snapshot(CGPasteboardSnapshot snap) {
    if (snap.formats) {
        for (size_t i = 0; i < snap.format_count; i++) {
            free(snap.formats[i].uti);
            free(snap.formats[i].bytes);
        }
        free(snap.formats);
    }
    if (snap.file_paths) {
        for (size_t i = 0; i < snap.file_count; i++) {
            free(snap.file_paths[i]);
        }
        free(snap.file_paths);
    }
}

int cg_write_pasteboard(
    const CGFormatEntry *formats,
    size_t format_count,
    const char **file_paths,
    size_t file_count,
    const char *self_marker_uti
) {
    __block int result = 0;
    run_on_main_sync(^{
        @autoreleasepool {
            NSPasteboard *pb = [NSPasteboard generalPasteboard];
            [pb clearContents];

            if (file_count > 0 && file_paths != NULL) {
                NSMutableArray<NSURL *> *urls = [NSMutableArray arrayWithCapacity:file_count];
                for (size_t i = 0; i < file_count; i++) {
                    NSString *p = [NSString stringWithUTF8String:file_paths[i]];
                    if (p) {
                        NSURL *u = [NSURL fileURLWithPath:p];
                        if (u) [urls addObject:u];
                    }
                }
                BOOL ok = [pb writeObjects:urls];
                if (ok && self_marker_uti && strlen(self_marker_uti) > 0) {
                    NSString *marker = [NSString stringWithUTF8String:self_marker_uti];
                    NSPasteboardItem *firstItem = [[pb pasteboardItems] firstObject];
                    if (firstItem) {
                        [firstItem setData:[NSData dataWithBytes:"1" length:1] forType:marker];
                    }
                }
                result = ok ? 1 : 0;
                return;
            }

            NSPasteboardItem *item = [[[NSPasteboardItem alloc] init] autorelease];
            for (size_t i = 0; i < format_count; i++) {
                NSString *uti = [NSString stringWithUTF8String:formats[i].uti];
                NSData *data = [NSData dataWithBytes:formats[i].bytes length:formats[i].len];
                if (uti && data) {
                    [item setData:data forType:uti];
                }
            }
            if (self_marker_uti && strlen(self_marker_uti) > 0) {
                NSString *marker = [NSString stringWithUTF8String:self_marker_uti];
                [item setData:[NSData dataWithBytes:"1" length:1] forType:marker];
            }
            result = [pb writeObjects:@[item]] ? 1 : 0;
        }
    });
    return result;
}

void cg_frontmost_app(char **out_bundle_id, char **out_name) {
    __block char *bid = NULL;
    __block char *nm = NULL;
    run_on_main_sync(^{
        @autoreleasepool {
            NSRunningApplication *app = [[NSWorkspace sharedWorkspace] frontmostApplication];
            bid = dup_nsstring(app ? app.bundleIdentifier : @"");
            nm = dup_nsstring(app ? app.localizedName : @"");
        }
    });
    *out_bundle_id = bid;
    *out_name = nm;
}

unsigned char *cg_extract_app_icon_png(const char *bundle_id, size_t *out_len) {
    *out_len = 0;
    if (!bundle_id || strlen(bundle_id) == 0) return NULL;

    @autoreleasepool {
        NSString *bid = [NSString stringWithUTF8String:bundle_id];
        NSURL *appURL = [[NSWorkspace sharedWorkspace] URLForApplicationWithBundleIdentifier:bid];
        if (!appURL || !appURL.path) return NULL;

        NSImage *icon = [[NSWorkspace sharedWorkspace] iconForFile:appURL.path];
        if (!icon) return NULL;

        int px = 128;
        NSBitmapImageRep *rep = [[[NSBitmapImageRep alloc]
            initWithBitmapDataPlanes:NULL
                          pixelsWide:px
                          pixelsHigh:px
                       bitsPerSample:8
                     samplesPerPixel:4
                            hasAlpha:YES
                            isPlanar:NO
                      colorSpaceName:NSDeviceRGBColorSpace
                         bytesPerRow:0
                        bitsPerPixel:0] autorelease];
        if (!rep) return NULL;

        [NSGraphicsContext saveGraphicsState];
        [NSGraphicsContext setCurrentContext:[NSGraphicsContext graphicsContextWithBitmapImageRep:rep]];
        [icon drawInRect:NSMakeRect(0, 0, px, px) fromRect:NSZeroRect operation:NSCompositingOperationSourceOver fraction:1.0];
        [NSGraphicsContext restoreGraphicsState];

        NSData *png = [rep representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
        if (!png || [png length] == 0) return NULL;

        size_t len = (size_t)[png length];
        unsigned char *buf = (unsigned char *)malloc(len);
        if (!buf) return NULL;
        memcpy(buf, [png bytes], len);
        *out_len = len;
        return buf;
    }
}

void cg_set_accessory_policy(void) {
    run_on_main_sync(^{
        if (NSApp != nil) {
            [NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
        }
    });
}

void cg_configure_floating_panel(uintptr_t ns_window_ptr) {
    if (ns_window_ptr == 0) return;
    run_on_main_sync(^{
        NSWindow *win = (NSWindow *)ns_window_ptr;
        [win setLevel:NSPopUpMenuWindowLevel];
        [win setCollectionBehavior:
            NSWindowCollectionBehaviorCanJoinAllSpaces |
            NSWindowCollectionBehaviorFullScreenAuxiliary |
            NSWindowCollectionBehaviorTransient];
        if ([win isKindOfClass:[NSPanel class]]) {
            NSPanel *panel = (NSPanel *)win;
            [panel setFloatingPanel:YES];
            [panel setHidesOnDeactivate:NO];
        }
    });
}

void cg_capture_previous_app(const char *self_bundle_id) {
    NSString *selfID = self_bundle_id ? [NSString stringWithUTF8String:self_bundle_id] : @"";
    run_on_main_sync(^{
        @autoreleasepool {
            NSRunningApplication *front = [[NSWorkspace sharedWorkspace] frontmostApplication];
            if (!front) return;
            // 优先按 PID 过滤自身进程（兼容裸二进制开发/单测模式 bundleIdentifier 为 nil 的情况）
            if (front.processIdentifier == getpid()) {
                return;
            }
            if (front.bundleIdentifier && [front.bundleIdentifier isEqualToString:selfID]) {
                return;
            }
            @synchronized ([NSWorkspace sharedWorkspace]) {
                if (gPreviousExternalApp != front) {
                    [gPreviousExternalApp release];
                    gPreviousExternalApp = [front retain];
                }
            }
        }
    });
}

void cg_compute_popup_origin(int mode, int win_w, int win_h, int *out_x, int *out_y) {
    __block int rx = 100;
    __block int ry = 60;
    run_on_main_sync(^{
        @autoreleasepool {
            NSPoint mouse = [NSEvent mouseLocation];
            NSArray<NSScreen *> *screens = [NSScreen screens];
            if (!screens || [screens count] == 0) {
                return;
            }
            NSScreen *primary = screens[0];
            CGFloat primaryH = primary.frame.size.height;
            NSScreen *target = primary;
            for (NSScreen *sc in screens) {
                if (NSPointInRect(mouse, sc.frame)) {
                    target = sc;
                    break;
                }
            }

            NSRect vf = target.visibleFrame;
            CGFloat minX = vf.origin.x + 8;
            CGFloat maxX = vf.origin.x + vf.size.width - win_w - 8;
            CGFloat topScreenY = primaryH - (vf.origin.y + vf.size.height) + 8;
            CGFloat maxScreenY = primaryH - vf.origin.y - win_h - 8;

            CGFloat x = 0;
            CGFloat y = 0;
            if (mode == 0) {
                x = mouse.x - (win_w / 2.0);
                y = topScreenY;
            } else if (mode == 1) {
                x = mouse.x + 12;
                y = (primaryH - mouse.y) + 12;
            } else {
                x = vf.origin.x + (vf.size.width - win_w) / 2.0;
                y = topScreenY + (vf.size.height - win_h) / 2.5;
            }

            // 先夹紧右下界，再夹紧左上界（确保小屏幕下窗口顶部绝不越过菜单栏）
            if (x > maxX) x = maxX;
            if (x < minX) x = minX;
            if (y > maxScreenY) y = maxScreenY;
            if (y < topScreenY) y = topScreenY;

            rx = (int)x;
            ry = (int)y;
        }
    });
    *out_x = rx;
    *out_y = ry;
}

int cg_is_accessibility_trusted(int prompt_user) {
    @autoreleasepool {
        NSDictionary *opts = @{(NSString *)kAXTrustedCheckOptionPrompt: @(prompt_user ? YES : NO)};
        return AXIsProcessTrustedWithOptions((CFDictionaryRef)opts) ? 1 : 0;
    }
}

void cg_open_accessibility_settings(void) {
    @autoreleasepool {
        NSURL *url = [NSURL URLWithString:@"x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"];
        if (url) {
            [[NSWorkspace sharedWorkspace] openURL:url];
        }
    }
}

int cg_set_launch_at_login(int enabled) {
    @autoreleasepool {
        if (@available(macOS 13.0, *)) {
            SMAppService *svc = [SMAppService mainAppService];
            NSError *err = nil;
            BOOL ok = enabled ? [svc registerAndReturnError:&err] : [svc unregisterAndReturnError:&err];
            return ok ? 1 : 0;
        }
        return 0;
    }
}

int cg_is_control_pressed(void) {
    CGEventFlags flags = CGEventSourceFlagsState(kCGEventSourceStateCombinedSessionState);
    return (flags & kCGEventFlagMaskControl) != 0 ? 1 : 0;
}

static void post_cmd_v(void) {
    // 使用 Private 事件源隔离用户当前物理修饰键（例如按 ⇧↩ 时手指尚未松开 Shift，防止合成出 ⇧⌘V 重新触发全局唤起快捷键）
    CGEventSourceRef src = CGEventSourceCreate(kCGEventSourceStatePrivate);
    CGEventRef down = CGEventCreateKeyboardEvent(src, (CGKeyCode)9, true); // 9 = kVK_ANSI_V
    CGEventRef up = CGEventCreateKeyboardEvent(src, (CGKeyCode)9, false);
    CGEventSetFlags(down, kCGEventFlagMaskCommand);
    CGEventSetFlags(up, kCGEventFlagMaskCommand);
    CGEventPost(kCGHIDEventTap, down);
    CGEventPost(kCGHIDEventTap, up);
    if (down) CFRelease(down);
    if (up) CFRelease(up);
    if (src) CFRelease(src);
}

void cg_restore_focus_and_paste(int simulate_cmd_v) {
    NSRunningApplication *target = nil;
    @synchronized ([NSWorkspace sharedWorkspace]) {
        target = [gPreviousExternalApp retain];
    }
    dispatch_async(dispatch_get_global_queue(QOS_CLASS_USER_INTERACTIVE, 0), ^{
        @autoreleasepool {
            if (target && ![target isTerminated]) {
                run_on_main_sync(^{
                    if (@available(macOS 14.0, *)) {
                        if (NSApp != nil) {
                            [NSApp yieldActivationToApplication:target];
                        }
                    }
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
                    [target activateWithOptions:NSApplicationActivateIgnoringOtherApps];
#pragma clang diagnostic pop
                });
            }
            if (simulate_cmd_v) {
                usleep(60 * 1000); // 60ms 等待原窗口接收键盘焦点
                post_cmd_v();
            }
        }
    });
    [target release];
}
```

Create `internal/platform/darwin/pasteboard.go`:
```go
//go:build darwin

package darwin

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa -framework ApplicationServices -framework ServiceManagement
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"context"
	"errors"
	"time"
	"unsafe"

	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

type Adapter struct{}

var (
	_ platform.ClipboardProvider = (*Adapter)(nil)
	_ platform.AppDetector       = (*Adapter)(nil)
	_ platform.WindowIntegration = (*Adapter)(nil)
)

func NewAdapter() *Adapter {
	return &Adapter{}
}

func (a *Adapter) ReadCurrent() (*platform.RawSnapshot, error) {
	cMarker := C.CString(model.SelfWriteMarkerUTI)
	defer C.free(unsafe.Pointer(cMarker))

	csnap := C.cg_read_pasteboard(cMarker)
	defer C.cg_free_snapshot(csnap)

	out := &platform.RawSnapshot{
		ChangeCount: int64(csnap.change_count),
		IsSensitive: csnap.is_sensitive != 0,
		IsSelfWrite: csnap.is_self_write != 0,
	}

	if csnap.format_count > 0 && csnap.formats != nil {
		entries := unsafe.Slice(csnap.formats, int(csnap.format_count))
		out.Formats = make([]platform.FormatData, 0, len(entries))
		for _, e := range entries {
			out.Formats = append(out.Formats, platform.FormatData{
				UTI:   C.GoString(e.uti),
				Bytes: C.GoBytes(unsafe.Pointer(e.bytes), C.int(e.len)),
			})
		}
	}

	if csnap.file_count > 0 && csnap.file_paths != nil {
		cPaths := unsafe.Slice(csnap.file_paths, int(csnap.file_count))
		out.FileURLs = make([]string, 0, len(cPaths))
		for _, cp := range cPaths {
			out.FileURLs = append(out.FileURLs, C.GoString(cp))
		}
	}
	return out, nil
}

func (a *Adapter) WatchChanges(ctx context.Context, pollIntervalMs int) (<-chan platform.RawSnapshot, error) {
	if pollIntervalMs <= 0 {
		pollIntervalMs = 250
	}
	ch := make(chan platform.RawSnapshot, 16)
	lastCount := int64(C.cg_pasteboard_change_count())

	go func() {
		defer close(ch)
		ticker := time.NewTicker(time.Duration(pollIntervalMs) * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cur := int64(C.cg_pasteboard_change_count())
				if cur == lastCount {
					continue
				}
				lastCount = cur
				if snap, err := a.ReadCurrent(); err == nil && snap != nil {
					select {
					case ch <- *snap:
					case <-ctx.Done():
						return
					}
				}
			}
		}
	}()
	return ch, nil
}

func (a *Adapter) WriteFormats(formats []platform.FormatData, fileURLs []string, markSelfWrite bool) error {
	var cMarker *C.char
	if markSelfWrite {
		cMarker = C.CString(model.SelfWriteMarkerUTI)
		defer C.free(unsafe.Pointer(cMarker))
	}

	// 全部数组与缓冲区均在 C 堆通过 calloc/CString/CBytes 分配，零 Go 指针传入 CGo
	var cFormats *C.CGFormatEntry
	var allocatedPtrs []unsafe.Pointer
	defer func() {
		for _, p := range allocatedPtrs {
			C.free(p)
		}
	}()

	if len(formats) > 0 {
		rawArr := C.calloc(C.size_t(len(formats)), C.size_t(unsafe.Sizeof(C.CGFormatEntry{})))
		allocatedPtrs = append(allocatedPtrs, rawArr)
		cFormats = (*C.CGFormatEntry)(rawArr)
		entries := unsafe.Slice(cFormats, len(formats))
		for i, f := range formats {
			cUTI := C.CString(f.UTI)
			allocatedPtrs = append(allocatedPtrs, unsafe.Pointer(cUTI))
			var cBytes *C.uchar
			if len(f.Bytes) > 0 {
				rawPtr := C.CBytes(f.Bytes)
				allocatedPtrs = append(allocatedPtrs, rawPtr)
				cBytes = (*C.uchar)(rawPtr)
			}
			entries[i] = C.CGFormatEntry{
				uti:   cUTI,
				bytes: cBytes,
				len:   C.size_t(len(f.Bytes)),
			}
		}
	}

	var cFiles **C.char
	if len(fileURLs) > 0 {
		var ptrSample *C.char
		rawFiles := C.calloc(C.size_t(len(fileURLs)), C.size_t(unsafe.Sizeof(ptrSample)))
		allocatedPtrs = append(allocatedPtrs, rawFiles)
		cFiles = (**C.char)(rawFiles)
		ptrs := unsafe.Slice(cFiles, len(fileURLs))
		for i, u := range fileURLs {
			cs := C.CString(u)
			allocatedPtrs = append(allocatedPtrs, unsafe.Pointer(cs))
			ptrs[i] = cs
		}
	}

	ok := C.cg_write_pasteboard(cFormats, C.size_t(len(formats)), cFiles, C.size_t(len(fileURLs)), cMarker)
	if ok == 0 {
		return errors.New("write NSPasteboard failed")
	}
	return nil
}
```

Create `internal/platform/darwin/app_detector.go`:
```go
//go:build darwin

package darwin

/*
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"unsafe"

	"clipgear/internal/platform"
)

func (a *Adapter) FrontmostApp() (*platform.AppInfo, error) {
	var cBundle, cName *C.char
	C.cg_frontmost_app(&cBundle, &cName)
	defer C.free(unsafe.Pointer(cBundle))
	defer C.free(unsafe.Pointer(cName))

	return &platform.AppInfo{
		BundleID: C.GoString(cBundle),
		Name:     C.GoString(cName),
	}, nil
}

func (a *Adapter) ExtractAppIconPNG(bundleID string) ([]byte, error) {
	cBid := C.CString(bundleID)
	defer C.free(unsafe.Pointer(cBid))

	var outLen C.size_t
	ptr := C.cg_extract_app_icon_png(cBid, &outLen)
	if ptr == nil || outLen == 0 {
		return nil, nil
	}
	defer C.free(unsafe.Pointer(ptr))
	return C.GoBytes(unsafe.Pointer(ptr), C.int(outLen)), nil
}
```

Create `internal/platform/darwin/window.go`:
```go
//go:build darwin

package darwin

/*
#include <stdlib.h>
#include "bridge.h"
*/
import "C"

import (
	"errors"
	"unsafe"

	"clipgear/internal/platform"
)

func (a *Adapter) SetAccessoryPolicy() {
	C.cg_set_accessory_policy()
}

func (a *Adapter) ConfigureFloatingPanel(nativeWindowPtr uintptr) error {
	C.cg_configure_floating_panel(C.uintptr_t(nativeWindowPtr))
	return nil
}

func (a *Adapter) CapturePreviousApp(selfBundleID string) error {
	cSelf := C.CString(selfBundleID)
	defer C.free(unsafe.Pointer(cSelf))
	C.cg_capture_previous_app(cSelf)
	return nil
}

func (a *Adapter) ComputePopupOrigin(pos platform.PopupPosition, winWidth, winHeight int) (int, int, error) {
	mode := 0
	switch pos {
	case platform.PositionCursor:
		mode = 1
	case platform.PositionCenter:
		mode = 2
	}
	var cx, cy C.int
	C.cg_compute_popup_origin(C.int(mode), C.int(winWidth), C.int(winHeight), &cx, &cy)
	return int(cx), int(cy), nil
}

func (a *Adapter) IsAccessibilityTrusted(promptUser bool) bool {
	p := 0
	if promptUser {
		p = 1
	}
	return C.cg_is_accessibility_trusted(C.int(p)) != 0
}

func (a *Adapter) OpenAccessibilitySettings() error {
	C.cg_open_accessibility_settings()
	return nil
}

func (a *Adapter) SetLaunchAtLogin(enabled bool) error {
	flag := 0
	if enabled {
		flag = 1
	}
	if C.cg_set_launch_at_login(C.int(flag)) == 0 {
		return errors.New("SMAppService launch-at-login registration failed (requires signed .app bundle)")
	}
	return nil
}

func (a *Adapter) IsControlPressed() bool {
	return C.cg_is_control_pressed() != 0
}

func (a *Adapter) RestoreFocusAndPaste(simulateCmdV bool) error {
	flag := 0
	if simulateCmdV {
		flag = 1
	}
	C.cg_restore_focus_and_paste(C.int(flag))
	return nil
}
```

- [ ] **Step 4: 编译并运行 macOS 适配层集成测试，确认通过后提交**

Run:
```bash
go test ./internal/platform/darwin/... -v
git add internal/platform/darwin/
git commit -m "feat: 实现 macOS 原生剪贴板、前台应用图标、浮动面板与自动粘贴适配"
```
Expected: `PASS`，生成提交记录。

---

## Chunk 8: Wails v3 桌面装配层与二进制资源服务 (`internal/app` & `cmd/desktop`)

### Task 9: 实现 `/local-assets` 二进制流处理器、Wails 前端绑定门面与主程序装配

**Files:**
- Create: `internal/app/assets.go`
- Test: `internal/app/assets_test.go`
- Create: `internal/app/binding.go`
- Create: `internal/app/desktop.go`
- Create: `cmd/desktop/main.go`

- [ ] **Step 1: 引入 Wails v3 依赖并编写 `internal/app/assets_test.go` 失败单测**

Run:
```bash
go get github.com/wailsapp/wails/v3@v3.0.0
```

Create `internal/app/assets_test.go`:
```go
package app_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"clipgear/internal/app"
	"clipgear/internal/blob"
)

func TestAssetMiddleware_ImmutableCache_DefaultIcon_AndPathTraversalGuard(t *testing.T) {
	tmp := t.TempDir()
	blobMgr, err := blob.NewFSManager(
		filepath.Join(tmp, "blobs"),
		filepath.Join(tmp, "thumbs"),
		filepath.Join(tmp, "icons"),
	)
	if err != nil {
		t.Fatalf("NewFSManager() error = %v", err)
	}

	hash, _, err := blobMgr.PutBytes([]byte("raw-binary-content"))
	if err != nil {
		t.Fatalf("PutBytes() error = %v", err)
	}

	fallback := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("spa-index"))
	})
	handler := app.NewLocalAssetMiddleware(blobMgr, fallback)

	// 1. 合法 blob 请求返回二进制内容与 immutable 强缓存头
	recBlob := httptest.NewRecorder()
	handler.ServeHTTP(recBlob, httptest.NewRequest(http.MethodGet, "/local-assets/blob/"+hash, nil))
	if recBlob.Code != http.StatusOK || !strings.Contains(recBlob.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("expected 200 with immutable header, got code=%d cc=%q", recBlob.Code, recBlob.Header().Get("Cache-Control"))
	}
	if recBlob.Body.String() != "raw-binary-content" {
		t.Fatalf("unexpected blob body: %q", recBlob.Body.String())
	}

	// 2. 尚未缓存的合法 BundleID 图标请求自动回退内置默认 SVG
	recIcon := httptest.NewRecorder()
	handler.ServeHTTP(recIcon, httptest.NewRequest(http.MethodGet, "/local-assets/icon/com.unknown.app", nil))
	if recIcon.Code != http.StatusOK || !strings.Contains(recIcon.Header().Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("expected SVG fallback icon, got code=%d ct=%q", recIcon.Code, recIcon.Header().Get("Content-Type"))
	}

	// 3. 目录穿越或非法哈希严格返回 400
	for _, badPath := range []string{
		"/local-assets/blob/../../etc/passwd",
		"/local-assets/thumb/not-a-sha256",
		"/local-assets/icon/..%2Fsecret",
	} {
		recBad := httptest.NewRecorder()
		handler.ServeHTTP(recBad, httptest.NewRequest(http.MethodGet, badPath, nil))
		if recBad.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %q, got %d", badPath, recBad.Code)
		}
	}

	// 4. 非 /local-assets/ 请求透传给前端 SPA fallback
	recSPA := httptest.NewRecorder()
	handler.ServeHTTP(recSPA, httptest.NewRequest(http.MethodGet, "/index.html", nil))
	if recSPA.Body.String() != "spa-index" {
		t.Fatalf("expected fallback handler invoked")
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/app/... -v`
Expected: FAIL（`internal/app` 尚未创建）。

- [ ] **Step 3: 实现 `assets.go`、`binding.go`、`desktop.go` 与 `cmd/desktop/main.go`**

Create `internal/app/assets.go`:
```go
package app

import (
	"net/http"
	"os"
	"strings"

	"clipgear/internal/blob"
)

const defaultAppIconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" fill="none">
<rect width="64" height="64" rx="14" fill="#E5E7EB"/>
<rect x="16" y="14" width="32" height="36" rx="6" stroke="#6B7280" stroke-width="3.5"/>
<path d="M24 26H40M24 34H36" stroke="#6B7280" stroke-width="3.5" stroke-linecap="round"/>
</svg>`

func NewLocalAssetMiddleware(blobs blob.Manager, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/local-assets/") {
			if next != nil {
				next.ServeHTTP(w, r)
			} else {
				http.NotFound(w, r)
			}
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		rel := strings.TrimPrefix(r.URL.Path, "/local-assets/")
		parts := strings.SplitN(rel, "/", 2)
		if len(parts) != 2 || parts[1] == "" {
			http.Error(w, "bad asset path", http.StatusBadRequest)
			return
		}

		kind, key := parts[0], parts[1]
		switch kind {
		case "thumb":
			if !blob.IsValidSHA256Hex(key) {
				http.Error(w, "invalid thumb hash", http.StatusBadRequest)
				return
			}
			p := blobs.ThumbPath(key)
			if _, err := os.Stat(p); err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			w.Header().Set("Content-Type", "image/png")
			http.ServeFile(w, r, p)

		case "blob":
			if !blob.IsValidSHA256Hex(key) {
				http.Error(w, "invalid blob hash", http.StatusBadRequest)
				return
			}
			p := blobs.BlobPath(key)
			if _, err := os.Stat(p); err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			http.ServeFile(w, r, p)

		case "icon":
			if !blob.IsValidBundleID(key) {
				http.Error(w, "invalid bundle id", http.StatusBadRequest)
				return
			}
			p := blobs.IconPath(key)
			if _, err := os.Stat(p); err == nil {
				w.Header().Set("Cache-Control", "public, max-age=86400")
				w.Header().Set("Content-Type", "image/png")
				http.ServeFile(w, r, p)
				return
			}
			w.Header().Set("Cache-Control", "public, max-age=300")
			w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
			_, _ = w.Write([]byte(defaultAppIconSVG))

		default:
			http.Error(w, "unknown asset category", http.StatusBadRequest)
		}
	})
}
```

Create `internal/app/binding.go`:
```go
package app

import (
	"context"
	"os/exec"

	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

type WindowController interface {
	HidePopup()
	OpenSettings()
	SetContextMenuOpen(open bool)
	RebindGlobalShortcut(oldShortcut, newShortcut string) error
	Quit()
}

type ClipGearBinding struct {
	dataDir string
	cfgMgr  config.Manager
	svc     history.Service
	winInt  platform.WindowIntegration
	winCtrl WindowController
	emitter history.EventEmitter
}

func NewClipGearBinding(
	dataDir string,
	cfgMgr config.Manager,
	svc history.Service,
	winInt platform.WindowIntegration,
	winCtrl WindowController,
	emitter history.EventEmitter,
) *ClipGearBinding {
	return &ClipGearBinding{
		dataDir: dataDir,
		cfgMgr:  cfgMgr,
		svc:     svc,
		winInt:  winInt,
		winCtrl: winCtrl,
		emitter: emitter,
	}
}

func (b *ClipGearBinding) ListItems(q model.ListQuery) (*model.ListResult, error) {
	return b.svc.ListItems(context.Background(), q)
}

func (b *ClipGearBinding) GetItemDetail(id string) (*model.ClipItemDetail, error) {
	return b.svc.GetItemDetail(context.Background(), id)
}

func (b *ClipGearBinding) UpdateItemText(id string, newText string) (*model.ClipItemDetail, error) {
	return b.svc.UpdateItemText(context.Background(), id, newText)
}

func (b *ClipGearBinding) PasteItem(id string, mode model.PasteMode) error {
	if b.winCtrl != nil {
		b.winCtrl.HidePopup()
	}
	err := b.svc.PasteItem(context.Background(), id, mode)
	if err != nil && b.emitter != nil {
		b.emitter.Emit("app:toast", map[string]any{"level": "error", "message": "粘贴失败: " + err.Error()})
	}
	return err
}

func (b *ClipGearBinding) SetPinned(id string, pinned bool) error {
	return b.svc.SetPinned(context.Background(), id, pinned)
}

func (b *ClipGearBinding) DeleteItem(id string) error {
	return b.svc.DeleteItem(context.Background(), id)
}

func (b *ClipGearBinding) ClearUnprotectedHistory() (int64, error) {
	return b.svc.ClearUnprotectedHistory(context.Background())
}

func (b *ClipGearBinding) ListCollections() ([]model.Collection, error) {
	return b.svc.ListCollections(context.Background())
}

func (b *ClipGearBinding) CreateCollection(name string) (*model.Collection, error) {
	return b.svc.CreateCollection(context.Background(), name)
}

func (b *ClipGearBinding) RenameCollection(id, name string) error {
	return b.svc.RenameCollection(context.Background(), id, name)
}

func (b *ClipGearBinding) DeleteCollection(id string) error {
	return b.svc.DeleteCollection(context.Background(), id)
}

func (b *ClipGearBinding) SetItemCollections(itemID string, collectionIDs []string) error {
	return b.svc.SetItemCollections(context.Background(), itemID, collectionIDs)
}

func (b *ClipGearBinding) GetConfig() config.AppConfig {
	return b.cfgMgr.Get()
}

func (b *ClipGearBinding) UpdateConfig(next config.AppConfig) (config.AppConfig, error) {
	prev := b.cfgMgr.Get()
	if b.winCtrl != nil && next.GlobalShortcut != prev.GlobalShortcut {
		if err := b.winCtrl.RebindGlobalShortcut(prev.GlobalShortcut, next.GlobalShortcut); err != nil {
			return prev, err
		}
	}
	if next.LaunchAtLogin != prev.LaunchAtLogin {
		if err := b.winInt.SetLaunchAtLogin(next.LaunchAtLogin); err != nil && b.emitter != nil {
			b.emitter.Emit("app:toast", map[string]any{"level": "warn", "message": "开机自启设置未生效: " + err.Error()})
		}
	}
	return b.cfgMgr.Update(func(c *config.AppConfig) error {
		next.DeviceID = c.DeviceID
		*c = next
		return nil
	})
}

func (b *ClipGearBinding) SetPauseCapture(paused bool) (config.AppConfig, error) {
	return b.cfgMgr.Update(func(c *config.AppConfig) error {
		c.PauseCapture = paused
		return nil
	})
}

func (b *ClipGearBinding) HidePopup() {
	if b.winCtrl != nil {
		b.winCtrl.HidePopup()
	}
}

func (b *ClipGearBinding) OpenSettingsWindow() {
	if b.winCtrl != nil {
		b.winCtrl.OpenSettings()
	}
}

func (b *ClipGearBinding) SetContextMenuOpen(open bool) {
	if b.winCtrl != nil {
		b.winCtrl.SetContextMenuOpen(open)
	}
}

func (b *ClipGearBinding) QuitApp() {
	if b.winCtrl != nil {
		b.winCtrl.Quit()
	}
}

func (b *ClipGearBinding) GetAccessibilityStatus() bool {
	return b.winInt.IsAccessibilityTrusted(false)
}

func (b *ClipGearBinding) RequestAccessibilityPermission() bool {
	if b.winInt.IsAccessibilityTrusted(true) {
		return true
	}
	_ = b.winInt.OpenAccessibilitySettings()
	return false
}

func (b *ClipGearBinding) OpenDataDirectory() error {
	return exec.Command("open", b.dataDir).Start()
}

func (b *ClipGearBinding) GetStorageStats() (*model.StorageStats, error) {
	return b.svc.GetStorageStats(context.Background())
}

func (b *ClipGearBinding) ListRecentSourceApps() ([]model.SourceAppSummary, error) {
	return b.svc.ListRecentSourceApps(context.Background())
}

func (b *ClipGearBinding) RunMaintenanceNow() error {
	return b.svc.RunMaintenanceNow(context.Background())
}

func (b *ClipGearBinding) RunBenchmark(count int) (*model.BenchmarkReport, error) {
	return b.svc.RunBenchmark(context.Background(), count)
}

func (b *ClipGearBinding) ClearBenchmarkData() (int64, error) {
	return b.svc.ClearBenchmarkData(context.Background())
}
```

Create `internal/app/desktop.go`:
```go
package app

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"clipgear/internal/blob"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

const (
	PopupWidth     = 420
	PopupHeight    = 760
	SettingsWidth  = 640
	SettingsHeight = 480
)

type DesktopApp struct {
	wailsApp *application.App
	cfgMgr   config.Manager
	winInt   platform.WindowIntegration

	tray        *application.SystemTray
	popupWin    *application.WebviewWindow
	settingsWin *application.WebviewWindow
	showItem    *application.MenuItem
	pauseItem   *application.MenuItem

	mu                sync.Mutex
	shutdownOnce      sync.Once
	shortcutConflict  string
	contextMenuOpen   atomic.Bool
	suppressBlurUntil atomic.Int64
}

func (d *DesktopApp) Emit(eventName string, payload any) {
	if d.wailsApp != nil {
		d.wailsApp.Event.Emit(eventName, payload)
	}
}

func normalizeWailsAccelerator(sc string) string {
	s := strings.TrimSpace(sc)
	s = strings.ReplaceAll(s, "Super", "CmdOrCtrl")
	return s
}

func makeFallbackTrayIconPNG() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 36, 36))
	for y := 6; y < 30; y++ {
		for x := 8; x < 28; x++ {
			onBorder := x < 11 || x >= 25 || y < 9 || y >= 27
			onLines := (y == 15 || y == 21) && x >= 13 && x <= 23
			if onBorder || onLines {
				img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 235})
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func formatShowMenuLabel(sc string) string {
	trimmed := strings.TrimSpace(sc)
	if trimmed == "" {
		return "显示 ClipGear"
	}
	return fmt.Sprintf("显示 ClipGear (%s)", trimmed)
}

func NewDesktopApp(
	frontendFS fs.FS,
	trayIcon []byte,
	dataDir string,
	cfgMgr config.Manager,
	blobs blob.Manager,
	winInt platform.WindowIntegration,
	onShutdown func(),
	buildService func(emitter history.EventEmitter) history.Service,
) *DesktopApp {
	d := &DesktopApp{
		cfgMgr: cfgMgr,
		winInt: winInt,
	}
	svc := buildService(d)
	binding := NewClipGearBinding(dataDir, cfgMgr, svc, winInt, d, d)

	baseFileServer := application.AssetFileServerFS(frontendFS)

	d.wailsApp = application.New(application.Options{
		Name:        "ClipGear",
		Description: "Cross-platform Local-first Clipboard Manager",
		Services: []application.Service{
			application.NewService(binding),
		},
		Assets: application.AssetOptions{
			Handler: baseFileServer,
			Middleware: func(next http.Handler) http.Handler {
				return NewLocalAssetMiddleware(blobs, next)
			},
		},
		KeyBindings: map[string]func(window application.Window){
			"CmdOrCtrl+Q": func(_ application.Window) {
				d.Quit()
			},
		},
		OnShutdown: func() {
			if onShutdown != nil {
				d.shutdownOnce.Do(onShutdown)
			}
		},
		Mac: application.MacOptions{
			ActivationPolicy: application.ActivationPolicyAccessory,
		},
	})

	d.setupWindows()
	d.setupTray(trayIcon)
	d.setupConfigSync()
	d.setupInitialShortcut()
	return d
}

func (d *DesktopApp) setupWindows() {
	d.popupWin = d.wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:           "popup",
		Title:          "ClipGear",
		Width:          PopupWidth,
		Height:         PopupHeight,
		Frameless:      true,
		AlwaysOnTop:    true,
		Hidden:         true,
		DisableResize:  true,
		URL:            "/?view=popup",
		BackgroundType: application.BackgroundTypeTranslucent,
		Mac: application.MacWindow{
			WindowClass: application.MacWindowClassPanel,
			PanelPreferences: application.MacPanelPreferences{
				FloatingPanel: true,
				NonActivating: true,
			},
			WindowLevel: application.MacWindowLevelPopUpMenu,
			CollectionBehavior: application.MacWindowCollectionBehaviorCanJoinAllSpaces |
				application.MacWindowCollectionBehaviorFullScreenAuxiliary |
				application.MacWindowCollectionBehaviorTransient,
		},
	})

	d.popupWin.OnWindowEvent(events.Common.WindowLostFocus, func(_ *application.WindowEvent) {
		if time.Now().UnixMilli() < d.suppressBlurUntil.Load() {
			return
		}
		d.contextMenuOpen.Store(false)
		d.popupWin.Hide()
	})

	d.settingsWin = d.wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:   "settings",
		Title:  "ClipGear 偏好设置",
		Width:  SettingsWidth,
		Height: SettingsHeight,
		Hidden: true,
		URL:    "/?view=settings",
	})
	d.settingsWin.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		d.settingsWin.Hide()
		e.Cancel()
	})
}

func (d *DesktopApp) setupTray(iconBytes []byte) {
	if len(iconBytes) == 0 {
		iconBytes = makeFallbackTrayIconPNG()
	}
	tray := d.wailsApp.SystemTray.New()
	d.tray = tray
	tray.SetTemplateIcon(iconBytes)
	tray.SetTooltip("ClipGear")

	cfg := d.cfgMgr.Get()
	menu := d.wailsApp.NewMenu()
	d.showItem = menu.Add(formatShowMenuLabel(cfg.GlobalShortcut))
	d.showItem.OnClick(func(_ *application.Context) {
		d.ShowPopup()
	})
	d.pauseItem = menu.AddCheckbox("暂停剪贴板记录", cfg.PauseCapture)
	d.pauseItem.OnClick(func(ctx *application.Context) {
		checked := ctx.ClickedMenuItem().Checked()
		_, _ = d.cfgMgr.Update(func(c *config.AppConfig) error {
			c.PauseCapture = checked
			return nil
		})
	})
	menu.AddSeparator()
	menu.Add("偏好设置...").OnClick(func(_ *application.Context) {
		d.OpenSettings()
	})
	menu.AddSeparator()
	menu.Add("退出 ClipGear").OnClick(func(_ *application.Context) {
		d.Quit()
	})

	tray.SetMenu(menu)
	tray.OnClick(func() {
		if ctrlChecker, ok := d.winInt.(interface{ IsControlPressed() bool }); ok && ctrlChecker.IsControlPressed() {
			d.HidePopup()
			tray.OpenMenu()
			return
		}
		d.TogglePopup()
	})
	tray.OnRightClick(func() {
		d.HidePopup()
		tray.OpenMenu()
	})
}

func (d *DesktopApp) setupConfigSync() {
	d.cfgMgr.Subscribe(func(_, newCfg config.AppConfig) {
		if d.showItem != nil {
			d.showItem.SetLabel(formatShowMenuLabel(newCfg.GlobalShortcut))
		}
		if d.pauseItem != nil {
			d.pauseItem.SetChecked(newCfg.PauseCapture)
		}
		d.Emit("config:changed", newCfg)
	})
}

func (d *DesktopApp) setupInitialShortcut() {
	d.wailsApp.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(_ *application.ApplicationEvent) {
		sc := d.cfgMgr.Get().GlobalShortcut
		if sc == "" {
			return
		}
		if err := d.RebindGlobalShortcut("", sc); err != nil {
			d.mu.Lock()
			d.shortcutConflict = err.Error()
			d.mu.Unlock()
			d.Emit("shortcut:conflict", map[string]any{
				"shortcut": sc,
				"message":  err.Error(),
			})
		}
	})
}

func (d *DesktopApp) RebindGlobalShortcut(oldSc, newSc string) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if oldSc != "" {
		_ = d.wailsApp.GlobalShortcut.Unregister(normalizeWailsAccelerator(oldSc))
	}
	if strings.TrimSpace(newSc) == "" {
		d.shortcutConflict = ""
		return nil
	}
	acc := normalizeWailsAccelerator(newSc)
	if err := d.wailsApp.GlobalShortcut.Register(acc, func() {
		d.TogglePopup()
	}); err != nil {
		if oldSc != "" {
			_ = d.wailsApp.GlobalShortcut.Register(normalizeWailsAccelerator(oldSc), func() {
				d.TogglePopup()
			})
		}
		return fmt.Errorf("全局快捷键 %s 已被占用或无效: %w", newSc, err)
	}
	d.shortcutConflict = ""
	return nil
}

func (d *DesktopApp) TogglePopup() {
	if d.popupWin.IsVisible() {
		d.HidePopup()
		return
	}
	d.ShowPopup()
}

func (d *DesktopApp) ShowPopup() {
	d.contextMenuOpen.Store(false)
	_ = d.winInt.CapturePreviousApp(model.AppBundleID)
	cfg := d.cfgMgr.Get()
	positioned := false
	if cfg.PopupPosition == "tray" && d.tray != nil {
		if err := d.tray.PositionWindow(d.popupWin, 8); err == nil {
			positioned = true
		}
	}
	if !positioned {
		if x, y, err := d.winInt.ComputePopupOrigin(platform.PopupPosition(cfg.PopupPosition), PopupWidth, PopupHeight); err == nil {
			d.popupWin.SetPosition(x, y)
		}
	}
	if nw := d.popupWin.NativeWindow(); nw != nil {
		_ = d.winInt.ConfigureFloatingPanel(uintptr(nw))
	}
	d.suppressBlurUntil.Store(time.Now().Add(180 * time.Millisecond).UnixMilli())
	d.popupWin.Show()
	d.popupWin.Focus()
	d.Emit("popup:shown", map[string]any{
		"accessibilityTrusted": d.winInt.IsAccessibilityTrusted(false),
	})
}

func (d *DesktopApp) HidePopup() {
	d.contextMenuOpen.Store(false)
	if d.popupWin != nil {
		d.popupWin.Hide()
	}
}

func (d *DesktopApp) OpenSettings() {
	d.suppressBlurUntil.Store(time.Now().Add(300 * time.Millisecond).UnixMilli())
	d.HidePopup()
	d.settingsWin.Center()
	d.settingsWin.Show()
	d.settingsWin.Focus()

	d.mu.Lock()
	conflictMsg := d.shortcutConflict
	d.mu.Unlock()
	if conflictMsg != "" {
		go func() {
			time.Sleep(150 * time.Millisecond)
			d.Emit("shortcut:conflict", map[string]any{"message": conflictMsg})
		}()
	}
}

func (d *DesktopApp) SetContextMenuOpen(open bool) {
	d.contextMenuOpen.Store(open)
}

func (d *DesktopApp) Quit() {
	if d.wailsApp != nil {
		d.wailsApp.Quit()
	}
}

func (d *DesktopApp) Run() error {
	return d.wailsApp.Run()
}
```

Create `cmd/desktop/main.go`（同时先创建 `frontend/dist/.keep` 占位文件以保证前端尚未编译前 `go build` / `go test` 正常通过）：
```go
package main

import (
	"context"
	"io"
	"io/fs"
	"log"
	"log/slog"
	"os"
	"path/filepath"

	"clipgear/internal/app"
	"clipgear/internal/blob"
	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform/darwin"
	"clipgear/internal/store"
)

func resolveFrontendFS() fs.FS {
	exe, err := os.Executable()
	if err == nil {
		bundleDist := filepath.Join(filepath.Dir(exe), "..", "Resources", "dist")
		if st, statErr := os.Stat(bundleDist); statErr == nil && st.IsDir() {
			return os.DirFS(bundleDist)
		}
	}
	return os.DirFS("frontend/dist")
}

func main() {
	paths, err := config.ResolveDataPaths()
	if err != nil {
		log.Fatalf("resolve data paths: %v", err)
	}
	logFile, logErr := os.OpenFile(filepath.Join(paths.LogsDir, "clipgear.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if logErr == nil {
		mw := io.MultiWriter(os.Stderr, logFile)
		log.SetOutput(mw)
		slog.SetDefault(slog.New(slog.NewTextHandler(mw, nil)))
	}

	cfgMgr, err := config.NewFileManager(paths.ConfigPath)
	if err != nil {
		log.Fatalf("init config manager: %v", err)
	}
	blobMgr, err := blob.NewFSManager(paths.BlobsDir, paths.ThumbsDir, paths.IconsDir)
	if err != nil {
		log.Fatalf("init blob manager: %v", err)
	}
	sqliteStore, err := store.OpenSQLiteStore(paths.DBPath)
	if err != nil {
		log.Fatalf("open sqlite store: %v", err)
	}

	darwinAdapter := darwin.NewAdapter()
	darwinAdapter.SetAccessoryPolicy()

	ctx, cancel := context.WithCancel(context.Background())
	cleanup := func() {
		cancel()
		_ = sqliteStore.Close()
		if logFile != nil {
			_ = logFile.Close()
		}
	}
	defer cleanup()

	var histSvc *history.DefaultService
	desktop := app.NewDesktopApp(
		resolveFrontendFS(),
		nil,
		paths.Root,
		cfgMgr,
		blobMgr,
		darwinAdapter,
		cleanup,
		func(emitter history.EventEmitter) history.Service {
			histSvc = history.NewService(cfgMgr, sqliteStore, blobMgr, darwinAdapter, darwinAdapter, darwinAdapter, emitter)
			return histSvc
		},
	)

	histSvc.StartBackgroundWorkers(ctx)
	coord := capture.NewCoordinator(cfgMgr, darwinAdapter, darwinAdapter, histSvc, 250)
	go func() {
		if err := coord.Run(ctx); err != nil {
			log.Printf("capture coordinator stopped: %v", err)
		}
	}()

	if err := desktop.Run(); err != nil {
		log.Fatalf("wails app exited with error: %v", err)
	}
}
```

> 补充说明：若希望生产单二进制内嵌 `frontend/dist`，可在根包 `assets.go` 中通过 `//go:embed all:frontend/dist` 导出 `FrontendDistFS` 传入 `NewDesktopApp`，同时支持 `WAILS_DEV_SERVER_URL` 开发热更新。在后续 Task 12 完成 `pnpm build` 后切换为 `//go:embed all:frontend/dist` 确保单二进制零外部目录依赖。

- [ ] **Step 4: 运行单元测试与编译检查并提交**

Run:
```bash
mkdir -p frontend/dist && touch frontend/dist/.keep
go test ./internal/app/... -v
go build ./cmd/desktop
rm -f desktop
git add go.mod go.sum internal/app/ cmd/desktop/
git commit -m "feat: 实现本地二进制资源服务、Wails 绑定门面与系统托盘装配"
```
Expected: `PASS` 且 `cmd/desktop` 编译零错误。

---

## Chunk 9: Vue 3 前端脚手架、状态编排与主悬浮窗列表组件 (`frontend/` Part 1)

### Task 10: 初始化 Vue 3 + TypeScript + Tailwind v4 + Wails Runtime 桥接与核心 Composable

**Files:**
- Create: `frontend/package.json`
- Create: `frontend/tsconfig.json`
- Create: `frontend/vite.config.ts`
- Create: `frontend/index.html`
- Create: `frontend/src/style.css`
- Create: `frontend/src/types/models.ts`
- Create: `frontend/src/api/bridge.ts`
- Create: `frontend/src/composables/useTheme.ts`
- Create: `frontend/src/composables/useClipboardPopup.ts`

- [ ] **Step 1: 创建前端项目配置文件并安装依赖**

Create `frontend/package.json`:
```json
{
  "name": "clipgear-frontend",
  "private": true,
  "version": "0.1.0",
  "type": "module",
  "scripts": {
    "dev": "vite",
    "build": "vue-tsc -b && vite build",
    "test": "vitest run"
  },
  "dependencies": {
    "@tanstack/vue-virtual": "^3.13.0",
    "@wailsio/runtime": "^3.0.0",
    "vue": "^3.5.13"
  },
  "devDependencies": {
    "@tailwindcss/vite": "^4.0.0",
    "@types/node": "^22.0.0",
    "@vitejs/plugin-vue": "^5.2.1",
    "@vue/test-utils": "^2.4.6",
    "jsdom": "^25.0.1",
    "tailwindcss": "^4.0.0",
    "typescript": "^5.7.2",
    "vite": "^6.0.5",
    "vitest": "^2.1.8",
    "vue-tsc": "^2.2.0"
  }
}
```

Create `frontend/tsconfig.json`:
```json
{
  "compilerOptions": {
    "target": "ES2022",
    "useDefineForClassFields": true,
    "module": "ESNext",
    "lib": ["ES2022", "DOM", "DOM.Iterable"],
    "skipLibCheck": true,
    "moduleResolution": "bundler",
    "allowImportingTsExtensions": true,
    "isolatedModules": true,
    "moduleDetection": "force",
    "noEmit": true,
    "jsx": "preserve",
    "strict": true,
    "types": ["vitest/globals"]
  },
  "include": ["src/**/*.ts", "src/**/*.vue"]
}
```

Create `frontend/vite.config.ts`:
```ts
import { defineConfig } from 'vitest/config'
import vue from '@vitejs/plugin-vue'
import tailwindcss from '@tailwindcss/vite'

export default defineConfig({
  plugins: [vue(), tailwindcss()],
  test: {
    environment: 'jsdom',
    globals: true,
  },
})
```

Create `frontend/index.html`:
```html
<!doctype html>
<html lang="zh-CN">
  <head>
    <meta charset="UTF-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1.0" />
    <title>ClipGear</title>
  </head>
  <body class="bg-transparent select-none overflow-hidden antialiased">
    <div id="app"></div>
    <script type="module" src="/src/main.ts"></script>
  </body>
</html>
```

Create `frontend/src/style.css`:
```css
@import "tailwindcss";

@custom-variant dark (&:where(.dark, .dark *));

::-webkit-scrollbar {
  width: 5px;
  height: 5px;
}
::-webkit-scrollbar-thumb {
  background: rgba(134, 134, 139, 0.35);
  border-radius: 9999px;
}
```

Run:
```bash
pnpm --dir frontend install
```
Expected: 依赖安装成功，生成 `frontend/pnpm-lock.yaml`。

- [ ] **Step 2: 实现类型定义 `models.ts`、Wails 调用桥接 `bridge.ts` 与核心状态编排 `useTheme.ts` / `useClipboardPopup.ts`**

Create `frontend/src/types/models.ts`:
```ts
export type PrimaryType = 'text' | 'richtext' | 'link' | 'color' | 'image' | 'file'
export type FilterTab = 'all' | 'pinned' | 'today' | 'text' | 'image' | 'link' | 'file' | 'color'
export type PasteMode = 'original' | 'plaintext'

export interface ListQuery {
  filter: FilterTab
  collectionId?: string
  keyword?: string
  cursor?: string
  limit: number
  includeTotal?: boolean
}

export interface ClipItemSummary {
  id: string
  primaryType: PrimaryType
  snippet: string
  truncated: boolean
  charCount: number
  byteSize: number
  previewMeta: string
  sourceAppId: string
  sourceAppName: string
  isPinned: boolean
  collectionIds: string[]
  copyCount: number
  lastCopiedAt: number
}

export interface ListResult {
  items: ClipItemSummary[]
  nextCursor: string
  hasMore: boolean
  totalCount: number
}

export interface FileEntryStatus {
  path: string
  name: string
  isDir: boolean
  exists: boolean
}

export interface ClipItemDetail extends ClipItemSummary {
  plainText: string
  files?: FileEntryStatus[]
  createdAt: number
}

export interface Collection {
  id: string
  name: string
  icon: string
  sortOrder: number
  itemCount: number
}

export interface AppConfig {
  globalShortcut: string
  popupPosition: 'tray' | 'cursor' | 'center'
  launchAtLogin: boolean
  moveToTopOnPaste: boolean
  theme: 'system' | 'light' | 'dark'
  pauseCapture: boolean
  retentionDays: number
  maxItems: number
  maxBlobSizeMB: number
  maxTextSizeMB: number
  ignoreConcealed: boolean
  ignoredAppBundleIDs: string[]
  deviceId: string
}

export interface StorageStats {
  totalItems: number
  pinnedItems: number
  benchmarkItems: number
  dbBytes: number
  blobsBytes: number
  thumbsBytes: number
}

export interface SourceAppSummary {
  bundleId: string
  name: string
}

export interface BenchmarkReport {
  generatedCount: number
  trigramSearchP95Ms: number
  shortSearchP95Ms: number
  firstPageP95Ms: number
}
```

Create `frontend/src/api/bridge.ts`:
```ts
import { Call, Events } from '@wailsio/runtime'
import type {
  AppConfig,
  BenchmarkReport,
  ClipItemDetail,
  Collection,
  ListQuery,
  ListResult,
  PasteMode,
  SourceAppSummary,
  StorageStats,
} from '../types/models'

const BINDING_PREFIX = 'clipgear/internal/app.ClipGearBinding.'

export interface BackendAPI {
  listItems(q: ListQuery): Promise<ListResult>
  getItemDetail(id: string): Promise<ClipItemDetail>
  updateItemText(id: string, newText: string): Promise<ClipItemDetail>
  pasteItem(id: string, mode: PasteMode): Promise<void>
  setPinned(id: string, pinned: boolean): Promise<void>
  deleteItem(id: string): Promise<void>
  clearUnprotectedHistory(): Promise<number>
  listCollections(): Promise<Collection[]>
  createCollection(name: string): Promise<Collection>
  renameCollection(id: string, name: string): Promise<void>
  deleteCollection(id: string): Promise<void>
  setItemCollections(itemId: string, collectionIds: string[]): Promise<void>
  getConfig(): Promise<AppConfig>
  updateConfig(cfg: AppConfig): Promise<AppConfig>
  setPauseCapture(paused: boolean): Promise<AppConfig>
  hidePopup(): Promise<void>
  openSettingsWindow(): Promise<void>
  setContextMenuOpen(open: boolean): Promise<void>
  quitApp(): Promise<void>
  getAccessibilityStatus(): Promise<boolean>
  requestAccessibilityPermission(): Promise<boolean>
  openDataDirectory(): Promise<void>
  getStorageStats(): Promise<StorageStats>
  listRecentSourceApps(): Promise<SourceAppSummary[]>
  runMaintenanceNow(): Promise<void>
  runBenchmark(count: number): Promise<BenchmarkReport>
  clearBenchmarkData(): Promise<number>
  onEvent(name: string, cb: (data: any) => void): () => void
}

export const defaultBackendAPI: BackendAPI = {
  listItems: (q) => Call.ByName(BINDING_PREFIX + 'ListItems', q),
  getItemDetail: (id) => Call.ByName(BINDING_PREFIX + 'GetItemDetail', id),
  updateItemText: (id, newText) => Call.ByName(BINDING_PREFIX + 'UpdateItemText', id, newText),
  pasteItem: (id, mode) => Call.ByName(BINDING_PREFIX + 'PasteItem', id, mode),
  setPinned: (id, pinned) => Call.ByName(BINDING_PREFIX + 'SetPinned', id, pinned),
  deleteItem: (id) => Call.ByName(BINDING_PREFIX + 'DeleteItem', id),
  clearUnprotectedHistory: () => Call.ByName(BINDING_PREFIX + 'ClearUnprotectedHistory'),
  listCollections: () => Call.ByName(BINDING_PREFIX + 'ListCollections'),
  createCollection: (name) => Call.ByName(BINDING_PREFIX + 'CreateCollection', name),
  renameCollection: (id, name) => Call.ByName(BINDING_PREFIX + 'RenameCollection', id, name),
  deleteCollection: (id) => Call.ByName(BINDING_PREFIX + 'DeleteCollection', id),
  setItemCollections: (itemId, collectionIds) =>
    Call.ByName(BINDING_PREFIX + 'SetItemCollections', itemId, collectionIds),
  getConfig: () => Call.ByName(BINDING_PREFIX + 'GetConfig'),
  updateConfig: (cfg) => Call.ByName(BINDING_PREFIX + 'UpdateConfig', cfg),
  setPauseCapture: (paused) => Call.ByName(BINDING_PREFIX + 'SetPauseCapture', paused),
  hidePopup: () => Call.ByName(BINDING_PREFIX + 'HidePopup'),
  openSettingsWindow: () => Call.ByName(BINDING_PREFIX + 'OpenSettingsWindow'),
  setContextMenuOpen: (open) => Call.ByName(BINDING_PREFIX + 'SetContextMenuOpen', open),
  quitApp: () => Call.ByName(BINDING_PREFIX + 'QuitApp'),
  getAccessibilityStatus: () => Call.ByName(BINDING_PREFIX + 'GetAccessibilityStatus'),
  requestAccessibilityPermission: () => Call.ByName(BINDING_PREFIX + 'RequestAccessibilityPermission'),
  openDataDirectory: () => Call.ByName(BINDING_PREFIX + 'OpenDataDirectory'),
  getStorageStats: () => Call.ByName(BINDING_PREFIX + 'GetStorageStats'),
  listRecentSourceApps: () => Call.ByName(BINDING_PREFIX + 'ListRecentSourceApps'),
  runMaintenanceNow: () => Call.ByName(BINDING_PREFIX + 'RunMaintenanceNow'),
  runBenchmark: (count) => Call.ByName(BINDING_PREFIX + 'RunBenchmark', count),
  clearBenchmarkData: () => Call.ByName(BINDING_PREFIX + 'ClearBenchmarkData'),
  onEvent: (name, cb) => Events.On(name, (ev: any) => cb(ev?.data ?? ev)),
}
```

Create `frontend/src/composables/useTheme.ts`:
```ts
import { toValue, watchEffect, type MaybeRefOrGetter } from 'vue'

export function useTheme(themePref: MaybeRefOrGetter<'system' | 'light' | 'dark'>) {
  watchEffect((onCleanup) => {
    const mode = toValue(themePref)
    const mql =
      typeof window !== 'undefined' && typeof window.matchMedia === 'function'
        ? window.matchMedia('(prefers-color-scheme: dark)')
        : null

    const apply = () => {
      const isDark = mode === 'dark' || (mode === 'system' && Boolean(mql?.matches))
      document.documentElement.classList.toggle('dark', isDark)
    }
    apply()

    if (mode === 'system' && mql?.addEventListener) {
      mql.addEventListener('change', apply)
      onCleanup(() => mql.removeEventListener('change', apply))
    }
  })
}
```

Create `frontend/src/composables/useClipboardPopup.ts`:
```ts
import { computed, ref } from 'vue'
import type { BackendAPI } from '../api/bridge'
import type {
  AppConfig,
  ClipItemDetail,
  ClipItemSummary,
  Collection,
  FilterTab,
  PasteMode,
} from '../types/models'

export const BUILTIN_TABS: { key: FilterTab; label: string }[] = [
  { key: 'all', label: '全部' },
  { key: 'pinned', label: '📌' },
  { key: 'today', label: '今天' },
  { key: 'text', label: '文本' },
  { key: 'image', label: '图片' },
  { key: 'link', label: '链接' },
  { key: 'file', label: '文件' },
  { key: 'color', label: '颜色' },
]

export function useClipboardPopup(api: BackendAPI) {
  const items = ref<ClipItemSummary[]>([])
  const collections = ref<Collection[]>([])
  const activeFilter = ref<FilterTab>('all')
  const activeCollectionId = ref<string>('')
  const keyword = ref('')
  const selectedIndex = ref(0)
  const totalCount = ref(0)
  const hasMore = ref(false)
  const nextCursor = ref('')
  const loadingMore = ref(false)

  const previewDetail = ref<ClipItemDetail | null>(null)
  const isEditingPreview = ref(false)
  const accessibilityTrusted = ref(true)
  const toastMessage = ref('')
  const config = ref<AppConfig | null>(null)

  let debounceTimer: ReturnType<typeof setTimeout> | null = null

  const selectedItem = computed(() => items.value[selectedIndex.value] ?? null)

  async function refreshFirstPage() {
    const res = await api.listItems({
      filter: activeCollectionId.value ? 'all' : activeFilter.value,
      collectionId: activeCollectionId.value || undefined,
      keyword: keyword.value,
      limit: 50,
      includeTotal: true,
    })
    items.value = res.items
    nextCursor.value = res.nextCursor
    hasMore.value = res.hasMore
    totalCount.value = res.totalCount
    if (selectedIndex.value >= items.value.length) {
      selectedIndex.value = Math.max(0, items.value.length - 1)
    }
  }

  async function loadNextPage() {
    if (!hasMore.value || !nextCursor.value || loadingMore.value) return
    loadingMore.value = true
    try {
      const res = await api.listItems({
        filter: activeCollectionId.value ? 'all' : activeFilter.value,
        collectionId: activeCollectionId.value || undefined,
        keyword: keyword.value,
        cursor: nextCursor.value,
        limit: 50,
        includeTotal: false,
      })
      items.value = [...items.value, ...res.items]
      nextCursor.value = res.nextCursor
      hasMore.value = res.hasMore
    } finally {
      loadingMore.value = false
    }
  }

  function clearDebounce() {
    if (debounceTimer) {
      clearTimeout(debounceTimer)
      debounceTimer = null
    }
  }

  function setKeywordDebounced(val: string) {
    keyword.value = val
    selectedIndex.value = 0
    clearDebounce()
    debounceTimer = setTimeout(() => {
      void refreshFirstPage()
    }, 120)
  }

  function selectBuiltinTab(tab: FilterTab) {
    clearDebounce()
    activeCollectionId.value = ''
    activeFilter.value = tab
    selectedIndex.value = 0
    void refreshFirstPage()
  }

  function selectCollection(colId: string) {
    clearDebounce()
    activeCollectionId.value = colId
    selectedIndex.value = 0
    void refreshFirstPage()
  }

  function cycleTab(delta: 1 | -1) {
    const slots: Array<{ type: 'builtin'; key: FilterTab } | { type: 'col'; id: string }> = [
      ...BUILTIN_TABS.map((t) => ({ type: 'builtin' as const, key: t.key })),
      ...collections.value.map((c) => ({ type: 'col' as const, id: c.id })),
    ]
    const curIdx = slots.findIndex((s) =>
      s.type === 'col'
        ? s.id === activeCollectionId.value
        : !activeCollectionId.value && s.key === activeFilter.value,
    )
    const nextIdx = (curIdx + delta + slots.length) % slots.length
    const target = slots[nextIdx]
    if (target.type === 'builtin') {
      selectBuiltinTab(target.key)
    } else {
      selectCollection(target.id)
    }
  }

  async function togglePreview() {
    if (previewDetail.value) {
      previewDetail.value = null
      isEditingPreview.value = false
      return
    }
    const cur = selectedItem.value
    if (!cur) return
    previewDetail.value = await api.getItemDetail(cur.id)
    isEditingPreview.value = false
  }

  async function triggerPaste(index: number, mode: PasteMode) {
    const item = items.value[index]
    if (!item) return
    previewDetail.value = null
    isEditingPreview.value = false
    await api.pasteItem(item.id, mode)
  }

  async function handleEscape(): Promise<void> {
    if (isEditingPreview.value) {
      isEditingPreview.value = false
      return
    }
    if (previewDetail.value) {
      previewDetail.value = null
      return
    }
    if (keyword.value !== '') {
      clearDebounce()
      keyword.value = ''
      selectedIndex.value = 0
      await refreshFirstPage()
      return
    }
    await api.hidePopup()
  }

  return {
    items,
    collections,
    activeFilter,
    activeCollectionId,
    keyword,
    selectedIndex,
    selectedItem,
    totalCount,
    hasMore,
    previewDetail,
    isEditingPreview,
    accessibilityTrusted,
    toastMessage,
    config,
    refreshFirstPage,
    loadNextPage,
    setKeywordDebounced,
    selectBuiltinTab,
    selectCollection,
    cycleTab,
    togglePreview,
    triggerPaste,
    handleEscape,
  }
}
```

- [ ] **Step 3: 实现主悬浮窗核心子组件（`SearchBar.vue`、`FilterTabs.vue`、`ClipCard.vue`、`VirtualClipList.vue`）**

Create `frontend/src/components/SearchBar.vue`:
```vue
<script setup lang="ts">
import { ref } from 'vue'

defineProps<{
  modelValue: string
  paused: boolean
}>()

const emit = defineEmits<{
  (e: 'update:modelValue', v: string): void
  (e: 'resume'): void
  (e: 'openSettings'): void
}>()

const inputEl = ref<HTMLInputElement | null>(null)
defineExpose({
  focus: () => inputEl.value?.focus(),
  isFocused: () => document.activeElement === inputEl.value,
})
</script>

<template>
  <div class="flex items-center gap-2 px-3 pt-2.5 pb-2 border-b border-black/8 dark:border-white/10">
    <div class="relative flex-1">
      <span class="absolute left-2.5 top-1/2 -translate-y-1/2 text-xs text-neutral-400">🔍</span>
      <input
        ref="inputEl"
        type="text"
        :value="modelValue"
        placeholder="Type to Search..."
        class="w-full pl-7 pr-6 py-1.5 text-xs rounded-lg bg-black/5 dark:bg-white/10 text-neutral-900 dark:text-neutral-100 placeholder:text-neutral-400 focus:outline-none focus:ring-1 focus:ring-blue-500"
        @input="emit('update:modelValue', ($event.target as HTMLInputElement).value)"
      />
      <button
        v-if="modelValue"
        type="button"
        class="absolute right-2 top-1/2 -translate-y-1/2 text-[11px] text-neutral-400 hover:text-neutral-600"
        @click="emit('update:modelValue', '')"
      >
        ✕
      </button>
    </div>

    <button
      v-if="paused"
      type="button"
      title="点击恢复剪贴板记录"
      class="px-2 py-1 text-[11px] font-medium rounded-md bg-amber-500/15 text-amber-600 dark:text-amber-400"
      @click="emit('resume')"
    >
      已暂停
    </button>

    <button
      type="button"
      title="偏好设置 (⌘,)"
      class="p-1.5 rounded-lg text-neutral-500 hover:bg-black/5 dark:hover:bg-white/10"
      @click="emit('openSettings')"
    >
      ⚙️
    </button>
  </div>
</template>
```

Create `frontend/src/components/FilterTabs.vue`:
```vue
<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { BUILTIN_TABS } from '../composables/useClipboardPopup'
import type { Collection, FilterTab } from '../types/models'

defineProps<{
  activeFilter: FilterTab
  activeCollectionId: string
  collections: Collection[]
}>()

const emit = defineEmits<{
  (e: 'selectBuiltin', tab: FilterTab): void
  (e: 'selectCollection', id: string): void
  (e: 'createCollection', name: string): void
  (e: 'renameCollection', payload: { id: string; name: string }): void
  (e: 'deleteCollection', id: string): void
}>()

const creating = ref(false)
const newName = ref('')
const menuCol = ref<Collection | null>(null)
const menuPos = ref({ x: 80, y: 72 })
const renamingId = ref('')
const renameDraft = ref('')

function cancelCreate() {
  creating.value = false
  newName.value = ''
}

function submitCreate() {
  if (!creating.value) return
  const trimmed = newName.value.trim()
  creating.value = false
  newName.value = ''
  if (trimmed) {
    emit('createCollection', trimmed)
  }
}

function openColMenu(col: Collection, ev: MouseEvent) {
  menuPos.value = { x: Math.min(ev.clientX, 290), y: ev.clientY + 6 }
  menuCol.value = menuCol.value?.id === col.id ? null : col
}

function closeColMenu() {
  menuCol.value = null
}

function startRename(col: Collection) {
  menuCol.value = null
  renamingId.value = col.id
  renameDraft.value = col.name
}

function cancelRename() {
  renamingId.value = ''
  renameDraft.value = ''
}

function submitRename(id: string) {
  if (renamingId.value !== id) return
  const trimmed = renameDraft.value.trim()
  renamingId.value = ''
  renameDraft.value = ''
  if (trimmed) {
    emit('renameCollection', { id, name: trimmed })
  }
}

onMounted(() => window.addEventListener('click', closeColMenu))
onUnmounted(() => window.removeEventListener('click', closeColMenu))
</script>

<template>
  <div class="relative flex items-center gap-1 px-2.5 py-1.5 overflow-x-auto border-b border-black/8 dark:border-white/10 text-xs">
    <button
      v-for="tab in BUILTIN_TABS"
      :key="tab.key"
      type="button"
      class="px-2 py-0.5 rounded-md whitespace-nowrap transition-colors"
      :class="
        !activeCollectionId && activeFilter === tab.key
          ? 'bg-blue-500/15 text-blue-600 dark:text-blue-400 font-medium'
          : 'text-neutral-600 dark:text-neutral-400 hover:bg-black/5 dark:hover:bg-white/8'
      "
      @click="emit('selectBuiltin', tab.key)"
    >
      {{ tab.label }}
    </button>

    <template v-for="col in collections" :key="col.id">
      <form v-if="renamingId === col.id" class="inline-flex" @submit.prevent="submitRename(col.id)">
        <input
          v-model="renameDraft"
          autofocus
          class="w-20 px-1.5 py-0.5 text-xs rounded border border-blue-500 bg-white dark:bg-neutral-800"
          @blur="submitRename(col.id)"
          @keydown.esc.stop.prevent="cancelRename"
        />
      </form>
      <button
        v-else
        type="button"
        class="px-2 py-0.5 rounded-md whitespace-nowrap transition-colors"
        :class="
          activeCollectionId === col.id
            ? 'bg-blue-500/15 text-blue-600 dark:text-blue-400 font-medium'
            : 'text-neutral-600 dark:text-neutral-400 hover:bg-black/5 dark:hover:bg-white/8'
        "
        @click="emit('selectCollection', col.id)"
        @contextmenu.prevent.stop="openColMenu(col, $event)"
      >
        {{ col.name }}
      </button>
    </template>

    <div
      v-if="menuCol"
      class="fixed z-50 w-28 py-1 rounded-lg shadow-lg border border-black/10 dark:border-white/15 bg-white dark:bg-neutral-800 text-xs"
      :style="{ left: `${menuPos.x}px`, top: `${menuPos.y}px` }"
      @click.stop
    >
      <button
        type="button"
        class="w-full px-3 py-1 text-left hover:bg-blue-500 hover:text-white"
        @click="startRename(menuCol)"
      >
        重命名分组
      </button>
      <button
        type="button"
        class="w-full px-3 py-1 text-left text-red-600 hover:bg-red-500 hover:text-white"
        @click="emit('deleteCollection', menuCol.id); menuCol = null"
      >
        删除分组
      </button>
    </div>

    <form v-if="creating" class="inline-flex" @submit.prevent="submitCreate">
      <input
        v-model="newName"
        autofocus
        placeholder="分组名"
        class="w-20 px-1.5 py-0.5 text-xs rounded border border-blue-500 bg-white dark:bg-neutral-800 text-neutral-900 dark:text-neutral-100 focus:outline-none"
        @blur="submitCreate"
        @keydown.esc.stop.prevent="cancelCreate"
      />
    </form>
    <button
      v-else
      type="button"
      title="新建收藏分组"
      class="px-1.5 py-0.5 rounded-md text-neutral-500 hover:bg-black/5 dark:hover:bg-white/8"
      @click="creating = true"
    >
      +
    </button>
  </div>
</template>
```

Create `frontend/src/components/ClipCard.vue`:
```vue
<script setup lang="ts">
import { computed } from 'vue'
import type { ClipItemSummary } from '../types/models'

const props = defineProps<{
  item: ClipItemSummary
  index: number
  selected: boolean
}>()

const meta = computed<Record<string, any>>(() => {
  try {
    return JSON.parse(props.item.previewMeta || '{}')
  } catch {
    return {}
  }
})

const customCardStyle = computed(() => {
  if (props.item.primaryType === 'richtext' && meta.value.bgColor) {
    return {
      backgroundColor: meta.value.bgColor,
      color: meta.value.textColor || '#F5F5F7',
    }
  }
  return undefined
})

const formattedTime = computed(() => {
  const d = new Date(props.item.lastCopiedAt)
  const now = new Date()
  const sameDay =
    d.getFullYear() === now.getFullYear() &&
    d.getMonth() === now.getMonth() &&
    d.getDate() === now.getDate()
  if (sameDay) {
    return d.toTimeString().slice(0, 5)
  }
  return `${d.getMonth() + 1}/${d.getDate()}`
})
</script>

<template>
  <div
    class="group relative flex items-center gap-2.5 px-3 py-2.5 rounded-xl border transition-all cursor-pointer"
    :class="[
      selected
        ? 'border-blue-500 ring-1 ring-blue-500/40'
        : 'border-black/6 dark:border-white/8 hover:border-black/15 dark:hover:border-white/20',
      !customCardStyle ? 'bg-white/90 dark:bg-neutral-800/90 text-neutral-800 dark:text-neutral-100' : '',
    ]"
    :style="customCardStyle"
  >
    <img
      :src="`/local-assets/icon/${encodeURIComponent(item.sourceAppId || 'default')}`"
      :alt="item.sourceAppName"
      class="w-7 h-7 rounded-md shrink-0 object-contain"
    />

    <div class="flex-1 min-w-0 pr-10">
      <div v-if="item.primaryType === 'image'" class="flex justify-center py-0.5">
        <img
          v-if="meta.thumbReady && meta.blobHash"
          :src="`/local-assets/thumb/${meta.blobHash}`"
          class="max-h-14 rounded object-contain"
          alt="clipboard image"
        />
        <span v-else class="text-xs opacity-60">图片处理中 ({{ meta.width }}×{{ meta.height }})</span>
      </div>

      <div v-else-if="item.primaryType === 'color'" class="flex items-center gap-2 text-xs font-mono">
        <span
          class="w-4 h-4 rounded-full border border-black/15 shrink-0"
          :style="{ backgroundColor: meta.rgba || meta.hex || meta.raw || item.snippet }"
        />
        <span class="truncate">{{ item.snippet }}</span>
      </div>

      <div v-else-if="item.primaryType === 'file'" class="text-xs truncate">
        <span class="mr-1">📄</span>
        <span class="font-medium">{{ meta.firstName || item.snippet }}</span>
        <span v-if="meta.count > 1" class="ml-1 opacity-65">等 {{ meta.count }} 个文件</span>
      </div>

      <p v-else class="text-xs leading-relaxed line-clamp-2 break-all whitespace-pre-wrap">
        {{ item.snippet }}
      </p>
    </div>

    <div class="absolute right-2.5 top-2 flex items-center gap-1 text-[10px] opacity-55">
      <span v-if="item.isPinned">📌</span>
      <span>{{ formattedTime }}</span>
    </div>

    <div v-if="index < 9" class="absolute right-2.5 bottom-2 text-[10px] font-medium opacity-60">
      ⌘{{ index + 1 }}
    </div>
  </div>
</template>
```

Create `frontend/src/components/VirtualClipList.vue`:
```vue
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useVirtualizer } from '@tanstack/vue-virtual'
import ClipCard from './ClipCard.vue'
import type { ClipItemSummary } from '../types/models'

const props = defineProps<{
  items: ClipItemSummary[]
  selectedIndex: number
}>()

const emit = defineEmits<{
  (e: 'select', index: number): void
  (e: 'paste', index: number): void
  (e: 'contextMenu', payload: { item: ClipItemSummary; x: number; y: number }): void
  (e: 'reachBottom'): void
}>()

const parentRef = ref<HTMLElement | null>(null)

const virtualizerOptions = computed(() => ({
  count: props.items.length,
  getScrollElement: () => parentRef.value,
  estimateSize: () => 74,
  overscan: 6,
  initialRect: { width: 420, height: 640 },
}))

const rowVirtualizer = useVirtualizer(virtualizerOptions)

watch(
  () => props.selectedIndex,
  (idx) => {
    if (idx >= 0 && idx < props.items.length) {
      rowVirtualizer.value.scrollToIndex(idx, { align: 'auto' })
    }
  },
)

function onScroll(ev: Event) {
  const el = ev.target as HTMLElement
  if (el.scrollHeight - el.scrollTop - el.clientHeight < 180) {
    emit('reachBottom')
  }
}
</script>

<template>
  <div ref="parentRef" class="flex-1 overflow-y-auto px-2.5 py-2" @scroll="onScroll">
    <div v-if="items.length === 0" class="flex items-center justify-center h-full text-xs text-neutral-400">
      暂无匹配的剪贴板记录
    </div>
    <div
      v-else
      :style="{ height: `${rowVirtualizer.getTotalSize()}px`, position: 'relative', width: '100%' }"
    >
      <template v-for="vRow in rowVirtualizer.getVirtualItems()" :key="items[vRow.index]?.id ?? vRow.index">
        <div
          v-if="items[vRow.index]"
          :data-index="vRow.index"
          :ref="(el) => el && rowVirtualizer.measureElement(el as Element)"
          :style="{
            position: 'absolute',
            top: 0,
            left: 0,
            width: '100%',
            transform: `translateY(${vRow.start}px)`,
            paddingBottom: '8px',
          }"
        >
          <ClipCard
            :item="items[vRow.index]"
            :index="vRow.index"
            :selected="vRow.index === selectedIndex"
            @click="emit('select', vRow.index)"
            @dblclick="emit('paste', vRow.index)"
            @contextmenu.prevent="
              emit('contextMenu', { item: items[vRow.index], x: $event.clientX, y: $event.clientY })
            "
          />
        </div>
      </template>
    </div>
  </div>
</template>
```

- [ ] **Step 4: 执行 TypeScript 类型校验并提交前端第一阶段代码**

Run:
```bash
pnpm --dir frontend exec vue-tsc --noEmit
git add frontend/package.json frontend/pnpm-lock.yaml frontend/tsconfig.json frontend/vite.config.ts frontend/index.html frontend/src/
git commit -m "feat: 初始化 Vue 3 前端脚手架、状态编排与虚拟列表组件"
```
Expected: 生成提交记录（完整视图在紧接的 Chunk 10 补齐并通过严格 `vue-tsc` 与 `vitest`）。

---

## Chunk 10: 快速预览编辑器、主悬浮窗全键盘交互与前端单测 (`PopupView` & Vitest)

### Task 11: 实现 `QuickPreviewModal`、`PopupView` 全键盘导航栈与 Vitest 交互单测

**Files:**
- Create: `frontend/src/components/QuickPreviewModal.vue`
- Create: `frontend/src/views/PopupView.vue`
- Test: `frontend/src/__tests__/popup.spec.ts`

- [ ] **Step 1: 编写 `frontend/src/__tests__/popup.spec.ts` 失败单测（验证 Space 空搜索触发、⌘Y 任意态触发、⌘1~9 速贴、⇧↩ 纯文本粘贴与 Esc 四级返回栈）**

Create `frontend/src/__tests__/popup.spec.ts`:
```ts
import { mount, flushPromises } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import PopupView from '../views/PopupView.vue'
import type { BackendAPI } from '../api/bridge'
import type { ClipItemSummary } from '../types/models'

function createMockAPI(seedItems: ClipItemSummary[]): BackendAPI {
  return {
    listItems: vi.fn(async () => ({
      items: seedItems,
      nextCursor: '',
      hasMore: false,
      totalCount: seedItems.length,
    })),
    getItemDetail: vi.fn(async (id: string) => {
      const found = seedItems.find((i) => i.id === id)!
      return { ...found, plainText: found.snippet + ' FULL', createdAt: found.lastCopiedAt }
    }),
    updateItemText: vi.fn(async (id: string, txt: string) => ({
      ...seedItems[0],
      id,
      snippet: txt,
      plainText: txt,
      createdAt: 1000,
    })),
    pasteItem: vi.fn(async () => {}),
    setPinned: vi.fn(async () => {}),
    deleteItem: vi.fn(async () => {}),
    clearUnprotectedHistory: vi.fn(async () => 0),
    listCollections: vi.fn(async () => []),
    createCollection: vi.fn(async (name: string) => ({
      id: 'col-1',
      name,
      icon: 'folder',
      sortOrder: 1,
      itemCount: 0,
    })),
    renameCollection: vi.fn(async () => {}),
    deleteCollection: vi.fn(async () => {}),
    setItemCollections: vi.fn(async () => {}),
    getConfig: vi.fn(async () => ({
      globalShortcut: 'Shift+Super+V',
      popupPosition: 'tray' as const,
      launchAtLogin: false,
      moveToTopOnPaste: true,
      theme: 'system' as const,
      pauseCapture: false,
      retentionDays: 0,
      maxItems: 0,
      maxBlobSizeMB: 50,
      maxTextSizeMB: 5,
      ignoreConcealed: true,
      ignoredAppBundleIDs: [],
      deviceId: 'dev-test',
    })),
    updateConfig: vi.fn(async (c) => c),
    setPauseCapture: vi.fn(async (paused) => ({
      globalShortcut: 'Shift+Super+V',
      popupPosition: 'tray' as const,
      launchAtLogin: false,
      moveToTopOnPaste: true,
      theme: 'system' as const,
      pauseCapture: paused,
      retentionDays: 0,
      maxItems: 0,
      maxBlobSizeMB: 50,
      maxTextSizeMB: 5,
      ignoreConcealed: true,
      ignoredAppBundleIDs: [],
      deviceId: 'dev-test',
    })),
    hidePopup: vi.fn(async () => {}),
    openSettingsWindow: vi.fn(async () => {}),
    setContextMenuOpen: vi.fn(async () => {}),
    quitApp: vi.fn(async () => {}),
    getAccessibilityStatus: vi.fn(async () => true),
    requestAccessibilityPermission: vi.fn(async () => true),
    openDataDirectory: vi.fn(async () => {}),
    getStorageStats: vi.fn(async () => ({
      totalItems: 2,
      pinnedItems: 0,
      benchmarkItems: 0,
      dbBytes: 1024,
      blobsBytes: 0,
      thumbsBytes: 0,
    })),
    listRecentSourceApps: vi.fn(async () => []),
    runMaintenanceNow: vi.fn(async () => {}),
    runBenchmark: vi.fn(async () => ({
      generatedCount: 0,
      trigramSearchP95Ms: 0,
      shortSearchP95Ms: 0,
      firstPageP95Ms: 0,
    })),
    clearBenchmarkData: vi.fn(async () => 0),
    onEvent: vi.fn(() => () => {}),
  }
}

const sampleItems: ClipItemSummary[] = [
  {
    id: 'item-1',
    primaryType: 'text',
    snippet: 'git@github.com:Sunshow/clipgear.git',
    truncated: false,
    charCount: 35,
    byteSize: 35,
    previewMeta: '{}',
    sourceAppId: 'com.google.antigravity',
    sourceAppName: 'Antigravity',
    isPinned: false,
    collectionIds: [],
    copyCount: 1,
    lastCopiedAt: Date.now(),
  },
  {
    id: 'item-2',
    primaryType: 'richtext',
    snippet: 'Wails v3',
    truncated: false,
    charCount: 8,
    byteSize: 24,
    previewMeta: '{"bgColor":"#1E1E20","textColor":"#F5F5F7"}',
    sourceAppId: 'com.google.Chrome',
    sourceAppName: 'Chrome',
    isPinned: true,
    collectionIds: [],
    copyCount: 2,
    lastCopiedAt: Date.now() - 1000,
  },
]

vi.stubGlobal(
  'ResizeObserver',
  class {
    observe() {}
    unobserve() {}
    disconnect() {}
  },
)

describe('PopupView keyboard interactions', () => {
  it('handles Space preview, Cmd+Y with keyword, Shift+Enter plain paste, Cmd+2 quick paste and 4-level Esc stack', async () => {
    const api = createMockAPI(sampleItems)
    const wrapper = mount(PopupView, { props: { api } })
    await flushPromises()

    // 1. 搜索框为空时按 Space 打开预览浮层
    window.dispatchEvent(new KeyboardEvent('keydown', { key: ' ' }))
    await flushPromises()
    expect(api.getItemDetail).toHaveBeenCalledWith('item-1')
    expect(wrapper.text()).toContain('git@github.com:Sunshow/clipgear.git FULL')

    // 2. 点击「编辑文本」进入编辑态 -> 按 Esc 第 1 级：仅退出编辑态，预览浮层保持打开
    const editBtn = wrapper.findAll('button').find((b) => b.text() === '编辑文本')!
    await editBtn.trigger('click')
    expect(wrapper.find('textarea').exists()).toBe(true)

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(wrapper.find('textarea').exists()).toBe(false)
    expect(wrapper.text()).toContain('git@github.com:Sunshow/clipgear.git FULL')

    // 3. 按 Esc 第 2 级：关闭预览浮层，不隐藏主窗口
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(api.hidePopup).not.toHaveBeenCalled()

    // 4. 输入搜索词后按 Space 不应误触打开预览，而按 ⌘Y 仍可打开预览
    const input = wrapper.find('input[type="text"]')
    await input.setValue('Wails')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: ' ' }))
    await flushPromises()
    expect(api.getItemDetail).toHaveBeenCalledTimes(1)

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'y', metaKey: true }))
    await flushPromises()
    expect(api.getItemDetail).toHaveBeenCalledTimes(2)

    // Esc 关闭预览 -> Esc 第 3 级清空搜索词 -> Esc 第 4 级隐藏主弹窗
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect((input.element as HTMLInputElement).value).toBe('')
    expect(api.hidePopup).not.toHaveBeenCalled()

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(api.hidePopup).toHaveBeenCalledTimes(1)

    // 5. ⇧↩ 纯文本粘贴当前第 1 项，⌘2 原格式速贴第 2 项
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', shiftKey: true }))
    await flushPromises()
    expect(api.pasteItem).toHaveBeenCalledWith('item-1', 'plaintext')

    window.dispatchEvent(new KeyboardEvent('keydown', { key: '2', metaKey: true }))
    await flushPromises()
    expect(api.pasteItem).toHaveBeenCalledWith('item-2', 'original')

    wrapper.unmount()
  })
})
```

- [ ] **Step 2: 运行 Vitest 确认失败**

Run: `pnpm --dir frontend test`
Expected: FAIL（找不到 `PopupView.vue`）。

- [ ] **Step 3: 实现 `QuickPreviewModal.vue` 与 `PopupView.vue`**

Create `frontend/src/components/QuickPreviewModal.vue`:
```vue
<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { ClipItemDetail } from '../types/models'

const props = defineProps<{
  detail: ClipItemDetail
  editing: boolean
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'startEdit'): void
  (e: 'cancelEdit'): void
  (e: 'saveEdit', newText: string): void
}>()

const draftText = ref(props.detail.plainText)
watch(
  () => props.detail,
  (d) => {
    draftText.value = d.plainText
  },
)

const meta = computed<Record<string, any>>(() => {
  try {
    return JSON.parse(props.detail.previewMeta || '{}')
  } catch {
    return {}
  }
})

const canEdit = computed(() =>
  ['text', 'richtext', 'link', 'color'].includes(props.detail.primaryType),
)
</script>

<template>
  <div class="absolute inset-0 z-30 flex flex-col bg-white/96 dark:bg-neutral-900/96 backdrop-blur-md p-3.5">
    <div class="flex items-center justify-between pb-2 border-b border-black/10 dark:border-white/10">
      <div class="text-xs font-semibold text-neutral-700 dark:text-neutral-200 truncate">
        {{ detail.sourceAppName || '剪贴板详情' }}
      </div>
      <div class="flex items-center gap-1.5">
        <button
          v-if="canEdit && !editing"
          type="button"
          class="px-2 py-0.5 text-xs rounded bg-blue-500/15 text-blue-600 dark:text-blue-400"
          @click="emit('startEdit')"
        >
          编辑文本
        </button>
        <template v-if="editing">
          <button
            type="button"
            class="px-2 py-0.5 text-xs rounded bg-neutral-200 dark:bg-neutral-700"
            @click="emit('cancelEdit')"
          >
            取消
          </button>
          <button
            type="button"
            class="px-2 py-0.5 text-xs rounded bg-blue-600 text-white"
            @click="emit('saveEdit', draftText)"
          >
            保存
          </button>
        </template>
        <button
          type="button"
          class="px-1.5 py-0.5 text-xs text-neutral-500 hover:text-neutral-800 dark:hover:text-neutral-200"
          @click="emit('close')"
        >
          ✕
        </button>
      </div>
    </div>

    <div class="flex-1 overflow-y-auto my-2.5">
      <textarea
        v-if="editing"
        v-model="draftText"
        autofocus
        class="w-full h-full p-2.5 text-xs font-mono rounded-lg border border-blue-500 bg-neutral-50 dark:bg-neutral-800 text-neutral-900 dark:text-neutral-100 focus:outline-none resize-none"
      />

      <div v-else-if="detail.primaryType === 'image'" class="flex items-center justify-center h-full">
        <img
          v-if="meta.blobHash"
          :src="`/local-assets/blob/${meta.blobHash}`"
          class="max-w-full max-h-full rounded-lg object-contain shadow"
          alt="full preview"
        />
      </div>

      <ul v-else-if="detail.primaryType === 'file' && detail.files?.length" class="space-y-1.5 text-xs">
        <li
          v-for="f in detail.files"
          :key="f.path"
          class="p-2 rounded-lg border border-black/8 dark:border-white/10 flex items-center justify-between gap-2"
        >
          <span class="truncate font-mono" :class="!f.exists ? 'line-through opacity-50' : ''">
            {{ f.path }}
          </span>
          <span
            v-if="!f.exists"
            class="shrink-0 px-1.5 py-0.5 text-[10px] rounded bg-red-500/15 text-red-600 dark:text-red-400"
          >
            文件已移除
          </span>
        </li>
      </ul>

      <pre
        v-else
        class="text-xs font-mono leading-relaxed whitespace-pre-wrap break-all select-text text-neutral-800 dark:text-neutral-100"
      >{{ detail.plainText }}</pre>
    </div>

    <div class="pt-2 border-t border-black/10 dark:border-white/10 flex justify-between text-[11px] text-neutral-400">
      <span>
        <template v-if="detail.primaryType === 'image'">
          {{ meta.width }} × {{ meta.height }} px
        </template>
        <template v-else>{{ detail.charCount }} 字符</template>
        · {{ (detail.byteSize / 1024).toFixed(1) }} KB
      </span>
      <span>复制 {{ detail.copyCount }} 次</span>
    </div>
  </div>
</template>
```

Create `frontend/src/views/PopupView.vue`:
```vue
<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { defaultBackendAPI, type BackendAPI } from '../api/bridge'
import { useClipboardPopup } from '../composables/useClipboardPopup'
import { useTheme } from '../composables/useTheme'
import SearchBar from '../components/SearchBar.vue'
import FilterTabs from '../components/FilterTabs.vue'
import VirtualClipList from '../components/VirtualClipList.vue'
import QuickPreviewModal from '../components/QuickPreviewModal.vue'
import type { ClipItemSummary } from '../types/models'

const props = withDefaults(defineProps<{ api?: BackendAPI }>(), {
  api: () => defaultBackendAPI,
})

const state = useClipboardPopup(props.api)
const searchBarRef = ref<InstanceType<typeof SearchBar> | null>(null)
const contextMenu = ref<{ item: ClipItemSummary; x: number; y: number } | null>(null)

const themeMode = computed(() => state.config.value?.theme ?? 'system')
useTheme(themeMode)

const statusCountLabel = computed(() => {
  if (state.totalCount.value === -1 && state.hasMore.value) {
    return `${state.items.value.length}+ 条匹配记录`
  }
  const n = state.totalCount.value >= 0 ? state.totalCount.value : state.items.value.length
  return `${n.toLocaleString()} 条记录`
})

function closeContextMenu() {
  if (contextMenu.value) {
    contextMenu.value = null
    void props.api.setContextMenuOpen(false)
  }
}

function openContextMenu(payload: { item: ClipItemSummary; x: number; y: number }) {
  contextMenu.value = payload
  void props.api.setContextMenuOpen(true)
}

async function toggleItemInCollection(item: ClipItemSummary, colId: string) {
  const exists = item.collectionIds.includes(colId)
  const next = exists
    ? item.collectionIds.filter((id) => id !== colId)
    : [...item.collectionIds, colId]
  await props.api.setItemCollections(item.id, next)
  await state.refreshFirstPage()
  closeContextMenu()
}

async function onCreateCollection(name: string) {
  await props.api.createCollection(name)
  state.collections.value = await props.api.listCollections()
}

async function onRenameCollection(payload: { id: string; name: string }) {
  await props.api.renameCollection(payload.id, payload.name)
  state.collections.value = await props.api.listCollections()
}

async function onDeleteCollection(id: string) {
  await props.api.deleteCollection(id)
  if (state.activeCollectionId.value === id) {
    state.activeCollectionId.value = ''
  }
  state.collections.value = await props.api.listCollections()
  await state.refreshFirstPage()
}

async function onSaveEdit(newText: string) {
  if (!state.previewDetail.value) return
  state.previewDetail.value = await props.api.updateItemText(state.previewDetail.value.id, newText)
  state.isEditingPreview.value = false
  await state.refreshFirstPage()
}

function onGlobalKeyDown(e: KeyboardEvent) {
  if (contextMenu.value && e.key === 'Escape') {
    e.preventDefault()
    closeContextMenu()
    return
  }

  if (e.key === 'Escape') {
    e.preventDefault()
    void state.handleEscape()
    return
  }

  if (e.metaKey && e.key.toLowerCase() === 'q') {
    e.preventDefault()
    void props.api.quitApp()
    return
  }

  if (e.metaKey && e.key === ',') {
    e.preventDefault()
    void props.api.openSettingsWindow()
    return
  }

  if (state.isEditingPreview.value) {
    return
  }

  // 当焦点位于非搜索框的输入控件（例如分组新建/重命名输入框）时，放行原生键盘输入与回车提交
  if (
    (e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement) &&
    !searchBarRef.value?.isFocused()
  ) {
    return
  }

  if (e.metaKey && e.key.toLowerCase() === 'y') {
    e.preventDefault()
    void state.togglePreview()
    return
  }

  if (e.key === ' ' && state.keyword.value === '') {
    e.preventDefault()
    void state.togglePreview()
    return
  }

  if (state.previewDetail.value) {
    if (e.key === 'Enter') {
      e.preventDefault()
      void state.triggerPaste(state.selectedIndex.value, e.shiftKey ? 'plaintext' : 'original')
    }
    return
  }

  if (e.metaKey && e.key >= '1' && e.key <= '9') {
    e.preventDefault()
    void state.triggerPaste(Number(e.key) - 1, 'original')
    return
  }

  if (e.key === 'ArrowDown') {
    e.preventDefault()
    if (state.selectedIndex.value < state.items.value.length - 1) {
      state.selectedIndex.value++
    }
    return
  }

  if (e.key === 'ArrowUp') {
    e.preventDefault()
    if (state.selectedIndex.value > 0) {
      state.selectedIndex.value--
    }
    return
  }

  if (e.key === 'Tab') {
    e.preventDefault()
    state.cycleTab(e.shiftKey ? -1 : 1)
    return
  }

  if (e.key === 'Enter') {
    e.preventDefault()
    void state.triggerPaste(state.selectedIndex.value, e.shiftKey ? 'plaintext' : 'original')
    return
  }

  if (e.metaKey && e.key.toLowerCase() === 'p' && state.selectedItem.value) {
    e.preventDefault()
    void props.api
      .setPinned(state.selectedItem.value.id, !state.selectedItem.value.isPinned)
      .then(() => state.refreshFirstPage())
    return
  }

  if (e.metaKey && e.key === 'Backspace' && state.selectedItem.value) {
    e.preventDefault()
    void props.api.deleteItem(state.selectedItem.value.id).then(() => state.refreshFirstPage())
    return
  }

  if (e.metaKey && e.key.toLowerCase() === 'f') {
    e.preventDefault()
    searchBarRef.value?.focus()
    return
  }

  if (
    !e.metaKey &&
    !e.ctrlKey &&
    !e.altKey &&
    e.key.length === 1 &&
    e.key !== ' ' &&
    !searchBarRef.value?.isFocused()
  ) {
    searchBarRef.value?.focus()
  }
}

const unsubs: Array<() => void> = []

onMounted(async () => {
  window.addEventListener('keydown', onGlobalKeyDown)
  window.addEventListener('click', closeContextMenu)

  state.config.value = await props.api.getConfig()
  state.accessibilityTrusted.value = await props.api.getAccessibilityStatus()
  state.collections.value = await props.api.listCollections()
  await state.refreshFirstPage()

  unsubs.push(
    props.api.onEvent('clip:changed', async () => {
      state.collections.value = await props.api.listCollections()
      await state.refreshFirstPage()
    }),
    props.api.onEvent('popup:shown', (data: any) => {
      closeContextMenu()
      state.selectedIndex.value = 0
      if (typeof data?.accessibilityTrusted === 'boolean') {
        state.accessibilityTrusted.value = data.accessibilityTrusted
      }
    }),
    props.api.onEvent('config:changed', (cfg: any) => {
      state.config.value = cfg
    }),
    props.api.onEvent('app:toast', (t: any) => {
      state.toastMessage.value = t?.message || ''
      setTimeout(() => {
        state.toastMessage.value = ''
      }, 3500)
    }),
  )
})

onUnmounted(() => {
  window.removeEventListener('keydown', onGlobalKeyDown)
  window.removeEventListener('click', closeContextMenu)
  unsubs.forEach((fn) => fn())
})
</script>

<template>
  <div class="relative w-screen h-screen flex flex-col rounded-2xl overflow-hidden bg-neutral-100/92 dark:bg-neutral-900/92 backdrop-blur-xl text-neutral-900 dark:text-neutral-100 border border-black/10 dark:border-white/12">
    <SearchBar
      ref="searchBarRef"
      :model-value="state.keyword.value"
      :paused="Boolean(state.config.value?.pauseCapture)"
      @update:model-value="state.setKeywordDebounced"
      @resume="props.api.setPauseCapture(false)"
      @open-settings="props.api.openSettingsWindow()"
    />

    <FilterTabs
      :active-filter="state.activeFilter.value"
      :active-collection-id="state.activeCollectionId.value"
      :collections="state.collections.value"
      @select-builtin="state.selectBuiltinTab"
      @select-collection="state.selectCollection"
      @create-collection="onCreateCollection"
      @rename-collection="onRenameCollection"
      @delete-collection="onDeleteCollection"
    />

    <VirtualClipList
      :items="state.items.value"
      :selected-index="state.selectedIndex.value"
      @select="(i) => (state.selectedIndex.value = i)"
      @paste="(i) => state.triggerPaste(i, 'original')"
      @context-menu="openContextMenu"
      @reach-bottom="state.loadNextPage"
    />

    <div
      v-if="state.toastMessage.value"
      class="mx-3 mb-1.5 px-2.5 py-1 text-[11px] rounded-lg bg-red-500/90 text-white"
    >
      {{ state.toastMessage.value }}
    </div>

    <div class="px-3 py-1.5 border-t border-black/8 dark:border-white/10 flex items-center justify-between text-[11px] text-neutral-500">
      <span>{{ statusCountLabel }}</span>
      <button
        v-if="!state.accessibilityTrusted.value"
        type="button"
        class="text-blue-600 dark:text-blue-400 hover:underline"
        @click="props.api.requestAccessibilityPermission()"
      >
        开启自动粘贴权限
      </button>
    </div>

    <!-- 右键操作菜单 -->
    <div
      v-if="contextMenu"
      class="fixed z-40 w-44 py-1 rounded-xl shadow-xl border border-black/10 dark:border-white/15 bg-white dark:bg-neutral-800 text-xs"
      :style="{ left: `${Math.min(contextMenu.x, 240)}px`, top: `${Math.min(contextMenu.y, 520)}px` }"
      @click.stop
    >
      <button
        type="button"
        class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
        @click="props.api.pasteItem(contextMenu.item.id, 'original'); closeContextMenu()"
      >
        原格式粘贴 (↩)
      </button>
      <button
        type="button"
        class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
        @click="props.api.pasteItem(contextMenu.item.id, 'plaintext'); closeContextMenu()"
      >
        纯文本粘贴 (⇧↩)
      </button>
      <button
        type="button"
        class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
        @click="props.api.getItemDetail(contextMenu.item.id).then((d) => { state.previewDetail.value = d }); closeContextMenu()"
      >
        预览 / 编辑 (Space)
      </button>
      <button
        type="button"
        class="w-full px-3 py-1.5 text-left hover:bg-blue-500 hover:text-white"
        @click="props.api.setPinned(contextMenu.item.id, !contextMenu.item.isPinned).then(() => state.refreshFirstPage()); closeContextMenu()"
      >
        {{ contextMenu.item.isPinned ? '取消置顶' : '置顶固定 📌' }}
      </button>
      <div v-if="state.collections.value.length" class="border-t border-black/8 dark:border-white/10 my-1 pt-1">
        <div class="px-3 py-0.5 text-[10px] text-neutral-400">收藏分组</div>
        <button
          v-for="col in state.collections.value"
          :key="col.id"
          type="button"
          class="w-full px-3 py-1 text-left flex justify-between hover:bg-blue-500 hover:text-white"
          @click="toggleItemInCollection(contextMenu.item, col.id)"
        >
          <span class="truncate">{{ col.name }}</span>
          <span v-if="contextMenu.item.collectionIds.includes(col.id)">✓</span>
        </button>
      </div>
      <div class="border-t border-black/8 dark:border-white/10 my-1" />
      <button
        type="button"
        class="w-full px-3 py-1.5 text-left text-red-600 hover:bg-red-500 hover:text-white"
        @click="props.api.deleteItem(contextMenu.item.id).then(() => state.refreshFirstPage()); closeContextMenu()"
      >
        删除记录 (⌘⌫)
      </button>
    </div>

    <QuickPreviewModal
      v-if="state.previewDetail.value"
      :detail="state.previewDetail.value"
      :editing="state.isEditingPreview.value"
      @close="state.previewDetail.value = null; state.isEditingPreview.value = false"
      @start-edit="state.isEditingPreview.value = true"
      @cancel-edit="state.isEditingPreview.value = false"
      @save-edit="onSaveEdit"
    />
  </div>
</template>
```

- [ ] **Step 4: 运行 Vitest 单测确认全部通过并提交**

Run:
```bash
pnpm --dir frontend test
git add frontend/src/
git commit -m "feat: 实现主悬浮窗全键盘导航、快速预览编辑浮层与交互单测"
```
Expected: `PASS`（所有键盘交互断言通过）。

---

## Chunk 11: 独立偏好设置窗口、前端入口挂载与单二进制内嵌验收 (`SettingsView` & Build)

### Task 12: 实现 `SettingsView` 四标签页、`App.vue` / `main.ts` 路由分发与 `embed.FS` 全链路打包验证

**Files:**
- Create: `frontend/src/views/SettingsView.vue`
- Create: `frontend/src/App.vue`
- Create: `frontend/src/main.ts`
- Create: `assets_embed.go`
- Modify: `cmd/desktop/main.go`

- [ ] **Step 1: 实现 `SettingsView.vue`、`App.vue` 与 `main.ts`**

Create `frontend/src/views/SettingsView.vue`:
```vue
<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { defaultBackendAPI, type BackendAPI } from '../api/bridge'
import { useTheme } from '../composables/useTheme'
import type {
  AppConfig,
  BenchmarkReport,
  SourceAppSummary,
  StorageStats,
} from '../types/models'

const props = withDefaults(defineProps<{ api?: BackendAPI }>(), {
  api: () => defaultBackendAPI,
})

const activeTab = ref<'general' | 'storage' | 'privacy' | 'about'>('general')
const cfg = ref<AppConfig | null>(null)
const stats = ref<StorageStats | null>(null)
const recentApps = ref<SourceAppSummary[]>([])
const axTrusted = ref(true)
const shortcutError = ref('')
const recordingShortcut = ref(false)
const customBundleInput = ref('')
const benchRunning = ref(false)
const benchReport = ref<BenchmarkReport | null>(null)
const actionNotice = ref('')

const themeMode = computed(() => cfg.value?.theme ?? 'system')
useTheme(themeMode)

function formatMB(bytes: number) {
  return (bytes / (1024 * 1024)).toFixed(2) + ' MB'
}

async function loadAll() {
  cfg.value = await props.api.getConfig()
  axTrusted.value = await props.api.getAccessibilityStatus()
  stats.value = await props.api.getStorageStats()
  recentApps.value = await props.api.listRecentSourceApps()
}

async function saveConfig() {
  if (!cfg.value) return
  shortcutError.value = ''
  try {
    cfg.value = await props.api.updateConfig({ ...cfg.value })
    actionNotice.value = '已保存设置'
    setTimeout(() => (actionNotice.value = ''), 2000)
  } catch (err: any) {
    shortcutError.value = err?.message || String(err)
    cfg.value = await props.api.getConfig()
  }
}

function extractMainKey(e: KeyboardEvent): string {
  if (e.code.startsWith('Key') && e.code.length === 4) {
    return e.code.slice(3).toUpperCase()
  }
  if (e.code.startsWith('Digit') && e.code.length === 6) {
    return e.code.slice(5)
  }
  return e.key.length === 1 ? e.key.toUpperCase() : e.key
}

function onRecordKey(e: KeyboardEvent) {
  if (!recordingShortcut.value) {
    if (e.metaKey && e.key.toLowerCase() === 'q') {
      e.preventDefault()
      void props.api.quitApp()
    }
    return
  }
  if (!cfg.value) return
  e.preventDefault()
  if (e.key === 'Escape') {
    recordingShortcut.value = false
    return
  }
  if (['Meta', 'Shift', 'Alt', 'Control'].includes(e.key)) return
  const parts: string[] = []
  if (e.ctrlKey) parts.push('Ctrl')
  if (e.altKey) parts.push('Alt')
  if (e.shiftKey) parts.push('Shift')
  if (e.metaKey) parts.push('Super')
  if (parts.length === 0) return
  parts.push(extractMainKey(e))
  cfg.value.globalShortcut = parts.join('+')
  recordingShortcut.value = false
  void saveConfig()
}

async function addIgnoredApp(bundleId: string) {
  const bid = bundleId.trim()
  if (!bid || !cfg.value) return
  if (!cfg.value.ignoredAppBundleIDs.includes(bid)) {
    cfg.value.ignoredAppBundleIDs = [...cfg.value.ignoredAppBundleIDs, bid]
    await saveConfig()
  }
  customBundleInput.value = ''
}

async function removeIgnoredApp(bundleId: string) {
  if (!cfg.value) return
  cfg.value.ignoredAppBundleIDs = cfg.value.ignoredAppBundleIDs.filter((x) => x !== bundleId)
  await saveConfig()
}

async function triggerBenchmark(count: number) {
  benchRunning.value = true
  try {
    benchReport.value = await props.api.runBenchmark(count)
    stats.value = await props.api.getStorageStats()
  } finally {
    benchRunning.value = false
  }
}

async function triggerClearBenchmark() {
  benchRunning.value = true
  try {
    const removed = await props.api.clearBenchmarkData()
    actionNotice.value = `已清除 ${removed.toLocaleString()} 条压测记录`
    benchReport.value = null
    stats.value = await props.api.getStorageStats()
  } finally {
    benchRunning.value = false
  }
}

const unsubs: Array<() => void> = []

onMounted(async () => {
  window.addEventListener('keydown', onRecordKey)
  await loadAll()
  unsubs.push(
    props.api.onEvent('config:changed', (next: AppConfig) => {
      cfg.value = next
    }),
    props.api.onEvent('shortcut:conflict', (payload: any) => {
      shortcutError.value = payload?.message || '全局快捷键冲突'
    }),
  )
})

onUnmounted(() => {
  window.removeEventListener('keydown', onRecordKey)
  unsubs.forEach((fn) => fn())
})
</script>

<template>
  <div class="w-screen h-screen flex bg-neutral-50 dark:bg-neutral-900 text-neutral-900 dark:text-neutral-100 text-xs select-none">
    <!-- 左侧栏 + 常驻退出按钮 -->
    <aside class="w-40 p-3 flex flex-col justify-between border-r border-black/8 dark:border-white/10 bg-neutral-100/80 dark:bg-neutral-800/60">
      <nav class="space-y-1">
        <button
          v-for="t in [
            { id: 'general', label: '通用与快捷键' },
            { id: 'storage', label: '存储与清理' },
            { id: 'privacy', label: '隐私与过滤' },
            { id: 'about', label: '关于与压测' },
          ]"
          :key="t.id"
          type="button"
          class="w-full px-3 py-2 rounded-lg text-left transition-colors"
          :class="
            activeTab === t.id
              ? 'bg-blue-600 text-white font-medium'
              : 'hover:bg-black/5 dark:hover:bg-white/10'
          "
          @click="activeTab = t.id as any"
        >
          {{ t.label }}
        </button>
      </nav>

      <button
        type="button"
        class="w-full px-3 py-1.5 rounded-lg text-left text-red-600 dark:text-red-400 hover:bg-red-500/10"
        @click="props.api.quitApp()"
      >
        退出 ClipGear
      </button>
    </aside>

    <!-- 右侧内容面板 -->
    <main v-if="cfg" class="flex-1 p-5 overflow-y-auto space-y-4">
      <div v-if="actionNotice" class="px-3 py-1.5 rounded-lg bg-emerald-500/15 text-emerald-700 dark:text-emerald-300">
        {{ actionNotice }}
      </div>

      <!-- 1. 通用与快捷键 -->
      <section v-if="activeTab === 'general'" class="space-y-3.5">
        <div>
          <label class="block font-medium mb-1">全局唤起快捷键</label>
          <div class="flex items-center gap-2">
            <button
              type="button"
              class="px-3 py-1.5 rounded-lg border font-mono"
              :class="
                recordingShortcut
                  ? 'border-blue-500 bg-blue-500/10 text-blue-600'
                  : 'border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800'
              "
              @click="recordingShortcut = !recordingShortcut"
            >
              {{ recordingShortcut ? '请按下组合键...' : cfg.globalShortcut || '未设置' }}
            </button>
          </div>
          <p v-if="shortcutError" class="mt-1 text-red-600 dark:text-red-400">{{ shortcutError }}</p>
        </div>

        <div class="grid grid-cols-2 gap-3">
          <div>
            <label class="block font-medium mb-1">弹窗唤起位置</label>
            <select
              v-model="cfg.popupPosition"
              class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
              @change="saveConfig"
            >
              <option value="tray">菜单栏下方</option>
              <option value="cursor">跟随鼠标光标</option>
              <option value="center">屏幕居中</option>
            </select>
          </div>
          <div>
            <label class="block font-medium mb-1">外观主题</label>
            <select
              v-model="cfg.theme"
              class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
              @change="saveConfig"
            >
              <option value="system">跟随系统</option>
              <option value="light">浅色模式</option>
              <option value="dark">深色模式</option>
            </select>
          </div>
        </div>

        <label class="flex items-center gap-2">
          <input v-model="cfg.launchAtLogin" type="checkbox" @change="saveConfig" />
          <span>登录 macOS 时自动启动</span>
        </label>

        <label class="flex items-center gap-2">
          <input v-model="cfg.moveToTopOnPaste" type="checkbox" @change="saveConfig" />
          <span>粘贴历史记录后将其移至列表顶部</span>
        </label>

        <div class="p-3 rounded-xl border border-black/10 dark:border-white/10 flex items-center justify-between">
          <div>
            <div class="font-medium">自动粘贴（辅助功能权限）</div>
            <div class="text-neutral-500 mt-0.5">
              {{ axTrusted ? '已授权：支持自动发送 ⌘V 粘贴' : '未授权：当前仅写回剪贴板，需手动 ⌘V' }}
            </div>
          </div>
          <button
            v-if="!axTrusted"
            type="button"
            class="px-3 py-1.5 rounded-lg bg-blue-600 text-white"
            @click="props.api.requestAccessibilityPermission().then((ok) => (axTrusted = ok))"
          >
            前往系统设置授权
          </button>
        </div>
      </section>

      <!-- 2. 存储与清理 -->
      <section v-if="activeTab === 'storage'" class="space-y-3.5">
        <div class="grid grid-cols-2 gap-3">
          <div>
            <label class="block font-medium mb-1">历史保留期限</label>
            <select
              v-model.number="cfg.retentionDays"
              class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
              @change="saveConfig"
            >
              <option :value="0">永久保留</option>
              <option :value="7">7 天</option>
              <option :value="30">30 天</option>
              <option :value="90">90 天</option>
              <option :value="365">1 年</option>
            </select>
          </div>
          <div>
            <label class="block font-medium mb-1">最大未保护条数上限</label>
            <select
              v-model.number="cfg.maxItems"
              class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
              @change="saveConfig"
            >
              <option :value="0">不限制</option>
              <option :value="5000">5,000 条</option>
              <option :value="20000">20,000 条</option>
              <option :value="50000">50,000 条</option>
              <option :value="100000">100,000 条</option>
            </select>
          </div>
          <div>
            <label class="block font-medium mb-1">单文件/图片体积上限 (MB)</label>
            <input
              v-model.number="cfg.maxBlobSizeMB"
              type="number"
              min="1"
              max="500"
              class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
              @change="saveConfig"
            />
          </div>
          <div>
            <label class="block font-medium mb-1">纯文本体积上限 (MB)</label>
            <input
              v-model.number="cfg.maxTextSizeMB"
              type="number"
              min="1"
              max="50"
              class="w-full px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
              @change="saveConfig"
            />
          </div>
        </div>
        <p class="text-[11px] text-neutral-500">注：已置顶（📌）及已加入任意收藏分组的记录永远不会被自动清理。</p>

        <div v-if="stats" class="p-3 rounded-xl border border-black/10 dark:border-white/10 space-y-1">
          <div>活跃总记录：{{ stats.totalItems.toLocaleString() }} 条（置顶 {{ stats.pinnedItems }} 条）</div>
          <div>
            磁盘占用：数据库 {{ formatMB(stats.dbBytes) }} · 原图/大负载 {{ formatMB(stats.blobsBytes) }} · 缩略图
            {{ formatMB(stats.thumbsBytes) }}
          </div>
        </div>

        <div class="flex gap-2">
          <button
            type="button"
            class="px-3 py-1.5 rounded-lg bg-neutral-200 dark:bg-neutral-700"
            @click="props.api.runMaintenanceNow().then(loadAll)"
          >
            立即执行维护与孤儿文件回收
          </button>
          <button
            type="button"
            class="px-3 py-1.5 rounded-lg bg-red-600 text-white"
            @click="props.api.clearUnprotectedHistory().then(loadAll)"
          >
            清空未收藏历史
          </button>
        </div>
      </section>

      <!-- 3. 隐私与过滤 -->
      <section v-if="activeTab === 'privacy'" class="space-y-3.5">
        <label class="flex items-center gap-2">
          <input v-model="cfg.ignoreConcealed" type="checkbox" @change="saveConfig" />
          <span>自动忽略密码管理器敏感内容（Concealed / Transient 剪贴板标记）</span>
        </label>

        <div>
          <div class="font-medium mb-1">忽略的应用黑名单（Bundle ID）</div>
          <div class="flex gap-2 mb-2">
            <select
              class="flex-1 px-2 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800"
              @change="
                (ev) => {
                  const v = (ev.target as HTMLSelectElement).value
                  if (v) addIgnoredApp(v)
                  ;(ev.target as HTMLSelectElement).value = ''
                }
              "
            >
              <option value="">从最近来源应用中点选添加...</option>
              <option v-for="app in recentApps" :key="app.bundleId" :value="app.bundleId">
                {{ app.name }} ({{ app.bundleId }})
              </option>
            </select>
          </div>
          <form class="flex gap-2 mb-2" @submit.prevent="addIgnoredApp(customBundleInput)">
            <input
              v-model="customBundleInput"
              placeholder="手动输入 Bundle ID，如 com.apple.keychainaccess"
              class="flex-1 px-2.5 py-1.5 rounded-lg border border-black/15 dark:border-white/15 bg-white dark:bg-neutral-800 font-mono"
            />
            <button type="submit" class="px-3 py-1.5 rounded-lg bg-blue-600 text-white">添加</button>
          </form>

          <ul class="space-y-1">
            <li
              v-for="bid in cfg.ignoredAppBundleIDs"
              :key="bid"
              class="px-3 py-1.5 rounded-lg bg-black/5 dark:bg-white/5 flex justify-between items-center font-mono"
            >
              <span>{{ bid }}</span>
              <button type="button" class="text-red-500" @click="removeIgnoredApp(bid)">移除</button>
            </li>
          </ul>
        </div>
      </section>

      <!-- 4. 关于与压测 -->
      <section v-if="activeTab === 'about'" class="space-y-3.5">
        <div class="flex items-center justify-between p-3 rounded-xl border border-black/10 dark:border-white/10">
          <div>
            <div class="font-semibold text-sm">ClipGear v0.1.0</div>
            <div class="text-neutral-500 mt-0.5">Go + Wails v3 + Vue 3 本地优先剪贴板管理器</div>
          </div>
          <button
            type="button"
            class="px-3 py-1.5 rounded-lg bg-neutral-200 dark:bg-neutral-700"
            @click="props.api.openDataDirectory()"
          >
            打开本地数据目录
          </button>
        </div>

        <div class="p-3 rounded-xl border border-black/10 dark:border-white/10 space-y-2.5">
          <div class="font-medium">内置性能基准压测工具</div>
          <div class="flex flex-wrap gap-2">
            <button
              type="button"
              :disabled="benchRunning"
              class="px-3 py-1.5 rounded-lg bg-blue-600 text-white disabled:opacity-50"
              @click="triggerBenchmark(50000)"
            >
              {{ benchRunning ? '执行中...' : '生成 50,000 条压测数据并测速' }}
            </button>
            <button
              type="button"
              :disabled="benchRunning"
              class="px-3 py-1.5 rounded-lg bg-indigo-600 text-white disabled:opacity-50"
              @click="triggerBenchmark(100000)"
            >
              生成 100,000 条压测数据
            </button>
            <button
              type="button"
              :disabled="benchRunning"
              class="px-3 py-1.5 rounded-lg bg-neutral-200 dark:bg-neutral-700 disabled:opacity-50"
              @click="triggerClearBenchmark"
            >
              一键清除压测数据 ({{ stats?.benchmarkItems?.toLocaleString() ?? 0 }} 条)
            </button>
          </div>

          <div v-if="benchReport" class="p-2.5 rounded-lg bg-black/5 dark:bg-white/5 font-mono space-y-1">
            <div>已写入样本数: {{ benchReport.generatedCount.toLocaleString() }}</div>
            <div>FTS5 Trigram 搜索 (≥3字) P95: {{ benchReport.trigramSearchP95Ms }} ms (目标 &lt; 80 ms)</div>
            <div>短词流式搜索 (1~2字) P95: {{ benchReport.shortSearchP95Ms }} ms (目标 &lt; 150 ms)</div>
            <div>首屏游标查询 (50条) P95: {{ benchReport.firstPageP95Ms }} ms (目标 &lt; 25 ms)</div>
          </div>
        </div>
      </section>
    </main>
  </div>
</template>
```

Create `frontend/src/App.vue`:
```vue
<script setup lang="ts">
import { computed } from 'vue'
import PopupView from './views/PopupView.vue'
import SettingsView from './views/SettingsView.vue'

const viewMode = computed(() => {
  const params = new URLSearchParams(window.location.search)
  return params.get('view') === 'settings' ? 'settings' : 'popup'
})
</script>

<template>
  <SettingsView v-if="viewMode === 'settings'" />
  <PopupView v-else />
</template>
```

Create `frontend/src/main.ts`:
```ts
import { createApp } from 'vue'
import './style.css'
import App from './App.vue'

createApp(App).mount('#app')
```

- [ ] **Step 2: 构建前端生产静态包并挂载 Go `embed.FS` 实现单二进制自包含打包**

Run:
```bash
pnpm --dir frontend build
```
Expected: `frontend/dist/index.html` 及静态资源包成功生成，TypeScript 零报错。

Create `assets_embed.go`:
```go
package clipgear

import (
	"embed"
	"io/fs"
)

//go:embed all:frontend/dist
var embeddedDist embed.FS

func FrontendDistFS() (fs.FS, error) {
	return fs.Sub(embeddedDist, "frontend/dist")
}
```

Modify `cmd/desktop/main.go`（使用内嵌 `clipgear.FrontendDistFS()` 替代相对目录 `os.DirFS`）：
```go
package main

import (
	"context"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"

	"clipgear"
	"clipgear/internal/app"
	"clipgear/internal/blob"
	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform/darwin"
	"clipgear/internal/store"
)

func main() {
	frontendFS, err := clipgear.FrontendDistFS()
	if err != nil {
		log.Fatalf("load embedded frontend dist: %v", err)
	}
	paths, err := config.ResolveDataPaths()
	if err != nil {
		log.Fatalf("resolve data paths: %v", err)
	}
	logFile, logErr := os.OpenFile(filepath.Join(paths.LogsDir, "clipgear.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if logErr == nil {
		mw := io.MultiWriter(os.Stderr, logFile)
		log.SetOutput(mw)
		slog.SetDefault(slog.New(slog.NewTextHandler(mw, nil)))
	}

	cfgMgr, err := config.NewFileManager(paths.ConfigPath)
	if err != nil {
		log.Fatalf("init config manager: %v", err)
	}
	blobMgr, err := blob.NewFSManager(paths.BlobsDir, paths.ThumbsDir, paths.IconsDir)
	if err != nil {
		log.Fatalf("init blob manager: %v", err)
	}
	sqliteStore, err := store.OpenSQLiteStore(paths.DBPath)
	if err != nil {
		log.Fatalf("open sqlite store: %v", err)
	}

	darwinAdapter := darwin.NewAdapter()
	darwinAdapter.SetAccessoryPolicy()

	ctx, cancel := context.WithCancel(context.Background())
	cleanup := func() {
		cancel()
		_ = sqliteStore.Close()
		if logFile != nil {
			_ = logFile.Close()
		}
	}
	defer cleanup()

	var histSvc *history.DefaultService
	desktop := app.NewDesktopApp(
		frontendFS,
		nil,
		paths.Root,
		cfgMgr,
		blobMgr,
		darwinAdapter,
		cleanup,
		func(emitter history.EventEmitter) history.Service {
			histSvc = history.NewService(cfgMgr, sqliteStore, blobMgr, darwinAdapter, darwinAdapter, darwinAdapter, emitter)
			return histSvc
		},
	)

	histSvc.StartBackgroundWorkers(ctx)
	coord := capture.NewCoordinator(cfgMgr, darwinAdapter, darwinAdapter, histSvc, 250)
	go func() {
		if err := coord.Run(ctx); err != nil {
			log.Printf("capture coordinator stopped: %v", err)
		}
	}()

	if err := desktop.Run(); err != nil {
		log.Fatalf("wails app exited with error: %v", err)
	}
}
```

- [ ] **Step 3: 运行前后端完整测试套件与 50,000 条基准性能断言并提交**

Run:
```bash
pnpm --dir frontend test
pnpm --dir frontend build
go test ./... -v
go build -o bin/clipgear ./cmd/desktop
git add assets_embed.go cmd/desktop/main.go frontend/
git commit -m "feat: 完成偏好设置窗口、前端内嵌构建与全链路测试验收"
```
Expected:
- `pnpm --dir frontend test` 全部通过；
- `pnpm --dir frontend build` 编译通过；
- `go test ./... -v` 所有包单测与集成测试全部 `PASS`；
- 生成自包含的桌面可执行文件 `bin/clipgear`。
