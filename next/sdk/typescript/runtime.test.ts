import assert from 'node:assert/strict'
import { test } from 'node:test'
import { setTimeout as sleep } from 'node:timers/promises'
import { anonymous, bearer, session, createConnection, codec } from '@tariboy/client'
import { target } from './fixtures/target.ts'

const version = '1.0.0'
const ws = { transport: 'ws' } as const
const fail = (error: Error) => assert.fail(error.message)

test('proxy prefix and credentials stay scoped even when watch IDs coincide', async t => {
  const a = await target(t, 'a'), b = await target(t, 'b')
  b.state.token = 'private'
  const first = createConnection({ baseUrl: a.baseUrl, auth: anonymous() })
  const second = createConnection({ baseUrl: b.baseUrl + '/', auth: bearer('private') })
  const seen: string[] = []
  const stop = await first.watch<string>('core.read', {}, value => seen.push(value), fail)
  assert.deepEqual(seen, ['a'])
  const end = await second.watch<string>('core.read', {}, value => seen.push(value), fail)
  assert.deepEqual(seen, ['a', 'b'])
  await stop()
  await stop()
  first.close()
  assert.equal(await second.call('core.read', {}, version, ws), true)
  await end()
  second.close()
  assert.deepEqual(seen, ['a', 'b'])
  assert.deepEqual(a.state.tickets, [])
  assert.deepEqual(b.state.tickets, ['{"target":"rpc"}'])
  assert.deepEqual(b.state.sockets, ['/prefix/rpc'])
  assert.equal(a.state.frames.length, 2)
  assert.equal(JSON.parse(a.state.frames[0]!).params.id, JSON.parse(b.state.frames[0]!).params.id)
})

test('login and ticket failures never downgrade, redirects and foreign URLs are rejected', async t => {
  const { baseUrl, state } = await target(t, 'test')
  const c = createConnection({ baseUrl, auth: session() })
  await assert.rejects(c.login({ user: 'test', password: 'no' }), { status: 401 })
  await assert.rejects(c.call('core.read', {}, version))
  assert.deepEqual(state.requests, ['/prefix/login'])
  await c.login({ user: 'test', password: 'ok' })
  state.rejectTicket = true
  await assert.rejects(c.call('core.read', {}, version, ws), { status: 429 })
  assert.deepEqual(state.sockets, [])
  await assert.rejects(c.http('/redirect', {}))
  await assert.rejects(c.http(baseUrl + '/rpc', {}))
  await assert.rejects(c.http('/../prefix/rpc', {}))
  assert.equal(state.frames.length, 0)
  state.rejectTicket = false
  await c.call('core.read', {}, version, ws)
  await c.logout()
  assert.equal(state.requests.at(-1), '/prefix/auth')
  await assert.rejects(c.call('core.read', {}, version))
  c.close()
})

test('checks current owner version before dispatch and forgets stale catalog after RPC errors', async t => {
  const { baseUrl, state } = await target(t, 'test')
  const c = createConnection({ baseUrl, auth: anonymous() })
  await assert.rejects(c.call('echo.messages.ping', {}, '1.2.0'))
  await assert.rejects(c.call('echo.messages.ping', {}, '2.0.0'))
  await assert.rejects(c.call('core.missing', {}, version))
  await assert.rejects(c.call('daemon.watch', {}, version))
  assert.equal(state.frames.length, 0)
  await c.call('echo.messages.ping', {}, '1.1.3')
  assert.equal(JSON.parse(state.frames[0]!)['x-tariboy-api'], '1.1.3')
  await assert.rejects(c.call('core.fail', {}, version), { code: -32005, data: { x: 1 } })
  state.version = '2.0.0'
  await assert.rejects(c.call('echo.messages.ping', {}, version))
  await assert.rejects(c.call('core.bad', {}, version), { name: 'ProtocolError' })
  await assert.rejects(c.call('core.read', { value: 'あ'.repeat(360000) }, version))
  assert.equal(state.frames.length, 3)
  c.close()
})

test('round trips signed and unsigned 64-bit JSON numbers with no string tags or rounding', async t => {
  const { baseUrl, state } = await target(t, 'test')
  const c = createConnection({ baseUrl, auth: anonymous() })
  const signed = { format: 'int64' }, unsigned = { format: 'uint64' }
  const decode = codec({ properties: { small: signed, n: unsigned } }, {})
  const value = await c.call('core.read', { i: -9223372036854775808n, u: 18446744073709551615n }, version, {}, decode)
  assert.deepEqual(value, { n: 18446744073709551615n, name: 'test', small: 2n })
  assert.match(state.frames[0]!, /"i":-9223372036854775808,"u":18446744073709551615/)
  const ref = { $ref: '#/components/schemas/Node' }
  const recursive = codec(ref, { Node: { properties: {
    child: ref, ids: { items: signed }, counts: { additionalProperties: unsigned },
  } } })
  assert.deepEqual(recursive({ child: { ids: [0, 1], counts: { a: 2 }, other: null } }),
    { child: { ids: [0n, 1n], counts: { a: 2n }, other: null } })
  assert.throws(() => decode({ n: -1 }))
  assert.throws(() => decode({ small: 9223372036854775808n }))
  c.close()
})

test('reconnect restores snapshots and thread cursors, reports gaps, never replays lost writes', async t => {
  const { baseUrl, state } = await target(t, 'test')
  const c = createConnection({ baseUrl, auth: anonymous() })
  const snapshots: unknown[] = [], events: unknown[] = [], errors: string[] = []
  const report = (error: Error) => errors.push(error.name)
  const stop = await c.watch('core.read', {}, data => snapshots.push(data), report)
  const end = await c.watchThread<{ seq: bigint }>({ id: 'thread' }, data => events.push(data.seq), report)
  await assert.rejects(c.call('core.write', {}, version, ws), { name: 'ConnectionError' })
  await c.reconnect()
  assert.deepEqual(snapshots, ['test', 'test'])
  assert.deepEqual(events, [1n, 4n])
  assert.deepEqual(errors, ['ConnectionError', 'ConnectionError', 'ThreadGapError'])
  assert.equal(state.catalogs, 2)
  const requests = state.frames.map(s => JSON.parse(s))
  assert.equal(requests.filter(r => r.method === 'core.write').length, 1)
  assert.deepEqual(requests.at(-1).params, { id: 'thread', run_id: 'r', after: 1 })
  await stop()
  await end()
  c.close()
})

test('bounded calls and watches, rpc.cancel sent for an aborted in-flight request', async t => {
  const { baseUrl, state } = await target(t, 'test')
  const c = createConnection({ baseUrl, auth: anonymous() })
  const stops = await Promise.all(Array.from({ length: 16 }, (_, page) => c.watch('core.read', { page }, () => {}, fail)))
  await assert.rejects(c.watchThread({ id: 't' }, () => {}, fail))
  await Promise.all(stops.slice(1).map(stop => stop()))
  const ctrl = new AbortController()
  const pending = Array.from({ length: 32 }, () => c.call('core.hold', {}, version, { ...ws, signal: ctrl.signal }))
  const results = Promise.allSettled(pending)
  await assert.rejects(c.call('core.read', {}, version, ws))
  for (let i = 0; i < 100 && state.frames.length < 63; i++) await sleep(5)
  const stopping = stops[0]!()
  ctrl.abort()
  for (const result of await results) assert.equal(result.status, 'rejected')
  await stopping
  assert.equal(state.frames.filter(s => JSON.parse(s).method === 'daemon.unwatch').length, 16)
  await c.call('core.read', {}, version, ws)
  const cancels = state.frames.map(s => JSON.parse(s)).filter(r => r.method === 'rpc.cancel')
  assert.equal(cancels.length, 32)
  assert.equal(cancels[0].params.id, JSON.parse(state.frames[31]!).id)
  assert.equal(state.sockets.length, 1)
  c.close()
})

test('terminal uses a separate ticket, binary data and validated dimensions', async t => {
  const { baseUrl, state } = await target(t, 'test')
  state.token = 'private'
  const c = createConnection({ baseUrl, auth: bearer('private') })
  const arg = { id: 'i & j', cols: 80, rows: 24 }
  await assert.rejects(c.terminal({ ...arg, rows: 0 }, () => {}, fail))
  const received = Promise.withResolvers<Uint8Array>()
  const terminal = await c.terminal(arg, received.resolve, received.reject)
  assert.throws(() => terminal.resize(65536, 24))
  assert.throws(() => terminal.write(new Uint8Array(65537)))
  terminal.resize(65535, 1)
  terminal.write(new Uint8Array([0, 255]))
  assert.deepEqual(await received.promise, new Uint8Array([0, 255]))
  assert.deepEqual(state.terminal, ['{"cols":65535,"rows":1}', Buffer.from([0, 255])])
  assert.deepEqual(state.sockets, ['/prefix/terminal?id=i+%26+j&cols=80&rows=24'])
  assert.deepEqual(state.tickets.map(s => JSON.parse(s)), [{ target: 'terminal', id: arg.id }])
  terminal.close()
  const thread = await c.terminal({ ...arg, id: 'thread_a', run_id: 'run_a' }, received.resolve, received.reject)
  assert.equal(state.sockets.at(-1), '/prefix/terminal?id=thread_a&cols=80&rows=24&run_id=run_a')
  assert.deepEqual(JSON.parse(state.tickets.at(-1)!), { target: 'terminal', id: 'thread_a', run_id: 'run_a' })
  thread.close()
  c.close()
})

test('revocation is reported and retired subscriptions never follow the next account', async t => {
  const { baseUrl, state } = await target(t, 'test')
  const c = createConnection({ baseUrl, auth: session() })
  const errors: Error[] = []
  await c.login({ user: 'one', password: 'ok' })
  await c.watch('core.read', {}, () => {}, e => errors.push(e))
  state.token = 'revoked'
  await assert.rejects(c.call('core.read', {}, version), { status: 403 })
  assert.equal(errors[0]?.name, 'HttpError')
  await assert.rejects(c.reconnect())
  await c.login({ user: 'two', password: 'ok' })
  await c.reconnect()
  assert.equal(state.frames.length, 1)
  c.close()
  const wrong = createConnection({ baseUrl, auth: bearer('wrong') })
  await assert.rejects(wrong.call('core.read', {}, version), { status: 403 })
  wrong.close()
})

test('interrupted response is a connection error, oversized RPC replies stop the reader', async t => {
  const { baseUrl, state } = await target(t, 'test')
  const c = createConnection({ baseUrl, auth: anonymous() })
  await assert.rejects(c.call('core.write', {}, version), { name: 'ConnectionError' })
  await assert.rejects(c.call('core.large', {}, version, { signal: AbortSignal.timeout(2000) }), { name: 'ProtocolError' })
  assert.equal(state.frames.length, 2)
  c.close()
})

test('a reconnect uses the parameters supplied at subscribe time', async t => {
  const { baseUrl, state } = await target(t, 'test')
  const c = createConnection({ baseUrl, auth: anonymous() })
  const params = { filter: { since: 9n } }
  const stop = await c.watch('core.read', params, () => {}, () => {})
  params.filter.since = 17n
  await c.reconnect()
  assert.equal(JSON.parse(state.frames[1]!).params.params.filter.since, 9)
  await stop()
  c.close()
})

test('the catalog must allow watching the original method before subscription', async t => {
  const { baseUrl, state } = await target(t, 'test')
  const c = createConnection({ baseUrl, auth: anonymous() })
  await assert.rejects(c.watch('echo.messages.ping', {}, () => {}, fail), { name: 'CompatibilityError' })
  assert.equal(state.frames.length, 0)
  c.close()
})

test('a concurrent new watch is not restored twice during reconnect', async t => {
  const { baseUrl } = await target(t, 'test')
  const c = createConnection({ baseUrl, auth: anonymous() })
  const snapshots: string[] = []
  const stop = await c.watch('core.read', {}, () => {}, () => {})
  const [, end] = await Promise.all([
    c.reconnect(),
    c.watch<string>('core.read', {}, data => snapshots.push(data), fail),
  ])
  assert.deepEqual(snapshots, ['test'])
  await end()
  await stop()
  c.close()
})

test('remote targets require HTTPS before any credentials can be sent', () => {
  for (const auth of [anonymous(), bearer('token'), session()]) {
    for (const baseUrl of ['http://example.org/', 'http://127.0.0.1.example.org', 'http://[::2]/']) {
      assert.throws(() => createConnection({ baseUrl, auth }), /HTTPS/)
    }
  }
})

test('generated clients validate signed and unsigned arguments before discovery', async t => {
  const { createTasksClient } = await import('@tariboy/tasks-client')
  const { createCoreClient } = await import('@tariboy/core-client')
  const { baseUrl, state } = await target(t, 'bounds')
  const c = createConnection({ baseUrl, auth: anonymous() })
  t.after(() => c.close())
  await assert.rejects(async () => createTasksClient(c).items.done({ key: 'DEV-1', version: 1n << 63n }), /out of range/)
  await assert.rejects(async () => createCoreClient(c).core.thread.watch({ id: 't', after: -1n }), /out of range/)
  assert.deepEqual(state.requests, [])
})

test('shared early watch replays its latest snapshot and releases after the final observer', async t => {
  const { baseUrl, state } = await target(t, 'shared')
  const c = createConnection({ baseUrl, auth: anonymous() })
  t.after(() => c.close())
  const rows: unknown[] = []
  const listen = (params: object) => c.watch('core.read', params, data => rows.push(data), fail)
  const [a, b] = await Promise.all([listen({ key: 9007199254740993n, page: 1 }), listen({ page: 1, key: 9007199254740993n })])
  const late = await listen({ page: 1, key: 9007199254740993n })
  assert.deepEqual(rows, ['shared', 'shared', 'shared'])
  await a()
  await a()
  await b()
  assert.equal(state.frames.length, 1)
  await late()
  assert.equal(state.frames.length, 2)
})

test('generated provider watch handles an error before ACK without disconnecting core', async t => {
  const { createTasksClient } = await import('@tariboy/tasks-client')
  const { baseUrl, state } = await target(t, 'online')
  const c = createConnection({ baseUrl, auth: anonymous() })
  t.after(() => c.close())
  const rows: unknown[] = []
  const stop = await c.watch('core.read', {}, value => rows.push(value), fail)
  const end = await createTasksClient(c).items.list.watch({ queue: 'DEV' },
    list => rows.push(list?.[0]?.version), error => rows.push(error.message))
  await end()
  await stop()
  assert.deepEqual(rows, ['online', 1n, 'provider stopped'])
  assert.deepEqual(state.frames.map(raw => JSON.parse(raw).method), ['daemon.watch', 'daemon.watch', 'daemon.unwatch'])
  assert.equal(state.catalogs, 1)
  assert.equal(state.sockets.length, 1)
})

test('an idle thread starts without a gap, sequence loss and later run changes still signal gaps', { timeout: 5000 }, async t => {
  const { baseUrl } = await target(t, 'stream')
  const c = createConnection({ baseUrl, auth: anonymous() })
  t.after(() => c.close())
  for (const api of ['1.0.0', '1.5.0']) {
    const seen: (bigint | string)[] = []
    const applied = Promise.withResolvers<void>()
    const stop = await c.watchThread<{ seq: bigint }>({ id: 'new' }, batch => {
      seen.push(batch.seq)
      if (batch.seq === 5n) applied.resolve()
    }, error => seen.push(error.name), api)
    await applied.promise
    await stop()
    assert.deepEqual(seen, [0n, 1n, 'ThreadGapError', 3n, 'ThreadGapError', 4n, 'ThreadGapError', 5n])
  }
})

test('typed streams resume applied bigint cursors without replaying writes, and end independently', async t => {
  const { createCoreClient } = await import('@tariboy/core-client')
  const { baseUrl, state } = await target(t, 'stream')
  const c = createConnection({ baseUrl, auth: anonymous() })
  t.after(() => c.close())
  const endings: string[] = []
  const batches: bigint[] = []
  const subscribe = (id: string) => createCoreClient(c).core.thread.watch.stream({ id }, {},
    batch => { batches.push(batch.seq) }, end => endings.push(end.reason))
  const stop = await subscribe('t')
  assert.deepEqual(batches, [9007199254740993n])
  await assert.rejects(c.call('core.write', {}, version, ws), { name: 'ConnectionError' })
  await c.reconnect()
  const resume = state.frames.findLast(s => JSON.parse(s).method === 'daemon.stream')!
  const resumed = JSON.parse(resume).params
  resumed.after = BigInt(/"after":(\d+)/.exec(resume)![1]!)
  assert.equal(resumed.generation, 'r')
  assert.equal(resumed.after, 9007199254740993n)
  const writes = state.frames.filter(s => JSON.parse(s).method === 'core.write').length
  assert.equal(writes, 1)
  await (await subscribe('complete'))()
  await (await subscribe('error'))()
  await stop()
  await stop()
  assert.deepEqual(endings, ['complete', 'error', 'unsubscribe'])
  assert.equal(state.sockets.length, 2)
})

test('subscription timeout frees the slot on the original socket after rpc.cancel', async t => {
  const { baseUrl, state } = await target(t, 'stream')
  const c = createConnection({ baseUrl, auth: anonymous() })
  t.after(() => c.close())
  const deadline = new AbortController()
  const timer = t.mock.method(AbortSignal, 'timeout', () => deadline.signal)
  const accepted = Promise.withResolvers<void>()
  const pending = c.stream('core.thread.watch', { id: 'timeout' }, {}, () => accepted.resolve(), () => {})
  await accepted.promise
  deadline.abort()
  await assert.rejects(pending)
  timer.mock.restore()
  await c.call('core.read', {}, version, ws)
  const frames = state.frames.map(raw => JSON.parse(raw))
  assert.deepEqual(frames.map(f => f.method), ['daemon.stream', 'rpc.cancel', 'daemon.unwatch', 'core.read'])
  assert.equal(frames[2].params.id, frames[0].params.id)
  assert.equal(state.sockets.length, 1)
})

test('profile replacement retires direct watches and streams before reconnect', async t => {
  const { baseUrl, state } = await target(t, 'stream')
  state.token = 'credential'
  const c = createConnection({ baseUrl, auth: bearer(state.token) })
  t.after(() => c.close())
  const ends: string[] = []
  const stop = await c.stream('core.thread.watch', { id: 'private' }, { generation: 'r', after: 7n },
    () => {}, end => ends.push(end.reason))
  const unwatch = await c.watch('core.read', { filter: 'private' }, () => {}, () => {})
  await c.reconnect({ restore: false })
  await c.reconnect()
  await stop()
  await unwatch()
  await c.call('core.read', {}, version, ws)
  assert.deepEqual(ends, ['unsubscribe'])
  assert.deepEqual(state.frames.map(raw => JSON.parse(raw).method), ['daemon.stream', 'daemon.watch', 'core.read'])
})

test('attachment upload uses authenticated multipart, cancellation, and JSON history on the same connection', async t => {
  const { createHttpClient } = await import('@tariboy/http-client')
  const c = createConnection({ baseUrl: 'https://studio.example/proxy', auth: bearer('secret') })
  t.after(() => c.close())
  const http = createHttpClient(c)
  const metadata = { thread_id: 't', installation_id: 'i', principal_id: 'p', cwd: '/app',
    files: [{ name: 'same.txt', size: 0 }, { name: 'same.txt', size: 2 }] }
  const files = [new File([], 'same.txt'), new File(['ok'], 'same.txt')]
  const controller = new AbortController()
  const requests: Request[] = []
  t.mock.method(globalThis, 'fetch', async (url: URL, init: RequestInit) => {
    const req = new Request(url, init)
    requests.push(req)
    return Response.json(req.url.endsWith('/info') ? { batches: [] } : { batch_id: 'b' })
  })
  const batch = await http.uploadThreadAttachments(metadata, files, controller.signal)
  assert.equal(batch.batch_id, 'b')
  const result = await http.threadAttachmentsInfo({ thread_id: 't', batch_ids: ['b'] })
  assert.deepEqual(result.batches, [])
  assert.deepEqual(requests.map(r => r.url), ['https://studio.example/proxy/thread-attachments', 'https://studio.example/proxy/thread-attachments/info'])
  for (const req of requests) {
    assert.equal(req.headers.get('authorization'), 'Bearer secret')
    assert.equal(req.credentials, 'include')
    assert.equal(req.redirect, 'error')
    assert.equal(req.cache, 'no-store')
  }
  const body = await requests[0]!.formData()
  assert.deepEqual([...body.keys()], ['metadata', 'file', 'file'])
  assert.deepEqual(JSON.parse(String(body.get('metadata'))), metadata)
  assert.deepEqual(await Promise.all(body.getAll('file').map(f => (f as File).text())), ['', 'ok'])
  assert.deepEqual(await requests[1]!.json(), { thread_id: 't', batch_ids: ['b'] })
  controller.abort()
  assert.equal(requests[0]!.signal.aborted, true)
  await assert.rejects(http.uploadThreadAttachments(metadata, files, controller.signal), { name: 'AbortError' })
  assert.equal(requests.length, 2)
})

test('Core 1.8 accepts text sends and never receives attachment sends', async t => {
  const { createCoreClient } = await import('@tariboy/core-client')
  const c = createConnection({ baseUrl: 'https://studio.example', auth: anonymous() })
  t.after(() => c.close())
  const frames: unknown[] = []
  t.mock.method(globalThis, 'fetch', async (url: URL, init: RequestInit) => {
    if (url.pathname === '/openrpc.json') return Response.json({ 'x-tariboy-apis': { core: '1.8.0' },
      methods: [{ name: 'core.thread.send', 'x-tariboy-transports': ['http'] }] })
    const frame = JSON.parse(String(init.body))
    frames.push(frame['x-tariboy-api'])
    return Response.json({ jsonrpc: '2.0', id: frame.id, result: {} })
  })
  const { send } = createCoreClient(c).core.thread
  await send({ id: 't', text: 'ok' })
  await assert.rejects(send({ id: 't', text: 'ok', attachment_batch_id: 'b' }), { name: 'CompatibilityError' })
  assert.deepEqual(frames, ['1.8.0'])
})

test('Core 1.12 accepts attachments and rejects environment changes before dispatch', async t => {
  const { createCoreClient } = await import('@tariboy/core-client')
  const c = createConnection({ baseUrl: 'https://studio.example', auth: anonymous() })
  t.after(() => c.close())
  const frames: unknown[] = []
  t.mock.method(globalThis, 'fetch', async (url: URL, init: RequestInit) => {
    if (url.pathname === '/openrpc.json') return Response.json({ 'x-tariboy-apis': { core: '1.12.0' },
      methods: ['core.thread.send', 'core.thread.create', 'core.iteration.start'].map(name => ({ name, 'x-tariboy-transports': ['http'] })) })
    const frame = JSON.parse(String(init.body))
    frames.push(frame['x-tariboy-api'])
    return Response.json({ jsonrpc: '2.0', id: frame.id, result: {} })
  })
  const { thread, iteration } = createCoreClient(c).core
  const send = { id: 't', text: 'ok', attachment_batch_id: 'b' }
  await thread.send(send)
  const incompatible = { name: 'CompatibilityError' }
  await assert.rejects(thread.send({ ...send, environment: {} }), incompatible)
  await assert.rejects(thread.send({ id: 't', text: 'ok', environment: {} }), incompatible)
  await assert.rejects(thread.create({ harness: 'codex', cwd: '/app', environment: {} }), incompatible)
  await assert.rejects(iteration.start({ name: 'sample', environment: {} }), incompatible)
  assert.deepEqual(frames, ['1.9.0'])
})

for (const status of [401, 403, 404, 409]) test(`private telemetry follows each RPC and retires on profile change or HTTP ${status} without resetting auth`, async t => {
  const { baseUrl, state } = await target(t, 'observed')
  state.token = 'private'
  const nativeFetch = fetch
  const uploads: { instance: string | null, data: unknown }[] = []
  const headers: (string | null)[] = []
  let discoveries = 0, closed = 0, started = 0
  const submits: Array<(rows: unknown[]) => Promise<void>> = []
  const outcomes: unknown[] = []
  const parent = (i: number) => '00-11111111111111111111111111111111-' + String(i).padStart(16, '0') + '-01'
  t.mock.method(globalThis, 'fetch', async (url: URL, init: RequestInit) => {
    const h = new Headers(init.headers)
    if (url.pathname === '/prefix/rpc') headers.push(h.get('traceparent'))
    if (url.href !== baseUrl + '/telemetry') return nativeFetch(url, init)
    assert.equal(h.get('authorization'), 'Bearer private')
    assert.equal(h.get('traceparent'), null)
    if (init.method === 'GET') {
      discoveries++
      return Response.json({ instance: 'daemon.' + discoveries, tracing: discoveries === 1, logs: true, log_level: 'DEBUG' })
    }
    uploads.push({ instance: h.get('x-tariboy-instance'), data: JSON.parse(String(init.body)) })
    return new Response(null, { status: uploads.length === 1 ? 204 : status })
  })
  const c = createConnection({ baseUrl, auth: bearer('private'), telemetry: async (policy, submit) => {
    submits.push(submit)
    return {
      begin() {
        started++
        return { traceparent: parent(started), end(error?: unknown) { outcomes.push(error) } }
      },
      close() { closed++ },
    }
  } })
  t.after(() => c.close())
  await c.refresh()
  await c.refresh()
  assert.equal(submits.length, 1)
  await Promise.all([c.call('core.read', {}, version), c.call('core.read', {}, version, ws), c.call('core.read', {}, version, ws)])
  assert.deepEqual(headers, [parent(1)])
  const frames = state.frames.map(frame => JSON.parse(frame))
  assert.deepEqual(frames.filter(frame => frame['x-tariboy-traceparent']).map(frame => frame['x-tariboy-traceparent']).sort(), [parent(2), parent(3)])
  assert.ok(frames.every(frame => !Object.keys(frame.params).length))
  assert.deepEqual(outcomes, [undefined, undefined, undefined])
  await submits[0]!([{ kind: 'span' }])
  await submits[0]!(Array(65).fill({}))
  await submits[0]!(['あ'.repeat(22000)])
  assert.deepEqual(uploads, [{ instance: 'daemon.1', data: [{ kind: 'span' }] }])
  await c.reconnect({ restore: false })
  assert.equal(closed, 1)
  assert.equal(discoveries, 2)
  await submits[0]!([{}])
  await c.call('core.read', {}, version)
  assert.equal(headers.at(-1), null)
  await submits[1]!([{}])
  assert.equal(uploads.length, 2)
  assert.equal(uploads[1]?.instance, 'daemon.2')
  assert.equal(closed, 2)
  await c.call('core.read', {}, version)
  c.close()
  await submits[1]!([{}])
  assert.equal(uploads.length, 2)
})

test('stalled or disabled telemetry does not delay a write or resurrect a retired session', async t => {
  const { baseUrl, state } = await target(t, 'offline')
  const nativeFetch = fetch
  let lookups = 0, factories = 0
  const delayed = Promise.withResolvers<Response>()
  t.mock.method(globalThis, 'fetch', (url: URL, init: RequestInit) => {
    if (url.href !== baseUrl + '/telemetry') return nativeFetch(url, init)
    lookups++
    return lookups === 1 ? delayed.promise : Response.json({ instance: 'new', tracing: false, logs: false, log_level: '' })
  })
  const c = createConnection({ baseUrl, auth: anonymous(), telemetry: async () => { factories++; throw Error() } })
  t.after(() => c.close())
  await assert.rejects(c.call('core.write', {}, version, { signal: AbortSignal.timeout(1000) }), { name: 'ConnectionError' })
  assert.equal(lookups, 1)
  assert.equal(state.frames.length, 1)
  await c.reconnect()
  delayed.resolve(Response.json({ instance: 'old', tracing: true, logs: true, log_level: 'DEBUG' }))
  await c.call('core.read', {}, version)
  assert.equal(lookups, 2)
  assert.equal(factories, 0)
})

test('start a UI action before catalog checks and a transport child only on dispatch', async t => {
  const { baseUrl } = await target(t, 'action')
  const nativeFetch = fetch
  const phases: string[] = []
  t.mock.method(globalThis, 'fetch', (url: URL, init: RequestInit) => {
    if (url.href !== baseUrl + '/telemetry') return nativeFetch(url, init)
    return Response.json({ instance: 'local', tracing: false, logs: true, log_level: 'INFO' })
  })
  const c = createConnection({ baseUrl, auth: anonymous(), telemetry: async () => ({
    begin(method) {
      phases.push(method)
      return {
        get traceparent() { phases.push('dispatch'); return undefined },
        end(error) { phases.push(error ? 'failed' : 'ok'); throw Error('broken observer') },
      }
    },
    close() { throw Error('broken observer') },
  }) })
  await c.refresh()
  await assert.rejects(c.call('core.missing', {}, version), { name: 'CompatibilityError' })
  await c.call('core.read', {}, version)
  c.close()
  assert.deepEqual(phases, ['core.missing', 'failed', 'core.read', 'dispatch', 'ok'])
})

test('invalid parents and envelope overhead never displace a valid socket request', async t => {
  const { baseUrl, state } = await target(t, 'size')
  const nativeFetch = fetch
  t.mock.method(globalThis, 'fetch', (url: URL, init: RequestInit) => {
    if (url.href !== baseUrl + '/telemetry') return nativeFetch(url, init)
    return Response.json({ instance: 'local', tracing: true, logs: true, log_level: 'DEBUG' })
  })
  let parent = '00-00000000000000000000000000000000-2222222222222222-01'
  const c = createConnection({ baseUrl, auth: anonymous(), telemetry: async () => ({
    begin: () => ({ traceparent: parent, end() {} }), close() {},
  }) })
  t.after(() => c.close())
  await c.refresh()
  await c.call('core.read', { value: '' }, version, ws)
  parent = '00-11111111111111111111111111111111-2222222222222222-01'
  const size = 1024 * 1024 - state.frames[0]!.length
  await c.call('core.read', { value: 'x'.repeat(size) }, version, ws)
  assert.equal(state.frames[1]!.length, 1024 * 1024)
  assert.equal(state.frames.length, 2)
  assert.ok(state.frames.every(frame => !frame.includes('x-tariboy-traceparent')))
})
