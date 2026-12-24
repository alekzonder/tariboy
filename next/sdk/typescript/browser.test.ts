import assert from 'node:assert/strict'
import { test } from 'node:test'
import { chromium } from 'playwright'
import { target } from './fixtures/target.ts'

test('Chromium uses relative and cross-origin targets without leaking sessions or replaying writes', { timeout: 30000 }, async t => {
  const local = await target(t, 'local')
  const remote = await target(t, 'remote')
  remote.state.cors = local.origin
  const browser = await chromium.launch()
  t.after(() => browser.close())
  const page = await browser.newPage()
  await page.goto(local.origin)
  const observed = await page.evaluate(async baseUrl => {
    const moduleUrl = '/runtime.js'
    const { anonymous, createConnection, session }: typeof import('@tariboy/client') = await import(moduleUrl)
    const a = createConnection({ baseUrl: '/prefix/', auth: anonymous() })
    const b = createConnection({ baseUrl, auth: session() })
    const errors: string[] = [], snapshots: string[] = [], events: bigint[] = []
    const observe = (data: string) => snapshots.push(data)
    const report = (error: Error) => errors.push(error.name)
    const version = '1.0.0'
    await b.login({ user: 'browser', password: 'ok' })
    const result = await b.call<{ n: bigint }>('core.read', { n: 18446744073709551615n }, version)
    const stop = await a.watch('core.read', {}, observe, report)
    const end = await b.watch('core.read', {}, observe, report)
    const thread = await b.watchThread<{ seq: bigint }>({ id: 't' }, msg => events.push(msg.seq), report)
    const more = await Promise.all(Array.from({ length: 14 }, (_, page) => b.watch('core.read', { page }, () => {}, report)))
    await b.watch('core.read', { page: 14 }, observe, report).catch(report)
    await Promise.all(more.map(cancel => cancel()))
    await b.call('core.write', {}, version, { transport: 'ws' }).catch(report)
    await b.reconnect()
    await stop()
    a.close()
    await end()
    await thread()
    const abort = new AbortController()
    const pending = b.call('core.hold', {}, version, { transport: 'ws', signal: abort.signal }).catch(report)
    await b.call('core.read', {}, version, { transport: 'ws' })
    abort.abort()
    await pending
    const received = Promise.withResolvers<Uint8Array>()
    const terminal = await b.terminal({ id: 'iter', cols: 80, rows: 24 }, received.resolve, received.reject)
    terminal.resize(100, 25)
    terminal.write(new Uint8Array([0, 254]))
    const bytes = [...await received.promise]
    terminal.close()
    await b.logout()
    b.close()
    return { n: result.n, snapshots, errors, events, bytes }
  }, remote.baseUrl)
  assert.deepEqual(observed, {
    n: 18446744073709551615n, snapshots: ['local', 'remote', 'remote'],
    errors: ['RangeError', 'ConnectionError', 'ConnectionError', 'ConnectionError', 'ThreadGapError', 'AbortError'],
    events: [1n, 4n], bytes: [0, 254],
  })
  assert.equal(remote.state.frames.filter(text => text.includes('core.write')).length, 1)
  assert.equal(remote.state.frames.filter(text => text.includes('rpc.cancel')).length, 1)
  assert.equal(remote.state.tickets.length, 3)
  assert.deepEqual(remote.state.sockets, ['/prefix/rpc', '/prefix/rpc', '/prefix/terminal?id=iter&cols=80&rows=24'])
  assert.deepEqual(local.state.tickets, [])
})
