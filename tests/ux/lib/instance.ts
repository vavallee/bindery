// Boots one real Bindery for one test: the Linux binary with the web build
// embedded, on a random port, with a temporary database and library, and the
// mock indexer and download client for the with-clients scenario.
//
// The binaries come from `make ux-test`, which builds them into .out/bin.
import { spawn, execFileSync, type ChildProcess } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import fs from 'node:fs'
import net from 'node:net'
import os from 'node:os'
import path from 'node:path'
import { startTorznab, type Torznab } from '../mocks/torznab.ts'
import { startQBittorrent, type QBittorrent } from '../mocks/qbittorrent.ts'

export type Scenario = 'empty' | 'populated' | 'with-clients'

export interface Credentials {
  username: string
  password: string
}

/** What tests/ux/seed writes: the ids a spec navigates by. */
export interface Manifest {
  scenario: Scenario
  now: string
  admin: Credentials
  requester: Credentials
  authors: Record<string, number>
  books: Record<string, number>
  series: Record<string, number>
  files: Record<string, string[]>
}

export interface Instance {
  scenario: Scenario
  baseURL: string
  /** The page origin, for matching requests. */
  origin: string
  dir: string
  /** The clock the seed used. Dates in the library are offsets from it. */
  now: Date
  /** Absent in the empty scenario, which has no seed. */
  manifest?: Manifest
  admin: Credentials
  requester: Credentials
  torznab?: Torznab
  qbittorrent?: QBittorrent
  /** The bindery process output so far, for a failure message. */
  log(): string
  stop(): Promise<void>
}

const binDir = process.env.UX_BIN_DIR ?? path.resolve(import.meta.dirname, '../.out/bin')

function freePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const probe = net.createServer().once('error', reject).listen(0, '127.0.0.1', () => {
      const { port } = probe.address() as net.AddressInfo
      probe.close(() => resolve(port))
    })
  })
}

async function waitForHealth(base: string, server: ChildProcess): Promise<void> {
  const deadline = Date.now() + 30_000
  while (Date.now() < deadline) {
    if (server.exitCode !== null) throw new Error(`bindery exited with ${server.exitCode}`)
    const ok = await fetch(`${base}/api/v1/health`, { signal: AbortSignal.timeout(1_000) }).then(r => r.ok, () => false)
    if (ok) return
    await new Promise(r => setTimeout(r, 50))
  }
  throw new Error('bindery did not become healthy in 30 seconds')
}

// The environment the binary gets: nothing of the developer's BINDERY_*, a
// proxy that refuses every non-local connection so a stray outbound call fails
// at once instead of reaching the network, and telemetry off.
function binaryEnv(port: number, dir: string): NodeJS.ProcessEnv {
  const env: NodeJS.ProcessEnv = {}
  for (const [k, v] of Object.entries(process.env)) if (!k.startsWith('BINDERY_')) env[k] = v
  return {
    ...env,
    BINDERY_PORT: String(port),
    BINDERY_DB_PATH: path.join(dir, 'bindery.db'),
    BINDERY_DATA_DIR: path.join(dir, 'data'),
    BINDERY_LIBRARY_DIR: path.join(dir, 'library'),
    BINDERY_DOWNLOAD_DIR: path.join(dir, 'downloads'),
    BINDERY_LOG_LEVEL: 'warn',
    BINDERY_TELEMETRY_DISABLED: 'true',
    BINDERY_OUTBOUND_PROXY: 'http://127.0.0.1:9',
    BINDERY_OUTBOUND_PROXY_BYPASS_LOCAL: 'true',
  }
}

export interface StartOptions {
  /** Chooses the port to try. For a test that forces a collision; the default finds a free one. */
  pickPort?: () => Promise<number>
}

export async function startInstance(scenario: Scenario, opts: StartOptions = {}): Promise<Instance> {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'bindery-ux-'))
  const downloads = path.join(dir, 'downloads')
  fs.mkdirSync(downloads, { recursive: true })
  const admin = { username: 'admin', password: `admin-${randomBytes(6).toString('hex')}` }
  const requester = { username: 'requester', password: `req-${randomBytes(6).toString('hex')}` }
  const now = new Date(Math.floor(Date.now() / 1000) * 1000)

  let torznab: Torznab | undefined
  let qbittorrent: QBittorrent | undefined
  let manifest: Manifest | undefined
  try {
    if (scenario === 'with-clients') {
      torznab = await startTorznab()
      qbittorrent = await startQBittorrent(downloads)
    }
    if (scenario !== 'empty') {
      const manifestPath = path.join(dir, 'manifest.json')
      execFileSync(path.join(binDir, 'seed'), [
        '-scenario', scenario,
        '-db', path.join(dir, 'bindery.db'),
        '-library', path.join(dir, 'library'),
        '-manifest', manifestPath,
        '-now', now.toISOString(),
        '-admin-user', admin.username, '-admin-pass', admin.password,
        '-requester-pass', requester.password,
        ...(torznab && qbittorrent ? ['-indexer-url', torznab.url, '-qbit-port', String(qbittorrent.port)] : []),
      ], { stdio: 'pipe', encoding: 'utf8' })
      manifest = JSON.parse(fs.readFileSync(manifestPath, 'utf8')) as Manifest
    }

    // freePort closes its probe before the binary binds, so another worker can
    // take the port in between. A bind failure is retried on a new port.
    let port = 0
    let base = ''
    let output = ''
    let server!: ChildProcess
    for (let attempt = 1; ; attempt++) {
      port = await (opts.pickPort ?? freePort)()
      base = `http://127.0.0.1:${port}`
      output = ''
      server = spawn(path.join(binDir, 'bindery'), [], { env: binaryEnv(port, dir), stdio: ['ignore', 'pipe', 'pipe'] })
      server.stdout?.on('data', d => { output += d })
      server.stderr?.on('data', d => { output += d })
      try {
        await waitForHealth(base, server)
        // A healthy answer can come from another worker's bindery that holds
        // the port, with our child failing to bind a moment later. Let a failed
        // bind exit before trusting the answer.
        await new Promise(r => setTimeout(r, 300))
        if (server.exitCode !== null) throw new Error(`bindery exited with ${server.exitCode} during startup`)
        break
      } catch (err) {
        server.kill()
        // The exit can be seen before the last stderr chunk is read.
        if (server.exitCode !== null) await new Promise(r => setTimeout(r, 200))
        const inUse = /address already in use/i.test(output)
        if (!inUse || attempt >= 3) throw new Error(`${(err as Error).message}\n${output}`)
      }
    }

    return {
      scenario, baseURL: base, origin: base, dir, now, manifest, admin, requester, torznab, qbittorrent,
      log: () => output,
      async stop() {
        server.kill('SIGTERM')
        await new Promise<void>(resolve => {
          const timer = setTimeout(() => { server.kill('SIGKILL'); resolve() }, 5000)
          server.once('exit', () => { clearTimeout(timer); resolve() })
        })
        await torznab?.close()
        await qbittorrent?.close()
        fs.rmSync(dir, { recursive: true, force: true })
      },
    }
  } catch (err) {
    await torznab?.close()
    await qbittorrent?.close()
    fs.rmSync(dir, { recursive: true, force: true })
    throw err
  }
}
