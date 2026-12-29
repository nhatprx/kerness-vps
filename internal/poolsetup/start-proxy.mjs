// Turns on the proxy after Agent Pool has started, as its power button does.
const page = `http://127.0.0.1:${process.env.UI_PORT}`
for (let tries = 0; tries < 60; tries++) {
  const html = await fetch(page).then(r => r.text(), () => '')
  const token = html.match(/const TOKEN = '([^']+)'/)?.[1]
  if (token) {
    const res = await fetch(`${page}/api/proxy/start`, { method: 'POST', headers: { 'x-ui-token': token } })
    if (!res.ok) console.error(`The proxy did not start: ${(await res.json()).error}`)
    process.exit()
  }
  await new Promise(done => setTimeout(done, 500))
}
console.error('The proxy did not start: Agent Pool does not answer.')
