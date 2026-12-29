// The transcripts of Claude Code and Codex: where the one of a chat is, and what one of its lines says (chats.mjs).

import { readdir, stat } from 'node:fs/promises';
import { homedir } from 'node:os';
import { join } from 'node:path';

const clean = s => typeof s === 'string' ? s.replace(/[\x00-\x1f\x7f]+/g, ' ').trim().slice(0, 100) : '';
const claudeDir = () => join(process.env.CLAUDE_CONFIG_DIR || join(homedir(), '.claude'), 'projects');
const codexDir = () => join(process.env.CODEX_HOME || join(homedir(), '.codex'), 'sessions');
const dirs = async d => (await readdir(d, { withFileTypes: true }).catch(() => [])).filter(e => e.isDirectory()).map(e => e.name);

export async function findClaude(id) {
  const root = claudeDir();
  const hits = await Promise.all((await dirs(root)).map(async d => {
    const file = join(root, d, `${id}.jsonl`);
    return stat(file).then(s => ({ file, at: s.mtimeMs }), () => null);
  }));
  // The same session can be in two folders after a move; the live one is the newest.
  return hits.filter(Boolean).sort((a, b) => b.at - a.at)[0]?.file ?? null;
}
export async function findCodex(id) {
  // sessions/YYYY/MM/DD/rollout-<time>-<id>.jsonl, under the day the chat began: newest first.
  const root = codexDir(), down = async d => (await dirs(d)).sort().reverse();
  for (const y of await down(root)) for (const m of await down(join(root, y))) for (const d of await down(join(root, y, m))) {
    const hit = (await readdir(join(root, y, m, d)).catch(() => [])).find(n => n.endsWith(`-${id}.jsonl`));
    if (hit) return join(root, y, m, d, hit);
  }
  return null;
}

/**
 * What one transcript line says: { name?, auto?, cwd?, where?, answer?, steps?, results? }. `answer` is
 * the end of a turn, `steps` what the agent does on the way: { text, full } or { tool, input, id }.
 */
export function readLine(kind, line) {
  // Most lines are large tool results: skip them before paying for JSON.parse.
  if (kind === 'claude' && /"type":"user"/.test(line) && !/"isSidechain":true/.test(line)) {
    const results = [...line.matchAll(/"tool_use_id":"([^"]+)"/g)].map(m => m[1]);
    return results.length ? { results } : null;
  }
  if (kind === 'claude' ? !/"type":"(assistant|custom-title|ai-title)"/.test(line) : !/"type":"(session_meta|task_complete|turn_context|function_call|custom_tool_call)"|"phase":"commentary"/.test(line)) return null;
  let o;
  try { o = JSON.parse(line); } catch { return null; }
  const at = Date.parse(o.timestamp) || 0;
  if (kind === 'claude') {
    if (o.type === 'custom-title') return { name: clean(o.customTitle) };
    if (o.type === 'ai-title') return { auto: clean(o.aiTitle) };
    if (o.type !== 'assistant' || o.isSidechain) return null;
    const out = { cwd: o.cwd, oneOff: o.entrypoint === 'sdk-cli', where: o.entrypoint === 'cli' ? 'CLI' : /vscode/i.test(o.entrypoint || '') ? 'IDE' : 'App' };
    const m = o.message || {};
    if (m.stop_reason && m.stop_reason !== 'tool_use' && m.stop_reason !== 'pause_turn' && Array.isArray(m.content)) {
      const text = m.content.filter(b => b?.type === 'text').map(b => b.text).join('\n\n').trim();
      if (text) out.answer = { text, at };
    } else if (Array.isArray(m.content)) {
      out.steps = m.content.flatMap(b => b?.type === 'tool_use' ? [{ tool: b.name, input: b.input, id: b.id, at }]
        : b?.type === 'text' && m.stop_reason && clean(b.text) ? [{ text: clean(b.text), full: b.text.trim(), at }] : []);
    }
    return out;
  }
  const p = o.payload || {};
  if (o.type === 'session_meta') return { cwd: p.cwd, where: p.source === 'vscode' ? 'IDE' : p.source === 'cli' || p.source === 'exec' ? 'CLI' : 'App' };
  if (o.type === 'turn_context') return { cwd: p.cwd };
  if (p.type === 'function_call' || p.type === 'custom_tool_call') return { steps: [{ tool: p.name || 'Tool', input: p.arguments ?? p.input, at }] };
  if (p.type === 'message' && p.phase === 'commentary') {
    const full = (p.content || []).map(c => c?.text || '').join('\n').trim(), text = clean(full);
    return text ? { steps: [{ text, full, at }] } : null;
  }
  if (p.type === 'task_complete' && typeof p.last_agent_message === 'string' && p.last_agent_message.trim()) {
    return { answer: { text: p.last_agent_message.trim(), at } };
  }
  return null;
}
