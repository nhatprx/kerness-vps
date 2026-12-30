import { act, download, expect, keyOf, open, PASSWORD, shot, statusOf, test } from './fixtures.ts'

test('a wrong password is refused and the right one opens the dashboard', async ({ page }) => {
  await page.goto('/')
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible()
  await expect(page.getByLabel('Name')).toHaveCount(0) // the VPS knows the device of the owner
  await shot(page, 'sign-in')
  const password = page.getByLabel('Password'), button = page.getByRole('button', { name: 'Sign in' })
  await expect(button).toBeDisabled()
  await password.fill('not the password')
  await button.click()
  await expect(page.getByRole('alert')).toHaveText('Wrong password')
  await shot(page, 'sign-in-wrong')
  expect(await statusOf(page, 'GET', 'snapshot')).toBe(401)

  await password.fill(PASSWORD)
  await button.click()
  await expect(page.getByRole('heading', { name: 'Overview' })).toBeVisible()
  await page.reload()
  await expect(page.getByRole('heading', { name: 'Overview' })).toBeVisible()
})

test('signing out ends the session, also for a copy of its cookie and key', async ({ owner }) => {
  const cookies = await owner.context().cookies(), key = await keyOf(owner)
  expect(key).not.toBe('')
  await owner.getByRole('button', { name: 'Sign out' }).click()
  await expect(owner.getByRole('heading', { name: 'Sign in' })).toBeVisible()
  await owner.reload()
  await expect(owner.getByRole('heading', { name: 'Sign in' })).toBeVisible()
  expect(await keyOf(owner)).toBe('')
  await owner.context().addCookies(cookies)
  await owner.evaluate(key => localStorage.setItem('vps-key', key), key)
  expect(await statusOf(owner, 'GET', 'me')).toBe(401)
})

test('a new device works with its key file, until it is deleted', async ({ owner, openWith }) => {
  await open(owner, 'devices')
  await owner.getByRole('button', { name: 'Add device' }).click()
  await owner.getByLabel('Device name').fill('laptop')
  await owner.getByRole('button', { name: 'Add', exact: true }).click()
  await expect(owner.getByRole('dialog', { name: 'Key file of laptop' })).toBeVisible()
  await shot(owner, 'device-key')
  const key = await download(owner, 'Download laptop.conf')
  await owner.getByRole('button', { name: 'Close' }).click()
  const row = owner.getByRole('row', { name: 'laptop' })
  await expect(row).toContainText('Never connected')

  // Losing the connection is what this is about.
  const laptop = await openWith(key, /WebSocket/)
  await laptop.getByLabel('Password').fill(PASSWORD)
  await laptop.getByRole('button', { name: 'Sign in' }).click()
  await expect(laptop.getByRole('heading', { name: 'Overview' })).toBeVisible()
  await expect(row).toContainText('Connected')
  // The one in use cannot go.
  await expect(owner.getByRole('button', { name: 'Actions for first' })).toBeDisabled()

  await act(owner, 'laptop', 'Delete')
  const confirm = owner.getByRole('dialog', { name: 'Delete laptop?' })
  const button = confirm.getByRole('button', { name: 'Delete', exact: true })
  await expect(button).toBeDisabled()
  await confirm.getByLabel('Type "laptop" to confirm').fill('laptop')
  await button.click()
  await expect(row).toHaveCount(0)
  // Nothing reaches the laptop any more, so its vps-connect has to notice by itself.
  await expect(laptop.getByText('Trying again')).toBeVisible({ timeout: 60_000 })
  await shot(laptop, 'device-deleted')
})

test('five wrong passwords lock the device, and only that one', async ({ owner, openWith }) => {
  await open(owner, 'devices')
  await owner.getByRole('button', { name: 'Add device' }).click()
  await owner.getByLabel('Device name').fill('guesser')
  await owner.getByRole('button', { name: 'Add', exact: true }).click()
  const guesser = await openWith(await download(owner, 'Download guesser.conf'))
  for (let i = 0; i < 5; i++) {
    expect(await statusOf(guesser, 'POST', 'login', { password: `guess ${i}` })).toBe(401)
  }
  await guesser.getByLabel('Password').fill(PASSWORD)
  await guesser.getByRole('button', { name: 'Sign in' }).click()
  await expect(guesser.getByRole('alert')).toContainText('Too many wrong passwords')
  await owner.getByRole('button', { name: 'Close' }).click()
  await owner.getByRole('button', { name: 'Sign out' }).click()
  await owner.getByLabel('Password').fill(PASSWORD)
  await owner.getByRole('button', { name: 'Sign in' }).click()
  await expect(owner.getByRole('heading', { name: 'Devices' })).toBeVisible()
})
