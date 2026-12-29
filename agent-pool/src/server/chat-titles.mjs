// What the tab of a Claude Code chat can be called now in an editor, read from the chat's transcript.

import { createReadStream } from 'node:fs';
import { stat } from 'node:fs/promises';
import { createInterface } from 'node:readline';

const NAMES = /"type":"(custom-title|ai-title|last-prompt)"/, LONGEST = 100_000;
const PROMPTS = 50, FILES = 100;
const known = new Map();         // file -> { state, titles }: transcripts are long, and asked for again and again

/** Its title: the user's own, else the last one it was given. Without one a tab shows something that was asked. */
export async function titlesOf(transcript) {
  const state = await stat(transcript).then(s => `${s.size} ${s.mtimeMs}`, () => null);
  if (!state) return [];
  if (known.get(transcript)?.state === state) return known.get(transcript).titles;
  const titles = await read(transcript);
  known.delete(transcript);
  known.set(transcript, { state, titles });
  if (known.size > FILES) known.delete(known.keys().next().value);
  return titles;
}
async function read(transcript) {
  const asked = new Set();
  let own = null, given = null;
  try {
    for await (const line of createInterface({ input: createReadStream(transcript), crlfDelay: Infinity })) {
      if (line.length > LONGEST || !NAMES.test(line)) continue;       // most lines are large results of tools
      const about = parsed(line);
      own = text(about.customTitle) ?? own;
      given = text(about.aiTitle) ?? given;
      asked.add(text(about.lastPrompt));
    }
  } catch { return []; }
  const title = own ?? given;
  return title ? [title] : [...asked].filter(Boolean).slice(-PROMPTS);
}
const text = value => typeof value === 'string' && value.trim() ? value : null;
function parsed(line) {
  try { return JSON.parse(line) || {}; } catch { return {}; }
}
