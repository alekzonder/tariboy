import { createServer } from 'node:http'
import { once } from 'node:events'
import { readFileSync } from 'node:fs'
import { stripTypeScriptTypes } from 'node:module'
import type { AddressInfo } from 'node:net'
import type { TestContext } from 'node:test'
import { WebSocketServer } from 'ws'
import { version as coreVersion } from '@tariboy/core-client'
import { version as tasksVersion } from '@tariboy/tasks-client'

const methods = ['core.read', 'tasks.items.list', 'core.write', 'core.hold', 'core.bad', 'core.large', 'core.fail', 'echo.messages.ping',
  'daemon.watch', 'daemon.unwatch', 'daemon.stream', 'core.thread.watch'].map(name => ({
    name, 'x-tariboy-stream': name === 'core.thread.watch' ? { mode: 'buffered' } : undefined, 'x-tariboy-transports': /watch$/.test(name) ? ['ws'] : ['http', 'ws'],
    'x-tariboy-watch': name === 'core.read' || name === 'tasks.items.list' ? { subscribe: 'daemon.watch', notify: 'daemon.changed', cancel: 'daemon.unwatch' } : undefined,
  }))

export async function target(t: TestContext, name: string) {
  const state = {
    version: '1.1.0', catalogs: 0, rejectTicket: false, token: '', cors: '',
    requests: [] as string[], sockets: [] as string[], frames: [] as string[],
    terminal: [] as (string | Buffer)[], tickets: [] as string[],
  }
  const server = createServer(async (req, res) => {
    const path = req.url!
    if (path === '/') return res.writeHead(200, { 'Content-Type': 'text/html' }).end('<!doctype html>')
    if (path === '/runtime.js') {
      const file = readFileSync(new URL(import.meta.resolve('@tariboy/client')), 'utf8')
      return res.writeHead(200, { 'Content-Type': 'text/javascript' }).end(stripTypeScriptTypes(file))
    }
    if (state.cors && req.headers.origin === state.cors) {
      res.setHeader('Access-Control-Allow-Origin', state.cors)
      res.setHeader('Access-Control-Allow-Credentials', 'true')
      res.setHeader('Access-Control-Allow-Headers', 'authorization,content-type')
      if (req.method === 'OPTIONS') return res.writeHead(204).end()
    }
    if (!path.startsWith('/prefix/')) return res.writeHead(404).end()
    state.requests.push(path)
    let body = ''
    for await (const chunk of req) body += chunk
    const reply = (value: unknown) => res.end(JSON.stringify(value))
    if (path === '/prefix/login' && !req.headers.authorization) {
      if (JSON.parse(body).password !== 'ok') return res.writeHead(401).end()
      state.token = name + '-session'
      return reply({ token: state.token })
    }
    if (req.headers.authorization !== (state.token ? 'Bearer ' + state.token : undefined)) {
      return res.writeHead(403).end()
    }
    switch (path) {
      case '/prefix/openrpc.json':
        state.catalogs++
        return reply({ methods, 'x-tariboy-apis': { core: name === 'stream' ? coreVersion : '1.0.0', tasks: tasksVersion, echo: state.version } })
      case '/prefix/redirect':
        return res.writeHead(307, { location: '/prefix/rpc' }).end()
      case '/prefix/auth': return reply({ ok: true })
      case '/prefix/ws-ticket':
        state.tickets.push(body)
        if (state.rejectTicket) return res.writeHead(429).end()
        return reply({ ticket: name + '-ticket', expires_in: 30 })
      case '/prefix/rpc': {
        state.frames.push(body)
        const { method, id } = JSON.parse(body)
        const jsonrpc = '2.0'
        if (method === 'core.bad') return reply({ jsonrpc, id: -1, result: true })
        if (method === 'core.fail') return reply({ jsonrpc, id, error: { code: -32005, message: 'changed', data: { x: 1 } } })
        if (method === 'core.hold') return
        if (method === 'core.large') return res.write(' '.repeat(1024 * 1024 + 1))
        if (method === 'core.write') {
          res.write('{')
          return setTimeout(() => res.destroy(), 30)
        }
        return res.end('{"jsonrpc":"2.0","id":' + id + ',"result":{"name":"' + name + '","n":18446744073709551615,"small":2}}')
      }
      default: res.writeHead(404).end()
    }
  })
  const sockets = new WebSocketServer({ server })
  sockets.on('connection', (ws, req) => {
    const path = req.url!
    state.sockets.push(path)
    if (state.token && req.headers['sec-websocket-protocol']?.replaceAll(' ', '') !== 'tariboy.v1,ticket.' + name + '-ticket') {
      ws.terminate()
      return
    }
    ws.on('message', (data, binary) => {
      const text = data.toString()
      if (path.startsWith('/prefix/terminal?')) {
        state.terminal.push(binary ? Buffer.from(data as Buffer) : text)
        if (binary) ws.send(data)
        return
      }
      state.frames.push(text)
      const { id, method, params } = JSON.parse(text)
      const send = (msg: object) => ws.send(JSON.stringify({ jsonrpc: '2.0', ...msg }))
      const changed = (result: string) => send({ method: 'daemon.changed', params: { id: params.id, result } })
      if ((method === 'daemon.stream' && params.params.id === 'new') ||
          (method === 'core.thread.watch' && params.id === 'new')) {
        for (const [generation, seq, gap] of [['', 0, false], ['first', 1, false],
          ['first', 3, false], ['first', 4, true], ['next', 5, false]]) {
          const batch = { seq, gap, events: seq ? [{ Seq: seq }] : [] }
          if (method === 'daemon.stream') {
            send({ method: 'daemon.streamed', params: { ...batch, subscription_id: params.id, generation } })
          } else {
            send({ method: 'core.thread.events', params: { ...batch, id: params.id, run_id: generation } })
          }
        }
        send({ id, result: true })
        return
      }
      switch (method) {
        case 'core.write': return ws.terminate()
        case 'core.hold':
        case 'rpc.cancel': return
        case 'daemon.watch':
          if (params.method === 'tasks.items.list') {
            send({ method: 'daemon.changed', params: { id: params.id, result: [{ key: 'DEV-1', version: 1 }] } })
            send({ method: 'daemon.changed', params: { id: params.id, result: null, error: { code: -32003, message: 'provider stopped' } } })
          } else changed(name)
          break
        case 'daemon.unwatch':
          if (id === undefined) return
          changed('stale')
          break
        case 'daemon.stream': {
          const frame = { jsonrpc: '2.0', method: 'daemon.streamed', params: {
            subscription_id: params.id, generation: 'r', seq: 'large', gap: true, events: [],
            complete: params.params.id === 'complete',
            error: params.params.id === 'error' ? { code: -32003, message: 'stopped' } : undefined,
          } }
          ws.send(JSON.stringify(frame).replace('"large"', '9007199254740993'))
          if (params.params.id === 'timeout') return
          break
        }
        case 'core.thread.watch':
          send({ method: 'core.thread.events', params: {
            id: params.id, run_id: 'r', seq: params.after ? 4 : 1, gap: !!params.after, events: [{}],
          } })
      }
      send({ id, result: true })
    })
  })
  t.after(() => {
    for (const ws of sockets.clients) ws.terminate()
    sockets.close()
    server.close()
    server.closeAllConnections()
  })
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  const origin = 'http://127.0.0.1:' + (server.address() as AddressInfo).port
  return { origin, baseUrl: origin + '/prefix', state }
}
