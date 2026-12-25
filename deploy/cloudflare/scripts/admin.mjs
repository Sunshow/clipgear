#!/usr/bin/env node
/**
 * ClipGear Cloudflare Worker 远程运维 CLI（零第三方依赖，Node 18+ 原生 fetch）
 *
 * 环境变量（或通过 --url / --token 传入）：
 *   CF_SYNC_URL=https://clipgear-sync.<your-subdomain>.workers.dev
 *   CF_ADMIN_TOKEN=<your-admin-token>
 *
 * 用法（与自托管 Go `clipgear-server admin ...` 保持一致）：
 *   node scripts/admin.mjs invite create [--code CODE] [--max-uses 1] [--expires-hours 168]
 *   node scripts/admin.mjs invite list
 *   node scripts/admin.mjs user list
 *   node scripts/admin.mjs user create --username alice --password secret [--quota-mb 1024]
 *   node scripts/admin.mjs user set-quota --username alice --quota-mb 2048
 *   node scripts/admin.mjs user disable --username alice
 *   node scripts/admin.mjs user enable --username alice
 *   node scripts/admin.mjs gc run
 */

function parseFlags(args) {
  const flags = {}
  const positionals = []
  for (let i = 0; i < args.length; i++) {
    const a = args[i]
    if (a.startsWith('--')) {
      const eq = a.indexOf('=')
      if (eq > 0) {
        flags[a.slice(2, eq)] = a.slice(eq + 1)
      } else if (i + 1 < args.length && !args[i + 1].startsWith('--')) {
        flags[a.slice(2)] = args[++i]
      } else {
        flags[a.slice(2)] = 'true'
      }
    } else {
      positionals.push(a)
    }
  }
  return { flags, positionals }
}

function printUsage() {
  console.log(`ClipGear Cloudflare Worker Admin CLI

Environment variables:
  CF_SYNC_URL       Worker base URL (or pass --url)
  CF_ADMIN_TOKEN    Worker ADMIN_TOKEN secret (or pass --token)

Commands:
  invite create [--code CODE] [--max-uses 1] [--expires-hours 0]
  invite list
  user list
  user create --username NAME --password PASS [--quota-mb 1024]
  user set-quota --username NAME --quota-mb MB
  user disable --username NAME
  user enable --username NAME
  gc run`)
}

async function callAdmin(baseUrl, token, method, path, body) {
  const url = `${baseUrl.replace(/\/+$/, '')}${path}`
  const resp = await fetch(url, {
    method,
    headers: {
      Authorization: `Bearer ${token}`,
      ...(body ? { 'Content-Type': 'application/json' } : {}),
    },
    body: body ? JSON.stringify(body) : undefined,
  })
  const text = await resp.text()
  let data
  try {
    data = JSON.parse(text)
  } catch {
    data = { raw: text }
  }
  if (!resp.ok) {
    throw new Error(`HTTP ${resp.status}: ${data.code || ''} ${data.message || text}`.trim())
  }
  return data
}

async function main() {
  const argv = process.argv.slice(2)
  if (argv.length === 0 || argv.includes('-h') || argv.includes('--help') || argv[0] === 'help') {
    printUsage()
    return
  }

  const [group, action, ...rest] = argv
  const { flags, positionals } = parseFlags(rest)
  const baseUrl = (flags.url || process.env.CF_SYNC_URL || '').trim()
  const token = (flags.token || process.env.CF_ADMIN_TOKEN || '').trim()

  if (!baseUrl || !token) {
    throw new Error('CF_SYNC_URL (--url) and CF_ADMIN_TOKEN (--token) are required')
  }

  if (group === 'invite' && action === 'create') {
    const inv = await callAdmin(baseUrl, token, 'POST', '/api/v1/admin/invites', {
      code: flags.code || undefined,
      maxUses: Number.parseInt(flags['max-uses'] || '1', 10),
      expiresHours: Number.parseInt(flags['expires-hours'] || '0', 10),
    })
    const exp = inv.expiresAt ? new Date(inv.expiresAt).toISOString() : 'never'
    console.log(`Invite code created: ${inv.code} (max_uses=${inv.maxUses}, expires_at=${exp})`)
    return
  }

  if (group === 'invite' && action === 'list') {
    const res = await callAdmin(baseUrl, token, 'GET', '/api/v1/admin/invites')
    console.log('CODE\t\tUSED/MAX\tEXPIRES_AT')
    for (const inv of res.items || []) {
      const exp = inv.expiresAt ? new Date(inv.expiresAt).toISOString() : 'never'
      console.log(`${inv.code}\t${inv.usedCount}/${inv.maxUses}\t${exp}`)
    }
    return
  }

  if (group === 'user' && action === 'list') {
    const res = await callAdmin(baseUrl, token, 'GET', '/api/v1/admin/users')
    console.log('ID\t\t\t\t\tUSERNAME\tUSED_MB\tQUOTA_MB\tSTATUS')
    for (const u of res.items || []) {
      const usedMB = (u.usedBytes / (1024 * 1024)).toFixed(2)
      const quotaMB = Math.floor(u.quotaBytes / (1024 * 1024))
      console.log(`${u.id}\t${u.username}\t${usedMB}\t${quotaMB}\t${u.isDisabled ? 'disabled' : 'active'}`)
    }
    return
  }

  if (group === 'user' && action === 'create') {
    const u = await callAdmin(baseUrl, token, 'POST', '/api/v1/admin/users', {
      username: flags.username,
      password: flags.password,
      quotaMB: Number.parseInt(flags['quota-mb'] || '0', 10),
    })
    console.log(`User created: id=${u.id} username=${u.username} quota_mb=${Math.floor(u.quotaBytes / (1024 * 1024))}`)
    return
  }

  if (group === 'user' && action === 'set-quota') {
    const target = flags.username || flags.user || positionals[0]
    const u = await callAdmin(baseUrl, token, 'POST', '/api/v1/admin/users/quota', {
      target,
      quotaMB: Number.parseInt(flags['quota-mb'] || '0', 10),
    })
    console.log(`Updated quota: username=${u.username} quota_mb=${Math.floor(u.quotaBytes / (1024 * 1024))}`)
    return
  }

  if (group === 'user' && (action === 'disable' || action === 'enable')) {
    const target = flags.username || flags.user || positionals[0]
    const disabled = action === 'disable' && flags.enable !== 'true'
    const u = await callAdmin(baseUrl, token, 'POST', '/api/v1/admin/users/status', {
      target,
      disabled,
    })
    console.log(`User ${u.username} is now ${u.isDisabled ? 'disabled' : 'enabled'}`)
    return
  }

  if (group === 'gc' && action === 'run') {
    const stats = await callAdmin(baseUrl, token, 'POST', '/api/v1/admin/gc')
    console.log('GC completed:', JSON.stringify(stats, null, 2))
    return
  }

  printUsage()
  throw new Error(`Unknown admin command: ${group || ''} ${action || ''}`.trim())
}

main().catch((err) => {
  console.error(`clipgear-cf-admin error: ${err.message || err}`)
  process.exit(1)
})
