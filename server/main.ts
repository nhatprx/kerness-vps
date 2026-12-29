import { appendFileSync, mkdirSync } from 'node:fs'
import { join } from 'node:path'
import { format } from 'node:util'
import { DATA_DIR, demoConfig, loadConfig } from './config.ts'
import { buildApp } from './app.ts'
import { Db } from './db.ts'
import { DemoVm, seedDemo } from './demo.ts'
import { SshGuest, type Guest } from './guest.ts'
import { HyperV, type Hypervisor } from './hyperv.ts'
import { Monitor } from './monitor.ts'

const demo = process.argv.includes('--demo')

if (!demo) {
  // The scheduled task has no console, so keep errors in a file too.
  mkdirSync(DATA_DIR, { recursive: true })
  const original = console.error
  console.error = (...args) => {
    original(...args)
    appendFileSync(join(DATA_DIR, 'server.log'), `${new Date().toISOString()} ${format(...args)}\n`)
  }
}

try {
  const config = demo ? demoConfig() : loadConfig()
  const db = new Db(demo ? ':memory:' : join(DATA_DIR, 'dashboard.db'))
  let hv: Hypervisor
  let guest: Guest
  let monitor: Monitor | undefined
  if (demo) {
    seedDemo(db)
    hv = guest = new DemoVm()
  } else {
    hv = new HyperV(config.vmName)
    guest = new SshGuest({
      port: config.ssh.port, user: config.ssh.user, keyPath: config.ssh.keyPath,
      host: () => (config.ssh.host === 'auto' ? (monitor?.vm?.ips.find(ip => /^\d+\.\d+\.\d+\.\d+$/.test(ip) && !ip.startsWith('172.17.')) ?? null) : config.ssh.host),
      getHostKey: () => db.get('sshHostKey'), setHostKey: fp => db.set('sshHostKey', fp),
    })
  }
  monitor = new Monitor(db, hv, guest, config.vmName, demo)
  const app = await buildApp({ config, db, hv, guest, monitor })
  // Loopback only: Tailscale Serve is what makes it reachable from your other devices.
  await app.listen({ host: '127.0.0.1', port: config.port })
  monitor.start()
  console.log(`Dashboard: http://localhost:${config.port}${demo ? '  (DEMO, mật khẩu: demo)' : ''}`)
  for (const sig of ['SIGINT', 'SIGTERM'] as const) process.on(sig, () => { monitor.stop(); hv.close(); guest.close(); process.exit(0) })
} catch (e) {
  console.error(e instanceof Error ? e.message : e)
  process.exit(1)
}
