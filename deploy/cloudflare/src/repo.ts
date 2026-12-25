import {
  bytesToBase64,
  CipherVersionV2,
  concatBytes,
  EntityHeaderLenV2,
  generateInviteCode,
  inspectEntityHeaderV2,
  splitEntityEnvelopeV2,
  timingSafeEqualBytes,
  timingSafeEqualStrings,
  toUint8Array,
  validateVaultWriteParams,
  WrappedChainKeyLen,
} from './crypto.ts'
import {
  BlobKindBlob,
  BlobKindThumb,
  DefaultPullLimit,
  type DeviceRecord,
  type GCStats,
  type InviteRecord,
  MaxPullLimit,
  type PushEntityItemDTO,
  RepoError,
  type SyncBlobRecord,
  type SyncEntityDTO,
  type UserRecord,
  ValidEntityTypes,
  type VaultMetadataDTO,
} from './types.ts'

const PENDING_QUOTA_WINDOW_MS = 15 * 60 * 1000
const DEFAULT_PENDING_TIMEOUT_MS = 2 * 60 * 60 * 1000
const DEFAULT_ORPHAN_BLOB_GRACE_MS = 24 * 60 * 60 * 1000
const DAY_MS = 24 * 60 * 60 * 1000

const initializedDBs = new WeakSet<object>()

const BOOTSTRAP_STATEMENTS = [
  `CREATE TABLE IF NOT EXISTS server_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
  `INSERT OR IGNORE INTO server_meta(key, value) VALUES ('min_retained_seq', '0')`,
  `INSERT OR IGNORE INTO server_meta(key, value) VALUES ('global_seq', '0')`,
  `CREATE TABLE IF NOT EXISTS users (
    id TEXT PRIMARY KEY,
    username TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    quota_bytes INTEGER NOT NULL,
    used_bytes INTEGER NOT NULL DEFAULT 0,
    is_disabled INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
  )`,
  `CREATE TABLE IF NOT EXISTS invite_codes (
    code TEXT PRIMARY KEY,
    max_uses INTEGER NOT NULL DEFAULT 1,
    used_count INTEGER NOT NULL DEFAULT 0,
    expires_at INTEGER DEFAULT NULL,
    created_at INTEGER NOT NULL
  )`,
  `CREATE TABLE IF NOT EXISTS user_devices (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    device_id TEXT NOT NULL,
    device_name TEXT NOT NULL,
    platform TEXT NOT NULL,
    refresh_token_hash TEXT NOT NULL,
    refresh_expires_at INTEGER NOT NULL,
    last_ip TEXT NOT NULL DEFAULT '',
    last_seen_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    revoked_at INTEGER DEFAULT NULL,
    PRIMARY KEY (user_id, device_id)
  )`,
  `CREATE TABLE IF NOT EXISTS user_vaults (
    user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    vault_epoch INTEGER NOT NULL DEFAULT 1,
    key_gen INTEGER NOT NULL DEFAULT 0,
    vault_pub_key BLOB DEFAULT NULL,
    vault_salt BLOB NOT NULL,
    kdf_time INTEGER NOT NULL,
    kdf_memory_kb INTEGER NOT NULL,
    kdf_threads INTEGER NOT NULL,
    wrapped_vault_key BLOB NOT NULL,
    wrapped_chain_key BLOB DEFAULT NULL,
    updated_at INTEGER NOT NULL
  )`,
  `CREATE TABLE IF NOT EXISTS sync_blobs (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    blob_id TEXT NOT NULL,
    vault_epoch INTEGER NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('thumb', 'blob')),
    cipher_bytes INTEGER NOT NULL,
    s3_key TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('pending', 'ready')),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, blob_id)
  )`,
  `CREATE INDEX IF NOT EXISTS idx_sync_blobs_pending_updated ON sync_blobs(updated_at) WHERE status = 'pending'`,
  `CREATE TABLE IF NOT EXISTS sync_entities (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    entity_type TEXT NOT NULL CHECK (entity_type IN ('clip_item', 'collection', 'collection_item', 'phrase_group', 'phrase_slot', 'user_settings', 'scratch_note')),
    entity_id TEXT NOT NULL,
    vault_epoch INTEGER NOT NULL,
    dek_wrap BLOB DEFAULT NULL,
    body_sha256 BLOB DEFAULT NULL,
    ciphertext BLOB DEFAULT NULL,
    blob_ids_json TEXT NOT NULL DEFAULT '[]',
    client_updated_at INTEGER NOT NULL,
    deleted_at INTEGER DEFAULT NULL,
    origin_device_id TEXT NOT NULL,
    server_seq INTEGER NOT NULL,
    PRIMARY KEY (user_id, entity_type, entity_id)
  )`,
  `CREATE INDEX IF NOT EXISTS idx_sync_entities_user_seq ON sync_entities(user_id, server_seq ASC)`,
  `CREATE TABLE IF NOT EXISTS d1_blob_objects (
    s3_key TEXT PRIMARY KEY,
    total_bytes INTEGER NOT NULL,
    chunk_count INTEGER NOT NULL,
    created_at INTEGER NOT NULL
  )`,
  `CREATE TABLE IF NOT EXISTS d1_blob_chunks (
    s3_key TEXT NOT NULL REFERENCES d1_blob_objects(s3_key) ON DELETE CASCADE,
    chunk_idx INTEGER NOT NULL,
    data BLOB NOT NULL,
    PRIMARY KEY (s3_key, chunk_idx)
  )`,
]

function isValidHex64(s: string): boolean {
  return typeof s === 'string' && /^[0-9a-f]{64}$/.test(s)
}

function dedupeStrings(arr: string[] | undefined): string[] {
  if (!arr || arr.length === 0) return []
  const seen = new Set<string>()
  const out: string[] = []
  for (const s of arr) {
    if (!s || seen.has(s)) continue
    seen.add(s)
    out.push(s)
  }
  return out
}

function buildUploadS3Key(userId: string, vaultEpoch: number, kind: string, blobId: string): string {
  return `u/${userId}/e${vaultEpoch}/${kind}/${blobId.slice(0, 2).toLowerCase()}/${blobId}_${crypto.randomUUID()}`
}

function pushWins(
  item: PushEntityItemDTO,
  reqDeviceId: string,
  existUpdatedAt: number,
  existDeviceId: string,
  existSeq: number,
): boolean {
  if (
    item.entityType === 'phrase_slot' &&
    item.phraseObservedSeq !== undefined &&
    item.phraseObservedSeq !== null &&
    item.phraseObservedSeq !== existSeq
  ) {
    return false
  }
  if (item.clientUpdatedAt !== existUpdatedAt) {
    return item.clientUpdatedAt > existUpdatedAt
  }
  return reqDeviceId >= existDeviceId
}

export class D1Repository {
  private readonly db: D1Database

  constructor(db: D1Database) {
    this.db = db
  }

  async ensureSchema(): Promise<void> {
    if (initializedDBs.has(this.db)) {
      return
    }
    await this.db.batch(BOOTSTRAP_STATEMENTS.map((sql) => this.db.prepare(sql)))
    initializedDBs.add(this.db)
  }

  private async allocateSeqRange(count: number): Promise<number> {
    if (count <= 0) return 0
    const row = await this.db
      .prepare(
        `INSERT INTO server_meta(key, value)
         VALUES ('global_seq', CAST(?1 AS TEXT))
         ON CONFLICT(key) DO UPDATE SET
           value = CAST(CAST(server_meta.value AS INTEGER) + ?1 AS TEXT)
         RETURNING value`,
      )
      .bind(count)
      .first<{ value: string }>()
    const endSeq = Number.parseInt(row?.value || '0', 10)
    return endSeq - count + 1
  }

  async getInviteCode(code: string): Promise<InviteRecord | null> {
    await this.ensureSchema()
    const row = await this.db
      .prepare('SELECT code, max_uses, used_count, expires_at, created_at FROM invite_codes WHERE code = ?1')
      .bind(code.trim())
      .first<{
        code: string
        max_uses: number
        used_count: number
        expires_at: number | null
        created_at: number
      }>()
    if (!row) return null
    return {
      code: row.code,
      maxUses: Number(row.max_uses),
      usedCount: Number(row.used_count),
      expiresAt: row.expires_at == null ? null : Number(row.expires_at),
      createdAt: Number(row.created_at),
    }
  }

  async createInviteCode(params: {
    code?: string
    maxUses: number
    expiresAt: number | null
    nowMs: number
  }): Promise<InviteRecord> {
    await this.ensureSchema()
    const code = (params.code || '').trim() || generateInviteCode()
    if (params.maxUses <= 0) {
      throw new RepoError('INVALID_INPUT', 'maxUses must be positive')
    }
    try {
      await this.db
        .prepare(
          'INSERT INTO invite_codes(code, max_uses, used_count, expires_at, created_at) VALUES (?1, ?2, 0, ?3, ?4)',
        )
        .bind(code, params.maxUses, params.expiresAt, params.nowMs)
        .run()
    } catch (err) {
      if (String(err).includes('UNIQUE')) {
        throw new RepoError('INVALID_INPUT', `invite code ${code} already exists`)
      }
      throw err
    }
    return {
      code,
      maxUses: params.maxUses,
      usedCount: 0,
      expiresAt: params.expiresAt,
      createdAt: params.nowMs,
    }
  }

  async listInviteCodes(): Promise<InviteRecord[]> {
    await this.ensureSchema()
    const res = await this.db
      .prepare('SELECT code, max_uses, used_count, expires_at, created_at FROM invite_codes ORDER BY created_at DESC')
      .all<{
        code: string
        max_uses: number
        used_count: number
        expires_at: number | null
        created_at: number
      }>()
    return (res.results || []).map((r) => ({
      code: r.code,
      maxUses: Number(r.max_uses),
      usedCount: Number(r.used_count),
      expiresAt: r.expires_at == null ? null : Number(r.expires_at),
      createdAt: Number(r.created_at),
    }))
  }

  async getUserByUsername(username: string): Promise<UserRecord | null> {
    await this.ensureSchema()
    const row = await this.db
      .prepare(
        'SELECT id, username, password_hash, quota_bytes, used_bytes, is_disabled, created_at, updated_at FROM users WHERE username = ?1',
      )
      .bind(username.trim())
      .first<{
        id: string
        username: string
        password_hash: string
        quota_bytes: number
        used_bytes: number
        is_disabled: number
        created_at: number
        updated_at: number
      }>()
    if (!row) return null
    return {
      id: row.id,
      username: row.username,
      passwordHash: row.password_hash,
      quotaBytes: Number(row.quota_bytes),
      usedBytes: Number(row.used_bytes),
      isDisabled: Number(row.is_disabled) !== 0,
      createdAt: Number(row.created_at),
      updatedAt: Number(row.updated_at),
    }
  }

  async listUsers(): Promise<UserRecord[]> {
    await this.ensureSchema()
    const res = await this.db
      .prepare(
        'SELECT id, username, password_hash, quota_bytes, used_bytes, is_disabled, created_at, updated_at FROM users ORDER BY created_at ASC',
      )
      .all<{
        id: string
        username: string
        password_hash: string
        quota_bytes: number
        used_bytes: number
        is_disabled: number
        created_at: number
        updated_at: number
      }>()
    return (res.results || []).map((row) => ({
      id: row.id,
      username: row.username,
      passwordHash: row.password_hash,
      quotaBytes: Number(row.quota_bytes),
      usedBytes: Number(row.used_bytes),
      isDisabled: Number(row.is_disabled) !== 0,
      createdAt: Number(row.created_at),
      updatedAt: Number(row.updated_at),
    }))
  }

  async createUser(params: {
    username: string
    passwordHash: string
    quotaBytes: number
    nowMs: number
  }): Promise<UserRecord> {
    await this.ensureSchema()
    const username = params.username.trim()
    if (!username || username.length > 64 || !params.passwordHash || params.quotaBytes <= 0) {
      throw new RepoError('INVALID_INPUT', 'invalid user parameters')
    }
    const id = crypto.randomUUID()
    try {
      await this.db
        .prepare(
          `INSERT INTO users(id, username, password_hash, quota_bytes, used_bytes, is_disabled, created_at, updated_at)
           VALUES (?1, ?2, ?3, ?4, 0, 0, ?5, ?5)`,
        )
        .bind(id, username, params.passwordHash, params.quotaBytes, params.nowMs)
        .run()
    } catch (err) {
      if (String(err).includes('UNIQUE')) {
        throw new RepoError('USERNAME_TAKEN', 'username is already taken')
      }
      throw err
    }
    return {
      id,
      username,
      passwordHash: params.passwordHash,
      quotaBytes: params.quotaBytes,
      usedBytes: 0,
      isDisabled: false,
      createdAt: params.nowMs,
      updatedAt: params.nowMs,
    }
  }

  async setUserQuotaBytes(target: string, quotaBytes: number, nowMs: number): Promise<UserRecord> {
    await this.ensureSchema()
    const key = target.trim()
    if (!key || quotaBytes <= 0) {
      throw new RepoError('INVALID_INPUT', 'target user and positive quota are required')
    }
    const row = await this.db
      .prepare(
        `UPDATE users
         SET quota_bytes = ?2, updated_at = ?3
         WHERE id = ?1 OR username = ?1
         RETURNING id, username, password_hash, quota_bytes, used_bytes, is_disabled, created_at, updated_at`,
      )
      .bind(key, quotaBytes, nowMs)
      .first<{
        id: string
        username: string
        password_hash: string
        quota_bytes: number
        used_bytes: number
        is_disabled: number
        created_at: number
        updated_at: number
      }>()
    if (!row) {
      throw new RepoError('USER_NOT_FOUND', 'user not found')
    }
    return {
      id: row.id,
      username: row.username,
      passwordHash: row.password_hash,
      quotaBytes: Number(row.quota_bytes),
      usedBytes: Number(row.used_bytes),
      isDisabled: Number(row.is_disabled) !== 0,
      createdAt: Number(row.created_at),
      updatedAt: Number(row.updated_at),
    }
  }

  async setUserDisabled(target: string, disabled: boolean, nowMs: number): Promise<UserRecord> {
    await this.ensureSchema()
    const key = target.trim()
    if (!key) {
      throw new RepoError('INVALID_INPUT', 'target user is required')
    }
    const row = await this.db
      .prepare(
        `UPDATE users
         SET is_disabled = ?2, updated_at = ?3
         WHERE id = ?1 OR username = ?1
         RETURNING id, username, password_hash, quota_bytes, used_bytes, is_disabled, created_at, updated_at`,
      )
      .bind(key, disabled ? 1 : 0, nowMs)
      .first<{
        id: string
        username: string
        password_hash: string
        quota_bytes: number
        used_bytes: number
        is_disabled: number
        created_at: number
        updated_at: number
      }>()
    if (!row) {
      throw new RepoError('USER_NOT_FOUND', 'user not found')
    }
    if (disabled) {
      await this.db
        .prepare(
          `UPDATE user_devices
           SET refresh_token_hash = '', refresh_expires_at = 0
           WHERE user_id = ?1`,
        )
        .bind(row.id)
        .run()
    }
    return {
      id: row.id,
      username: row.username,
      passwordHash: row.password_hash,
      quotaBytes: Number(row.quota_bytes),
      usedBytes: Number(row.used_bytes),
      isDisabled: Number(row.is_disabled) !== 0,
      createdAt: Number(row.created_at),
      updatedAt: Number(row.updated_at),
    }
  }

  async registerUser(params: {
    username: string
    passwordHash: string
    quotaBytes: number
    consumeInvite: boolean
    inviteCode: string
    deviceId: string
    deviceName: string
    platform: string
    refreshTokenHash: string
    refreshExpiresAt: number
    lastIp: string
    nowMs: number
  }): Promise<{ user: UserRecord; deviceId: string }> {
    await this.ensureSchema()
    const username = params.username.trim()
    const deviceId = params.deviceId.trim()
    const deviceName = params.deviceName.trim() || 'Unknown Device'
    const platform = params.platform.trim() || 'unknown'

    const existing = await this.getUserByUsername(username)
    if (existing) {
      throw new RepoError('USERNAME_TAKEN', 'username is already taken')
    }

    if (params.consumeInvite) {
      const code = params.inviteCode.trim()
      if (!code) {
        throw new RepoError('INVALID_INVITE', 'invite code is required')
      }
      const inv = await this.db
        .prepare(
          `UPDATE invite_codes
           SET used_count = used_count + 1
           WHERE code = ?1
             AND used_count < max_uses
             AND (expires_at IS NULL OR expires_at > ?2)
           RETURNING code`,
        )
        .bind(code, params.nowMs)
        .first<{ code: string }>()
      if (!inv) {
        throw new RepoError('INVALID_INVITE', 'invalid or expired invite code')
      }
    }

    const userId = crypto.randomUUID()
    try {
      await this.db.batch([
        this.db
          .prepare(
            `INSERT INTO users(id, username, password_hash, quota_bytes, used_bytes, is_disabled, created_at, updated_at)
             VALUES (?1, ?2, ?3, ?4, 0, 0, ?5, ?5)`,
          )
          .bind(userId, username, params.passwordHash, params.quotaBytes, params.nowMs),
        this.db
          .prepare(
            `INSERT INTO user_devices(user_id, device_id, device_name, platform, refresh_token_hash, refresh_expires_at, last_ip, last_seen_at, created_at, revoked_at)
             VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?8, NULL)`,
          )
          .bind(
            userId,
            deviceId,
            deviceName,
            platform,
            params.refreshTokenHash,
            params.refreshExpiresAt,
            params.lastIp,
            params.nowMs,
          ),
      ])
    } catch (err) {
      if (params.consumeInvite) {
        await this.db
          .prepare('UPDATE invite_codes SET used_count = MAX(0, used_count - 1) WHERE code = ?1')
          .bind(params.inviteCode.trim())
          .run()
      }
      if (String(err).includes('UNIQUE')) {
        throw new RepoError('USERNAME_TAKEN', 'username is already taken')
      }
      throw err
    }

    return {
      user: {
        id: userId,
        username,
        passwordHash: params.passwordHash,
        quotaBytes: params.quotaBytes,
        usedBytes: 0,
        isDisabled: false,
        createdAt: params.nowMs,
        updatedAt: params.nowMs,
      },
      deviceId,
    }
  }

  async upsertDeviceSession(params: {
    userId: string
    deviceId: string
    deviceName: string
    platform: string
    refreshTokenHash: string
    refreshExpiresAt: number
    lastIp: string
    nowMs: number
  }): Promise<void> {
    await this.ensureSchema()
    const u = await this.db
      .prepare('SELECT is_disabled FROM users WHERE id = ?1')
      .bind(params.userId)
      .first<{ is_disabled: number }>()
    if (!u) {
      throw new RepoError('USER_NOT_FOUND', 'user not found')
    }
    if (Number(u.is_disabled) !== 0) {
      throw new RepoError('USER_DISABLED', 'user account is disabled')
    }

    const deviceName = params.deviceName.trim() || 'Unknown Device'
    const platform = params.platform.trim() || 'unknown'
    await this.db
      .prepare(
        `INSERT INTO user_devices(user_id, device_id, device_name, platform, refresh_token_hash, refresh_expires_at, last_ip, last_seen_at, created_at, revoked_at)
         VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?8, NULL)
         ON CONFLICT(user_id, device_id) DO UPDATE SET
           device_name = CASE WHEN ?9 != '' THEN excluded.device_name ELSE user_devices.device_name END,
           platform = CASE WHEN ?10 != '' THEN excluded.platform ELSE user_devices.platform END,
           refresh_token_hash = excluded.refresh_token_hash,
           refresh_expires_at = excluded.refresh_expires_at,
           last_ip = excluded.last_ip,
           last_seen_at = excluded.last_seen_at,
           revoked_at = NULL`,
      )
      .bind(
        params.userId,
        params.deviceId.trim(),
        deviceName,
        platform,
        params.refreshTokenHash,
        params.refreshExpiresAt,
        params.lastIp,
        params.nowMs,
        params.deviceName.trim(),
        params.platform.trim(),
      )
      .run()
  }

  async rotateRefreshToken(params: {
    userId: string
    deviceId: string
    oldTokenHash: string
    newTokenHash: string
    newExpiresAt: number
    lastIp: string
    nowMs: number
  }): Promise<void> {
    await this.ensureSchema()
    const row = await this.db
      .prepare(
        `SELECT u.is_disabled,
                d.device_id AS dev_exists,
                d.revoked_at,
                d.refresh_token_hash,
                d.refresh_expires_at
         FROM users u
         LEFT JOIN user_devices d ON d.user_id = u.id AND d.device_id = ?2
         WHERE u.id = ?1`,
      )
      .bind(params.userId, params.deviceId)
      .first<{
        is_disabled: number
        dev_exists: string | null
        revoked_at: number | null
        refresh_token_hash: string | null
        refresh_expires_at: number | null
      }>()

    if (!row) {
      throw new RepoError('USER_NOT_FOUND', 'user not found')
    }
    if (Number(row.is_disabled) !== 0) {
      throw new RepoError('USER_DISABLED', 'user account is disabled')
    }
    if (!row.dev_exists) {
      throw new RepoError('INVALID_REFRESH', 'device session not found')
    }
    if (row.revoked_at != null) {
      throw new RepoError('DEVICE_REVOKED', 'device session has been revoked')
    }
    if (
      !row.refresh_token_hash ||
      !timingSafeEqualStrings(row.refresh_token_hash, params.oldTokenHash) ||
      Number(row.refresh_expires_at || 0) <= params.nowMs
    ) {
      throw new RepoError('INVALID_REFRESH', 'invalid or expired refresh token')
    }

    const updated = await this.db
      .prepare(
        `UPDATE user_devices
         SET refresh_token_hash = ?3,
             refresh_expires_at = ?4,
             last_ip = ?5,
             last_seen_at = ?6
         WHERE user_id = ?1
           AND device_id = ?2
           AND revoked_at IS NULL
           AND refresh_token_hash = ?7
         RETURNING device_id`,
      )
      .bind(
        params.userId,
        params.deviceId,
        params.newTokenHash,
        params.newExpiresAt,
        params.lastIp,
        params.nowMs,
        params.oldTokenHash,
      )
      .first<{ device_id: string }>()
    if (!updated) {
      throw new RepoError('INVALID_REFRESH', 'refresh token was concurrently rotated')
    }
  }

  async getDeviceAuthStatus(
    userId: string,
    deviceId: string,
  ): Promise<{ userDisabled: boolean; deviceRevoked: boolean }> {
    await this.ensureSchema()
    const row = await this.db
      .prepare(
        `SELECT u.is_disabled,
                CASE WHEN d.device_id IS NULL OR d.revoked_at IS NOT NULL THEN 1 ELSE 0 END AS device_revoked
         FROM users u
         LEFT JOIN user_devices d ON d.user_id = u.id AND d.device_id = ?2
         WHERE u.id = ?1`,
      )
      .bind(userId, deviceId)
      .first<{ is_disabled: number; device_revoked: number }>()
    if (!row) {
      throw new RepoError('USER_NOT_FOUND', 'user not found')
    }
    return {
      userDisabled: Number(row.is_disabled) !== 0,
      deviceRevoked: Number(row.device_revoked) !== 0,
    }
  }

  async listActiveDevices(userId: string): Promise<DeviceRecord[]> {
    await this.ensureSchema()
    const res = await this.db
      .prepare(
        `SELECT user_id, device_id, device_name, platform, last_seen_at
         FROM user_devices
         WHERE user_id = ?1 AND revoked_at IS NULL
         ORDER BY last_seen_at DESC, device_id ASC`,
      )
      .bind(userId)
      .all<{
        user_id: string
        device_id: string
        device_name: string
        platform: string
        last_seen_at: number
      }>()
    return (res.results || []).map((r) => ({
      userId: r.user_id,
      deviceId: r.device_id,
      deviceName: r.device_name,
      platform: r.platform,
      lastSeenAt: Number(r.last_seen_at),
    }))
  }

  async renameDevice(userId: string, deviceId: string, newName: string, _nowMs: number): Promise<void> {
    await this.ensureSchema()
    const row = await this.db
      .prepare(
        `UPDATE user_devices
         SET device_name = ?3
         WHERE user_id = ?1 AND device_id = ?2 AND revoked_at IS NULL
         RETURNING device_id`,
      )
      .bind(userId, deviceId, newName)
      .first<{ device_id: string }>()
    if (!row) {
      throw new RepoError('DEVICE_NOT_FOUND', 'device not found')
    }
  }

  async revokeDevice(userId: string, deviceId: string, nowMs: number): Promise<void> {
    await this.ensureSchema()
    const row = await this.db
      .prepare(
        `UPDATE user_devices
         SET revoked_at = COALESCE(revoked_at, ?3),
             refresh_token_hash = '',
             refresh_expires_at = 0
         WHERE user_id = ?1 AND device_id = ?2
         RETURNING device_id`,
      )
      .bind(userId, deviceId, nowMs)
      .first<{ device_id: string }>()
    if (!row) {
      throw new RepoError('DEVICE_NOT_FOUND', 'device not found')
    }
  }

  private rowToVaultDTO(row: {
    vault_epoch: number
    key_gen: number
    vault_pub_key: unknown
    vault_salt: unknown
    kdf_time: number
    kdf_memory_kb: number
    kdf_threads: number
    wrapped_vault_key: unknown
    wrapped_chain_key: unknown
  } | null): VaultMetadataDTO {
    if (!row) {
      return { initialized: false, vaultEpoch: 0 }
    }
    const pub = toUint8Array(row.vault_pub_key)
    const salt = toUint8Array(row.vault_salt)
    const wvk = toUint8Array(row.wrapped_vault_key)
    const wck = toUint8Array(row.wrapped_chain_key)
    const dto: VaultMetadataDTO = {
      initialized: true,
      vaultEpoch: Number(row.vault_epoch),
      vaultSalt: salt && salt.length > 0 ? bytesToBase64(salt) : undefined,
      kdfTime: Number(row.kdf_time),
      kdfMemoryKB: Number(row.kdf_memory_kb),
      kdfThreads: Number(row.kdf_threads),
      wrappedVaultKey: wvk && wvk.length > 0 ? bytesToBase64(wvk) : undefined,
    }
    const kg = Number(row.key_gen || 0)
    if (kg > 0) {
      dto.keyGen = kg
    }
    if (pub && pub.length > 0) {
      dto.vaultPubKey = bytesToBase64(pub)
    }
    if (wck && wck.length > 0) {
      dto.wrappedChainKey = bytesToBase64(wck)
    }
    return dto
  }

  async getVault(userId: string): Promise<VaultMetadataDTO> {
    await this.ensureSchema()
    const row = await this.db
      .prepare(
        `SELECT vault_epoch, key_gen, vault_pub_key, vault_salt, kdf_time, kdf_memory_kb, kdf_threads, wrapped_vault_key, wrapped_chain_key
         FROM user_vaults WHERE user_id = ?1`,
      )
      .bind(userId)
      .first<{
        vault_epoch: number
        key_gen: number
        vault_pub_key: unknown
        vault_salt: unknown
        kdf_time: number
        kdf_memory_kb: number
        kdf_threads: number
        wrapped_vault_key: unknown
        wrapped_chain_key: unknown
      }>()
    return this.rowToVaultDTO(row)
  }

  async putVault(
    userId: string,
    req: {
      expectedEpoch: number
      keyGen: number
      vaultPubKey: Uint8Array | null
      vaultSalt: Uint8Array
      kdfTime: number
      kdfMemoryKB: number
      kdfThreads: number
      wrappedVaultKey: Uint8Array
      wrappedChainKey: Uint8Array | null
    },
    nowMs: number,
  ): Promise<VaultMetadataDTO> {
    await this.ensureSchema()
    const existing = await this.db
      .prepare(
        `SELECT vault_epoch, key_gen, vault_pub_key, wrapped_chain_key
         FROM user_vaults WHERE user_id = ?1`,
      )
      .bind(userId)
      .first<{
        vault_epoch: number
        key_gen: number
        vault_pub_key: unknown
        wrapped_chain_key: unknown
      }>()

    if (!existing) {
      if (req.expectedEpoch !== 0) {
        throw new RepoError('EPOCH_MISMATCH', 'vault epoch mismatch')
      }
      if (req.keyGen !== 0 && req.keyGen !== 1) {
        throw new RepoError('INVALID_INPUT', 'initial vault keyGen must be 0 or 1')
      }
      const shapeErr = validateVaultWriteParams({
        ...req,
        requireChainKeyForV2: true,
      })
      if (shapeErr) {
        throw new RepoError('INVALID_INPUT', shapeErr)
      }

      await this.db
        .prepare(
          `INSERT INTO user_vaults(
             user_id, vault_epoch, key_gen, vault_pub_key, vault_salt,
             kdf_time, kdf_memory_kb, kdf_threads, wrapped_vault_key, wrapped_chain_key, updated_at
           ) VALUES (?1, 1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10)`,
        )
        .bind(
          userId,
          req.keyGen,
          req.vaultPubKey && req.vaultPubKey.length > 0 ? req.vaultPubKey : null,
          req.vaultSalt,
          req.kdfTime,
          req.kdfMemoryKB,
          req.kdfThreads,
          req.wrappedVaultKey,
          req.wrappedChainKey && req.wrappedChainKey.length > 0 ? req.wrappedChainKey : null,
          nowMs,
        )
        .run()
      return this.getVault(userId)
    }

    const existEpoch = Number(existing.vault_epoch)
    const existKeyGen = Number(existing.key_gen || 0)
    if (req.expectedEpoch !== existEpoch) {
      throw new RepoError('EPOCH_MISMATCH', 'vault epoch mismatch')
    }

    let effectiveKeyGen = existKeyGen
    let effectivePubKey = toUint8Array(existing.vault_pub_key)
    let effectiveWrappedCK = toUint8Array(existing.wrapped_chain_key)

    if (existKeyGen > 0) {
      if (req.keyGen !== 0 && req.keyGen !== existKeyGen) {
        throw new RepoError('KEY_GEN_STALE', 'vault ratchet key generation is stale', {
          currentKeyGen: existKeyGen,
        })
      }
      if (
        req.vaultPubKey &&
        req.vaultPubKey.length > 0 &&
        (!effectivePubKey || !timingSafeEqualBytes(req.vaultPubKey, effectivePubKey))
      ) {
        throw new RepoError('INVALID_INPUT', 'vault public key cannot change without reset')
      }
      if (req.wrappedChainKey && req.wrappedChainKey.length > 0) {
        effectiveWrappedCK = req.wrappedChainKey
      }
    } else if (req.keyGen > 0) {
      effectiveKeyGen = req.keyGen
      effectivePubKey = req.vaultPubKey
      effectiveWrappedCK = req.wrappedChainKey
    }

    const shapeErr = validateVaultWriteParams({
      expectedEpoch: req.expectedEpoch,
      keyGen: effectiveKeyGen,
      vaultPubKey: effectivePubKey,
      vaultSalt: req.vaultSalt,
      kdfTime: req.kdfTime,
      kdfMemoryKB: req.kdfMemoryKB,
      kdfThreads: req.kdfThreads,
      wrappedVaultKey: req.wrappedVaultKey,
      wrappedChainKey: effectiveWrappedCK,
      requireChainKeyForV2: true,
    })
    if (shapeErr) {
      throw new RepoError('INVALID_INPUT', shapeErr)
    }

    await this.db
      .prepare(
        `UPDATE user_vaults
         SET key_gen = ?2,
             vault_pub_key = ?3,
             vault_salt = ?4,
             kdf_time = ?5,
             kdf_memory_kb = ?6,
             kdf_threads = ?7,
             wrapped_vault_key = ?8,
             wrapped_chain_key = ?9,
             updated_at = ?10
         WHERE user_id = ?1 AND vault_epoch = ?11`,
      )
      .bind(
        userId,
        effectiveKeyGen,
        effectivePubKey && effectivePubKey.length > 0 ? effectivePubKey : null,
        req.vaultSalt,
        req.kdfTime,
        req.kdfMemoryKB,
        req.kdfThreads,
        req.wrappedVaultKey,
        effectiveWrappedCK && effectiveWrappedCK.length > 0 ? effectiveWrappedCK : null,
        nowMs,
        existEpoch,
      )
      .run()

    return this.getVault(userId)
  }

  async resetVault(
    userId: string,
    req: {
      expectedEpoch: number
      keyGen: number
      vaultPubKey: Uint8Array | null
      vaultSalt: Uint8Array
      kdfTime: number
      kdfMemoryKB: number
      kdfThreads: number
      wrappedVaultKey: Uint8Array
      wrappedChainKey: Uint8Array | null
    },
    nowMs: number,
  ): Promise<{ vault: VaultMetadataDTO; deletedS3Keys: string[] }> {
    await this.ensureSchema()
    if (req.keyGen !== 0 && req.keyGen !== 1) {
      throw new RepoError('INVALID_INPUT', 'reset vault keyGen must be 0 or 1')
    }
    const shapeErr = validateVaultWriteParams({
      ...req,
      requireChainKeyForV2: true,
    })
    if (shapeErr) {
      throw new RepoError('INVALID_INPUT', shapeErr)
    }

    const existing = await this.db
      .prepare('SELECT vault_epoch FROM user_vaults WHERE user_id = ?1')
      .bind(userId)
      .first<{ vault_epoch: number }>()
    const currentEpoch = existing ? Number(existing.vault_epoch) : 0
    if (req.expectedEpoch !== currentEpoch) {
      throw new RepoError('EPOCH_MISMATCH', 'vault epoch mismatch')
    }
    const nextEpoch = currentEpoch + 1

    const blobRows = await this.db
      .prepare('SELECT s3_key FROM sync_blobs WHERE user_id = ?1')
      .bind(userId)
      .all<{ s3_key: string }>()
    const deletedS3Keys = (blobRows.results || []).map((r) => r.s3_key).filter(Boolean)

    await this.db.batch([
      this.db.prepare('DELETE FROM sync_entities WHERE user_id = ?1').bind(userId),
      this.db.prepare('DELETE FROM sync_blobs WHERE user_id = ?1').bind(userId),
      this.db
        .prepare('UPDATE users SET used_bytes = 0, updated_at = ?2 WHERE id = ?1')
        .bind(userId, nowMs),
      this.db
        .prepare(
          `INSERT INTO user_vaults(
             user_id, vault_epoch, key_gen, vault_pub_key, vault_salt,
             kdf_time, kdf_memory_kb, kdf_threads, wrapped_vault_key, wrapped_chain_key, updated_at
           ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11)
           ON CONFLICT(user_id) DO UPDATE SET
             vault_epoch = excluded.vault_epoch,
             key_gen = excluded.key_gen,
             vault_pub_key = excluded.vault_pub_key,
             vault_salt = excluded.vault_salt,
             kdf_time = excluded.kdf_time,
             kdf_memory_kb = excluded.kdf_memory_kb,
             kdf_threads = excluded.kdf_threads,
             wrapped_vault_key = excluded.wrapped_vault_key,
             wrapped_chain_key = excluded.wrapped_chain_key,
             updated_at = excluded.updated_at`,
        )
        .bind(
          userId,
          nextEpoch,
          req.keyGen,
          req.vaultPubKey && req.vaultPubKey.length > 0 ? req.vaultPubKey : null,
          req.vaultSalt,
          req.kdfTime,
          req.kdfMemoryKB,
          req.kdfThreads,
          req.wrappedVaultKey,
          req.wrappedChainKey && req.wrappedChainKey.length > 0 ? req.wrappedChainKey : null,
          nowMs,
        ),
    ])

    return {
      vault: await this.getVault(userId),
      deletedS3Keys,
    }
  }

  async getRatchetHeaders(
    userId: string,
    vaultEpoch: number,
  ): Promise<{
    vaultEpoch: number
    keyGen: number
    items: Array<{
      entityType: string
      entityId: string
      serverSeq: number
      dekWrap: string
      bodySha256: string
    }>
  }> {
    await this.ensureSchema()
    const vault = await this.db
      .prepare('SELECT vault_epoch, key_gen FROM user_vaults WHERE user_id = ?1')
      .bind(userId)
      .first<{ vault_epoch: number; key_gen: number }>()
    if (!vault || Number(vault.vault_epoch) !== vaultEpoch) {
      throw new RepoError('EPOCH_MISMATCH', 'vault epoch mismatch')
    }
    const keyGen = Number(vault.key_gen || 0)
    if (keyGen < 1) {
      throw new RepoError('INVALID_INPUT', 'vault is not forward-secure v2')
    }

    const rows = await this.db
      .prepare(
        `SELECT entity_type, entity_id, server_seq, dek_wrap, body_sha256
         FROM sync_entities
         WHERE user_id = ?1 AND deleted_at IS NULL
         ORDER BY server_seq ASC`,
      )
      .bind(userId)
      .all<{
        entity_type: string
        entity_id: string
        server_seq: number
        dek_wrap: unknown
        body_sha256: unknown
      }>()

    const items: Array<{
      entityType: string
      entityId: string
      serverSeq: number
      dekWrap: string
      bodySha256: string
    }> = []

    for (const r of rows.results || []) {
      const wrap = toUint8Array(r.dek_wrap)
      const sha = toUint8Array(r.body_sha256)
      if (!wrap || wrap.length !== EntityHeaderLenV2 || !sha || sha.length !== 32) {
        throw new RepoError('INVALID_INPUT', 'alive entity is missing v2 forward-secure header')
      }
      items.push({
        entityType: r.entity_type,
        entityId: r.entity_id,
        serverSeq: Number(r.server_seq),
        dekWrap: bytesToBase64(wrap),
        bodySha256: bytesToBase64(sha),
      })
    }

    return {
      vaultEpoch,
      keyGen,
      items,
    }
  }

  async ratchetVault(
    userId: string,
    req: {
      vaultEpoch: number
      expectedKeyGen: number
      newKeyGen: number
      wrappedChainKey: Uint8Array
      items: Array<{
        entityType: string
        entityId: string
        expectedSeq: number
        newDekWrap: Uint8Array
      }>
    },
    nowMs: number,
  ): Promise<VaultMetadataDTO> {
    await this.ensureSchema()
    if (req.expectedKeyGen < 1 || req.newKeyGen !== req.expectedKeyGen + 1) {
      throw new RepoError('INVALID_INPUT', 'newKeyGen must equal expectedKeyGen + 1')
    }
    if (
      req.wrappedChainKey.length !== WrappedChainKeyLen ||
      req.wrappedChainKey[0] !== CipherVersionV2
    ) {
      throw new RepoError('INVALID_INPUT', 'invalid wrappedChainKey')
    }

    const updMap = new Map<
      string,
      { entityType: string; entityId: string; expectedSeq: number; newDekWrap: Uint8Array }
    >()
    for (const it of req.items) {
      if (!ValidEntityTypes.has(it.entityType) || !it.entityId.trim() || it.expectedSeq <= 0) {
        throw new RepoError('INVALID_INPUT', 'invalid ratchet entity update')
      }
      if (it.newDekWrap.length !== EntityHeaderLenV2) {
        throw new RepoError('INVALID_INPUT', 'newDekWrap must be 78 bytes')
      }
      const hdr = inspectEntityHeaderV2(it.newDekWrap)
      if (!hdr || hdr.keyGen !== req.newKeyGen) {
        throw new RepoError('INVALID_INPUT', 'newDekWrap keyGen mismatch')
      }
      const composite = `${it.entityType}|${it.entityId}`
      if (updMap.has(composite)) {
        throw new RepoError('INVALID_INPUT', 'duplicate ratchet entity update')
      }
      updMap.set(composite, it)
    }

    const vault = await this.db
      .prepare('SELECT vault_epoch, key_gen FROM user_vaults WHERE user_id = ?1')
      .bind(userId)
      .first<{ vault_epoch: number; key_gen: number }>()
    if (!vault || Number(vault.vault_epoch) !== req.vaultEpoch) {
      throw new RepoError('EPOCH_MISMATCH', 'vault epoch mismatch')
    }
    const currentKeyGen = Number(vault.key_gen || 0)
    if (currentKeyGen < 1) {
      throw new RepoError('INVALID_INPUT', 'vault is not forward-secure v2')
    }
    if (currentKeyGen !== req.expectedKeyGen) {
      throw new RepoError('KEY_GEN_STALE', 'vault ratchet key generation is stale', {
        currentKeyGen,
      })
    }

    const aliveRows = await this.db
      .prepare(
        `SELECT entity_type, entity_id, server_seq, dek_wrap
         FROM sync_entities
         WHERE user_id = ?1 AND deleted_at IS NULL`,
      )
      .bind(userId)
      .all<{ entity_type: string; entity_id: string; server_seq: number; dek_wrap: unknown }>()

    const aliveList = aliveRows.results || []
    if (aliveList.length !== updMap.size) {
      throw new RepoError('RATCHET_CONFLICT', 'alive entity set changed concurrently during ratchet')
    }
    for (const row of aliveList) {
      const upd = updMap.get(`${row.entity_type}|${row.entity_id}`)
      const wrap = toUint8Array(row.dek_wrap)
      if (!upd || upd.expectedSeq !== Number(row.server_seq) || !wrap || wrap.length !== EntityHeaderLenV2) {
        throw new RepoError('RATCHET_CONFLICT', 'alive entity version changed concurrently during ratchet')
      }
    }

    const stmts: D1PreparedStatement[] = []
    for (const upd of updMap.values()) {
      stmts.push(
        this.db
          .prepare(
            `UPDATE sync_entities
             SET dek_wrap = ?5
             WHERE user_id = ?1
               AND entity_type = ?2
               AND entity_id = ?3
               AND server_seq = ?4
               AND deleted_at IS NULL`,
          )
          .bind(userId, upd.entityType, upd.entityId, upd.expectedSeq, upd.newDekWrap),
      )
    }
    stmts.push(
      this.db
        .prepare(
          `UPDATE user_vaults
           SET key_gen = ?3, wrapped_chain_key = ?4, updated_at = ?5
           WHERE user_id = ?1 AND vault_epoch = ?2 AND key_gen = ?6`,
        )
        .bind(
          userId,
          req.vaultEpoch,
          req.newKeyGen,
          req.wrappedChainKey,
          nowMs,
          req.expectedKeyGen,
        ),
    )

    const batchRes = await this.db.batch(stmts)
    const vaultUpdRes = batchRes[batchRes.length - 1]
    if ((vaultUpdRes.meta?.changes ?? 1) === 0) {
      throw new RepoError('RATCHET_CONFLICT', 'vault ratchet conflicted with concurrent update')
    }

    return this.getVault(userId)
  }

  async prepareBlobUploads(
    userId: string,
    vaultEpoch: number,
    items: Array<{ blobId: string; kind: string; cipherBytes: number }>,
    nowMs: number,
  ): Promise<{
    items: Array<{ blobId: string; kind: string; cipherBytes: number; exists: boolean; s3Key: string }>
    replacedS3Keys: string[]
  }> {
    await this.ensureSchema()
    const seen = new Map<string, { blobId: string; kind: string; cipherBytes: number }>()
    const uniqueOrder: string[] = []
    for (const it of items) {
      if (
        !isValidHex64(it.blobId) ||
        (it.kind !== BlobKindThumb && it.kind !== BlobKindBlob) ||
        !Number.isInteger(it.cipherBytes) ||
        it.cipherBytes <= 0
      ) {
        throw new RepoError('INVALID_INPUT', 'invalid blob upload item')
      }
      const prev = seen.get(it.blobId)
      if (prev) {
        if (prev.kind !== it.kind || prev.cipherBytes !== it.cipherBytes) {
          throw new RepoError('INVALID_INPUT', 'conflicting duplicate blobId in batch')
        }
        continue
      }
      seen.set(it.blobId, it)
      uniqueOrder.push(it.blobId)
    }

    const uv = await this.db
      .prepare(
        `SELECT u.used_bytes, u.quota_bytes, COALESCE(v.vault_epoch, 0) AS vault_epoch
         FROM users u
         LEFT JOIN user_vaults v ON v.user_id = u.id
         WHERE u.id = ?1`,
      )
      .bind(userId)
      .first<{ used_bytes: number; quota_bytes: number; vault_epoch: number }>()
    if (!uv) {
      throw new RepoError('USER_NOT_FOUND', 'user not found')
    }
    if (Number(uv.vault_epoch) === 0 || Number(uv.vault_epoch) !== vaultEpoch) {
      throw new RepoError('EPOCH_MISMATCH', 'vault epoch mismatch')
    }
    if (items.length === 0) {
      return { items: [], replacedS3Keys: [] }
    }

    const quotaBytes = Number(uv.quota_bytes)
    let usedBytes = Number(uv.used_bytes)
    const activePendingCutoff = nowMs - PENDING_QUOTA_WINDOW_MS

    const allUserBlobsRes = await this.db
      .prepare(
        `SELECT blob_id, vault_epoch, kind, cipher_bytes, s3_key, status, created_at, updated_at
         FROM sync_blobs WHERE user_id = ?1`,
      )
      .bind(userId)
      .all<{
        blob_id: string
        vault_epoch: number
        kind: string
        cipher_bytes: number
        s3_key: string
        status: 'pending' | 'ready'
        created_at: number
        updated_at: number
      }>()

    const blobMap = new Map<string, (typeof allUserBlobsRes.results)[number]>()
    let otherActivePendingBytes = 0
    for (const b of allUserBlobsRes.results || []) {
      blobMap.set(b.blob_id, b)
      if (
        b.status === 'pending' &&
        Number(b.updated_at) > activePendingCutoff &&
        !seen.has(b.blob_id)
      ) {
        otherActivePendingBytes += Number(b.cipher_bytes)
      }
    }

    let batchUploadBytes = 0
    let staleReadyReclaim = 0
    for (const bid of uniqueOrder) {
      const reqItem = seen.get(bid)!
      const existing = blobMap.get(bid)
      if (existing && existing.status === 'ready' && Number(existing.vault_epoch) === vaultEpoch) {
        continue
      }
      if (existing && existing.status === 'ready' && Number(existing.vault_epoch) !== vaultEpoch) {
        staleReadyReclaim += Number(existing.cipher_bytes)
      }
      batchUploadBytes += reqItem.cipherBytes
    }

    const effectiveUsed = Math.max(0, usedBytes - staleReadyReclaim)
    if (effectiveUsed + otherActivePendingBytes + batchUploadBytes > quotaBytes) {
      throw new RepoError('QUOTA_EXCEEDED', 'storage quota exceeded')
    }

    const stmts: D1PreparedStatement[] = []
    if (staleReadyReclaim > 0) {
      usedBytes = effectiveUsed
      stmts.push(
        this.db
          .prepare('UPDATE users SET used_bytes = ?2, updated_at = ?3 WHERE id = ?1')
          .bind(userId, usedBytes, nowMs),
      )
    }

    const preparedById = new Map<
      string,
      { blobId: string; kind: string; cipherBytes: number; exists: boolean; s3Key: string }
    >()
    const replacedS3Keys: string[] = []

    for (const bid of uniqueOrder) {
      const reqItem = seen.get(bid)!
      const existing = blobMap.get(bid)

      if (existing && existing.status === 'ready' && Number(existing.vault_epoch) === vaultEpoch) {
        stmts.push(
          this.db
            .prepare('UPDATE sync_blobs SET updated_at = ?3 WHERE user_id = ?1 AND blob_id = ?2')
            .bind(userId, bid, nowMs),
        )
        preparedById.set(bid, {
          blobId: bid,
          kind: existing.kind,
          cipherBytes: Number(existing.cipher_bytes),
          exists: true,
          s3Key: existing.s3_key,
        })
        continue
      }

      if (
        existing &&
        existing.status === 'pending' &&
        Number(existing.updated_at) > activePendingCutoff &&
        Number(existing.vault_epoch) === vaultEpoch &&
        existing.kind === reqItem.kind &&
        Number(existing.cipher_bytes) === reqItem.cipherBytes
      ) {
        stmts.push(
          this.db
            .prepare('UPDATE sync_blobs SET updated_at = ?3 WHERE user_id = ?1 AND blob_id = ?2')
            .bind(userId, bid, nowMs),
        )
        preparedById.set(bid, {
          blobId: bid,
          kind: reqItem.kind,
          cipherBytes: reqItem.cipherBytes,
          exists: false,
          s3Key: existing.s3_key,
        })
        continue
      }

      const newKey = buildUploadS3Key(userId, vaultEpoch, reqItem.kind, bid)
      const createdAt = existing ? Number(existing.created_at) : nowMs
      if (existing && existing.s3_key) {
        replacedS3Keys.push(existing.s3_key)
      }
      stmts.push(
        this.db
          .prepare(
            `INSERT INTO sync_blobs(user_id, blob_id, vault_epoch, kind, cipher_bytes, s3_key, status, created_at, updated_at)
             VALUES (?1, ?2, ?3, ?4, ?5, ?6, 'pending', ?7, ?8)
             ON CONFLICT(user_id, blob_id) DO UPDATE SET
               vault_epoch = excluded.vault_epoch,
               kind = excluded.kind,
               cipher_bytes = excluded.cipher_bytes,
               s3_key = excluded.s3_key,
               status = 'pending',
               updated_at = excluded.updated_at`,
          )
          .bind(userId, bid, vaultEpoch, reqItem.kind, reqItem.cipherBytes, newKey, createdAt, nowMs),
      )
      preparedById.set(bid, {
        blobId: bid,
        kind: reqItem.kind,
        cipherBytes: reqItem.cipherBytes,
        exists: false,
        s3Key: newKey,
      })
    }

    if (stmts.length > 0) {
      await this.db.batch(stmts)
    }

    return {
      items: items.map((it) => preparedById.get(it.blobId)!),
      replacedS3Keys,
    }
  }

  async getBlobsByIDs(userId: string, vaultEpoch: number, blobIds: string[]): Promise<SyncBlobRecord[]> {
    await this.ensureSchema()
    const vault = await this.db
      .prepare('SELECT vault_epoch FROM user_vaults WHERE user_id = ?1')
      .bind(userId)
      .first<{ vault_epoch: number }>()
    if (!vault || Number(vault.vault_epoch) !== vaultEpoch) {
      throw new RepoError('EPOCH_MISMATCH', 'vault epoch mismatch')
    }
    const deduped = dedupeStrings(blobIds)
    if (deduped.length === 0) return []

    const placeholders = deduped.map((_, idx) => `?${idx + 3}`).join(', ')
    const res = await this.db
      .prepare(
        `SELECT user_id, blob_id, vault_epoch, kind, cipher_bytes, s3_key, status, created_at, updated_at
         FROM sync_blobs
         WHERE user_id = ?1 AND vault_epoch = ?2 AND blob_id IN (${placeholders})`,
      )
      .bind(userId, vaultEpoch, ...deduped)
      .all<{
        user_id: string
        blob_id: string
        vault_epoch: number
        kind: string
        cipher_bytes: number
        s3_key: string
        status: 'pending' | 'ready'
        created_at: number
        updated_at: number
      }>()

    return (res.results || []).map((b) => ({
      userId: b.user_id,
      blobId: b.blob_id,
      vaultEpoch: Number(b.vault_epoch),
      kind: b.kind,
      cipherBytes: Number(b.cipher_bytes),
      s3Key: b.s3_key,
      status: b.status,
      createdAt: Number(b.created_at),
      updatedAt: Number(b.updated_at),
    }))
  }

  async deletePendingBlob(userId: string, blobId: string, s3Key: string): Promise<void> {
    await this.ensureSchema()
    await this.db
      .prepare(
        `DELETE FROM sync_blobs
         WHERE user_id = ?1 AND blob_id = ?2 AND s3_key = ?3 AND status = 'pending'`,
      )
      .bind(userId, blobId, s3Key)
      .run()
  }

  async confirmBlobUploads(
    userId: string,
    vaultEpoch: number,
    blobIds: string[],
    nowMs: number,
  ): Promise<{ usedBytes: number; quotaBytes: number }> {
    await this.ensureSchema()
    const uv = await this.db
      .prepare(
        `SELECT u.used_bytes, u.quota_bytes, COALESCE(v.vault_epoch, 0) AS vault_epoch
         FROM users u
         LEFT JOIN user_vaults v ON v.user_id = u.id
         WHERE u.id = ?1`,
      )
      .bind(userId)
      .first<{ used_bytes: number; quota_bytes: number; vault_epoch: number }>()
    if (!uv) {
      throw new RepoError('USER_NOT_FOUND', 'user not found')
    }
    if (Number(uv.vault_epoch) === 0 || Number(uv.vault_epoch) !== vaultEpoch) {
      throw new RepoError('EPOCH_MISMATCH', 'vault epoch mismatch')
    }

    const deduped = dedupeStrings(blobIds)
    const usedBytes = Number(uv.used_bytes)
    const quotaBytes = Number(uv.quota_bytes)
    if (deduped.length === 0) {
      return { usedBytes, quotaBytes }
    }

    const blobs = await this.getBlobsByIDs(userId, vaultEpoch, deduped)
    const byId = new Map(blobs.map((b) => [b.blobId, b]))

    const missing: string[] = []
    let addedBytes = 0
    for (const bid of deduped) {
      const b = byId.get(bid)
      if (!b) {
        missing.push(bid)
        continue
      }
      if (b.status === 'pending') {
        addedBytes += b.cipherBytes
      }
    }
    if (missing.length > 0) {
      missing.sort()
      throw new RepoError('MISSING_BLOBS', 'missing blob upload record', { missingBlobIds: missing })
    }
    const newUsedBytes = usedBytes + addedBytes
    if (newUsedBytes > quotaBytes) {
      throw new RepoError('QUOTA_EXCEEDED', 'storage quota exceeded')
    }

    const stmts: D1PreparedStatement[] = []
    for (const bid of deduped) {
      const b = byId.get(bid)!
      if (b.status === 'pending') {
        stmts.push(
          this.db
            .prepare(
              `UPDATE sync_blobs
               SET status = 'ready', updated_at = ?3
               WHERE user_id = ?1 AND blob_id = ?2 AND status = 'pending'`,
            )
            .bind(userId, bid, nowMs),
        )
      }
    }
    if (addedBytes > 0) {
      stmts.push(
        this.db
          .prepare('UPDATE users SET used_bytes = ?2, updated_at = ?3 WHERE id = ?1')
          .bind(userId, newUsedBytes, nowMs),
      )
    }
    if (stmts.length > 0) {
      await this.db.batch(stmts)
    }

    return { usedBytes: newUsedBytes, quotaBytes }
  }

  async getDownloadBlobs(
    userId: string,
    vaultEpoch: number,
    blobIds: string[],
  ): Promise<Record<string, string>> {
    const blobs = await this.getBlobsByIDs(userId, vaultEpoch, blobIds)
    const out: Record<string, string> = {}
    for (const b of blobs) {
      if (b.status === 'ready') {
        out[b.blobId] = b.s3Key
      }
    }
    return out
  }

  private rowToSyncEntityDTO(row: {
    entity_type: string
    entity_id: string
    vault_epoch: number
    dek_wrap: unknown
    ciphertext: unknown
    blob_ids_json: string
    client_updated_at: number
    deleted_at: number | null
    origin_device_id: string
    server_seq: number
  }): SyncEntityDTO {
    const dto: SyncEntityDTO = {
      entityType: row.entity_type,
      entityId: row.entity_id,
      vaultEpoch: Number(row.vault_epoch),
      clientUpdatedAt: Number(row.client_updated_at),
      originDeviceId: row.origin_device_id,
      serverSeq: Number(row.server_seq),
    }
    if (row.deleted_at != null) {
      dto.deletedAt = Number(row.deleted_at)
    } else {
      const wrap = toUint8Array(row.dek_wrap)
      const body = toUint8Array(row.ciphertext)
      if (wrap && wrap.length > 0 && body && body.length > 0) {
        dto.ciphertext = bytesToBase64(concatBytes(wrap, body))
      } else if (body && body.length > 0) {
        dto.ciphertext = bytesToBase64(body)
      }
      try {
        const parsed = JSON.parse(row.blob_ids_json || '[]')
        if (Array.isArray(parsed) && parsed.length > 0) {
          dto.blobIds = parsed
        }
      } catch {
        // ignore
      }
    }
    return dto
  }

  async pushEntities(
    userId: string,
    deviceId: string,
    vaultEpoch: number,
    items: Array<PushEntityItemDTO & { rawCiphertext?: Uint8Array }>,
  ): Promise<{
    maxSeq: number
    conflicts: SyncEntityDTO[]
    usedBytes: number
    quotaBytes: number
  }> {
    await this.ensureSchema()
    const uv = await this.db
      .prepare(
        `SELECT u.used_bytes, u.quota_bytes, COALESCE(v.vault_epoch, 0) AS vault_epoch, COALESCE(v.key_gen, 0) AS key_gen
         FROM users u
         LEFT JOIN user_vaults v ON v.user_id = u.id
         WHERE u.id = ?1`,
      )
      .bind(userId)
      .first<{ used_bytes: number; quota_bytes: number; vault_epoch: number; key_gen: number }>()
    if (!uv) {
      throw new RepoError('USER_NOT_FOUND', 'user not found')
    }
    if (Number(uv.vault_epoch) === 0 || Number(uv.vault_epoch) !== vaultEpoch) {
      throw new RepoError('EPOCH_MISMATCH', 'vault epoch mismatch')
    }

    const usedBytes = Number(uv.used_bytes)
    const quotaBytes = Number(uv.quota_bytes)
    const currentKeyGen = Number(uv.key_gen || 0)

    if (items.length === 0) {
      return { maxSeq: 0, conflicts: [], usedBytes, quotaBytes }
    }

    // 1. 校验前向安全棘轮代数下界，并预切分 v2 信封 78B 头部与密文体
    const splitParts: Array<{
      dekWrap: Uint8Array | null
      bodySha256: Uint8Array | null
      body: Uint8Array | null
    }> = []
    const requiredBlobs = new Set<string>()

    for (const it of items) {
      if (it.deletedAt != null) {
        splitParts.push({ dekWrap: null, bodySha256: null, body: null })
        continue
      }
      for (const bid of it.blobIds || []) {
        requiredBlobs.add(bid)
      }
      const raw = it.rawCiphertext!
      if (currentKeyGen >= 1) {
        const sp = await splitEntityEnvelopeV2(raw)
        if (!sp || sp.keyGen !== currentKeyGen) {
          throw new RepoError('KEY_GEN_STALE', 'vault ratchet key generation is stale', {
            currentKeyGen,
          })
        }
        splitParts.push({ dekWrap: sp.dekWrap, bodySha256: sp.bodySha256, body: sp.body })
      } else if (raw[0] === CipherVersionV2) {
        const sp = await splitEntityEnvelopeV2(raw)
        if (!sp) {
          throw new RepoError('INVALID_INPUT', 'malformed v2 entity ciphertext')
        }
        splitParts.push({ dekWrap: sp.dekWrap, bodySha256: sp.bodySha256, body: sp.body })
      } else {
        splitParts.push({ dekWrap: null, bodySha256: null, body: raw })
      }
    }

    // 2. 校验引用的所有加密 Blob 均已确认就绪
    if (requiredBlobs.size > 0) {
      const reqList = Array.from(requiredBlobs)
      const readyMap = await this.getDownloadBlobs(userId, vaultEpoch, reqList)
      const missing = reqList.filter((bid) => !readyMap[bid]).sort()
      if (missing.length > 0) {
        throw new RepoError('MISSING_BLOBS', 'referenced blob is missing or unconfirmed', {
          missingBlobIds: missing,
        })
      }
    }

    // 3. 加载目标实体当前状态以在同一批次内精确按序执行 LWW 与 PhraseObservedSeq 仲裁
    const existingMap = new Map<string, SyncEntityDTO>()
    for (const it of items) {
      const key = `${it.entityType}|${it.entityId}`
      if (existingMap.has(key)) continue
      const row = await this.db
        .prepare(
          `SELECT entity_type, entity_id, vault_epoch, dek_wrap, ciphertext, blob_ids_json,
                  client_updated_at, deleted_at, origin_device_id, server_seq
           FROM sync_entities
           WHERE user_id = ?1 AND entity_type = ?2 AND entity_id = ?3`,
        )
        .bind(userId, it.entityType, it.entityId)
        .first<{
          entity_type: string
          entity_id: string
          vault_epoch: number
          dek_wrap: unknown
          ciphertext: unknown
          blob_ids_json: string
          client_updated_at: number
          deleted_at: number | null
          origin_device_id: string
          server_seq: number
        }>()
      if (row) {
        existingMap.set(key, this.rowToSyncEntityDTO(row))
      }
    }

    const winners: Array<{
      item: PushEntityItemDTO & { rawCiphertext?: Uint8Array }
      split: (typeof splitParts)[number]
      blobIds: string[]
    }> = []
    const conflicts: SyncEntityDTO[] = []

    // 预统计需要分配多少个单调递增 server_seq（注意同批次内同一实体多次出现时同样按顺序覆盖）
    // 为保证批次内重复键与冲突精确一致，我们先为最多 items.length 个可能赢家预留连续序号或仅给赢家分配。
    // 由于同批次若 item1 胜出更新了 existingMap 的 seq，后续同 key 的 item2 需要看到 item1 的 seq：
    const baseSeq = await this.allocateSeqRange(items.length)
    let seqOffset = 0
    let maxSeq = 0
    const stmts: D1PreparedStatement[] = []

    for (let i = 0; i < items.length; i++) {
      const it = items[i]
      const sp = splitParts[i]
      const key = `${it.entityType}|${it.entityId}`
      const existing = existingMap.get(key)

      if (
        existing &&
        !pushWins(it, deviceId, existing.clientUpdatedAt, existing.originDeviceId, existing.serverSeq)
      ) {
        conflicts.push(existing)
        continue
      }

      const seq = baseSeq + seqOffset
      seqOffset++
      maxSeq = seq

      const dedupedBlobs = it.deletedAt != null ? [] : dedupeStrings(it.blobIds)
      const blobIdsJson = JSON.stringify(dedupedBlobs)
      const delVal = it.deletedAt != null ? it.deletedAt : null

      stmts.push(
        this.db
          .prepare(
            `INSERT INTO sync_entities(
               user_id, entity_type, entity_id, vault_epoch,
               dek_wrap, body_sha256, ciphertext, blob_ids_json,
               client_updated_at, deleted_at, origin_device_id, server_seq
             ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12)
             ON CONFLICT(user_id, entity_type, entity_id) DO UPDATE SET
               vault_epoch = excluded.vault_epoch,
               dek_wrap = excluded.dek_wrap,
               body_sha256 = excluded.body_sha256,
               ciphertext = excluded.ciphertext,
               blob_ids_json = excluded.blob_ids_json,
               client_updated_at = excluded.client_updated_at,
               deleted_at = excluded.deleted_at,
               origin_device_id = excluded.origin_device_id,
               server_seq = excluded.server_seq`,
          )
          .bind(
            userId,
            it.entityType,
            it.entityId,
            vaultEpoch,
            sp.dekWrap,
            sp.bodySha256,
            sp.body,
            blobIdsJson,
            it.clientUpdatedAt,
            delVal,
            deviceId,
            seq,
          ),
      )

      const updatedDTO: SyncEntityDTO = {
        entityType: it.entityType,
        entityId: it.entityId,
        vaultEpoch,
        ciphertext: it.deletedAt != null ? undefined : it.ciphertext,
        blobIds: dedupedBlobs.length > 0 ? dedupedBlobs : undefined,
        clientUpdatedAt: it.clientUpdatedAt,
        deletedAt: delVal ?? undefined,
        originDeviceId: deviceId,
        serverSeq: seq,
      }
      existingMap.set(key, updatedDTO)
      winners.push({ item: it, split: sp, blobIds: dedupedBlobs })
    }

    if (stmts.length > 0) {
      await this.db.batch(stmts)
    }

    return {
      maxSeq: winners.length > 0 ? maxSeq : 0,
      conflicts,
      usedBytes,
      quotaBytes,
    }
  }

  async pullChanges(
    userId: string,
    vaultEpoch: number,
    afterSeq: number,
    rawLimit: number,
    opts: { excludeDeviceId: string; snapshot: string },
  ): Promise<{
    items: SyncEntityDTO[]
    nextSeq: number
    hasMore: boolean
    resetRequired?: boolean
    minRetainedSeq?: number
    highSeq?: number
    keyGen?: number
    usedBytes: number
    quotaBytes: number
  }> {
    await this.ensureSchema()
    const limit = Math.min(Math.max(rawLimit > 0 ? rawLimit : DefaultPullLimit, 1), MaxPullLimit)

    const uv = await this.db
      .prepare(
        `SELECT u.used_bytes, u.quota_bytes,
                COALESCE(v.vault_epoch, 0) AS vault_epoch,
                COALESCE(v.key_gen, 0) AS key_gen,
                COALESCE((SELECT CAST(value AS INTEGER) FROM server_meta WHERE key = 'min_retained_seq'), 0) AS min_retained_seq,
                COALESCE((SELECT MAX(server_seq) FROM sync_entities WHERE user_id = u.id), 0) AS high_seq
         FROM users u
         LEFT JOIN user_vaults v ON v.user_id = u.id
         WHERE u.id = ?1`,
      )
      .bind(userId)
      .first<{
        used_bytes: number
        quota_bytes: number
        vault_epoch: number
        key_gen: number
        min_retained_seq: number
        high_seq: number
      }>()
    if (!uv) {
      throw new RepoError('USER_NOT_FOUND', 'user not found')
    }
    if (Number(uv.vault_epoch) === 0 || Number(uv.vault_epoch) !== vaultEpoch) {
      throw new RepoError('EPOCH_MISMATCH', 'vault epoch mismatch')
    }

    const usedBytes = Number(uv.used_bytes)
    const quotaBytes = Number(uv.quota_bytes)
    const keyGen = Number(uv.key_gen || 0)
    const minRetainedSeq = Number(uv.min_retained_seq || 0)
    const highSeq = Number(uv.high_seq || 0)

    if (!opts.snapshot && afterSeq > 0 && afterSeq < minRetainedSeq) {
      return {
        items: [],
        nextSeq: 0,
        hasMore: false,
        resetRequired: true,
        minRetainedSeq: minRetainedSeq || undefined,
        highSeq: highSeq || undefined,
        keyGen: keyGen > 0 ? keyGen : undefined,
        usedBytes,
        quotaBytes,
      }
    }

    const excludeDev = afterSeq > 0 ? opts.excludeDeviceId.trim() : ''
    const phrasesOnly = opts.snapshot === 'phrases' ? 1 : 0

    const rowsRes = await this.db
      .prepare(
        `SELECT entity_type, entity_id, vault_epoch, dek_wrap, ciphertext, blob_ids_json,
                client_updated_at, deleted_at, origin_device_id, server_seq
         FROM sync_entities
         WHERE user_id = ?1
           AND server_seq > ?2
           AND server_seq <= ?3
           AND (?4 = '' OR origin_device_id != ?4)
           AND (?5 = 0 OR entity_type IN ('phrase_group', 'phrase_slot'))
         ORDER BY server_seq ASC
         LIMIT ?6`,
      )
      .bind(userId, afterSeq, highSeq, excludeDev, phrasesOnly, limit + 1)
      .all<{
        entity_type: string
        entity_id: string
        vault_epoch: number
        dek_wrap: unknown
        ciphertext: unknown
        blob_ids_json: string
        client_updated_at: number
        deleted_at: number | null
        origin_device_id: string
        server_seq: number
      }>()

    const allItems = (rowsRes.results || []).map((r) => this.rowToSyncEntityDTO(r))
    const hasMore = allItems.length > limit
    const items = hasMore ? allItems.slice(0, limit) : allItems
    const nextSeq = hasMore ? items[items.length - 1].serverSeq : Math.max(afterSeq, highSeq)

    return {
      items,
      nextSeq,
      hasMore,
      minRetainedSeq: minRetainedSeq > 0 ? minRetainedSeq : undefined,
      highSeq: highSeq > 0 ? highSeq : undefined,
      keyGen: keyGen > 0 ? keyGen : undefined,
      usedBytes,
      quotaBytes,
    }
  }

  async runGarbageCollection(params: {
    nowMs: number
    tombstoneRetentionDays: number
    pendingTimeoutMs?: number
    orphanBlobGraceMs?: number
  }): Promise<GCStats> {
    await this.ensureSchema()
    const nowMs = params.nowMs
    const pendingCutoff = nowMs - (params.pendingTimeoutMs ?? DEFAULT_PENDING_TIMEOUT_MS)
    const readyCutoff = nowMs - (params.orphanBlobGraceMs ?? DEFAULT_ORPHAN_BLOB_GRACE_MS)
    const tombstoneCutoff = nowMs - Math.max(1, params.tombstoneRetentionDays) * DAY_MS

    const stats: GCStats = {
      purgedTombstoneCount: 0,
      orphanLinkCount: 0,
      expiredPendingCount: 0,
      orphanBlobCount: 0,
      reclaimedBytes: 0,
      minRetainedSeq: 0,
      deletedS3Keys: [],
    }

    const metaRow = await this.db
      .prepare(`SELECT value FROM server_meta WHERE key = 'min_retained_seq'`)
      .first<{ value: string }>()
    let minRetainedSeq = Number.parseInt(metaRow?.value || '0', 10) || 0

    // 1. 清理超期软删除墓碑
    const expiredTombs = await this.db
      .prepare(
        `SELECT user_id, entity_type, entity_id, server_seq
         FROM sync_entities
         WHERE deleted_at IS NOT NULL AND deleted_at < ?1`,
      )
      .bind(tombstoneCutoff)
      .all<{ user_id: string; entity_type: string; entity_id: string; server_seq: number }>()

    for (const t of expiredTombs.results || []) {
      await this.db
        .prepare('DELETE FROM sync_entities WHERE user_id = ?1 AND entity_type = ?2 AND entity_id = ?3')
        .bind(t.user_id, t.entity_type, t.entity_id)
        .run()
      stats.purgedTombstoneCount++
      if (Number(t.server_seq) > minRetainedSeq) {
        minRetainedSeq = Number(t.server_seq)
      }
    }

    // 2. 清理父实体已不存在或已软删除的孤儿 collection_item
    const links = await this.db
      .prepare(
        `SELECT user_id, entity_id, server_seq
         FROM sync_entities
         WHERE entity_type = 'collection_item' AND deleted_at IS NULL`,
      )
      .all<{ user_id: string; entity_id: string; server_seq: number }>()

    for (const lk of links.results || []) {
      const idx = lk.entity_id.indexOf(':')
      const colId = idx > 0 ? lk.entity_id.slice(0, idx) : ''
      const itemId = idx > 0 ? lk.entity_id.slice(idx + 1) : ''
      let validParents = false
      if (colId && itemId) {
        const cntRow = await this.db
          .prepare(
            `SELECT COUNT(*) AS cnt
             FROM sync_entities
             WHERE user_id = ?1
               AND deleted_at IS NULL
               AND ((entity_type = 'collection' AND entity_id = ?2)
                 OR (entity_type = 'clip_item' AND entity_id = ?3))`,
          )
          .bind(lk.user_id, colId, itemId)
          .first<{ cnt: number }>()
        validParents = Number(cntRow?.cnt || 0) === 2
      }
      if (!validParents) {
        await this.db
          .prepare(`DELETE FROM sync_entities WHERE user_id = ?1 AND entity_type = 'collection_item' AND entity_id = ?2`)
          .bind(lk.user_id, lk.entity_id)
          .run()
        stats.orphanLinkCount++
        if (Number(lk.server_seq) > minRetainedSeq) {
          minRetainedSeq = Number(lk.server_seq)
        }
      }
    }

    await this.db
      .prepare(`UPDATE server_meta SET value = ?1 WHERE key = 'min_retained_seq'`)
      .bind(String(minRetainedSeq))
      .run()
    stats.minRetainedSeq = minRetainedSeq

    // 3. 清理 2h 超时 pending 上传
    const expiredPending = await this.db
      .prepare(
        `SELECT user_id, blob_id, s3_key
         FROM sync_blobs
         WHERE status = 'pending' AND updated_at < ?1`,
      )
      .bind(pendingCutoff)
      .all<{ user_id: string; blob_id: string; s3_key: string }>()

    for (const p of expiredPending.results || []) {
      await this.db
        .prepare(`DELETE FROM sync_blobs WHERE user_id = ?1 AND blob_id = ?2 AND status = 'pending'`)
        .bind(p.user_id, p.blob_id)
        .run()
      if (p.s3_key) stats.deletedS3Keys.push(p.s3_key)
      stats.expiredPendingCount++
    }

    // 4. 清理超过 24h 且无任何存活实体引用的孤儿 ready Blob 并归还用户配额
    const candidateReady = await this.db
      .prepare(
        `SELECT user_id, blob_id, cipher_bytes, s3_key
         FROM sync_blobs
         WHERE status = 'ready' AND updated_at < ?1`,
      )
      .bind(readyCutoff)
      .all<{ user_id: string; blob_id: string; cipher_bytes: number; s3_key: string }>()

    const candidatesByUser = new Map<
      string,
      Array<{ blob_id: string; cipher_bytes: number; s3_key: string }>
    >()
    for (const c of candidateReady.results || []) {
      const arr = candidatesByUser.get(c.user_id) || []
      arr.push(c)
      candidatesByUser.set(c.user_id, arr)
    }

    for (const [uid, cands] of candidatesByUser.entries()) {
      const aliveEnts = await this.db
        .prepare(`SELECT blob_ids_json FROM sync_entities WHERE user_id = ?1 AND deleted_at IS NULL`)
        .bind(uid)
        .all<{ blob_ids_json: string }>()
      const referenced = new Set<string>()
      for (const e of aliveEnts.results || []) {
        try {
          const arr = JSON.parse(e.blob_ids_json || '[]')
          if (Array.isArray(arr)) {
            for (const bid of arr) referenced.add(String(bid))
          }
        } catch {
          // ignore
        }
      }

      let reclaimed = 0
      for (const c of cands) {
        if (referenced.has(c.blob_id)) continue
        const del = await this.db
          .prepare(`DELETE FROM sync_blobs WHERE user_id = ?1 AND blob_id = ?2 AND status = 'ready' RETURNING blob_id`)
          .bind(uid, c.blob_id)
          .first<{ blob_id: string }>()
        if (del) {
          reclaimed += Number(c.cipher_bytes)
          if (c.s3_key) stats.deletedS3Keys.push(c.s3_key)
          stats.orphanBlobCount++
        }
      }

      if (reclaimed > 0) {
        await this.db
          .prepare(`UPDATE users SET used_bytes = MAX(0, used_bytes - ?2), updated_at = ?3 WHERE id = ?1`)
          .bind(uid, reclaimed, nowMs)
          .run()
        stats.reclaimedBytes += reclaimed
      }
    }

    return stats
  }
}
