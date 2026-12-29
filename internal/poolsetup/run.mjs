// Runs Agent Pool, and turns its proxy on as the power button of its page does. The proxy does not run without an
// account, so on a new VPS this waits for the first one. After that the power button is the owner's.
import './src/server/server.mjs'

const page = `http://127.0.0.1:${process.env.UI_PORT}`
const pause = () => new Promise(done => setTimeout(done, 2000))
let problem = ''

async function isOn() {
  const token = (await (await fetch(page)).text()).match(/const TOKEN = '([^']+)'/)?.[1]
  const ask = async (path, method) => {
    const res = await fetch(page + path, { method, headers: { 'x-ui-token': token } })
    const answer = await res.json()
    if (!res.ok) throw new Error(answer.error)
    return answer
  }
  const { up, managed, accounts } = await ask('/api/overview', 'GET')
  if (!up && !managed && accounts.length > 0) await ask('/api/proxy/start', 'POST')
  return up
}

for (;;) {
  try {
    if (await isOn()) break
  } catch (e) {
    if (e.message !== problem) console.error(`The proxy is not on yet: ${e.message}`)
    problem = e.message
  }
  await pause()
}
