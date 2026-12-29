// Runs the real programs, the way they run on a VPS and on the computers of its people.
import { execFileSync, spawn, spawnSync, type ChildProcess } from 'node:child_process'
import { mkdtempSync, readFileSync, readlinkSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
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
  constructor(command: string, ...args: string[]) {
    this.process = spawn(command, args, { stdio: ['ignore', 'pipe', 'pipe'] })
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
  private dir = mkdtempSync('/tmp/vps-')
  private programs: Program[] = []
  private computers = 0

  /** The computer of the owner shares the network of the VPS, so that all tests can use it without saying so. */
  async start() {
    run(`ip address replace ${ADDRESS}/32 dev lo`)
    const data = join(this.dir, 'data')
    const { status, stderr } = spawnSync(join(BIN, 'vps-control'), ['-data', data, 'setup'], { input: `${PASSWORD}\n${PASSWORD}\n${ADDRESS}\n`, encoding: 'utf8' })
    if (status !== 0) throw new Error(`setup failed: ${stderr}`)
    const program = this.program(join(BIN, 'vps-control'), '-data', data, 'serve')
    await until('vps-control', () => program.log.includes('Waiting for devices'), program)
    await this.connect(readFileSync(join(data, 'first-device.conf'), 'utf8'))
  }

  async stop() {
    await Promise.all(this.programs.map(program => program.stop()))
    await this.incus.stop()
    rmSync(this.dir, { recursive: true })
  }

  /** Makes a computer with a network, and so with a localhost, of its own, and connects it with a key file. */
  async addComputer(keyFile: string): Promise<Computer> {
    const id = ++this.computers
    const computer = this.program('unshare', '--net', 'sleep', 'infinity')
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

  private async connect(keyFile: string, enter: string[] = []) {
    const file = join(this.dir, `${this.programs.length}.conf`)
    writeFileSync(file, keyFile, { mode: 0o600 })
    const [command, ...args] = [...enter, join(BIN, 'vps-connect'), file]
    const program = this.program(command!, ...args)
    await until('vps-connect', () => program.log.includes('Keep this window open'), program)
    return program
  }

  private program(command: string, ...args: string[]) {
    const program = new Program(command, ...args)
    this.programs.push(program)
    return program
  }
}
