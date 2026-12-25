import { DatabaseSync, type SQLInputValue } from 'node:sqlite'

class SqliteD1PreparedStatement {
  private readonly db: DatabaseSync
  private readonly sql: string
  private readonly bound: SQLInputValue[]

  constructor(db: DatabaseSync, sql: string, bound: SQLInputValue[] = []) {
    this.db = db
    this.sql = sql
    this.bound = bound
  }

  bind(...values: unknown[]): SqliteD1PreparedStatement {
    const normalized: SQLInputValue[] = values.map((v) => {
      if (v === undefined || v === null) return null
      if (typeof v === 'boolean') return v ? 1 : 0
      if (typeof v === 'number' || typeof v === 'bigint' || typeof v === 'string') return v
      if (v instanceof Uint8Array) return v
      if (v instanceof ArrayBuffer) return new Uint8Array(v)
      return String(v)
    })
    return new SqliteD1PreparedStatement(this.db, this.sql, normalized)
  }

  async first<T = Record<string, unknown>>(colName?: string): Promise<T | null> {
    const stmt = this.db.prepare(this.sql)
    const row = stmt.get(...this.bound) as Record<string, unknown> | undefined
    if (!row) return null
    const plain = { ...row }
    if (colName) {
      return (plain[colName] as T) ?? null
    }
    return plain as unknown as T
  }

  async all<T = Record<string, unknown>>(): Promise<{
    results: T[]
    success: true
    meta: Record<string, unknown>
  }> {
    const stmt = this.db.prepare(this.sql)
    const rows = stmt.all(...this.bound) as Array<Record<string, unknown>>
    return {
      results: rows.map((r) => ({ ...r }) as unknown as T),
      success: true,
      meta: {},
    }
  }

  async run(): Promise<{
    results: unknown[]
    success: true
    meta: { changes: number; last_row_id: number }
  }> {
    const trimmed = this.sql.trim().toUpperCase()
    const stmt = this.db.prepare(this.sql)
    if (trimmed.includes(' RETURNING ') || trimmed.startsWith('SELECT ')) {
      const rows = stmt.all(...this.bound)
      return {
        results: rows,
        success: true,
        meta: { changes: rows.length, last_row_id: 0 },
      }
    }
    const res = stmt.run(...this.bound)
    return {
      results: [],
      success: true,
      meta: {
        changes: Number(res.changes ?? 0),
        last_row_id: Number(res.lastInsertRowid ?? 0),
      },
    }
  }

  _execSyncInTx(): {
    results: unknown[]
    success: true
    meta: { changes: number; last_row_id: number }
  } {
    const trimmed = this.sql.trim().toUpperCase()
    const stmt = this.db.prepare(this.sql)
    if (trimmed.includes(' RETURNING ') || trimmed.startsWith('SELECT ')) {
      const rows = stmt.all(...this.bound)
      return {
        results: rows,
        success: true,
        meta: { changes: rows.length, last_row_id: 0 },
      }
    }
    const res = stmt.run(...this.bound)
    return {
      results: [],
      success: true,
      meta: {
        changes: Number(res.changes ?? 0),
        last_row_id: Number(res.lastInsertRowid ?? 0),
      },
    }
  }
}

export class SqliteD1Database {
  readonly raw: DatabaseSync

  constructor(filename = ':memory:') {
    this.raw = new DatabaseSync(filename)
    this.raw.exec('PRAGMA foreign_keys = ON;')
  }

  prepare(sql: string): D1PreparedStatement {
    return new SqliteD1PreparedStatement(this.raw, sql) as unknown as D1PreparedStatement
  }

  async batch<T = unknown>(statements: D1PreparedStatement[]): Promise<D1Result<T>[]> {
    const out: unknown[] = []
    this.raw.exec('BEGIN IMMEDIATE;')
    try {
      for (const s of statements) {
        out.push((s as unknown as SqliteD1PreparedStatement)._execSyncInTx())
      }
      this.raw.exec('COMMIT;')
    } catch (err) {
      try {
        this.raw.exec('ROLLBACK;')
      } catch {
        // ignore
      }
      throw err
    }
    return out as D1Result<T>[]
  }

  close(): void {
    this.raw.close()
  }
}

export class MemoryR2Bucket {
  private readonly objects = new Map<string, Uint8Array>()

  get count(): number {
    return this.objects.size
  }

  async head(key: string): Promise<{ key: string; size: number } | null> {
    const data = this.objects.get(key)
    return data ? { key, size: data.byteLength } : null
  }

  async put(
    key: string,
    value: ReadableStream | ArrayBuffer | ArrayBufferView | string | null,
  ): Promise<void> {
    if (value === null) {
      this.objects.set(key, new Uint8Array(0))
      return
    }
    if (typeof value === 'string') {
      this.objects.set(key, new TextEncoder().encode(value))
      return
    }
    if (value instanceof Uint8Array) {
      this.objects.set(key, new Uint8Array(value))
      return
    }
    if (value instanceof ArrayBuffer) {
      this.objects.set(key, new Uint8Array(value.slice(0)))
      return
    }
    if (ArrayBuffer.isView(value)) {
      this.objects.set(
        key,
        new Uint8Array(value.buffer.slice(value.byteOffset, value.byteOffset + value.byteLength)),
      )
      return
    }
    const ab = await new Response(value).arrayBuffer()
    this.objects.set(key, new Uint8Array(ab))
  }

  async get(key: string): Promise<{ body: ReadableStream<Uint8Array>; size: number } | null> {
    const data = this.objects.get(key)
    if (!data) return null
    const copy = new Uint8Array(data)
    const body = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(copy)
        controller.close()
      },
    })
    return { body, size: copy.byteLength }
  }

  async delete(keys: string | string[]): Promise<void> {
    if (Array.isArray(keys)) {
      for (const k of keys) this.objects.delete(k)
    } else {
      this.objects.delete(keys)
    }
  }
}

export interface LiveSocketSink {
  deviceId: string
  sendText(text: string): void
  closeSocket(code: number, reason: string): void
}

export class MockUserHubNamespace {
  readonly broadcasts: Array<{
    userId: string
    frame: Record<string, unknown>
    excludeDeviceId?: string
  }> = []
  readonly disconnects: Array<{ userId: string; deviceId?: string; reason: string }> = []
  private readonly liveSockets = new Map<string, Set<LiveSocketSink>>()

  registerSocket(userId: string, sink: LiveSocketSink): () => void {
    let set = this.liveSockets.get(userId)
    if (!set) {
      set = new Set()
      this.liveSockets.set(userId, set)
    }
    set.add(sink)
    return () => {
      set?.delete(sink)
      if (set && set.size === 0) {
        this.liveSockets.delete(userId)
      }
    }
  }

  idFromName(name: string): DurableObjectId {
    return { toString: () => name, equals: (o: DurableObjectId) => o.toString() === name, name } as DurableObjectId
  }

  get(id: DurableObjectId): DurableObjectStub {
    const userId = id.toString()
    return {
      id,
      fetch: async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
        const req = input instanceof Request ? input : new Request(String(input), init)
        const url = new URL(req.url)

        if (req.method === 'POST' && url.pathname === '/broadcast') {
          const body = (await req.json()) as {
            frame: Record<string, unknown>
            excludeDeviceId?: string
          }
          this.broadcasts.push({ userId, frame: body.frame, excludeDeviceId: body.excludeDeviceId })
          const payload = JSON.stringify(body.frame)
          const excluded = (body.excludeDeviceId || '').trim()
          let sent = 0
          for (const s of this.liveSockets.get(userId) || []) {
            if (excluded && s.deviceId === excluded) continue
            s.sendText(payload)
            sent++
          }
          return Response.json({ ok: true, sent })
        }

        if (req.method === 'POST' && url.pathname === '/disconnect') {
          const body = (await req.json()) as { deviceId?: string; reason: string }
          this.disconnects.push({ userId, deviceId: body.deviceId, reason: body.reason })
          const targetDev = (body.deviceId || '').trim()
          const frame = JSON.stringify({ type: body.reason })
          let closed = 0
          for (const s of Array.from(this.liveSockets.get(userId) || [])) {
            if (targetDev && s.deviceId !== targetDev) continue
            s.sendText(frame)
            s.closeSocket(1008, body.reason)
            closed++
          }
          return Response.json({ ok: true, closed })
        }

        return new Response('WS upgrade handled by outer bridge', { status: 200 })
      },
    } as unknown as DurableObjectStub
  }
}
