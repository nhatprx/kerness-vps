// Edits proxy.clientKeys and account order through the engine's locked, secret-aware config writer, so a running proxy's own
// writes (token refreshes) are never lost. Run as a child of the UI server with TEAMCLAUDE_CONFIG set; it reads
// one operation as JSON on stdin (keys stay off the command line) and prints { ok } or { ok: false, error }.
//   { op: 'add', name, key, weeklyUsd|null }   { op: 'remove', name }
//   { op: 'order', accounts: [{ index, name }, ...] }  top first: the account at position i gets priority i
//   { op: 'priorities', byId: { id: priority|null } }   sets these accounts' priorities (null = none)
//   { op: 'close', port }   VPS Control: only this computer reaches the proxy, on this port, and only with a key
//   { op: 'stop', mode: 'off'|'all'|'any', accounts: [id, ...] }   engine/src/stop-guard.js

import { randomBytes } from 'node:crypto';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

const engineDir = process.argv[2];
let input = '';
for await (const chunk of process.stdin) input += chunk;

try {
  const op = JSON.parse(input);
  const { atomicConfigUpdate } = await import(pathToFileURL(join(engineDir, 'src', 'config.js')).href);
  await atomicConfigUpdate(cfg => {
    if (op.op === 'order') {
      const accts = Array.isArray(cfg.accounts) ? cfg.accounts : [];
      const list = Array.isArray(op.accounts) ? op.accounts : [];
      const seen = new Set(list.map(x => x?.index));
      // The page sends every account, as it saw them; refuse if the file has changed since (added, removed, renamed).
      if (list.length !== accts.length || seen.size !== accts.length
        || list.some(x => !Number.isInteger(x?.index) || accts[x.index]?.name !== x.name)) {
        throw new Error('The account list changed in the meantime. Reload and try again.');
      }
      list.forEach((x, i) => { accts[x.index].priority = i; });
      return;
    }
    if (op.op === 'priorities') {
      for (const a of cfg.accounts || []) {
        if (!Object.hasOwn(op.byId || {}, a.id)) continue;
        if (op.byId[a.id] == null) delete a.priority; else a.priority = op.byId[a.id];
      }
      return;
    }
    if (op.op === 'stop') {
      if (op.mode === 'off') { delete cfg.stopWhenOut; return; }
      if (op.mode !== 'all' && op.mode !== 'any') throw new Error('Unknown stop mode.');
      const known = new Set((cfg.accounts || []).map(a => a.id));
      const accounts = [...new Set(Array.isArray(op.accounts) ? op.accounts : [])].filter(id => known.has(id));
      if (!accounts.length) throw new Error('Choose at least one account to stop on.');
      cfg.stopWhenOut = { mode: op.mode, accounts };
      return;
    }
    cfg.proxy ||= {};
    if (op.op === 'close') {
      Object.assign(cfg.proxy, { trustLoopback: false, port: op.port });
      delete cfg.proxy.host;
      cfg.proxy.apiKey ||= 'tc-' + randomBytes(24).toString('base64url');       // without any key it would ask for none
      return;
    }
    const keys = Array.isArray(cfg.proxy.clientKeys) ? cfg.proxy.clientKeys : [];
    if (op.op === 'add') {
      if (keys.some(k => k?.name === op.name)) throw new Error(`A device named "${op.name}" already exists.`);
      const entry = { name: op.name, key: op.key, scope: 'inference', createdAt: new Date().toISOString() };
      if (op.weeklyUsd != null) entry.weeklyUsd = op.weeklyUsd;
      cfg.proxy.clientKeys = [...keys, entry];
    } else if (op.op === 'remove') {
      if (!keys.some(k => k?.name === op.name)) throw new Error(`No device named "${op.name}".`);
      cfg.proxy.clientKeys = keys.filter(k => k?.name !== op.name);
    } else {
      throw new Error('unknown operation');
    }
  });
  process.stdout.write(JSON.stringify({ ok: true }));
} catch (e) {
  process.stdout.write(JSON.stringify({ ok: false, error: e.message }));
  process.exitCode = 1;
}
