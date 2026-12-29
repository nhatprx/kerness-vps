// The activity chart: requests per minute over the last hour, one line, read with the pointer or the arrow keys.

import { $ } from '../base/dom.mjs';
import { state } from '../base/pool-state.mjs';
import { fmtNum, hhmm } from '../base/text-format.mjs';

const MINUTE = 60000;
let shown = null, pointed = null;   // the plotted data; the minute under the pointer

// The next round, even number, so that half of it is a whole number too.
function niceMax(v) {
  if (v <= 2) return 2;
  const p = 10 ** Math.floor(Math.log10(v));
  return p * [1, 2, 4, 6, 8, 10].find(k => k * p >= v && (k * p) % 2 === 0);
}

// Stretches of minutes that have data. A minute without breaks the line.
function stretches(values) {
  const all = [[]];
  values.forEach((n, i) => {
    if (n == null) all.push([]);
    else all.at(-1).push(i);
  });
  return all.filter(minutes => minutes.length);
}
function drawLine(values, max) {
  const x = i => (i / (values.length - 1) * 100).toFixed(2), y = n => (100 - n / max * 100).toFixed(2);
  let line = '';
  for (const minutes of stretches(values)) {
    const points = minutes.map(i => `${x(i)} ${y(values[i])}`).join('L');
    line += `M${points}${minutes.length === 1 ? 'h0' : ''}`;
  }
  $('#actLine').setAttribute('d', line);
}
function drawEnd(value, max) {
  const dot = $('#actEnd');
  dot.hidden = value == null;
  if (value == null) return;
  dot.style.left = '100%';
  dot.style.top = `${100 - value / max * 100}%`;
}
function spoken(known, latest) {
  if (!known.length) return 'Requests per minute: no data yet';
  const total = known.reduce((a, b) => a + b, 0);
  return `Requests per minute over the last hour: latest ${latest ?? 'no data'}, highest ${Math.max(...known)}, total ${total}`;
}

export function drawActivity() {
  const data = state.activity;
  if (!data) return;
  const values = data.perMinute, known = values.filter(v => v != null), last = values.length - 1;
  const max = niceMax(Math.max(0, ...known));
  shown = { ...data, max };
  drawLine(values, max);
  drawEnd(values[last], max);
  $('#actMax').textContent = fmtNum(max);
  $('#actMid').textContent = fmtNum(max / 2);
  $('#actX0').textContent = hhmm(data.start);
  $('#actX1').textContent = hhmm(data.start + 30 * MINUTE);
  $('#actX2').textContent = hhmm(data.start + last * MINUTE);
  $('#actSub').textContent = `requests per minute, last hour${state.demo ? ' (simulated)' : ''}`;
  $('#actEmpty').hidden = known.length > 0;
  $('#actEmpty').textContent = state.up ? 'Collecting data. The first point shows within a minute.' : 'The proxy is off.';
  $('#actChart').setAttribute('aria-label', spoken(known, values[last]));
  point(pointed);
}

// Shows the value of one minute, or none.
function point(i) {
  pointed = i;
  const n = i == null || !shown ? null : shown.perMinute[i], tip = $('#actTip');
  for (const el of [$('#actCross'), $('#actDot'), tip]) el.hidden = n == null;
  if (n == null) return;
  const x = i / (shown.perMinute.length - 1) * 100;
  $('#actCross').style.left = `${x}%`;
  $('#actDot').style.left = `${x}%`;
  $('#actDot').style.top = `${100 - n / shown.max * 100}%`;
  tip.querySelector('b').textContent = n.toLocaleString('en-US');
  tip.querySelector('span').textContent = `req/min at ${hhmm(shown.start + i * MINUTE)}`;
  // Beside the crosshair, on the side with room.
  tip.style.left = x < 50 ? `calc(${x}% + 10px)` : 'auto';
  tip.style.right = x < 50 ? 'auto' : `calc(${100 - x}% + 10px)`;
}
function pointWithin(i) {
  point(Math.max(0, Math.min(shown.perMinute.length - 1, i)));
}

const chart = $('#actChart');
chart.addEventListener('pointermove', e => {
  if (!shown) return;
  const r = chart.getBoundingClientRect();
  pointWithin(Math.round((e.clientX - r.left) / r.width * (shown.perMinute.length - 1)));
});
chart.addEventListener('pointerleave', () => point(null));
chart.addEventListener('blur', () => point(null));
chart.addEventListener('keydown', e => {
  const step = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
  if (!step || !shown) return;
  e.preventDefault();
  pointWithin((pointed ?? shown.perMinute.length) + step);
});
