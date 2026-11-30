# ClipGear 子项目 2（多用户端到端加密同步服务与客户端引擎）Implementation Plan

> **For agentic workers:** REQUIRED: Use superpowers:subagent-driven-development (if subagents available) or superpowers:executing-plans to implement this plan. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 在不侵入本地毫秒级读写体验的前提下，交付完整的 ClipGear 自托管多用户零知识端到端加密（E2EE）同步系统，涵盖独立服务端 `cmd/server`（Go + PostgreSQL + S3 兼容存储 + WebSocket 唤醒 + 配额/邀请码/运维 CLI）与桌面客户端同步引擎（双密码 + `VaultKey` 信封加密、系统 Keychain、零自推回显流量、抗取消传染 `singleflight` 按需大图加载、跨设备实时接力与云同步设置 UI）。

**Architecture:** 客户端与服务端共享 `pkg/crypto`（`Argon2id` + `HKDF` + `XChaCha20-Poly1305` + `>512B` Gzip）与 `pkg/syncproto` 协议模型。服务端通过 `internal/server/repo.Repository` 与 `s3store.ObjectStore` 接口解耦业务逻辑与底层 PostgreSQL/S3（生产使用 `pgx/v5` `FOR UPDATE` 串行游标与 `REPEATABLE READ` 快照读 + `minio-go/v7` 双端点预签名；单测与双机集成测试使用语义一致的内存仓储实现零外部容器毫秒级验证）。桌面端通过 SQLite `sync_outbox` + `sync_collection_links` 解耦本地事务与单飞后台同步协程，利用 `exclude_device_id` 消除自推回显流量，并通过绑定引擎根上下文的 `singleflight.DoChan` 实现零重复并发与抗取消传染的大对象按需穿透。

**Tech Stack:** Go 1.26+, Wails v3 (`v3.0.0`), `modernc.org/sqlite`, `golang.org/x/crypto`, `golang.org/x/sync/singleflight`, `github.com/jackc/pgx/v5`, `github.com/minio/minio-go/v7`, `github.com/coder/websocket`, macOS `Security.framework` (CGo Keychain), Vue 3.5+, TypeScript, Tailwind CSS v4, Vitest.

**Spec Reference:** `docs/superpowers/specs/2026-11-30-clipgear-e2ee-sync-design.md`

---

## File Structure Map

```text
clipgear/
├── Makefile                                     # [修改] 新增 build-server 目标
├── README.md                                    # [修改] 补充云同步架构与服务端自托管部署说明
├── cmd/
│   ├── desktop/main.go                          # [修改] 装配 Keychain、SyncEngine、SetSyncController 与优雅停机
│   └── server/
│       ├── main.go                              # [新增] clipgear-server 入口（serve / admin CLI 分发）
│       └── main_test.go                         # [新增] CLI 参数解析与运维子命令单测
├── deploy/
│   ├── Dockerfile                               # [新增] clipgear-server 多阶段构建镜像（含 ca-certificates/tzdata）
│   └── docker-compose.yml                       # [新增] PostgreSQL + RustFS/MinIO + Server 编排示例
├── pkg/
│   ├── model/types.go                           # [修改] 新增 SyncStatus、SyncAuthInput、SyncAccountSwitchCheck、DeviceInfo
│   ├── crypto/
│   │   ├── vault.go                             # [新增] KDF 参数边界校验、VaultKey 信封加解密与 HKDF 子密钥树
│   │   ├── envelope.go                          # [新增] >512B Gzip + XChaCha20-Poly1305 实体与确定性 Blob 加解密
│   │   └── crypto_test.go                       # [新增] 密码学确定性、防篡改、防压缩炸弹与边界校验单测
│   └── syncproto/
│       └── types.go                             # [新增] REST/WebSocket 请求响应 DTO 与三类实体明文载荷结构
├── internal/
│   ├── config/
│   │   ├── manager.go                           # [修改] 新增云同步非敏感配置项与默认值归一化
│   │   └── manager_test.go                      # [修改] 同步配置字段默认填充与边界归一化单测
│   ├── platform/
│   │   ├── adapter.go                           # [修改] 新增 CredentialStore 接口、ErrSecretNotFound 与账号键归一化函数
│   │   ├── mock.go                              # [修改] MockPlatform 实现内存 CredentialStore
│   │   └── darwin/
│   │       ├── bridge.h                         # [修改] 声明 Keychain C 桥接函数
│   │       ├── bridge.m                         # [修改] Security.framework 文件钥匙串增删查改（MRC 安全释放）
│   │       ├── keychain.go                      # [新增] darwin.Adapter 实现 CredentialStore
│   │       └── darwin_test.go                   # [修改] 新增 Keychain 读写覆盖删除与 URL 归一化单测
│   ├── blob/
│   │   ├── manager.go                           # [修改] 新增 PutThumbBytes、EnsureBlob、GetBytesContext 与远端回调
│   │   └── manager_test.go                      # [修改] 缩略图字节写入与远端按需穿透单测
│   ├── store/
│   │   ├── db.go                                # [修改] 扩展 Store 接口同步相关方法签名与结构体定义
│   │   ├── schema.go                            # [修改] 新增 sync_meta、sync_outbox、synced_blobs、sync_collection_links
│   │   ├── sync_outbox_helpers.go               # [新增] 绑定态探测、单调时间戳、Outbox 入队与基础绑定辅助
│   │   ├── items.go                             # [修改] 单调 updated_at、撞哈希关联迁移、拆分 MarkRemoteThumbReady
│   │   ├── collections.go                       # [修改] 单调 updated_at、sync_collection_links 镜像维护与入队
│   │   ├── maintenance.go                       # [修改] 自动淘汰不写 Outbox、物理清理保留未推墓碑
│   │   ├── sync_store.go                        # [新增] 账号绑定/退登记忆/重置、Outbox 批处理、ApplyRemoteBatch 对称合并
│   │   └── sync_store_test.go                   # [新增] 单调时钟、min(id1,id2) 防互删、延迟外键物化与快照对账单测
│   ├── history/
│   │   ├── service.go                           # [修改] EnsureItemBlobs 前置校验与 GetBytesContext 读取
│   │   ├── worker.go                            # [修改] 生成缩略图时计算并写入 preview_meta.thumbHash
│   │   └── service_test.go                      # [修改] 缩略图哈希与 EnsureItemBlobs 前置校验单测
│   ├── server/
│   │   ├── config/config.go                     # [新增] 服务端完整配置与 Admin CLI 轻量 DB 配置解析
│   │   ├── auth/
│   │   │   ├── auth.go                          # [新增] Argon2id 信号量限流哈希、HS256 JWT、吊销缓存与 Token 辅助
│   │   │   └── auth_test.go                     # [新增] 密码哈希限流、JWT 过期篡改与吊销缓存单测
│   │   ├── s3store/
│   │   │   ├── store.go                         # [新增] ObjectStore 接口、MinioStore 协议头自动解析双端点签名与内存模拟存储
│   │   │   └── store_test.go                    # [新增] URL 解析与内存模拟 S3 HTTP 预签名上传/下载/删除单测
│   │   ├── hub/
│   │   │   ├── hub.go                           # [新增] 按 userID/deviceID 管理的 WebSocket Poke 广播与踢线中心
│   │   │   └── hub_test.go                      # [新增] 多设备广播与精准踢设备断连单测
│   │   ├── repo/
│   │   │   ├── types.go                         # [新增] Repository 接口、领域实体与领域错误定义
│   │   │   ├── memrepo.go                       # [新增] 严格单用户互斥串行 seq + 深拷贝快照读的内存实现
│   │   │   ├── pgrepo.go                        # [新增] pgx/v5 PostgreSQL Schema、FOR UPDATE 与 REPEATABLE READ 实现
│   │   │   └── repo_test.go                     # [新增] 序列单调性、配额核算、LWW 冲突、孤儿 GC 与可选真 PG 测试
│   │   ├── api/
│   │   │   ├── server.go                        # [新增] Server 结构体、路由注册、即时吊销鉴权中间件与 JSON 响应辅助
│   │   │   ├── handlers_auth.go                 # [新增] 注册/登录/刷新/退登、设备列表改名吊销、Vault 初始化/改密/重置 Handler
│   │   │   ├── handlers_sync.go                 # [新增] Blob 预签名上传确认下载、Push/Changes 增量接口与 WS 握手 Handler
│   │   │   └── server_test.go                   # [新增] 注册策略、刷新轮换、踢设备重登恢复、配额拦截与增量游标单测
│   │   └── admin/
│   │       └── service.go                       # [新增] 邀请码与用户运维服务封装
│   ├── sync/
│   │   ├── client.go                            # [新增] 共享连接池 HTTP 客户端与 refreshMu 互斥自动续期
│   │   ├── blobs.go                             # [新增] DoChan 抗取消传染 singleflight 上传/下载、批量预签名与预取队列
│   │   ├── ws.go                                # [新增] Header 鉴权单连接 WebSocket 监听、401续期/403停机与退避重连
│   │   ├── engine.go                            # [新增] SyncEngine 对外门面、账号/保险库/设备管理、Keychain 与状态机
│   │   ├── worker.go                            # [新增] 单飞协调主循环、Pull/Push 编排、加解密打包、快照对账与实时接力
│   │   └── engine_e2e_test.go                   # [新增] 双客户端全链路并发同步与零流量浪费硬性计数验收测试
│   └── app/
│       ├── assets.go                            # [修改] /local-assets/blob/<key> 本地缺失时调用 EnsureBlob
│       ├── assets_test.go                       # [修改] 更新 mockWinCtrl 并补充按需穿透、粘贴前置拦截与同步绑定单测
│       ├── desktop.go                           # [修改] OpenSettingsTab、ConsumePendingSettingsTab、SetSyncController 与本地事件过滤唤醒
│       ├── desktop_internal_test.go             # [修改] OpenSettingsTab 与 ConsumePendingSettingsTab 单测
│       └── binding.go                           # [修改] SetSyncController、PasteItem 前置校验、UpdateConfig 保护同步字段及全套同步绑定
└── frontend/src/
    ├── types/models.ts                          # [修改] 同步状态、认证入参、账号切换校验与设备 DTO
    ├── api/bridge.ts                            # [修改] 绑定全部云同步与 OpenSettingsTab / ConsumePendingSettingsTab 方法
    ├── components/
    │   └── SyncSettingsPanel.vue                # [新增] 独立「云同步」设置面板组件（登录注册、保险库解锁重置、配额与设备管理）
    ├── views/
    │   ├── PopupView.vue                        # [修改] 非阻塞拉取同步状态、底部实时状态胶囊与一键直达云同步设置
    │   └── SettingsView.vue                     # [修改] 保持原 4 个标签名不变插入「云同步」标签，挂载 SyncSettingsPanel
    └── __tests__/
        ├── foundation.spec.ts                   # [修改] 同步更新 createMockAPI() 与 AppConfig 测试字面量通过 vue-tsc 严格检查
        ├── popup.spec.ts                        # [修改] 补充底部同步状态展示与跳转单测
        └── settings.spec.ts                     # [修改] 适配新增标签索引偏移并补充 SyncSettingsPanel 全四态交互单测
```

---

## Chunk 1: 零知识密码学原语与共享同步协议

### Task 1: 实现 `pkg/crypto`、`pkg/syncproto` 并扩展 `pkg/model`

**Files:**
- Modify: `go.mod`
- Modify: `go.sum`
- Modify: `pkg/model/types.go`
- Create: `pkg/crypto/vault.go`
- Create: `pkg/crypto/envelope.go`
- Create: `pkg/syncproto/types.go`
- Test: `pkg/crypto/crypto_test.go`

- [ ] **Step 1: 拉取密码学依赖 `golang.org/x/crypto`**

Run:
```bash
go get golang.org/x/crypto@latest
```
Expected: `go.mod` 与 `go.sum` 新增 `golang.org/x/crypto`（其余后续任务依赖在各自任务按需 `go get`，避免提前 `go mod tidy` 误删未引用模块）。

- [ ] **Step 2: 编写 `pkg/crypto/crypto_test.go` 失败单测**

Create `pkg/crypto/crypto_test.go`，覆盖设计规范第 3 节与 8.1.1 节全部密码学契约：
1. `TestVaultKey_WrapUnwrapRewrapAndBounds`：
   - 生成随机 `VaultKey` (32B) 与 `Salt` (32B)，验证 `WrapVaultKey` 产出 `73` 字节密文（`[0x01] || [24B nonce] || [48B sealed]`）；
   - 正确 `syncPassphrase` + 相同 `(userID, vaultEpoch)` 成功 `UnwrapVaultKey` 还原相同 32B `VaultKey`；
   - 错误密码、错误 `userID` 或错误 `vaultEpoch`（AAD 不匹配）均返回错误；
   - 修改同步主密码（生成新 Salt 重新 `WrapVaultKey`）解包后底层 `VaultKey` 完全不变；
   - 校验越界 `KDFParams`（如 `MemoryKB = 1024` 过低、`MemoryKB = 1024*1024` 过高、`Time = 0`、`Threads = 16`、`len(Salt) != 32`）均返回 `crypto.ErrInvalidVaultParams`。
2. `TestEntityEnvelope_GzipThresholdAndAAD`：
   - 短 JSON（`< 512B`）加密后第 2 字节 `flags == 0x00`，长重复文本 JSON（`4KB`）加密后 `flags == 0x01` 且密文长度显著小于明文长度；
   - 解密还原字节完全一致；篡改 `entityType`、`entityID`、`vaultEpoch` 或密文任一字节均解密失败。
3. `TestDeterministicBlob_ConvergentDedupAndTamperCheck`：
   - 同一 `KeyRing` 对相同 `(kind="blob", plainSHA, rawBytes)` 在两次不同调用（模拟设备 A 与设备 B）中派生出完全相同的 `blobID` 与完全相同的 `BlobCiphertext`（长度 `1 + len(rawBytes) + 16`）；
   - `kind="thumb"` 与 `kind="blob"` 即使明文相同也派生出不同的 `blobID` 与密文；
   - `DecryptBlob` 不仅校验 AEAD Tag 与 AAD，若传入的预期 `plainSHA256` 与解密后实际明文 SHA-256 不一致也必须拒绝返回错误。

- [ ] **Step 3: 运行单测确认编译失败**

Run: `go test ./pkg/crypto/... -v`
Expected: FAIL（包尚不存在）。

- [ ] **Step 4: 扩展 `pkg/model/types.go` 并实现 `pkg/crypto` 与 `pkg/syncproto`**

1. 在 `pkg/model/types.go` 末尾新增第 7.1 节定义的同步 DTO：
   - `SyncState` 常量：`SyncStateDisabled`, `SyncStateVaultLocked`, `SyncStateIdle`, `SyncStateSyncing`, `SyncStateOffline`, `SyncStateQuotaExceeded`, `SyncStateAuthExpired`
   - `SyncStatus`、`SyncAuthInput`、`SyncAccountSwitchCheck`、`DeviceInfo` 结构体（JSON tag 与设计规范 7.1 节逐字一致）。
2. 创建 `pkg/crypto/vault.go`：
   - 定义 `DefaultKDFParams = KDFParams{Time: 3, MemoryKB: 65536, Threads: 4}` 与测试专用 `FastTestKDFParams = KDFParams{Time: 1, MemoryKB: 16384, Threads: 1}`；
   - `ValidateKDFParams(salt []byte, p KDFParams) error`：校验 `len(salt)==32`, `1<=Time<=10`, `16384<=MemoryKB<=262144`, `1<=Threads<=8`；
   - `GenerateRandomBytes(n int) ([]byte, error)`、`GenerateVaultKey() ([]byte, error)`；
   - `WrapVaultKey` 与 `UnwrapVaultKey`（AAD = `"clipgear:vault:v1:" + userID + ":" + strconv.Itoa(epoch)`，首字节版本 `0x01`）；
   - `KeyRing` 内部持有 32B `vaultKey` 副本，以及通过 `hkdf.New(sha256.New, vaultKey, nil, info)` 预派生的：
     - `entityAEAD`（info = `"clipgear:entity-aead:v1"`，`chacha20poly1305.NewX`）
     - `blindHMACKey`（info = `"clipgear:blind-hmac:v1"`，32B）
   - 提供 `DeriveBlobID(kind, plainSHA256 string) string`（`hex(HMAC-SHA256(blindHMACKey, "blob-id:v1:"+kind+":"+plainSHA256))`）与 `DeriveBlobKeyAndNonce(kind, plainSHA256 string) (key []byte, nonce []byte, err error)`（info 分别为 `"clipgear:blob-key:v1:" + kind + ":" + plainSHA256` 32B 与 `"clipgear:blob-nonce:v1:" + kind + ":" + plainSHA256` 24B）。
3. 创建 `pkg/crypto/envelope.go`：
   - `SealEntity` / `OpenEntity`：`len(plainJSON) > 512` 时 Gzip 压缩置 `flags = 0x01`；格式 `[0x01][flags][24B random nonce][ciphertext]`；AAD = `"clipgear:entity:v1:" + userID + ":" + strconv.Itoa(epoch) + ":" + entityType + ":" + entityID`；解压限制 `io.LimitReader(gzReader, 32*1024*1024+1)`。
   - `EncryptBlob` / `DecryptBlob`：首字节 `0x01`，AAD `"clipgear:blob:v1:" + userID + ":" + strconv.Itoa(epoch) + ":" + kind + ":" + plainSHA256`，解密后强制核验 `sha256(plain) == expectedPlainSHA256`。
4. 创建 `pkg/syncproto/types.go`：
   - 定义全部错误码常量、实体类型与 Blob 类型常量；
   - 定义明文载荷结构：`ClipItemPayload`, `FormatPayload`, `CollectionPayload`, `CollectionItemPayload`；
   - 定义全部强类型请求/响应 DTO：`ErrorResponse`（含 `MissingBlobIDs []string`）、`RegisterRequest`, `LoginRequest`, `RefreshRequest`, `RefreshResponse`, `AuthResponse`, `RenameDeviceRequest`, `VaultMetadata`, `PutVaultRequest`, `ResetVaultRequest`, `PresignUploadItem`, `PresignUploadRequest`, `PresignUploadResultItem`, `PresignUploadResponse`, `ConfirmBlobsRequest`, `ConfirmBlobsResponse`, `PresignDownloadRequest`, `PresignDownloadResponse`, `PushEntityItem`, `PushRequest`, `SyncEntity`, `PushResponse`, `PullResponse`, `WSControlFrame`。

- [ ] **Step 5: 运行测试验证通过**

Run: `go test -race ./pkg/... -v`
Expected: PASS。

- [ ] **Step 6: 提交代码**

```bash
git add go.mod go.sum pkg/model/types.go pkg/crypto pkg/syncproto
git commit -m "feat: 实现零知识密码学原语包与同步协议模型"
```

---

## Chunk 2: 跨平台安全凭据存储、桌面配置与 Blob 按需穿透底座

### Task 2: 扩展同步配置并实现 macOS Keychain 安全凭据存储 (`internal/config`, `internal/platform`)

**Files:**
- Modify: `internal/config/manager.go`
- Modify: `internal/config/manager_test.go`
- Modify: `internal/platform/adapter.go`
- Modify: `internal/platform/mock.go`
- Modify: `internal/platform/darwin/bridge.h`
- Modify: `internal/platform/darwin/bridge.m`
- Create: `internal/platform/darwin/keychain.go`
- Modify: `internal/platform/darwin/darwin_test.go`

- [ ] **Step 1: 编写配置、账号键归一化与 Keychain 失败单测**

1. 在 `internal/config/manager_test.go` 增加对新增字段默认值与归一化的断言：`SyncEnabled=false`, `AutoRelayClipboard=false`, `AutoPrefetchMaxMB=2`（旧 JSON 缺失字段默认解码为 `2`，显式设为 `0` 保持 `0` 代表仅缩略图，`< 0` 修正为 `2`，`> 50` 钳制为 `50`；`DeviceName` 为空自动回填主机名）。
2. 在 `internal/platform/darwin/darwin_test.go` 新增：
   - `TestFormatCredentialAccount_Normalization`：验证 `"HTTPS://Clip.Example.com:8443/ "` + `"u1"` 归一化为 `"https://clip.example.com:8443|u1"`；
   - `TestDarwinAdapter_KeychainRoundtripAndDelete`：使用唯一测试账号键 `"https://test.clipgear.local|" + t.Name()`（`t.Cleanup` 确保清理），测试不存在返回 `platform.ErrSecretNotFound` -> `SetSecret` -> `GetSecret` 字节一致 -> 再次 `SetSecret` 覆盖更新成功 -> `DeleteSecret` 后再读返回 `platform.ErrSecretNotFound` -> 重复 `DeleteSecret` 幂等返回 `nil`。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/config/... ./internal/platform/... -v`
Expected: FAIL。

- [ ] **Step 3: 实现配置扩展、`CredentialStore` 接口、Mock 与 macOS Keychain 桥接**

1. 修改 `internal/config/manager.go`：
   - `AppConfig` 新增精确 JSON tag 字段：
     ```go
     SyncEnabled        bool   `json:"syncEnabled"`
     SyncServerURL      string `json:"syncServerUrl"`
     SyncUserID         string `json:"syncUserId"`
     SyncUsername       string `json:"syncUsername"`
     DeviceName         string `json:"deviceName"`
     AutoRelayClipboard bool   `json:"autoRelayClipboard"`
     AutoPrefetchMaxMB  int    `json:"autoPrefetchMaxMB"`
     ```
   - `DefaultConfig()` 设置 `AutoPrefetchMaxMB: 2` 与默认 `DeviceName`；`normalizeConfig` 钳制 `0 <= AutoPrefetchMaxMB <= 50`（`< 0` 置 `2`）。
2. 修改 `internal/platform/adapter.go`：
   - 定义 `var ErrSecretNotFound = errors.New("secret not found")`；
   - 定义 `CredentialStore` 接口与 `FormatCredentialAccount(serverURL, userID string) string`。
3. 修改 `internal/platform/mock.go`：在 `MockPlatform` 内增加 `secrets map[string][]byte`，实现 `CredentialStore` 并加编译期接口断言 `var _ CredentialStore = (*MockPlatform)(nil)`。
4. 修改 `internal/platform/darwin/bridge.h`、`bridge.m` 并新建 `keychain.go`：
   - `keychain.go` 声明 `#cgo LDFLAGS: -framework Security` 并加 `var _ platform.CredentialStore = (*Adapter)(nil)`；
   - **关键兼容性要求**：`go test` 未签名二进制与 Ad-hoc 签名的 `.app` 无 Apple Provisioning Profile，因此**严禁设置 `kSecUseDataProtectionKeychain`**，也不要在查询字典中传 `kSecAttrAccessible`（否则会报 `errSecMissingEntitlement -34018` 或 `errSecParam -50`）！直接使用 macOS 传统登录钥匙串（查询字典仅传 `kSecClass: kSecClassGenericPassword`, `kSecAttrService: @"com.sunshow.clipgear.sync"`, `kSecAttrAccount: nsAccount`）；
   - `bridge.m` 为非 ARC 模式（MRC）：`SecItemCopyMatching` 返回 `CFTypeRef result = NULL` 时，复制完 `CFDataGetBytePtr((CFDataRef)result)` 后**必须调用 `CFRelease(result)`** 防止内存泄漏，全程包裹 `@autoreleasepool`。

- [ ] **Step 4: 运行测试验证通过**

Run: `go test -race ./internal/config/... ./internal/platform/... -v`
Expected: PASS。

- [ ] **Step 5: 提交代码**

```bash
git add internal/config internal/platform
git commit -m "feat: 新增云同步配置项与 macOS Keychain 安全凭据存储"
```

### Task 3: 扩展 `internal/blob`、`internal/history` 与 `internal/app/assets.go` 支持缩略图直写与全类型大 Blob 透明按需穿透

**Files:**
- Modify: `internal/blob/manager.go`
- Modify: `internal/blob/manager_test.go`
- Modify: `internal/history/service.go`
- Modify: `internal/history/worker.go`
- Modify: `internal/history/service_test.go`
- Modify: `internal/app/assets.go`
- Modify: `internal/app/assets_test.go`

- [ ] **Step 1: 编写按需穿透与缩略图元数据单测**

1. 在 `internal/blob/manager_test.go` 新增 `TestBlobManager_PutThumbBytesAndEnsureBlobRemoteProvider`：
   - 验证 `PutThumbBytes(imageHash, thumbPNG)` 原子写入 `ThumbPath(imageHash)` 且文件可读；
   - 注册 Mock `RemoteBlobProvider`：首次对本地缺失的 `sha256Hex` 调用 `GetBytesContext(ctx, sha256Hex)` 触发远端拉取并落盘；远端返回数据的 SHA-256 不匹配时拒绝落盘并返回错误；拉取落盘后第二次调用直接读本地磁盘（远端调用次数保持为 `1`）。
2. 在 `internal/app/assets_test.go` 新增测试：请求 `GET /local-assets/blob/<validHash>` 本地缺失但 `RemoteBlobProvider` 可拉取时返回 `200 OK` + `immutable` 缓存头；远端拉取失败返回 `404`。
3. 在 `internal/history/service_test.go` 新增测试：
   - 本地采集图片生成缩略图后，`preview_meta` 中包含非空 64 位 `"thumbHash"`；
   - `EnsureItemBlobs(ctx, itemID, mode)`：`PastePlainText` 模式无需拉取原图直接成功；`PasteOriginal` 外部 `BlobHash` 缺失但远端可拉取时自动拉回并成功粘贴；远端拉取失败时返回错误且不触发 `WriteFormats` 或 `RestoreFocusAndPaste`。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/blob/... ./internal/history/... ./internal/app/... -v`
Expected: FAIL。

- [ ] **Step 3: 实现 `blob` 按需拉取、`history` 缩略图哈希与前置校验及 `assets` 穿透**

1. 修改 `internal/blob/manager.go`：
   - 定义 `type RemoteBlobProvider interface { FetchBlob(ctx context.Context, plainSHA256 string) ([]byte, error) }` 及 `RemoteBlobProviderFunc`；
   - `Manager` 接口新增：`PutThumbBytes(imageBlobHash string, pngBytes []byte) error`、`SetRemoteProvider(p RemoteBlobProvider)`、`EnsureBlob(ctx context.Context, sha256Hex string) error`、`GetBytesContext(ctx context.Context, sha256Hex string) ([]byte, error)`；
   - `FSManager` 用 `sync.RWMutex` 保护 `remote RemoteBlobProvider`；`EnsureBlob` 先 `os.Stat` 本地文件，缺失且 `remote != nil` 时调用 `remote.FetchBlob(ctx, sha256Hex)`，校验 `sha256(data) == sha256Hex` 后调 `putWithHash` 原子落盘。
2. 修改 `internal/history/worker.go` 与 `internal/history/service.go`：
   - `processThumbJob`（以及 `Ingest` 命中已有磁盘缩略图分支）读取缩略图文件计算 `sha256` hex 写入 `metaMap["thumbHash"]`；
   - `Service` 接口新增 `EnsureItemBlobs(ctx context.Context, id string, mode model.PasteMode) error`；
   - `readFormatBytes(ctx context.Context, f store.FormatRecord)` 内部改调 `s.blobs.GetBytesContext(ctx, f.BlobHash)`。
3. 修改 `internal/app/assets.go`：`case "blob":` 当本地 `os.Stat(p)` 未命中时先调用 `blobs.EnsureBlob(r.Context(), key)`，成功则继续 `http.ServeFile`。

- [ ] **Step 4: 运行测试验证通过**

Run: `go test -race ./internal/blob/... ./internal/history/... ./internal/app/... -v`
Expected: PASS。

- [ ] **Step 5: 提交代码**

```bash
git add internal/blob internal/history internal/app/assets.go internal/app/assets_test.go
git commit -m "feat: 支持缩略图哈希记录与全类型大对象透明按需拉取"
```

---

## Chunk 3: 本地 SQLite 同步仓储、单调时钟与对称冲突消解

### Task 4: 升级本地 Schema、单调 `updated_at`、基础账号绑定与绑定门控 `sync_outbox` 入队 (`internal/store`)

**Files:**
- Modify: `internal/store/schema.go`
- Modify: `internal/store/db.go`
- Create: `internal/store/sync_outbox_helpers.go`
- Modify: `internal/store/items.go`
- Modify: `internal/store/collections.go`
- Modify: `internal/store/maintenance.go`
- Test: `internal/store/sync_store_test.go`

- [ ] **Step 1: 编写单调时钟、绑定门控与本地维护隔离单测**

Create `internal/store/sync_store_test.go`（第一批可独立编译运行的用例）：
1. `TestOutbox_GatedWhenUnbound_AndEnabledWhenBound`：
   - 未绑定账号时执行 `UpsertClipItem`、`SetPinned`、`CreateCollection`、`SetItemCollections`、`SoftDeleteItem`，验证 `CountOutbox(ctx) == 0`；
   - 调用 `BindSyncAccount(ctx, "https://s1.example.com", "u1", "alice", "dev-a", 1, nowMs)` 后，既有存活文本/图片与收藏夹及关联自动扫描入队，而 `TypeFile` 与 `dev.clipgear.benchmark` 条目（及针对它们的 `SetItemCollections`）**绝不入队**。
2. `TestMonotonicUpdatedAt_ClockRollbackAndEditCollisionOutbox`：
   - 条目在 `t = 5000` 入库，随后传入回拨时钟 `nowMs = 4000` 调用 `SetPinned` / `TouchCopiedAt` / `UpdateItemText` / `SoftDeleteItem`，验证库中 `updated_at` 严格单调递增（`5001, 5002, ...`）；
   - `UpdateItemText` 撞上另一条存活记录 `conflictID`（且 `conflictID` 原本关联了收藏夹 `col1`）时，验证 `conflictID` 墓碑、主存活 `id`、解除旧关联 `col1:conflictID` 与新增关联 `col1:id` 同步更新进 `sync_collection_links` 并全部写入 `sync_outbox`。
3. `TestRetentionPurge_DoesNotQueueOutbox_AndPreservesUnsyncedTombstones`：
   - 绑定态下调用 `RunRetentionAndPurge` 按 `maxItems=1` 淘汰旧记录，验证被淘汰记录**未写入** `sync_outbox`；
   - 用户主动调用 `SoftDeleteItem` 删除某记录（已在 `sync_outbox` 中），即使 `deleted_at` 早于 7 天清理线，`RunRetentionAndPurge` 也不会物理删除该墓碑行；待调用 `AckOutboxItem(ctx, seq, "clip_item", id)` 移除出队后，再次 `RunRetentionAndPurge` 才将其物理清理。
4. `TestMarkRemoteThumbReady_DoesNotQueueOutboxOrBumpUpdatedAt`：
   - 调用 `MarkRemoteThumbReady(ctx, itemID)` 后，`preview_meta.thumbReady` 变为 `true`，但 `updated_at` 不变且 `sync_outbox` 不新增记录。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/store/... -run "TestOutbox_|TestMonotonicUpdatedAt_|TestRetentionPurge_DoesNotQueue|TestMarkRemoteThumbReady" -v`
Expected: FAIL。

- [ ] **Step 3: 实现 Schema 扩展、基础绑定辅助、单调时钟更新与自动入队**

1. 在 `internal/store/schema.go` 追加幂等建表语句：`sync_meta`、`sync_outbox`、`synced_blobs`、`sync_collection_links`（字段与设计规范 6.2 节完全一致；同时在 `collections` 表通过幂等检查或初始化补齐 `origin_device_id` 读取能力，或在绑定态下从 `sync_meta` 读取 `bound_device_id`）。
2. 新建 `internal/store/sync_outbox_helpers.go`（同时将 `SyncBinding`、`BindSyncAccount`、`GetSyncBinding`、`CountOutbox`、`AckOutboxItem` 在本文件或 `db.go` 注册）：
   - `SyncBinding` 结构体：`BoundServerURL`, `BoundUserID`, `BoundUsername`, `BoundDeviceID`, `LastBoundServerURL`, `LastBoundUserID`, `LastBoundUsername`, `VaultEpoch`, `LastPulledSeq`, `LastSyncAt`, `InitialSyncDone`；
   - `BindSyncAccount(ctx, serverURL, userID, username, deviceID string, epoch int, nowMs int64) error`：事务内同时写入当前 `bound_*` 与历史记忆 `last_bound_*`，并将本机全部可同步存活 `clip_items`、`collections` 与 `collection_items`（同步镜像写入 `sync_collection_links` 设 `origin_device_id = deviceID`）批量写入 `sync_outbox`；
   - `getSyncBoundDeviceTx(ctx, tx) (bound bool, deviceID string)`：读取 `bound_user_id` 与 `bound_device_id`；
   - `isSyncableItem(primaryType string, sourceAppID string) bool`；
   - `enqueueOutboxTx(ctx, tx, entityType, entityID string, queuedAt int64) error`；
   - `AckOutboxItem(ctx, seq int64, entityType, entityID string) error`：`DELETE FROM sync_outbox WHERE seq = ? AND entity_type = ? AND entity_id = ?`。
3. 更新 `items.go`、`collections.go`、`maintenance.go`（**保持既有 `Store` 方法签名 100% 不变**，不破坏 `internal/history` 及既有单测）：
   - 所有本地修改方法在写事务内先查旧 `updated_at` 计算 `nextTs = max(nowMs, prevUpdated + 1)`（且 `UpsertClipItem` 命中已有记录时同步更新 `device_id = rec.DeviceID`，保证重新复制远端记录时刷新本机 `MaxLocalDeviceCopiedAt`）；
   - `UpdateItemText` 撞哈希迁移 `conflictID -> id` 的收藏夹关联时，在绑定态下同步在 `sync_collection_links` 将 `(colID, conflictID)` 置 `deleted_at = nextTs`、将 `(colID, id)` 置存活，并把 `id`、`conflictID` 及所有受影响的 `colID:itemID` 入队 `sync_outbox`；
   - 新增 `MarkRemoteThumbReady(ctx context.Context, itemID string) error`（仅解析修改 `preview_meta` 置 `"thumbReady": true`，不改 `updated_at`、不写 `sync_outbox`）；
   - `SetItemCollections` 与 `DeleteCollection` 在绑定态且条目可同步时同步维护 `sync_collection_links`（使用 `bound_device_id`）并入队 `sync_outbox`；
   - `ClearUnprotectedHistory` 在绑定态下将软删除的可同步条目 ID 批量入队 `sync_outbox`；
   - `RunRetentionAndPurge` 不写 `sync_outbox`，物理清理 `DELETE FROM clip_items` 增加 `AND NOT EXISTS (SELECT 1 FROM sync_outbox o WHERE o.entity_type = 'clip_item' AND o.entity_id = clip_items.id)`。

- [ ] **Step 4: 运行 `internal/store` 全量测试确认全部通过**

Run: `go test -race ./internal/store/... -v`
Expected: PASS。

- [ ] **Step 5: 提交代码**

```bash
git add internal/store
git commit -m "feat: 实现本地同步辅助表、单调时钟与绑定门控 Outbox 入队"
```

### Task 5: 实现 `internal/store/sync_store.go`（退登记忆、Epoch 迁移、Outbox 批读取、`ApplyRemoteBatch` 对称合并与快照对账）

**Files:**
- Modify: `internal/store/db.go`
- Create: `internal/store/sync_store.go`
- Modify: `internal/store/sync_store_test.go`

- [ ] **Step 1: 编写对称冲突合并、外键延迟物化、退登防串扰与快照对账失败单测**

在 `internal/store/sync_store_test.go` 新增（方法名严格统一）：
1. `TestApplyRemoteBatch_SymmetricHashCollision_NoMutualAnnihilation`：
   - 创建两个独立 SQLite 实例 `storeA` 与 `storeB` 均绑定同一账号，各自离线插入内容完全相同的文本 `"shared-secret"`（设 `idA < idB`，且 `storeB` 将 `idB` 置顶并加入收藏夹 `col1`）；
   - `storeA` 合入远端 `idB`，`storeB` 合入远端 `idA`：
     - 验证 `storeA` 与 `storeB` 最终均**唯一存活 `idA`**（不触发 `idx_clip_items_active_hash` 唯一约束错误），且两侧 `IsPinned == true`、`col1` 关联均迁移保留在 `idA` 上；
     - 验证 `storeA`（原本无 `idB` 行）在 `clip_items` 中补插了 `idB` 的软删除墓碑行且调用 `ListOutboxCandidates` 能读出 `idB` 的完整墓碑候选（`DeletedAt != nil`）供上推清理云端冗余！
2. `TestApplyRemoteBatch_DeferredCollectionLinks_OutOfOrderPages`：
   - 第 1 页先调用 `ApplyRemoteBatch` 传入 `collection_item(colX, itemY)`（此时本地既无 `colX` 也无 `itemY`），验证不报外键错误；
   - 第 2 页传入 `collection(colX)`，第 3 页传入 `clip_item(itemY)`，验证第 3 页提交后 `ListCollections` 中 `colX.ItemCount == 1` 且 `GetItemByID(itemY).CollectionIDs` 包含 `colX`；
   - 同时验证不同 ID 但同名的远端收藏夹按 `(CreatedAt, ID)` 对称重命名为 `"常用命令"` 与 `"常用命令 (2)"`。
3. `TestReconcileFullSnapshot_ResetRequired`：
   - 模拟 60 天超期快照对账：本地有旧已同步记录 `oldDeletedRemotely`（`created_at < lastSyncAt` 且不在 Outbox）、旧孤儿关联（`added_at < lastSyncAt`）、本地离线新建待推记录 `offlineNew`（在 Outbox 中）、本地 `TypeFile` 记录 `localFile`；
   - 调用 `FinalizeSnapshotReconciliation` 后，`oldDeletedRemotely` 与旧孤儿关联被本地清理（且不入队 Outbox），而 `offlineNew` 与 `localFile` 完好保留。
4. `TestLogoutRetainsLastBoundAccount_EpochMigration_AndAccountSwitchReset`：
   - 调用 `ClearSyncBinding(ctx)`（退出登录）后，`BoundUserID` 清空且后续写入不再进 `sync_outbox`，但 `LastBoundServerURL` / `LastBoundUserID` / `LastBoundUsername` 依然保留，供切换不同账号时检测拦截！
   - 验证 `ResetForNewVaultEpoch` 清空 `synced_blobs`、归零 `last_pulled_seq` 并将全部存活可同步实体重新入队 `sync_outbox`；
   - 验证 `ResetLocalDataForAccountSwitch` 清空本地旧账号的 `clip_items`、`collections`、`collection_items` 与同步表。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/store/... -run "TestApplyRemoteBatch_|TestReconcileFullSnapshot_|TestLogoutRetainsLastBoundAccount_" -v`
Expected: FAIL。

- [ ] **Step 3: 实现 `internal/store/sync_store.go` 并导出明确结构体契约**

1. 在 `internal/store/db.go` 导出清晰的数据结构与 `Store` 接口签名（供 Task 9 直接消费）：
   - `OutboxCandidate`：`Seq int64`, `EntityType string`, `EntityID string`, `UpdatedAt int64`, `DeletedAt *int64`, `ClipPayload *syncproto.ClipItemPayload`, `ColPayload *syncproto.CollectionPayload`, `LinkPayload *syncproto.CollectionItemPayload`
   - `RemoteDecodedEntity`：`ServerSeq int64`, `EntityType string`, `EntityID string`, `ClientUpdatedAt int64`, `DeletedAt *int64`, `OriginDeviceID string`, `Clip *syncproto.ClipItemPayload`, `Col *syncproto.CollectionPayload`, `Link *syncproto.CollectionItemPayload`
   - `RemoteBatchInput`：`LocalDeviceID string`, `VaultEpoch int`, `NowMs int64`, `Entities []RemoteDecodedEntity`
   - `PendingThumbDownload`：`ItemID string`, `ImageBlobHash string`, `ThumbPlainSHA string`, `ThumbBlobID string`
   - `PendingBlobPrefetch`：`PlainBlobSHA string`, `RemoteBlobID string`, `ByteSize int64`
   - `RelayCandidate`：`ItemID string`, `OriginDeviceID string`, `PrevLocalCopiedAt int64`, `RemoteCopiedAt int64`
   - `ApplyRemoteResult`：`Changed bool`, `Thumbs []PendingThumbDownload`, `Prefetches []PendingBlobPrefetch`, `LatestRelay *RelayCandidate`
2. 在 `internal/store/sync_store.go` 实现：
   - `ClearSyncBinding(ctx)`：清空活跃 `bound_user_id` 与 `sync_outbox`（保留 `last_bound_*` 供下次登录切换账号检测）；
   - `ResetLocalDataForAccountSwitch(ctx)`、`ResetForNewVaultEpoch(ctx, newEpoch int, nowMs int64)`、`SetSyncCursor(ctx, pulledSeq int64, syncAtMs int64, initialDone bool)`、`MaxLocalDeviceCopiedAt(ctx, localDeviceID string) (int64, error)`；
   - `ListOutboxCandidates(ctx, limit int, nowMs int64)`（对 `thumbReady == false && nowMs - createdAt < 3000` 的新图片暂时跳过等待缩略图完成）、`FilterUnsyncedBlobs`、`MarkBlobsSynced`、`UnmarkBlobsSynced`；
   - `ApplyRemoteBatch` 与 `FinalizeSnapshotReconciliation`（对 `sync_collection_links` 检查 `added_at < prevLastSyncAt` 并在提交前同步清理 `collection_items` 物化表）。

- [ ] **Step 4: 运行全量存储测试验证通过**

Run: `go test -race ./internal/store/... -v`
Expected: PASS。

- [ ] **Step 5: 提交代码**

```bash
git add internal/store
git commit -m "feat: 实现本地同步生命周期、对称冲突合并与延迟外键物化"
```

---

## Chunk 4: 自托管多用户同步服务端 (`internal/server`, `cmd/server`, `deploy`)

### Task 6: 实现服务端配置、并发限流鉴权模块、双端点 S3 存储与 WebSocket 广播中心 (`internal/server/{config,auth,s3store,hub}`)

**Files:**
- Modify: `go.mod`
- Modify: `go.sum`
- Create: `internal/server/config/config.go`
- Create: `internal/server/auth/auth.go`
- Create: `internal/server/auth/auth_test.go`
- Create: `internal/server/s3store/store.go`
- Create: `internal/server/s3store/store_test.go`
- Create: `internal/server/hub/hub.go`
- Create: `internal/server/hub/hub_test.go`

- [ ] **Step 1: 拉取 S3 与 WebSocket 依赖**

Run:
```bash
go get github.com/minio/minio-go/v7@latest github.com/coder/websocket@latest
```
Expected: `go.mod` 更新成功，退出码为 0。

- [ ] **Step 2: 编写 `auth`、`s3store` 与 `hub` 失败单测**

1. `internal/server/auth/auth_test.go`：
   - 验证 `HashPassword` / `VerifyPassword` 正确密码通过、错误密码拒绝；当信号量容量设为 `2` 且并发阻塞超时时返回 `auth.ErrBusy`；
   - 验证 `SignAccessToken` / `ParseAccessToken`（HS256 JWT，校验 `alg=="HS256"`、过期 `exp`、篡改签名拒绝）；
   - 验证 `DeviceStatusCache`（TTL `30s`，调用 `InvalidateDevice` / `InvalidateUser` 立即失效缓存）。
2. `internal/server/s3store/store_test.go`：
   - 验证 `ParseS3Endpoint` 正确兼容无协议头（`"localhost:9000"` + `defaultSSL=false` -> `host="localhost:9000", secure=false`）与带协议头（`"https://rustfs.example.com/"` -> `host="rustfs.example.com", secure=true`）两种格式，防止 `minio.New` 报 invalid endpoint 错误；
   - 测试内置 `MemoryObjectStore`（自带 `httptest.Server` 提供真实 HTTP `PUT` / `GET` 预签名端点并暴露 `PutRequests()` / `GetRequests()` 原子计数）：`PresignPut` 上传 -> `StatObject` 返回精确大小 -> `PresignGet` 下载一致 -> `RemoveObjects` 删除后 `StatObject` 返回 `ErrObjectNotFound`。
3. `internal/server/hub/hub_test.go`：
   - 同一用户 `devA`、`devB` 与另一用户 `devC` 连接 WebSocket：`BroadcastPoke(user1, 42, "devA")` 仅推给 `user1`；`DisconnectDevice(user1, "devB", "device_revoked")` 发送 `device_revoked` 帧并立即断开 `devB`，`devA` 保持在线。

- [ ] **Step 3: 运行测试确认失败**

Run: `go test ./internal/server/... -v`
Expected: FAIL。

- [ ] **Step 4: 实现 `config`、`auth`、`s3store` 与 `hub`**

1. `internal/server/config/config.go`：
   - `LoadServeConfig()`：解析并严格校验设计规范 5.1 节全部环境变量（`DATABASE_URL`, `JWT_SECRET >= 32B`, `S3_*`, `REGISTRATION_MODE` 等）；
   - `LoadAdminConfig()`：**仅要求 `DATABASE_URL`**（及可选 `DEFAULT_USER_QUOTA_MB`），方便宿主机运维执行 `clipgear-server admin ...` 时无需配置虚拟的 `S3_*` 或 `JWT_SECRET`！
2. `internal/server/auth/auth.go`：容量 `4` 信号量限流 `Argon2id`、HS256 JWT、SHA-256 `HashRefreshToken` 与 30s TTL `DeviceStatusCache`。
3. `internal/server/s3store/store.go`：
   - 实现 `ParseS3Endpoint(raw string, fallbackSSL bool) (hostPort string, useSSL bool, err error)` 自动剥离可选的 `http://` / `https://` 与尾部斜杠后再传给 `minio.New`；
   - 实现 `MinioStore`（双客户端支持 `S3_ENDPOINT` 内网操作与 `S3_PUBLIC_ENDPOINT` 公网离线预签名）与测试 `MemoryObjectStore`（支持可选下载延迟注入以便压测并发重叠）。
4. `internal/server/hub/hub.go`：基于 `github.com/coder/websocket` 实现连接注册、30s Ping 保活、`BroadcastPoke`、`BroadcastVaultReset` 与 `DisconnectDevice`。

- [ ] **Step 5: 运行测试验证通过**

Run: `go test -race ./internal/server/... -v`
Expected: PASS。

- [ ] **Step 6: 提交代码**

```bash
git add go.mod go.sum internal/server/config internal/server/auth internal/server/s3store internal/server/hub
git commit -m "feat: 实现同步服务端配置、限流鉴权、S3对象存储与WebSocket广播中心"
```

### Task 7: 实现服务端仓储层接口、内存仓储与 PostgreSQL 强一致实现 (`internal/server/repo`)

**Files:**
- Modify: `go.mod`
- Modify: `go.sum`
- Create: `internal/server/repo/types.go`
- Create: `internal/server/repo/memrepo.go`
- Create: `internal/server/repo/pgrepo.go`
- Test: `internal/server/repo/repo_test.go`

- [ ] **Step 1: 拉取 PostgreSQL 驱动 `github.com/jackc/pgx/v5`**

Run:
```bash
go get github.com/jackc/pgx/v5@latest
```
Expected: `go.mod` 更新成功，退出码为 0。

- [ ] **Step 2: 编写仓储层一致性、配额锁与 GC 失败单测**

Create `internal/server/repo/repo_test.go`（编写通用契约测试套件 `runRepoComplianceSuite(t, r)`，默认对 `MemoryRepo` 执行；若设置了 `TEST_DATABASE_URL` 则自动对真实 `PostgresRepo` 执行同一套测试）：
1. 邀请码原子扣减与超次/过期拦截、用户名唯一约束、设备注册/轮换/吊销、被踢设备凭密码重新登录自动清除 `revoked_at` 恢复激活、`ListActiveDevices` 严格过滤 `revoked_at IS NULL`；
2. 并发多协程对同一用户调用 `PushEntities`：`server_seq` 严格无空洞单调递增，低版本条目进入 `PushResult.Conflicts` 内联返回；
3. `PullChanges`：验证 `after_seq > 0` 带 `excludeDeviceID` 过滤本机变更且返回 0 条时 `NextSeq` 仍推进至快照 `high_seq`；`vaultEpoch` 不匹配返回 `ErrVaultEpochMismatch`；`after_seq < min_retained_seq` 返回 `ResetRequired: true`；
4. 配额与 Blob 生命周期：`PrepareBlobUploads` 命中 `ready` 返回 `Exists: true` 并刷新 `updated_at`；未过期同参数 `pending` 复用 `s3_key`；超配额报 `ErrQuotaExceeded`；`ConfirmBlobUploads` 幂等累加 `used_bytes`；`RunGarbageCollection` 回收 24h 无引用 `ready` Blob 归还 `used_bytes`、清理 2h 超时 `pending`、清理孤儿 `collection_item` 并推进 `min_retained_seq`。

- [ ] **Step 3: 运行测试确认失败**

Run: `go test ./internal/server/repo/... -v`
Expected: FAIL。

- [ ] **Step 4: 实现 `types.go`、`memrepo.go` 与 `pgrepo.go`**

1. `internal/server/repo/types.go`：定义 `Repository` 接口与领域错误。
2. `internal/server/repo/memrepo.go`：单用户串行锁 + 深拷贝切片精确实现与 PostgreSQL 等价的事务语义。
3. `internal/server/repo/pgrepo.go`：基于 `pgxpool` 实现 5.2 节完整 DDL、用户行级 `SELECT ... FOR UPDATE` 锁与 `pgx.RepeatableRead` 只读快照分页查询。

- [ ] **Step 5: 运行测试验证通过**

Run: `go test -race ./internal/server/repo/... -v`
Expected: PASS。

- [ ] **Step 6: 提交代码**

```bash
git add go.mod go.sum internal/server/repo
git commit -m "feat: 实现服务端仓储接口、PostgreSQL 强一致事务与内存仓储"
```

### Task 8: 实现服务端模块化 HTTP/WS API、Admin CLI、二进制入口与容器化部署 (`internal/server/{api,admin}`, `cmd/server`, `deploy`)

**Files:**
- Create: `internal/server/api/server.go`
- Create: `internal/server/api/handlers_auth.go`
- Create: `internal/server/api/handlers_sync.go`
- Create: `internal/server/api/server_test.go`
- Create: `internal/server/admin/service.go`
- Create: `cmd/server/main.go`
- Create: `cmd/server/main_test.go`
- Create: `deploy/Dockerfile`
- Create: `deploy/docker-compose.yml`

- [ ] **Step 1: 编写 API 全路由与 Admin CLI 失败单测**

1. `internal/server/api/server_test.go`：
   - 测试 `closed` / `invite_code` / `open` 三种注册模式及 `auth.ErrBusy -> 503 ERR_AUTH_BUSY`；
   - 测试登录、`RefreshToken` 轮换、列出未吊销设备、改名、踢掉设备 B 后 B 持未过期 `AccessToken` 立即收到 `403 ERR_DEVICE_REVOKED`，随后 B 重新调用 `POST /api/v1/auth/login` 立即刷新缓存恢复正常访问（不会残留 30s 误拦截！）；
   - 测试 `PUT / POST /api/v1/vault*` 对越界 `KDFParams` 的 `400` 拦截、乐观锁冲突 `409` 与 WebSocket `vault_reset` 广播；
   - 测试 `presign-upload` 拦截非法非 64 位 hex `blobId`（防 `blobId[:2]` 切片越界 panic）、`confirm` 校验 `StatObject` 大小不符返回 `400 ERR_BLOB_SIZE_MISMATCH` 并删异常 S3 对象、Push 未确认 Blob 返回 `400 ERR_MISSING_BLOB`（带 `missingBlobIds`）及正常 Push 广播 `poke`。
2. `cmd/server/main_test.go`：测试 `runAdminCLI` 的 `invite create`、`user create`、`user list`、`user set-quota`、`user disable` 子命令。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/server/api/... ./cmd/server/... -v`
Expected: FAIL。

- [ ] **Step 3: 按职责拆分实现 `api` 三文件、`admin`、`cmd/server/main.go` 与 `deploy/`**

1. 将 `internal/server/api/` 拆分为三个职责清晰的文件（每文件约 250~300 行）：
   - `server.go`：`Server` 结构体、路由挂载、请求体上限保护、JWT + `DeviceStatusCache` 即时吊销校验中间件、统一 JSON/错误编码辅助；
   - `handlers_auth.go`：注册/登录（**成功后主动调用 `cache.InvalidateDevice(userID, deviceID)` 清除可能残留的旧吊销缓存**）、刷新、退登、设备列表/改名/踢下线、Vault 获取/更新/重置（调用 `crypto.ValidateKDFParams` 校验边界）；
   - `handlers_sync.go`：校验 `blobId` 为 64 位小写 hex、预签名上传/确认/下载、增量 Push/Changes 与 WebSocket 握手。
2. 实现 `internal/server/admin/service.go` 与 `cmd/server/main.go`（`admin` 分支使用 `config.LoadAdminConfig()` 仅需 `DATABASE_URL`）。
3. 创建 `deploy/Dockerfile`（运行阶段使用 `alpine:3.21` 并 `apk add --no-cache ca-certificates tzdata` 支持 HTTPS S3 与时区）与 `deploy/docker-compose.yml`。

- [ ] **Step 4: 运行测试并验证 `CGO_ENABLED=0` 静态构建通过**

Run: `go test -race ./internal/server/... ./cmd/server/... -v && CGO_ENABLED=0 go build -o /tmp/clipgear-server-check ./cmd/server && rm -f /tmp/clipgear-server-check`
Expected: PASS。

- [ ] **Step 5: 提交代码**

```bash
git add internal/server/api internal/server/admin cmd/server deploy
git commit -m "feat: 完成自托管同步服务端 API、运维 CLI 与 Docker 部署编排"
```

---

## Chunk 5: 桌面客户端同步引擎与全链路双机防浪费集成验证

### Task 9: 实现桌面同步引擎 (`internal/sync`) 与双设备零流量浪费端到端集成测试

**Files:**
- Modify: `go.mod`
- Modify: `go.sum`
- Create: `internal/sync/client.go`
- Create: `internal/sync/ws.go`
- Create: `internal/sync/blobs.go`
- Create: `internal/sync/engine.go`
- Create: `internal/sync/worker.go`
- Test: `internal/sync/engine_e2e_test.go`

- [ ] **Step 1: 拉取并发单飞依赖 `golang.org/x/sync`**

Run:
```bash
go get golang.org/x/sync@latest
```
Expected: `go.mod` 更新成功，退出码为 0。

- [ ] **Step 2: 编写双设备全链路并发与零浪费硬性计数集成测试 (`engine_e2e_test.go`)**

Create `internal/sync/engine_e2e_test.go`，搭建真实 `api.Server` + `MemoryRepo` + `s3store.MemoryObjectStore` + 两个完整桌面客户端实例（Client A 与 Client B，通过 `sync.WithKDFParams(crypto.FastTestKDFParams)` 加速 KDF）：
1. `TestSyncE2E_DualPasswordVault_AllFormats_LazyLargeBlob_AndZeroWasteCounters`：
   - A 注册并初始化保险库 -> B 登录并输入正确同步主密码解锁；
   - A 复制纯文本、`> 20KB` 富文本、链接、颜色、图片并创建收藏夹关联 -> B 通过 WebSocket `poke` 自动拉齐全部记录与缩略图（`ThumbPath(imgHash)` 存在），断言 **A 收到自身 `poke` 触发的回显下载实体数为 `0`**；
   - A 断网模拟下对同一记录连续编辑 5 次、置顶切换 2 次，恢复后断言该 `entityId` 仅推送 **`1` 次**；
   - B 再次复制与 A 完全相同的 PNG 图片，断言底层 `s3Store.PutRequests()` **增量为 `0`**（命中 `exists: true` 秒传）；
   - 设置 `AutoPrefetchMaxMB = 0`，A 复制新图同步至 B，在 B 上并发启动 5 个协程调用 `blobsB.GetBytesContext` 并在第 1 个协程启动 5ms 后取消其 `ctx`，断言其余 4 个协程**全部成功返回原图**且底层 `s3Store.GetRequests()` 对该原图计数**严格等于 `1`**（抗取消传染 `singleflight`）；
   - A 与 B 离线同时复制 `"offline-identical-text"` 后同时上线完成同步，断言双端最终均存活同一个 `min(idA, idB)` 记录而非互删；
   - 模拟服务端清理未引用 `sync_blobs` 后客户端重推遇到 `400 ERR_MISSING_BLOB`，验证自动清除本地 `synced_blobs` 补传自愈成功。
2. `TestSyncE2E_QuotaCircuitBreaker_DeviceRevoke_VaultReset_AccountSwitch_AndAutoRelay`：
   - 开启 B 的 `AutoRelayClipboard = true`：A 复制新文本 `"relay-now"`，B 自动带 `MarkSelfWrite == true` 写入系统剪贴板；随后 A 仅对该记录点 `SetPinned(true)`，B **不重复覆写剪贴板**；
   - 配额调低触发 `413 ERR_QUOTA_EXCEEDED` 后 A 立即熔断进入 `SyncStateQuotaExceeded`，零死循环刷接口；调高配额后手动 `TriggerSyncNow` 恢复；
   - A 踢掉设备 B 后，B 毫秒级进入 `SyncStateAuthExpired` 停止重连；
   - A 执行 `Logout()` 后尝试登录另一账号 `bob`：`CheckAccountSwitch` 返回 `NeedsConfirm: true, BoundUsername: "alice"`；未传 `ClearLocalOnSwitch: true` 时 `Login` 拒绝合并；传 `ClearLocalOnSwitch: true` 时清空本地旧历史与孤儿 Blob 后干净登录 `bob`；
   - 重置保险库 `ResetVault` 递增 `vaultEpoch` 并将本地存活历史以新密钥完整重新上云。

- [ ] **Step 3: 运行测试确认失败**

Run: `go test ./internal/sync/... -v`
Expected: FAIL。

- [ ] **Step 4: 按职责拆分实现 `internal/sync` 五文件 (`client.go`, `ws.go`, `blobs.go`, `engine.go`, `worker.go`)**

1. `internal/sync/client.go`：共享 HTTP/2 Keep-Alive `*http.Client`、`refreshMu sync.Mutex` 单飞刷新 `RefreshToken` 并持久化 Keychain、结构化 `*APIError`。
2. `internal/sync/ws.go`：通过 `websocket.DialOptions{HTTPHeader: Authorization}` 握手；若握手遇 `401` 触发一次互斥刷新重试，遇 `403 ERR_DEVICE_REVOKED` 立即切 `SyncStateAuthExpired` 停止退避重试，正常断线走抖动指数退避（`1s -> 60s`）。
3. `internal/sync/blobs.go`：`BlobTransferManager` 实现抗取消传染 `downloadFlight.DoChan`（内部独立 `60s` 引擎上下文）、`uploadFlight`、批量预签名与单协程低优 `<= AutoPrefetchMaxMB` 预取队列。
4. `internal/sync/engine.go`（约 350 行，对外门面与会话/保险库管理）：
   - 构造函数：`NewEngine(cfgMgr config.Manager, st store.Store, blobs blob.Manager, creds platform.CredentialStore, clipboard platform.ClipboardProvider, events history.EventEmitter, opts ...EngineOption) *Engine`（支持 `WithKDFParams`）；
   - 实现 `(*Engine).FetchBlob(ctx, plainSHA256)` 满足 `blob.RemoteBlobProvider`；
   - 定义 `Controller` 接口供 `internal/app` 依赖；
   - 实现 `CheckAccountSwitch`（比对 `LastBoundServerURL` / `LastBoundUsername`，即使先点了 `Logout` 也能精准检测跨账号切换！）、`Register` / `Login`（跨账号切换未传 `ClearLocalOnSwitch` 报错拦截；传 `true` 时调用 `ResetLocalDataForAccountSwitch` + `blobs.DeleteUnreferenced(map[string]struct{}{})` 彻底清空旧账号本地文件！）、`Logout`、`InitVault`、`UnlockVault`、`ChangePassphrase`、`ResetVault`、`TriggerSyncNow`、`ListDevices`、`RenameDevice`、`RevokeDevice`。
5. `internal/sync/worker.go`（约 380 行，单飞协调主循环与数据流）：
   - 防抖聚合（`300ms` / 上限 `1.5s`）、自推 `poke` 原地丢弃、`Pull`（`exclude_device_id` 零回显 + `resetRequired` 快照对账）、`Push`（内联 `conflicts` 收敛 + `ERR_MISSING_BLOB` 单次自愈）、精准五重条件 `AutoRelayClipboard`（通过 `store.MaxLocalDeviceCopiedAt` 核验 `remote.LastCopiedAt > localLastCapturedAtMs`）。

- [ ] **Step 5: 运行全套双机并发与 `-race` 测试验证通过**

Run: `go test -race -count=1 ./internal/sync/... -v`
Expected: PASS。

- [ ] **Step 6: 提交代码**

```bash
git add go.mod go.sum internal/sync
git commit -m "feat: 实现桌面客户端同步引擎与双机零流量浪费全链路测试"
```

---

## Chunk 6: Wails 桌面宿主装配与前端云同步 UI

### Task 10: 升级桌面端 Wails 绑定、偏好设置标签跳转与进程装配 (`internal/app`, `cmd/desktop`)

**Files:**
- Modify: `internal/app/desktop.go`
- Modify: `internal/app/desktop_internal_test.go`
- Modify: `internal/app/binding.go`
- Modify: `internal/app/assets_test.go`
- Modify: `cmd/desktop/main.go`

- [ ] **Step 1: 编写绑定层粘贴前置校验、设置标签定位与同步门面单测**

1. 在 `internal/app/desktop_internal_test.go` 新增测试：
   - 调用 `OpenSettingsTab("sync")` 发射 `settings:shown` 事件携带 `"tab": "sync"`，且调用 `ConsumePendingSettingsTab()` 首次返回 `"sync"`、再次调用返回 `""`。
2. 更新 `internal/app/assets_test.go` 中的 `mockWinCtrl` 实现 `OpenSettingsTab` 与 `ConsumePendingSettingsTab`，并新增测试：
   - `PasteItem` 远端大对象离线拉取失败时**不调用** `winCtrl.HidePopup()`，发射 `app:toast` 并返回错误；就绪时正常隐藏窗口并完成粘贴；
   - 验证 `SetSyncController` 注入后全部 14 个新增绑定方法（含 `ConsumePendingSettingsTab() (string, error)`）正常工作；
   - 验证 `UpdateConfig` 严格保留 `DeviceID`, `SyncServerURL`, `SyncUserID`, `SyncUsername` 不被覆盖，且远端同步触发的 `clip:changed`（`reason` 为 `"synced"` 或 `"remote_thumb_ready"`）**不会**反向触发 `NotifyLocalChange()` 造成空转唤醒。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/app/... ./cmd/desktop/... -v`
Expected: FAIL。

- [ ] **Step 3: 实现 `desktop.go`、`binding.go` 与 `cmd/desktop/main.go` 装配**

1. 修改 `internal/app/desktop.go`：
   - `WindowController` 新增 `OpenSettingsTab(tab string)` 与 `ConsumePendingSettingsTab() string`（`OpenSettings()` 委托调用 `OpenSettingsTab("general")`）；
   - `DesktopApp` 持有 `binding *ClipGearBinding` 与 `syncCtrl sync.Controller`，提供 `SetSyncController(ctrl sync.Controller)` 同步注入 `DesktopApp` 与 `ClipGearBinding`；
   - 在 `DesktopApp.Emit` 中监听本地产生的数据变更事件：当 `eventName == "clip:changed"` 且 `reason` **不属于** `"synced"` / `"remote_thumb_ready"` 时，自动调用 `syncCtrl.NotifyLocalChange()` 实时触发防抖推送！
2. 修改 `internal/app/binding.go`：
   - 新增 `SetSyncController(ctrl sync.Controller)`；
   - `PasteItem` 先以 `12s` 超时执行 `b.svc.EnsureItemBlobs(ctx, id, mode)`，失败则保持弹窗并发射 `app:toast` 直接返回，成功后再 `HidePopup()` + `PasteItem`；
   - `UpdateConfig` 保护 `c.DeviceID`, `c.SyncServerURL`, `c.SyncUserID`, `c.SyncUsername`，当 `SyncEnabled` 开关变化时通知 `syncCtrl.OnConfigChanged()`；
   - 暴露 `OpenSettingsTab(tab string)`、`ConsumePendingSettingsTab() (string, error)` 及设计规范 7.2 节全部 13 个云同步方法。
3. 修改 `cmd/desktop/main.go`：
   - 在 `cleanup` 闭包**之前**声明 `var syncEngine *sync.Engine`，在 `cleanup` 内加入 `if syncEngine != nil { waitWithTimeout(syncEngine.Wait, 2*time.Second) }`；
   - `NewDesktopApp` 创建完成后，实例化 `syncEngine = sync.NewEngine(cfgMgr, sqliteStore, blobMgr, darwinAdapter, darwinAdapter, desktop)`，调用 `blobMgr.SetRemoteProvider(syncEngine)`、`desktop.SetSyncController(syncEngine)` 与 `syncEngine.Start(ctx)`。

- [ ] **Step 4: 运行 `go mod tidy` 与测试验证通过**

Run: `go mod tidy && go test -race ./internal/app/... ./cmd/desktop/... -v`
Expected: PASS。

- [ ] **Step 5: 提交代码**

```bash
git add go.mod go.sum internal/app cmd/desktop
git commit -m "feat: 装配桌面端云同步引擎、粘贴前置缓存校验与设置页标签跳转"
```

### Task 11: 实现前端 `SyncSettingsPanel` 组件、底部实时状态栏、单测与构建文档更新 (`frontend`, `Makefile`, `README.md`)

**Files:**
- Modify: `frontend/src/types/models.ts`
- Modify: `frontend/src/api/bridge.ts`
- Create: `frontend/src/components/SyncSettingsPanel.vue`
- Modify: `frontend/src/views/PopupView.vue`
- Modify: `frontend/src/views/SettingsView.vue`
- Modify: `frontend/src/__tests__/foundation.spec.ts`
- Modify: `frontend/src/__tests__/popup.spec.ts`
- Modify: `frontend/src/__tests__/settings.spec.ts`
- Modify: `Makefile`
- Modify: `README.md`

- [ ] **Step 1: 更新测试 Mock 夹具并编写云同步 Vitest 失败单测**

1. 更新 `frontend/src/__tests__/foundation.spec.ts`、`popup.spec.ts`、`settings.spec.ts` 中的测试 `createMockAPI()` 与 `AppConfig` 字面量，补齐新增字段与默认 Mock 方法，并同步更新 `settings.spec.ts` 中因插入第 2 个导航项「云同步」而顺延一位的存储/隐私/关于导航按钮下标（`[1],[2],[3]` -> `[2],[3],[4]`）。
2. 在 `frontend/src/__tests__/popup.spec.ts` 新增用例：
   - 验证底部状态栏非阻塞加载 `getSyncStatus()` 并响应 `sync:status` 事件切换状态徽标（`未开启同步` / `同步中...` / `已同步` / `待解锁` / `空间已满`），点击触发 `api.openSettingsTab('sync')`。
3. 在 `frontend/src/__tests__/settings.spec.ts` 新增云同步全四态交互单测：
   - 冷启动 `consumePendingSettingsTab()` 返回 `'sync'` 或 `settings:shown` 携带 `{ tab: 'sync' }` 时自动激活「云同步」标签页（而 `settings:shown` 未携带 `tab` 时保持当前标签页不重置！）；
   - **状态 1（未登录 `!userId`）**：登录/注册切换、邀请码输入，以及 `checkSyncAccountSwitch` 返回 `{ needsConfirm: true, boundUsername: 'alice' }` 时弹出清空确认框并以 `clearLocalOnSwitch: true` 提交；
   - **状态 2（登录过期/设备被踢 `userId && state === 'auth_expired'`）**：展示会话失效横幅，支持重新输入登录密码恢复会话或点「退出登录」；
   - **状态 3（保险库待初始化/待解锁 `userId && state === 'vault_locked'`）**：初始化设置同步主密码（校验两次输入一致 -> `syncInitVault`）、输入密码解锁（`syncUnlockVault`）及二次确认重置云端保险库（`syncResetVault`）；
   - **状态 4（已绑定控制面板 `userId && state in {idle, syncing, offline, quota_exceeded, disabled}`）**：注意当已登录用户仅关闭 `开启云同步` 开关使 `state === 'disabled'` 时，**保持停留在控制面板**（绝不跳回未登录表单！）；验证配额条、立即同步、实时接力开关、原图预下载上限、修改同步主密码、设备列表改名与踢下线及退出登录。

- [ ] **Step 2: 运行前端单测确认失败**

Run: `pnpm --dir frontend test`
Expected: FAIL（`SyncSettingsPanel.vue` 与新绑定方法尚未实现）。

- [ ] **Step 3: 实现前端类型、桥接、独立 `SyncSettingsPanel.vue` 组件及构建文档**

1. 更新 `frontend/src/types/models.ts` 与 `frontend/src/api/bridge.ts`：补齐全部同步 DTO 与 API 方法绑定。
2. 新建 `frontend/src/components/SyncSettingsPanel.vue`（独立封装云同步标签页的完整四态视图与交互逻辑，保持 `SettingsView.vue` 精简清晰）。
3. 更新 `frontend/src/views/SettingsView.vue`：保持原有 4 个标签文案完全不变（`通用与快捷键`、`云同步`、`存储与清理`、`隐私与过滤`、`关于与压测`），在 `activeTab === 'sync'` 时渲染 `<SyncSettingsPanel :api="props.api" />`，并在 `onMounted` 调用 `consumePendingSettingsTab()` 及在 `settings:shown` 有非空 `payload?.tab` 时切换标签。
4. 更新 `frontend/src/views/PopupView.vue`：在 `onMounted` 与 `popup:shown` 中非阻塞触发 `void refreshSyncStatus()`（绝不阻塞首屏列表渲染），订阅 `sync:status`，并在底部状态栏展示紧凑状态按钮直达 `openSettingsTab('sync')`。
5. 更新 `Makefile`（`.PHONY` 加入 `build-server`，实现 `@mkdir -p bin && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/clipgear-server ./cmd/server`）与 `README.md`（补充自托管同步服务 Docker Compose 部署、邀请码管理与端到端加密说明）。

- [ ] **Step 4: 运行前后端全量构建、全套测试与双端编译验证通过**

Run: `pnpm --dir frontend test && pnpm --dir frontend build && go test -count=1 ./... && make build && make build-server`
Expected: 前端 Vitest 全绿、`vue-tsc` 严格类型检查零报错、Go 全包（含嵌入式资源测试、50k 基准测试与双机零浪费同步集成测试）全绿，产出 `bin/clipgear` 与 `bin/clipgear-server`。

- [ ] **Step 5: 提交代码**

```bash
git add frontend Makefile README.md
git commit -m "feat: 完成桌面端云同步交互界面、服务端构建目标与部署文档"
```
