import { mkdirSync, writeFileSync } from 'node:fs'
import { act, expect, open, shot, signInAgain, test } from './fixtures.ts'

// Opened again without the dashboard, a site refuses. That is what this is about.
test.use({ expected: /^GET \S+: 401$/ })

test('a static site without a domain opens in a tab of its own, with a pass that counts once', async ({ owner, vps }) => {
  mkdirSync('/srv/repository', { recursive: true })
  writeFileSync('/srv/repository/index.html', '<title>Docs</title><h1>A small website</h1><script src="/app.js"></script>')
  writeFileSync('/srv/repository/app.js', 'document.title = document.cookie || "no cookie"; document.body.append(typeof localStorage.getItem("vps-key"))')
  await vps.incus.start() // a new site asks whether a machine has its name
  const web = await vps.startSites()
  await open(owner, 'instances')
  await owner.getByRole('button', { name: 'New instance' }).first().click()
  await owner.getByRole('radio', { name: 'Static site' }).check()
  await owner.getByLabel('GitHub repository').fill('someone/docs')
  await owner.getByRole('button', { name: 'Continue' }).click()
  // The VPS has looked at the code, and suggests a name.
  await expect(owner.getByLabel('Made with')).toHaveValue('html')
  await expect(owner.getByLabel('Name', { exact: true })).toHaveValue('docs')
  await shot(owner, 'site-new')
  await owner.getByRole('button', { name: 'Deploy', exact: true }).click()
  await expect(owner.getByRole('table', { name: 'Deployments' })).toContainText('Live', { timeout: 30_000 })
  await open(owner, 'instances')
  await expect(owner.getByRole('row', { name: 'docs' })).toContainText('Live')
  await vps.incus.stop() // which a site that is there does not need

  // The web server looks for new sites every second.
  await owner.waitForTimeout(1500)
  const passes: string[] = []
  owner.context().on('request', request => {
    const pass = new URL(request.url()).searchParams.get('pass')
    if (pass) passes.push(request.url())
  })
  const [first] = await Promise.all([owner.waitForEvent('popup'), act(owner, 'docs', 'Open preview')])
  await expect(first.getByRole('heading')).toHaveText('A small website')
  expect(first.url()).toBe('http://docs.localhost:8791/')
  // Its scripts are of somebody else: they get neither half of the session, and no way back to the dashboard.
  await expect(first).toHaveTitle('no cookie')
  await expect(first.locator('body')).toContainText('object')
  expect(await first.evaluate(() => window.opener)).toBeNull()

  await open(owner, 'sites/docs')
  await shot(owner, 'site-live')
  const [second] = await Promise.all([owner.waitForEvent('popup'), owner.getByRole('button', { name: 'Open preview' }).click()])
  await expect(second.getByRole('heading')).toHaveText('A small website')
  await second.close()
  expect(new Set(passes).size).toBe(2)

  const stranger = await owner.context().browser()!.newPage()
  expect((await stranger.goto(passes[0]!))!.status()).toBe(401)
  await stranger.close()

  await owner.getByRole('button', { name: 'Sign out' }).click()
  await expect(owner.getByRole('heading', { name: 'Sign in' })).toBeVisible()
  expect((await first.reload())!.status(), 'a preview ends with the session').toBe(401)
  await first.close()
  await signInAgain(owner)
  await open(owner, 'instances')
  await act(owner, 'docs', 'Delete')
  await owner.getByLabel('Type "docs" to confirm').fill('docs')
  await owner.getByRole('dialog').getByRole('button', { name: 'Delete' }).click()
  await expect(owner.getByRole('row', { name: 'docs' })).toHaveCount(0)
  await web.stop()
})
