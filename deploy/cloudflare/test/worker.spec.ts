import assert from 'node:assert/strict'
import { describe, it } from 'node:test'
import {
  bytesToBase64,
  CipherVersionV2,
  EntityHeaderLenV2,
  WrappedChainKeyLen,
  WrappedVaultKeyLen,
} from '../src/crypto.ts'
import { handleWorkerRequest } from '../src/index.ts'
import type { Env } from '../src/types.ts'
import { MemoryR2Bucket, MockUserHubNamespace, SqliteD1Database } from './cf-mocks.ts'

function makeV2Envelope(keyGen: number, payloadBytes: number): Uint8Array {
  const hdr = new Uint8Array(EntityHeaderLenV2)
  hdr[0] = CipherVersionV2
  hdr[1] = 0x00
  new DataView(hdr.buffer).setUint32(2, keyGen, false)
  crypto.getRandomValues(hdr.subarray(6))

  const body = crypto.getRandomValues(new Uint8Array(Math.max(48, payloadBytes)))
  const out = new Uint8Array(hdr.length + body.length)
  out.set(hdr, 0)
  out.set(body, hdr.length)
  return out
}

function makeV2VaultFields(keyGen = 1) {
  const pub = crypto.getRandomValues(new Uint8Array(32))
  pub[0] |= 1
  const salt = crypto.getRandomValues(new Uint8Array(32))
  const wvk = crypto.getRandomValues(new Uint8Array(WrappedVaultKeyLen))
  wvk[0] = CipherVersionV2
  const wck = crypto.getRandomValues(new Uint8Array(WrappedChainKeyLen))
  wck[0] = CipherVersionV2
  return {
    keyGen,
    vaultPubKey: bytesToBase64(pub),
    vaultSalt: bytesToBase64(salt),
    kdfTime: 3,
    kdfMemoryKB: 65536,
    kdfThreads: 4,
    wrappedVaultKey: bytesToBase64(wvk),
    wrappedChainKey: bytesToBase64(wck),
  }
}

async function callWorker(
  env: Env,
  method: string,
  path: string,
  opts?: { token?: string; body?: unknown; rawBody?: Uint8Array; nowMs?: number },
): Promise<Response> {
  const headers = new Headers()
  if (opts?.token) {
    headers.set('Authorization', `Bearer ${opts.token}`)
  }
  let bodyInit: BodyInit | undefined
  if (opts?.rawBody) {
    headers.set('Content-Type', 'application/octet-stream')
    bodyInit = opts.rawBody
  } else if (opts?.body !== undefined) {
    headers.set('Content-Type', 'application/json')
    bodyInit = JSON.stringify(opts.body)
  }
  const url = path.startsWith('http') ? path : `https://clipgear-cf.test${path}`
  const pending: Promise<unknown>[] = []
  const resp = await handleWorkerRequest(
    new Request(url, { method, headers, body: bodyInit }),
    env,
    { waitUntil: (p) => pending.push(p) },
    opts?.nowMs ?? Date.now(),
  )
  await Promise.all(pending)
  return resp
}

describe('Cloudflare Free Tier Worker (D1 + DO Hub + R2 & Pure-D1 Chunked Fallback)', () => {
  for (const storageMode of ['d1-fallback', 'r2-bucket'] as const) {
    it(`supports full zero-knowledge forward-secure sync & multi-chunk blobs in ${storageMode} mode`, async () => {
      const d1 = new SqliteD1Database()
      const hub = new MockUserHubNamespace()
      const r2 = storageMode === 'r2-bucket' ? new MemoryR2Bucket() : undefined

      const env: Env = {
        DB: d1 as unknown as D1Database,
        USER_HUB: hub as unknown as DurableObjectNamespace,
        BLOBS: r2 as unknown as R2Bucket | undefined,
        JWT_SECRET: 'cf-free-tier-super-secret-jwt-signing-key-2026',
        ADMIN_TOKEN: 'cf-admin-master-token-999',
        REGISTRATION_MODE: 'invite_code',
        DEFAULT_USER_QUOTA_MB: '64',
        MAX_SINGLE_BLOB_MB: '16',
        TOMBSTONE_RETENTION_DAYS: '30',
      }

      try {
        // 1. /healthz reports expected storageDriver
        const healthResp = await callWorker(env, 'GET', '/healthz')
        assert.equal(healthResp.status, 200)
        const health = (await healthResp.json()) as { status: string; storageDriver: string }
        assert.equal(health.status, 'ok')
        assert.equal(health.storageDriver, storageMode === 'r2-bucket' ? 'r2' : 'd1')

        // 2. Admin creates invite code -> Device A registers -> Device B logs in
        const invResp = await callWorker(env, 'POST', '/api/v1/admin/invites', {
          token: 'cf-admin-master-token-999',
          body: { code: 'CF-FREE-2026', maxUses: 1 },
        })
        assert.equal(invResp.status, 200)

        const badReg = await callWorker(env, 'POST', '/api/v1/auth/register', {
          body: {
            username: 'alice',
            password: 'alice-login-pw',
            inviteCode: 'WRONG-INVITE',
            deviceId: 'dev-a',
            deviceName: 'Alice Mac',
            platform: 'darwin',
          },
        })
        assert.equal(badReg.status, 400)

        const regResp = await callWorker(env, 'POST', '/api/v1/auth/register', {
          body: {
            username: 'alice',
            password: 'alice-login-pw',
            inviteCode: 'CF-FREE-2026',
            deviceId: 'dev-a',
            deviceName: 'Alice Mac',
            platform: 'darwin',
          },
        })
        assert.equal(regResp.status, 200)
        const authA = (await regResp.json()) as {
          userId: string
          accessToken: string
          refreshToken: string
          vault: { initialized: boolean; vaultEpoch: number }
        }
        assert.equal(authA.vault.initialized, false)

        // Single-use invite is now exhausted
        const exhaustedReg = await callWorker(env, 'POST', '/api/v1/auth/register', {
          body: {
            username: 'bob',
            password: 'bob-login-pw',
            inviteCode: 'CF-FREE-2026',
            deviceId: 'dev-bob',
          },
        })
        assert.equal(exhaustedReg.status, 400)

        // 3. Initialize Forward-Secure v2 Vault (KeyGen = 1)
        const v2Init = makeV2VaultFields(1)
        const putVaultResp = await callWorker(env, 'PUT', '/api/v1/vault', {
          token: authA.accessToken,
          body: { expectedEpoch: 0, ...v2Init },
        })
        assert.equal(putVaultResp.status, 200)
        const vaultGen1 = (await putVaultResp.json()) as {
          initialized: boolean
          vaultEpoch: number
          keyGen: number
        }
        assert.equal(vaultGen1.initialized, true)
        assert.equal(vaultGen1.vaultEpoch, 1)
        assert.equal(vaultGen1.keyGen, 1)

        // Device B logs in and refreshes token
        const loginBResp = await callWorker(env, 'POST', '/api/v1/auth/login', {
          body: {
            username: 'alice',
            password: 'alice-login-pw',
            deviceId: 'dev-b',
            deviceName: 'Alice Windows',
            platform: 'windows',
          },
        })
        assert.equal(loginBResp.status, 200)
        const authB = (await loginBResp.json()) as {
          accessToken: string
          refreshToken: string
          vault: { keyGen: number }
        }
        assert.equal(authB.vault.keyGen, 1)

        const refreshBResp = await callWorker(env, 'POST', '/api/v1/auth/refresh', {
          body: {
            userId: authA.userId,
            deviceId: 'dev-b',
            refreshToken: authB.refreshToken,
          },
        })
        assert.equal(refreshBResp.status, 200)
        const refreshedB = (await refreshBResp.json()) as { accessToken: string }

        // 4. Upload a 1.15 MiB encrypted blob (spans 3 x 512 KiB chunks in Pure-D1 mode!)
        const blobId = 'a1'.repeat(32)
        const largeBlobBytes = new Uint8Array(1180 * 1024)
        for (let i = 0; i < largeBlobBytes.length; i++) {
          largeBlobBytes[i] = (i * 31 + 7) & 0xff
        }

        const presignUpResp = await callWorker(env, 'POST', '/api/v1/blobs/presign-upload', {
          token: authA.accessToken,
          body: {
            vaultEpoch: 1,
            items: [{ blobId, kind: 'blob', cipherBytes: largeBlobBytes.byteLength }],
          },
        })
        assert.equal(presignUpResp.status, 200)
        const presignUp = (await presignUpResp.json()) as {
          items: Array<{ blobId: string; exists: boolean; uploadUrl: string }>
        }
        assert.equal(presignUp.items[0].exists, false)

        const putObjResp = await callWorker(env, 'PUT', presignUp.items[0].uploadUrl, {
          rawBody: largeBlobBytes,
        })
        assert.equal(putObjResp.status, 200)

        const confirmResp = await callWorker(env, 'POST', '/api/v1/blobs/confirm', {
          token: authA.accessToken,
          body: { vaultEpoch: 1, blobIds: [blobId] },
        })
        assert.equal(confirmResp.status, 200)
        const confirmed = (await confirmResp.json()) as { usedBytes: number }
        assert.equal(confirmed.usedBytes, largeBlobBytes.byteLength)

        // Presign-download on Device B verifies byte-for-byte streaming integrity
        const presignDlResp = await callWorker(env, 'POST', '/api/v1/blobs/presign-download', {
          token: refreshedB.accessToken,
          body: { vaultEpoch: 1, blobIds: [blobId] },
        })
        assert.equal(presignDlResp.status, 200)
        const dlUrls = (await presignDlResp.json()) as { urls: Record<string, string> }
        const getObjResp = await callWorker(env, 'GET', dlUrls.urls[blobId])
        assert.equal(getObjResp.status, 200)
        const downloadedBytes = new Uint8Array(await getObjResp.arrayBuffer())
        assert.equal(downloadedBytes.byteLength, largeBlobBytes.byteLength)
        assert.deepEqual(downloadedBytes, largeBlobBytes)

        // 5. Push v2 entities + verify WS poke broadcast + Pull concatenation of 78B dek_wrap + body
        const envItem1 = makeV2Envelope(1, 200)
        const envItem2 = makeV2Envelope(1, 140)
        const pushResp = await callWorker(env, 'POST', '/api/v1/sync/push', {
          token: authA.accessToken,
          body: {
            vaultEpoch: 1,
            items: [
              {
                entityType: 'clip_item',
                entityId: 'clip-1',
                ciphertext: bytesToBase64(envItem1),
                blobIds: [blobId],
                clientUpdatedAt: 1000,
              },
              {
                entityType: 'clip_item',
                entityId: 'clip-2',
                ciphertext: bytesToBase64(envItem2),
                clientUpdatedAt: 1001,
              },
            ],
          },
        })
        assert.equal(pushResp.status, 200)
        assert.equal(
          hub.broadcasts.some((b) => b.frame.type === 'poke'),
          true,
        )

        const pullB1 = await callWorker(
          env,
          'GET',
          '/api/v1/sync/changes?vault_epoch=1&after_seq=0&exclude_device_id=dev-b',
          { token: refreshedB.accessToken },
        )
        assert.equal(pullB1.status, 200)
        const pulled1 = (await pullB1.json()) as {
          keyGen: number
          items: Array<{ entityId: string; ciphertext: string; serverSeq: number }>
        }
        assert.equal(pulled1.keyGen, 1)
        assert.equal(pulled1.items.length, 2)
        assert.equal(pulled1.items[0].ciphertext, bytesToBase64(envItem1))

        // 6. Delete clip-1 -> O(1) Forward-Secure Ratchet (KeyGen 1 -> 2)
        const delResp = await callWorker(env, 'POST', '/api/v1/sync/push', {
          token: authA.accessToken,
          body: {
            vaultEpoch: 1,
            items: [
              {
                entityType: 'clip_item',
                entityId: 'clip-1',
                clientUpdatedAt: 2000,
                deletedAt: 2000,
              },
            ],
          },
        })
        assert.equal(delResp.status, 200)

        const hdrsResp = await callWorker(
          env,
          'GET',
          '/api/v1/vault/ratchet-headers?vault_epoch=1',
          { token: authA.accessToken },
        )
        assert.equal(hdrsResp.status, 200)
        const hdrs = (await hdrsResp.json()) as {
          keyGen: number
          items: Array<{ entityType: string; entityId: string; serverSeq: number; dekWrap: string }>
        }
        assert.equal(hdrs.keyGen, 1)
        assert.equal(hdrs.items.length, 1)
        assert.equal(hdrs.items[0].entityId, 'clip-2')

        const newWrapGen2 = makeV2Envelope(2, 48).subarray(0, EntityHeaderLenV2)
        const nextWrappedCK = crypto.getRandomValues(new Uint8Array(WrappedChainKeyLen))
        nextWrappedCK[0] = CipherVersionV2

        const ratchetResp = await callWorker(env, 'POST', '/api/v1/vault/ratchet', {
          token: authA.accessToken,
          body: {
            vaultEpoch: 1,
            expectedKeyGen: 1,
            newKeyGen: 2,
            wrappedChainKey: bytesToBase64(nextWrappedCK),
            items: [
              {
                entityType: 'clip_item',
                entityId: 'clip-2',
                expectedSeq: hdrs.items[0].serverSeq,
                newDekWrap: bytesToBase64(newWrapGen2),
              },
            ],
          },
        })
        assert.equal(ratchetResp.status, 200)
        assert.equal(
          hub.broadcasts.some((b) => b.frame.type === 'vault_ratchet' && b.frame.keyGen === 2),
          true,
        )

        // Pushing stale KeyGen=1 entity is rejected with 409 ERR_VAULT_KEY_GEN_STALE + currentKeyGen=2
        const stalePush = await callWorker(env, 'POST', '/api/v1/sync/push', {
          token: refreshedB.accessToken,
          body: {
            vaultEpoch: 1,
            items: [
              {
                entityType: 'clip_item',
                entityId: 'clip-stale',
                ciphertext: bytesToBase64(makeV2Envelope(1, 80)),
                clientUpdatedAt: 3000,
              },
            ],
          },
        })
        assert.equal(stalePush.status, 409)
        const staleErr = (await stalePush.json()) as { code: string; currentKeyGen: number }
        assert.equal(staleErr.code, 'ERR_VAULT_KEY_GEN_STALE')
        assert.equal(staleErr.currentKeyGen, 2)

        // 7. Scheduled 6h GC reclaims unreferenced deleted clip-1 blob after 24h grace period
        const futureMs = Date.now() + 31 * 24 * 3600 * 1000
        const gcResp = await callWorker(env, 'POST', '/api/v1/admin/gc', {
          token: 'cf-admin-master-token-999',
          nowMs: futureMs,
        })
        assert.equal(gcResp.status, 200)
        const gcStats = (await gcResp.json()) as {
          orphanBlobCount: number
          reclaimedBytes: number
        }
        assert.equal(gcStats.orphanBlobCount, 1)
        assert.equal(gcStats.reclaimedBytes, largeBlobBytes.byteLength)
      } finally {
        d1.close()
      }
    })
  }
})
