# ClipGear Serverless Sync Server on Cloudflare Free Tier

本目录提供 100% 协议兼容（含 **v2 前向安全棘轮演进** 与 **实时 WebSocket 推送**）的 ClipGear 无服务器同步服务端，可**零成本**部署在 Cloudflare 免费套餐（Free Plan）上。

## 架构与免费额度适配亮点

| 组件 | Cloudflare Free Tier 免费额度 | 在 ClipGear 中的职责与优化 |
| --- | --- | --- |
| **Cloudflare Workers** | 100,000 次请求/天（10ms CPU/请求） | 承载 `/api/v1/*` 全部 REST 接口；登录口令采用 WebCrypto BoringSSL 原生 `PBKDF2-HMAC-SHA256`（100,000 次迭代，`< 1ms` CPU），零知识同步主密码仍 100% 在桌面客户端侧通过 `64MB Argon2id` 派生 |
| **Cloudflare D1** | 5 GB 存储 · 500 万行读/天 · 10 万行写/天 | 存储加密实体元数据；将 78 字节前向安全 `dek_wrap` 头部与正文密文分列存储，**棘轮密钥轮换时零正文读写** |
| **Durable Objects (SQLite)** | Free 计划原生支持（`new_sqlite_classes`） | 每用户独立 `UserSyncHub`，基于 **WebSocket Hibernation API**，设备长连接空闲期间自动休眠、**0 持续时间计费** |
| **Cloudflare R2（可选）或 D1 分块回退** | R2 免费 10 GB + 零出网流量费；未开通 R2 时共享 D1 5 GB | 配置 `BLOBS` R2 绑定时直存 R2（无需额外签发 R2 S3 AccessKey）；**未绑卡未开通 R2 时自动无感回退至 D1 512 KiB 分块流式存储**，图片与文件同步开箱即用 |
| **Cron Triggers** | 免费支持定时触发 | 每 6 小时自动回收超期软删除墓碑、2h 超时未确认上传及 24h 无引用孤儿加密对象并归还用户配额 |

---

## 三分钟快速部署

### 1. 安装依赖并登录 Wrangler

```bash
cd deploy/cloudflare
npm install
npx wrangler login
```

### 2. 创建 D1 数据库并初始化表结构

```bash
npx wrangler d1 create clipgear-sync
```

将终端输出的 `database_id` 填入 `wrangler.toml` 的 `[[d1_databases]]` 段落，然后应用数据库迁移：

```bash
npx wrangler d1 migrations apply clipgear-sync --remote
```

### 3.（可选）启用 R2 10GB 免费对象存储

- **如果你未在 Cloudflare 绑定支付方式 / 未开通 R2**：无需任何操作！保持 `wrangler.toml` 中 `[[r2_buckets]]` 处于注释状态，Worker 会自动启用内置的 D1 分块存储（`/healthz` 中 `storageDriver` 显示为 `"d1"`）。
- **如果你已开通 R2**：执行以下命令并取消 `wrangler.toml` 中 `[[r2_buckets]]` 的三行注释（`/healthz` 中 `storageDriver` 显示为 `"r2"`）：

```bash
npx wrangler r2 bucket create clipgear-blobs
```

### 4. 设置密钥并部署上线

```bash
# 生成并写入至少 32 字节的随机 JWT 签名密钥
openssl rand -hex 32 | npx wrangler secret put JWT_SECRET

# 生成并写入管理员运维令牌（供 scripts/admin.mjs 调用）
openssl rand -hex 24 | npx wrangler secret put ADMIN_TOKEN

# 一键部署至 Cloudflare 全球边缘节点
npx wrangler deploy
```

---

## 管理员日常运维 CLI（`scripts/admin.mjs`）

无需任何第三方依赖（Node 18+ 即可运行）：

```bash
export CF_SYNC_URL="https://clipgear-sync.<你的子域名>.workers.dev"
export CF_ADMIN_TOKEN="<你设置的 ADMIN_TOKEN>"

# 创建与查看注册邀请码
node scripts/admin.mjs invite create --max-uses 5 --expires-hours 168
node scripts/admin.mjs invite list

# 查看用户列表及空间占用 / 管理员直接创建账号
node scripts/admin.mjs user list
node scripts/admin.mjs user create --username alice --password "登录密码" --quota-mb 1024

# 调整用户配额 / 禁用或重新启用用户（禁用时会通过 Durable Object 立即断开其在线设备）
node scripts/admin.mjs user set-quota --username alice --quota-mb 2048
node scripts/admin.mjs user disable --username alice
node scripts/admin.mjs user enable --username alice

# 手动立即触发一次垃圾回收与配额归还
node scripts/admin.mjs gc run
```

## 本地自动化测试

```bash
# 运行 Worker 单元测试（同时覆盖 Pure-D1 分块回退模式与 R2 存储桶模式）
npm test
```
