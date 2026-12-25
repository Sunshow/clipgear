import {
  base64ToBytes,
  generateRefreshToken,
  hashPassword,
  issueAccessToken,
  sha256Hex,
  signStorageURL,
  timingSafeEqualStrings,
  verifyAccessToken,
  verifyPassword,
} from './crypto.ts'
import { notifyUserHubBroadcast, notifyUserHubDisconnect, UserSyncHub } from './hub.ts'
import { D1Repository } from './repo.ts'
import {
  createObjectStore,
  handlePresignedStorageRequest,
  STORAGE_ROUTE_PREFIX,
} from './storage.ts'
import {
  BlobKindBlob,
  BlobKindThumb,
  DefaultPullLimit,
  type Env,
  ErrCodeBadRequest,
  ErrCodeBlobSizeMismatch,
  ErrCodeDeviceRevoked,
  ErrCodeInternal,
  ErrCodeInvalidCredentials,
  ErrCodeInvalidInviteCode,
  ErrCodeMissingBlob,
  ErrCodeNotFound,
  ErrCodeQuotaExceeded,
  ErrCodeRatchetConflict,
  ErrCodeRegistrationClosed,
  ErrCodeUnauthorized,
  ErrCodeUserDisabled,
  ErrCodeUsernameTaken,
  ErrCodeVaultEpochMismatch,
  ErrCodeVaultKeyGenStale,
  MaxPresignBatchSize,
  MaxPushBatchSize,
  type PushEntityItemDTO,
  type RegistrationMode,
  RepoError,
  ValidEntityTypes,
  WSFrameDeviceRevoked,
  WSFramePoke,
  WSFrameUserDisabled,
  WSFrameVaultRatchet,
  WSFrameVaultReset,
} from './types.ts'

export { UserSyncHub }

const BYTES_PER_MB = 1024 * 1024
const PRESIGN_PUT_EXPIRY_MS = 10 * 60 * 1000
const PRESIGN_GET_EXPIRY_MS = 15 * 60 * 1000
const DEFAULT_BODY_LIMIT_BYTES = 2 * 1024 * 1024
const PUSH_BODY_LIMIT_BYTES = 64 * 1024 * 1024

interface RuntimeConfig {
  registrationMode: RegistrationMode
  defaultUserQuotaBytes: number
  maxSingleBlobBytes: number
  tombstoneRetentionDays: number
}

function parseRuntimeConfig(env: Env): RuntimeConfig {
  const rawMode = (env.REGISTRATION_MODE || 'invite_code').trim().toLowerCase()
  const registrationMode: RegistrationMode =
    rawMode === 'open' || rawMode === 'closed' || rawMode === 'invite_code'
      ? rawMode
      : 'invite_code'

  const quotaMB = Math.max(1, Number.parseInt(env.DEFAULT_USER_QUOTA_MB || '1024', 10) || 1024)
  const maxBlobMB = Math.max(1, Number.parseInt(env.MAX_SINGLE_BLOB_MB || '32', 10) || 32)
  const tombDays = Math.max(1, Number.parseInt(env.TOMBSTONE_RETENTION_DAYS || '60', 10) || 60)

  return {
    registrationMode,
    defaultUserQuotaBytes: quotaMB * BYTES_PER_MB,
    maxSingleBlobBytes: maxBlobMB * BYTES_PER_MB,
    tombstoneRetentionDays: tombDays,
  }
}

function jsonResponse(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json; charset=utf-8' },
  })
}

function errorResponse(
  status: number,
  code: string,
  message: string,
  extra?: { missingBlobIds?: string[]; currentKeyGen?: number },
): Response {
  const payload: Record<string, unknown> = { code, message }
  if (extra?.missingBlobIds && extra.missingBlobIds.length > 0) {
    payload.missingBlobIds = extra.missingBlobIds
  }
  if (extra?.currentKeyGen && extra.currentKeyGen > 0) {
    payload.currentKeyGen = extra.currentKeyGen
  }
  return jsonResponse(status, payload)
}

function extractBearerToken(request: Request): string {
  const raw = (request.headers.get('Authorization') || '').trim()
  if (raw.length < 7 || raw.slice(0, 7).toLowerCase() !== 'bearer ') {
    return ''
  }
  return raw.slice(7).trim()
}

function extractClientIP(request: Request): string {
  const cfIP = (request.headers.get('CF-Connecting-IP') || '').trim()
  if (cfIP) return cfIP
  const xff = (request.headers.get('X-Forwarded-For') || '').trim()
  if (xff) return xff.split(',')[0].trim()
  return (request.headers.get('X-Real-IP') || '').trim()
}

function resolvePublicBaseOrigin(request: Request, env: Env): string {
  const configured = (env.PUBLIC_BASE_URL || '').trim()
  if (configured) {
    return configured.replace(/\/+$/, '')
  }
  const url = new URL(request.url)
  return `${url.protocol}//${url.host}`
}

async function readJsonBody<T>(
  request: Request,
  maxBytes: number,
): Promise<{ ok: true; data: T } | { ok: false; resp: Response }> {
  const rawText = await request.text()
  if (new TextEncoder().encode(rawText).byteLength > maxBytes) {
    return {
      ok: false,
      resp: errorResponse(400, ErrCodeBadRequest, 'request body exceeds size limit'),
    }
  }
  try {
    const parsed = JSON.parse(rawText) as T
    if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return {
        ok: false,
        resp: errorResponse(400, ErrCodeBadRequest, 'invalid json request body'),
      }
    }
    return { ok: true, data: parsed }
  } catch {
    return {
      ok: false,
      resp: errorResponse(400, ErrCodeBadRequest, 'invalid json request body'),
    }
  }
}

function isValidHex64(s: unknown): s is string {
  return typeof s === 'string' && /^[0-9a-f]{64}$/.test(s)
}

function decodeBase64Field(val: unknown): Uint8Array | null {
  if (val == null || val === '') return null
  if (typeof val !== 'string') {
    throw new Error('expected base64 string')
  }
  return base64ToBytes(val)
}

function validateCompositeEntityId(entityType: string, entityId: string): string | null {
  if (entityType === 'collection_item') {
    const idx = entityId.indexOf(':')
    if (idx <= 0 || idx === entityId.length - 1) {
      return 'invalid collection_item composite entityId'
    }
  }
  if (entityType === 'phrase_slot') {
    const idx = entityId.indexOf(':')
    if (idx <= 0 || idx === entityId.length - 1) {
      return 'invalid phrase_slot composite entityId'
    }
    const grp = entityId.slice(0, idx).trim()
    const slotStr = entityId.slice(idx + 1)
    if (!grp || !/^[0-9]+$/.test(slotStr)) {
      return 'invalid phrase_slot composite entityId'
    }
    const slotNum = Number.parseInt(slotStr, 10)
    if (slotNum < 1 || slotNum > 10) {
      return 'invalid phrase_slot composite entityId'
    }
  }
  if (entityType === 'user_settings' && entityId !== 'default') {
    return 'invalid user_settings entityId'
  }
  return null
}

function mapRepoError(err: unknown, fallbackMsg: string): Response {
  if (err instanceof RepoError) {
    switch (err.kind) {
      case 'INVALID_INPUT':
        return errorResponse(400, ErrCodeBadRequest, err.message)
      case 'INVALID_INVITE':
        return errorResponse(400, ErrCodeInvalidInviteCode, err.message)
      case 'USERNAME_TAKEN':
        return errorResponse(409, ErrCodeUsernameTaken, err.message)
      case 'USER_DISABLED':
        return errorResponse(403, ErrCodeUserDisabled, err.message)
      case 'DEVICE_REVOKED':
        return errorResponse(403, ErrCodeDeviceRevoked, err.message)
      case 'DEVICE_NOT_FOUND':
      case 'USER_NOT_FOUND':
        return errorResponse(404, ErrCodeNotFound, err.message)
      case 'INVALID_REFRESH':
        return errorResponse(401, ErrCodeUnauthorized, err.message)
      case 'EPOCH_MISMATCH':
        return errorResponse(409, ErrCodeVaultEpochMismatch, 'vault epoch mismatch')
      case 'KEY_GEN_STALE':
        return errorResponse(409, ErrCodeVaultKeyGenStale, err.message, {
          currentKeyGen: err.currentKeyGen,
        })
      case 'RATCHET_CONFLICT':
        return errorResponse(409, ErrCodeRatchetConflict, err.message)
      case 'QUOTA_EXCEEDED':
        return errorResponse(413, ErrCodeQuotaExceeded, 'storage quota exceeded')
      case 'MISSING_BLOBS':
        return errorResponse(400, ErrCodeMissingBlob, err.message, {
          missingBlobIds: err.missingBlobIds,
        })
    }
  }
  return errorResponse(500, ErrCodeInternal, fallbackMsg)
}

export async function handleWorkerRequest(
  request: Request,
  env: Env,
  ctx?: Pick<ExecutionContext, 'waitUntil'>,
  nowMs = Date.now(),
): Promise<Response> {
  if (!env.JWT_SECRET || env.JWT_SECRET.trim().length < 16) {
    return errorResponse(
      500,
      ErrCodeInternal,
      'JWT_SECRET must be configured with at least 16 characters',
    )
  }

  const cfg = parseRuntimeConfig(env)
  const repo = new D1Repository(env.DB)
  const objStore = createObjectStore(env)
  const url = new URL(request.url)
  const method = request.method.toUpperCase()
  const path = url.pathname

  const enqueueDeleteKeys = (keys: string[]) => {
    const valid = keys.filter(Boolean)
    if (valid.length === 0) return
    const p = objStore.removeMany(valid).catch(() => {})
    if (ctx) ctx.waitUntil(p)
  }

  if (method === 'GET' && path === '/healthz') {
    return jsonResponse(200, {
      status: 'ok',
      runtime: 'cloudflare-workers',
      storageDriver: objStore.driver,
    })
  }

  if (path.startsWith(STORAGE_ROUTE_PREFIX)) {
    await repo.ensureSchema()
    return handlePresignedStorageRequest(request, env, objStore, cfg.maxSingleBlobBytes, nowMs)
  }

  // ==================== 管理员运维接口 (/api/v1/admin/*) ====================
  if (path.startsWith('/api/v1/admin/')) {
    const adminToken = (env.ADMIN_TOKEN || '').trim()
    const bearer = extractBearerToken(request)
    if (!adminToken || !bearer || !timingSafeEqualStrings(bearer, adminToken)) {
      return errorResponse(401, ErrCodeUnauthorized, 'invalid or unconfigured admin token')
    }

    if (method === 'POST' && path === '/api/v1/admin/invites') {
      const body = await readJsonBody<{
        code?: string
        maxUses?: number
        expiresHours?: number
      }>(request, DEFAULT_BODY_LIMIT_BYTES)
      if (!body.ok) return body.resp
      const maxUses = body.data.maxUses ?? 1
      const expHours = body.data.expiresHours ?? 0
      const expiresAt = expHours > 0 ? nowMs + expHours * 3600 * 1000 : null
      try {
        const inv = await repo.createInviteCode({
          code: body.data.code,
          maxUses,
          expiresAt,
          nowMs,
        })
        return jsonResponse(200, inv)
      } catch (err) {
        return mapRepoError(err, 'failed to create invite code')
      }
    }

    if (method === 'GET' && path === '/api/v1/admin/invites') {
      const invites = await repo.listInviteCodes()
      return jsonResponse(200, { items: invites })
    }

    if (method === 'GET' && path === '/api/v1/admin/users') {
      const users = await repo.listUsers()
      return jsonResponse(200, {
        items: users.map((u) => ({
          id: u.id,
          username: u.username,
          usedBytes: u.usedBytes,
          quotaBytes: u.quotaBytes,
          isDisabled: u.isDisabled,
          createdAt: u.createdAt,
        })),
      })
    }

    if (method === 'POST' && path === '/api/v1/admin/users') {
      const body = await readJsonBody<{
        username?: string
        password?: string
        quotaMB?: number
      }>(request, DEFAULT_BODY_LIMIT_BYTES)
      if (!body.ok) return body.resp
      const username = (body.data.username || '').trim()
      const password = body.data.password || ''
      if (!username || !password) {
        return errorResponse(400, ErrCodeBadRequest, 'username and password are required')
      }
      const quotaBytes =
        body.data.quotaMB && body.data.quotaMB > 0
          ? body.data.quotaMB * BYTES_PER_MB
          : cfg.defaultUserQuotaBytes
      try {
        const pwHash = await hashPassword(password)
        const u = await repo.createUser({
          username,
          passwordHash: pwHash,
          quotaBytes,
          nowMs,
        })
        return jsonResponse(200, {
          id: u.id,
          username: u.username,
          usedBytes: u.usedBytes,
          quotaBytes: u.quotaBytes,
          isDisabled: u.isDisabled,
        })
      } catch (err) {
        return mapRepoError(err, 'failed to create user')
      }
    }

    if (method === 'POST' && path === '/api/v1/admin/users/quota') {
      const body = await readJsonBody<{ target?: string; quotaMB?: number }>(
        request,
        DEFAULT_BODY_LIMIT_BYTES,
      )
      if (!body.ok) return body.resp
      const quotaMB = Number(body.data.quotaMB || 0)
      if (!body.data.target || quotaMB <= 0) {
        return errorResponse(400, ErrCodeBadRequest, 'target and positive quotaMB are required')
      }
      try {
        const u = await repo.setUserQuotaBytes(body.data.target, quotaMB * BYTES_PER_MB, nowMs)
        return jsonResponse(200, {
          id: u.id,
          username: u.username,
          usedBytes: u.usedBytes,
          quotaBytes: u.quotaBytes,
        })
      } catch (err) {
        return mapRepoError(err, 'failed to update quota')
      }
    }

    if (method === 'POST' && path === '/api/v1/admin/users/status') {
      const body = await readJsonBody<{ target?: string; disabled?: boolean }>(
        request,
        DEFAULT_BODY_LIMIT_BYTES,
      )
      if (!body.ok) return body.resp
      const disabled = Boolean(body.data.disabled)
      try {
        const u = await repo.setUserDisabled(body.data.target || '', disabled, nowMs)
        if (disabled) {
          const p = notifyUserHubDisconnect(env.USER_HUB, u.id, WSFrameUserDisabled).catch(() => {})
          if (ctx) ctx.waitUntil(p)
        }
        return jsonResponse(200, {
          id: u.id,
          username: u.username,
          isDisabled: u.isDisabled,
        })
      } catch (err) {
        return mapRepoError(err, 'failed to update user status')
      }
    }

    if (method === 'POST' && path === '/api/v1/admin/gc') {
      const stats = await repo.runGarbageCollection({
        nowMs,
        tombstoneRetentionDays: cfg.tombstoneRetentionDays,
      })
      if (stats.deletedS3Keys.length > 0) {
        await objStore.removeMany(stats.deletedS3Keys)
      }
      return jsonResponse(200, stats)
    }

    return errorResponse(404, ErrCodeNotFound, 'admin endpoint not found')
  }

  // ==================== 公开认证接口 ====================
  if (method === 'POST' && path === '/api/v1/auth/register') {
    const body = await readJsonBody<{
      username?: string
      password?: string
      inviteCode?: string
      deviceId?: string
      deviceName?: string
      platform?: string
    }>(request, DEFAULT_BODY_LIMIT_BYTES)
    if (!body.ok) return body.resp

    if (cfg.registrationMode === 'closed') {
      return errorResponse(403, ErrCodeRegistrationClosed, 'new user registration is closed')
    }

    const username = (body.data.username || '').trim()
    const password = body.data.password || ''
    const deviceId = (body.data.deviceId || '').trim()
    if (!username || username.length > 64 || !password || !deviceId || deviceId.length > 128) {
      return errorResponse(400, ErrCodeBadRequest, 'username, password, and deviceId are required')
    }

    const inviteCode = (body.data.inviteCode || '').trim()
    if (cfg.registrationMode === 'invite_code') {
      if (!inviteCode) {
        return errorResponse(400, ErrCodeInvalidInviteCode, 'invite code is required')
      }
      const inv = await repo.getInviteCode(inviteCode)
      if (!inv || inv.usedCount >= inv.maxUses || (inv.expiresAt !== null && inv.expiresAt <= nowMs)) {
        return errorResponse(400, ErrCodeInvalidInviteCode, 'invalid or expired invite code')
      }
    }

    try {
      const passwordHash = await hashPassword(password)
      const refresh = await generateRefreshToken(nowMs)
      const { user } = await repo.registerUser({
        username,
        passwordHash,
        quotaBytes: cfg.defaultUserQuotaBytes,
        consumeInvite: cfg.registrationMode === 'invite_code',
        inviteCode,
        deviceId,
        deviceName: (body.data.deviceName || '').trim(),
        platform: (body.data.platform || '').trim(),
        refreshTokenHash: refresh.tokenHash,
        refreshExpiresAt: refresh.expiresAtMs,
        lastIp: extractClientIP(request),
        nowMs,
      })
      const access = await issueAccessToken(env.JWT_SECRET, user.id, deviceId, nowMs)
      return jsonResponse(200, {
        userId: user.id,
        username: user.username,
        accessToken: access.token,
        refreshToken: refresh.rawToken,
        expiresAt: access.expiresAtMs,
        quotaBytes: user.quotaBytes,
        usedBytes: user.usedBytes,
        vault: { initialized: false, vaultEpoch: 0 },
      })
    } catch (err) {
      return mapRepoError(err, 'failed to register user')
    }
  }

  if (method === 'POST' && path === '/api/v1/auth/login') {
    const body = await readJsonBody<{
      username?: string
      password?: string
      deviceId?: string
      deviceName?: string
      platform?: string
    }>(request, DEFAULT_BODY_LIMIT_BYTES)
    if (!body.ok) return body.resp

    const username = (body.data.username || '').trim()
    const password = body.data.password || ''
    const deviceId = (body.data.deviceId || '').trim()
    if (!username || !password || !deviceId || deviceId.length > 128) {
      return errorResponse(400, ErrCodeBadRequest, 'username, password, and deviceId are required')
    }

    const user = await repo.getUserByUsername(username)
    if (!user) {
      return errorResponse(401, ErrCodeInvalidCredentials, 'invalid username or password')
    }
    const ok = await verifyPassword(password, user.passwordHash)
    if (!ok) {
      return errorResponse(401, ErrCodeInvalidCredentials, 'invalid username or password')
    }
    if (user.isDisabled) {
      return errorResponse(403, ErrCodeUserDisabled, 'user account is disabled')
    }

    try {
      const refresh = await generateRefreshToken(nowMs)
      await repo.upsertDeviceSession({
        userId: user.id,
        deviceId,
        deviceName: (body.data.deviceName || '').trim(),
        platform: (body.data.platform || '').trim(),
        refreshTokenHash: refresh.tokenHash,
        refreshExpiresAt: refresh.expiresAtMs,
        lastIp: extractClientIP(request),
        nowMs,
      })
      const vault = await repo.getVault(user.id)
      const access = await issueAccessToken(env.JWT_SECRET, user.id, deviceId, nowMs)
      return jsonResponse(200, {
        userId: user.id,
        username: user.username,
        accessToken: access.token,
        refreshToken: refresh.rawToken,
        expiresAt: access.expiresAtMs,
        quotaBytes: user.quotaBytes,
        usedBytes: user.usedBytes,
        vault,
      })
    } catch (err) {
      return mapRepoError(err, 'failed to create device session')
    }
  }

  if (method === 'POST' && path === '/api/v1/auth/refresh') {
    const body = await readJsonBody<{
      userId?: string
      deviceId?: string
      refreshToken?: string
    }>(request, DEFAULT_BODY_LIMIT_BYTES)
    if (!body.ok) return body.resp

    const userId = (body.data.userId || '').trim()
    const deviceId = (body.data.deviceId || '').trim()
    const oldRaw = (body.data.refreshToken || '').trim()
    if (!userId || !deviceId || !oldRaw) {
      return errorResponse(400, ErrCodeBadRequest, 'userId, deviceId, and refreshToken are required')
    }

    try {
      const oldTokenHash = await sha256Hex(oldRaw)
      const nextRefresh = await generateRefreshToken(nowMs)
      await repo.rotateRefreshToken({
        userId,
        deviceId,
        oldTokenHash,
        newTokenHash: nextRefresh.tokenHash,
        newExpiresAt: nextRefresh.expiresAtMs,
        lastIp: extractClientIP(request),
        nowMs,
      })
      const access = await issueAccessToken(env.JWT_SECRET, userId, deviceId, nowMs)
      return jsonResponse(200, {
        accessToken: access.token,
        refreshToken: nextRefresh.rawToken,
        expiresAt: access.expiresAtMs,
      })
    } catch (err) {
      if (err instanceof RepoError && err.kind === 'USER_NOT_FOUND') {
        return errorResponse(401, ErrCodeUnauthorized, 'invalid or expired refresh token')
      }
      return mapRepoError(err, 'failed to rotate refresh token')
    }
  }

  // ==================== 受保护路由统一 JWT + 设备状态鉴权 ====================
  let token = extractBearerToken(request)
  if (!token && path === '/api/v1/sync/ws') {
    token = (url.searchParams.get('access_token') || '').trim()
  }
  if (!token) {
    return errorResponse(401, ErrCodeUnauthorized, 'missing bearer token')
  }

  const claims = await verifyAccessToken(env.JWT_SECRET, token, nowMs)
  if (!claims) {
    return errorResponse(401, ErrCodeUnauthorized, 'invalid or expired access token')
  }

  try {
    const devStatus = await repo.getDeviceAuthStatus(claims.userId, claims.deviceId)
    if (devStatus.userDisabled) {
      return errorResponse(403, ErrCodeUserDisabled, 'user account is disabled')
    }
    if (devStatus.deviceRevoked) {
      return errorResponse(403, ErrCodeDeviceRevoked, 'device session has been revoked')
    }
  } catch (err) {
    if (err instanceof RepoError && err.kind === 'USER_NOT_FOUND') {
      return errorResponse(401, ErrCodeUnauthorized, 'user not found')
    }
    return errorResponse(500, ErrCodeInternal, 'failed to verify device status')
  }

  const session = claims

  // ==================== 会话与设备管理 ====================
  if (method === 'POST' && path === '/api/v1/auth/logout') {
    try {
      await repo.revokeDevice(session.userId, session.deviceId, nowMs)
    } catch (err) {
      if (!(err instanceof RepoError && err.kind === 'DEVICE_NOT_FOUND')) {
        return errorResponse(500, ErrCodeInternal, 'failed to revoke session')
      }
    }
    const p = notifyUserHubDisconnect(
      env.USER_HUB,
      session.userId,
      WSFrameDeviceRevoked,
      session.deviceId,
    ).catch(() => {})
    if (ctx) ctx.waitUntil(p)
    return jsonResponse(200, { ok: true })
  }

  if (method === 'GET' && path === '/api/v1/devices') {
    const devices = await repo.listActiveDevices(session.userId)
    return jsonResponse(
      200,
      devices.map((d) => ({
        deviceId: d.deviceId,
        deviceName: d.deviceName,
        platform: d.platform,
        lastSeenAt: d.lastSeenAt,
        isCurrent: d.deviceId === session.deviceId,
      })),
    )
  }

  if (path.startsWith('/api/v1/devices/')) {
    const targetDeviceId = decodeURIComponent(path.slice('/api/v1/devices/'.length)).trim()
    if (!targetDeviceId) {
      return errorResponse(400, ErrCodeBadRequest, 'deviceId is required')
    }
    if (method === 'PATCH') {
      const body = await readJsonBody<{ deviceName?: string }>(request, DEFAULT_BODY_LIMIT_BYTES)
      if (!body.ok) return body.resp
      const newName = (body.data.deviceName || '').trim()
      if (!newName || newName.length > 128) {
        return errorResponse(400, ErrCodeBadRequest, 'valid deviceId and deviceName are required')
      }
      try {
        await repo.renameDevice(session.userId, targetDeviceId, newName, nowMs)
        return jsonResponse(200, { ok: true })
      } catch (err) {
        return mapRepoError(err, 'failed to rename device')
      }
    }
    if (method === 'DELETE') {
      if (targetDeviceId === session.deviceId) {
        return errorResponse(
          400,
          ErrCodeBadRequest,
          'cannot revoke current device; use /api/v1/auth/logout instead',
        )
      }
      try {
        await repo.revokeDevice(session.userId, targetDeviceId, nowMs)
        const p = notifyUserHubDisconnect(
          env.USER_HUB,
          session.userId,
          WSFrameDeviceRevoked,
          targetDeviceId,
        ).catch(() => {})
        if (ctx) ctx.waitUntil(p)
        return jsonResponse(200, { ok: true })
      } catch (err) {
        return mapRepoError(err, 'failed to revoke device')
      }
    }
  }

  // ==================== 零知识保险库与前向安全棘轮 ====================
  if (method === 'GET' && path === '/api/v1/vault') {
    const meta = await repo.getVault(session.userId)
    return jsonResponse(200, meta)
  }

  if (method === 'PUT' && path === '/api/v1/vault') {
    const body = await readJsonBody<{
      expectedEpoch?: number
      keyGen?: number
      vaultPubKey?: string
      vaultSalt?: string
      kdfTime?: number
      kdfMemoryKB?: number
      kdfThreads?: number
      wrappedVaultKey?: string
      wrappedChainKey?: string
    }>(request, DEFAULT_BODY_LIMIT_BYTES)
    if (!body.ok) return body.resp

    try {
      const vaultSalt = decodeBase64Field(body.data.vaultSalt)
      const wrappedVaultKey = decodeBase64Field(body.data.wrappedVaultKey)
      if (!vaultSalt || !wrappedVaultKey) {
        return errorResponse(400, ErrCodeBadRequest, 'vaultSalt and wrappedVaultKey are required')
      }
      const meta = await repo.putVault(
        session.userId,
        {
          expectedEpoch: Number(body.data.expectedEpoch ?? -1),
          keyGen: Number(body.data.keyGen ?? 0),
          vaultPubKey: decodeBase64Field(body.data.vaultPubKey),
          vaultSalt,
          kdfTime: Number(body.data.kdfTime ?? 0),
          kdfMemoryKB: Number(body.data.kdfMemoryKB ?? 0),
          kdfThreads: Number(body.data.kdfThreads ?? 0),
          wrappedVaultKey,
          wrappedChainKey: decodeBase64Field(body.data.wrappedChainKey),
        },
        nowMs,
      )
      return jsonResponse(200, meta)
    } catch (err) {
      if (err instanceof RepoError) {
        return mapRepoError(err, 'failed to save vault metadata')
      }
      return errorResponse(400, ErrCodeBadRequest, 'invalid vault parameters')
    }
  }

  if (method === 'POST' && path === '/api/v1/vault/reset') {
    const body = await readJsonBody<{
      expectedEpoch?: number
      keyGen?: number
      vaultPubKey?: string
      vaultSalt?: string
      kdfTime?: number
      kdfMemoryKB?: number
      kdfThreads?: number
      wrappedVaultKey?: string
      wrappedChainKey?: string
    }>(request, DEFAULT_BODY_LIMIT_BYTES)
    if (!body.ok) return body.resp

    try {
      const vaultSalt = decodeBase64Field(body.data.vaultSalt)
      const wrappedVaultKey = decodeBase64Field(body.data.wrappedVaultKey)
      if (!vaultSalt || !wrappedVaultKey) {
        return errorResponse(400, ErrCodeBadRequest, 'vaultSalt and wrappedVaultKey are required')
      }
      const res = await repo.resetVault(
        session.userId,
        {
          expectedEpoch: Number(body.data.expectedEpoch ?? -1),
          keyGen: Number(body.data.keyGen ?? 0),
          vaultPubKey: decodeBase64Field(body.data.vaultPubKey),
          vaultSalt,
          kdfTime: Number(body.data.kdfTime ?? 0),
          kdfMemoryKB: Number(body.data.kdfMemoryKB ?? 0),
          kdfThreads: Number(body.data.kdfThreads ?? 0),
          wrappedVaultKey,
          wrappedChainKey: decodeBase64Field(body.data.wrappedChainKey),
        },
        nowMs,
      )
      enqueueDeleteKeys(res.deletedS3Keys)
      const p = notifyUserHubBroadcast(
        env.USER_HUB,
        session.userId,
        { type: WSFrameVaultReset, vaultEpoch: res.vault.vaultEpoch },
        session.deviceId,
      ).catch(() => {})
      if (ctx) ctx.waitUntil(p)
      return jsonResponse(200, res.vault)
    } catch (err) {
      if (err instanceof RepoError) {
        return mapRepoError(err, 'failed to reset vault')
      }
      return errorResponse(400, ErrCodeBadRequest, 'invalid reset vault parameters')
    }
  }

  if (method === 'GET' && path === '/api/v1/vault/ratchet-headers') {
    const epochStr = (url.searchParams.get('vault_epoch') || '').trim()
    const vaultEpoch = Number.parseInt(epochStr, 10)
    if (!epochStr || !Number.isInteger(vaultEpoch) || vaultEpoch <= 0) {
      return errorResponse(400, ErrCodeBadRequest, 'valid vault_epoch query parameter is required')
    }
    try {
      const resp = await repo.getRatchetHeaders(session.userId, vaultEpoch)
      return jsonResponse(200, resp)
    } catch (err) {
      return mapRepoError(err, 'failed to load ratchet headers')
    }
  }

  if (method === 'POST' && path === '/api/v1/vault/ratchet') {
    const body = await readJsonBody<{
      vaultEpoch?: number
      expectedKeyGen?: number
      newKeyGen?: number
      wrappedChainKey?: string
      items?: Array<{
        entityType: string
        entityId: string
        expectedSeq: number
        newDekWrap: string
      }>
    }>(request, PUSH_BODY_LIMIT_BYTES)
    if (!body.ok) return body.resp

    try {
      const wrappedCK = decodeBase64Field(body.data.wrappedChainKey)
      if (!wrappedCK) {
        return errorResponse(400, ErrCodeBadRequest, 'wrappedChainKey is required')
      }
      const parsedItems = (body.data.items || []).map((it) => {
        const wrap = decodeBase64Field(it.newDekWrap)
        if (!wrap) throw new Error('missing newDekWrap')
        return {
          entityType: String(it.entityType || ''),
          entityId: String(it.entityId || ''),
          expectedSeq: Number(it.expectedSeq || 0),
          newDekWrap: wrap,
        }
      })
      const meta = await repo.ratchetVault(
        session.userId,
        {
          vaultEpoch: Number(body.data.vaultEpoch || 0),
          expectedKeyGen: Number(body.data.expectedKeyGen || 0),
          newKeyGen: Number(body.data.newKeyGen || 0),
          wrappedChainKey: wrappedCK,
          items: parsedItems,
        },
        nowMs,
      )
      const p = notifyUserHubBroadcast(
        env.USER_HUB,
        session.userId,
        { type: WSFrameVaultRatchet, vaultEpoch: meta.vaultEpoch, keyGen: meta.keyGen },
        session.deviceId,
      ).catch(() => {})
      if (ctx) ctx.waitUntil(p)
      return jsonResponse(200, meta)
    } catch (err) {
      if (err instanceof RepoError) {
        return mapRepoError(err, 'failed to ratchet vault')
      }
      return errorResponse(400, ErrCodeBadRequest, 'invalid ratchet request')
    }
  }

  // ==================== 两阶段加密 Blob 直传与下载接口 ====================
  if (method === 'POST' && path === '/api/v1/blobs/presign-upload') {
    const body = await readJsonBody<{
      vaultEpoch?: number
      items?: Array<{ blobId: string; kind: string; cipherBytes: number }>
    }>(request, DEFAULT_BODY_LIMIT_BYTES)
    if (!body.ok) return body.resp

    const items = body.data.items || []
    if (!Array.isArray(items) || items.length > MaxPresignBatchSize) {
      return errorResponse(400, ErrCodeBadRequest, 'presign-upload batch exceeds maximum size of 50')
    }
    for (const it of items) {
      if (!isValidHex64(it?.blobId)) {
        return errorResponse(400, ErrCodeBadRequest, 'blobId must be a 64-character lowercase hex string')
      }
      if (it.kind !== BlobKindThumb && it.kind !== BlobKindBlob) {
        return errorResponse(400, ErrCodeBadRequest, 'blob kind must be thumb or blob')
      }
      if (
        !Number.isInteger(it.cipherBytes) ||
        it.cipherBytes <= 0 ||
        it.cipherBytes > cfg.maxSingleBlobBytes
      ) {
        return errorResponse(
          400,
          ErrCodeBadRequest,
          'cipherBytes is out of allowed single-blob size bounds',
        )
      }
    }

    try {
      const prep = await repo.prepareBlobUploads(
        session.userId,
        Number(body.data.vaultEpoch || 0),
        items,
        nowMs,
      )
      enqueueDeleteKeys(prep.replacedS3Keys)

      const baseOrigin = resolvePublicBaseOrigin(request, env)
      const urlCache = new Map<string, string>()
      const out: Array<{ blobId: string; exists: boolean; uploadUrl?: string }> = []

      for (const p of prep.items) {
        if (p.exists) {
          out.push({ blobId: p.blobId, exists: true })
          continue
        }
        let uploadUrl = urlCache.get(p.s3Key)
        if (!uploadUrl) {
          uploadUrl = await signStorageURL(
            baseOrigin,
            env.JWT_SECRET,
            'PUT',
            p.s3Key,
            nowMs + PRESIGN_PUT_EXPIRY_MS,
          )
          urlCache.set(p.s3Key, uploadUrl)
        }
        out.push({ blobId: p.blobId, exists: false, uploadUrl })
      }
      return jsonResponse(200, { items: out })
    } catch (err) {
      return mapRepoError(err, 'failed to prepare blob uploads')
    }
  }

  if (method === 'POST' && path === '/api/v1/blobs/confirm') {
    const body = await readJsonBody<{ vaultEpoch?: number; blobIds?: string[] }>(
      request,
      DEFAULT_BODY_LIMIT_BYTES,
    )
    if (!body.ok) return body.resp

    const blobIds = body.data.blobIds || []
    if (!Array.isArray(blobIds) || blobIds.length > MaxPresignBatchSize) {
      return errorResponse(400, ErrCodeBadRequest, 'confirm batch exceeds maximum size of 50')
    }
    for (const bid of blobIds) {
      if (!isValidHex64(bid)) {
        return errorResponse(400, ErrCodeBadRequest, 'blobId must be a 64-character lowercase hex string')
      }
    }

    const vaultEpoch = Number(body.data.vaultEpoch || 0)
    const deduped = Array.from(new Set(blobIds))

    try {
      const blobs = await repo.getBlobsByIDs(session.userId, vaultEpoch, deduped)
      const byId = new Map(blobs.map((b) => [b.blobId, b]))

      const missingRecord = deduped.filter((bid) => !byId.has(bid))
      if (missingRecord.length > 0) {
        return errorResponse(400, ErrCodeMissingBlob, 'blob upload record not found', {
          missingBlobIds: missingRecord,
        })
      }

      const missingObj: string[] = []
      let sizeMismatch = false
      for (const bid of deduped) {
        const b = byId.get(bid)!
        if (b.status === 'ready') continue
        const actualSize = await objStore.stat(b.s3Key)
        if (actualSize === null) {
          missingObj.push(bid)
          continue
        }
        if (actualSize !== b.cipherBytes) {
          await objStore.remove(b.s3Key)
          await repo.deletePendingBlob(session.userId, b.blobId, b.s3Key)
          sizeMismatch = true
        }
      }
      if (sizeMismatch) {
        return errorResponse(
          400,
          ErrCodeBlobSizeMismatch,
          'uploaded object byte size does not match expected cipherBytes',
        )
      }
      if (missingObj.length > 0) {
        return errorResponse(400, ErrCodeMissingBlob, 'uploaded blob object not found', {
          missingBlobIds: missingObj,
        })
      }

      const res = await repo.confirmBlobUploads(session.userId, vaultEpoch, deduped, nowMs)
      return jsonResponse(200, res)
    } catch (err) {
      return mapRepoError(err, 'failed to confirm blob uploads')
    }
  }

  if (method === 'POST' && path === '/api/v1/blobs/presign-download') {
    const body = await readJsonBody<{ vaultEpoch?: number; blobIds?: string[] }>(
      request,
      DEFAULT_BODY_LIMIT_BYTES,
    )
    if (!body.ok) return body.resp

    const blobIds = body.data.blobIds || []
    if (!Array.isArray(blobIds) || blobIds.length > MaxPresignBatchSize) {
      return errorResponse(
        400,
        ErrCodeBadRequest,
        'presign-download batch exceeds maximum size of 50',
      )
    }
    for (const bid of blobIds) {
      if (!isValidHex64(bid)) {
        return errorResponse(400, ErrCodeBadRequest, 'blobId must be a 64-character lowercase hex string')
      }
    }

    try {
      const s3Keys = await repo.getDownloadBlobs(
        session.userId,
        Number(body.data.vaultEpoch || 0),
        Array.from(new Set(blobIds)),
      )
      const baseOrigin = resolvePublicBaseOrigin(request, env)
      const urls: Record<string, string> = {}
      for (const [bid, s3Key] of Object.entries(s3Keys)) {
        urls[bid] = await signStorageURL(
          baseOrigin,
          env.JWT_SECRET,
          'GET',
          s3Key,
          nowMs + PRESIGN_GET_EXPIRY_MS,
        )
      }
      return jsonResponse(200, { urls })
    } catch (err) {
      return mapRepoError(err, 'failed to query download blobs')
    }
  }

  // ==================== 增量实体同步与 WebSocket 控制流 ====================
  if (method === 'POST' && path === '/api/v1/sync/push') {
    const body = await readJsonBody<{ vaultEpoch?: number; items?: PushEntityItemDTO[] }>(
      request,
      PUSH_BODY_LIMIT_BYTES,
    )
    if (!body.ok) return body.resp

    const items = body.data.items || []
    if (!Array.isArray(items) || items.length > MaxPushBatchSize) {
      return errorResponse(400, ErrCodeBadRequest, 'push batch exceeds maximum size of 100')
    }

    const parsedItems: Array<PushEntityItemDTO & { rawCiphertext?: Uint8Array }> = []
    for (const it of items) {
      if (
        !it ||
        !ValidEntityTypes.has(it.entityType) ||
        typeof it.entityId !== 'string' ||
        !it.entityId.trim() ||
        !Number.isInteger(it.clientUpdatedAt) ||
        it.clientUpdatedAt <= 0
      ) {
        return errorResponse(400, ErrCodeBadRequest, 'invalid push entity fields')
      }
      const idErr = validateCompositeEntityId(it.entityType, it.entityId)
      if (idErr) {
        return errorResponse(400, ErrCodeBadRequest, idErr)
      }

      if (it.deletedAt != null) {
        if (!Number.isInteger(it.deletedAt) || it.deletedAt <= 0) {
          return errorResponse(400, ErrCodeBadRequest, 'deletedAt must be positive')
        }
        parsedItems.push(it)
      } else {
        let rawCipher: Uint8Array | null
        try {
          rawCipher = decodeBase64Field(it.ciphertext)
        } catch {
          return errorResponse(400, ErrCodeBadRequest, 'invalid base64 ciphertext')
        }
        if (!rawCipher || rawCipher.length === 0) {
          return errorResponse(400, ErrCodeBadRequest, 'non-deleted entity must include ciphertext')
        }
        for (const bid of it.blobIds || []) {
          if (!isValidHex64(bid)) {
            return errorResponse(
              400,
              ErrCodeBadRequest,
              'entity blobId must be a 64-character lowercase hex string',
            )
          }
        }
        parsedItems.push({ ...it, rawCiphertext: rawCipher })
      }
    }

    try {
      const res = await repo.pushEntities(
        session.userId,
        session.deviceId,
        Number(body.data.vaultEpoch || 0),
        parsedItems,
      )
      if (res.maxSeq > 0) {
        const p = notifyUserHubBroadcast(env.USER_HUB, session.userId, {
          type: WSFramePoke,
          latestSeq: res.maxSeq,
          fromDeviceId: session.deviceId,
        }).catch(() => {})
        if (ctx) ctx.waitUntil(p)
      }
      const payload: Record<string, unknown> = {
        maxSeq: res.maxSeq,
        usedBytes: res.usedBytes,
        quotaBytes: res.quotaBytes,
      }
      if (res.conflicts.length > 0) {
        payload.conflicts = res.conflicts
      }
      return jsonResponse(200, payload)
    } catch (err) {
      return mapRepoError(err, 'failed to push entities')
    }
  }

  if (method === 'GET' && path === '/api/v1/sync/changes') {
    const epochStr = (url.searchParams.get('vault_epoch') || '').trim()
    if (!epochStr || !/^-?[0-9]+$/.test(epochStr)) {
      return errorResponse(400, ErrCodeBadRequest, 'valid vault_epoch query parameter is required')
    }
    const vaultEpoch = Number.parseInt(epochStr, 10)

    let afterSeq = 0
    const rawAfter = (url.searchParams.get('after_seq') || '').trim()
    if (rawAfter) {
      if (!/^[0-9]+$/.test(rawAfter)) {
        return errorResponse(400, ErrCodeBadRequest, 'after_seq must be a non-negative integer')
      }
      afterSeq = Number.parseInt(rawAfter, 10)
    }

    let limit = DefaultPullLimit
    const rawLimit = (url.searchParams.get('limit') || '').trim()
    if (rawLimit) {
      if (!/^[0-9]+$/.test(rawLimit) || Number.parseInt(rawLimit, 10) <= 0) {
        return errorResponse(400, ErrCodeBadRequest, 'limit must be a positive integer')
      }
      limit = Number.parseInt(rawLimit, 10)
    }

    const snapshot = url.searchParams.get('snapshot') || ''
    if (snapshot !== '' && snapshot !== 'all' && snapshot !== 'phrases') {
      return errorResponse(400, ErrCodeBadRequest, 'invalid snapshot scope')
    }
    const excludeDeviceId = (url.searchParams.get('exclude_device_id') || '').trim()

    try {
      const res = await repo.pullChanges(session.userId, vaultEpoch, afterSeq, limit, {
        excludeDeviceId,
        snapshot,
      })
      return jsonResponse(200, res)
    } catch (err) {
      return mapRepoError(err, 'failed to pull changes')
    }
  }

  if (method === 'GET' && path === '/api/v1/sync/ws') {
    const id = env.USER_HUB.idFromName(session.userId)
    const stub = env.USER_HUB.get(id)
    const doUrl = new URL('https://user-hub/ws')
    doUrl.searchParams.set('device_id', session.deviceId)
    return stub.fetch(new Request(doUrl.toString(), request))
  }

  return errorResponse(404, ErrCodeNotFound, 'route not found')
}

export default {
  async fetch(request: Request, env: Env, ctx: ExecutionContext): Promise<Response> {
    return handleWorkerRequest(request, env, ctx)
  },

  async scheduled(_controller: ScheduledController, env: Env, ctx: ExecutionContext): Promise<void> {
    const cfg = parseRuntimeConfig(env)
    const repo = new D1Repository(env.DB)
    const objStore = createObjectStore(env)
    ctx.waitUntil(
      (async () => {
        const stats = await repo.runGarbageCollection({
          nowMs: Date.now(),
          tombstoneRetentionDays: cfg.tombstoneRetentionDays,
        })
        if (stats.deletedS3Keys.length > 0) {
          await objStore.removeMany(stats.deletedS3Keys)
        }
      })(),
    )
  },
}
