import { execFileSync } from 'node:child_process'
import { readFileSync } from 'node:fs'

// Asks e2e/cloudflare, the small Cloudflare that the dashboard talks to in these tests.
const CONTROL = 'http://localhost:8443'

interface Record { type: string; name: string; content: string; proxied: boolean; comment: string }
interface State { records: Record[]; tunnels: number; signIns: number }

async function ask(path: string, body?: BodyInit) {
  const answer = await fetch(CONTROL + path, body === undefined ? {} : { method: 'POST', body })
  if (!answer.ok) throw new Error(`${path}: ${answer.status} ${await answer.text()}`)
  return answer
}

export class Cloudflare {
  /** The only OAuth client that is registered there. */
  readonly client = '0123456789abcdef0123456789abcdef'

  /** The owner signs in and agrees. Returns the address that Cloudflare sends the browser to. */
  authorize = async (address: string) => (await ask('/authorize', new URLSearchParams({ address }))).text()
  /** From where on the internet the visitors of the dashboard come from now on. */
  comeFrom = async (address: string) => { await ask('/visitor', new URLSearchParams({ address })) }
  makeToken = async () => (await ask('/token', '')).text()
  addRecord = async (record: Record) => { await ask('/records', JSON.stringify(record)) }
  state = async () => (await ask('/state')).json() as Promise<State>
}

/** What install.sh would have put on a VPS: the group of the tunnel program, the program, and the right to start it. */
export function installTunnel() {
  const run = (command: string) => execFileSync('sh', ['-ec', command])
  run(`
    grep -q '^vps-control-web:' /etc/group || groupadd vps-control-web
    mkdir -p /usr/local/lib/vps-control
    touch /usr/local/lib/vps-control/cloudflared
    printf '#!/bin/sh\\necho "$*" >>/tmp/sudo\\n' >/usr/local/bin/sudo
    chmod +x /usr/local/bin/sudo`)
  return {
    actions: () => readFileSync('/tmp/sudo', 'utf8').trim().split('\n').map(line => line.replace(/^.*systemctl /, '')),
    remove: () => run('rm -rf /usr/local/lib/vps-control /usr/local/bin/sudo /tmp/sudo'),
  }
}
