<div align="center">

<img src="docs/images/logo.png" alt="ClipGear Logo" width="108" height="108" />

# ClipGear

**轻量、顺手、懂隐私的跨平台剪贴板与桌面效率工具**

支持 **macOS · Windows · Linux** 原生桌面体验。所有数据默认保存在本机，开箱即用；<br/>需要多台电脑协同时，也可随时开启端到端加密的跨设备实时接力同步。

<p>
  <a href="https://github.com/Sunshow/clipgear/releases"><img src="https://img.shields.io/github/v/release/Sunshow/clipgear?style=flat-square&color=2563eb&label=%E6%9C%80%E6%96%B0%E7%89%88%E6%9C%AC" alt="Latest Release" /></a>
  <a href="https://github.com/Sunshow/clipgear/actions/workflows/release.yml"><img src="https://img.shields.io/github/actions/workflow/status/Sunshow/clipgear/release.yml?style=flat-square&label=%E6%9E%84%E5%BB%BA%E7%8A%B6%E6%80%81" alt="Build Status" /></a>
  <img src="https://img.shields.io/badge/%E5%B9%B3%E5%8F%B0-macOS%20%7C%20Windows%20%7C%20Linux-0f172a?style=flat-square" alt="Platforms" />
  <img src="https://img.shields.io/badge/%E5%BC%80%E6%BA%90%E5%8D%8F%E8%AE%AE-MIT-10b981?style=flat-square" alt="License MIT" />
</p>

<p>
  <a href="#features">功能亮点</a> ·
  <a href="#install">下载与安装</a> ·
  <a href="#shortcuts">快捷键速查</a> ·
  <a href="#sync">跨设备同步</a> ·
  <a href="#faq">常见问题</a> ·
  <a href="#development">参与开发</a>
</p>

<br/>

<img src="docs/images/hero-overview.png" alt="ClipGear 界面总览：剪贴板历史、快捷短语与多标签随手记" width="100%" />

</div>

---

## 👋 为什么选择 ClipGear？

日常工作里，我们每天都要复制几十上百次文字、截图、链接、密码和文件——但系统自带的剪贴板往往一覆盖就没了，或者换台电脑就断了线。**ClipGear** 想做那个平时安静待在角落、需要时一按即出的桌面效率搭档：

- **复制过什么，随时找得回**：文字、带排版的段落、截图、网页链接、设计色号、甚至复制的文件，全都原样保留。哪怕攒下几万条历史，输入关键词也是秒出结果。
- **默认纯本地，隐私完全归你**：无需注册账号、不联网也能完整使用。自动跳过 1Password、系统钥匙串、Bitwarden 等密码软件里的敏感内容，再也不用担心密码留在剪贴板历史里。
- **把高频动作顺手一并解决**：除了剪贴板历史，还内置了**快捷短语**（常用回复、AI 提示词按键即发）和**随手记草稿板**（多页临时便签自动保存）；同时按需提供**截图、屏幕取色、防休眠咖啡杯、窗口快捷分屏**——默认全部关闭不打扰，用得上哪个开哪个。
- **跨设备复制，转身就能粘**：在 Mac、Windows 和 Linux 上拥有一致的操作手感；搭配可选的自建端到端加密同步服务，刚在笔记本上复制的一段话或一份 PDF，转身在台式机上直接按粘贴就能接力使用。

---

<a id="features"></a>

## ✨ 功能亮点

### 1. 全格式剪贴板历史与秒级搜索

无论是普通文本、带背景与颜色的代码/富文本、图片缩略图、网页地址、颜色色值（自动渲染色块），还是在访达 / 资源管理器里复制的单个或多个文件，ClipGear 都会自动归类，并标记复制来源软件与时间。

<p align="center">
  <img src="docs/images/clipboard-popup.png" alt="浅色与深色主题下的剪贴板历史、右键菜单与空格键快速预览" width="100%" />
</p>

- **原格式 / 纯文本随心粘**：按 `Enter` 保留原有排版、图片或文件直接粘贴；按 `⌘↩`（Windows / Linux 为 `Ctrl+Enter` 或 `Shift+Enter`）自动去掉花哨样式，只粘贴干净的纯文本。
- **空格键一秒预览、备注与修改**：选中任意记录按 `Space`，不仅能看高清大图、查看多文件清单、展示并编辑专属备注，还能直接修改文字内容后保存。
- **置顶、收藏备注与自定义收藏夹**：重要内容可一键置顶（📌）、一键收藏（⭐，支持添加备注并按备注关键词检索）或归入自定义收藏夹，均受保护不会被自动清理；按住 `⌘` / `Ctrl` 或 `Shift` 点选多条记录，还能一次性合并粘贴。
- **个性化外观、自由拖拽与主题自适应**：默认跟随系统浅色 / 深色主题自动切换，支持为剪贴板、快捷短语、随手记三个面板分别独立调节背景不透明度与字体缩放比例，更支持自由拖动各面板位置并自动记忆（随时可一键或双击手柄恢复默认位置）。

---

### 2. 快捷短语 & 多标签随手记草稿板

经常需要重复输入收件地址、开票信息、客服/办公礼貌回复、常用终端命令或 AI 提示词？把它们交给**快捷短语**和**随手记**，省去反复翻找复制的麻烦。

<p align="center">
  <img src="docs/images/phrases-and-scratchpad.png" alt="快捷短语面板与多标签随手记草稿板" width="100%" />
</p>

- **⚡ 快捷短语（`⇧⌘K` / `Alt+Shift+K`）**：
  - 每个分组拥有固定的 `1 ~ 9`、`0` 十个数字槽位，一屏完整展示、无需滚动。
  - 呼出面板后**直接按数字键**即可把对应短语填入目标窗口并自动回车发送；按住 `Option` / `Alt` + 数字键则只填入不发送。
  - **不冲掉当前剪贴板**：发送短语后，你剪贴板里原本复制的内容依然完好保留；看到好用的历史记录，也可以直接右键「存入快捷短语」。
- **📝 随手记草稿板（Scratchpad）**：
  - 随时呼出的轻量多标签便签窗，适合拼凑零散素材、记录临时待办或会议草稿。
  - 边写边自动保存，点亮右上角图钉（📌）即可一直悬浮在桌面上；在剪贴板历史里看到有用的片段，也能右键一键「追加到随手记」。

---

### 3. 按需开启的桌面效率百宝箱

不装一堆后台常驻小软件，也能拥有顺手的桌面工具。**以下工具默认全部关闭，不提前索要多余系统权限、也不抢占你现有的快捷键**——随时可在「偏好设置」里按需勾选启用：

<p align="center">
  <img src="docs/images/desktop-tools.png" alt="像素级放大镜屏幕取色器与窗口快捷分屏设置" width="100%" />
</p>

- **🎨 屏幕取色器**：自带 `11×11` 像素放大镜，支持键盘方向键逐像素微调，按 `Tab` 一键切换 `HEX` / `RGB` / `HSL` 色号格式，点击即复制并自动存入剪贴板「颜色」分类。
- **✂️ 轻量应急截图**：支持鼠标自由框选、自动贴合单个应用窗口（干净无背景遮挡）以及全屏截图，截完直接进入剪贴板随时粘贴。
- **☕ 防休眠「咖啡杯」**：投屏演示、下载大文件或等待长任务时，点一下顶部栏或托盘菜单里的咖啡杯图标（开启后菜单栏图标会变为醒目的琥珀橙色），即可防止电脑自动息屏与休眠。
- **🪟 窗口快捷分屏**：支持左右/上下半屏、四角四分之一分屏、自定义比例一键居中（默认 70%×70%）、多显示器跨屏移动，以及**一键收起桌面全部窗口 / 再按精准恢复**；内置经典 SizeUp 键位预设，一键即可套用。

---

### 4. 端到端加密跨设备同步 & 贴心隐私守护

ClipGear 坚持**本地优先**。当你拥有多台电脑（例如公司 Mac + 家里 Windows / Linux 台式机）并开启自建云同步时，隐私安全依然掌握在你自己手中。

<p align="center">
  <img src="docs/images/sync-and-privacy.png" alt="端到端加密云同步与密码软件隐私过滤设置" width="100%" />
</p>

- **真正的端到端加密与前向安全（Forward Secrecy）**：登录账号密码与「同步主密码」完全独立。同步主密码仅在初始化或新设备首次解锁时用于解封 X25519 身份密钥，日常同步仅在系统钥匙串保留当前代数的单向棘轮密钥（`ChainKey`）。删除敏感记录后系统将自动（也可在云同步设置中随时点击「轮换前向密钥」）单向推进密钥代数、仅重包云端存活记录的 78 字节密钥头（**零大图/大文件重传、免重输主密码**），并彻底擦除旧代数密钥与已删附件的随机 `BlobDEK`——即便日后设备钥匙串或云端密文泄露，过去已删除的历史密文也永久无法被回溯解密。
- **跨设备剪贴板与文件实时接力**：其他设备刚刚复制的文字、图片或常用大小内的文件，几秒内即可自动同步到本机剪贴板，直接按下粘贴键就能接力使用。
- **密码与隐私自动过滤**：默认自动忽略主流密码管理器复制的密码，支持按应用自由添加屏蔽黑名单，也支持在菜单栏/托盘一键暂停记录。
- **贴心输入法联动与自动升级**：支持设置「每次唤起剪贴板面板时自动切回英文输入法」，方便直接按键操作与检索；内置版本检查，发现新版本可一键下载校验并平滑升级重启。

---

<a id="install"></a>

## 📥 下载与安装

前往 [**GitHub Releases 发布页**](https://github.com/Sunshow/clipgear/releases) 下载对应系统的安装包即可使用：

| 操作系统 | 下载文件选择 | 安装方法 |
| --- | --- | --- |
| **macOS**<br/>（macOS 13 及以上） | • Apple M 系列芯片：`ClipGear_<版本>_darwin_arm64.dmg`<br/>• Intel 芯片：`ClipGear_<版本>_darwin_x64.dmg` | 双击打开 `.dmg`，将 **ClipGear.app** 拖入 **Applications（应用程序）** 文件夹即可。<br/>*官方安装包已完成 Apple 正式签名与公证，双击直接运行，无需任何终端命令。* |
| **Windows**<br/>（Windows 10 / 11） | • **安装版（推荐）**：`ClipGear_<版本>_windows_x64_setup.exe`<br/>• **免安装便携版**：`ClipGear_<版本>_windows_x64.zip`（另有 `arm64` 版） | 安装版双击按向导完成即可（支持开始菜单快捷方式与平滑升级）；便携版解压后直接双击 `ClipGear.exe` 运行。 |
| **Linux**<br/>（Arch / Omarchy / Ubuntu 24.04+ / Fedora） | • `ClipGear_<版本>_linux_x64.tar.gz`<br/>• `ClipGear_<版本>_linux_arm64.tar.gz` | 解压后运行 `./install.sh`，默认免 `sudo` 安装至 `~/.local/bin/clipgear` 并自动注册桌面应用图标，同时支持应用内一键自动更新。 |

### 初次启动小提示

- **macOS**：启动后图标驻留在屏幕右上角菜单栏（不占用程序坞 Dock），按 **`⇧⌘V`** 随时呼出。若希望选定记录后**自动切回刚才的窗口完成粘贴**，首次使用时按界面提示在 `系统设置 -> 隐私与安全性 -> 辅助功能` 中勾选 **ClipGear** 即可（不开启也能正常写回剪贴板手动 `⌘V`）。
- **Windows**：启动后驻留在右下角系统托盘，默认按 **`Alt+Shift+V`** 呼出（不会与系统自带的 `Win+V` 冲突），选中记录后无需额外授权即可自动切回原窗口粘贴。
- **Linux（Wayland / Hyprland / KDE / GNOME / X11）**：启动后驻留系统托盘，Wayland 会话下通过标准 `xdg-desktop-portal` `GlobalShortcuts` 接口注册全局快捷键动作（如 `com.sunshow.clipgear:toggle_popup`、`com.sunshow.clipgear:quick_phrases`、`com.sunshow.clipgear:screenshot` 等），并能智能区分终端窗口（自动发送 `Ctrl+Shift+V`）与普通软件（发送 `Ctrl+V`）。

<details>
<summary>🐧 <strong>Linux / Omarchy / Hyprland 全局快捷键与自启绑定说明（点击展开）</strong></summary>

Wayland 下 ClipGear 通过 `xdg-desktop-portal` `GlobalShortcuts` 注册了以下稳定动作 ID（KDE Plasma / GNOME 48+ 可直接在系统设置中配置；Hyprland 因 `xdg-desktop-portal-hyprland` 未实现 `ConfigureShortcuts` 对话框，可在配置中绑定到 `global` 分发器，`hyprctl reload` 后持久生效）：

- `com.sunshow.clipgear:toggle_popup` — 显示/隐藏剪贴板历史
- `com.sunshow.clipgear:quick_phrases` — 显示/隐藏快捷短语面板
- `com.sunshow.clipgear:scratchpad` — 显示/隐藏随手记草稿板
- `com.sunshow.clipgear:screenshot` — 全局截图
- `com.sunshow.clipgear:color_picker` — 屏幕取色
- `com.sunshow.clipgear:keep_awake` — 切换阻止休眠

```ini
# ~/.config/hypr/autostart.conf（也可直接在 ClipGear 偏好设置中勾选「开机自动启动」）
exec-once = uwsm app -- clipgear

# ~/.config/hypr/hyprland.conf（或 bindings.conf）
bind = ALT SHIFT, V, global, com.sunshow.clipgear:toggle_popup
bind = ALT SHIFT, K, global, com.sunshow.clipgear:quick_phrases
bind = ALT SHIFT, S, global, com.sunshow.clipgear:screenshot
```

```lua
-- Hyprland Lua 配置（hyprland/bindings.lua）
bind("ALT + SHIFT + V", hl.dsp.global("com.sunshow.clipgear:toggle_popup"), "ClipGear clipboard")
bind("ALT + SHIFT + K", hl.dsp.global("com.sunshow.clipgear:quick_phrases"), "ClipGear quick phrases")
bind("ALT + SHIFT + S", hl.dsp.global("com.sunshow.clipgear:screenshot"), "ClipGear screenshot")
```

> 此外仍完整保留命令行 IPC 控制方式：`clipgear toggle | phrases | scratchpad | screenshot | color-picker | keep-awake | settings | win-action <动作名> | quit`。

</details>

---

<a id="shortcuts"></a>

## ⌨️ 快捷键速查

核心全局快捷键均可在 `偏好设置 -> 快捷键` 中自由录制修改：

| 功能动作 | macOS 默认按键 | Windows / Linux 默认按键 |
| --- | --- | --- |
| 全局呼出 / 收起 **剪贴板历史** | `⇧⌘V` | `Alt + Shift + V` |
| 全局呼出 / 收起 **快捷短语** | `⇧⌘K` | `Alt + Shift + K` |
| 上下选择记录 | `↑` / `↓` | `↑` / `↓` |
| **原格式粘贴**当前记录 | `↩` (`Enter`) | `Enter` |
| **纯文本粘贴**（自动清除富文本样式） | `⌘↩` 或 `⇧↩` | `Ctrl + Enter` 或 `Shift + Enter` |
| 直接粘贴列表前 9 条记录 | `⌘1` ~ `⌘9` | `Ctrl + 1` ~ `Ctrl + 9` |
| **快速预览大图 / 查看文件 / 编辑文字** | `Space`（搜索输入时用 `⌘Y`） | `Space`（搜索输入时用 `Ctrl + Y`） |
| 左右切换分类标签与收藏夹 | `Tab` / `⇧Tab` 或 `⇧⌘[` `⇧⌘]` | `Tab` / `Shift + Tab` 或 `Ctrl + Shift + [` `]` |
| 直接打开选中的网页链接或文件 | `⌘O` | `Ctrl + O` |
| 将选中的图片或文件 **另存为...** | `⌘S` | `Ctrl + S` |
| 置顶 / 取消置顶当前记录 | `⌘P` | `Ctrl + P` |
| 收藏 / 取消收藏当前记录 | `⌘D` | `Ctrl + D` |
| 聚焦顶部搜索框 | `⌘F` | `Ctrl + F` |
| 删除当前选中记录 | `⌘⌫` | `Ctrl + Backspace` |
| 打开偏好设置 | `⌘,` | `Ctrl + ,` |
| 逐级返回 / 清空搜索 / 收起面板 | `Esc` | `Esc` |

---

<a id="sync"></a>

## ☁️ 跨设备同步服务自建（可选：支持 Cloudflare 免费版 & Docker 自托管）

> **提示**：如果你只在一台电脑上使用 ClipGear，**完全不需要部署服务端**。只有当你希望在多台电脑之间加密同步剪贴板、文件、快捷短语和随手记时，可任选以下两种方式部署同步服务：
> - **方案 A（零成本免服务器，推荐个人使用）**：直接部署到 **Cloudflare Free Tier**（Workers + D1 + Durable Objects WebSocket 休眠推送 + 可选 R2 10GB / 免绑卡纯 D1 自动回退），无需购买 VPS 与域名即可免费运行。
> - **方案 B（VPS / 家用 NAS 自托管）**：使用仓库自带的 **Docker Compose** 一键启动（同时支持挂载 Cloudflare R2 免费 10GB 对象存储）。

### 方案 A：零成本部署到 Cloudflare Free Tier（无需服务器）

完整源码与配置位于 [`deploy/cloudflare/`](deploy/cloudflare/README.md)，100% 兼容桌面端同步与前向安全棘轮协议，且针对免费额度深度优化（WebSocket Hibernation 空闲连接 **0 计费**、棘轮轮换仅更新 78 字节头部**零正文读写**、未绑卡未开通 R2 时**自动回退至 D1 分块对象存储**）：

```bash
cd deploy/cloudflare
npm install

# 1. 登录 Cloudflare 并创建免费 D1 数据库（将输出的 database_id 填入 wrangler.toml）
npx wrangler login
npx wrangler d1 create clipgear-sync
npx wrangler d1 migrations apply clipgear-sync --remote

# 2.（可选）如已开通 R2 免费 10GB，可创建存储桶并取消 wrangler.toml 中 [[r2_buckets]] 的注释；
#    若未绑卡未开通 R2，跳过本步即可自动使用纯 D1 分块存储图片与文件！
# npx wrangler r2 bucket create clipgear-blobs

# 3. 配置高强度 JWT 签名密钥与管理员运维令牌，然后一键发布
npx wrangler secret put JWT_SECRET
npx wrangler secret put ADMIN_TOKEN
npx wrangler deploy

# 4. 使用内置零依赖运维 CLI 生成注册邀请码
CF_SYNC_URL="https://clipgear-sync.<你的子域名>.workers.dev" \
CF_ADMIN_TOKEN="<你的ADMIN_TOKEN>" \
  node scripts/admin.mjs invite create --max-uses 5 --expires-hours 168
```

> 详细的自定义域名、配额调整与日常运维命令请参阅 [`deploy/cloudflare/README.md`](deploy/cloudflare/README.md)。

---

### 方案 B：使用 Docker Compose 在 VPS / NAS 一键启动

仓库同样内置开箱即用的 [deploy/docker-compose.yml](deploy/docker-compose.yml)（仅包含数据库与同步服务两个轻量容器，加密图片与文件默认保存在本地目录，也可直连 Cloudflare R2 免费存储桶）：

```bash
# 1. 设置数据库密码与随机令牌密钥
export POSTGRES_PASSWORD="请替换为高强度数据库密码"
export JWT_SECRET="$(openssl rand -hex 32)"

# 2. 选择注册模式：invite_code（默认，需邀请码注册） | open（开放注册） | closed（仅管理员建号）
export REGISTRATION_MODE="invite_code"

# 3. 启动服务（默认监听 8090 端口）
docker compose -f deploy/docker-compose.yml up -d --build
```

> 若通过 Nginx / Caddy / Cloudflare 配置域名反向代理，请确保为 `/api/v1/sync/ws` 路径开启 WebSocket 支持，以获得多设备秒级实时推送体验。

### 第二步：生成邀请码或创建账号

默认开启邀请码保护，防止陌生人随意占用你的服务器存储空间。执行以下命令即可生成一个邀请码：

```bash
docker compose -f deploy/docker-compose.yml exec clipgear-server \
  clipgear-server admin invite create --max-uses 5 --expires-hours 168
```

<details>
<summary>🔧 <strong>查看更多管理员运维命令与外部对象存储（S3 / R2 / MinIO）配置（点击展开）</strong></summary>

```bash
# 查看现有邀请码 / 查看所有用户及已用空间
docker compose -f deploy/docker-compose.yml exec clipgear-server clipgear-server admin invite list
docker compose -f deploy/docker-compose.yml exec clipgear-server clipgear-server admin user list

# 管理员直接新建账号（指定存储配额，单位 MB）
docker compose -f deploy/docker-compose.yml exec clipgear-server \
  clipgear-server admin user create --username alice --password "登录密码" --quota-mb 2048

# 调整某位用户的云端空间配额，或禁用 / 重新启用账号
docker compose -f deploy/docker-compose.yml exec clipgear-server \
  clipgear-server admin user set-quota --username alice --quota-mb 4096
docker compose -f deploy/docker-compose.yml exec clipgear-server \
  clipgear-server admin user disable --username alice
docker compose -f deploy/docker-compose.yml exec clipgear-server \
  clipgear-server admin user disable --username alice --enable
```

若希望将加密后的图片与文件存放在 **Cloudflare R2（免费 10GB 存储、零出网流量费）**，只需在启动前设置以下环境变量即可原生对接（兼容仅授予单桶 Object Read & Write 最小权限的 R2 API Token）：

```bash
export STORAGE_DRIVER="r2"
export CF_ACCOUNT_ID="你的_Cloudflare_Account_ID"
export R2_BUCKET="clipgear-blobs"
export R2_ACCESS_KEY_ID="你的_R2_Access_Key_ID"
export R2_SECRET_ACCESS_KEY="你的_R2_Secret_Access_Key"
```

或对接任意兼容 S3 的对象存储（如 MinIO、RustFS、AWS S3）：

```bash
export STORAGE_DRIVER="s3"
export S3_ENDPOINT="https://s3.your-domain.com"
export S3_PUBLIC_ENDPOINT="https://s3.your-domain.com"
export S3_BUCKET="clipgear"
export S3_ACCESS_KEY="your_access_key"
export S3_SECRET_KEY="your_secret_key"
```

</details>

### 第三步：在客户端登录连接

1. 点击 ClipGear 主面板左下角的云同步图标（或打开 `偏好设置 -> 云同步`）。
2. 填入你的服务端地址（如 `https://sync.your-domain.com`，局域网 NAS 直连也可直接填 `http://192.168.1.10:8090`），注册或登录账号。
3. 首次开启时设置一个专属的**端到端同步主密码**；之后在其他电脑登录同一账号并输入该同步主密码，即可解锁并自动开始双向同步。

---

<a id="faq"></a>

## ❓ 常见问题

**Q：我的剪贴板记录保存在电脑的哪个位置？卸载或迁移电脑时怎么备份？**  
A：所有本地数据都集中存放在以下目录中（你也可以直接在 `偏好设置 -> 关于与更新` 中点击「打开本地数据目录」一键直达）：
- **macOS**：`~/Library/Application Support/ClipGear/`
- **Windows**：`%APPDATA%\ClipGear\`（即 `C:\Users\<你的用户名>\AppData\Roaming\ClipGear\`）
- **Linux**：`~/.config/ClipGear/`

**Q：如果忘记了自己设置的「端到端同步主密码」怎么办？**  
A：由于服务端采用零知识加密、完全不保存你的同步主密码，任何人都无法帮你找回旧密码。但如果你手头有一台仍保留着本地历史记录的电脑，可以在 `偏好设置 -> 云同步` 中执行「重置云端保险库」——清空云端旧密文后，用新设置的同步主密码将本机现有记录重新加密上传。

**Q：macOS 覆盖安装或本地自行编译后，明明已经在系统「辅助功能」里勾选了 ClipGear，为什么还是提示未授权？**  
A：通过官方安装包或应用内自动更新升级时权限会永久保留；若是早期测试版或本地修改源码重新编译后签名发生变化，打开 `偏好设置 -> 通用`，点击提示下方的「重置旧授权记录并重启」，再重新勾选一次即可恢复。

---

<a id="development"></a>

## 🛠️ 参与开发与源码构建

欢迎提交 Issue 反馈问题与建议，或通过 Pull Request 一起完善 ClipGear！

ClipGear 桌面端采用 **Go + Wails v3 + Vue 3 + TypeScript + Tailwind CSS v4 + SQLite** 构建。如果你希望从源码自行编译或参与开发，可参考下方指南：

<details>
<summary>📦 <strong>展开查看本地开发环境要求与编译测试命令</strong></summary>

### 1. 环境准备

- **Go** `1.26+`、**Node.js** `22+` 与 **pnpm** `9+ / 10+`
- **macOS**：macOS 13.0+ 及 Xcode Command Line Tools（`xcode-select --install`）
- **Windows**：Windows 10 (1809+) / Windows 11（无需安装 C++ / MinGW 编译器，纯 Go 即可编译；可选安装 NSIS 3.x 用于打包 `_setup.exe` 安装程序）
- **Linux**：需安装 GTK4 与 WebKitGTK 6.0 开发依赖（以及可选的 `wl-clipboard`、`grim`）：
  - Arch / Omarchy：`sudo pacman -S --needed base-devel pkgconf gtk4 webkitgtk-6.0 wl-clipboard grim`
  - Ubuntu 24.04+ / Debian 13+：`sudo apt install build-essential pkg-config libgtk-4-dev libwebkitgtk-6.0-dev wl-clipboard grim`

### 2. 常用构建与安装命令

```bash
# macOS / Linux 一键编译并安装到本机（macOS 安装至 /Applications，Linux 安装至 ~/.local/bin）
git clone https://github.com/Sunshow/clipgear.git
cd clipgear
make install

# 其他常用 Make 目标
make deps          # 安装前端与 Go 模块依赖
make run           # 编译并直接启动桌面客户端
make build-server  # 编译自托管同步服务端二进制到 bin/clipgear-server
make dmg-all       # 打包 macOS arm64 + x64 DMG 安装包
make windows-all   # 交叉编译打包 Windows x64 + arm64 安装包
make linux         # 在 Linux 本机打包 .tar.gz 发行归档（也可 cd build/linux && makepkg -si）
make test          # 运行前端单测 + Go 全量测试（含 50,000 条检索性能基准校验）
```

Windows PowerShell 原生编译与测试：

```powershell
.\build\windows\build.ps1 -Target test         # 运行前端与 Go Windows 原生全量测试
.\build\windows\build.ps1 -Target build        # 编译 bin\ClipGear.exe
.\build\windows\build.ps1 -Target package-all  # 打包 Windows x64 + arm64 全部发行产物
```

### 3. GitHub Actions 自动构建与发版

仓库工作流 [.github/workflows/release.yml](.github/workflows/release.yml) 支持在 GitHub Actions 页面手动触发单平台测试包构建，或在推送版本标签（如 `git tag v0.8.1 && git push origin v0.8.1`）后自动运行三平台测试门禁并发布正式版 GitHub Release。

</details>

---

## 📄 开源协议

本项目基于 **MIT License** 开源发布，欢迎自由使用、分享与参与贡献。
