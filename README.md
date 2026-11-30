# ClipGear

跨平台、本地优先的高性能剪贴板管理工具（当前已完成 **子项目 1：桌面端核心引擎 + macOS 原生体验** 与 **子项目 2：多用户零知识端到端加密同步服务与客户端引擎**），基于 **Go + Wails v3 + Vue 3 + TypeScript + Tailwind CSS v4 + TanStack Virtual + SQLite FTS5 (`trigram`)** 构建。

---

## 安装与使用

### 方式一：下载安装包（推荐）

前往 [GitHub Releases](https://github.com/Sunshow/clipgear/releases) 下载对应芯片架构的安装镜像：

- **Apple Silicon（M1 / M2 / M3 / M4）**：`ClipGear_<version>_darwin_arm64.dmg`
- **Intel Mac**：`ClipGear_<version>_darwin_x64.dmg`

双击打开 `.dmg`，将 **ClipGear.app** 拖入 **Applications** 目录即可。

> **签名与升级说明**：自 `v0.1.0` 起，官方安装包已完成 **Apple Developer ID 正式签名与公证（Notarized）**，双击可直接启动，无需任何终端豁免命令。若你曾安装过早期 `v0.0.1`（Ad-hoc 签名版），覆盖升级后只需在 ClipGear 内点击一次「开启自动粘贴权限 / 前往系统设置授权」，客户端会自动清理旧版失效记录并引导重新勾选，后续版本升级将永久保留权限。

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
- **零知识端到端加密多设备同步（可选自托管）**：账号登录密码与端到端同步主密码完全分离；同步主密码仅在客户端内存经 `Argon2id` 派生密钥信封，剪贴板记录、收藏夹与图片均在本地使用 `XChaCha20-Poly1305` 加密且对象 ID 经 `HMAC-SHA256` 盲化后再上传至 PostgreSQL 与 S3 兼容存储，服务端零明文泄露；支持大图按需透明加载与跨设备实时接力剪贴板。
- **内置性能基准自检**：在「偏好设置 -> 关于与压测」中支持一键生成 `50,000` / `100,000` 条混合仿真数据测算真实 P95 延迟，并支持无损一键清除压测数据（不影响真实用户记录）。

---

## 自托管端到端加密同步服务部署（可选）

ClipGear 默认作为纯本地离线工具运行，零云端依赖。若需要在多台设备间同步剪贴板与收藏分组，可一键部署仓库内置的轻量同步服务端 `clipgear-server`。

### 1. 零知识端到端加密（Zero-Knowledge E2EE）安全说明

- **双密码职责隔离**：
  - **账号登录密码（Login Password）**：仅用于向自托管服务端证明账号身份、换取设备级会话令牌（`AccessToken` + 轮换 `RefreshToken`）。
  - **端到端同步主密码（Sync Passphrase）**：**永远只在客户端本地内存中参与计算，绝不发送给服务端**。客户端通过 `Argon2id` 派生密钥包裹随机生成的 256-bit `VaultKey`，解锁后的 `VaultKey` 安全保存在系统钥匙串（macOS Keychain）中。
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

- **操作系统**：macOS 13.0+（Ventura 及以上）
- **CGo 编译工具链**：Xcode Command Line Tools（`xcode-select --install`，用于编译 `internal/platform/darwin` 原生 Objective-C 桥接层与 Wails WebKit 宿主）
- **Go**：`1.26+`
- **Node.js & pnpm**：Node.js `22+`、`pnpm` `9+` / `10+`（前端工程位于 `frontend/` 子目录）

### 2. 常用 Make 命令

`Makefile` 已内置前端依赖自动检测，首次克隆仓库后直接运行任意构建或测试目标，均会自动执行 `pnpm --dir frontend install --frozen-lockfile` 安装前端依赖：

```bash
make deps         # 显式安装前端 node_modules 并下载 Go 模块依赖
make build        # 构建前端静态产物并编译桌面端二进制到 bin/clipgear
make build-server # 纯静态编译（CGO_ENABLED=0）自托管同步服务端到 bin/clipgear-server
make app          # 打包并签名 macOS 应用包到 build/bin/ClipGear.app
make run          # 构建并直接启动 build/bin/ClipGear.app
make install      # 构建并安装 ClipGear.app 到 /Applications
make dmg          # 打包当前机器架构的 DMG 安装镜像
make dmg-all      # 同时交叉构建 arm64 + x64 两个版本的 DMG 与 checksums.txt
make test         # 运行前端 Vitest 单测 + 前端构建 + Go 全量测试（含 50,000 条基准验收）
make test-race    # 在 -race 并发竞争检测下运行全量 Go 测试
make clean        # 清理 bin/、build/bin/ 与 frontend/dist/ 构建产物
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
