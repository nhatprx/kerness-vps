// The user's other devices: entries in proxy.clientKeys (name, key, scope "inference", optional weeklyUsd).
// They are written through the engine's locked config writer in a child process (config-edit.mjs) and applied
// with /teamclaude/reload.

import { request as httpRequest } from 'node:http';
import { spawn } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { fileURLToPath } from 'node:url';
import { portOpen } from './proxy-status.mjs';

const CONFIG_EDIT = fileURLToPath(new URL('config-edit.mjs', import.meta.url));
const NAME_RE = /^[\p{L}\p{N} ._-]{1,40}$/u;

export function createDevices({ engineDir, childEnv, proxyPort, getStatus, readConfig, demo }) {
  function editConfig(op) {
    return new Promise((resolve, reject) => {
      const child = spawn(process.execPath, [CONFIG_EDIT, engineDir],
        { env: childEnv(), stdio: ['pipe', 'pipe', 'pipe'], windowsHide: true });
      let out = '', err = '';
      child.stdout.on('data', d => { out += d; });
      child.stderr.on('data', d => { err += d; });
      child.on('error', reject);
      child.on('close', code => {
        let j = null;
        try { j = JSON.parse(out); } catch { /* it ended before it could answer: stderr says why, below */ }
        if (code === 0 && j?.ok) resolve(j);
        else reject(new Error(j?.error || err.trim().split('\n').pop() || `config edit failed (${code})`));
      });
      child.stdin.end(JSON.stringify(op));
    });
  }

  /** Resolves with false when the proxy runs, but did not take over the change. */
  async function reloadProxy() {
    const port = await proxyPort();
    if (!port || !(await portOpen(port))) return;
    // VPS Control: with its key, which the proxy asks for when it does not trust the programs of this computer.
    const apiKey = (await readConfig())?.proxy?.apiKey, headers = apiKey ? { 'x-api-key': apiKey } : {};
    return new Promise(res => {
      const r = httpRequest({ host: '127.0.0.1', port, method: 'POST', path: '/teamclaude/reload', headers, timeout: 8000 }, x => {
        x.resume();
        x.on('close', () => res(x.complete && x.statusCode < 300));
      });
      r.on('error', () => res(false));
      r.on('timeout', () => {
        r.destroy();
        res(false);
      });
      r.end();
    });
  }

  async function addDevice({ name, weeklyUsd }) {
    if (demo) throw new Error('Demo mode: remote access is disabled.');
    name = String(name || '').trim();
    if (!NAME_RE.test(name)) throw new Error('Use 1–40 letters, digits, spaces, dots, dashes or underscores.');
    const limit = weeklyUsd === '' || weeklyUsd == null ? null : Number(weeklyUsd);
    if (limit != null && !(Number.isFinite(limit) && limit >= 0.01)) {
      throw new Error('The weekly limit must be at least 0.01 USD, or empty for none.');
    }
    const key = 'apd-' + randomBytes(24).toString('base64url');
    await editConfig({ op: 'add', name, key, weeklyUsd: limit });
    await reloadProxy();
    return { name, key };
  }

  async function removeDevice(name) {
    if (demo) throw new Error('Demo mode: remote access is disabled.');
    await editConfig({ op: 'remove', name: String(name || '') });
    await reloadProxy();
  }

  /** The devices with what each has used. Never their keys. */
  async function devices() {
    const cfg = await readConfig();
    const keys = Array.isArray(cfg?.proxy?.clientKeys) ? cfg.proxy.clientKeys : [];
    const st = await getStatus().catch(() => null);
    return keys.filter(k => typeof k?.name === 'string').map(k => {
      const u = st?.clients?.[k.name];
      const lim = (st?.clientLimits || []).find(x => x.name === k.name);
      return {
        name: k.name,
        createdAt: k.createdAt ?? null,
        weeklyUsd: k.weeklyUsd ?? null,
        spentUsd: lim?.spentUsd ?? null,
        requests: u?.requests ?? null,
        tokens: u ? (u.inputTokens || 0) + (u.outputTokens || 0) : null,
        lastUsed: u?.lastUsed ?? null,
      };
    });
  }

  return { editConfig, reloadProxy, addDevice, removeDevice, devices };
}
