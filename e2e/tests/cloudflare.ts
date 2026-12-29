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
  makeToken = async () => (await ask('/token', '')).text()
  addRecord = async (record: Record) => { await ask('/records', JSON.stringify(record)) }
  state = async () => (await ask('/state')).json() as Promise<State>
}
