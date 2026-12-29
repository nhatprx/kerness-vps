// Numbers, times and sizes as short text.

const MINUTE = 60000;

// A share from 0 to 1 as a percentage with one decimal.
export const pct = v => (v == null ? null : Math.round(v * 1000) / 10);

export function fmtNum(n) {
  if (n >= 1e9) return (n / 1e9).toFixed(1) + 'B';
  if (n >= 1e6) return (n / 1e6).toFixed(1) + 'M';
  if (n >= 1e3) return (n / 1e3).toFixed(1) + 'k';
  return String(n ?? 0);
}

export function fmtSize(text) {
  const n = new Blob([text]).size;
  return n < 1024 ? `${n} B` : `${(n / 1024).toFixed(1)} KB`;
}

// Time left: "3d 4h", "2h 10m", "12m".
function fmtLeft(minutes) {
  const day = Math.floor(minutes / 1440), h = Math.floor((minutes % 1440) / 60), m = minutes % 60;
  if (day) return `${day}d ${h}h`;
  return h ? `${h}h ${m}m` : `${m}m`;
}
export function fmtIn(ms) {
  if (!ms) return '';
  const minutes = Math.round((ms - Date.now()) / MINUTE);
  return minutes <= 0 ? 'reset' : `resets in ${fmtLeft(minutes)}`;
}

export function fmtAgo(ms) {
  if (!ms) return '';
  const d = Math.round((Date.now() - ms) / MINUTE);
  if (d < 1) return 'just now';
  if (d < 60) return `${d}m ago`;
  return d < 1440 ? `${Math.round(d / 60)}h ago` : `${Math.round(d / 1440)}d ago`;
}

export const hhmm = t => new Date(t).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hour12: false });

// An end date is stored as that day's local midnight, so it is shown in local time too.
export function localDay(t) {
  const d = new Date(t ?? NaN);
  if (isNaN(d)) return null;
  const two = n => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())}`;
}

const ANSI_STYLE = /\x1b\[[0-9;?]*[ -/]*[@-~]/g;
const ANSI_TITLE = /\x1b\][^\x07]*(\x07|\x1b\\)/g;
export const stripAnsi = text => text.replace(ANSI_STYLE, '').replace(ANSI_TITLE, '');
