// Made-up transcripts in the formats of Claude Code and Codex, for tests without either program.
import { appendFileSync, mkdirSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';

const line = entry => `${JSON.stringify(entry)}\n`;
const timestamp = (offset = 0) => new Date(Date.now() + offset).toISOString();

export const claudeAnswer = (text, stop = 'end_turn', offset = 0, extra = {}) => line({
  type: 'assistant', isSidechain: false, entrypoint: 'claude-vscode', cwd: '/x/shop', timestamp: timestamp(offset),
  message: { stop_reason: stop, content: [{ type: 'text', text }] }, ...extra,
});

export const codexAnswer = text => line({ type: 'event_msg', timestamp: timestamp(), payload: { type: 'task_complete', last_agent_message: text } });

function transcript(path, start) {
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, start);
  return { path, add: text => appendFileSync(path, text) };
}

/** An old answer behind more than the bot reads at once, then the title of the chat. */
export function claudeTranscript(config, session) {
  return transcript(join(config, 'projects', '-x-shop', `${session}.jsonl`),
    line({ type: 'user', pad: 'é'.repeat(400_000) }) + claudeAnswer('OLD ANSWER', 'end_turn', -60_000)
    + line({ type: 'ai-title', aiTitle: 'Fix login' }));
}

/** Its first line is long, as Codex writes its instructions there. */
export function codexTranscript(home, session) {
  const now = new Date(), [year, month, day] = now.toISOString().slice(0, 10).split('-');
  return transcript(join(home, 'sessions', year, month, day, `rollout-${year}-${month}-${day}T10-00-00-${session}.jsonl`),
    line({ type: 'session_meta', timestamp: timestamp(), payload: { id: session, source: 'cli', cwd: '/x/web', base: 'z'.repeat(9000) } })
    + line({ type: 'x', pad: 'y'.repeat(700_000) }));
}
