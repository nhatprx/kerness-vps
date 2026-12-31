import { vi } from 'vitest'

/** Stands in for the server: what `fetch` and `WebSocket` of the dashboard get to see. */
export interface Request { method: string; path: string; body: unknown }
/** `key` is the second half of the session, or null. */
type Answer = object | ((request: Request, key: string | null) => unknown)
/** By method and path, such as `GET /me`. */
export type Answers = Record<string, Answer>

/** An answer that is an error. */
export const refuse = (status: number, error?: string) => () => Response.json(error === undefined ? {} : { error }, { status })

let unexpected: string[] = []

/** Answers from now on, and returns the requests that come in. `answers` may be changed later. */
export function serve(answers: Answers) {
  const requests: Request[] = []
  vi.stubGlobal('fetch', async (url: string, { method = 'GET', body, headers }: RequestInit = {}) => {
    // `reloadIfChanged` looks at the page itself.
    if (url === '/') return new Response('')
    const path = url.replace(/^\/api/, '')
    const request = { method, path, body: typeof body === 'string' ? JSON.parse(body) : body instanceof Blob ? body : undefined }
    requests.push(request)
    const answer = answers[`${method} ${path}`]
    if (answer === undefined) unexpected.push(`${method} ${path}`)
    const result = typeof answer === 'function' ? await answer(request, new Headers(headers).get('x-vps-key')) : answer ?? {}
    return result instanceof Response ? result : Response.json(result)
  })
  return requests
}

/** The other end of each connection that the dashboard opened. */
export class FakeSocket {
  static readonly OPEN = 1
  static all: FakeSocket[] = []
  readyState = 0
  sent: string[] = []
  isClosed = false
  onopen: (() => void) | null = null
  onmessage: ((event: { data: unknown }) => void) | null = null
  onclose: ((event: { code: number }) => void) | null = null
  url: string
  protocols: string[]
  constructor(url: string, protocols: string[]) { this.url = url; this.protocols = protocols; FakeSocket.all.push(this) }
  send(data: string) { this.sent.push(data) }
  closedWith: number | undefined
  close(code?: number) { this.isClosed = true; this.readyState = 3; this.closedWith = code }
  static to(path: string) {
    const socket = FakeSocket.all.findLast(({ url, isClosed }) => !isClosed && new URL(url).pathname === path)
    if (!socket) throw new Error(`No connection to ${path}`)
    return socket
  }
}

export function serveSockets() { vi.stubGlobal('WebSocket', FakeSocket) }

/** Returns the requests that nobody had an answer for. */
export function closeServer() {
  const left = unexpected.map(request => `No answer for ${request}`)
  unexpected = []
  FakeSocket.all = []
  return left
}
