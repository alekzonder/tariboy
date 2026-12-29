export interface CallOptions {
  transport?: 'http' | 'ws'
  signal?: AbortSignal
}

type Auth = { kind: 'anonymous' | 'session' } | { kind: 'bearer', token: string }
export const anonymous = (): Auth => ({ kind: 'anonymous' })
export const session = (): Auth => ({ kind: 'session' })
export const bearer = (token: string): Auth => ({ kind: 'bearer', token })

export class ProtocolError extends Error { name = 'ProtocolError' }
export class ConnectionError extends Error { name = 'ConnectionError' }
export class CompatibilityError extends Error { name = 'CompatibilityError' }
export class ThreadGapError extends Error { name = 'ThreadGapError' }
export class HttpError extends Error {
  name = 'HttpError'
  status: number
  constructor(status: number) {
    super('HTTP ' + status)
    this.status = status
  }
}
export class RpcError extends Error {
  name = 'RpcError'
  code: number
  data: unknown
  constructor(code: number, message: string, data?: unknown) {
    super(message)
    this.code = code
    this.data = data
  }
}

type ObjectValue = Record<string, unknown>
type Decode<R> = (raw: unknown) => R
type Schema = boolean | {
  $ref?: string
  format?: string
  properties?: Record<string, Schema>
  items?: Schema
  additionalProperties?: Schema
  [key: string]: unknown
}

function object(value: unknown): value is ObjectValue {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function integer64(value: unknown, signed: boolean) {
  if (typeof value !== 'bigint' && !(typeof value === 'number' && Number.isSafeInteger(value))) {
    throw new ProtocolError('Expected an exact integer')
  }
  const n = BigInt(value)
  if (n !== (signed ? BigInt.asIntN(64, n) : BigInt.asUintN(64, n))) {
    throw new ProtocolError('Integer out of range')
  }
  return n
}

// The generated client supplies only the portions of the schema that need numeric conversion.
export function codec<R>(schema: Schema, components: Record<string, Schema>): Decode<R> {
  function convert(value: unknown, shape?: Schema): unknown {
    if (value == null || !shape || shape === true) return value
    if (shape.$ref) {
      const key = shape.$ref.slice('#/components/schemas/'.length)
      if (!Object.hasOwn(components, key)) throw new ProtocolError('Unknown schema reference')
      return convert(value, components[key])
    }
    if (shape.format === 'int64' || shape.format === 'uint64') return integer64(value, shape.format === 'int64')
    if (shape.items && Array.isArray(value)) return value.map(item => convert(item, shape.items))
    if (object(value)) {
      for (const key of Object.keys(value)) {
        const fields = shape.properties
        value[key] = convert(value[key], fields && Object.hasOwn(fields, key) ? fields[key] : shape.additionalProperties)
      }
    }
    return value
  }
  return raw => convert(raw, schema) as R
}

function encode(value: unknown, canonical = false) {
  return JSON.stringify(value, (_, item: unknown) => {
    if (canonical && object(item)) return Object.fromEntries(Object.keys(item).sort().map(key => [key, item[key]]))
    if (typeof item !== 'bigint') return item
    integer64(item, item < 0)
    return (JSON as JSON & { rawJSON(value: string): unknown }).rawJSON(item.toString())
  })
}

function parse(text: string): unknown {
  try {
    return JSON.parse(text, (_, value: unknown, context?: { source?: string }) => {
      if (typeof value === 'number' && Number.isInteger(value) && !Number.isSafeInteger(value)) {
        if (!context?.source) throw new ProtocolError('Lossless JSON required')
        if (/^-?\d+$/.test(context.source)) return BigInt(context.source)
      }
      return value
    })
  } catch {
    throw new ProtocolError('Invalid or lossy JSON')
  }
}

const frameLimit = 1024 * 1024
function checkFrame(text: string) {
  if (new TextEncoder().encode(text).length > frameLimit) throw new ProtocolError('RPC frame exceeds 1 MiB')
}

async function readFrame(response: Response, limit = frameLimit) {
  const reader = response.body?.getReader()
  if (!reader) throw new ProtocolError('Empty RPC reply')
  const decoder = new TextDecoder()
  let text = '', size = 0
  for (;;) {
    const { done, value } = await reader.read()
    if (done) return text + decoder.decode()
    size += value.byteLength
    if (size > limit) {
      await reader.cancel()
      throw new ProtocolError(limit === frameLimit ? 'RPC frame exceeds 1 MiB' : 'Telemetry policy exceeds 4 KiB')
    }
    text += decoder.decode(value, { stream: true })
  }
}

function result(raw: unknown, id: number) {
  if (!object(raw) || raw.jsonrpc !== '2.0' || raw.id !== id || ('result' in raw) === ('error' in raw)) {
    throw new ProtocolError('Invalid RPC reply')
  }
  if ('error' in raw) {
    const err = raw.error
    if (!object(err) || typeof err.code !== 'number' || !Number.isInteger(err.code) || typeof err.message !== 'string') {
      throw new ProtocolError('Invalid RPC error')
    }
    throw new RpcError(err.code, err.message, err.data)
  }
  return raw.result
}

export function compatible(actual: unknown, version: string) {
  const pattern = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/
  const have = typeof actual === 'string' && pattern.exec(actual)
  const need = pattern.exec(version)
  return !!have && !!need && have[1] === need[1] && BigInt(have[2]!) >= BigInt(need[2]!)
}

function dimensions(cols: number, rows: number) {
  if (![cols, rows].every(n => Number.isInteger(n) && n > 0 && n <= 65535)) {
    throw new RangeError('Terminal dimensions must be 1…65535')
  }
  return { cols, rows }
}

// A caller may cancel without cancelling a shared discovery or socket handshake.
async function wait<T>(shared: Promise<T>, signal: AbortSignal) {
  const cancelled = Promise.withResolvers<never>()
  const abort = () => cancelled.reject(signal.reason)
  signal.addEventListener('abort', abort)
  try {
    if (signal.aborted) abort()
    return await Promise.race([shared, cancelled.promise])
  } finally {
    signal.removeEventListener('abort', abort)
  }
}

export type StreamCursor = { generation?: string, after?: bigint }
export type StreamBatch<E> = { subscription_id: string, generation: string, seq: bigint, events: E[], gap: boolean }
export type StreamEnd = { reason: 'complete' | 'error' | 'unsubscribe', error?: Error }
type Stream = {
  head: boolean
  pending: Promise<void>
  finish: (end: StreamEnd) => void
}

type Cursor = { id: string, run_id?: string, after?: bigint }
type TerminalOptions = { id: string, run_id?: string, cols: number, rows: number }
type TelemetryCall = { traceparent?: string, end(error?: unknown): void }
type Telemetry = { begin(method: string): TelemetryCall, close(): void }
export type TelemetryFactory = (
  policy: { tracing: boolean, logs: boolean, log_level: string },
  submit: (batch: unknown[]) => Promise<void>,
) => Promise<Telemetry>
type Options = { baseUrl: string, auth: Auth, telemetry?: TelemetryFactory }

function validParent(value: unknown): value is string {
  return typeof value === 'string' && /^00-(?!0{32}-)[0-9a-f]{32}-(?!0{16}-)[0-9a-f]{16}-[0-9a-f]{2}$/.test(value)
}
type OnError = (error: Error) => void
type Observer = { next: (data: unknown) => void, onError: OnError }
type Snapshot = {
  key: string
  observers: Set<Observer>
  latest?: ObjectValue
  ready?: Promise<() => Promise<void>>
}
type Watch = {
  stream?: Stream
  snapshot?: Snapshot
  id: string
  version: string
  thread: boolean
  params: ObjectValue
  receive: (message: ObjectValue) => void
  onError: OnError
}

export function createConnection(options: Options) {
  return new Connection(options)
}

export type RpcClient = Pick<Connection, 'call' | 'watch' | 'watchThread' | 'stream'>

export class Connection {
  #base: URL
  #mode: Auth['kind']
  #token = ''
  #lifetime = new AbortController()
  #catalog?: Promise<ObjectValue>
  #socket?: WebSocket
  #opening?: Promise<WebSocket>
  #terminals = new Set<WebSocket>()
  #watches = new Map<string, Watch>()
  #pending = new Map<number, PromiseWithResolvers<unknown>>()
  #active = 0
  #capacity?: PromiseWithResolvers<void>
  #stopping = new Set<string>()
  #next = 0
  #disconnected = false
  #factory?: TelemetryFactory
  #collection?: AbortController
  #telemetry?: Telemetry
  #tracing = false

  constructor({ baseUrl, auth, telemetry }: Options) {
    this.#factory = telemetry
    const base = new URL(baseUrl, globalThis.location?.href)
    if (!/^https?:$/.test(base.protocol) || base.username || base.password || base.search || base.hash) {
      throw new TypeError('Expected HTTP(S) base URL without credentials, query or fragment')
    }
    const loopback = base.hostname === 'localhost' || base.hostname === '[::1]' || /^127(\.\d+){3}$/.test(base.hostname)
    if (base.protocol === 'http:' && !loopback) throw new TypeError('Remote endpoints require HTTPS')
    if (!base.pathname.endsWith('/')) base.pathname += '/'
    this.#base = base
    this.#mode = auth.kind
    if (auth.kind === 'bearer') this.#token = auth.token
  }

  #signal(signal?: AbortSignal, timeout = 30_000) {
    const signals = [this.#lifetime.signal, AbortSignal.timeout(timeout)]
    if (signal) signals.push(signal)
    return AbortSignal.any(signals)
  }

  #reset(close = false, denied?: HttpError, keepCredentials = false) {
    const watches = [...this.#watches.values()]
    if (!keepCredentials) this.#token = ''
    this.#lifetime.abort(denied)
    this.#watches.clear()
    this.#disconnect(new ConnectionError('Connection closed'))
    this.#disconnected = false
    for (const socket of this.#terminals) socket.close()
    this.#terminals.clear()
    if (!close) this.#lifetime = new AbortController()
    for (const watch of watches) {
      if (watch.stream) watch.stream.finish(denied ? { reason: 'error', error: denied } : { reason: 'unsubscribe' })
      else if (denied) watch.onError(denied)
    }
  }

  close() {
    this.#reset(true)
  }

  async login(credentials: { user: string, password: string }) {
    await this.http('login', credentials)
  }

  async logout() {
    if (this.#mode === 'session' && this.#token) await this.http('auth', { action: 'logout' })
    else this.close()
  }

  async #fetch(path: string, body: string | FormData | undefined, signal: AbortSignal, token = this.#token, metadata?: string) {
    signal.throwIfAborted()
    const headers: Record<string, string> = {}
    if (typeof body === 'string') headers['Content-Type'] = 'application/json'
    if (path !== 'login' && this.#mode !== 'anonymous') {
      if (!token || !/^[!-~]+$/.test(token)) throw new ConnectionError('A valid credential is required')
      headers.Authorization = 'Bearer ' + token
    }
    if (metadata && path === 'rpc') headers.traceparent = metadata
    if (metadata && path === 'telemetry') headers['X-Tariboy-Instance'] = metadata
    if (path === 'rpc' && typeof body === 'string') checkFrame(body)
    let response: Response
    try {
      response = await fetch(new URL(path, this.#base), {
        method: body === undefined ? 'GET' : 'POST',
        headers, body, signal, credentials: 'include', redirect: 'error', cache: 'no-store',
      })
    } catch {
      signal.throwIfAborted()
      throw new ConnectionError('HTTP request failed. Check CORS and client certificates or configure a trusted proxy.')
    }
    signal.throwIfAborted()
    if (!response.ok) {
      const error = new HttpError(response.status)
      if (path !== 'telemetry' && (response.status === 401 || response.status === 403)) this.#reset(false, error)
      throw error
    }
    if (path === 'telemetry') {
      if (body === undefined) return parse(await readFrame(response, 4096))
      await response.body?.cancel()
      return
    }
    const text = await (path === 'rpc' ? readFrame(response) : response.text()).catch(error => {
      signal.throwIfAborted()
      if (error instanceof ProtocolError) throw error
      throw new ConnectionError('Incomplete HTTP reply. Write outcome unknown.')
    })
    signal.throwIfAborted()
    return parse(text)
  }

  async uploadThreadAttachments<R>(metadata: unknown, files: File[], signal?: AbortSignal): Promise<R> {
    const body = new FormData()
    body.append('metadata', encode(metadata))
    for (const file of files) body.append('file', file)
    return await this.#fetch('thread-attachments', body, this.#signal(signal, 300_000)) as R
  }

  async http<R>(path: string, body: unknown, decode?: Decode<R>): Promise<R> {
    path = path.replace(/^\//, '')
    if (!path.split('/').every(part => /^[\w.-]+$/.test(part) && part !== '.' && part !== '..')) {
      throw new TypeError('Expected relative API path')
    }
    this.#lifetime.signal.throwIfAborted()
    const token = this.#token
    const action = path === 'auth' && object(body) && body.action
    if (path === 'login') {
      if (this.#mode !== 'session') throw new ConnectionError('Login requires session authentication')
      this.#reset()
    }
    if (action === 'logout') this.#reset()
    const signal = this.#signal()
    const value = await this.#fetch(path, encode(body), signal, token)
    signal.throwIfAborted()
    if (path === 'login') {
      if (!object(value) || typeof value.token !== 'string' || !/^[!-~]+$/.test(value.token)) throw new ProtocolError('Invalid session')
      this.#token = value.token
    }
    if (action === 'password.change' && this.#mode === 'session') this.#reset()
    return decode ? decode(value) : value as R
  }

  async refresh() {
    this.#catalog = undefined
    return this.#discover()
  }

  #retireTelemetry() {
    this.#collection?.abort()
    this.#collection = undefined
    this.#tracing = false
    const hooks = this.#telemetry
    this.#telemetry = undefined
    try { hooks?.close() } catch { /* Diagnostics cannot interrupt logout. */ }
  }

  async #observe(factory: TelemetryFactory, signal: AbortSignal) {
    const raw = await this.#fetch('telemetry', undefined, this.#signal(signal, 3000))
    if (signal.aborted || !object(raw)) return
    const { instance, tracing, logs, log_level } = raw
    if (typeof instance !== 'string' || !/^[\w.-]{1,2048}$/.test(instance) ||
        typeof tracing !== 'boolean' || typeof logs !== 'boolean' || !(tracing || logs) ||
        typeof log_level !== 'string' || (logs && !['DEBUG', 'INFO', 'WARN', 'ERROR'].includes(log_level))) return
    const hooks = await factory({ tracing, logs, log_level }, async batch => {
      if (signal.aborted || !batch.length || batch.length > 64) return
      try {
        const body = encode(batch)
        if (new TextEncoder().encode(body).length > 65536) return
        await this.#fetch('telemetry', body, this.#signal(signal, 3000), this.#token, instance)
      } catch (error) {
        if (!signal.aborted && error instanceof HttpError && [401, 403, 404, 409].includes(error.status)) this.#retireTelemetry()
      }
    })
    if (signal.aborted) return hooks.close()
    this.#tracing = tracing
    this.#telemetry = hooks
  }

  #discover() {
    if (!this.#catalog) {
      if (this.#factory && !this.#collection) {
        this.#collection = new AbortController()
        void this.#observe(this.#factory, this.#collection.signal).catch(() => {})
      }
      const request = this.http<ObjectValue>('openrpc.json', undefined)
      this.#catalog = request
      request.catch(() => { if (this.#catalog === request) this.#catalog = undefined })
    }
    return this.#catalog
  }

  #check(catalog: ObjectValue, method: string, version: string, transport: string, watch = false) {
    const owner = method.split('.')[0]!
    const apis = catalog?.['x-tariboy-apis']
    const methods = catalog?.methods
    if (!object(apis) || !Array.isArray(methods)) throw new ProtocolError('Invalid OpenRPC catalog')
    const entry = methods.find(m => m?.name === method)
    const transports = entry?.['x-tariboy-transports']
    if (!compatible(apis[owner === 'daemon' ? 'core' : owner], version) ||
        !Array.isArray(transports) || !transports.includes(transport) || entry['x-tariboy-direction'] ||
        (watch && entry['x-tariboy-watch']?.subscribe !== 'daemon.watch')) {
      this.#catalog = undefined
      throw new CompatibilityError('Unavailable method, transport or API version for ' + method)
    }
  }

  async call<R>(method: string, params: unknown, version: string, options: CallOptions = {}, decode?: Decode<R>): Promise<R> {
    const signal = this.#signal(options.signal)
    signal.throwIfAborted()
    if (!object(params)) throw new TypeError('Named parameters required')
    if (this.#active >= 32) throw new RangeError('Too many pending calls')
    this.#active++
    const observer = this.#telemetry
    let operation: TelemetryCall | undefined, failure: Error | undefined
    try { operation = observer?.begin(method) } catch { /* Continue without diagnostics. */ }
    try {
      const id = ++this.#next
      const body = encode({ jsonrpc: '2.0', id, method, params, 'x-tariboy-api': version })
      if (options.transport === 'ws') checkFrame(body)
      const catalog = await wait(this.#discover(), signal)
      signal.throwIfAborted()
      const transport = options.transport ?? 'http'
      const required = method === 'daemon.watch' ? '1.0.0' : method === 'daemon.stream' ? '1.5.0' : version
      this.#check(catalog, method, required, transport)
      if (method === 'daemon.watch' && typeof params.method === 'string') {
        this.#check(catalog, params.method, version, transport, true)
      }
      let parent: string | undefined, frame = body
      try {
        const candidate = observer === this.#telemetry && operation?.traceparent
        if (this.#tracing && validParent(candidate)) {
          parent = candidate
          if (transport === 'ws') {
            // Preserve the already encoded params, including lossless integers.
            const traced = body.slice(0, -1) + ',"x-tariboy-traceparent":"' + parent + '"}'
            if (new TextEncoder().encode(traced).length <= frameLimit) frame = traced
          }
        }
      } catch { /* A broken observer must not prevent dispatch. */ }
      const raw = transport === 'ws'
        ? await this.#send(id, frame, signal,
            ['daemon.stream', 'daemon.watch', 'core.thread.watch'].includes(method) ? params.id : undefined)
        : await this.#fetch('rpc', body, signal, this.#token, parent)
      signal.throwIfAborted()
      const value = result(raw, id)
      return decode ? decode(value) : value as R
    } catch (error) {
      if (operation) {
        failure = new Error()
        if (signal.aborted) failure.name = signal.reason?.name === 'TimeoutError' ? 'TimeoutError' : 'AbortError'
      }
      if (error instanceof RpcError && [-32005, -32003, -32601].includes(error.code)) this.#catalog = undefined
      throw error
    } finally {
      try { operation?.end(failure) } catch { /* Preserve the original RPC outcome. */ }
      this.#active--
      this.#capacity?.resolve()
      this.#capacity = undefined
    }
  }

  async #open(terminal?: TerminalOptions) {
    const signal = this.#signal()
    const target = terminal ? 'terminal' : 'rpc'
    const url = new URL(target, this.#base)
    url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
    if (terminal) {
      const { id, cols, rows } = terminal
      url.search = new URLSearchParams({ id, cols: String(cols), rows: String(rows) }).toString()
      if (terminal.run_id !== undefined) url.searchParams.set('run_id', terminal.run_id)
    }
    const protocols: string[] = []
    if (this.#mode !== 'anonymous') {
      const ticket = await this.#fetch('ws-ticket', encode({ target, id: terminal?.id, run_id: terminal?.run_id }), signal)
      if (!object(ticket) || typeof ticket.ticket !== 'string' || !/^[\w-]+$/.test(ticket.ticket)) {
        throw new ProtocolError('Invalid WebSocket ticket')
      }
      protocols.push('tariboy.v1', 'ticket.' + ticket.ticket)
    }
    signal.throwIfAborted()
    const socket = new WebSocket(url, protocols)
    const ready = Promise.withResolvers<void>()
    socket.onopen = () => ready.resolve()
    socket.onerror = socket.onclose = () => ready.reject(new ConnectionError('WebSocket handshake failed'))
    try {
      await wait(ready.promise, signal)
      signal.throwIfAborted()
      if (protocols.length && socket.protocol !== protocols[0]) throw new ProtocolError('Unexpected WebSocket protocol')
      return socket
    } catch (error) {
      socket.close()
      throw error
    }
  }

  #disconnect(error: Error) {
    this.#retireTelemetry()
    const socket = this.#socket
    this.#socket = undefined
    this.#opening = undefined
    this.#catalog = undefined
    this.#disconnected = true
    socket?.close()
    for (const pending of this.#pending.values()) pending.reject(error)
    this.#pending.clear()
    for (const watch of this.#watches.values()) {
      if (watch.snapshot) delete watch.snapshot.latest
      watch.onError(error)
    }
  }

  #rpcSocket() {
    if (this.#disconnected) throw new ConnectionError('Reconnect before making WebSocket calls')
    if (!this.#opening) {
      const opening = this.#open().then(socket => {
        if (this.#opening !== opening) {
          socket.close()
          throw new ConnectionError('Connection replaced')
        }
        this.#socket = socket
        socket.onclose = () => {
          if (this.#socket === socket) this.#disconnect(new ConnectionError('WebSocket disconnected. Write outcome unknown.'))
        }
        socket.onmessage = event => {
          if (this.#socket !== socket) return
          try {
            if (typeof event.data !== 'string') throw new ProtocolError('Expected JSON text')
            checkFrame(event.data)
            this.#message(parse(event.data))
          } catch (error) {
            this.#disconnect(error instanceof Error ? error : new ProtocolError('Invalid notification'))
          }
        }
        return socket
      })
      this.#opening = opening
      opening.catch(() => { if (this.#opening === opening) this.#opening = undefined })
    }
    return this.#opening
  }

  #message(message: unknown) {
    if (!object(message) || message.jsonrpc !== '2.0') throw new ProtocolError('Invalid RPC message')
    if (typeof message.id === 'number') {
      this.#pending.get(message.id)?.resolve(message)
      return
    }
    const p = message.params
    if (message.method === 'daemon.streamed') {
      if (!object(p) || typeof p.subscription_id !== 'string') throw new ProtocolError('Missing stream ID')
      const watch = this.#watches.get(p.subscription_id)
      if (watch?.stream) watch.receive(p)
      return
    }
    if (!object(p) || typeof p.id !== 'string') throw new ProtocolError('Invalid notification')
    const watch = this.#watches.get(p.id)
    if (!watch || watch.stream || message.method !== (watch.thread ? 'core.thread.events' : 'daemon.changed')) return
    if (watch.snapshot && ('error' in p || !('result' in p))) {
      this.#watches.delete(p.id)
      const error = p.error
      watch.onError(object(error) && typeof error.code === 'number' && typeof error.message === 'string'
        ? new RpcError(error.code, error.message, error.data)
        : new ProtocolError('Invalid watch notification'))
      return
    }
    watch.receive(p)
  }

  async #send(id: number, body: string, signal: AbortSignal, subscription: unknown) {
    const socket = await wait(this.#rpcSocket(), signal)
    signal.throwIfAborted()
    if (this.#socket !== socket || socket.readyState !== WebSocket.OPEN) throw new ConnectionError('Socket closed')
    const reply = Promise.withResolvers<unknown>()
    this.#pending.set(id, reply)
    try {
      socket.send(body)
      return await wait(reply.promise, signal)
    } finally {
      this.#pending.delete(id)
      if (signal.aborted && socket.readyState === WebSocket.OPEN) {
        socket.send(encode({ jsonrpc: '2.0', method: 'rpc.cancel', params: { id } }))
        // A subscription accepted before the ACK belongs to this socket, even after rpc.cancel.
        if (typeof subscription === 'string') {
          socket.send(encode({ jsonrpc: '2.0', method: 'daemon.unwatch', params: { id: subscription } }))
        }
      }
    }
  }

  // A changed identity retires the previous subscriptions, pending requests
  // and terminals while retaining the credential used to verify this session.
  async reconnect({ restore = true } = {}) {
    this.#lifetime.signal.throwIfAborted()
    this.#retireTelemetry()
    if (!restore) this.#reset(false, undefined, true)
    else if (!this.#disconnected && this.#opening) this.#disconnect(new ConnectionError('Reconnecting'))
    const watches = [...this.#watches.values()]
    this.#disconnected = false
    await this.refresh()
    await this.#rpcSocket()
    await Promise.all(watches.map(watch => {
      if (this.#watches.get(watch.id) === watch) return this.#activate(watch).catch(error => {
        if (watch.stream) watch.stream.finish({ reason: 'error', error })
        else watch.onError(error)
      })
    }))
  }

  async #activate(watch: Watch) {
    try {
      if (watch.stream) {
        const name = watch.params.method as string
        await watch.stream.pending
        const catalog = await this.#discover()
        this.#check(catalog, name, watch.version, 'ws')
        const mode = (catalog.methods as ObjectValue[]).find(m => m.name === name)?.['x-tariboy-stream']
        if (!object(mode) || !['live', 'buffered', 'persistent'].includes(String(mode.mode))) {
          throw new CompatibilityError('Stream unavailable')
        }
        watch.stream.head = mode.mode === 'live'
        if (watch.stream.head) {
          delete watch.params.after
          delete watch.params.generation
        }
        if (this.#watches.get(watch.id) !== watch) return
      }
      const method = watch.stream ? 'daemon.stream' : watch.thread ? 'core.thread.watch' : 'daemon.watch'
      const ok = await this.call(method, watch.params, watch.version, { transport: 'ws' })
      if (ok !== true) throw new ProtocolError('Watch refused')
    } catch (error) {
      if (this.#watches.get(watch.id) === watch) this.#watches.delete(watch.id)
      throw error
    }
  }

  async #subscribe(watch: Watch) {
    const id = watch.id
    if (!id || this.#watches.has(id) || this.#stopping.has(id) || this.#watches.size + this.#stopping.size >= 16) {
      throw new RangeError('Invalid, duplicate or excess watch')
    }
    this.#watches.set(id, watch)
    await this.#activate(watch)
    return () => this.#unsubscribe(watch)
  }

  async #unsubscribe(watch: Watch) {
    const { id } = watch
    if (this.#watches.get(id) !== watch) return
    this.#watches.delete(id)
    watch.stream?.finish({ reason: 'unsubscribe' })
    const socket = this.#socket
    if (!socket) return
    this.#stopping.add(id)
    try {
      // Only teardown waits for capacity. A replacement socket has no such subscription.
      while (this.#active >= 32 && this.#socket === socket) {
        this.#capacity ??= Promise.withResolvers<void>()
        await this.#capacity.promise
      }
      if (this.#socket === socket) await this.call('daemon.unwatch', { id }, '1.0.0', { transport: 'ws' })
    } finally {
      this.#stopping.delete(id)
    }
  }

  async stream<E>(method: string, params: unknown, cursor: StreamCursor, onBatch: (batch: StreamBatch<E>) => void,
                  onEnd: (end: StreamEnd) => void, version = '1.0.0', decode?: Decode<E>, disconnected?: OnError) {
    if (!object(params)) throw new TypeError('Named parameters required')
    const id = 'stream-' + ++this.#next
    const request = { id, method, params: structuredClone(params), generation: cursor.generation,
      after: cursor.after === undefined ? undefined : integer64(cursor.after, false) }
    let ended = false, queued = 0
    const stream: Stream = {
      head: false, pending: Promise.resolve(),
      finish(end) {
        if (ended) return
        ended = true
        onEnd(end)
      },
    }
    const fail = (error: Error) => {
      if (ended) return
      stream.finish({ reason: 'error', error })
      void this.#unsubscribe(watch).catch(() => {})
    }
    const apply = async (value: ObjectValue) => {
      if (ended) return
      const { generation, gap, events, error, complete } = value
      if (object(error) && typeof error.code === 'number' && typeof error.message === 'string') {
        this.#watches.delete(id)
        stream.finish({ reason: 'error', error: new RpcError(error.code, error.message, error.data) })
        return
      }
      const seq = integer64(value.seq, false)
      if (error !== undefined || typeof generation !== 'string' || typeof gap !== 'boolean' ||
          !(events === null || Array.isArray(events)) || (complete !== undefined && typeof complete !== 'boolean')) {
        throw new ProtocolError('Invalid stream batch')
      }
      const items = (events ?? []).map(item => decode ? decode(item) : item as E)
      const skipped = !stream.head && ((!!request.generation && request.generation !== generation) ||
        seq !== (request.after ?? BigInt(0)) + BigInt(items.length))
      await onBatch({ subscription_id: id, generation, seq, events: items, gap: gap || skipped })
      request.generation = generation
      request.after = seq
      stream.head = false
      if (complete) {
        this.#watches.delete(id)
        stream.finish({ reason: 'complete' })
      }
    }
    const watch: Watch = {
      id, stream, version, thread: false, params: request, onError: disconnected ?? (() => {}),
      receive(message) {
        if (++queued > 8) return fail(new ProtocolError('Stream consumer too slow'))
        stream.pending = stream.pending.then(() => apply(message)).catch(fail).finally(() => { queued-- })
      },
    }
    return this.#subscribe(watch)
  }

  async watch<R>(method: string, params: unknown, onData: (data: R) => void, onError: OnError,
                 version = '1.0.0', decode?: Decode<R>) {
    if (!object(params)) throw new TypeError('Named parameters required')
    const key = encode([method, version, params], true)
    const snapshot: Snapshot = [...this.#watches.values()].find(w => w.snapshot?.key === key)?.snapshot
      ?? { key, observers: new Set() }
    const observer: Observer = {
      onError,
      next(value) {
        try {
          const raw = structuredClone(value)
          onData(decode ? decode(raw) : raw as R)
        } catch (error) {
          onError(error instanceof Error ? error : new ProtocolError('Invalid snapshot'))
        }
      },
    }
    snapshot.observers.add(observer)
    if (snapshot.latest) observer.next(snapshot.latest.result)
    if (!snapshot.ready) {
      const id = 'watch-' + ++this.#next
      snapshot.ready = this.#subscribe({
        id, version, snapshot, thread: false, params: { id, method, params: structuredClone(params) },
        onError(error) {
          for (const o of snapshot.observers) o.onError(error)
        },
        receive(message) {
          snapshot.latest = message
          for (const o of [...snapshot.observers]) o.next(message.result)
        },
      })
    }
    const stop = await snapshot.ready
    return async () => {
      if (snapshot.observers.delete(observer) && !snapshot.observers.size) await stop()
    }
  }

  watchThread<R>(params: Cursor, onData: (data: R) => void, onError: OnError,
                 version = '1.0.0', decode?: Decode<R>) {
    if (compatible(version, '1.5.0')) {
      const { id, run_id: generation, after } = params
      return this.stream('core.thread.watch', { id }, { generation, after }, batch => {
        if (batch.gap) onError(new ThreadGapError('Refresh thread state and available history'))
        const message = { id, run_id: batch.generation, seq: batch.seq, events: batch.events, gap: batch.gap }
        return onData(decode ? decode(message) : message as R)
      }, end => { if (end.error) onError(end.error) }, version, undefined, onError)
    }
    const cursor = { ...params }
    return this.#subscribe({
      id: cursor.id, version, thread: true, params: cursor, onError,
      receive(message) {
        const { run_id, gap, events } = message
        const seq = integer64(message.seq, false)
        if (typeof run_id !== 'string' || typeof gap !== 'boolean' || !(events === null || Array.isArray(events))) {
          throw new ProtocolError('Invalid thread batch')
        }
        if (gap || (cursor.run_id && cursor.run_id !== run_id) ||
            seq !== (cursor.after ?? BigInt(0)) + BigInt(events?.length ?? 0)) {
          onError(new ThreadGapError('Refresh thread state and available history'))
        }
        message.seq = seq
        onData(decode ? decode(message) : message as R)
        cursor.run_id = run_id
        cursor.after = seq
      },
    })
  }

  async terminal(options: TerminalOptions, onData: (data: Uint8Array) => void, onError: OnError) {
    dimensions(options.cols, options.rows)
    if (!options.id) throw new TypeError('Terminal ID required')
    const socket = await this.#open(options)
    this.#terminals.add(socket)
    socket.binaryType = 'arraybuffer'
    const close = () => {
      this.#terminals.delete(socket)
      socket.close()
    }
    socket.onclose = () => {
      if (this.#terminals.delete(socket)) onError(new ConnectionError('Terminal disconnected'))
    }
    socket.onmessage = event => {
      if (!this.#terminals.has(socket)) return
      if (event.data instanceof ArrayBuffer) onData(new Uint8Array(event.data))
      else {
        close()
        onError(new ProtocolError('Expected binary terminal frame'))
      }
    }
    const send = (frame: string | Uint8Array) => {
      if (socket.readyState !== WebSocket.OPEN) throw new ConnectionError('Terminal disconnected')
      socket.send(frame)
    }
    return {
      write(data: Uint8Array) {
        if (data.byteLength > 65536) throw new RangeError('Terminal input exceeds 64 KiB')
        send(data)
      },
      resize(cols: number, rows: number) { send(encode(dimensions(cols, rows))) },
      close,
    }
  }
}
