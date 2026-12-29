// The steps of setting up the tunnel, with the stand-in for cloudflared: sign in, set up, turn on, remove.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readFileSync, rmSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { remoteWorld } from './support/remote-world.mjs';
import { until } from './support/wait.mjs';

const state = world => JSON.parse(readFileSync(join(world.dir, 'remote.json'), 'utf8'));
const cert = world => join(world.dir, 'home', '.cloudflared', 'cert.pem');

test('sign-in shows the address while it waits, one step at a time, and can be cancelled', async t => {
  const world = await remoteWorld(t, { setUp: false });
  world.behave({ login: 'hang' });
  const signIn = assert.rejects(world.remote.login(), { message: 'Sign-in was cancelled.' });
  const view = await until('the address', () => world.remote.view().then(v => v.loginUrl && v));
  assert.equal(view.loginUrl, 'https://dash.cloudflare.com/argotunnel?callback=made-up');
  assert.equal(view.busy, 'signing in to Cloudflare');
  await assert.rejects(world.remote.signOut(), { message: 'Busy: signing in to Cloudflare' });
  world.remote.cancel();
  await signIn;
  const after = await world.remote.view();
  assert.deepEqual([after.busy, after.loginUrl, after.signedIn, after.error], [null, null, false, 'Sign-in was cancelled.']);
});

test('sign-in runs cloudflared in a home of its own, and is not repeated', async t => {
  const world = await remoteWorld(t, { setUp: false });
  world.behave({ login: 'fail' });
  await assert.rejects(world.remote.login(), { message: 'Sign-in did not finish. Try again.' });
  world.behave({});
  await world.remote.login();
  await world.remote.login();
  assert.equal((await world.remote.view()).signedIn, true);
  assert.equal(world.calls().length, 2);
  assert.deepEqual([world.calls()[0].home, world.calls()[0].godebug], [join(world.dir, 'home'), 'netdns=cgo']);
  assert(!existsSync(join(world.home, '.cloudflared')), 'the user folder is not touched');
});

test('setting up wants a full host name and a sign-in', async t => {
  const world = await remoteWorld(t, { setUp: false });
  for (const bad of ['', 'pool', 'a b.example.com', '-a.example.com', 'pool.example.com:8443', undefined]) {
    await assert.rejects(world.remote.setup(bad), { message: 'Enter a full host name, for example pool.example.com.' }, String(bad));
  }
  await assert.rejects(world.remote.setup('pool.example.com'), { message: 'Sign in to Cloudflare first.' });
  await assert.rejects(world.remote.enable(true), { message: 'Set up the tunnel first.' });
  assert.equal(world.calls().length, 0);
});

test('setting up creates the tunnel once and keeps the name cloudflared added', async t => {
  const world = await remoteWorld(t, { setUp: false });
  await world.remote.login();
  await world.remote.setup('  HTTPS://Pool.Example.com/some/path ');
  assert.equal(world.remote.summary().hostname, 'pool.example.com');
  const saved = state(world);
  assert.deepEqual([saved.enabled, saved.tunnelId], [false, 'tunnel-1']);
  assert.match(saved.tunnelName, /^agent-pool-[0-9a-f]{6}$/);
  // Windows has no file modes: there the folder of the app is the user's own.
  const files = process.platform === 'win32' ? [] : ['remote.json', 'tunnel.json'];
  for (const file of files) assert.equal(statSync(join(world.dir, file)).mode & 0o777, 0o600, file);
  world.behave({ added: 'pool.example.com.Other.Example' });
  await world.remote.setup('pool.example.com');
  assert.equal(world.remote.summary().hostname, 'pool.example.com.other.example');
  assert.equal(world.calls().filter(c => c.args.includes('create')).length, 1);
});

test('a tunnel or a DNS record that cannot be made says so', async t => {
  const world = await remoteWorld(t, { setUp: false });
  await world.remote.login();
  world.behave({ create: 'fail' });
  await assert.rejects(world.remote.setup('pool.example.com'), { message: 'Could not create the tunnel; see the log.' });
  world.behave({ route: 'exists' });
  await assert.rejects(world.remote.setup('pool.example.com'), /^Error: pool\.example\.com already has a DNS record/);
  world.behave({ route: 'fail' });
  await assert.rejects(world.remote.setup('pool.example.com'), { message: 'Could not add the DNS record; see the log.' });
  assert.equal(world.remote.summary().hostname, null);
  assert.match((await world.remote.view()).log, /zone not found/);
});

test('turned on it connects, is on again after a restart, and close stops cloudflared', async t => {
  const world = await remoteWorld(t);
  await world.remote.enable(true);
  await until('connected', () => world.remote.summary().connected);
  assert.deepEqual(world.remote.summary(), { enabled: true, hostname: 'pool.example.com', connected: true, running: true, error: null });
  const [run] = world.calls();
  assert.deepEqual(run.args.slice(0, 4), ['tunnel', '--no-autoupdate', 'run', '--credentials-file']);
  assert.match(run.args[run.args.indexOf('--url') + 1], /^http:\/\/127\.0\.0\.1:\d+$/);
  world.remote.close();
  await until('stopped', () => !world.remote.summary().running);
  const again = world.make();
  t.after(() => again.close());
  await again.init();
  await until('connected again', () => again.summary().connected);
});

test('cloudflared that ends is started again after a while', { timeout: 40_000 }, async t => {
  const world = await remoteWorld(t);
  world.behave({ run: 'exit' });
  await world.remote.enable(true);
  await until('the failure', () => world.remote.summary().error);
  assert.equal(world.remote.summary().error, 'cloudflared exited (3); retrying in 10 seconds.');
  assert.equal(world.remote.summary().running, false);
  world.behave({});
  await until('connected', () => world.remote.summary().connected, 20_000);
  assert.equal(world.remote.summary().error, null);
});

test('a tunnel without its credentials is not run', async t => {
  const world = await remoteWorld(t);
  rmSync(join(world.dir, 'tunnel.json'));
  await world.remote.enable(true);
  assert.deepEqual([world.remote.summary().error, world.remote.summary().running], ['The tunnel is not set up.', false]);
});

test('removing the tunnel deletes it, then signing out is possible', async t => {
  const world = await remoteWorld(t);
  await assert.rejects(world.remote.signOut(), { message: 'Remove the tunnel first.' });
  await world.remote.enable(true);
  await world.remote.removeTunnel();
  assert.deepEqual(state(world), { enabled: false, hostname: null, tunnelId: null, tunnelName: null });
  assert(!existsSync(join(world.dir, 'tunnel.json')));
  assert(world.calls().some(c => c.args.includes('cleanup')) && world.calls().some(c => c.args.includes('delete')));
  assert.match((await world.remote.view()).log, /the DNS record for pool\.example\.com stays in Cloudflare/);
  await world.remote.signOut();
  assert(!existsSync(cert(world)));
});

test('a tunnel that Cloudflare would not delete is forgotten all the same', async t => {
  const world = await remoteWorld(t);
  world.behave({ delete: 'fail' });
  await world.remote.removeTunnel();
  assert.equal(state(world).tunnelId, null);
  assert.match((await world.remote.view()).log, /could not be deleted in Cloudflare/);
});
