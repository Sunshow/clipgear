export interface Env {
  DB: D1Database
  USER_HUB: DurableObjectNamespace
  BLOBS?: R2Bucket

  JWT_SECRET: string
  ADMIN_TOKEN?: string
  PUBLIC_BASE_URL?: string

  REGISTRATION_MODE?: string
  DEFAULT_USER_QUOTA_MB?: string
  MAX_SINGLE_BLOB_MB?: string
  TOMBSTONE_RETENTION_DAYS?: string
}

export type RegistrationMode = 'open' | 'invite_code' | 'closed'

export const ErrCodeBadRequest = 'ERR_BAD_REQUEST'
export const ErrCodeUnauthorized = 'ERR_UNAUTHORIZED'
export const ErrCodeInvalidCredentials = 'ERR_INVALID_CREDENTIALS'
export const ErrCodeRegistrationClosed = 'ERR_REGISTRATION_CLOSED'
export const ErrCodeInvalidInviteCode = 'ERR_INVALID_INVITE_CODE'
export const ErrCodeUsernameTaken = 'ERR_USERNAME_TAKEN'
export const ErrCodeUserDisabled = 'ERR_USER_DISABLED'
export const ErrCodeDeviceRevoked = 'ERR_DEVICE_REVOKED'
export const ErrCodeNotFound = 'ERR_NOT_FOUND'
export const ErrCodeVaultEpochMismatch = 'ERR_VAULT_EPOCH_MISMATCH'
export const ErrCodeVaultKeyGenStale = 'ERR_VAULT_KEY_GEN_STALE'
export const ErrCodeRatchetConflict = 'ERR_RATCHET_CONFLICT'
export const ErrCodeQuotaExceeded = 'ERR_QUOTA_EXCEEDED'
export const ErrCodeMissingBlob = 'ERR_MISSING_BLOB'
export const ErrCodeBlobSizeMismatch = 'ERR_BLOB_SIZE_MISMATCH'
export const ErrCodeInternal = 'ERR_INTERNAL'

export const WSFramePoke = 'poke'
export const WSFrameVaultReset = 'vault_reset'
export const WSFrameVaultRatchet = 'vault_ratchet'
export const WSFrameDeviceRevoked = 'device_revoked'
export const WSFrameUserDisabled = 'user_disabled'

export const BlobKindThumb = 'thumb'
export const BlobKindBlob = 'blob'

export const ValidEntityTypes = new Set([
  'clip_item',
  'collection',
  'collection_item',
  'phrase_group',
  'phrase_slot',
  'user_settings',
  'scratch_note',
])

export const MaxPresignBatchSize = 50
export const MaxPushBatchSize = 100
export const DefaultPullLimit = 100
export const MaxPullLimit = 500

export class RepoError extends Error {
  readonly kind:
    | 'INVALID_INPUT'
    | 'USER_NOT_FOUND'
    | 'USERNAME_TAKEN'
    | 'INVALID_INVITE'
    | 'USER_DISABLED'
    | 'DEVICE_REVOKED'
    | 'DEVICE_NOT_FOUND'
    | 'INVALID_REFRESH'
    | 'EPOCH_MISMATCH'
    | 'KEY_GEN_STALE'
    | 'RATCHET_CONFLICT'
    | 'QUOTA_EXCEEDED'
    | 'MISSING_BLOBS'
  readonly currentKeyGen?: number
  readonly missingBlobIds?: string[]

  constructor(
    kind: RepoError['kind'],
    message: string,
    opts?: { currentKeyGen?: number; missingBlobIds?: string[] },
  ) {
    super(message)
    this.kind = kind
    this.currentKeyGen = opts?.currentKeyGen
    this.missingBlobIds = opts?.missingBlobIds
  }
}

export interface VaultMetadataDTO {
  initialized: boolean
  vaultEpoch: number
  keyGen?: number
  vaultPubKey?: string
  vaultSalt?: string
  kdfTime?: number
  kdfMemoryKB?: number
  kdfThreads?: number
  wrappedVaultKey?: string
  wrappedChainKey?: string
}

export interface SyncEntityDTO {
  entityType: string
  entityId: string
  vaultEpoch: number
  ciphertext?: string
  blobIds?: string[]
  clientUpdatedAt: number
  deletedAt?: number
  originDeviceId: string
  serverSeq: number
}

export interface PushEntityItemDTO {
  phraseObservedSeq?: number
  entityType: string
  entityId: string
  ciphertext?: string
  blobIds?: string[]
  clientUpdatedAt: number
  deletedAt?: number
}

export interface UserRecord {
  id: string
  username: string
  passwordHash: string
  quotaBytes: number
  usedBytes: number
  isDisabled: boolean
  createdAt: number
  updatedAt: number
}

export interface InviteRecord {
  code: string
  maxUses: number
  usedCount: number
  expiresAt: number | null
  createdAt: number
}

export interface DeviceRecord {
  userId: string
  deviceId: string
  deviceName: string
  platform: string
  lastSeenAt: number
}

export interface SyncBlobRecord {
  userId: string
  blobId: string
  vaultEpoch: number
  kind: string
  cipherBytes: number
  s3Key: string
  status: 'pending' | 'ready'
  createdAt: number
  updatedAt: number
}

export interface GCStats {
  purgedTombstoneCount: number
  orphanLinkCount: number
  expiredPendingCount: number
  orphanBlobCount: number
  reclaimedBytes: number
  minRetainedSeq: number
  deletedS3Keys: string[]
}
