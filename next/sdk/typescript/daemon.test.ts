import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { globSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { stripTypeScriptTypes } from 'node:module'
import type { AddressInfo } from 'node:net'
import { test, type TestContext } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { chromium } from 'playwright'

async function listen(server: ReturnType<typeof createServer>) {
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  const { port } = server.address() as AddressInfo
  return '127.0.0.1:' + port
}

async function daemon(t: TestContext, origin: string, token?: string) {
  const bin = process.env.TARIBOY_BROWSER_BIN
  assert.ok(bin, 'Use bash scripts/browser-client-test.sh')
  const home = mkdtempSync('/tmp/tb-sdk-')
  const runtime = home + '/run'
  const reservation = createServer()
  const address = await listen(reservation)
  await new Promise<void>(resolve => reservation.close(() => resolve()))
  const args = ['--listen', address, '--allowed-origins', origin]
  if (token) {
    writeFileSync(home + '/token', token, { mode: 0o600 })
    args.push('--token-file', home + '/token')
  } else {
    args.push('--access-mode', 'local')
  }
  const child = spawn(bin + '/tariboyd', args, {
    stdio: 'inherit',
    env: { PATH: process.env.PATH, HOME: home, TARIBOY_BASE_DIR: home + '/data', TARIBOY_RUNTIME_DIR: runtime, TARIBOY_SHELL_ENV: '1' },
  })
  t.after(async () => {
    if (child.exitCode === null && child.signalCode === null && child.kill()) await once(child, 'exit')
    rmSync(home, { recursive: true })
  })
  for (let i = 0; i < 250; i++) {
    assert.equal(child.exitCode, null, 'test daemon exited during startup')
    const [file] = globSync(runtime + '/*/daemon.json')
    if (file) {
      assert.equal(JSON.parse(readFileSync(file, 'utf8')).pid, child.pid)
      return { baseUrl: 'http://' + address, pid: child.pid, home }
    }
    await delay(20)
  }
  throw new Error('test daemon did not publish its identity')
}

test('generated Core client watches two real cross-origin daemons in Chromium', { timeout: 30000 }, async t => {
  const js = (file: string) => stripTypeScriptTypes(readFileSync(new URL(import.meta.resolve(file)), 'utf8'))
  const files = new Map([['/runtime.js', js('@tariboy/client')], ['/core.js', js('@tariboy/core-client')]])
  const app = createServer((req, res) => {
    if (req.url === '/') {
      return res.writeHead(200, { 'Content-Type': 'text/html' })
        .end('<!doctype html><script type="importmap">{"imports":{"@tariboy/client":"/runtime.js"}}</script>')
    }
    const source = files.get(req.url!)
    if (!source) return res.writeHead(404).end()
    res.writeHead(200, { 'Content-Type': 'text/javascript' }).end(source)
  })
  t.after(() => { app.close(); app.closeAllConnections() })
  const origin = 'http://' + await listen(app)
  const token = randomUUID()
  const local = await daemon(t, origin)
  const legacy = await daemon(t, origin, token)
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage()
  const tickets: string[] = []
  page.on('request', req => {
    if (req.method() === 'POST' && req.url().endsWith('/ws-ticket')) tickets.push(req.url())
  })
  await page.exposeFunction('revokeLegacy', () => writeFileSync(legacy.home + '/token', randomUUID()))
  await page.goto(origin)
  const result = await page.evaluate(async ({ local, legacy, token }) => {
    const runtime = '/runtime.js', core = '/core.js'
    const { anonymous, bearer, createConnection, HttpError }: typeof import('@tariboy/client') = await import(runtime)
    const { createCoreClient }: typeof import('@tariboy/core-client') = await import(core)
    const a = createConnection({ baseUrl: local, auth: anonymous() })
    const b = createConnection({ baseUrl: legacy, auth: bearer(token) })
    const clients = [a, b].map(c => createCoreClient(c))
    const snapshots = await Promise.all(clients.map(async client => {
      const first = Promise.withResolvers<unknown>()
      const cancel = await client.core.agent.list.watch({}, first.resolve, first.reject)
      const snapshot = await first.promise
      const pid = Number((await client.daemon.status({})).pid)
      await cancel()
      return { snapshot, pid }
    }))
    const identities = await Promise.all(clients.map(client => client.daemon.identity({})))
    const overWS = await Promise.all(clients.map(client => client.daemon.identity({}, { transport: 'ws' })))
    await (window as Window & typeof globalThis & { revokeLegacy(): Promise<void> }).revokeLegacy()
    const denied = await clients[1].daemon.identity({}).catch(error => error instanceof HttpError && error.status)
    b.close()
    const stillOpen = Number((await clients[0].daemon.status({}, { transport: 'ws' })).pid)
    a.close()
    return { snapshots, stillOpen, identities, overWS, denied }
  }, { local: local.baseUrl, legacy: legacy.baseUrl, token })
  assert.deepEqual(result.snapshots, [{ snapshot: [], pid: local.pid }, { snapshot: [], pid: legacy.pid }])
  assert.deepEqual(result.identities, result.overWS)
  const [first, second] = result.identities
  assert.ok(first.installation_id && second.installation_id)
  assert.notEqual(first.installation_id, second.installation_id)
  assert.equal(first.principal_id, 'local')
  assert.equal(second.principal_id, 'legacy')
  assert.equal(result.denied, 401)
  assert.equal(result.stillOpen, local.pid)
  assert.deepEqual(tickets, [legacy.baseUrl + '/ws-ticket'])
})
