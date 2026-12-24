import assert from 'node:assert/strict'
import { spawn, spawnSync } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { globSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { resolve } from 'node:path'
import type { AddressInfo } from 'node:net'
import type { TestContext } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import { getCACertificates, setDefaultCACertificates } from 'node:tls'

type Cleanup = Pick<TestContext, 'after'>

export async function listen(server: ReturnType<typeof createServer>) {
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  const { port } = server.address() as AddressInfo
  assert.notEqual(port, 9990)
  return '127.0.0.1:' + port
}

async function start(t: Cleanup, options: { secure: true, origin?: string } | { secure: false, origin: string, token?: string }) {
  const bin = process.env.TARIBOY_BROWSER_BIN
  assert.ok(bin, 'Use bash scripts/browser-client-test.sh')
  const home = mkdtempSync('/tmp/tb-sdk-')
  const runtime = home + '/run'
  const env: NodeJS.ProcessEnv = {
    PATH: process.env.PATH, HOME: home, TARIBOY_BASE_DIR: home + '/data', TARIBOY_RUNTIME_DIR: runtime, TARIBOY_SHELL_ENV: '1',
  }
  const reservation = createServer()
  const admin = createServer()
  let child: ReturnType<typeof spawn> | undefined
  t.after(async () => {
    if (reservation.listening) reservation.close()
    if (admin.listening) admin.close()
    if (child?.pid && child.exitCode === null && child.signalCode === null && child.kill()) await once(child, 'exit')
    rmSync(home, { recursive: true })
  })
  const address = await listen(reservation)
  function cli(args: string[], input?: string) {
    const result = spawnSync(bin + '/tariboy', args, { env, input, encoding: 'utf8', timeout: 10000 })
    assert.equal(result.status, 0, 'Test CLI command failed')
    return result.stdout
  }
  if (options.secure) {
    env.TARIBOY_CONFIG = home + '/server.yaml'
    writeFileSync(env.TARIBOY_CONFIG, JSON.stringify({
      mode: 'secure', listen: address, admin_listen: await listen(admin),
      auth: { server_names: '127.0.0.1' }, allowed_origins: options.origin,
    }), { mode: 0o600 })
    cli(['auth', 'init', '--save-root-token'])
    await new Promise<void>(resolve => admin.close(() => resolve()))
  } else {
    env.TARIBOY_LISTEN = address
    env.TARIBOY_ALLOWED_ORIGINS = options.origin
    if (options.token) {
      env.TARIBOY_TOKEN_FILE = home + '/token'
      writeFileSync(env.TARIBOY_TOKEN_FILE, options.token, { mode: 0o600 })
    } else {
      env.TARIBOY_ACCESS_MODE = 'local'
      env.PATH = home + ':/usr/bin:/bin'
      symlinkSync(resolve('core/internal/testdata/opencode'), home + '/opencode')
    }
  }
  await new Promise<void>(resolve => reservation.close(() => resolve()))
  child = spawn(bin + '/tariboyd', [], { stdio: 'ignore', env })
  await once(child, 'spawn')
  for (let i = 0; i < 250; i++) {
    assert.equal(child.exitCode, null, 'test daemon exited during startup')
    const [file] = globSync(runtime + '/*/daemon.json')
    if (file) {
      assert.equal(JSON.parse(readFileSync(file, 'utf8')).pid, child.pid)
      return { baseUrl: (options.secure ? 'https://' : 'http://') + address, pid: child.pid, home, cli }
    }
    await delay(20)
  }
  throw new Error('test daemon did not publish its identity')
}

export function daemon(t: Cleanup, origin: string, token?: string) {
  return start(t, { secure: false, origin, token })
}

export async function secureDaemon(t: Cleanup, origin?: string) {
  const { baseUrl, home, cli } = await start(t, { secure: true, origin })
  const credentials = { user: 'alice', password: randomUUID() }
  const out = home + '/client'
  const root = ['--context', 'root']
  cli([...root, 'user', 'create', credentials.user], credentials.password + '\n')
  cli([...root, 'cert', 'issue', credentials.user, '--name', 'browser', '--out', out])
  // Playwright's client certificate proxy verifies the server through Node TLS.
  const previous = getCACertificates()
  setDefaultCACertificates([...previous, readFileSync(out + '/ca.pem', 'utf8')])
  t.after(() => setDefaultCACertificates(previous))
  return {
    baseUrl, credentials,
    clientCertificate: { origin: baseUrl, certPath: out + '/client.pem', keyPath: out + '/client.key' },
    revokeSession() {
      const sessions = JSON.parse(cli([...root, '--json', 'session', 'list', '--user', credentials.user]))
      const active = sessions.filter((s: { revoked?: string }) => !s.revoked)
      assert.equal(active.length, 1, 'Expected one active browser session')
      cli([...root, 'session', 'revoke', active[0].id])
    },
  }
}
