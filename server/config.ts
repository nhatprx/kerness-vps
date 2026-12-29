import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { randomBytes, scryptSync, timingSafeEqual } from 'node:crypto'

export const ROOT = join(import.meta.dirname, '..')
export const DATA_DIR = join(ROOT, 'data')
export const CONFIG_PATH = join(DATA_DIR, 'config.json')

export interface Config {
  vmName: string
  port: number
  passwordHash: string
  /** Extra hostnames allowed to reach the dashboard, besides localhost and *.ts.net. */
  allowedHosts: string[]
  /** host "auto" = use the IP that Hyper-V reports for the VM. */
  ssh: { host: string; port: number; user: string; keyPath: string }
}

export function hashPassword(password: string): string {
  const salt = randomBytes(16)
  return `${salt.toString('hex')}:${scryptSync(password, salt, 64).toString('hex')}`
}

export function verifyPassword(password: string, stored: string): boolean {
  const [salt, hash] = stored.split(':')
  if (!salt || !hash) return false
  const expected = Buffer.from(hash, 'hex')
  const actual = scryptSync(password, Buffer.from(salt, 'hex'), 64)
  return expected.length === actual.length && timingSafeEqual(expected, actual)
}

export function loadConfig(): Config {
  if (!existsSync(CONFIG_PATH)) throw new Error('Chưa có cấu hình. Hãy chạy: npm run setup')
  return JSON.parse(readFileSync(CONFIG_PATH, 'utf8')) as Config
}

export function saveConfig(config: Config): void {
  mkdirSync(DATA_DIR, { recursive: true })
  writeFileSync(CONFIG_PATH, JSON.stringify(config, null, 2) + '\n', { mode: 0o600 })
}

export function demoConfig(): Config {
  return {
    vmName: 'demo-vps', port: 8788, passwordHash: hashPassword('demo'), allowedHosts: [],
    ssh: { host: 'auto', port: 22, user: 'demo', keyPath: '' },
  }
}
