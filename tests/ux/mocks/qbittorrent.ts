// A qBittorrent WebUI API v2 that keeps its torrents in memory, for the
// with-clients scenario. It speaks the endpoints Bindery calls: login, version,
// torrents/add, info, files, delete, categories, defaultSavePath and the
// settings writes (which it accepts and ignores).
//
// A torrent added through it sits at 40 percent, downloading, until a spec
// calls complete(hash), which writes an 8 KiB file under the save path and moves
// the torrent to the seeding state so Bindery can import it.
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'
import type { AddressInfo } from 'node:net'

export interface Torrent {
  hash: string
  name: string
  size: number
  progress: number
  state: string
  category: string
  save_path: string
  content_path: string
  added_on: number
  tags: string
}

export interface QBittorrent {
  port: number
  torrents: Map<string, Torrent>
  /** Finish a torrent: write its file and report it as seeding. */
  complete(hash: string): void
  close(): Promise<void>
}

const COOKIE = 'SID=ux-session'

function body(req: http.IncomingMessage): Promise<string> {
  return new Promise(resolve => {
    const chunks: Buffer[] = []
    req.on('data', c => chunks.push(c))
    req.on('end', () => resolve(Buffer.concat(chunks).toString('utf8')))
  })
}

export async function startQBittorrent(downloadDir: string): Promise<QBittorrent> {
  const torrents = new Map<string, Torrent>()
  const json = (res: http.ServerResponse, value: unknown) => {
    res.setHeader('Content-Type', 'application/json')
    res.end(JSON.stringify(value))
  }
  const server = http.createServer(async (req, res) => {
    const url = new URL(req.url ?? '/', 'http://mock')
    const raw = req.method === 'POST' ? await body(req) : ''
    const form = new URLSearchParams(raw)
    if (url.pathname === '/api/v2/auth/login') {
      res.setHeader('Set-Cookie', `${COOKIE}; Path=/`)
      return void res.end('Ok.')
    }
    if (!(req.headers.cookie ?? '').includes(COOKIE)) {
      res.statusCode = 403
      return void res.end('Forbidden')
    }
    switch (url.pathname) {
      case '/api/v2/app/version':
        return void res.end('v5.0.0')
      case '/api/v2/app/webapiVersion':
        return void res.end('2.11.0')
      case '/api/v2/app/defaultSavePath':
        return void res.end(downloadDir)
      case '/api/v2/torrents/categories':
        return json(res, { bindery: { name: 'bindery', savePath: downloadDir } })
      case '/api/v2/torrents/add': {
        for (const link of (form.get('urls') ?? '').split('\n')) {
          const m = /btih:([0-9a-fA-F]{40})/.exec(link)
          if (!m) continue
          const hash = m[1].toLowerCase()
          const name = decodeURIComponent(/[?&]dn=([^&]*)/.exec(link)?.[1] ?? hash)
          torrents.set(hash, {
            hash, name, size: 2_400_000, progress: 0.4, state: 'downloading', category: form.get('category') ?? '',
            save_path: downloadDir, content_path: path.join(downloadDir, name), added_on: Math.floor(Date.now() / 1000),
            tags: form.get('tags') ?? '',
          })
        }
        return void res.end('Ok.')
      }
      case '/api/v2/torrents/info': {
        const hashes = url.searchParams.get('hashes')?.toLowerCase().split('|')
        const category = url.searchParams.get('category')
        const list = [...torrents.values()].filter(t => (!hashes || hashes.includes(t.hash)) && (!category || t.category === category))
        return json(res, list.map(t => ({ ...t, amount_left: Math.round(t.size * (1 - t.progress)), eta: 600, dlspeed: t.progress < 1 ? 100_000 : 0 })))
      }
      case '/api/v2/torrents/files': {
        const t = torrents.get((url.searchParams.get('hash') ?? '').toLowerCase())
        return json(res, t ? [{ name: `${t.name}/book.epub`, size: t.size, priority: 1 }] : [])
      }
      case '/api/v2/torrents/delete':
        for (const h of (form.get('hashes') ?? '').split('|')) torrents.delete(h.toLowerCase())
        return void res.end()
      default:
        return void res.end('Ok.')
    }
  })
  await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve))
  const { port } = server.address() as AddressInfo
  return {
    port,
    torrents,
    complete(hash) {
      const t = torrents.get(hash.toLowerCase())
      if (!t) throw new Error(`no torrent ${hash}`)
      fs.mkdirSync(t.content_path, { recursive: true })
      // The importer refuses an ebook under 4096 bytes as too small to be a book, so
      // pad to 8 KiB. Deterministic: the same name gives the same bytes.
      const head = `PK bindery ux download ${t.name}\n`
      fs.writeFileSync(path.join(t.content_path, 'book.epub'), head + '.'.repeat(8192 - head.length))
      t.progress = 1
      t.state = 'stalledUP'
    },
    close: () => new Promise<void>(resolve => { server.closeAllConnections(); server.close(() => resolve()) }),
  }
}
