# ClipGear

跨平台、本地优先的高性能剪贴板管理工具（当前已完成 **子项目 1：桌面端核心引擎 + macOS 原生体验**），基于 **Go + Wails v3 + Vue 3 + TypeScript + Tailwind CSS v4 + TanStack Virtual + SQLite FTS5 (`trigram`)** 构建。

---

## 安装与使用

### 方式一：下载安装包（推荐）

前往 [GitHub Releases](https://github.com/Sunshow/clipgear/releases) 下载对应芯片架构的安装镜像：

- **Apple Silicon（M1 / M2 / M3 / M4）**：`ClipGear_<version>_darwin_arm64.dmg`
- **Intel Mac**：`ClipGear_<version>_darwin_x64.dmg`

双击打开 `.dmg`，将 **ClipGear.app** 拖入 **Applications** 目录即可。

> **macOS Gatekeeper 提示**：当前安装包采用 Ad-hoc 本地签名（暂未配置 Apple Developer ID 公证）。首次打开若提示「已损坏」或「无法验证开发者」，在终端执行一次以下命令移除隔离属性即可正常启动：
>
> ```bash
> xattr -cr /Applications/ClipGear.app
> ```

### 方式二：从源码编译安装

详见下方[本地开发与源码构建](#本地开发与源码构建)章节，克隆仓库后一键构建安装：

```bash
git clone https://github.com/Sunshow/clipgear.git
cd clipgear
make install
open /Applications/ClipGear.app
```

### 首次运行：开启「自动粘贴」辅助功能权限

启动后，菜单栏右上角会出现 ClipGear 图标（无 Dock 图标），按 **`⇧⌘V`** 即可随时唤起剪贴板悬浮窗。

若希望在剪贴板弹窗中选定记录后**自动切回原窗口并执行 `⌘V` 粘贴**：

1. 打开 ClipGear **偏好设置**（弹窗右上角齿轮图标或按 `⌘,`）
2. 在 **通用 -> 辅助功能权限** 中点击「引导授权」（或前往 `系统设置 -> 隐私与安全性 -> 辅助功能`）
3. 勾选 **ClipGear** 即可生效（未授权时仍会将选中内容写回系统剪贴板，手动按 `⌘V` 粘贴）

> 若通过源码本地重新编译覆盖安装了 `ClipGear.app`，由于每次本地 Ad-hoc 签名哈希会变化，macOS 可能需要先在「辅助功能」列表中移除或取消勾选旧条目，再重新勾选一次。

---

## 默认快捷键速查

| 快捷键 | 功能说明 |
| --- | --- |
| `⇧⌘V` | 全局唤起 / 隐藏 ClipGear 悬浮窗（可在偏好设置录制修改） |
| `↑` / `↓` | 上下移动选中历史记录（虚拟列表自动平滑跟随） |
| `↩` (`Enter`) | **原格式粘贴**当前选中项（保留 HTML/RTF 富文本、图片、Finder 文件） |
| `⇧↩` (`Shift+Enter`) | **纯文本粘贴**当前选中项（自动剥离富文本样式） |
| `⌘1` ~ `⌘9` | 快速粘贴当前列表前 9 条记录 |
| `Space` / `⌘Y` | 打开 / 关闭快速预览与文本编辑弹窗（搜索框有输入词时用 `⌘Y`） |
| `Tab` / `⇧Tab` | 循环切换顶部分组标签（全部 / 📌 / 今天 / 文本 / 图片 / 链接 / 文件 / 颜色 / 自定义收藏夹） |
| `⌘F` | 聚焦顶部搜索框并全选关键词 |
| `⌘P` | 置顶 / 取消置顶当前选中记录（置顶与收藏夹记录永久豁免自动清理） |
| `⌘⌫` | 删除当前选中记录 |
| `⌘,` | 打开偏好设置窗口 |
| `Esc` | 逐级返回（关闭右键菜单 -> 关闭预览浮层 -> 清空搜索词 -> 隐藏悬浮窗） |
| `⌘Q` | 完全退出 ClipGear（也可右键菜单栏图标选择「退出 ClipGear」） |

---

## 核心特性

- **多格式完整保留与去重**：支持纯文本、富文本（HTML/RTF 保留前景色与背景色块预览）、图片（PNG/TIFF 统一归一化与 `240px` 异步缩略图）、Finder 多文件引用、链接与颜色色板（HEX/RGB/HSL）自动识别。
- **隐私与防循环保护**：自动跳过自身回写剪贴板事件，默认识别并忽略 1Password / Keychain / Bitwarden 等密码管理器的 `ConcealedType` / `TransientType` 敏感内容，支持按来源 App 黑名单过滤与菜单栏一键暂停记录。
- **5~10 万级历史毫秒级检索**：SQLite WAL 读写连接池分离 + FTS5 `trigram` 索引（`>= 3` 字符走 FTS5 索引检索，`1~2` 字符走 `Limit + 1` 短词流式扫描），配合二进制 `/local-assets/*` 零 Base64 直出资源管线与虚拟滚动列表。
- **内置性能基准自检**：在「偏好设置 -> 关于与压测」中支持一键生成 `50,000` / `100,000` 条混合仿真数据测算真实 P95 延迟，并支持无损一键清除压测数据（不影响真实用户记录）。

---

## 本地开发与源码构建

### 1. 环境前置要求

- **操作系统**：macOS 13.0+（Ventura 及以上）
- **CGo 编译工具链**：Xcode Command Line Tools（`xcode-select --install`，用于编译 `internal/platform/darwin` 原生 Objective-C 桥接层与 Wails WebKit 宿主）
- **Go**：`1.26+`
- **Node.js & pnpm**：Node.js `22+`、`pnpm` `9+` / `10+`（前端工程位于 `frontend/` 子目录）

### 2. 常用 Make 命令

`Makefile` 已内置前端依赖自动检测，首次克隆仓库后直接运行任意构建或测试目标，均会自动执行 `pnpm --dir frontend install --frozen-lockfile` 安装前端依赖：

```bash
make deps       # 显式安装前端 node_modules 并下载 Go 模块依赖
make build      # 构建前端静态产物并编译二进制到 bin/clipgear
make app        # 打包并签名 macOS 应用包到 build/bin/ClipGear.app
make run        # 构建并直接启动 build/bin/ClipGear.app
make install    # 构建并安装 ClipGear.app 到 /Applications
make dmg        # 打包当前机器架构的 DMG 安装镜像
make dmg-all    # 同时交叉构建 arm64 + x64 两个版本的 DMG 与 checksums.txt
make test       # 运行前端 Vitest 单测 + 前端构建 + Go 全量测试（含 50,000 条基准验收）
make test-race  # 在 -race 并发竞争检测下运行全量 Go 测试
make clean      # 清理 bin/、build/bin/ 与 frontend/dist/ 构建产物
```

### 3. 前后端独立调试命令

前端项目位于 `frontend/` 目录（根目录无 `package.json`）：

```bash
# 单独安装前端依赖 / 运行前端测试 / 启动 Vite 开发服务
pnpm --dir frontend install
pnpm --dir frontend test
pnpm --dir frontend dev

# 单独运行 Go 测试（注意：assets_embed.go 通过 go:embed 嵌入 frontend/dist，
# 首次克隆若未执行过 make build / make frontend，请先执行一次 pnpm --dir frontend build）
go test -v ./internal/... ./pkg/...
```

---

## 本地数据存储位置

默认存储在 `~/Library/Application Support/ClipGear/`（开发调试时可通过环境变量 `CLIPGEAR_DATA_DIR=/tmp/clipgear-dev` 指定隔离目录）：

```text
~/Library/Application Support/ClipGear/
├── clipgear.db       # SQLite 主库（WAL 模式 + FTS5 trigram 索引）
├── config.json       # 本地偏好设置
├── blobs/            # SHA-256 去重的大对象与归一化 PNG 原图
├── thumbs/           # 异步生成的 240px 缩略图缓存
├── icons/            # 复制来源应用图标 PNG 缓存
└── logs/clipgear.log # 运行日志
```

---

## GitHub Release 自动发版

仓库已配置 [.github/workflows/release.yml](.github/workflows/release.yml)，推送 `v*` 标签即可自动运行前后端测试门禁、交叉编译 `arm64` 与 `x64` 两个 `.dmg` 镜像并发布 GitHub Release：

```bash
git tag v0.1.0
git push origin v0.1.0
```
