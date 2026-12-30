// A stand-in for Incus, which cannot run in a container without rights. It knows a few projects, and turns them on and off.
import { mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { createServer, type Server } from 'node:http'
import { dirname } from 'node:path'

const SOCKET = '/var/lib/incus/unix.socket'
const GIB = 1024 ** 3

export class Incus {
  private server: Server | null = null
  private status = new Map<string, string>()
  /** What else a project has, such as its way to Agent Pool. */
  private devices = new Map<string, Record<string, Record<string, string>>>()

  /** Until then the dashboard finds no Incus at all. */
  async start(...projects: string[]) {
    this.status = new Map(projects.map(name => [name, 'Running']))
    this.devices = new Map(projects.map(name => [name, { root: { type: 'disk', path: '/', pool: 'projects', size: '20GiB' } }]))
    // "incus exec NAME -- COMMAND", for the terminal of a project. It runs right here.
    writeFileSync('/usr/local/bin/incus', '#!/bin/sh\nexport PS1="$2# "\nexec sh\n', { mode: 0o755 })
    mkdirSync(dirname(SOCKET), { recursive: true })
    this.server = createServer((req, res) => {
      let body = ''
      req.on('data', text => { body += text })
      req.on('end', () => {
        const metadata = this.answer(req.method!, req.url!.split('?')[0]!, body)
        res.end(JSON.stringify(metadata === undefined ? { type: 'error', error_code: 404, error: 'Not found' } : { type: 'sync', metadata }))
      })
    })
    await new Promise<void>(done => this.server!.listen(SOCKET, done))
  }

  async stop() {
    this.server?.closeAllConnections()
    await new Promise(done => (this.server ? this.server.close(done) : done(null)))
    this.server = null
    rmSync(SOCKET, { force: true })
  }

  private answer(method: string, path: string, body: string): unknown {
    if (path === '/1.0/instances') return [...this.status.keys()].map(name => this.instance(name))
    if (path === '/1.0/storage-pools/projects/resources') return { space: { used: 20 * GIB, total: 200 * GIB } }
    const [, name, part] = /^\/1\.0\/instances\/([^/]+)(\/state)?$/.exec(path) ?? []
    if (!name || !this.status.has(name)) return undefined
    if (part && method === 'PUT') {
      this.status.set(name, JSON.parse(body).action === 'stop' ? 'Stopped' : 'Running')
      return {}
    }
    if (method === 'PUT') {
      this.devices.set(name, JSON.parse(body).devices)
      return {}
    }
    return this.instance(name)
  }

  private instance(name: string) {
    const status = this.status.get(name)
    return {
      name, status, created_at: '2026-12-01T10:00:00Z',
      config: { 'user.vps-control.image': 'ubuntu/26.04', 'limits.cpu': '2', 'limits.memory': '4GiB' },
      devices: this.devices.get(name),
      state: status === 'Running' ? {
        cpu: { usage: 5e9 }, memory: { usage: GIB / 2 }, disk: { root: { usage: 3 * GIB } },
        network: { eth0: { addresses: [{ family: 'inet', address: '10.20.30.2', scope: 'global' }] } },
      } : null,
    }
  }
}
