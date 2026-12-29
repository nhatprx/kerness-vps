import { act, expect, open, PAGES, shot, sticksOut, test } from './fixtures.ts'

// What is not on this machine has to be named. The other pages work without it.
const MISSING: Record<string, RegExp> = {
  projects: /Incus is not installed/, storage: /Storage is not installed/, backups: /Incus is not installed/,
  docker: /docker is not installed/, services: /systemctl is not installed/,
}

for (const scheme of ['light', 'dark'] as const) {
  test(`every page opens on a VPS without Incus, systemd and Docker, ${scheme}`, async ({ owner }) => {
    await owner.emulateMedia({ colorScheme: scheme })
    await expect(owner.locator('html')).toHaveAttribute('data-theme', scheme)
    for (const [id, name] of Object.entries(PAGES)) {
      await test.step(name, async () => {
        await owner.getByRole('link', { name, exact: true }).click()
        await expect(owner.getByRole('heading', { level: 1, name })).toBeVisible()
        await open(owner, id)
        await expect(owner).toHaveTitle(`${name} | VPS Control`)
        await expect(owner.getByText('Running', { exact: true }).first()).toBeVisible()
        await expect(owner.getByRole('main')).not.toBeEmpty()
        if (MISSING[id]) await expect(owner.getByRole('main')).toContainText(MISSING[id])
        await shot(owner, `${id}-${scheme}`)
      })
    }
  })
}

test('nothing needs sideways scrolling on a phone', async ({ owner, vps }) => {
  await vps.incus.start('shop', 'a-project-with-a-very-long-name')
  await owner.setViewportSize({ width: 360, height: 740 })
  for (const [id, name] of Object.entries(PAGES)) {
    await test.step(name, async () => {
      await owner.getByRole('button', { name: 'Open menu' }).click()
      const menu = owner.getByRole('dialog', { name: 'Menu' })
      await menu.getByRole('link', { name, exact: true }).click()
      await expect(menu).toBeHidden()
      await open(owner, id)
      await shot(owner, `${id}-phone`)
      expect.soft(await sticksOut(owner), name).toEqual([])
    })
  }
  await vps.incus.stop()
})

test('the forms fit on a phone', async ({ owner, vps }) => {
  await vps.incus.start('shop')
  await owner.setViewportSize({ width: 360, height: 740 })
  const check = async (name: string) => {
    const form = owner.getByRole('dialog')
    await expect(form).toBeVisible()
    await shot(owner, `form-${name.toLowerCase().replaceAll(' ', '-')}-phone`)
    expect.soft(await sticksOut(owner), name).toEqual([])
    await form.getByRole('button', { name: 'Close' }).click()
    await expect(form).toBeHidden()
  }
  const forms = [['overview', 'Shut down'], ['projects', 'Create project'], ['sites', 'Add site'], ['people', 'Add person'],
    ['devices', 'Add device'], ['devices', 'VPS address'], ['devices', 'Auto-update IP'], ['cloudflare', 'Use your own OAuth client']] as const
  for (const [id, button] of forms) {
    await open(owner, id)
    await owner.getByRole('main').getByRole('button', { name: button }).first().click()
    await check(button)
  }
  await open(owner, 'projects')
  for (const action of ['Change resources', 'Domains', 'Delete']) {
    await act(owner, 'shop', action)
    await check(action)
  }
  await vps.incus.stop()
})

test('the theme follows the computer until one is chosen, and is remembered', async ({ owner }) => {
  const html = owner.locator('html')
  const background = () => owner.evaluate(() => getComputedStyle(document.documentElement).backgroundColor)
  await expect(html).toHaveAttribute('data-theme', 'light')
  const light = await background()
  await owner.emulateMedia({ colorScheme: 'dark' })
  await expect(html).toHaveAttribute('data-theme', 'dark')
  expect(await background()).not.toBe(light)
  await owner.getByRole('button', { name: 'Light', exact: true }).click()
  await expect(html).toHaveAttribute('data-theme', 'light')
  await owner.reload()
  await expect(owner.getByRole('button', { name: 'Light', exact: true })).toHaveAttribute('aria-pressed', 'true')
  expect(await background()).toBe(light)
  await owner.getByRole('button', { name: 'Same as computer' }).click()
  await expect(html).toHaveAttribute('data-theme', 'dark')
})

test('the terminal of the VPS runs commands', async ({ owner }) => {
  await open(owner, 'terminal')
  await expect(owner.getByText('Connected', { exact: true })).toBeVisible()
  await owner.keyboard.type('echo $((6*7))-works\n')
  await expect(owner.locator('.xterm-rows')).toContainText('42-works')
  await owner.keyboard.type('exit\n')
  await expect(owner.getByText('Session closed')).toBeVisible()
})
