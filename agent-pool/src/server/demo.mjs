// Demo mode (DEMO=1): fake accounts, and a simulated proxy with its status and chats.

const H = 3600_000;
const MODELS = ['claude-opus-5-5', 'claude-sonnet-5-5', 'claude-haiku-5-5', 'claude-fable-5-2'];
let current = null;          // name of the account in use

export function demoAccounts() {
  const team = { organizationType: 'claude_team', seatTier: 'team_standard' };
  return [
    { name: 'max-01@example.com', hasClaudeMax: true, priority: 0 },
    { name: 'max-02@example.com', hasClaudeMax: true, priority: 0 },
    { name: 'max-03@example.com', hasClaudeMax: true, priority: 0 },
    { name: 'max-04@example.com', hasClaudeMax: true, priority: 1, cordoned: true },
    { name: 'pro-01@example.com', hasClaudePro: true, priority: 2 },
    { name: 'pro-02@example.com', hasClaudePro: true, priority: 2, endsAt: '2027-01-15T00:00:00.000Z' },
    { name: 'pro-03@example.com', hasClaudePro: true, priority: 2, disabled: true },
    {
      name: 'team-01@example.com', ...team, orgName: 'Example Co', priority: 1,
      routing: 'socks5h://demo:***@proxy.example.com:1080',
    },
    { name: 'codex-01@example.com', type: 'oauth', provider: 'codex', priority: 0 },
    { name: 'api-1', type: 'apikey', priority: 100 },
    { name: 'max-05@example.com', hasClaudeMax: true, priority: 0 },
    { name: 'max-06@example.com', hasClaudeMax: true, priority: 1 },
    { name: 'max-07@example.com', hasClaudeMax: true, priority: 1, endsAt: '2027-02-01T00:00:00.000Z' },
    { name: 'pro-04@example.com', hasClaudePro: true, priority: 2 },
    { name: 'pro-05@example.com', hasClaudePro: true, priority: 3, cordoned: true },
    { name: 'team-02@example.com', ...team, orgName: 'Example Co', priority: 1 },
    { name: 'team-03@example.com', ...team, orgName: 'Acme Labs', priority: 2, disabled: true },
    { name: 'codex-02@example.com', type: 'oauth', provider: 'codex', priority: 0 },
    { name: 'codex-03@example.com', type: 'oauth', provider: 'codex', priority: 1 },
    { name: 'api-2', type: 'apikey', priority: 100 },
  ].map((a, i) => ({ type: 'oauth', source: 'demo', id: `demo-${i + 1}`, ...a }));
}

// Deterministic pseudo-random in [0,1) per (seed, salt), so numbers stay put between polls.
function rnd(seed, salt) {
  let h = 2166136261;
  for (const c of `${seed}:${salt}`) h = Math.imul(h ^ c.charCodeAt(0), 16777619);
  return ((h >>> 0) % 10000) / 10000;
}

/** What `switch` does to a running proxy. */
export function demoSwitch(name) { current = name; }

export function demoStatus(cfg) {
  const now = Date.now();
  const accts = cfg?.accounts || [];
  const usable = accts.filter(a => !a.disabled && !a.cordoned);
  if (!usable.some(a => a.name === current)) current = usable[0]?.name ?? null;
  const codexNow = usable.find(a => a.provider === 'codex')?.name ?? null;
  return {
    currentAccount: current,
    currentAccounts: { anthropic: current, codex: codexNow },
    sessions: { active: 7, known: 23 },
    modelFallback: [],
    accounts: accts.map((a, i) => demoRow(a, i, now)),
  };
}

function demoRow(a, i, now) {
  const off = a.disabled;
  const recent = demoRecentModels(a, now);
  return {
    name: a.name,
    status: off ? 'disabled' : i === 5 ? 'error' : 'active',
    errorReason: i === 5 ? { detail: 'Token refresh failed (demo): sign in again' } : null,
    unavailable: i === 3 ? 'cordoned' : null,
    sessions: off ? 0 : Math.floor(rnd(a.name, 's') * 4),
    usage: {
      totalRequests: Math.floor(rnd(a.name, 'r') * 4000),
      totalInputTokens: Math.floor(rnd(a.name, 'ti') * 9e6),
      totalOutputTokens: Math.floor(rnd(a.name, 'to') * 2e6),
      lastUsed: off ? null : Math.max(now - Math.floor(rnd(a.name, 'lu') * 90) * 60_000, ...Object.values(recent)),
      recentModels: recent,
    },
    quota: a.type === 'apikey' ? {} : demoQuota(a, i, now),
  };
}

function demoRecentModels(a, now) {
  const recent = {};
  if (!a.disabled && a.type !== 'apikey') {
    const n = Math.floor(rnd(a.name, 'n') * 3);
    for (let k = 0; k < n; k++) {
      const model = a.provider === 'codex' ? 'gpt-5.5-codex' : MODELS[Math.floor(rnd(a.name, 'm' + k) * MODELS.length)];
      recent[model] = now - Math.floor(rnd(a.name, 't' + k) * 14) * 60_000;
    }
  }
  if (a.name === current) recent['claude-opus-5-5'] = now - 20_000;
  return recent;
}

function demoQuota(a, i, now) {
  const drift = (now / 60_000) % 60 / 600;   // creeps up ~0.1 per hour, so the bars move a little
  const h5 = Math.min(1, rnd(a.name, 'h5') * 0.95 + (a.name === current ? drift : 0) + (i === 2 ? 0.4 : 0));
  const d7 = Math.min(1, 0.15 + rnd(a.name, 'd7') * 0.8);
  const d7Reset = now + (12 + rnd(a.name, 'r7') * 140) * H;
  return {
    unified5h: h5, unified5hReset: now + (1 + rnd(a.name, 'r5') * 4) * H,
    unified7d: d7, unified7dReset: d7Reset,
    ...(a.provider === 'codex' ? {} : { unified7dSonnet: Math.min(1, d7 * 0.7), unified7dSonnetReset: d7Reset }),
    ...(a.hasClaudeMax ? { unified7dFable: Math.min(1, rnd(a.name, 'f') * 0.9), unified7dFableReset: now + 50 * H } : {}),
    unified7dSeenAt: now - 30_000,
  };
}

export function demoChats() {
  const now = Date.now();
  return [
    {
      id: 'demo-a', agent: 'Claude', where: 'CLI', project: 'shop-api', title: 'Fix the login redirect',
      active: true, lastSeen: now - 20_000,
    },
    { id: 'demo-b', agent: 'Claude', where: 'IDE', project: 'website', title: 'Pricing page', active: true, lastSeen: now - 180_000 },
    { id: 'demo-c', agent: 'Codex', where: 'IDE', project: 'shop-api', title: '', active: false, lastSeen: now - 1500_000 },
  ];
}
