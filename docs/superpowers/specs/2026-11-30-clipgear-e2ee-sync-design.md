# ClipGear 子项目 2 设计规范：多用户端到端加密同步服务与客户端引擎

- **日期**：2026-11-30
- **状态**：Reviewed（已通过规范审查，待用户确认）
- **所属子项目**：子项目 2 / 共 3 个规划子项目（子项目 1 已完成 macOS 桌面核心；子项目 3 为 Windows / Linux 原生适配）
- **关联前置规范**：`docs/superpowers/specs/2026-11-29-clipgear-desktop-macos-mvp-design.md`

---

## 1. 背景、目标与边界

### 1.1 背景与设计动机

子项目 1 已完成本地优先剪贴板核心（SQLite 双连接池、FTS5 `trigram` 全文检索、SHA-256 内容寻址 Blob、macOS 原生采集与自动粘贴），并在表结构中预留了 `id (UUIDv7)`、`content_hash`、`updated_at`、`deleted_at`、`device_id`。

子项目 2 在不劣化本地毫秒级读写体验的前提下，构建一套**支持多人共享部署、零知识端到端加密（Zero-Knowledge E2EE）、低流量开销、严格防重复并发请求**的自托管同步系统，包含独立服务端（`cmd/server`：Go + PostgreSQL + S3 兼容对象存储）与桌面客户端同步引擎（`internal/sync` + 系统钥匙串凭据存储 + 同步设置 UI）。

### 1.2 明确目标（Goals）

1. **多用户账号与设备管理服务端**：支持用户名 + 登录密码注册/登录、`AccessToken (JWT, 15m)` + 设备级轮换 `RefreshToken (90d 滑动续期)`、环境变量注册管控（`open` / `invite_code` / `closed`）、单用户存储配额限制、在线设备查看与即时远程踢下线，以及内置 `admin` 运维 CLI 与 Docker Compose 部署清单。
2. **双密码分离 + `VaultKey` 信封零知识加密**：账号登录密码与端到端同步主密码（`Sync Passphrase`）完全分离；服务端数据库与 S3 仅存储密文与对象盲标识，零明文泄露（亦不暴露跨条目内容相等频率）；支持免重加密修改同步主密码，以及遗忘同步主密码时的「重置云端保险库」恢复流程。
3. **增量同步与冲突自动收敛**：基于服务端用户锁串行分配的单调递增游标 `server_seq` 与快照读实现零漏数据的增量拉取；覆盖剪贴板记录（纯文本、富文本、链接、颜色、图片）、置顶状态、自定义收藏夹及条目与收藏夹多对多关联；离线并发修改按对称确定性规则自动合并。
4. **三级大对象加载与跨设备实时接力**：缩略图自动同步，默认 `≤ 2MB` 的外部格式/图片原图后台低优预取，`> 2MB` 大对象在触发快速预览（`Space`）或粘贴（`↩`）时透明按需拉取并落盘缓存；支持可选「跨设备实时接力剪贴板」开关。
5. **严格的防流量浪费与防重复并发机制**：全链路消除自推回显下载、并发重复 Pull/Push 风暴、重复 S3 预签名请求、`singleflight` 取消传染与重复下载，以及配额超限死循环重试。

### 1.3 非目标（Non-Goals）

- 不实现网页版（Web UI）在线剪贴板查看器或服务端全文搜索（服务端零明文，检索继续由各端本地 SQLite FTS5 完成）。
- 不同步本地文件路径类型（`PrimaryType == "file"`）及内置压测数据（`source_app_id == "dev.clipgear.benchmark"`），此类记录及针对它们的收藏关联仅保留在本机。
- 本地存储自动淘汰策略（`RetentionDays` / `MaxItems`）仅作用于当前设备本地磁盘空间释放，**不生成云端删除墓碑**（防止小容量笔记本的短期保留设置清空其他设备的长期云端历史）。
- 不实现跨不同用户账号之间的剪贴板共享协作（同步严格限制在同一用户账号名下的多台设备之间）。
- 不在本子项目中实现 Windows DPAPI 与 Linux Secret Service 原生钥匙串适配（通过 `platform.CredentialStore` 接口抽象，本子项目实现 macOS `Security.framework` Keychain 与内存测试 Mock，Windows/Linux 归入子项目 3）。

---

## 2. 总体架构与模块边界

### 2.1 仓库新增与扩展目录结构

```text
clipgear/
├── cmd/
│   ├── desktop/                  # [扩展] 装配 CredentialStore 与 SyncEngine，注入按需 Blob 拉取器
│   └── server/                   # [新增] clipgear-server 入口（serve 启动服务 / admin 运维子命令）
├── deploy/
│   ├── Dockerfile                # [新增] 多阶段构建轻量服务端镜像
│   └── docker-compose.yml        # [新增] PostgreSQL + RustFS/MinIO + clipgear-server 一键编排清单
├── pkg/
│   ├── model/                    # [扩展] SyncStatus、DeviceInfo、SyncAccountView 等前后端 DTO
│   ├── crypto/                   # [新增] 纯 Go 零知识加密原语（Argon2id / HKDF / XChaCha20-Poly1305 / HMAC）
│   └── syncproto/                # [新增] 客户端与服务端共享的 HTTP REST 与 WebSocket 协议 DTO
├── internal/
│   ├── config/
│   │   └── manager.go            # [扩展] 新增云同步非敏感配置字段
│   ├── platform/
│   │   ├── adapter.go            # [扩展] 新增 CredentialStore 系统安全凭据接口
│   │   ├── mock.go               # [扩展] 内存版 CredentialStore 测试实现
│   │   └── darwin/
│   │       └── keychain.go       # [新增] macOS Security.framework Keychain 凭据存取实现
│   ├── blob/
│   │   └── manager.go            # [扩展] 新增 PutThumbBytes、EnsureBlob、GetBytesContext 与远端拉取回调注入
│   ├── store/
│   │   ├── schema.go             # [扩展] 增量迁移新增 sync_meta、sync_outbox、synced_blobs、sync_collection_links
│   │   ├── items.go              # [扩展] 本地写入单调 updated_at、绑定态按需入队 sync_outbox、拆分 MarkRemoteThumbReady
│   │   ├── maintenance.go        # [扩展] 物理清理墓碑时保留仍在 sync_outbox 待推送的墓碑行
│   │   └── sync_store.go         # [新增] Outbox 读取清理、ApplyRemoteBatch 对称合并、Epoch 重置与账号切换清理
│   ├── history/
│   │   └── service.go            # [扩展] PasteItem 支持先 EnsureBlob 校验外部对象就绪再执行窗口切换粘贴
│   ├── sync/                     # [新增] 桌面客户端同步核心引擎
│   │   ├── client.go             # HTTP REST + S3 直传/直下客户端（共享连接池与互斥 RefreshToken 续期）
│   │   ├── ws.go                 # 单连接守卫 WebSocket 监听与指数退避重连
│   │   ├── engine.go             # 单飞（Single-Worker）Push/Pull 状态机、Epoch 迁移、熔断器与实时接力
│   │   └── blobs.go              # 抗取消传染 singleflight 上传/下载器、批量预签名与低优预取队列
│   ├── server/                   # [新增] 自托管同步服务端实现
│   │   ├── config/               # 环境变量配置解析与边界校验
│   │   ├── db/                   # PostgreSQL 连接池（pgx/v5）、Schema 迁移、FOR UPDATE 事务与快照读仓储
│   │   ├── s3store/              # S3 兼容存储封装（Presigned PUT/GET、StatObject、RemoveObjects）
│   │   ├── auth/                 # Argon2id 并发限流哈希、HS256 JWT、设备吊销内存缓存与 RefreshToken 轮换
│   │   ├── hub/                  # 按 user_id 分组的轻量 WebSocket 控制帧广播中心
│   │   ├── api/                  # net/http 路由、鉴权与吊销即时拦截中间件、业务 Handler
│   │   └── admin/                # 用户创建/启停、配额调整、邀请码生成的运维逻辑
│   └── app/
│       ├── assets.go             # [扩展] /local-assets/blob/<hash> 未命中本地时调用 EnsureBlob 透明拉取
│       ├── desktop.go            # [扩展] OpenSettingsTab(tab string) 支持携带目标标签页唤起偏好设置
│       └── binding.go            # [扩展] 暴露同步管理与 OpenSettingsTab 等 Wails 绑定方法
└── frontend/
    └── src/
        ├── api/bridge.ts         # [扩展] 新增同步相关前端 API 方法绑定
        ├── views/
        │   ├── PopupView.vue     # [扩展] 底部状态栏接入实时同步状态徽标，点击直达设置页「云同步」Tab
        │   └── SettingsView.vue  # [扩展] 响应 settings:shown.tab 定位，新增「云同步」标签页
        └── types/models.ts       # [扩展] 同步相关前端类型声明
```

### 2.2 核心外部依赖选型（最小化依赖面）

| 用途 | Go 依赖库 | 选型理由 |
| --- | --- | --- |
| 密码学算法 | `golang.org/x/crypto`（`argon2`, `hkdf`, `chacha20poly1305`） | 官方扩展库，纯 Go 无 CGo 跨平台一致 |
| 并发去重 | `golang.org/x/sync/singleflight` | 官方扩展库，配合 `DoChan` 实现抗取消传染去重 |
| PostgreSQL 驱动 | `github.com/jackc/pgx/v5` | Go 社区标准高性能纯 Go PG 驱动 |
| S3 兼容客户端 | `github.com/minio/minio-go/v7` | 原生兼容 RustFS、MinIO、AWS S3、Cloudflare R2，支持 Path-Style |
| WebSocket | `github.com/coder/websocket` | **已在 `go.mod` 间接依赖中存在**，原生支持 `context.Context` |
| JWT 签发校验 | 标准库 `crypto/hmac` + `crypto/sha256` 自实现 HS256 JWT | 仅需固定 Claims 结构，零第三方安全包负担 |

---

## 3. 密码学与双密码零知识保险库规范（`pkg/crypto`）

### 3.1 两套密码的职责隔离与防 DoS 边界

1. **账号登录密码（`LoginPassword`）**：
   - 通过 HTTPS 发送至服务端鉴权接口，仅用于证明账号身份与换取会话令牌。
   - 服务端使用 `Argon2id(time=2, memory=64*1024 KB, threads=4, keyLen=32)` 加每用户独立随机 16B Salt 存储 PHC 格式哈希字符串。
   - **服务端并发保护**：`internal/server/auth` 内置容量为 `4` 的计数信号量（Semaphore）包裹 `Argon2id` 计算，单次等待上限 `5s`，防止突发并发登录/注册请求耗尽小内存容器内存（超载返回 `503 ERR_AUTH_BUSY`）。
2. **端到端同步主密码（`SyncPassphrase`）**：
   - **永远只在客户端内存中参与计算，绝不通过网络发送给服务端，也绝不落盘存储。**
   - **客户端 `KDFParams` 安全上下界校验**（防止恶意或被篡改服务端下发极端参数导致客户端卡死或 OOM，亦防止降级弱参数）：
     - `1 <= kdf_time <= 10`（默认 `3`）
     - `16384 <= kdf_memory_kb <= 262144`（即 `16MB ~ 256MB`，默认 `65536` 即 `64MB`）
     - `1 <= kdf_threads <= 8`（默认 `4`）
     - `len(vault_salt) == 32`
     - 超出范围客户端直接拒绝执行 KDF 并报错 `ErrInvalidVaultParams`。

### 3.2 `VaultKey` 信封加密与子密钥派生树

```text
SyncPassphrase (用户输入) + vault_salt (32B CSPRNG)
   │
   ▼ Argon2id (默认 time=3, memory=65536 KB, threads=4, keyLen=32)
KeyEncryptionKey (KEK, 32B)
   │
   ▼ XChaCha20-Poly1305.Seal / Open
   │   格式: [version=0x01 (1B)] || [random_nonce (24B)] || [sealed_32B_vault_key + 16B_tag] (总长 73B)
   │   AAD : "clipgear:vault:v1:" + userID + ":" + strconv.Itoa(vaultEpoch)
VaultKey (32B CSPRNG，解锁后存入系统 Keychain)
   ├── HKDF-SHA256(VaultKey, salt=nil, info="clipgear:entity-aead:v1") ──► EntityAEADKey (32B)
   ├── HKDF-SHA256(VaultKey, salt=nil, info="clipgear:blind-hmac:v1")  ──► BlindHMACKey  (32B)
   └── 对每个原始二进制对象 (kind ∈ {"thumb", "blob"}, plainSHA256 为 64 位小写 hex):
         ├── blob_id   = hex(HMAC-SHA256(BlindHMACKey, "blob-id:v1:" + kind + ":" + plainSHA256))
         ├── BlobKey   = HKDF-SHA256(VaultKey, salt=nil, info="clipgear:blob-key:v1:" + kind + ":" + plainSHA256) (32B)
         └── BlobNonce = HKDF-SHA256(VaultKey, salt=nil, info="clipgear:blob-nonce:v1:" + kind + ":" + plainSHA256) (24B)
```

### 3.3 二进制密文封装格式

1. **实体密文格式（`EntityCiphertext`）**：
   - 二进制结构：`[version=0x01 (1B)] || [flags (1B, bit0=gzip)] || [random_nonce (24B)] || [sealed_json_payload + 16B_tag]`。
   - **压缩策略**：序列化后的明文 JSON 长度 `> 512B` 时先执行标准库 `gzip` 压缩并置 `flags = 0x01`；解压时使用 `io.LimitReader` 限制最大解压后体积 `32MB` 防止压缩炸弹。
   - **AAD**：`"clipgear:entity:v1:" + userID + ":" + strconv.Itoa(vaultEpoch) + ":" + entityType + ":" + entityID`。
2. **S3 对象密文格式（`BlobCiphertext`）**：
   - 二进制结构：`[version=0x01 (1B)] || [XChaCha20-Poly1305.Seal(BlobKey, BlobNonce, rawBytes, blobAAD)]`（总长度严格等于 `1 + len(rawBytes) + 16`）。
   - **AAD**：`"clipgear:blob:v1:" + userID + ":" + strconv.Itoa(vaultEpoch) + ":" + kind + ":" + plainSHA256`。
   - **下载完整性双重校验**：解密通过 Poly1305 认证后，客户端额外核算 `sha256(plaintext) == plainSHA256`，校验通过后才原子落盘。

### 3.4 三类实体的加密明文 JSON 载荷

```go
// entity_type = "clip_item"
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
    CopyCount     int               `json:"copyCount"`
    LastCopiedAt  int64             `json:"lastCopiedAt"`
    CreatedAt     int64             `json:"createdAt"`
    Formats       []FormatPayload   `json:"formats"`
    ThumbPlainSHA string            `json:"thumbPlainSha,omitempty"` // 240px 缩略图字节自身的 SHA-256（用于派生 ThumbBlobID 与解密校验）
    ThumbBlobID   string            `json:"thumbBlobId,omitempty"`   // 缩略图在服务端的盲化 blob_id
}

type FormatPayload struct {
    UTIType      string `json:"utiType"`
    ByteSize     int64  `json:"byteSize"`
    InlineData   []byte `json:"inlineData,omitempty"`   // <= 16KB 随信封内联传输
    PlainBlobSHA string `json:"plainBlobSha,omitempty"` // > 16KB 外部格式或原图的原始 SHA-256（对应本地 blobs/<PlainBlobSHA>）
    RemoteBlobID string `json:"remoteBlobId,omitempty"` // 对应服务端盲化 blob_id
}

// entity_type = "collection"
type CollectionPayload struct {
    ID        string `json:"id"`
    Name      string `json:"name"`
    Icon      string `json:"icon"`
    SortOrder int    `json:"sortOrder"`
    CreatedAt int64  `json:"createdAt"`
}

// entity_type = "collection_item"（entity_id 固定为 collectionID + ":" + itemID）
type CollectionItemPayload struct {
    CollectionID string `json:"collectionId"`
    ItemID       string `json:"itemId"`
    AddedAt      int64  `json:"addedAt"`
}
```

> **软删除墓碑传输规则**：当实体被删除（`deleted_at != nil`）时，`ciphertext` 为空且 `blob_ids` 为空数组，仅传输 `{entityType, entityId, clientUpdatedAt, deletedAt}`。

---

## 4. 防流量浪费与防重复并发核心不变量

### 4.1 消除自推回显流量与严格快照游标（Self-Echo Suppression）
- 服务端 `POST /api/v1/sync/push` 在分配 `server_seq` 前先执行 `SELECT quota_bytes, used_bytes FROM users WHERE id = $1 FOR UPDATE`，**严格保证同一用户内 `server_seq` 的数值顺序与事务提交可见顺序 100% 一致，绝不产生乱序空洞**。
- 服务端 `GET /api/v1/sync/changes` 在 **`REPEATABLE READ READ ONLY`** 事务快照中执行：
  1. 先读取 `min_retained_seq`、`user_vaults.vault_epoch` 与该用户当前最大 `high_seq`；
  2. 当 `after_seq > 0` 时客户端携带 `exclude_device_id = <本机 deviceId>`，查询条件严格限定上界：`WHERE user_id = $1 AND server_seq > $after_seq AND server_seq <= $high_seq AND origin_device_id <> $exclude_device_id ORDER BY server_seq ASC LIMIT $limit`；
  3. 若返回条数 `< limit`，`nextSeq = max(after_seq, high_seq)`；若满 `limit` 条，`nextSeq = items[last].server_seq`；
  - **效果**：本机推送产生的变更零字节回流下载，同时快照上界 `$high_seq` 杜绝了高并发多设备交错写入时的跳号漏拉。

### 4.2 Pull / Push 单飞串行合并（Single-Worker Coalescing）
- 客户端 `SyncEngine` 由单一协调事件循环驱动，同一时刻最多仅有 **1 个同步周期（先 Pull 后 Push）** 在执行。
- 周期执行期间到达的任意多次 WebSocket `poke`、Outbox 变更信号或手动「立即同步」请求，仅合并更新内存标志 `pendingPull = true` / `pendingPush = true` 与 `maxSeenPokeSeq`：
  - 若 WebSocket `poke` 的 `fromDeviceId == localDeviceID` 或 `latestSeq <= lastPulledSeq`，**原地丢弃，零网络请求**；
  - 当前周期完成后，若 `maxSeenPokeSeq <= lastPulledSeq` 且无 `pendingPush`，不再发起多余轮次。
- `POST /api/v1/sync/push` 对因 LWW 落败被跳过的条目，在响应体 `conflicts` 字段中**直接内联返回服务端当前胜出的实体记录**，客户端当场调用 `ApplyRemoteBatch` 收敛并清理本地 `sync_outbox`，无需额外触发二次 `Pull`。

### 4.3 本地绑定门控与 Outbox 去重防抖聚合
- **未绑定不入队**：仅当本地 `sync_meta` 中已存在非空 `bound_user_id` 时，本地写操作才向 `sync_outbox` 写入待推项（未开启云同步的纯本地用户 `sync_outbox` 永远为 0 行，零磁盘膨胀）。
- **防抖合并**：`sync_outbox` 建有 `UNIQUE(entity_type, entity_id)`，配合 `300ms` 防抖窗口（最大等待上限 `1500ms`），高频连续编辑或连续复制仅产生 **1 次** 加密上传。
- **新图片等缩略图合并推送**：本地新采集的图片若 `thumbReady == false` 且距创建时间 `< 3000ms`，Push 构建批次时暂时跳过该行，等几十毫秒后本地 `UpdateThumbReady` 完成时将缩略图与原图在**同一次 Push** 中一并推上云；若超过 `3000ms` 仍未生成缩略图（如极端异常图片），则放行仅推原图，绝不无限卡死队列。

### 4.4 抗取消传染的 `singleflight` 与本地 `synced_blobs` 缓存
- **上传去重**：本地 `synced_blobs` 缓存当前 `vault_epoch` 下服务端已确认 `ready` 的 `blob_id`（包括本机上传成功的与从远端下载验证成功的 `blob_id`），再次引用时跳过 `presign-upload`；若服务端已因孤儿回收清理了某 `blob_id` 而使 Push 返回 `400 ERR_MISSING_BLOB`（附带 `missingBlobIds`），客户端自动从 `synced_blobs` 移除这批 ID 并原地补传重试 1 次。
- **抗取消传染下载（Context-Decoupled `singleflight`）**：
  - `BlobTransferManager` 对每个 `(kind, plainSHA)` 使用 `downloadFlight.DoChan` 合并并发下载；
  - 实际执行 HTTP/S3 下载的内部函数使用绑定于引擎根上下文的独立超时上下文 `dlCtx, cancel := context.WithTimeout(engineCtx, 60*time.Second)`，**绝不直接使用首个调用方的请求 `ctx`**；
  - 各调用方通过 `select { case res := <-ch: ... case <-callerCtx.Done(): return callerCtx.Err() }` 等待——即使前端预览弹窗关闭取消了 HTTP `<img src>` 请求，正在进行的底层 S3 下载仍会完整跑完并供紧随其后的 `PasteItem` 直接复用结果，零中断重传！
- **批量预签名**：单批多个缩略图或预取对象先过滤掉本地磁盘已存在及正在 `downloadFlight` 中的项，合并为 **1 次** `POST /api/v1/blobs/presign-download`，由并发上限为 `3` 的工作池通过共享 Keep-Alive `*http.Client` 下载。

### 4.5 单连接 WebSocket、互斥续期与分级熔断
- 客户端 `RefreshToken` 轮换续期由 `refreshMu sync.Mutex` 保护：多个请求同时遇到 `401` 时仅首个协程调用 `/api/v1/auth/refresh`，其余协程直接复用刷新后的新 `AccessToken`。
- 遇到 `413 ERR_QUOTA_EXCEEDED`、`401/403 ERR_DEVICE_REVOKED`、`409 ERR_VAULT_EPOCH_MISMATCH` 时立即熔断自动推送循环并切换对应 UI 状态，严禁后台紧循环刷接口；网络故障采用带随机抖动的指数退避（`1s -> 2s -> 4s -> 8s -> 16s -> 最大 60s`）。

---

## 5. 服务端设计规范（`cmd/server` & `internal/server`）

### 5.1 服务端环境变量配置

| 环境变量 | 必填 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `LISTEN_ADDR` | 否 | `:8090` | HTTP / WebSocket 监听地址 |
| `DATABASE_URL` | 是 | - | PostgreSQL 连接串 |
| `JWT_SECRET` | 是 | - | 至少 32 字节密钥，用于签发 HS256 `AccessToken` |
| `REGISTRATION_MODE` | 否 | `invite_code` | 注册策略：`open` \| `invite_code` \| `closed` |
| `DEFAULT_USER_QUOTA_MB` | 否 | `1024` | 新用户默认存储配额（MB） |
| `MAX_SINGLE_BLOB_MB` | 否 | `64` | 单个加密 Blob 允许的最大体积上限（MB） |
| `TOMBSTONE_RETENTION_DAYS` | 否 | `60` | 软删除墓碑保留天数 |
| `S3_ENDPOINT` | 是 | - | S3 内部访问端点（如 `localhost:9000`） |
| `S3_PUBLIC_ENDPOINT` | 否 | 同 `S3_ENDPOINT` | 面向客户端签发 Presigned URL 的外部端点（如 `https://rustfs.example.com`） |
| `S3_REGION` | 否 | `us-east-1` | S3 Region |
| `S3_BUCKET` | 是 | `clipgear` | 存储桶名（启动时若不存在可尝试创建或校验可达性） |
| `S3_ACCESS_KEY` | 是 | - | S3 Access Key |
| `S3_SECRET_KEY` | 是 | - | S3 Secret Key |
| `S3_USE_SSL` | 否 | `true` | 是否启用 HTTPS |
| `S3_PATH_STYLE` | 否 | `true` | 默认启用 Path-Style |

### 5.2 PostgreSQL 数据库 Schema

```sql
CREATE SEQUENCE IF NOT EXISTS sync_global_seq START WITH 1 INCREMENT BY 1;

CREATE TABLE IF NOT EXISTS server_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
INSERT INTO server_meta(key, value) VALUES ('min_retained_seq', '0') ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS users (
    id            UUID PRIMARY KEY,
    username      TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    quota_bytes   BIGINT NOT NULL,
    used_bytes    BIGINT NOT NULL DEFAULT 0,
    is_disabled   BOOLEAN NOT NULL DEFAULT FALSE,
    created_at    BIGINT NOT NULL,
    updated_at    BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS invite_codes (
    code       TEXT PRIMARY KEY,
    max_uses   INTEGER NOT NULL DEFAULT 1,
    used_count INTEGER NOT NULL DEFAULT 0,
    expires_at BIGINT DEFAULT NULL,
    created_at BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS user_devices (
    user_id            UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    device_id          TEXT NOT NULL,
    device_name        TEXT NOT NULL,
    platform           TEXT NOT NULL,
    refresh_token_hash TEXT NOT NULL,
    refresh_expires_at BIGINT NOT NULL,
    last_ip            TEXT NOT NULL DEFAULT '',
    last_seen_at       BIGINT NOT NULL,
    created_at         BIGINT NOT NULL,
    revoked_at         BIGINT DEFAULT NULL,
    PRIMARY KEY (user_id, device_id)
);

CREATE TABLE IF NOT EXISTS user_vaults (
    user_id           UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    vault_epoch       INTEGER NOT NULL DEFAULT 1,
    vault_salt        BYTEA NOT NULL,
    kdf_time          INTEGER NOT NULL,
    kdf_memory_kb     INTEGER NOT NULL,
    kdf_threads       INTEGER NOT NULL,
    wrapped_vault_key BYTEA NOT NULL,
    updated_at        BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS sync_blobs (
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    blob_id      TEXT NOT NULL,
    vault_epoch  INTEGER NOT NULL,
    kind         TEXT NOT NULL CHECK (kind IN ('thumb', 'blob')),
    cipher_bytes BIGINT NOT NULL,
    s3_key       TEXT NOT NULL,
    status       TEXT NOT NULL CHECK (status IN ('pending', 'ready')),
    created_at   BIGINT NOT NULL,
    updated_at   BIGINT NOT NULL,
    PRIMARY KEY (user_id, blob_id)
);

CREATE INDEX IF NOT EXISTS idx_sync_blobs_pending_updated
    ON sync_blobs(updated_at) WHERE status = 'pending';

CREATE TABLE IF NOT EXISTS sync_entities (
    user_id           UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    entity_type       TEXT NOT NULL CHECK (entity_type IN ('clip_item', 'collection', 'collection_item')),
    entity_id         TEXT NOT NULL,
    vault_epoch       INTEGER NOT NULL,
    ciphertext        BYTEA DEFAULT NULL,
    blob_ids          TEXT[] NOT NULL DEFAULT '{}',
    client_updated_at BIGINT NOT NULL,
    deleted_at        BIGINT DEFAULT NULL,
    origin_device_id  TEXT NOT NULL,
    server_seq        BIGINT NOT NULL,
    PRIMARY KEY (user_id, entity_type, entity_id)
);

CREATE INDEX IF NOT EXISTS idx_sync_entities_user_seq
    ON sync_entities(user_id, server_seq ASC);

CREATE INDEX IF NOT EXISTS idx_sync_entities_tombstones
    ON sync_entities(deleted_at) WHERE deleted_at IS NOT NULL;
```

### 5.3 HTTP REST 与 WebSocket API 契约（`pkg/syncproto`）

- **鉴权与即时吊销拦截中间件**：
  - `AccessToken` 有效期 `15 分钟`，`RefreshToken` 有效期 `90 天`（每次刷新滑动顺延 90 天并轮换哈希）。
  - 每次受保护 HTTP 请求及 WS 握手除验签 JWT 外，查询轻量内存缓存（TTL `30s`）核实 `users.is_disabled == false` 且 `user_devices.revoked_at IS NULL`；当调用踢设备或禁用用户时，**立即同步失效该缓存并关闭对应 WebSocket 连接**，确保被踢设备在毫秒级内收到 `403 ERR_DEVICE_REVOKED`。

1. **认证与设备管理**
   - `POST /api/v1/auth/register`：`{username, password, inviteCode?, deviceId, deviceName, platform}` -> 返回 `AuthResponse{userId, username, accessToken, refreshToken, expiresAt, quotaBytes, usedBytes, vault}`。
   - `POST /api/v1/auth/login`：`{username, password, deviceId, deviceName, platform}` -> 返回 `AuthResponse`（若该 `deviceId` 曾被吊销，重新凭账号密码登录会自动恢复激活该设备并签发新 `RefreshToken`）。
   - `POST /api/v1/auth/refresh`：`{userId, deviceId, refreshToken}` -> 返回新 `{accessToken, refreshToken, expiresAt}`。
   - `GET /api/v1/devices` -> 返回 `[]DeviceInfo{deviceId, deviceName, platform, lastSeenAt, isCurrent}`。
   - `PATCH /api/v1/devices/{deviceId}` -> `{deviceName}`。
   - `DELETE /api/v1/devices/{deviceId}` -> 吊销设备（禁止吊销发起请求自身的当前会话，自身退登调 `POST /api/v1/auth/logout`）。
   - `POST /api/v1/auth/logout` -> 吊销当前设备 `RefreshToken` 并断开 WS。

2. **零知识保险库管理**
   - `GET /api/v1/vault` -> 返回 `VaultMetadata{initialized, vaultEpoch, vaultSalt, kdfTime, kdfMemoryKB, kdfThreads, wrappedVaultKey}`。
   - `PUT /api/v1/vault` -> 初始化（`expectedEpoch == 0` -> 创建 `vault_epoch = 1`）或修改同步主密码（`expectedEpoch == current` -> 更新盐、参数与 `wrapped_vault_key`；不匹配返回 `409 ERR_VAULT_EPOCH_MISMATCH`）。
   - `POST /api/v1/vault/reset` -> 请求 `{expectedEpoch, vaultSalt, kdfTime, kdfMemoryKB, kdfThreads, wrappedVaultKey}`：
     - 事务内先锁 `SELECT id FROM users WHERE id = $1 FOR UPDATE`；
     - 校验 `expectedEpoch == current`，递增 `vault_epoch = current + 1`；
     - 查出该用户全部旧 `sync_blobs.s3_key`，清空该用户 `sync_entities` 与 `sync_blobs`，将 `users.used_bytes` 置 `0`，更新 `user_vaults`；
     - 提交后异步从 S3 批量删除旧 `s3_key`，并向该用户其他设备广播 WS `{"type":"vault_reset","vaultEpoch":newEpoch}`。

3. **Blob 两阶段直传（防删旧伤新竞态 + 配额锁）**
   - `POST /api/v1/blobs/presign-upload`：
     - 请求：`{vaultEpoch, items: [{blobId, kind, cipherBytes}]}`（单批上限 50，校验 `0 < cipherBytes <= MAX_SINGLE_BLOB_MB * 1MB`）。
     - 事务内锁定 `SELECT quota_bytes, used_bytes FROM users WHERE id = $1 FOR UPDATE`，校验 `vaultEpoch`：
       - 若 `(user_id, blob_id)` 已是 `ready` 且 `vault_epoch` 一致：更新其 `updated_at = nowMs`（续期防止并发 GC 回收）并返回 `{blobId, exists: true}`；
       - 统计当前未超期（`updated_at > now - 15m`）`pending` 行的字节总和 + 本次新增待传字节总和 + `used_bytes`：若 `> quota_bytes` 返回 `413 ERR_QUOTA_EXCEEDED`；
       - 为每个新待传项：若已存在同 `vault_epoch` + 同 `cipher_bytes` 的 `pending` 行则直接复用其 `s3_key` 重新签发 Presigned `PUT` URL（若旧 `pending` 行参数不同被替换则异步 `RemoveObject` 清理旧 `s3_key`）；否则生成**带随机上传批次后缀的 S3 Key**：`u/<userId>/e<epoch>/<kind>/<blobId[:2]>/<blobId>_<uploadUUID>`（彻底消除后台异步删除旧 S3 对象时误删同名新上传对象的竞态！），`UPSERT` 写入 `sync_blobs(status='pending')` 并签发 Presigned `PUT` URL（10 分钟有效）。
   - `POST /api/v1/blobs/confirm`：
     - 请求：`{vaultEpoch, blobIds: [...]}`。
     - 先对目标 `s3_key` 执行 S3 `StatObject`：若大小与登记的 `cipher_bytes` 不符，立即 `RemoveObject` 并删除 `pending` 行，返回 `400 ERR_BLOB_SIZE_MISMATCH`；
     - 核验通过后在 `users FOR UPDATE` 事务内将 `status = 'pending'` 的行更新为 `status = 'ready', updated_at = nowMs`，**仅统计本次实际从 `pending` 跃迁为 `ready` 的字节数**累加至 `users.used_bytes`（严格幂等）。
   - `POST /api/v1/blobs/presign-download`：
     - 请求：`{vaultEpoch, blobIds: [...]}` -> 校验 `vaultEpoch` 且属于该用户 `ready` 状态，返回对应 `s3_key` 的 Presigned `GET` URL（15 分钟有效）。

4. **增量实体推送与快照拉取**
   - `POST /api/v1/sync/push`：
     - 请求：`{vaultEpoch, items: []PushEntityItem}`（单批上限 100）。
     - 事务内先执行 `SELECT quota_bytes, used_bytes FROM users WHERE id = $1 FOR UPDATE`（串行化该用户的 `server_seq` 分配）：
       1. 校验 `vaultEpoch` 匹配（不匹配返回 `409 ERR_VAULT_EPOCH_MISMATCH`）；
       2. 汇总所有非墓碑条目的 `blobIds`，核查在 `sync_blobs` 中均处于 `ready` 且 `vault_epoch` 匹配；若有缺失，返回 `400 ERR_MISSING_BLOB` 及 `{missingBlobIds: [...]}`；
       3. 逐条与 `sync_entities` 现有行比较：若不存在现有行，或 `(req.ClientUpdatedAt, currentDeviceID) >= (existing.ClientUpdatedAt, existing.OriginDeviceID)`，分配 `seq = nextval('sync_global_seq')` 覆盖写入；否则将该现有行加入响应的 `conflicts: []SyncEntity` 数组；
       4. 提交后若有新分配 `maxSeq`，通过 `Hub` 广播 `{"type":"poke","latestSeq":maxSeq,"fromDeviceId":currentDeviceID}`，向调用方返回 `PushResponse{maxSeq, conflicts, usedBytes, quotaBytes}`。
   - `GET /api/v1/sync/changes?vault_epoch=<int>&after_seq=<int64>&limit=<int>&exclude_device_id=<str>`：
     - 在 `REPEATABLE READ READ ONLY` 事务中：
       1. 校验当前用户 `user_vaults`：未初始化或 `vault_epoch != reqEpoch` 时返回 `409 ERR_VAULT_EPOCH_MISMATCH`；
       2. 读取 `min_retained_seq` 与该用户 `COALESCE(MAX(server_seq), 0) AS high_seq`；若 `after_seq > 0 && after_seq < min_retained_seq`，返回 `{resetRequired: true, minRetainedSeq, highSeq}`；
       3. 查询 `WHERE user_id = $1 AND server_seq > $after_seq AND server_seq <= $high_seq`（当 `after_seq > 0 && exclude_device_id != ""` 时加 `AND origin_device_id <> $exclude_device_id`）`ORDER BY server_seq ASC LIMIT $limit`；
       4. 计算 `hasMore = len(items) == limit`；若 `hasMore` 则 `nextSeq = items[last].server_seq`，否则 `nextSeq = max(after_seq, high_seq)`；返回 `PullResponse{items, nextSeq, hasMore, resetRequired, usedBytes, quotaBytes}`。
   - `GET /api/v1/sync/ws`：WebSocket 控制流（`poke`、`vault_reset`、`device_revoked`）。

5. **服务端后台维护与运维 CLI**
   - 每 6 小时执行一次清理：
     1. 回收 `status = 'pending' AND updated_at < now - 2h` 的超时上传记录及对应 `s3_key`；
     2. 清理指向已不存在或已软删 `clip_item` / `collection` 的孤儿 `collection_item` 实体，以及 `deleted_at < now - TOMBSTONE_RETENTION_DAYS` 的超期墓碑，推进 `server_meta.min_retained_seq`；
     3. 在 `users FOR UPDATE` 事务内找出 `status = 'ready' AND updated_at < now - 24h` 且未被该用户任何存活 `sync_entities.blob_ids` 引用的孤儿 `sync_blobs`，删除 DB 行、扣减归还 `users.used_bytes`，事务提交后异步调用 S3 `RemoveObjects` 删除其专属 `s3_key`。
   - CLI 子命令：`clipgear-server serve` 与 `clipgear-server admin {invite create, user list, user create, user set-quota, user disable}`。

---

## 6. 桌面客户端设计规范（`internal/sync`, `internal/store`, `internal/blob`）

### 6.1 钥匙串多服务端/多账号隔离与本地配置

- `platform.CredentialStore`（`SetSecret` / `GetSecret` / `DeleteSecret`）：
  - Keychain `Service = "com.sunshow.clipgear.sync"`；
  - Keychain `Account = normalizeServerURL(serverURL) + "|" + userID`（确保不同服务端或不同用户凭据严格隔离）；
  - Secret JSON 内容：`{refreshToken, vaultKeyBase64, vaultEpoch}`。
- `config.AppConfig` 新增字段：
  - `SyncEnabled bool`、`SyncServerURL string`、`SyncUserID string`、`SyncUsername string`、`DeviceName string`、`AutoRelayClipboard bool`、`AutoPrefetchMaxMB int`（默认 `2`）。

### 6.2 本地 SQLite 扩展表、单调时钟与账号绑定生命周期

```sql
CREATE TABLE IF NOT EXISTS sync_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
-- 存储键: bound_server_url, bound_user_id, vault_epoch, last_pulled_seq, last_sync_at, initial_sync_done

CREATE TABLE IF NOT EXISTS sync_outbox (
    seq         INTEGER PRIMARY KEY AUTOINCREMENT,
    entity_type TEXT NOT NULL,
    entity_id   TEXT NOT NULL,
    queued_at   INTEGER NOT NULL,
    UNIQUE(entity_type, entity_id)
);

CREATE TABLE IF NOT EXISTS synced_blobs (
    blob_id     TEXT PRIMARY KEY,
    vault_epoch INTEGER NOT NULL,
    synced_at   INTEGER NOT NULL
);

-- 无外键约束的远端/本地收藏关联状态表（同时承接未就绪父实体的待物化关联与删除墓碑）
CREATE TABLE IF NOT EXISTS sync_collection_links (
    collection_id    TEXT NOT NULL,
    item_id          TEXT NOT NULL,
    added_at         INTEGER NOT NULL,
    deleted_at       INTEGER DEFAULT NULL,
    updated_at       INTEGER NOT NULL,
    origin_device_id TEXT NOT NULL,
    PRIMARY KEY (collection_id, item_id)
);
```

1. **本地单调 `updated_at` 规则**：
   - 所有本地修改操作（`UpsertClipItem` 命中已有记录、`UpdateItemText`、`TouchCopiedAt`、`SetPinned`、`SoftDeleteItem`、`ClearUnprotectedHistory`、`RenameCollection`、`DeleteCollection`）统一计算 `nextUpdatedAt = max(nowMs, existing.updated_at + 1)`，彻底免疫本机 NTP 时钟微幅回拨导致的 LWW 失效。
2. **按绑定状态入队与特殊类型过滤**：
   - 仅当事务内检测到 `sync_meta[bound_user_id] != ""` 时才写入 `sync_outbox`；
   - `primary_type == 'file'` 或 `source_app_id == 'dev.clipgear.benchmark'` 的条目（以及针对它们的 `SetItemCollections` 操作）**永远不入队 `sync_outbox`**；
   - 本地 `UpdateItemText` 若触发 `content_hash` 撞库自动合并软删了另一条 `conflictID`，事务内同时将存活主 `ID`、`conflictID`（墓碑）以及迁移涉及的 `collection_item` 一并写入 `sync_outbox`；
   - 本地处于绑定态执行 `SetItemCollections(itemID, collectionIDs)` 时（目标条目非 `file`/`benchmark`），按增删差集同步写入/更新 `sync_collection_links`（新增置 `deleted_at = NULL`，移除置 `deleted_at = nextUpdatedAt`）并将变更的 `collectionID:itemID` 入队 `sync_outbox`，使 Push 构建关联载荷与墓碑拥有唯一统一的数据源；
   - 本地 `DeleteCollection` 在删除收藏夹前，先将该收藏夹下所有关联写入 `sync_collection_links(deleted_at = nextUpdatedAt)` 并入队 `sync_outbox`；
   - 本地 `RunRetentionAndPurge` 自动过期淘汰不写 `sync_outbox`，且物理清理 7 天前软删记录时附加 `AND NOT EXISTS (SELECT 1 FROM sync_outbox o WHERE o.entity_type = 'clip_item' AND o.entity_id = clip_items.id)`，防止离线期间尚未推出的墓碑被提前物理抹除。
3. **首次绑定、切换账号与 `vault_epoch` 迁移规则**：
   - **首次绑定账号并解锁保险库**：写入 `bound_server_url`、`bound_user_id`、`vault_epoch`、`last_pulled_seq = 0`，单事务扫描本机所有存活可同步 `clip_items`、`collections` 及现有 `collection_items`（同步镜像写入 `sync_collection_links`）批量入队 `sync_outbox`，随后先执行完整 `Pull` 再执行 `Push`（使既有云端同内容记录通过对称规则平滑合并）。
   - **同机切换不同账号 / 不同服务端**：前端调用登录/注册前若检测到 `bound_user_id != ""` 且目标 `(serverURL, username)` 与已绑定账号不同，弹窗请用户选择「清空本机旧账号历史后登录（推荐，防跨账号数据串扰）」或「取消」；确认清空时事务内清空业务表与同步表后再绑定新账号。
   - **保险库重置 / 升级新 `vault_epoch`**：单事务执行：① 清空 `synced_blobs`；② 清空 `sync_outbox`；③ `last_pulled_seq = 0, vault_epoch = newEpoch`；④ 将本机全部存活可同步 `clip_items`、`collections`、`collection_items` 重新入队 `sync_outbox`。

### 6.3 远端增量合入与对称确定性冲突消解（`ApplyRemoteBatch`）

`ApplyRemoteBatch` 在单个写事务内处理一批解密实体，**默认不触发 `sync_outbox` 入队**（仅在下述跨 ID 合并淘汰败出方时显式入队墓碑）：

1. **`clip_item` 对称合并与唯一索引安全**：
   - **远端墓碑（`remote.DeletedAt != nil`）**：若本地存在同 `ID` 行且 `(remote.ClientUpdatedAt, remote.OriginDeviceID) >= (local.UpdatedAt, localDeviceID)`，软删除本地行并移除其 `sync_outbox` 待推项。
   - **远端存活记录（`remote.DeletedAt == nil`）**：
     - **步骤 A（跨 ID 同 `content_hash` 对称消解，防止 `idx_clip_items_active_hash` 唯一索引冲突与双端互删）**：
       检查本地是否存在 `id != remote.ID` 且 `deleted_at IS NULL` 且 `content_hash == remote.ContentHash` 的存活行 `other`：
       - 若存在，采用**全网设备一致的对称裁决**：`winnerID = min(other.ID, remote.ID)`，`loserID = max(other.ID, remote.ID)`，计算墓碑时间戳 `tombstoneTs = max(nowMs, other.UpdatedAt+1, remote.ClientUpdatedAt+1)`，合并属性为 `mergedPinned = other.IsPinned || remote.IsPinned`、`mergedCount = max(other.CopyCount, remote.CopyCount)`、`mergedCopiedAt = max(other.LastCopiedAt, remote.LastCopiedAt)`；
       - **先处理 `loserID` 墓碑落库**：若本地 `clip_items` 已存在 `loserID` 行（即 `loserID == other.ID`），原地 `UPDATE SET deleted_at = tombstoneTs, updated_at = tombstoneTs` 软删除（立即释放 `idx_clip_items_active_hash` 唯一索引！），并将本地指向 `loserID` 的收藏关联迁移至 `winnerID`（同步更新 `sync_collection_links` 并入队 `sync_outbox`）；若本地尚不存在 `loserID` 行（即 `loserID == remote.ID`），则向 `clip_items` 插入一条携带 `id = remote.ID, deleted_at = tombstoneTs, updated_at = tombstoneTs` 的软删除墓碑行（因 `idx_clip_items_active_hash` 仅约束 `WHERE deleted_at IS NULL`，完全不会触发唯一索引冲突，且保证后续 Push 回表能读到完整墓碑时间戳！）；随后统一将 `loserID` 写入 `sync_outbox`（确保云端冗余副本被清理且双端均保留同一个 `winnerID`，绝不发生双端互删！）；
       - 若 `winnerID == other.ID`（本地旧 ID 胜出），用合并后的属性更新 `other` 行，若合并属性较本地原值有变化则入队 `winnerID`，本条远端记录处理完毕；若 `winnerID == remote.ID`，继续走步骤 B 写入/更新 `remote.ID`（若合并增强了 `remote` 的置顶或复制次数，同步入队一次 `remote.ID`）。
     - **步骤 B（同 `ID` 写入或 LWW 更新）**：
       若本地不存在 `remote.ID`，直接插入（若本地 `thumbs/<imageBlobHash>_thumb.png` 已在磁盘存在则保留 `thumbReady = true`，并将 `ThumbPlainSHA` 存入 `preview_meta["thumbHash"]`）；若本地已存在 `remote.ID`，当本地无 `sync_outbox` 待推项或 `(remote.ClientUpdatedAt, remote.OriginDeviceID) >= (local.UpdatedAt, localDeviceID)` 时覆盖更新本地 `clip_items` 与 `clip_formats`，并**同步清除本地 `sync_outbox` 中该 `ID` 的待推项**。
     - 将远端载荷中携带的 `ThumbBlobID` 与 `RemoteBlobID` 记入本地 `synced_blobs`（已知服务端存在）。

2. **`collection` 与 `collection_item` 外键安全合并**：
   - **`collection`**：按 `ID` 执行 LWW 合并并清理落败的本地 `sync_outbox`；若不同 `ID` 的存活收藏夹出现重名，按 `(CreatedAt, ID)` 对称裁决——排序靠后者在展示/存储名称后附加确定性后缀（如 `常用命令 (2)`），所有设备收敛结果完全一致。
   - **`collection_item`（两阶段无外键暂存物化）**：
     - 远端到达的 `collection_item` 先按 `(ClientUpdatedAt, OriginDeviceID)` LWW 写入无外键约束的 `sync_collection_links` 表；
     - 事务末尾执行一次统一物化 SQL：
       - 将 `sync_collection_links` 中 `deleted_at IS NULL` 且 `collections(deleted_at IS NULL)` 与 `clip_items(deleted_at IS NULL)` 双端父记录均已存在于本地的项 `INSERT OR IGNORE INTO collection_items`；
       - 将 `deleted_at IS NOT NULL` 的项从 `collection_items` 中移除。
     - **效果**：即便分页拉取时第 1 页先收到 `collection_item`、第 3 页才收到对应的 `clip_item` 或 `collection`，第 3 页落库瞬间自动完成物化关联，彻底免疫外键顺序错误！

3. **`resetRequired: true`（离线超 60 天墓碑过期快照对账）**：
   - 当 `GET /api/v1/sync/changes` 返回 `resetRequired: true` 时，客户端进入快照对账模式（期间强制抑制 `AutoRelayClipboard`）：
     1. 从 `after_seq = 0`（不带 `exclude_device_id`）分页拉取服务端全部现存实体并逐页调用 `ApplyRemoteBatch`，同时在内存中汇总本次远端快照存活实体 ID 集合；
     2. 全量分页拉完后，在单事务内扫描本机存活的 `clip_items`、`collections` 与 `sync_collection_links`：对满足「不在本次远端存活集合中、且不在本地 `sync_outbox` 待推队列中、且不属于 `file`/`benchmark` 本地专属类型、且 `created_at < prevLastSyncAt`（确系旧同步数据在离线期间被其他设备删除且墓碑已超 60 天回收）」的记录执行本地软删除/关联清理（**不入队 `sync_outbox`**）；
     3. 本地离线期间新产生、仍在 `sync_outbox` 中的待推项原样保留并在随后的 `Push` 阶段正常上传，最后将 `last_pulled_seq` 更新为快照末尾 `nextSeq`。

### 6.4 缩略图寻址对齐与全类型大 Blob 透明按需穿透

1. **缩略图存储路径严格兼容子项目 1**：
   - 保持子项目 1 现有寻址规则不变：缩略图磁盘路径始终以**原图 `imageBlobHash`** 命名为 `thumbs/<imageBlobHash[:2]>/<imageBlobHash>_thumb.png`（`blob.Manager.ThumbPath(imageBlobHash)`）。
   - `blob.Manager` 新增 `PutThumbBytes(imageBlobHash string, pngBytes []byte) error`：原子写入 `ThumbPath(imageBlobHash)`。
   - 本地生成缩略图后计算缩略图字节自身的 `thumbPlainSHA = sha256(thumbPNG)` 写入 `preview_meta["thumbHash"]`，并调 `store.UpdateThumbReady`（递增 `updated_at` 并入队 `sync_outbox`）。
   - 远端拉到图片记录后，用 `ThumbBlobID` 下载密文、以 `ThumbPlainSHA` 派生密钥解密并核验 `sha256(pngBytes) == ThumbPlainSHA`，调用 `PutThumbBytes(imageBlobHash, pngBytes)` 落盘，随后调用 **`store.MarkRemoteThumbReady(ctx, itemID)`**（仅置 `preview_meta.thumbReady = true`，**不改 `updated_at`、不入队 `sync_outbox`**）并发射 `clip:changed` 通知前端。
2. **全类型外部 Blob（含图片原图与 `> 16KB` 富文本/长文本）按需穿透**：
   - `blob.Manager` 新增接口方法：
     - `SetRemoteProvider(p RemoteBlobProvider)`（其中 `RemoteBlobProvider` 定义为 `FetchBlob(ctx context.Context, plainSHA256 string) ([]byte, error)`）
     - `EnsureBlob(ctx context.Context, sha256Hex string) error`（本地文件已存在则立即返回 `nil`；否则调用 `RemoteBlobProvider.FetchBlob` 获取明文、校验 `sha256 == sha256Hex` 后通过 `PutBytes` 原子落盘）
     - `GetBytesContext(ctx context.Context, sha256Hex string) ([]byte, error)`（内部先调 `EnsureBlob(ctx, sha256Hex)` 再读本地文件）
   - **两处透明接入点**：
     1. **HTTP 资源路由（`internal/app/assets.go`）**：当请求 `GET /local-assets/blob/<key>` 且本地文件不存在时，以 `r.Context()` 调用 `blobs.EnsureBlob(r.Context(), key)`，拉取成功即流式返回文件并附带 `Cache-Control: public, max-age=31536000, immutable`。
     2. **粘贴链路（`internal/app/binding.go` & `internal/history/service.go`）**：`PasteItem` 在隐藏悬浮窗（`HidePopup`）与切换焦点**之前**，先检查目标条目所需外部 `BlobHash` 是否已在本地就绪；若未就绪则带 `12s` 超时调用 `EnsureBlob`——若断网拉取失败，**保持悬浮窗可见**并通过 `app:toast` 明确提示用户「云端内容尚未缓存到本地，请联网后重试」；就绪后再执行 `HidePopup()` -> 写剪贴板 -> 模拟 `⌘V` 粘贴。

### 6.5 跨设备实时接力剪贴板（`AutoRelayClipboard`）精准触发条件

仅当以下 **5 个条件全部满足** 时才将远端记录自动写入本机系统剪贴板：
1. `cfg.AutoRelayClipboard == true` 且 `cfg.PauseCapture == false`；
2. 本地已完成首次全量同步（`initial_sync_done == "1"`），且本次不属于 `resetRequired` 重拉快照；
3. 记录来自其他设备（`origin_device_id != cfg.DeviceID`）且存活未删除；
4. 该记录在本次合入前的本地 `LastCopiedAt` 小于远端 `remote.LastCopiedAt`（**确保是真正的新复制动作，排除其他设备仅对刚复制的记录点「置顶」或「加入收藏夹」触发二次重复写入剪贴板**），且 `abs(nowMs - remote.LastCopiedAt) <= 15_000` 且 `remote.LastCopiedAt > localLastCapturedAtMs`；
5. 写入系统剪贴板时强制传 `markSelfWrite = true`（附带 `com.sunshow.clipgear.internal` 标记）。

---

## 7. 前后端接口契约与桌面端 UI 规范

### 7.1 新增前后端共享 DTO（`pkg/model` & `frontend/src/types/models.ts`）

```go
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
```

### 7.2 `ClipGearBinding` 与前端 `BackendAPI` 新增方法签名

```go
// 窗口标签页精准跳转（OpenSettingsWindow 内部等价调用 OpenSettingsTab("general")；
// 同时记录最近一次请求的 tab 供 SettingsView 首次冷挂载时调用 ConsumePendingSettingsTab 兜底读取）
OpenSettingsTab(tab string)
ConsumePendingSettingsTab() (string, error)

// 云同步状态与认证（全部带错方法严格遵循 Wails (T, error) 二元返回签名）
GetSyncStatus() (*model.SyncStatus, error)
CheckSyncAccountSwitch(serverURL, username string) (*model.SyncAccountSwitchCheck, error)
SyncRegister(input model.SyncAuthInput) (*model.SyncStatus, error)
SyncLogin(input model.SyncAuthInput) (*model.SyncStatus, error)
SyncLogout() (*model.SyncStatus, error)

// 零知识保险库操作
SyncInitVault(syncPassphrase string) (*model.SyncStatus, error)
SyncUnlockVault(syncPassphrase string) (*model.SyncStatus, error)
SyncChangePassphrase(oldPassphrase, newPassphrase string) error
SyncResetVault(newPassphrase string) (*model.SyncStatus, error)

// 手动触发与设备管理
TriggerSyncNow() (*model.SyncStatus, error)
ListSyncDevices() ([]model.DeviceInfo, error)
RenameSyncDevice(deviceID, newName string) error
RevokeSyncDevice(deviceID string) error
```

### 7.3 主悬浮窗与偏好设置交互规范

1. **主悬浮窗底部状态栏（`PopupView.vue`）**：
   - 左下角或状态栏云图标实时映射 `SyncStatus.State`：
     - `disabled`：灰色云图标（文案/提示「未开启同步」）；
     - `syncing`：旋转同步指示 +「同步中」；
     - `idle`：常亮云对勾图标；
     - `vault_locked`：锁图标 +「待解锁」；
     - `quota_exceeded` / `auth_expired` / `offline`：醒目琥珀/红色状态提示；
   - 点击直接调用 `api.openSettingsTab('sync')`，自动唤起偏好设置并切到「云同步」标签页。
2. **偏好设置「云同步」标签页（`SettingsView.vue`）**：
   - `SettingsTab` 扩展为 `'general' | 'sync' | 'storage' | 'privacy' | 'about'`，监听 `settings:shown` 事件中的 `payload.tab` 自动激活目标标签页，并订阅 `sync:status` 事件实时刷新。
   - **未登录态**：输入服务端地址、用户名、登录密码，支持切换「登录 / 注册」（注册时可填邀请码与本机名称）；若检测到与本机历史绑定账号不同，弹出确认框提示清空本机旧账号记录后再切换。
   - **保险库待初始化 / 待解锁态**：引导设置或输入「端到端同步主密码」，提供带二次确认的「忘记同步密码？重置云端保险库」恢复入口。
   - **已解锁正常态**：展示账号与服务端信息、云端配额进度条（`usedBytes / quotaBytes`）、`立即同步` 与 `退出登录` 按钮、`开启云同步` 开关、`跨设备实时接力剪贴板` 开关、`自动预下载原图上限` 选择器（`0MB` / `2MB` / `10MB`）、`修改同步密码` 入口，以及在线设备管理列表（改名与踢下线）。

---

## 8. 测试与验收标准

### 8.1 单元测试覆盖
1. **`pkg/crypto`**：`VaultKey` 包裹/解包与错误密码拒绝、`KDFParams` 越界拒绝、改密重包 `VaultKey` 不变、实体 `> 512B` Gzip 压缩加密往返、AAD 篡改拒绝、相同明文跨实例派生相同 `blob_id` 与密文。
2. **`internal/store`（同步层）**：单调 `updated_at` 防时钟回拨、未绑定账号零 Outbox 写入、跨 ID 同 `content_hash` 对称裁决（`min(id1, id2)` 不触发唯一索引冲突且不互删）、乱序分页 `sync_collection_links` 延迟物化、`MarkRemoteThumbReady` 不触发回环入队、物理清理保留未推墓碑。
3. **`internal/server`**：三种注册模式（`open` / `invite_code` / `closed`）、`Argon2id` 信号量限流、`RefreshToken` 轮换、踢设备即时缓存失效拦截、`users FOR UPDATE` 串行 `server_seq` 与 `REPEATABLE READ` 快照分页、带 `uploadUUID` 的 S3 Key 防删旧伤新竞态、配额核算与 24h 孤儿空间归还。
4. **`internal/platform/darwin` & `frontend`**：macOS Keychain 多服务端隔离存取单测；`PopupView` 跳转 `openSettingsTab('sync')` 与 `SettingsView` 云同步全状态交互 Vitest 单测。

### 8.2 全链路双设备并发与防浪费集成测试（核心验收）
在 Go 集成测试中启动真实同步服务实例 + 内存 S3 模拟存储 + 两个独立客户端（Client A 与 Client B，各自独立 SQLite + 本地 Blob 目录 + Mock Keychain），验证：
1. **完整业务闭环**：A 注册并初始化保险库 -> B 登录并用同步主密码解锁 -> A 复制纯文本、`> 16KB` 富文本、图片并管理收藏夹 -> B 通过 WebSocket `poke` 自动拉齐记录与缩略图（验证 `ThumbPath(imageBlobHash)` 可读） -> B 对 `> 2MB` 大图执行按需拉取（同时模拟一个中途取消的预览请求与一个粘贴请求并发访问，验证抗取消传染 `singleflight` 成功完成且底层 S3 `GET == 1`） -> A 与 B 离线同时复制同一段文本并先后上线 Push + Pull，验证最终双端均收敛保留同一个 `min(id_A, id_B)` 存活记录而非互删！
2. **零流量浪费硬性计数断言**：
   - A 推送 10 条记录后，自身 `poke` 触发 **0 次** HTTP `Pull`，且带 `exclude_device_id` 的增量 `Pull` 返回 `0` 条回显实体同时游标推进至最新 `high_seq`；
   - A 离线编辑同一记录 5 次后联网，仅发出 **1 条** 实体加密载荷；
   - A 与 B 先后复制同一张 PNG 图片，底层 S3 `PUT` 原图总次数严格等于 **`1`**；
   - 服务端回收某孤儿 Blob 后客户端重推触发 `400 ERR_MISSING_BLOB` 时，自动自愈补传成功。
3. **安全与熔断边界**：配额超限时 A 自动熔断暂停重复刷接口；A 远程踢下线 B 后，B 即使持有未过期的 `AccessToken` 也在毫秒级内被 `403 ERR_DEVICE_REVOKED` 拦截并停机；重置保险库后 A 本地存活记录自动以新 `vault_epoch` 重新上云并恢复同步。
