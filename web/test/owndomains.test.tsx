import { fireEvent, render, screen, within } from '@testing-library/react'
import { expect, test } from 'vitest'
import { Shell } from '../src/app/Shell.tsx'
import { InstancesPage } from '../src/pages/InstancesPage.tsx'
import { MyCloudflarePage } from '../src/pages/MyCloudflarePage.tsx'
import { DevelopersDomains, OwnDomains } from '../src/pages/OwnDomains.tsx'
import type { MyCloudflare, OwnDomain } from '../src/types.ts'
import { ToastProvider } from '../src/ui/toast.tsx'
import { alerted, button, click, dialog, open, row, type } from './owner.tsx'
import { answers, developer, myCloudflare, ownProjects } from './samples.ts'
import { refuse, serve } from './server.ts'

const none: MyCloudflare = { ...myCloudflare, isConnected: false, since: 0, zones: [], domains: [] }
const page = (state: MyCloudflare, more = {}) => open(<MyCloudflarePage />, { 'GET /my/cloudflare': state, ...more })
const part = (state: MyCloudflare, more = {}) => open(<OwnDomains project="api" />, { 'GET /my/cloudflare': state, ...more })

test('a developer connects, and hears first who could read the token', async () => {
  const changes = page(none, { 'POST /my/cloudflare': myCloudflare })
  await screen.findByText(/whoever owns the VPS could read it/)
  screen.getByText(/right for tunnels is always for the whole account/)
  expect(screen.getByRole('link', { name: 'Open the page at Cloudflare' })).toHaveProperty('href', none.userTokenPage)
  type('API token', '  secret ')
  click('Connect')
  await screen.findByText('Cloudflare is connected')
  expect(changes()).toEqual([{ method: 'POST', path: '/my/cloudflare', body: { token: 'secret' } }])
})

test('a token that Cloudflare refuses is said, and stays in the form', async () => {
  page(none, { 'POST /my/cloudflare': refuse(400, 'The token has not all rights') })
  await screen.findByLabelText('API token')
  type('API token', 'secret')
  click('Connect')
  expect(await alerted()).toContain('The token has not all rights')
  expect(screen.getByLabelText<HTMLInputElement>('API token').value).toBe('secret')
})

test('shows the domains and names, and what is wrong with them', async () => {
  page({ ...myCloudflare, error: 'Cloudflare does not accept the token any more', leaving: ['old.dana.dev'] })
  await screen.findByText('Cloudflare does not accept the token any more')
  screen.getByText(/keeps trying: old\.dana\.dev/)
  screen.getByText('Needs attention')
  const names = within(screen.getByRole('table', { name: 'Names of your instances' }))
  names.getByText('Not working')
  names.getByText(/already used for something else/)
  expect((await row('late.dev')).textContent).toContain('Not active: pending')
})

test('disconnecting names what stops, asks for it in writing, and tells what is left', async () => {
  const changes = page(myCloudflare, { 'DELETE /my/cloudflare': { left: 'Still there: dana.dev' } })
  await screen.findByText('Your Cloudflare account')
  click('Disconnect')
  const asked = await dialog('Disconnect Cloudflare?')
  within(asked).getByText('shop.dana.dev')
  expect(button('Disconnect', asked).disabled).toBe(true)
  type('Type "disconnect" to confirm', 'disconnect')
  click('Disconnect', asked)
  await screen.findByText(/Still there: dana\.dev/)
  expect(changes()).toEqual([{ method: 'DELETE', path: '/my/cloudflare', body: { removeDomains: true } }])
})

test('gives a project a name below a domain, and the domain itself', async () => {
  const changes = part(myCloudflare, { 'PUT /projects/api/own-domains/shop.dana.org': {}, 'PUT /projects/api/own-domains/dana.org': {} })
  const zones = await screen.findByLabelText<HTMLSelectElement>('Domain')
  expect([...zones.options].map(({ value }) => value)).toEqual(['dana.dev', 'dana.org'])
  type('Domain', 'dana.org')
  expect(button('Add dana.org').disabled).toBe(true)
  type('Port', '3000')
  type('Name', ' Shop ')
  click('Add shop.dana.org')
  await screen.findByText(/shop\.dana\.org is set up/)
  type('Port', '8080')
  click('Add dana.org')
  await screen.findByText(/^dana\.org is set up/)
  expect(changes().map(({ path, body }) => [path, body])).toEqual([
    ['/projects/api/own-domains/shop.dana.org', { port: 3000 }], ['/projects/api/own-domains/dana.org', { port: 8080 }]])
})

test('Enter adds the name, and does not send a form around it', async () => {
  const changes = part(myCloudflare, { 'PUT /projects/api/own-domains/dana.dev': {} })
  await screen.findByLabelText('Domain')
  type('Port', '70000')
  expect(fireEvent.keyDown(screen.getByLabelText('Port'), { key: 'Enter' })).toBe(false)
  type('Port', '80')
  fireEvent.keyDown(screen.getByLabelText('Port'), { key: 'Enter' })
  await screen.findByText(/dana\.dev is set up/)
  expect(changes()).toHaveLength(1)
})

test('shows only the names of this instance, and removes one', async () => {
  const changes = part(myCloudflare, { 'DELETE /projects/api/own-domains/dana.dev': {} })
  expect(within(await screen.findByRole('list', { name: 'Names of this instance' })).getAllByRole('listitem')).toHaveLength(1)
  click('Remove dana.dev')
  await screen.findByText('dana.dev is removed')
  expect(changes()).toHaveLength(1)
})

test('without a connection it leads to the page, and without a domain it says so', async () => {
  location.hash = 'instances'
  part(none)
  await screen.findByText(/Connect your Cloudflare account first/)
  expect(screen.queryByLabelText('Port')).toBeNull()
  click('Connect Cloudflare')
  expect(location.hash).toBe('#cloudflare')
})

test('a token without an active domain', async () => {
  part({ ...myCloudflare, domains: [], zones: [{ name: 'late.dev', account: 'Dana', status: 'pending' }] })
  await screen.findByText(/no active domain that your token can use/)
})

const given: OwnDomain[] = [{ name: 'dana.dev', project: 'api', port: 3000, state: 'connected', error: '' }]

test('the owner sees the names of a developer, and can only remove them', async () => {
  const changes = open(<DevelopersDomains project="api" />, { 'GET /own-domains': given, 'DELETE /projects/api/own-domains/dana.dev': {} })
  await screen.findByText(/Only they can add some/)
  expect(screen.queryByRole('textbox')).toBeNull()
  click('Remove dana.dev')
  await screen.findByText('dana.dev is removed')
  expect(changes()).toHaveLength(1)
})

test('a developer gets Domains for their own project, not for one that is shared', async () => {
  open(<InstancesPage me={developer} />, { 'GET /projects': ownProjects, 'GET /own-domains': given })
  await screen.findByRole('link', { name: /dana\.dev/ })
  // The menus are always in the page, and only hidden.
  const own = screen.getAllByText('Domains', { selector: 'button' })
  expect(own).toHaveLength(1)
  expect(own[0]!.closest('tr')!.textContent).toMatch(/^api/)
  fireEvent.click(own[0]!)
  expect(location.hash).toBe('#projects/api/domains')
})

test('the page is in the menu of a developer', async () => {
  location.hash = 'cloudflare'
  serve({ ...answers, 'GET /me': developer })
  render(<ToastProvider><Shell me={developer} onSignOut={() => {}} /></ToastProvider>)
  await screen.findByText('Your Cloudflare account')
})

test('a new name is no link before it works, and says what is missing', async () => {
  const [one] = myCloudflare.domains
  part({ ...myCloudflare, domains: [{ ...one!, state: 'connecting', progress: { state: 'late', problem: 'Cloudflare has no certificate for it yet' } }] })
  await screen.findByText(/Cloudflare has no certificate for it yet/)
  expect(screen.queryByRole('link', { name: /dana\.dev/ })).toBeNull()
})

test('nobody waits for the name of a project that is off', async () => {
  const [one] = myCloudflare.domains
  part({ ...myCloudflare, domains: [{ ...one!, state: 'off', progress: { state: 'creating' } }] })
  await screen.findByText(/Instance is off/)
  expect(screen.queryByText(/This usually takes less than a minute/)).toBeNull()
  expect(screen.queryByRole('link', { name: /dana\.dev/ })).toBeNull()
})
