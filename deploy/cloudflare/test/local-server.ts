/**
 * 零第三方依赖的本地 Cloudflare Worker HTTP + RFC6455 WebSocket 仿真网桥：
 * 供 Go 端 `internal/sync.Engine` 直接通过真实 HTTP 与 WebSocket 协议端到端驱动 `deploy/cloudflare/src/index.ts`！
 */
import { createHash } from 'node:crypto'
import { createServer, type IncomingMessage } from 'node:http'
import type { Duplex } from 'node:stream'
import { verifyAccessToken } from '../src/crypto.ts'
import { handleWorkerRequest } from '../src/index.ts'
import { D1Repository } from '../src/repo.ts'
import type { Env } from '../src/types.ts'
import { MemoryR2Bucket, MockUserHubNamespace, SqliteD1Database } from './cf-mocks.ts'

const useR2 = process.env.CF_TEST_STORAGE === 'r2'
const port = Number.parseInt(process.env.PORT || '0', 10)

const d1 = new SqliteD1Database(':memory:')
const hub = new MockUserHubNamespace()
const r2 = useR2 ? new MemoryR2Bucket() : undefined

const env: Env = {
  DB: d1 as unknown as D1Database,
  USER_HUB: hub as unknown as DurableObjectNamespace,
  BLOBS: r2 as unknown as R2Bucket | undefined,
  JWT_SECRET: process.env.JWT_SECRET || 'cf-e2e-bridge-jwt-secret-0123456789abcdef',
  ADMIN_TOKEN: process.env.ADMIN_TOKEN || 'cf-e2e-admin-token-0123456789',
  REGISTRATION_MODE: process.env.REGISTRATION_MODE || 'invite_code',
  DEFAULT_USER_QUOTA_MB: process.env.DEFAULT_USER_QUOTA_MB || '64',
  MAX_SINGLE_BLOB_MB: process.env.MAX_SINGLE_BLOB_MB || '16',
  TOMBSTONE_RETENTION_DAYS: process.env.TOMBSTONE_RETENTION_DAYS || '60',
}

function encodeWsFrame(opcode: number, payload: Buffer): Buffer {
  const len = payload.length
  let header: Buffer
  if (len < 126) {
    header = Buffer.alloc(2)
    header[0] = 0x80 | opcode
    header[1] = len
  } else if (len < 65536) {
    header = Buffer.alloc(4)
    header[0] = 0x80 | opcode
    header[1] = 126
    header.writeUInt16BE(len, 2)
  } else {
    header = Buffer.alloc(10)
    header[0] = 0x80 | opcode
    header[1] = 127
    header.writeBigUInt64BE(BigInt(len), 2)
  }
  return Buffer.concat([header, payload])
}

function attachRfc6455Socket(socket: Duplex, userId: string, deviceId: string) {
  let closed = false
  let recvBuf = Buffer.alloc(0)

  const unregister = hub.registerSocket(userId, {
    deviceId,
    sendText(text: string) {
      if (closed || socket.destroyed) return
      socket.write(encodeWsFrame(0x1, Buffer.from(text, 'utf8')))
    },
    closeSocket(code: number, reason: string) {
      if (closed) return
      closed = true
      unregister()
      if (!socket.destroyed) {
        const reasonBuf = Buffer.from(reason.slice(0, 120), 'utf8')
        const payload = Buffer.alloc(2 + reasonBuf.length)
        payload.writeUInt16BE(code, 0)
        reasonBuf.copy(payload, 2)
        socket.write(encodeWsFrame(0x8, payload))
        socket.end()
      }
    },
  })

  socket.on('data', (chunk: Buffer) => {
    recvBuf = Buffer.concat([recvBuf, chunk])
    while (recvBuf.length >= 2) {
      const opcode = recvBuf[0] & 0x0f
      const masked = (recvBuf[1] & 0x80) !== 0
      let len = recvBuf[1] & 0x7f
      let offset = 2
      if (len === 126) {
        if (recvBuf.length < 4) return
        len = recvBuf.readUInt16BE(2)
        offset = 4
      } else if (len === 127) {
        if (recvBuf.length < 10) return
        len = Number(recvBuf.readBigUInt64BE(2))
        offset = 10
      }
      const maskBytes = masked ? 4 : 0
      if (recvBuf.length < offset + maskBytes + len) return
      const mask = masked ? recvBuf.subarray(offset, offset + 4) : null
      const data = Buffer.from(recvBuf.subarray(offset + maskBytes, offset + maskBytes + len))
      if (mask) {
        for (let i = 0; i < data.length; i++) data[i] ^= mask[i & 3]
      }
      recvBuf = recvBuf.subarray(offset + maskBytes + len)

      if (opcode === 0x8) {
        // Client close
        if (!closed) {
          closed = true
          unregister()
          socket.write(encodeWsFrame(0x8, Buffer.alloc(0)))
          socket.end()
        }
        return
      }
      if (opcode === 0x9) {
        // Ping -> Pong
        if (!closed && !socket.destroyed) {
          socket.write(encodeWsFrame(0x0a, data))
        }
      }
    }
  })

  const cleanup = () => {
    if (!closed) {
      closed = true
      unregister()
    }
  }
  socket.on('close', cleanup)
  socket.on('error', cleanup)
}

const server = createServer(async (req, res) => {
  try {
    const chunks: Buffer[] = []
    for await (const chunk of req) {
      chunks.push(Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk))
    }
    const rawBody = Buffer.concat(chunks)
    const host = req.headers.host || '127.0.0.1'
    const fullUrl = `http://${host}${req.url || '/'}`
    const headers = new Headers()
    for (const [k, v] of Object.entries(req.headers)) {
      if (Array.isArray(v)) headers.set(k, v.join(', '))
      else if (typeof v === 'string') headers.set(k, v)
    }

    const method = (req.method || 'GET').toUpperCase()
    const webReq = new Request(fullUrl, {
      method,
      headers,
      body: method === 'GET' || method === 'HEAD' ? undefined : rawBody,
    })

    const pending: Promise<unknown>[] = []
    const webResp = await handleWorkerRequest(webReq, env, {
      waitUntil: (p) => pending.push(p),
    })
    await Promise.all(pending)

    const outHeaders: Record<string, string> = {}
    webResp.headers.forEach((val, key) => {
      outHeaders[key] = val
    })
    const respBytes = Buffer.from(await webResp.arrayBuffer())
    res.writeHead(webResp.status, outHeaders)
    res.end(respBytes)
  } catch (err) {
    res.writeHead(500, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ code: 'ERR_INTERNAL', message: String(err) }))
  }
})

server.on('upgrade', async (req: IncomingMessage, socket: Duplex) => {
  try {
    const host = req.headers.host || '127.0.0.1'
    const url = new URL(`http://${host}${req.url || '/'}`)
    if (url.pathname !== '/api/v1/sync/ws') {
      socket.write('HTTP/1.1 404 Not Found\r\nConnection: close\r\n\r\n')
      socket.destroy()
      return
    }
    const authHdr = String(req.headers.authorization || '').trim()
    let token = authHdr.toLowerCase().startsWith('bearer ') ? authHdr.slice(7).trim() : ''
    if (!token) token = (url.searchParams.get('access_token') || '').trim()

    const claims = token ? await verifyAccessToken(env.JWT_SECRET, token, Date.now()) : null
    if (!claims) {
      socket.write('HTTP/1.1 401 Unauthorized\r\nConnection: close\r\n\r\n')
      socket.destroy()
      return
    }
    const repo = new D1Repository(env.DB)
    const st = await repo.getDeviceAuthStatus(claims.userId, claims.deviceId)
    if (st.userDisabled || st.deviceRevoked) {
      socket.write('HTTP/1.1 403 Forbidden\r\nConnection: close\r\n\r\n')
      socket.destroy()
      return
    }

    const wsKey = String(req.headers['sec-websocket-key'] || '').trim()
    const accept = createHash('sha1')
      .update(`${wsKey}258EAFA5-E914-47DA-95CA-C5AB0DC85B11`)
      .digest('base64')

    socket.write(
      [
        'HTTP/1.1 101 Switching Protocols',
        'Upgrade: websocket',
        'Connection: Upgrade',
        `Sec-WebSocket-Accept: ${accept}`,
        '',
        '',
      ].join('\r\n'),
    )
    attachRfc6455Socket(socket, claims.userId, claims.deviceId)
  } catch {
    socket.destroy()
  }
})

server.listen(port, '127.0.0.1', () => {
  const addr = server.address()
  const boundPort = typeof addr === 'object' && addr ? addr.port : port
  process.stdout.write(`READY http://127.0.0.1:${boundPort}\n`)
})

const shutdown = () => {
  server.close(() => {
    d1.close()
    process.exit(0)
  })
}
process.on('SIGTERM', shutdown)
process.on('SIGINT', shutdown)
