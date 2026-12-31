import { fireEvent, screen, waitFor } from '@testing-library/react'
import { expect, test } from 'vitest'
import { StoragePage } from '../src/pages/StoragePage.tsx'
import { noCloudflare } from './samples.ts'
import { refuse, type Answers } from './server.ts'
import { alertText, button, click, dialog, held, row, start, type } from './submitting.tsx'

async function open(tab = 'Buckets', more: Answers = {}) {
  const sent = start(<StoragePage />, more)
  await screen.findByRole('table', { name: 'Buckets' })
  if (tab !== 'Buckets') click(tab)
  return sent
}
const closed = () => waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

test('a bucket is created with a number and clean websites', async () => {
  const wait = held()
  const sent = await open('Buckets', { 'POST /storage/buckets': wait.answer })
  click('Create bucket')
  type('Name', 'My Photos')
  click('Create', dialog())
  expect(sent()).toEqual([])
  type('Name', 'new-photos')
  type('Size limit, GB', '25')
  type(/^Websites/, ' https://A.example.com/ \n\nhttp://b.example.com\n')
  click('Create', dialog())
  expect(button('Create', dialog()).disabled).toBe(true)
  click('Create', dialog())
  wait.release()
  await closed()
  expect(sent()).toEqual([{ method: 'POST', path: '/storage/buckets', body: { name: 'new-photos', limitGB: 25, origins: ['https://a.example.com', 'http://b.example.com'] } }])
})

test('a changed bucket that the server refuses stays open with what was typed', async () => {
  const sent = await open('Buckets', { 'PUT /storage/buckets/photos': refuse(400, 'There is not that much room') })
  click('Change', row('photos'))
  type('Size limit, GB', '900')
  click('Save')
  expect(await alertText()).toBe('There is not that much room')
  expect(dialog('Change photos').getByLabelText<HTMLInputElement>('Size limit, GB').value).toBe('900')
  expect(sent()).toEqual([{ method: 'PUT', path: '/storage/buckets/photos', body: { limitGB: 900, origins: ['https://shop.example.com'] } }])
})

test('a bucket with files goes only after its name is typed, and its files with it', async () => {
  const sent = await open('Buckets', { 'DELETE /storage/buckets/photos': { ok: true } })
  click('Delete', row('photos'))
  const question = dialog('Delete bucket photos?')
  click('Delete', question)
  type('Type "photos" to confirm', 'empty')
  click('Delete', question)
  expect(sent()).toEqual([])
  type('Type "photos" to confirm', 'photos')
  click('Delete', question)
  await closed()
  expect(sent()).toEqual([{ method: 'DELETE', path: '/storage/buckets/photos', body: { confirm: 'photos', withFiles: true } }])
})

test('an empty bucket is deleted without asking to delete files, and a refusal is shown', async () => {
  const sent = await open('Buckets', { 'DELETE /storage/buckets/empty': refuse(409, 'It is not empty any more') })
  click('Delete', row('empty'))
  type('Type "empty" to confirm', 'empty')
  click('Delete', dialog())
  expect(await alertText()).toBe('It is not empty any more')
  dialog('Delete bucket empty?')
  expect(sent()).toEqual([{ method: 'DELETE', path: '/storage/buckets/empty', body: { confirm: 'empty', withFiles: false } }])
})

test('a new key is sent with its rights, and its secret is shown once', async () => {
  const wait = held({ id: 'GKnew', secret: 'very-secret' })
  const sent = await open('Keys', { 'POST /storage/keys': wait.answer })
  click('Create key')
  type('Name', ' api ')
  type('photos', 'write')
  type('empty', 'read')
  type('empty', '')
  click('Create', dialog())
  expect(button('Create', dialog()).disabled).toBe(true)
  wait.release()
  await screen.findByRole('dialog', { name: 'Key for api' })
  const text = dialog().getByLabelText('Settings to copy').textContent
  expect(text).toContain('AWS_ACCESS_KEY_ID=GKnew\nAWS_SECRET_ACCESS_KEY=very-secret\nS3_BUCKET=photos\n')
  expect(sent()).toEqual([{ method: 'POST', path: '/storage/keys', body: { name: 'api', rights: { photos: 'write' } } }])
  click('Close', dialog())
  await closed()
  // Opened again, the secret is gone.
  click('App settings')
  expect(dialog().getByLabelText('Settings to copy').textContent).not.toContain('very-secret')
})

test('the rights of a key are replaced, and a refusal keeps them', async () => {
  let isRefused = true
  const sent = await open('Keys', { 'PUT /storage/keys/GK123': () => isRefused ? refuse(404, 'No such bucket')() : { ok: true } })
  click('Change rights', row('shop-key'))
  type('photos', 'read')
  type('empty', '')
  click('Save')
  expect(await alertText()).toBe('No such bucket')
  isRefused = false
  click('Save')
  await closed()
  const wanted = { method: 'PUT', path: '/storage/keys/GK123', body: { rights: { photos: 'read' } } }
  expect(sent()).toEqual([wanted, wanted])
})

test('a key is deleted only after a confirmation', async () => {
  const wait = held()
  const sent = await open('Keys', { 'DELETE /storage/keys/GK123': wait.answer })
  click('Delete', row('shop-key'))
  expect(sent()).toEqual([])
  const question = dialog('Delete key shop-key?')
  click('Delete', question)
  expect(button('Delete', question).disabled).toBe(true)
  wait.release()
  await closed()
  expect(sent()).toEqual([{ method: 'DELETE', path: '/storage/keys/GK123', body: undefined }])
})

test('a project is connected and disconnected, and nothing else is offered meanwhile', async () => {
  const wait = held()
  const sent = await open('Instances', { 'PUT /projects/blog/storage': wait.answer, 'PUT /projects/shop/storage': refuse(409, 'The instance is off') })
  await screen.findByRole('table', { name: 'Instances' })
  await waitFor(() => row('blog'))
  click('Connect', row('blog'))
  expect(screen.queryByRole('button', { name: 'Disconnect' })).toBeNull()
  wait.release()
  await screen.findByText('blog can use Storage now')
  click('Disconnect', row('shop'))
  expect(await alertText()).toBe('The instance is off')
  expect(sent()).toEqual([
    { method: 'PUT', path: '/projects/blog/storage', body: { on: true } },
    { method: 'PUT', path: '/projects/shop/storage', body: { on: false } },
  ])
})

test('a public address is added as a host name', async () => {
  const wait = held()
  const sent = await open('Public', { 'PUT /storage/domains/cdn.example.com': wait.answer })
  await waitFor(() => row('files.example.com'))
  click('Add address')
  type('Domain', ' https://CDN.example.com/path ')
  click('Add', dialog())
  expect(button('Add', dialog()).disabled).toBe(true)
  wait.release()
  await closed()
  expect(sent()).toEqual([{ method: 'PUT', path: '/storage/domains/cdn.example.com', body: { takeOver: false } }])
})

test('without Cloudflare the page for it is offered instead of the form', async () => {
  await open('Public', { 'GET /cloudflare': noCloudflare })
  await waitFor(() => row('files.example.com'))
  click('Add address')
  await waitFor(() => expect(dialog().queryByLabelText('Domain')).toBeNull())
  expect(dialog().queryByRole('button', { name: 'Add' })).toBeNull()
  click('Connect Cloudflare', dialog())
  expect(location.hash).toBe('#cloudflare')
})

test('an address that cannot be set up keeps the form', async () => {
  await open('Public', { 'PUT /storage/domains/cdn.example.com': refuse(400, 'The domain is not at Cloudflare') })
  await waitFor(() => row('files.example.com'))
  click('Add address')
  type('Domain', 'cdn.example.com')
  click('Add', dialog())
  expect(await alertText()).toBe('The domain is not at Cloudflare')
  expect(dialog().getByLabelText<HTMLInputElement>('Domain').value).toBe('cdn.example.com')
  expect(button('Add', dialog()).disabled).toBe(false)
})

test('a public address is removed only after a confirmation', async () => {
  const sent = await open('Public', { 'DELETE /storage/domains/files.example.com': refuse(502, 'Cloudflare did not answer') })
  await waitFor(() => row('files.example.com'))
  fireEvent.click(row('files.example.com').getByRole('button', { name: 'Remove' }))
  expect(sent()).toEqual([])
  click('Remove', dialog('Remove files.example.com?'))
  expect(await alertText()).toBe('Cloudflare did not answer')
  dialog('Remove files.example.com?')
  expect(sent()).toEqual([{ method: 'DELETE', path: '/storage/domains/files.example.com', body: undefined }])
})
