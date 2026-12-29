// The accounts of the engine's config and their quota, as the page shows them. No tokens leave here.

import { attempt } from './engine.mjs';
import { readConfig, savedQuota } from './pool-config.mjs';

function maskUrl(u) {
  if (typeof u !== 'string') return u ?? null;
  return u.replace(/\/\/([^:@/]+):([^@/]+)@/, '//$1:***@');
}

function tierOf(a) {
  if (a.hasClaudeMax) return 'Max';
  if (a.hasClaudePro) return 'Pro';
  if (a.longLived) return 'long-lived';
  if (a.organizationType === 'claude_team') return 'Team';
  if (a.organizationType === 'claude_enterprise') return 'Enterprise';
  return a.type === 'apikey' ? 'API key' : null;
}

// Quota fractions (0..1) and reset times (epoch ms) for one account, from a live
// status row or a saved state entry; both carry the same `quota` object.
function quotaView(q) {
  if (!q || typeof q !== 'object') return null;
  const ms = v => (v == null ? null : Number(v) < 1e12 ? Number(v) * 1000 : Number(v));
  const num = v => (typeof v === 'number' && Number.isFinite(v) ? v : null);
  const out = {
    h5: num(q.unified5h), h5Reset: ms(q.unified5hReset), h5At: ms(q.unified5hSeenAt),
    d7: num(q.unified7d), d7Reset: ms(q.unified7dReset), d7At: ms(q.unified7dSeenAt),
    sonnet: num(q.unified7dSonnet), sonnetReset: ms(q.unified7dSonnetReset), sonnetAt: ms(q.unified7dSonnetSeenAt),
    fable: num(q.unified7dFable), fableReset: ms(q.unified7dFableReset), fableAt: ms(q.unified7dFableSeenAt),
    seenAt: ms(q.unified7dSeenAt ?? q.unified5hSeenAt ?? q.unifiedStatusSeenAt),
  };
  return Object.values(out).some(v => v != null) ? out : null;
}

/** Names of the accounts in use, one per provider. */
export const currentNames = status =>
  [...new Set([status?.currentAccount, ...Object.values(status?.currentAccounts || {})].filter(Boolean))];

/**
 * What the proxy says about account `a`. Told by the id: a Claude and a Codex account may share a name.
 * An engine that gives no ids (demo mode) is asked by name.
 */
const rowOf = (rows, a) => rows.find(r => r.id && r.id === a.id) ?? rows.find(r => !r.id && r.name === a.name);

/** Which rows of the status are in use, one per provider: Claude and Codex requests run side by side. */
function rowsInUse(status) {
  const rows = status?.accounts || [], at = Object.values(status?.currentIndexes || {}).filter(i => i != null);
  if (at.length) return new Set(at.map(i => rows[i]));
  const names = currentNames(status);
  return new Set(rows.filter(r => names.includes(r.name)));
}

/** The providers whose requests are stopped by the user's stop rule. */
export const stoppedProviders = status =>
  Object.entries(status?.stopped || {}).filter(([, v]) => v).map(([provider, v]) => ({ provider, ...v }));

function accountRow(a, index, providerOf) {
  return {
    index,
    id: a.id ?? null,
    name: a.name,
    email: a.email ?? null,
    type: a.type ?? null,
    provider: attempt(() => providerOf(a), a.provider ?? null),
    tier: tierOf(a),
    mirrored: a.source === 'agent-pool-mirror' && !a.accessToken && !a.apiKey,
    priority: a.priority ?? 0,
    disabled: !!a.disabled,
    cordoned: !!a.cordoned,
    endsAt: a.endsAt ?? null,
    routing: maskUrl(a.routing),
  };
}

function liveView(row, active, recentModelLabels) {
  const u = row.usage || {};
  return {
    active,
    status: row.status ?? null,
    unavailable: row.unavailable ?? null,
    error: row.errorReason?.detail ?? (row.notRenewed ? `Its sign-in has expired and could not be renewed: ${row.notRenewed}.` : null),
    sessions: row.sessions ?? 0,
    requests: u.totalRequests ?? 0,
    tokens: (u.totalInputTokens || 0) + (u.totalOutputTokens || 0) + (u.totalCacheReadTokens || 0) + (u.totalCacheCreationTokens || 0),
    lastUsed: u.lastUsed ?? null,
    rateLimitedUntil: row.rateLimitedUntil ?? null,
    recentModels: attempt(() => recentModelLabels(u, Date.now()), []),
  };
}

/** @param engine from loadEngine() */
export function createAccountViews({ providerOf, recentModelLabels }) {
  /** Shown top to bottom in rotation order: lower priority first, config order among equals. */
  async function accounts() {
    const list = ((await readConfig())?.accounts || []).map((a, i) => accountRow(a, i, providerOf));
    return list.sort((x, y) => x.priority - y.priority || x.index - y.index);
  }

  return {
    /** The accounts with what the proxy says about them, or the quota it last saved. */
    async withLive(status) {
      const list = await accounts(), rows = status?.accounts || [];
      const saved = rows.length ? [] : await savedQuota();
      const inUse = rowsInUse(status);
      return list.map(a => {
        const row = rowOf(rows, a), st = row ? null : rowOf(saved, a);
        return {
          ...a,
          live: row ? liveView(row, inUse.has(row), recentModelLabels) : null,
          quota: quotaView(row?.quota ?? st?.quota),
          quotaSource: row ? 'live' : st?.quota ? 'saved' : null,
        };
      });
    },
  };
}
