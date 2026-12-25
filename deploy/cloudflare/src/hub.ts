export interface BroadcastMessageRequest {
  frame: Record<string, unknown>
  excludeDeviceId?: string
}

export interface DisconnectDeviceRequest {
  deviceId?: string
  reason: string
}

/**
 * UserSyncHub: 每用户一个的 SQLite Durable Object 实例，基于 Cloudflare WebSocket Hibernation API：
 * - 空闲连接期间对象自动休眠至 0 内存占用，不消耗 Workers Free Tier 的 GB-s 持续时间额度！
 * - 当同账号任一设备发生 push / vault_reset / vault_ratchet / revoke 时精准唤醒并向目标设备下发轻量控制帧。
 */
export class UserSyncHub implements DurableObject {
  private readonly ctx: DurableObjectState

  constructor(ctx: DurableObjectState, _env: unknown) {
    this.ctx = ctx
    if (typeof this.ctx.setWebSocketAutoResponse === 'function') {
      this.ctx.setWebSocketAutoResponse(
        new WebSocketRequestResponsePair('ping', JSON.stringify({ type: 'pong' })),
      )
    }
  }

  async fetch(request: Request): Promise<Response> {
    const url = new URL(request.url)

    if (url.pathname === '/ws') {
      const upgradeHeader = request.headers.get('Upgrade')
      if (!upgradeHeader || upgradeHeader.toLowerCase() !== 'websocket') {
        return new Response('Expected Upgrade: websocket', { status: 426 })
      }
      const deviceId = (url.searchParams.get('device_id') || '').trim()
      if (!deviceId) {
        return new Response('Missing device_id', { status: 400 })
      }

      const pair = new WebSocketPair()
      const [client, server] = Object.values(pair)
      this.ctx.acceptWebSocket(server, [deviceId])
      server.serializeAttachment({ deviceId })
      return new Response(null, { status: 101, webSocket: client })
    }

    if (request.method === 'POST' && url.pathname === '/broadcast') {
      const body = (await request.json()) as BroadcastMessageRequest
      const payload = JSON.stringify(body.frame)
      const excluded = (body.excludeDeviceId || '').trim()
      let sent = 0

      for (const ws of this.ctx.getWebSockets()) {
        const devId = this.getDeviceId(ws)
        if (excluded && devId === excluded) {
          continue
        }
        try {
          ws.send(payload)
          sent++
        } catch {
          try {
            ws.close(1011, 'send failed')
          } catch {
            // ignore
          }
        }
      }
      return Response.json({ ok: true, sent })
    }

    if (request.method === 'POST' && url.pathname === '/disconnect') {
      const body = (await request.json()) as DisconnectDeviceRequest
      const targetDevice = (body.deviceId || '').trim()
      const reason = body.reason || 'device_revoked'
      const sockets = targetDevice
        ? this.ctx.getWebSockets(targetDevice)
        : this.ctx.getWebSockets()

      const frame = JSON.stringify({ type: reason })
      let closed = 0
      for (const ws of sockets) {
        try {
          ws.send(frame)
        } catch {
          // ignore
        }
        try {
          ws.close(1008, reason)
          closed++
        } catch {
          // ignore
        }
      }
      return Response.json({ ok: true, closed })
    }

    return new Response('Not Found', { status: 404 })
  }

  async webSocketMessage(_ws: WebSocket, _message: string | ArrayBuffer): Promise<void> {
    // 客户端仅监听服务端下发控制帧；忽略上行保活杂讯。
  }

  async webSocketClose(ws: WebSocket, code: number, reason: string, _wasClean: boolean): Promise<void> {
    try {
      ws.close(code, reason)
    } catch {
      // ignore
    }
  }

  async webSocketError(ws: WebSocket, _error: unknown): Promise<void> {
    try {
      ws.close(1011, 'websocket error')
    } catch {
      // ignore
    }
  }

  private getDeviceId(ws: WebSocket): string {
    try {
      const att = ws.deserializeAttachment() as { deviceId?: string } | null
      if (att && typeof att.deviceId === 'string' && att.deviceId) {
        return att.deviceId
      }
    } catch {
      // fallback to tags
    }
    const tags = this.ctx.getTags(ws)
    return tags.length > 0 ? tags[0] : ''
  }
}

export async function notifyUserHubBroadcast(
  ns: DurableObjectNamespace,
  userId: string,
  frame: Record<string, unknown>,
  excludeDeviceId?: string,
): Promise<void> {
  const id = ns.idFromName(userId)
  const stub = ns.get(id)
  await stub.fetch('https://user-hub/broadcast', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ frame, excludeDeviceId }),
  })
}

export async function notifyUserHubDisconnect(
  ns: DurableObjectNamespace,
  userId: string,
  reason: string,
  deviceId?: string,
): Promise<void> {
  const id = ns.idFromName(userId)
  const stub = ns.get(id)
  await stub.fetch('https://user-hub/disconnect', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ deviceId, reason }),
  })
}
