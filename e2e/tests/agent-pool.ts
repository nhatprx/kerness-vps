// The real Agent Pool on the VPS of the tests, and a stand-in for what it asks on the internet.
import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync } from 'node:fs'
import { createServer, type Server } from 'node:http'

const run = (command: string) => execFileSync('sh', ['-ec', command], { encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] })
const TAR = '/out/units/agent-pool.tar'
const HOME = '/var/lib/vps-control-pool'
const CODE = '/usr/local/lib/vps-control/agent-pool.tar', ENGINE = '/usr/local/lib/vps-control/node'

export class AgentPool {
  /** The repository can leave out the folder. */
  readonly isPossible = existsSync(TAR)
  /** The keys of the accounts that did the work. */
  readonly worked: string[] = []
  private anthropic: Server | null = null

  /** What deploy/install.sh does. It stays off until the owner turns it on. */
  async install() {
    this.worked.length = 0
    this.anthropic = createServer((req, res) => {
      this.worked.push(String(req.headers['x-api-key']))
      res.setHeader('content-type', 'application/json')
      res.end(JSON.stringify({ type: 'message', content: [{ type: 'text', text: 'Hello from the model' }] }))
    })
    await new Promise<void>(done => this.anthropic!.listen(9700, '127.0.0.1', done))
    run(`
      id vps-control-pool >/dev/null 2>&1 || useradd --system --user-group vps-control-pool
      grep -q '^vps-control-web:' /etc/group || groupadd vps-control-web
      install -d /usr/local/lib/vps-control
      touch /usr/local/lib/vps-control/cloudflared
      install -m 755 /work/e2e/stand-ins/systemctl /usr/bin/systemctl
      printf '#!/bin/sh\\nshift\\nexec "$@"\\n' >/usr/local/bin/sudo
      printf '#!/bin/sh\\ncat /run/stand-in/$2.log\\n' >/usr/local/bin/journalctl
      chmod 755 /usr/local/bin/sudo /usr/local/bin/journalctl
      install -d -m 700 -o vps-control-pool -g vps-control-pool ${HOME} ${HOME}/data`)
    execFileSync('install', ['-m', '600', '-o', 'vps-control-pool', '-g', 'vps-control-pool', '/dev/stdin', `${HOME}/data/agent-pool.json`],
      { input: JSON.stringify({ autoUpdate: false, upstream: 'http://127.0.0.1:9700', accounts: [] }) })
    this.bringCode()
    this.bringEngine()
  }
  bringCode = () => { run(`install -m 644 ${TAR} ${CODE}`) }
  bringEngine = () => { run(`ln -sf "$(command -v node)" ${ENGINE}`) }
  /** As in a version that comes without it. */
  dropCode = () => { run(`rm -f ${CODE}`) }
  /** As after a download that failed. */
  dropEngine = () => { run(`rm -f ${ENGINE}`) }
  /** A version that does not start. */
  breakCode = () => { run(`mkdir -p /tmp/broken/src/server; echo 'throw new Error("Broken on purpose")' >/tmp/broken/src/server/server.mjs; tar -C /tmp/broken -cf ${CODE} src`) }
  files = () => run(`[ ! -d ${HOME} ] || find ${HOME} -mindepth 1`).trim()
  log = () => { try { return readFileSync('/run/stand-in/vps-control-pool.service.log', 'utf8') } catch { return '' } }

  async remove() {
    if (!this.anthropic) return
    run(`
      systemctl stop vps-control-pool.service
      rm -rf ${HOME} /usr/local/lib/vps-control /run/stand-in /run/vps-control-pool /run/vps-control-pool-code /tmp/broken
      rm -f /usr/bin/systemctl /usr/local/bin/sudo /usr/local/bin/journalctl`)
    this.anthropic.closeAllConnections()
    await new Promise(done => this.anthropic!.close(done))
    this.anthropic = null
  }
}
