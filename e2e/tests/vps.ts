// Runs the real programs, the way they run on a VPS and on the computers of its people.
import { execFileSync, spawn, spawnSync, type ChildProcess } from 'node:child_process'
import { appendFileSync, mkdtempSync, readFileSync, readlinkSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { AgentPool } from './agent-pool.ts'
import { Cloudflare } from './cloudflare.ts'
import { Incus } from './incus.ts'

const BIN = '/out/bin'
/** Where the other computers find the VPS. */
const ADDRESS = '10.9.0.1'
export const PASSWORD = 'correct horse battery'

const run = (command: string) => execFileSync('sh', ['-ec', command], { encoding: 'utf8' })

async function until(what: string, check: () => boolean, program: Program) {
  for (const end = Date.now() + 30_000; Date.now() < end && !program.hasEnded; await new Promise(done => setTimeout(done, 50))) {
    if (check()) return
  }
  throw new Error(`${what} did not start:\n${program.log}`)
}

class Program {
  log = ''
  hasEnded = false
  private process: ChildProcess
  private end: Promise<void>
  constructor(command: string, args: string[], env: Record<string, string>) {
    this.process = spawn(command, args, { stdio: ['ignore', 'pipe', 'pipe'], env: { ...process.env, ...env } })
    for (const stream of [this.process.stdout!, this.process.stderr!]) stream.on('data', text => { this.log += text })
    this.end = new Promise(done => this.process.on('exit', () => { this.hasEnded = true; done() }))
  }
  get pid() { return this.process.pid! }
  async stop() {
    this.process.kill()
    await this.end
  }
}

/** Another computer with vps-connect. */
export interface Computer {
  /** Goes in front of a command that has to run on it. */
  enter: string
  stop: () => Promise<void>
}

export class Vps {
  readonly incus = new Incus()
  readonly cloudflare = new Cloudflare()
  readonly pool = new AgentPool()
  private dir = mkdtempSync('/tmp/vps-')
  private programs: Program[] = []
  private computers = 0

  /** The computer of the owner shares the network of the VPS, so that all tests can use it without saying so. */
  async start() {
    run(`ip address replace ${ADDRESS}/32 dev lo`)
    // The work of install.sh and of the unit.
    run('getent group vps-control-door >/dev/null || groupadd --system vps-control-door; install -d -m 2710 -g vps-control-door /run/vps-control-door')
    const trusted = await this.startCloudflare()
    const data = join(this.dir, 'data')
    const { status, stderr } = spawnSync(join(BIN, 'vps-control'), ['-data', data, 'setup'], { input: `${PASSWORD}\n${PASSWORD}\n${ADDRESS}\n`, encoding: 'utf8' })
    if (status !== 0) throw new Error(`setup failed: ${stderr}`)
    const program = this.program(join(BIN, 'vps-control'), ['-data', data, 'serve'], { SSL_CERT_FILE: trusted })
    await until('vps-control', () => program.log.includes('Waiting for devices'), program)
    await this.connect(readFileSync(join(data, 'first-device.conf'), 'utf8'))
  }

  /** The addresses of Cloudflare lead to our own one here, and its certificate is the only one that the VPS trusts. */
  private async startCloudflare() {
    run('ip address replace 1.1.1.1/32 dev lo')
    const names = '127.0.0.1 api.cloudflare.com dash.cloudflare.com vps.example.com dev.example.com\n'
    if (!readFileSync('/etc/hosts', 'utf8').includes(names)) appendFileSync('/etc/hosts', names)
    const certificate = join(this.dir, 'cloudflare.pem')
    const program = this.program(join(BIN, 'cloudflare'), [certificate])
    await until('Cloudflare', () => program.log.includes('Ready'), program)
    return certificate
  }

  async stop() {
    await Promise.all(this.programs.map(program => program.stop()))
    await this.pool.remove()
    await this.incus.stop()
    rmSync(this.dir, { recursive: true })
  }

  /** Makes a computer with a network, and so with a localhost, of its own, and connects it with a key file. */
  async addComputer(keyFile: string): Promise<Computer> {
    const id = ++this.computers
    const computer = this.program('unshare', ['--net', 'sleep', 'infinity'])
    await until('The computer', () => readlinkSync(`/proc/${computer.pid}/ns/net`) !== readlinkSync('/proc/self/ns/net'), computer)
    const enter = `nsenter --target ${computer.pid} --net`
    run(`
      ip link add pc${id} type veth peer name eth0 netns ${computer.pid}
      ip address add 10.9.${id}.1/24 dev pc${id}
      ip link set pc${id} up
      ${enter} sh -ec 'ip link set lo up; ip address add 10.9.${id}.2/24 dev eth0; ip link set eth0 up; ip route add default via 10.9.${id}.1'
    `)
    const program = await this.connect(keyFile, enter.split(' '))
    return { enter, stop: async () => { await program.stop(); await computer.stop() } }
  }

  /** The computer that runs the VPS, with the key file that VPS resources in the dashboard gives out. */
  async addHost(keyFile: string, newest: string) {
    const program = this.program(join(BIN, 'host'), [this.keep(keyFile), newest])
    await until('The host computer', () => program.log.includes('Connected to the VPS'), program)
    return program
  }

  /** The web server of the sites, and the program that gets their files from GitHub. */
  async startSites() {
    run('install -d /var/lib/vps-control-sites /var/lib/vps-control-web/sites; install -m 755 /work/e2e/stand-ins/git /usr/local/bin/git')
    return this.program(join(BIN, 'vps-sites'), [])
  }

  private keep(keyFile: string) {
    const file = join(this.dir, `${this.programs.length}.conf`)
    writeFileSync(file, keyFile, { mode: 0o600 })
    return file
  }

  private async connect(keyFile: string, enter: string[] = []) {
    const [command, ...args] = [...enter, join(BIN, 'vps-connect'), this.keep(keyFile)]
    const program = this.program(command!, args)
    await until('vps-connect', () => program.log.includes('Keep this window open'), program)
    return program
  }

  private program(command: string, args: string[], env: Record<string, string> = {}) {
    const program = new Program(command, args, env)
    this.programs.push(program)
    return program
  }
}
