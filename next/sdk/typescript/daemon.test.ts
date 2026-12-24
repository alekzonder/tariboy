import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import { readFileSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { request } from 'node:https'
import { stripTypeScriptTypes } from 'node:module'
import { test } from 'node:test'
import { chromium } from 'playwright'
import { daemon, listen, secureDaemon } from './fixtures/daemon.ts'

const js = (file: string) => stripTypeScriptTypes(readFileSync(new URL(import.meta.resolve(file)), 'utf8'))
const files = new Map([['/runtime.js', js('@tariboy/client')], ['/core.js', js('@tariboy/core-client')]])
const html = '<!doctype html><script type="importmap">{"imports":{"@tariboy/client":"/runtime.js"}}</script>'

test('generated Core client watches two real cross-origin daemons in Chromium', { timeout: 30000 }, async t => {
  const app = createServer((req, res) => {
    if (req.url === '/') {
      return res.writeHead(200, { 'Content-Type': 'text/html' })
        .end(html)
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
  const result = await page.evaluate(async ({ local, legacy, token, cwd }) => {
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
    // Different wire parameters, same cleaned directory. Every surviving
    // subscription must observe the registration after all three refusals.
    const { thread } = clients[0].core
    const changes = Array.from({ length: 16 }, () => Promise.withResolvers<string>())
    const errors: string[] = []
    const report = (error: Error) => errors.push(error.name + ': ' + error.message)
    const stops = await Promise.all(changes.map((change, i) =>
      thread.list.watch({ cwd: cwd + '/.'.repeat(i) }, rows => {
        if (rows?.[0]) change.resolve(rows[0].id)
      }, report)))
    await thread.list.watch({}, () => {}, report).catch(report)
    const identity = () => clients[0].daemon.identity({}, { transport: 'ws' })
    const pending = Array.from({ length: 32 }, identity)
    await identity().catch(report)
    const accepted = await Promise.all(pending)
    await thread.list({ cwd: '/'.repeat(1024 * 1024) }, { transport: 'ws' }).catch(report)
    const { id } = await thread.create({ cwd, harness: 'opencode', permission_mode: 'default' })
    const changed = await Promise.all(changes.map(change => change.promise))
    await Promise.all(stops.map(stop => stop()))
    await thread.remove({ id })
    const limits = { errors, accepted: accepted.length, preserved: changed.filter(value => value === id).length }
    await (window as Window & typeof globalThis & { revokeLegacy(): Promise<void> }).revokeLegacy()
    const denied = await clients[1].daemon.identity({}).catch(error => error instanceof HttpError && error.status)
    b.close()
    const stillOpen = Number((await clients[0].daemon.status({}, { transport: 'ws' })).pid)
    a.close()
    return { snapshots, stillOpen, identities, overWS, denied, limits }
  }, { local: local.baseUrl, legacy: legacy.baseUrl, token, cwd: local.home })
  assert.deepEqual(result.limits, {
    errors: ['RangeError: Invalid, duplicate or excess watch', 'RangeError: Too many pending calls', 'ProtocolError: RPC frame exceeds 1 MiB'],
    accepted: 32, preserved: 16,
  })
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

test('the existing Core client rejects identity after external session revocation', { timeout: 30000 }, async t => {
  const allowed = 'https://ui.example.test'
  const secure = await secureDaemon(t, allowed)
  const preflight = (origin: string) => new Promise<[number | undefined, string | undefined]>((done, reject) => {
    request(secure.baseUrl + '/login', {
      method: 'OPTIONS',
      headers: { Origin: origin, 'Access-Control-Request-Method': 'POST' },
      cert: readFileSync(secure.clientCertificate.certPath),
      key: readFileSync(secure.clientCertificate.keyPath),
    }, response => {
      response.resume()
      done([response.statusCode, response.headers['access-control-allow-origin']])
    }).on('error', reject).end()
  })
  assert.deepEqual(await preflight(allowed), [204, allowed])
  assert.deepEqual(await preflight(allowed + ':8443'), [403, undefined])
  const local = await daemon(t, secure.baseUrl)
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage({ clientCertificates: [secure.clientCertificate] })
  // Serve only the test application at the secure origin. All API requests reach the real listeners.
  await page.route(secure.baseUrl + '/', route => route.fulfill({ contentType: 'text/html', body: html }))
  for (const [path, body] of files) {
    await page.route(secure.baseUrl + path, route => route.fulfill({ contentType: 'text/javascript', body }))
  }
  await page.exposeFunction('revokeSession', secure.revokeSession)
  await page.goto(secure.baseUrl)
  const result = await page.evaluate(async ({ credentials, local }) => {
    const runtime = '/runtime.js', core = '/core.js'
    const { anonymous, session, createConnection, HttpError }: typeof import('@tariboy/client') = await import(runtime)
    const { createCoreClient }: typeof import('@tariboy/core-client') = await import(core)
    const a = createConnection({ baseUrl: location.origin, auth: session() })
    const b = createConnection({ baseUrl: local, auth: anonymous() })
    const client = createCoreClient(a)
    const other = createCoreClient(b)
    await a.login(credentials)
    const owner = await client.daemon.identity({})
    const before = await other.daemon.identity({})
    await (window as Window & typeof globalThis & { revokeSession(): Promise<void> }).revokeSession()
    const denied = await client.daemon.identity({}).catch(error => error instanceof HttpError && error.status)
    const after = await other.daemon.identity({})
    a.close()
    b.close()
    return { owner, before, denied, after }
  }, { credentials: secure.credentials, local: local.baseUrl })
  assert.match(result.owner.principal_id, /^user_/)
  assert.notEqual(result.owner.installation_id, result.before.installation_id)
  assert.equal(result.denied, 401)
  assert.deepEqual(result.after, result.before)
})
