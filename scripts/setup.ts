import { spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { createInterface } from 'node:readline'
import { CONFIG_PATH, DATA_DIR, hashPassword, loadConfig, saveConfig, type Config } from '../server/config.ts'
import { guestCommand } from './guest-command.ts'

const old: Config | null = existsSync(CONFIG_PATH) ? loadConfig() : null
const rl = createInterface({ input: process.stdin, output: process.stdout, terminal: true })
let hidden = false
const echo = rl as unknown as { _writeToOutput(s: string): void }
const write = echo._writeToOutput.bind(rl)
echo._writeToOutput = s => { if (!hidden) write(s) }

const ask = (q: string, fallback = '') => new Promise<string>(done =>
  rl.question(`${q}${fallback ? ` [${fallback}]` : ''}: `, a => done(a.trim() || fallback)))
const askSecret = (q: string) => new Promise<string>(done => {
  rl.question(`${q}: `, a => { hidden = false; process.stdout.write('\n'); done(a) })
  hidden = true
})
async function required(q: string, fallback = ''): Promise<string> {
  for (;;) { const v = await ask(q, fallback); if (v) return v }
}

console.log('Cài đặt VPS Control. Nhấn Enter để giữ giá trị trong ngoặc.\n')
const found = spawnSync('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command',
  '[Console]::OutputEncoding=[Text.Encoding]::UTF8; Get-VM -ErrorAction Stop | ForEach-Object { $_.Name + [char]9 + $_.State + [char]9 + ((@($_.NetworkAdapters.IPAddresses) -match "^\\d+\\.") -join ",") }'], { encoding: 'utf8' })
const vms = found.status === 0 ? found.stdout.split(/\r?\n/).filter(Boolean).map(l => l.split('\t')) : []
if (vms.length) { console.log('VM trên máy này:'); for (const [n, st, ip] of vms) console.log(`  ${n}  (${st}${ip ? `, ${ip}` : ''})`) }
else console.log('Không đọc được danh sách VM (cần quyền admin), hãy tự nhập tên.')
const vmName = await required('Tên VM', old?.vmName ?? (vms.length === 1 ? vms[0]![0] : ''))
const vmIp = vms.find(v => v[0] === vmName)?.[2]
if (!vmIp) console.log('  Hyper-V chưa báo IP của VM này. Trong VPS, chạy "hostname -I" để xem rồi nhập vào đây.')
const host = await required('IP của VPS (auto = lấy từ Hyper-V)', old?.ssh.host ?? (vmIp ? 'auto' : ''))
const user = await required('User đăng nhập trong VPS', old?.ssh.user)
const keyPath = old?.ssh.keyPath || join(DATA_DIR, 'ssh_key')
if (!existsSync(keyPath)) {
  mkdirSync(DATA_DIR, { recursive: true })
  const made = spawnSync('ssh-keygen', ['-q', '-t', 'ed25519', '-N', '', '-C', 'vps-control', '-f', keyPath], { encoding: 'utf8' })
  if (made.status !== 0) throw new Error(`Không tạo được SSH key: ${made.stderr || made.error?.message}`)
}
let passwordHash = old?.passwordHash ?? ''
for (;;) {
  const p = await askSecret(`Mật khẩu dashboard (tối thiểu 10 ký tự${old ? ', Enter để giữ nguyên' : ''})`)
  if (!p && old) break
  if (p.length < 10) { console.log('  Quá ngắn.'); continue }
  if (p !== await askSecret('Nhập lại mật khẩu')) { console.log('  Không khớp.'); continue }
  passwordHash = hashPassword(p)
  break
}
saveConfig({ vmName, port: old?.port ?? 8787, passwordHash, allowedHosts: old?.allowedHosts ?? [], ssh: { host, port: old?.ssh.port ?? 22, user, keyPath } })
if (existsSync(`${keyPath}.pub`)) {
  console.log(`\nĐăng nhập vào VPS bằng user "${user}" rồi dán nguyên dòng này, chờ hiện chữ XONG:\n\n${guestCommand(readFileSync(`${keyPath}.pub`, 'utf8'))}\n`)
  await ask('Xong thì nhấn Enter')
}
rl.close()
console.log(`Đã lưu ${CONFIG_PATH}`)
