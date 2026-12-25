export const CipherVersionV1 = 0x01
export const CipherVersionV2 = 0x02

export const VaultSaltLen = 32
export const WrappedVaultKeyLen = 73
export const WrappedChainKeyLen = 105
export const X25519PublicKeyLen = 32
export const EntityHeaderLenV2 = 78
export const EntityMinBodyLenV2 = 40

export const MinKDFTime = 1
export const MaxKDFTime = 10
export const MinKDFMemoryKB = 16 * 1024
export const MaxKDFMemoryKB = 256 * 1024
export const MinKDFThreads = 1
export const MaxKDFThreads = 8

const PBKDF2_ITERATIONS = 100_000
const ACCESS_TOKEN_TTL_MS = 15 * 60 * 1000
const REFRESH_TOKEN_TTL_MS = 30 * 24 * 60 * 60 * 1000

const textEncoder = new TextEncoder()
const textDecoder = new TextDecoder()

export function bytesToBase64(bytes: Uint8Array): string {
  let binary = ''
  const chunk = 0x8000
  for (let i = 0; i < bytes.length; i += chunk) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunk))
  }
  return btoa(binary)
}

export function base64ToBytes(b64: string): Uint8Array {
  const cleaned = b64.trim()
  if (cleaned === '') {
    return new Uint8Array(0)
  }
  const binary = atob(cleaned)
  const out = new Uint8Array(binary.length)
  for (let i = 0; i < binary.length; i++) {
    out[i] = binary.charCodeAt(i)
  }
  return out
}

export function bytesToBase64Url(bytes: Uint8Array): string {
  return bytesToBase64(bytes).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/g, '')
}

export function base64UrlToBytes(b64url: string): Uint8Array {
  let s = b64url.replace(/-/g, '+').replace(/_/g, '/')
  const pad = s.length % 4
  if (pad === 2) s += '=='
  else if (pad === 3) s += '='
  else if (pad === 1) throw new Error('invalid base64url length')
  return base64ToBytes(s)
}

export function bytesToHex(bytes: Uint8Array): string {
  let out = ''
  for (let i = 0; i < bytes.length; i++) {
    out += bytes[i].toString(16).padStart(2, '0')
  }
  return out
}

export function concatBytes(a: Uint8Array, b: Uint8Array): Uint8Array {
  const out = new Uint8Array(a.length + b.length)
  out.set(a, 0)
  out.set(b, a.length)
  return out
}

export function toUint8Array(val: unknown): Uint8Array | null {
  if (val == null) return null
  if (val instanceof Uint8Array) return val
  if (val instanceof ArrayBuffer) return new Uint8Array(val)
  if (ArrayBuffer.isView(val)) {
    return new Uint8Array(val.buffer, val.byteOffset, val.byteLength)
  }
  if (Array.isArray(val)) {
    return new Uint8Array(val)
  }
  return null
}

export function timingSafeEqualBytes(a: Uint8Array, b: Uint8Array): boolean {
  if (a.length !== b.length) return false
  let diff = 0
  for (let i = 0; i < a.length; i++) {
    diff |= a[i] ^ b[i]
  }
  return diff === 0
}

export function timingSafeEqualStrings(a: string, b: string): boolean {
  const ab = textEncoder.encode(a)
  const bb = textEncoder.encode(b)
  if (ab.length !== bb.length) return false
  return timingSafeEqualBytes(ab, bb)
}

export async function sha256Bytes(data: Uint8Array): Promise<Uint8Array> {
  const digest = await crypto.subtle.digest('SHA-256', data)
  return new Uint8Array(digest)
}

export async function sha256Hex(input: string): Promise<string> {
  const digest = await sha256Bytes(textEncoder.encode(input))
  return bytesToHex(digest)
}

/**
 * Cloudflare Workers Free Tier CPU 上限为 10ms：
 * 服务端登录口令（非零知识同步主密码）使用 WebCrypto BoringSSL 原生 PBKDF2-HMAC-SHA256 (100,000 次迭代，<1ms CPU)。
 * 零知识同步主密码依旧 100% 在桌面客户端侧通过 64MB Argon2id 派生！
 */
export async function hashPassword(password: string, iterations = PBKDF2_ITERATIONS): Promise<string> {
  if (!password) {
    throw new Error('password must not be empty')
  }
  const salt = crypto.getRandomValues(new Uint8Array(16))
  const baseKey = await crypto.subtle.importKey(
    'raw',
    textEncoder.encode(password),
    'PBKDF2',
    false,
    ['deriveBits'],
  )
  const bits = await crypto.subtle.deriveBits(
    {
      name: 'PBKDF2',
      hash: 'SHA-256',
      salt,
      iterations,
    },
    baseKey,
    256,
  )
  const hash = new Uint8Array(bits)
  return `$pbkdf2-sha256$i=${iterations}$${bytesToBase64Url(salt)}$${bytesToBase64Url(hash)}`
}

export async function verifyPassword(password: string, encodedHash: string): Promise<boolean> {
  if (!password || !encodedHash) return false
  const parts = encodedHash.split('$')
  // ["", "pbkdf2-sha256", "i=100000", "<salt>", "<hash>"]
  if (parts.length !== 5 || parts[1] !== 'pbkdf2-sha256' || !parts[2].startsWith('i=')) {
    return false
  }
  const iterations = Number.parseInt(parts[2].slice(2), 10)
  if (!Number.isFinite(iterations) || iterations < 10_000 || iterations > 1_000_000) {
    return false
  }
  let salt: Uint8Array
  let expected: Uint8Array
  try {
    salt = base64UrlToBytes(parts[3])
    expected = base64UrlToBytes(parts[4])
  } catch {
    return false
  }
  if (salt.length < 16 || expected.length !== 32) {
    return false
  }
  const baseKey = await crypto.subtle.importKey(
    'raw',
    textEncoder.encode(password),
    'PBKDF2',
    false,
    ['deriveBits'],
  )
  const bits = await crypto.subtle.deriveBits(
    {
      name: 'PBKDF2',
      hash: 'SHA-256',
      salt,
      iterations,
    },
    baseKey,
    256,
  )
  return timingSafeEqualBytes(new Uint8Array(bits), expected)
}

export async function generateRefreshToken(nowMs: number): Promise<{
  rawToken: string
  tokenHash: string
  expiresAtMs: number
}> {
  const raw = crypto.getRandomValues(new Uint8Array(32))
  const rawToken = bytesToBase64Url(raw)
  const tokenHash = await sha256Hex(rawToken)
  return {
    rawToken,
    tokenHash,
    expiresAtMs: nowMs + REFRESH_TOKEN_TTL_MS,
  }
}

export function generateInviteCode(): string {
  const alphabet = 'ABCDEFGHJKLMNPQRSTUVWXYZ23456789'
  const rand = crypto.getRandomValues(new Uint8Array(12))
  let out = 'CG-'
  for (let i = 0; i < 12; i++) {
    if (i > 0 && i % 4 === 0) out += '-'
    out += alphabet[rand[i] % alphabet.length]
  }
  return out
}

async function importHmacKey(secret: string, domain: string): Promise<CryptoKey> {
  const keyBytes = await sha256Bytes(textEncoder.encode(`clipgear:${domain}:${secret}`))
  return crypto.subtle.importKey(
    'raw',
    keyBytes,
    { name: 'HMAC', hash: 'SHA-256' },
    false,
    ['sign', 'verify'],
  )
}

export async function issueAccessToken(
  jwtSecret: string,
  userId: string,
  deviceId: string,
  nowMs: number,
): Promise<{ token: string; expiresAtMs: number }> {
  const expiresAtMs = nowMs + ACCESS_TOKEN_TTL_MS
  const header = bytesToBase64Url(textEncoder.encode(JSON.stringify({ alg: 'HS256', typ: 'JWT' })))
  const payload = bytesToBase64Url(
    textEncoder.encode(
      JSON.stringify({
        sub: userId,
        dev: deviceId,
        iat: Math.floor(nowMs / 1000),
        exp: Math.floor(expiresAtMs / 1000),
      }),
    ),
  )
  const signingInput = `${header}.${payload}`
  const key = await importHmacKey(jwtSecret, 'jwt-v1')
  const sig = await crypto.subtle.sign('HMAC', key, textEncoder.encode(signingInput))
  return {
    token: `${signingInput}.${bytesToBase64Url(new Uint8Array(sig))}`,
    expiresAtMs,
  }
}

export async function verifyAccessToken(
  jwtSecret: string,
  token: string,
  nowMs: number,
): Promise<{ userId: string; deviceId: string } | null> {
  const parts = token.split('.')
  if (parts.length !== 3) return null
  const [headerB64, payloadB64, sigB64] = parts
  let sigBytes: Uint8Array
  try {
    const hdr = JSON.parse(textDecoder.decode(base64UrlToBytes(headerB64)))
    if (!hdr || hdr.alg !== 'HS256') return null
    sigBytes = base64UrlToBytes(sigB64)
  } catch {
    return null
  }

  const key = await importHmacKey(jwtSecret, 'jwt-v1')
  const ok = await crypto.subtle.verify(
    'HMAC',
    key,
    sigBytes,
    textEncoder.encode(`${headerB64}.${payloadB64}`),
  )
  if (!ok) return null

  try {
    const claims = JSON.parse(textDecoder.decode(base64UrlToBytes(payloadB64)))
    if (
      typeof claims?.sub !== 'string' ||
      !claims.sub ||
      typeof claims?.dev !== 'string' ||
      !claims.dev ||
      typeof claims?.exp !== 'number'
    ) {
      return null
    }
    if (claims.exp * 1000 <= nowMs) {
      return null
    }
    return { userId: claims.sub, deviceId: claims.dev }
  } catch {
    return null
  }
}

export async function signStorageURL(
  baseOrigin: string,
  jwtSecret: string,
  method: 'PUT' | 'GET',
  s3Key: string,
  expiresAtMs: number,
): Promise<string> {
  const key = await importHmacKey(jwtSecret, 'storage-presign-v1')
  const msg = `${method}\n${s3Key}\n${expiresAtMs}`
  const sig = await crypto.subtle.sign('HMAC', key, textEncoder.encode(msg))
  const sigHex = bytesToHex(new Uint8Array(sig))
  const encodedPath = s3Key
    .split('/')
    .map((seg) => encodeURIComponent(seg))
    .join('/')
  return `${baseOrigin.replace(/\/+$/, '')}/api/v1/storage/objects/${encodedPath}?exp=${expiresAtMs}&sig=${sigHex}`
}

export async function verifyStorageSignature(
  jwtSecret: string,
  method: string,
  s3Key: string,
  expStr: string | null,
  sigHex: string | null,
  nowMs: number,
): Promise<boolean> {
  if (!s3Key || !expStr || !sigHex || !/^[0-9]+$/.test(expStr) || !/^[0-9a-f]{64}$/.test(sigHex)) {
    return false
  }
  const expMs = Number(expStr)
  if (!Number.isSafeInteger(expMs) || expMs < nowMs) {
    return false
  }
  const key = await importHmacKey(jwtSecret, 'storage-presign-v1')
  const msg = `${method.toUpperCase()}\n${s3Key}\n${expMs}`
  const expectedSig = await crypto.subtle.sign('HMAC', key, textEncoder.encode(msg))
  const expectedHex = bytesToHex(new Uint8Array(expectedSig))
  return timingSafeEqualStrings(expectedHex, sigHex)
}

export function isAllZeroBytes(buf: Uint8Array): boolean {
  let acc = 0
  for (let i = 0; i < buf.length; i++) {
    acc |= buf[i]
  }
  return acc === 0
}

export function validateVaultWriteParams(params: {
  expectedEpoch: number
  keyGen: number
  vaultPubKey: Uint8Array | null
  vaultSalt: Uint8Array | null
  kdfTime: number
  kdfMemoryKB: number
  kdfThreads: number
  wrappedVaultKey: Uint8Array | null
  wrappedChainKey: Uint8Array | null
  requireChainKeyForV2: boolean
}): string | null {
  if (!Number.isInteger(params.expectedEpoch) || params.expectedEpoch < 0) {
    return 'invalid expectedEpoch'
  }
  if (!Number.isInteger(params.keyGen) || params.keyGen < 0) {
    return 'invalid keyGen'
  }
  if (!params.vaultSalt || params.vaultSalt.length !== VaultSaltLen) {
    return 'vaultSalt must be 32 bytes'
  }
  if (
    !Number.isInteger(params.kdfTime) ||
    params.kdfTime < MinKDFTime ||
    params.kdfTime > MaxKDFTime ||
    !Number.isInteger(params.kdfMemoryKB) ||
    params.kdfMemoryKB < MinKDFMemoryKB ||
    params.kdfMemoryKB > MaxKDFMemoryKB ||
    !Number.isInteger(params.kdfThreads) ||
    params.kdfThreads < MinKDFThreads ||
    params.kdfThreads > MaxKDFThreads
  ) {
    return 'invalid vault KDF parameters'
  }
  if (!params.wrappedVaultKey || params.wrappedVaultKey.length !== WrappedVaultKeyLen) {
    return 'wrappedVaultKey must be 73 bytes'
  }

  if (params.keyGen === 0) {
    if ((params.vaultPubKey && params.vaultPubKey.length > 0) || (params.wrappedChainKey && params.wrappedChainKey.length > 0)) {
      return 'v1 vault must not include v2 fields'
    }
    return null
  }

  if (
    !params.vaultPubKey ||
    params.vaultPubKey.length !== X25519PublicKeyLen ||
    isAllZeroBytes(params.vaultPubKey)
  ) {
    return 'invalid X25519 vaultPubKey'
  }
  if (params.wrappedVaultKey[0] !== CipherVersionV2) {
    return 'v2 wrappedVaultKey must have version 0x02'
  }
  if (params.requireChainKeyForV2) {
    if (
      !params.wrappedChainKey ||
      params.wrappedChainKey.length !== WrappedChainKeyLen ||
      params.wrappedChainKey[0] !== CipherVersionV2
    ) {
      return 'invalid v2 wrappedChainKey'
    }
  } else if (
    params.wrappedChainKey &&
    params.wrappedChainKey.length > 0 &&
    (params.wrappedChainKey.length !== WrappedChainKeyLen ||
      params.wrappedChainKey[0] !== CipherVersionV2)
  ) {
    return 'invalid v2 wrappedChainKey'
  }
  return null
}

export function inspectEntityHeaderV2(header: Uint8Array): { flags: number; keyGen: number } | null {
  if (header.length < EntityHeaderLenV2 || header[0] !== CipherVersionV2) {
    return null
  }
  const flags = header[1]
  if (flags !== 0x00 && flags !== 0x01) {
    return null
  }
  const view = new DataView(header.buffer, header.byteOffset, header.byteLength)
  const keyGen = view.getUint32(2, false)
  if (keyGen < 1 || keyGen > 0x7fffffff) {
    return null
  }
  return { flags, keyGen }
}

export async function splitEntityEnvelopeV2(envelope: Uint8Array): Promise<{
  dekWrap: Uint8Array
  body: Uint8Array
  bodySha256: Uint8Array
  keyGen: number
} | null> {
  if (envelope.length < EntityHeaderLenV2 + EntityMinBodyLenV2) {
    return null
  }
  const hdrInfo = inspectEntityHeaderV2(envelope.subarray(0, EntityHeaderLenV2))
  if (!hdrInfo) {
    return null
  }
  const dekWrap = envelope.slice(0, EntityHeaderLenV2)
  const body = envelope.slice(EntityHeaderLenV2)
  const bodySha256 = await sha256Bytes(body)
  return {
    dekWrap,
    body,
    bodySha256,
    keyGen: hdrInfo.keyGen,
  }
}
