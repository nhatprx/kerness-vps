// What Claude Code has written down: its transcripts, and a run in print mode that makes one.
import { spawn } from 'node:child_process';
import { appendFileSync, existsSync, readdirSync, readFileSync } from 'node:fs';
import { randomUUID } from 'node:crypto';
import { join } from 'node:path';
import { track } from './cleanup.mjs';
import { CLAUDE } from './claude-program.mjs';

function transcripts(config) {
  const projects = join(config, 'projects');
  if (!existsSync(projects)) return [];
  return readdirSync(projects).flatMap(dir => readdirSync(join(projects, dir))
    .filter(name => name.endsWith('.jsonl'))
    .map(name => ({ name, path: join(projects, dir, name) })));
}

const spoken = entry => [].concat(entry.message.content).map(block => block.text ?? block).join('\n');
const fromPerson = entry => entry.type === 'user' && !entry.isMeta && (entry.origin?.kind ?? 'human') === 'human';

/** Whether the user's words in a transcript (of `session`, or of any) match. */
function saw(config, pattern, session) {
  return transcripts(config)
    .filter(file => !session || file.name.startsWith(session))
    .flatMap(file => readFileSync(file.path, 'utf8').split('\n').filter(Boolean).map(line => JSON.parse(line)))
    .some(entry => fromPerson(entry) && pattern.test(spoken(entry)));
}

/** Writes an answer into a transcript, as if the agent had. */
function write(config, work, session, text, stop = 'tool_use') {
  const file = transcripts(config).find(f => f.name === `${session}.jsonl`);
  appendFileSync(file.path, `${JSON.stringify({
    type: 'assistant', isSidechain: false, entrypoint: 'cli', cwd: work, sessionId: session, uuid: randomUUID(),
    timestamp: new Date().toISOString(), message: { role: 'assistant', stop_reason: stop, content: [{ type: 'text', text }] },
  })}\n`);
}

/** `claude -p`: resolves with its result. */
function print({ work, env, proxyUrl }, input, { args = [], extra = {} } = {}) {
  return new Promise(resolve => {
    const child = track(spawn(CLAUDE, ['-p', '--output-format', 'json', ...args], {
      cwd: work, env: { ...env, ANTHROPIC_BASE_URL: proxyUrl, ...extra },
    }));
    let out = '';
    child.stdout.on('data', d => { out += d; });
    child.stderr.on('data', d => { out += d; });
    child.on('close', () => {
      try {
        resolve([].concat(JSON.parse(out)).at(-1));
      } catch {
        resolve(out);
      }
    });
    child.stdin.end(input);
  });
}

export function claudeChats(place) {
  const { config, work } = place;
  return {
    print: (input, options) => print(place, input, options),
    saw: (pattern, session) => saw(config, pattern, session),
    write: (session, text, stop) => write(config, work, session, text, stop),
    count: () => transcripts(config).length,
  };
}
