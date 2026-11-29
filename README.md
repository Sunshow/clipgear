# ClipGear

跨平台、本地优先的高性能剪贴板管理工具（当前已完成 **子项目 1：桌面端核心引擎 + macOS 原生体验**），基于 **Go + Wails v3 + Vue 3 + TypeScript + Tailwind CSS v4 + TanStack Virtual + SQLite FTS5 (`trigram`)** 构建。

## 快速开始（直接运行）

项目已构建好开箱即用的 macOS 应用包：

```bash
# 方式 1：直接启动构建好的应用包（驻留菜单栏，无 Dock 图标）
open build/bin/ClipGear.app

# 方式 2：安装到 /Applications 应用程序目录后启动
make install
open /Applications/ClipGear.app
```

启动后，菜单栏右上角会出现 ClipGear 图标，按 **`⇧⌘V`**（`Shift + Command + V`）即可随时唤起剪贴板悬浮窗（支持 macOS 全屏应用空间上层无感悬浮）。

### 首次使用：开启「自动粘贴」辅助功能权限

若希望在剪贴板弹窗中按回车后**自动切回原窗口并执行 `⌘V` 粘贴**：

1. 打开 ClipGear **偏好设置**（弹窗右上角齿轮图标或按 `⌘,`）
2. 在 **通用 -> 辅助功能权限** 中点击「引导授权」（或前往 `系统设置 -> 隐私与安全性 -> 辅助功能`）
3. 勾选 **ClipGear** 即可生效（未授权时仍可正常把选中记录写回系统剪贴板，手动按 `⌘V` 粘贴）

> 注意：每次重新编译覆盖 `.app` 后，由于本地 ad-hoc 签名变更，macOS 可能需要重新在「辅助功能」中取消勾选再勾选一次 `ClipGear`。

---

## 默认快捷键速查

| 快捷键 | 功能说明 |
| --- | --- |
| `⇧⌘V` | 全局唤起 / 隐藏 ClipGear 悬浮窗（可在偏好设置录制修改） |
| `↑` / `↓` | 上下移动选中历史记录（虚拟列表自动平滑跟随） |
| `↩` (`Enter`) | **原格式粘贴**当前选中项（保留 HTML/RTF 富文本、图片、Finder 文件） |
| `⇧↩` (`Shift+Enter`) | **纯文本粘贴**当前选中项（自动剥离富文本样式） |
| `⌘1` ~ `⌘9` | 快速粘贴当前列表前 9 条记录 |
| `Space` / `⌘Y` | 打开 / 关闭快速预览与文本编辑弹窗（搜索框有词时用 `⌘Y`） |
| `Tab` / `⇧Tab` | 循环切换顶部分组标签（全部 / 📌 / 今天 / 文本 / 图片 / 链接 / 文件 / 颜色 / 自定义收藏夹） |
| `⌘F` | 聚焦顶部搜索框并全选关键词 |
| `⌘P` | 置顶 / 取消置顶当前选中记录（置顶与收藏夹记录永久豁免自动清理） |
| `⌘⌫` | 删除当前选中记录 |
| `⌘,` | 打开偏好设置窗口 |
| `Esc` | 逐级返回（关闭菜单 -> 关闭预览 -> 清空搜索 -> 隐藏悬浮窗） |
| `⌘Q` | 完全退出 ClipGear（也可右键菜单栏图标选择「退出 ClipGear」） |

---

## 核心特性

- **多格式完整保留与去重**：支持纯文本、富文本（HTML/RTF 保留前景色与背景色块预览）、图片（PNG/TIFF 统一归一化与 `240px` 异步缩略图）、Finder 多文件引用、链接与颜色色板（HEX/RGB/HSL）自动识别。
- **隐私与防循环保护**：自动跳过自身回写剪贴板事件，默认识别并忽略 1Password / Keychain 等密码管理器的 `ConcealedType` / `TransientType` 敏感内容，支持按来源 App 黑名单过滤与菜单栏一键暂停记录。
- **5~10 万级历史毫秒级检索**：SQLite WAL 读写连接池分离 + FTS5 `trigram` 索引（`>= 3` 字符走 FTS5 索引检索，`1~2` 字符走 `Limit + 1` 短词流式扫描），配合二进制 `/local-assets/*` 零 Base64 直出资源管线与虚拟滚动列表。
- **内置性能基准自检**：在「偏好设置 -> 关于与压测」中支持一键生成 `50,000` / `100,000` 条混合仿真数据测算真实 P95 延迟，并支持无损一键清除压测数据（绝不影响真实用户记录）。

---

## 本地数据存储位置

默认存储在 `~/Library/Application Support/ClipGear/`（可通过环境变量 `CLIPGEAR_DATA_DIR` 覆盖）：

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

## 开发与构建命令

```bash
make test       # 运行前端 Vitest 单测 + 前端构建 + Go 全量测试（含 50,000 条基准验收）
make test-race  # 在 -race 并发竞争检测下运行全量 Go 测试
make build      # 构建前端静态产物并编译二进制到 bin/clipgear
make app        # 打包并签名 macOS 应用包到 build/bin/ClipGear.app
make install    # 安装 ClipGear.app 到 /Applications
```
