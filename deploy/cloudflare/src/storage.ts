import { toUint8Array, verifyStorageSignature } from './crypto.ts'
import { type Env, ErrCodeBadRequest, ErrCodeUnauthorized } from './types.ts'

// D1 单条 SQL 参数与单行大小上限为 1 MiB；使用 512 KiB 分块兼顾吞吐与安全余量。
const D1_CHUNK_BYTES = 512 * 1024
const D1_BATCH_WRITE_SIZE = 8

export interface ObjectStore {
  readonly driver: 'r2' | 'd1'
  stat(key: string): Promise<number | null>
  put(key: string, data: Uint8Array): Promise<void>
  get(key: string): Promise<Response | null>
  remove(key: string): Promise<void>
  removeMany(keys: string[]): Promise<void>
}

class R2ObjectStore implements ObjectStore {
  readonly driver = 'r2' as const
  private readonly bucket: R2Bucket

  constructor(bucket: R2Bucket) {
    this.bucket = bucket
  }

  async stat(key: string): Promise<number | null> {
    if (!key) return null
    const head = await this.bucket.head(key)
    return head ? head.size : null
  }

  async put(key: string, data: Uint8Array): Promise<void> {
    await this.bucket.put(key, data, {
      httpMetadata: { contentType: 'application/octet-stream' },
    })
  }

  async get(key: string): Promise<Response | null> {
    if (!key) return null
    const obj = await this.bucket.get(key)
    if (!obj) return null
    return new Response(obj.body, {
      status: 200,
      headers: {
        'Content-Type': 'application/octet-stream',
        'Content-Length': String(obj.size),
        'Cache-Control': 'private, max-age=31536000, immutable',
      },
    })
  }

  async remove(key: string): Promise<void> {
    if (!key) return
    await this.bucket.delete(key)
  }

  async removeMany(keys: string[]): Promise<void> {
    const valid = keys.filter(Boolean)
    if (valid.length === 0) return
    // R2 delete() 单次最多支持 1000 个 key
    for (let i = 0; i < valid.length; i += 500) {
      await this.bucket.delete(valid.slice(i, i + 500))
    }
  }
}

/**
 * 免绑卡纯 Cloudflare Workers + D1 回退对象存储：
 * 当用户未开通 R2（未配置 [[r2_buckets]] BLOBS 绑定）时自动生效，将加密对象按 512 KiB 切片存入 D1，读取时以流式 ReadableStream 零膨胀输出。
 */
class D1ChunkedObjectStore implements ObjectStore {
  readonly driver = 'd1' as const
  private readonly db: D1Database

  constructor(db: D1Database) {
    this.db = db
  }

  async stat(key: string): Promise<number | null> {
    if (!key) return null
    const row = await this.db
      .prepare('SELECT total_bytes FROM d1_blob_objects WHERE s3_key = ?1')
      .bind(key)
      .first<{ total_bytes: number }>()
    return row ? Number(row.total_bytes) : null
  }

  async put(key: string, data: Uint8Array): Promise<void> {
    const totalBytes = data.byteLength
    const chunkCount = totalBytes === 0 ? 1 : Math.ceil(totalBytes / D1_CHUNK_BYTES)
    const nowMs = Date.now()

    await this.db
      .prepare('DELETE FROM d1_blob_chunks WHERE s3_key = ?1')
      .bind(key)
      .run()
    await this.db
      .prepare(
        `INSERT INTO d1_blob_objects(s3_key, total_bytes, chunk_count, created_at)
         VALUES (?1, ?2, ?3, ?4)
         ON CONFLICT(s3_key) DO UPDATE SET
           total_bytes = excluded.total_bytes,
           chunk_count = excluded.chunk_count,
           created_at = excluded.created_at`,
      )
      .bind(key, totalBytes, chunkCount, nowMs)
      .run()

    const stmts: D1PreparedStatement[] = []
    for (let idx = 0; idx < chunkCount; idx++) {
      const start = idx * D1_CHUNK_BYTES
      const end = Math.min(totalBytes, start + D1_CHUNK_BYTES)
      const slice = data.slice(start, end)
      stmts.push(
        this.db
          .prepare('INSERT INTO d1_blob_chunks(s3_key, chunk_idx, data) VALUES (?1, ?2, ?3)')
          .bind(key, idx, slice),
      )
      if (stmts.length >= D1_BATCH_WRITE_SIZE) {
        await this.db.batch(stmts.splice(0, stmts.length))
      }
    }
    if (stmts.length > 0) {
      await this.db.batch(stmts)
    }
  }

  async get(key: string): Promise<Response | null> {
    if (!key) return null
    const meta = await this.db
      .prepare('SELECT total_bytes, chunk_count FROM d1_blob_objects WHERE s3_key = ?1')
      .bind(key)
      .first<{ total_bytes: number; chunk_count: number }>()
    if (!meta) return null

    const totalBytes = Number(meta.total_bytes)
    const chunkCount = Number(meta.chunk_count)
    const db = this.db

    const stream = new ReadableStream<Uint8Array>({
      async start(controller) {
        try {
          for (let idx = 0; idx < chunkCount; idx++) {
            const row = await db
              .prepare('SELECT data FROM d1_blob_chunks WHERE s3_key = ?1 AND chunk_idx = ?2')
              .bind(key, idx)
              .first<{ data: ArrayBuffer | Uint8Array | number[] }>()
            if (!row) {
              throw new Error(`missing D1 blob chunk ${idx} for ${key}`)
            }
            const bytes = toUint8Array(row.data)
            if (bytes && bytes.byteLength > 0) {
              controller.enqueue(bytes)
            }
          }
          controller.close()
        } catch (err) {
          controller.error(err)
        }
      },
    })

    return new Response(stream, {
      status: 200,
      headers: {
        'Content-Type': 'application/octet-stream',
        'Content-Length': String(totalBytes),
        'Cache-Control': 'private, max-age=31536000, immutable',
      },
    })
  }

  async remove(key: string): Promise<void> {
    if (!key) return
    await this.db.batch([
      this.db.prepare('DELETE FROM d1_blob_chunks WHERE s3_key = ?1').bind(key),
      this.db.prepare('DELETE FROM d1_blob_objects WHERE s3_key = ?1').bind(key),
    ])
  }

  async removeMany(keys: string[]): Promise<void> {
    const valid = keys.filter(Boolean)
    for (const k of valid) {
      await this.remove(k)
    }
  }
}

export function createObjectStore(env: Env): ObjectStore {
  if (env.BLOBS) {
    return new R2ObjectStore(env.BLOBS)
  }
  return new D1ChunkedObjectStore(env.DB)
}

export const STORAGE_ROUTE_PREFIX = '/api/v1/storage/objects/'

export async function handlePresignedStorageRequest(
  request: Request,
  env: Env,
  store: ObjectStore,
  maxSingleBlobBytes: number,
  nowMs: number,
): Promise<Response> {
  const url = new URL(request.url)
  const rawEncodedKey = url.pathname.slice(STORAGE_ROUTE_PREFIX.length)
  if (!rawEncodedKey) {
    return Response.json({ code: ErrCodeBadRequest, message: 'missing object key' }, { status: 400 })
  }
  let s3Key: string
  try {
    s3Key = rawEncodedKey
      .split('/')
      .map((seg) => decodeURIComponent(seg))
      .join('/')
  } catch {
    return Response.json({ code: ErrCodeBadRequest, message: 'malformed object key' }, { status: 400 })
  }
  if (!s3Key || s3Key.includes('..')) {
    return Response.json({ code: ErrCodeBadRequest, message: 'invalid object key' }, { status: 400 })
  }

  const method = request.method.toUpperCase()
  if (method !== 'PUT' && method !== 'GET') {
    return new Response('Method Not Allowed', { status: 405 })
  }

  const valid = await verifyStorageSignature(
    env.JWT_SECRET,
    method,
    s3Key,
    url.searchParams.get('exp'),
    url.searchParams.get('sig'),
    nowMs,
  )
  if (!valid) {
    return Response.json(
      { code: ErrCodeUnauthorized, message: 'invalid or expired presigned storage signature' },
      { status: 403 },
    )
  }

  if (method === 'PUT') {
    const contentLenHdr = request.headers.get('content-length')
    if (contentLenHdr) {
      const declared = Number.parseInt(contentLenHdr, 10)
      if (Number.isFinite(declared) && declared > maxSingleBlobBytes + 4096) {
        return Response.json(
          { code: ErrCodeBadRequest, message: 'object exceeds maximum single-blob size' },
          { status: 413 },
        )
      }
    }
    const buf = new Uint8Array(await request.arrayBuffer())
    if (buf.byteLength > maxSingleBlobBytes + 4096) {
      return Response.json(
        { code: ErrCodeBadRequest, message: 'object exceeds maximum single-blob size' },
        { status: 413 },
      )
    }
    await store.put(s3Key, buf)
    return new Response(null, { status: 200 })
  }

  const resp = await store.get(s3Key)
  if (!resp) {
    return new Response('Not Found', { status: 404 })
  }
  return resp
}
