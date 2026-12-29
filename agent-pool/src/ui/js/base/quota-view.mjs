// How the quota and the health of an account are shown.

import { esc } from './dom.mjs';
import { state } from './pool-state.mjs';
import { fmtIn, pct } from './text-format.mjs';

function level(v) {
  if (v == null) return '';
  const threshold = (state?.settings?.threshold ?? 98) / 100;
  if (v >= threshold) return 'bad';
  return v >= 0.75 ? 'warn' : '';
}
export function bar(v) {
  const width = v == null ? 0 : Math.min(100, v * 100);
  return `<div class="bar${v == null ? ' none' : ''}"><i class="${level(v)}" style="width:${width}%"></i></div>`;
}
export const pctText = v => (v == null ? '—' : `${pct(v)}%`);

// One quota window: its name, how much is used, when it resets.
export function quotaBlock(label, v, reset) {
  const note = pctText(v) + (reset ? ` · ${fmtIn(reset)}` : '');
  return `<div class="qbig"><div class="lbl"><span>${label}</span><span>${note}</span></div>${bar(v)}</div>`;
}

// Time left, short; the full date goes in the tooltip.
const FULL_DATE = { weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', hour12: false };
export function resetCell(ms) {
  if (!ms) return '<span class="rst"></span>';
  const at = new Date(ms).toLocaleString([], FULL_DATE);
  const left = ms <= Date.now() ? 'now' : fmtIn(ms).replace('resets in ', '');
  return `<span class="rst" title="Resets ${esc(at)}">${left}</span>`;
}

export function health(a) {
  if (a.disabled) return { cls: '', text: 'Disabled' };
  if (a.live?.status === 'error' || a.live?.error) return { cls: 'bad', text: 'Error' };
  if (a.mirrored) return { cls: 'warn', text: 'No token' };
  if (a.live?.unavailable) return { cls: 'warn', text: 'Paused' };
  if (a.live) return { cls: 'ok', text: a.live.active ? 'In use' : 'Ready' };
  return { cls: '', text: 'Proxy off' };
}
export const modelChips = a => (a.live?.recentModels || []).map(m => `<span class="mchip">${esc(m)}</span>`).join('');
export const providerName = a => (a.provider === 'codex' ? 'Codex' : 'Claude');
