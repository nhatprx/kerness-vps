// As much of an answer as one message of Telegram takes: whole blocks, and of the first that does not fit its first items,
// rows or words.

import { cut } from './telegram-text.mjs';

const MIN_WORDS = 40;

/** The largest number up to `max` that is ok. */
function most(max, ok) {
  if (ok(max)) return max;
  let low = 0, high = max;
  while (high - low > 1) {
    const middle = Math.floor((low + high) / 2);
    if (ok(middle)) low = middle;
    else high = middle;
  }
  return low;
}
function startOfList(b, fits) {
  const put = items => ({ ...b, items });
  const n = most(b.items.length, k => fits(put(b.items.slice(0, k)))), whole = b.items.slice(0, n), next = b.items[n];
  const inside = next ? fill(next.blocks, blocks => fits(put([...whole, { ...next, blocks }]))) : [];
  const items = inside.length ? [...whole, { ...next, blocks: inside }] : whole;
  return items.length ? put(items) : null;
}
/** The start of a block, or null when not even that fits. */
function startOf(b, fits) {
  if (b.kind === 'list') return startOfList(b, fits);
  if (b.kind === 'table') {
    const n = most(b.rows.length, k => fits({ ...b, rows: b.rows.slice(0, Math.max(k, 1)) }));
    return n > 1 ? { ...b, rows: b.rows.slice(0, n) } : null;
  }
  const n = most(b.text.length, k => fits({ ...b, text: cut(b.text, k) }));
  return n >= MIN_WORDS ? { ...b, text: cut(b.text, n) } : null;
}
/** @param list blocks (telegram-blocks.mjs) @param fits (blocks) => whether there is room for them */
export function fill(list, fits) {
  const n = most(list.length, k => fits(list.slice(0, k))), whole = list.slice(0, n);
  const part = n < list.length ? startOf(list[n], b => fits([...whole, b])) : null;
  return part ? [...whole, part] : whole;
}
