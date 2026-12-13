# ClipGear

跨平台、本地优先的高性能剪贴板管理工具（完整支持 **macOS + Windows + Linux（深度原生适配 Omarchy / Arch Linux + Hyprland Wayland，同时兼容常规 Wayland / X11 桌面）三平台原生桌面端** 与 **多用户零知识端到端加密同步服务**），基于 **Go + Wails v3 + Vue 3 + TypeScript + Tailwind CSS v4 + TanStack Virtual + SQLite FTS5 (`trigram`)** 构建。

---

## 安装与使用

### 方式一：下载安装包（推荐）

前往 [GitHub Releases](https://github.com/Sunshow/clipgear/releases) 下载对应平台与芯片架构的安装包：

- **macOS**：
  - **Apple Silicon**：`ClipGear_<version>_darwin_arm64.dmg`
  - **Intel Mac**：`ClipGear_<version>_darwin_x64.dmg`
  - 双击打开 `.dmg`，将 **ClipGear.app** 拖入 **Applications** 目录即可。
- **Windows 10 / 11**：
  - **安装版（推荐，支持开始菜单快捷方式与平滑覆盖升级）**：`ClipGear_<version>_windows_x64_setup.exe` / `ClipGear_<version>_windows_arm64_setup.exe`
  - **免安装便携版**：`ClipGear_<version>_windows_x64.zip` / `ClipGear_<version>_windows_arm64.zip`（Windows 10 1809+ 与 Windows 11 已内置 Edge WebView2 运行时，解压后直接运行 `ClipGear.exe` 即可）
- **Linux（Omarchy / Arch Linux / Ubuntu 24.04+ / Fedora）**：
  - **发行归档包**：`ClipGear_<version>_linux_x64.tar.gz` / `ClipGear_<version>_linux_arm64.tar.gz`
  - 解压后执行 `./install.sh` 默认安装至用户目录 `~/.local/bin/clipgear`（免 `sudo`，支持应用内一键原地自动更新，并自动注册应用启动器 `.desktop` 与图标）。

> **macOS 签名与升级说明**：自 `v0.1.0` 起，macOS 官方安装包已完成 **Apple Developer ID 正式签名与公证（Notarized）**，双击可直接启动，无需任何终端豁免命令。若你曾安装过早期 `v0.0.1`（Ad-hoc 签名版），覆盖升级后只需在 ClipGear 内点击一次「开启自动粘贴权限 / 前往系统设置授权」，客户端会自动清理旧版失效记录并引导重新勾选，后续版本升级将永久保留权限。

### 方式二：从源码编译安装

详见下方[本地开发与源码构建](#本地开发与源码构建)章节：

```bash
# macOS 一键编译并安装到 /Applications
git clone https://github.com/Sunshow/clipgear.git
cd clipgear
make install
open /Applications/ClipGear.app
```

```powershell
# Windows (PowerShell) 一键编译打包（纯 Go 实现，无需安装 CGo / MinGW / C++ 工具链）
git clone https://github.com/Sunshow/clipgear.git
cd clipgear
.\build\windows\build.ps1 -Target package
```

```bash
# Omarchy / Arch Linux 一键编译安装（推荐装入 ~/.local/bin，支持应用内自动升级）
sudo pacman -S --needed gtk4 webkitgtk-6.0 wl-clipboard grim go nodejs pnpm
git clone https://github.com/Sunshow/clipgear.git
cd clipgear
make install
clipgear &

# 或者使用仓库内置的 Arch PKGBUILD 打包安装到系统目录 /usr/bin/clipgear：
cd build/linux && makepkg -si
```

### 首次运行说明

- **macOS**：启动后菜单栏右上角会出现 ClipGear 图标（无 Dock 图标），按 **`⇧⌘V`** 随时唤起剪贴板悬浮窗。若希望选定记录后**自动切回原窗口并执行 `⌘V` 粘贴**：
  1. 打开 ClipGear **偏好设置**（弹窗右上角齿轮图标或按 `⌘,`）
  2. 在 **通用 -> 辅助功能权限** 中点击「引导授权」（或前往 `系统设置 -> 隐私与安全性 -> 辅助功能`）
  3. 勾选 **ClipGear** 即可生效（未授权时仍会将选中内容写回系统剪贴板，手动按 `⌘V` 粘贴）
  > 若通过源码本地重新编译覆盖安装了 `ClipGear.app`，由于每次本地 Ad-hoc 签名哈希会变化，macOS 可能需要先在「辅助功能」列表中移除或取消勾选旧条目，再重新勾选一次。
- **Windows**：启动后驻留右下角系统托盘（隐藏任务栏图标），按 **`Alt+Shift+V`** 即可全局唤起悬浮窗（默认避开系统原生 `Win+V`），无需额外系统授权即可在选定记录后自动切回原焦点窗口执行 `Ctrl+V` 粘贴。
- **Linux（Omarchy / Hyprland Wayland）**：
  - 启动后通过 D-Bus `StatusNotifierItem` 驻留 Waybar / Quickshell 系统托盘，并通过纯 Go 原生 Wayland Data Control 协议（`ext-data-control-v1` / `wlr-data-control-unstable-v1`）零轮询事件驱动监听多格式剪贴板。
  - **零配置全局热键**：在 Hyprland 下默认自动通过 IPC 动态注册 **`Alt+Shift+V`**（唤起剪贴板）与 **`Alt+Shift+K`**（唤起快捷短语），在「偏好设置 -> 快捷键 / 窗口管理」修改热键会实时同步到 Hyprland。
  - **终端与 GUI 智能粘贴**：选定记录后自动识别目标窗口类型——对 Alacritty / Ghostty / Kitty / Foot / WezTerm 等终端窗口自动发送 `Ctrl+Shift+V`，对浏览器和常规 GUI 应用发送 `Ctrl+V`。
  - **可选声明式 Hyprland 配置（Omarchy 风格）**：ClipGear 同时内置完整单实例 Unix Socket IPC 子命令，你也可以在 `~/.config/hypr/bindings.conf` 与 `~/.config/hypr/autostart.conf` 中按 Omarchy 习惯声明式绑定：
    ```ini
    # ~/.config/hypr/autostart.conf（或在 ClipGear 偏好设置中直接勾选「开机自动启动」，兼容 UWSM XDG Autostart）
    exec-once = uwsm app -- clipgear

    # ~/.config/hypr/bindings.conf（可选，也可直接在 ClipGear 设置界面录制快捷键）
    bindd = ALT SHIFT, V, Clipboard History, exec, clipgear toggle
    bindd = ALT SHIFT, K, Quick Phrases, exec, clipgear phrases
    # 其他可用 CLI IPC 子命令：clipgear scratchpad | screenshot | color-picker | keep-awake | settings | win-action <action> | quit
    ```

---

## 默认快捷键速查

| macOS 默认快捷键 | Windows / Linux 默认快捷键 | 功能说明 |
| --- | --- | --- |
| `⇧⌘V` | `Alt+Shift+V` | 全局唤起 / 隐藏 ClipGear 悬浮窗（可在「偏好设置 -> 快捷键」自定义，Linux 支持 `Super` 组合键） |
| `⇧⌘K` | `Alt+Shift+K` | 全局唤起 / 隐藏 **快捷短语** 悬浮窗（`1~0` 粘贴并自动回车，兼容未松开 `⌘`/`⇧` 连按；`Option`/`Alt` + `1~0` 仅粘贴；`Tab` / `[` `]` / `⌃1~9` 切组） |
| `↑` / `↓` | `↑` / `↓` | 上下移动选中历史记录（虚拟列表自动平滑跟随） |
| `↩` (`Enter`) | `Enter` | **原格式粘贴**当前选中项（保留 HTML/RTF 富文本、图片、Finder / Explorer / Linux 文件管理器文件） |
| `⌘↩` / `⇧↩` | `Ctrl+Enter` / `Shift+Enter` | **纯文本粘贴**当前选中项，自动剥离富文本样式（主组合键支持自定义） |
| `⇧⌘[` / `⇧⌘]` | `Ctrl+Shift+[` / `Ctrl+Shift+]` | **左右切换顶部标签**与自定义收藏夹（支持自定义，同时兼容 `Tab` / `Shift+Tab`） |
| `⌘1` ~ `⌘9` | `Ctrl+1` ~ `Ctrl+9` | 快速粘贴当前列表前 9 条记录 |
| `Space` / `⌘Y` | `Space` / `Ctrl+Y` | 打开 / 关闭快速预览与文本编辑弹窗（搜索框有输入词时用 `⌘Y` / `Ctrl+Y`） |
| `⌘O` | `Ctrl+O` | **直接打开**当前选中的网页链接或文件（多文件条目自动在文件夹中定位） |
| `⌘S` | `Ctrl+S` | 将当前选中的图片或文件**另存为...** |
| `⌘F` | `Ctrl+F` | 聚焦顶部搜索框并全选关键词 |
| `⌘P` | `Ctrl+P` | 置顶 / 取消置顶当前选中记录（置顶与收藏夹记录永久豁免自动清理） |
| `⌘⌫` | `Ctrl+Backspace` | 删除当前选中记录 |
| `⌘,` | `Ctrl+,` | 打开偏好设置窗口 |
| `Esc` | `Esc` | 逐级返回（关闭右键菜单 -> 关闭预览浮层 -> 清空搜索词 -> 隐藏悬浮窗） |
| `⌘Q` | `Ctrl+Q` | 完全退出 ClipGear（也可右键托盘/菜单栏图标选择「退出 ClipGear」） |

---

## 核心特性

- **多格式完整保留、跨平台互通与去重**：支持纯文本、富文本（macOS Pasteboard、Windows `CF_HTML` / `Rich Text Format` 与 Linux Wayland/X11 多 MIME `text/html` / `text/rtf` 自动互转，保留前景色与背景色块预览）、图片（PNG / TIFF / `CF_DIB` / `CF_DIBV5` 统一归一化与 `240px` 异步缩略图）、Finder / Explorer / Linux 文件管理器多文件引用（`CF_HDROP` / `text/uri-list` + `x-special/gnome-copied-files`）、链接与颜色色板（HEX/RGB/HSL）自动识别。
- **隐私与防循环保护**：自动跳过自身回写剪贴板事件，默认识别并忽略 1Password / Keychain / Bitwarden / KeePassXC / Pass 等密码管理器的敏感剪贴板标记（macOS `ConcealedType` / `TransientType`、Windows `ExcludeClipboardContentFromMonitorProcessing` 与 Linux `x-kde-passwordManagerHint=secret`），支持按来源 App 黑名单过滤与托盘一键暂停记录。
- **5~10 万级历史毫秒级检索**：SQLite WAL 读写连接池分离 + FTS5 `trigram` 索引（`>= 3` 字符走 FTS5 索引检索，`1~2` 字符走 `Limit + 1` 短词流式扫描），配合二进制 `/local-assets/*` 零 Base64 直出资源管线与虚拟滚动列表。
- **零知识端到端加密跨平台同步（可选自托管）**：账号登录密码与端到端同步主密码完全分离；同步主密码仅在客户端内存经 `Argon2id` 派生密钥信封，剪贴板记录、收藏夹、快捷短语、随手记便签、应用偏好设置（跨平台通用项与按 macOS / Windows / Linux 三端独立隔离的快捷键/输入法项）、图片与复制文件均在本地使用 `XChaCha20-Poly1305` 加密且对象 ID 经 `HMAC-SHA256` 盲化后再上传，支持 **macOS <-> Windows <-> Linux 跨平台实时接力剪贴板**。
- **快捷短语**可用 `⇧⌘K`（Windows 上为 `Alt+Shift+K`）唤起。按 `1~9`、`0` 发送对应槽位并回车，按住 `Option` / `Alt` 则仅输入。常用单行短语直接输入到原应用，系统剪贴板可继续粘贴原内容。多行、含制表符或较长的短语使用临时粘贴，macOS 将临时内容限制在本机，随后在剪贴板仍属于本次发送时还原。接收设备会过滤与已有短语相符的剪贴板回写，包括换行格式变化。支持用 `Tab`、`[` / `]`、方向键或 `Ctrl+1~9` 切换分组，也可从剪贴板历史右键「存入快捷短语」。
- **多页随手记草稿板（Scratchpad）**：可通过悬浮窗顶部按钮、托盘菜单或可选全局快捷键随时唤起独立悬浮草稿窗；支持多便签页新建/排序/删除、自动防抖保存、图钉置顶不自动收起、一键复制（不重复污染剪贴板流水账）、从剪贴板历史右键「追加到随手记」，并自动纳入零知识端到端加密跨平台实时同步。
- **跨设备文件复制同步、直开定位与一键另存为**：支持单文件与多文件列表端到端加密同步（可配置上传开关、上传总大小上限与接收端自动预下载上限，自动跳过文件夹并脱敏本机私有路径、过滤远程桌面虚拟占位文件）；预下载文件支持直接 `⌘V` / `Ctrl+V` 原生粘贴，链接与文件条目支持 `⌘O` / `Ctrl+O`（及右键 / 预览窗单文件按钮）直接在浏览器或默认应用中打开、在 Finder / 资源管理器中定位显示，图片与文件均支持一键「另存为...」（`⌘S` / `Ctrl+S`）。
- **按需启用的应急截图与屏幕取色器**：默认均关闭且不申请任何屏幕录制权限、不预设默认快捷键（零冲突不抢键）；在「偏好设置 -> 通用」按需开启后，截图支持框选、无遮挡独立窗体图层（macOS `ScreenCaptureKit` / Windows `PrintWindow` / Linux Hyprland `grim` + HiDPI 物理像素窗口边缘吸附）与全屏 8 锚点微调，**屏幕取色器**提供 `11×11` 像素放大镜、`↑↓←→` `1px` 微调与 `HEX` / `RGB` / `HSL` 格式一键切换，点击即写入剪贴板并自动归入「颜色」历史分类。
- **按需启用的阻止休眠快捷开关**：默认关闭且无需任何额外系统权限；在「偏好设置 -> 通用」开启后，可在悬浮窗顶部（截图按钮旁）、托盘右键菜单及可选自定义全局快捷键一键切换防休眠状态（macOS `IOKit` 电源断言 / Windows `PowerCreateRequest` / Linux D-Bus `org.freedesktop.ScreenSaver` + `systemd-logind` 抑制锁，自动联动阻止 `hypridle` 息屏锁屏），支持切换「同时阻止息屏与系统休眠」或「仅阻止系统休眠」，退出应用自动释放。
- **按需启用的 SizeUp 窗口管理**：默认关闭且不抢占任何系统热键；在「偏好设置 -> 窗口管理」开启后，支持一键载入 SizeUp 经典预设或单独录制组合键，提供**一键最小化所有窗口 / 再次按下精准恢复**（Hyprland 下自动暂存至 `special:clipgear_min` 并原位恢复工作区）、**最大化当前窗口（非系统全屏）**、**可调宽高比例居中（默认 70%×70%）**、**左/右/上/下半屏与四角 1/4 分屏**及**多显示器空间顺序跨屏等比流转**，并可通过托盘右键「窗口管理」子菜单随时调用。
- **可选唤醒强制切换输入法**：默认关闭；开启后支持指定本机已启用的任意输入法（如 macOS `ABC`、Windows 中/英文模式或 Linux `Fcitx5` / `IBus` / Hyprland XKB 键盘布局），每次唤起剪贴板悬浮窗时自动切换，提升快捷键操作与首字母检索效率。
- **内置性能基准自检**：在「偏好设置 -> 关于与更新」中支持一键生成 `50,000` / `100,000` 条混合仿真数据测算真实 P95 延迟，并支持无损一键清除压测数据（不影响真实用户记录）。
- **版本更新检测与一键自动升级**：支持启动后及后台定期检测 GitHub Releases 最新正式版本（可在设置中开关），下载安装包时自动执行 `checksums.txt` SHA-256 完整性校验；macOS 自动完成 DMG 挂载、代码签名验证与 `.app` 原地替换重启，Windows 自动识别 NSIS 安装版静默覆盖升级与便携版 `.exe` 原地热替换重启，Linux 用户目录安装版（如 `~/.local/bin/clipgear`）支持 `.tar.gz` ELF 校验与原子原地替换重启（系统目录 `/usr/bin` 安装时自动提示使用 `pacman` / 包管理器升级）。

---

## 自托管端到端加密同步服务部署（可选）

ClipGear 默认作为纯本地离线工具运行，零云端依赖。若需要在多台设备（macOS / Windows）间同步剪贴板与收藏分组，可一键部署仓库内置的轻量同步服务端 `clipgear-server`。

### 1. 零知识端到端加密（Zero-Knowledge E2EE）安全说明

- **双密码职责隔离**：
  - **账号登录密码（Login Password）**：仅用于向自托管服务端证明账号身份、换取设备级会话令牌（`AccessToken` + 轮换 `RefreshToken`）。
  - **端到端同步主密码（Sync Passphrase）**：**永远只在客户端本地内存中参与计算，绝不发送给服务端**。客户端通过 `Argon2id` 派生密钥包裹随机生成的 256-bit `VaultKey`，解锁后的 `VaultKey` 安全保存在系统凭据存储（macOS Keychain / Windows 凭据管理器 Credential Manager）中。
- **全量密文与盲化存储**：文本、富文本、链接、颜色、收藏夹结构经 `XChaCha20-Poly1305`（长文本自动 Gzip 压缩）加密存入 PostgreSQL；缩略图与原图/大对象经独立 `HKDF-SHA256` 子密钥加密并以 `HMAC-SHA256` 盲化 `blob_id` 存储（**默认直接存入服务端本地磁盘挂载目录，无需额外部署 S3**；也可通过环境变量一键切换至 RustFS / MinIO / AWS S3 / Cloudflare R2），服务端管理员无法窥探任何明文内容。
- **免重传改密与保险库恢复**：修改同步主密码仅重新包裹 `VaultKey` 信封（毫秒级完成，无需重传历史对象）；若遗忘同步主密码，可在客户端执行二次确认的「重置云端保险库」，清空云端旧密文后将本机存活记录以新密钥重新加密上云。

### 2. 使用 Docker Compose 一键部署（仅需 PostgreSQL + Server，S3 可选）

仓库在 [deploy/docker-compose.yml](deploy/docker-compose.yml) 与 [Dockerfile](Dockerfile) 中提供了极简编排清单（默认仅需 `PostgreSQL 17` + `clipgear-server` 两个容器，加密大对象持久化在本地卷 `/app/data/blobs`，反向代理只需暴露一个域名）：

```bash
# 生产部署请务必覆盖默认敏感环境变量（JWT_SECRET 需不少于 32 字节）
export POSTGRES_PASSWORD="replace_with_strong_db_password"
export JWT_SECRET="$(openssl rand -hex 32)"
# 注册模式：invite_code（默认，需邀请码） | open（开放注册） | closed（仅管理员建号）
export REGISTRATION_MODE="invite_code"

# （可选）若希望将加密图片/大对象存入外部 S3 / RustFS / R2，额外设置 S3_* 变量即可自动切换：
# export S3_ENDPOINT="https://rustfs.your-domain.com"
# export S3_PUBLIC_ENDPOINT="https://rustfs.your-domain.com"
# export S3_BUCKET="clipgear"
# export S3_ACCESS_KEY="your_access_key"
# export S3_SECRET_KEY="your_secret_key"

docker compose -f deploy/docker-compose.yml up -d --build
```

> **反向代理配置提示**：若在 `clipgear-server`（默认监听 `:8090`）前挂载 Nginx / Caddy / Cloudflare Tunnel，请确保对 `/api/v1/sync/ws` 开启 WebSocket `Upgrade` 与 `Connection` 头透传，以便多端毫秒级实时同步唤醒。

### 3. 邀请码与用户运维管理（`admin` CLI）

服务端二进制内置 `admin` 运维子命令（仅需读取 `DATABASE_URL` 连接数据库），可直接通过 `docker compose exec` 或宿主机 `bin/clipgear-server` 执行：

```bash
# 1. 生成注册邀请码（例如最多允许 5 人使用、7 天有效）及查看邀请码列表
docker compose -f deploy/docker-compose.yml exec clipgear-server \
  clipgear-server admin invite create --max-uses 5 --expires-hours 168

docker compose -f deploy/docker-compose.yml exec clipgear-server \
  clipgear-server admin invite list

# 2. 查看所有注册用户及已用/总配额
docker compose -f deploy/docker-compose.yml exec clipgear-server \
  clipgear-server admin user list

# 3. 管理员直接创建用户（在 REGISTRATION_MODE=closed 模式下同样可用）
docker compose -f deploy/docker-compose.yml exec clipgear-server \
  clipgear-server admin user create --username alice --password "change_me_login_pw" --quota-mb 2048

# 4. 动态调整单用户云端存储配额（MB）或禁用/重新启用账号（禁用后在线设备毫秒级吊销下线）
docker compose -f deploy/docker-compose.yml exec clipgear-server \
  clipgear-server admin user set-quota --username alice --quota-mb 4096

docker compose -f deploy/docker-compose.yml exec clipgear-server \
  clipgear-server admin user disable --username alice

docker compose -f deploy/docker-compose.yml exec clipgear-server \
  clipgear-server admin user disable --username alice --enable
```

### 4. 桌面客户端接入同步

1. 点击 ClipGear 悬浮窗底部状态栏的云同步徽标（或打开 `偏好设置 -> 云同步`）。
2. 输入自托管服务端地址（如 `https://sync.your-domain.com`），选择注册或登录账号。
3. 首次使用设置独立的**端到端同步主密码**初始化加密保险库；在其他设备登录同一账号后输入该同步主密码即可解锁并自动增量同步。

---

## 本地开发与源码构建

### 1. 环境前置要求

- **Go**：`1.26+`
- **Node.js & pnpm**：Node.js `22+`、`pnpm` `9+` / `10+`（前端工程位于 `frontend/` 子目录）
- **macOS 原生构建要求**：macOS 13.0+（Ventura 及以上）+ Xcode Command Line Tools（`xcode-select --install`）
- **Windows 原生 / 交叉构建要求**：Windows 10 (1809+) / Windows 11（内置 Edge WebView2）。Windows 适配层采用纯 Go（`CGO_ENABLED=0`）调用 Win32 系统 API，**既可在 Windows 本机免 C++ 编译器直接构建，也可在 macOS / Linux 上直接交叉编译出完整 `.exe` 包**；可选安装 [NSIS 3.x](https://nsis.sourceforge.io/)（`makensis`）以额外生成 `_setup.exe` 安装向导。
- **Linux（Omarchy / Arch / Ubuntu 24.04+）构建要求**：需 CGo 编译工具链与 **GTK4 + WebKitGTK 6.0** 开发头文件：
  - **Omarchy / Arch Linux**：`sudo pacman -S --needed base-devel pkgconf gtk4 webkitgtk-6.0 wl-clipboard grim`（可选：`libsecret`、`fcitx5`）
  - **Ubuntu 24.04+ / Debian 13+**：`sudo apt install build-essential pkg-config libgtk-4-dev libwebkitgtk-6.0-dev wl-clipboard grim`（旧版发行版可通过 `make build BUILD_TAGS=gtk3` 回退使用 `libgtk-3-dev libwebkit2gtk-4.1-dev`）

### 2. 常用构建命令

`Makefile`（macOS / Linux / Git Bash）与 `build/windows/build.ps1`（Windows PowerShell）均已内置前端依赖自动检测：

```bash
# macOS / Linux / Git Bash 常用 Make 目标
make deps         # 显式安装前端 node_modules 并下载 Go 模块依赖
make build        # 构建前端静态产物并编译当前平台桌面端二进制到 bin/clipgear
make build-server # 纯静态编译（CGO_ENABLED=0）自托管同步服务端到 bin/clipgear-server
make app          # 打包并签名 macOS 应用包到 build/bin/ClipGear.app（仅 macOS）
make run          # 构建并直接启动应用（macOS 启动 ClipGear.app，Linux 启动 bin/clipgear）
make install      # macOS 安装到 /Applications/ClipGear.app；Linux 默认安装到 ~/.local（支持 PREFIX=/usr/local）
make uninstall    # 在 Linux 下卸载已安装的二进制、.desktop 与图标
make dmg          # 打包当前机器架构的 macOS DMG 安装镜像
make dmg-all      # 同时交叉构建 macOS arm64 + x64 两个版本的 DMG
make windows      # 打包当前架构的 Windows 便携版 ZIP（安装了 makensis 时同时生成 _setup.exe）
make windows-all  # 同时交叉构建 Windows x64 + arm64 软件包与 checksums.txt
make linux        # 在 Linux 本机打包当前架构的 .tar.gz 发行归档（内含二进制、图标、.desktop 与 install.sh）
make test         # 运行前端 Vitest 单测 + 前端构建 + Go 全量测试（含 50,000 条基准验收）
make test-race    # 在 -race 并发竞争检测下运行全量 Go 测试
make clean        # 清理 bin/、build/bin/ 与 frontend/dist/ 构建产物
```

```powershell
# Windows 原生 PowerShell 构建与测试命令
.\build\windows\build.ps1 -Target test         # 运行前端 Vitest 单测 + Go Windows 原生全量测试
.\build\windows\build.ps1 -Target build        # 编译 bin\ClipGear.exe（自动嵌入图标与 DPI Manifest）
.\build\windows\build.ps1 -Target package      # 打包当前架构 ZIP（及 NSIS _setup.exe）到 build\bin\
.\build\windows\build.ps1 -Target package-all  # 同时打包 Windows x64 + arm64 全部发行产物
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

默认数据根目录（开发调试时可通过环境变量 `CLIPGEAR_DATA_DIR` 指定隔离目录）：

- **macOS**：`~/Library/Application Support/ClipGear/`
- **Windows**：`%APPDATA%\ClipGear\`（即 `C:\Users\<用户名>\AppData\Roaming\ClipGear\`；WebView2 运行时缓存位于 `%LOCALAPPDATA%\ClipGear\WebView2\`）
- **Linux**：`$XDG_CONFIG_HOME/ClipGear/`（默认 `~/.config/ClipGear/`；若系统未运行 D-Bus Secret Service 守护进程，本地加密凭据回退保存在 `~/.config/ClipGear/.keyring.json` `0600`）

```text
ClipGear/
├── clipgear.db       # SQLite 主库（WAL 模式 + FTS5 trigram 索引）
├── config.json       # 本地偏好设置
├── blobs/            # SHA-256 去重的大对象与归一化 PNG 原图
├── thumbs/           # 异步生成的 240px 缩略图缓存
├── icons/            # 复制来源应用图标 PNG 缓存
└── logs/clipgear.log # 运行日志
```

---

## GitHub Actions 构建与自动发版

仓库已配置 [.github/workflows/release.yml](.github/workflows/release.yml)，支持两种使用方式：

1. **按需单独打出指定平台安装包（无需打 Tag）**：
   - 进入 GitHub 仓库 **Actions -> Release -> Run workflow**，将 `platform` 选择为 `windows`、`linux` 或 `macos`（例如 `gh workflow run release.yml -f platform=linux -f version=0.7.1-dev`）。
   - 构建完成后在运行页底部的 **Artifacts** 中即可下载对应平台的 `x64` / `arm64` 构建产物与 SHA-256 校验文件。
2. **推送 `v*` 标签自动发布三平台正式版 Release**：
   - 并行运行 macOS、Windows 与 Linux 前后端全量测试门禁，自动构建 **macOS (`arm64` / `x64` `.dmg`)**、**Windows (`x64` / `arm64` `_setup.exe` + `.zip`)** 与 **Linux (`x64` / `arm64` `.tar.gz`)** 全套安装包及合并后的 `checksums.txt` 并发布 GitHub Release：

```bash
git tag v0.7.1
git push origin v0.7.1
```
