// Global rules: one set of instructions for every agent that goes through the pool.
//
// The rules are Markdown files the user picks. Their contents are copied into data/rules.json as
// { files: [{ name, text }], text }, where `text` is all of them joined. The proxy reads `text`
// (engine/src/pool-rules.js) and adds it to every request, so the rules hold for any agent on any
// machine using the pool, at once. Up to 0.2.1 there was only `text`; it shows as one file, rules.md.
//
// Versions up to 0.1.3 wrote the rules into ~/.claude/CLAUDE.md and ~/.codex/AGENTS.md instead. Saving
// removes that block, so agents do not get the rules twice; the rest of those files is left alone.

import { readFile, writeFile, mkdir, rename, stat, realpath } from 'node:fs/promises';
import { homedir } from 'node:os';
import { join } from 'node:path';

const BLOCK = /\n*<!-- agent-pool:rules:start[^\n]*-->\n[\s\S]*?\n<!-- agent-pool:rules:end -->\n?/;
const OLD_FILES = {
  claude: () => join(process.env.CLAUDE_CONFIG_DIR || join(homedir(), '.claude'), 'CLAUDE.md'),
  codex: () => join(process.env.CODEX_HOME || join(homedir(), '.codex'), 'AGENTS.md'),
};
const MAX_RULES = 64 * 1024;

const MAX_FILES = 50;

const normalize = t => String(t ?? '').replace(/^\uFEFF/, '').replace(/\r\n/g, '\n').trim();
const cleanName = n => String(n ?? '').split(/[\\/]/).pop().replace(/[\x00-\x1f"<>]/g, '').trim().slice(0, 120);

// One file goes in as it is; several are each marked with their name, so their headings do not run together.
const joinFiles = files => files.length === 1 ? files[0].text
  : files.map(f => `<file name="${f.name}">\n${f.text}\n</file>`).join('\n\n');

function checkFiles(input) {
  if (!Array.isArray(input)) throw new Error('No rule files given.');
  if (input.length > MAX_FILES) throw new Error(`Too many rule files (${MAX_FILES} at most).`);
  const byName = new Map();   // the same name again replaces the earlier file
  for (const f of input) {
    const name = cleanName(f?.name), text = normalize(f?.text);
    if (!name) throw new Error('A rule file has no name.');
    if (text.includes('\0')) throw new Error(`${name} is not a text file.`);
    if (!text) throw new Error(`${name} is empty.`);
    byName.set(name, { name, text });
  }
  return [...byName.values()];
}

async function atomicWrite(p, text, mode = 0o600) {
  const tmp = `${p}.agent-pool-${process.pid}.tmp`;
  await writeFile(tmp, text, { mode });
  await rename(tmp, p);
}

export const rulesFile = dataDir => join(dataDir, 'rules.json');

export function createRules({ dataDir, readOnly = false }) {
  const store = rulesFile(dataDir);

  async function removeOldBlocks() {
    for (const [id, file] of Object.entries(OLD_FILES)) {
      let path, before;
      try {
        path = await realpath(file());
        before = await readFile(path, 'utf8');
      } catch { continue; }
      if (!BLOCK.test(before)) continue;
      const dir = join(dataDir, 'rules-backups');
      await mkdir(dir, { recursive: true });
      await writeFile(join(dir, `${id}-${new Date().toISOString().replace(/[:.]/g, '-')}.md`), before);
      const rest = before.replace(BLOCK, '\n').trim();
      await atomicWrite(path, rest ? rest + '\n' : '', (await stat(path)).mode & 0o777);
    }
  }

  async function get() {
    try {
      const j = JSON.parse(await readFile(store, 'utf8')), text = normalize(j.text);
      const files = Array.isArray(j.files) ? j.files : text ? [{ name: 'rules.md', text }] : [];
      return { files, maxBytes: MAX_RULES, updatedAt: j.updatedAt ?? null, readOnly };
    } catch { return { files: [], maxBytes: MAX_RULES, updatedAt: null, readOnly }; }
  }

  return {
    get,
    async save({ files: input }) {
      if (readOnly) throw new Error('Rules are disabled in demo mode.');
      const files = checkFiles(input), body = files.length ? joinFiles(files) : '';
      const size = Buffer.byteLength(body);
      if (size > MAX_RULES) {
        throw new Error(`The rule files are ${Math.ceil(size / 1024)} KB together; `
          + `${MAX_RULES / 1024} KB at most, since they go with every request.`);
      }
      await mkdir(dataDir, { recursive: true });
      await atomicWrite(store, JSON.stringify({ files, text: body, updatedAt: new Date().toISOString() }, null, 2) + '\n');
      await removeOldBlocks();
      return get();
    },
  };
}
