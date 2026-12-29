// Answers of agents on the user's other devices. Their transcripts are on those devices, but their
// requests come through the remote gateway (remote.mjs), which hands each one to this. It only looks
// on: what the device gets is unchanged. Kept in memory: the last answers of each chat, nothing else.

import { StringDecoder } from 'node:string_decoder';

const MAX_BODY = 48 * 1024 * 1024, MAX_ANSWER = 200_000, KEEP = 5, MAX_CHATS = 200, KNOWN_MS = 3600_000;
const ID = /^[A-Za-z0-9._-]{1,128}$/;

/** Reads a server-sent-event stream of either API; `end` gets the turn's final text, or null for a step. */
export function answerReader(kind) {
  const dec = new StringDecoder('utf8');
  let buf = '', text = '', stop = null, done = null;
  // It only looks on: an event in a shape it does not know must not end anything.
  function event(d) { try { read(JSON.parse(d)); } catch { /* not for us */ } }
  function read(e) {
    if (kind === 'claude') {
      if (e.type === 'content_block_start' && e.content_block?.type === 'text' && text) text += '\n\n';
      else if (e.type === 'content_block_delta' && e.delta?.type === 'text_delta' && text.length < MAX_ANSWER) text += e.delta.text;
      else if (e.type === 'message_delta' && e.delta?.stop_reason) stop = e.delta.stop_reason;
    } else if (e.type === 'response.completed') {
      const out = e.response?.output || [];
      if (out.some(o => /_call$/.test(o?.type || ''))) return;       // a step: the agent goes on
      const parts = out.filter(o => o?.type === 'message' && o.phase !== 'commentary').flatMap(o => o.content || []);
      done = parts.filter(c => c?.type === 'output_text').map(c => c.text).join('\n\n');
    }
  }
  return {
    write(chunk) {
      buf += dec.write(chunk);
      if (buf.length > MAX_BODY) buf = '';
      for (let i; (i = buf.indexOf('\n')) >= 0; buf = buf.slice(i + 1)) {
        const l = buf.slice(0, i).trimEnd();
        if (l.startsWith('data:')) event(l.slice(5).trim());
      }
    },
    end() {
      const t = kind === 'claude' ? (stop && stop !== 'tool_use' && stop !== 'pause_turn' ? text : '') : done;
      return t?.trim().slice(0, MAX_ANSWER) || null;
    },
  };
}

export function createTap({ wanted, onAnswer }) {
  const chats = new Map();

  /** One request at the gateway. Returns null, or { body(chunk), response(headers), data(chunk), end() }. */
  function open({ method, url, headers, device }) {
    const path = String(url).split('?')[0];
    const kind = path.endsWith('/v1/messages') ? 'claude' : /\/responses$/.test(path) ? 'codex' : null;
    const session = String(headers['x-claude-code-session-id'] ?? headers['session-id'] ?? '');
    if (method !== 'POST' || !kind || !ID.test(session) || !device || !wanted()) return null;
    if (headers['x-claude-code-agent-id']) return null;              // a subagent: its report is for the main one
    const id = `${device}/${session}`, parts = [];
    let size = 0, reader = null;
    return {
      body(d) { if ((size += d.length) <= MAX_BODY) parts.push(d); },
      response(status, h) {
        if (status === 200 && /event-stream/.test(h['content-type'] || '') && !h['content-encoding']) reader = answerReader(kind);
      },
      data(d) { reader?.write(d); },
      end() {
        if (!reader) return;
        const text = reader.end();
        const raw = Buffer.concat(parts).toString('utf8');
        // Claude Code's own side requests (titles, summaries) carry no tools; the conversation does.
        if (kind === 'claude' && !/"tools":\s*\[\s*\{/.test(raw)) return;
        const cwd = raw.match(/[Ww]orking directory:\s*((?:[^"\\]|\\\\)+)/)?.[1] || raw.match(/<cwd>([^<"]+)<\/cwd>/)?.[1];
        const agent = kind === 'codex' ? 'Codex' : 'Claude';
        const c = chats.get(id) || { id, agent, where: device, remote: true, title: '', project: '', answers: [] };
        if (cwd) c.project = cwd.trim().split(/[\\/]+/).filter(Boolean).pop()?.slice(0, 60) || '';
        c.lastSeen = Date.now();
        chats.delete(id);
        chats.set(id, c);
        if (chats.size > MAX_CHATS) chats.delete(chats.keys().next().value);
        if (!text) return;
        const a = { text, at: Date.now() };
        c.answers = [...c.answers, a].slice(-KEEP);
        onAnswer(view(c), a);
      },
    };
  }
  const view = ({ answers, ...c }) => ({ ...c, active: Date.now() - c.lastSeen < 300_000, answeredAt: answers.at(-1)?.at ?? null });
  return {
    open,
    list: () => [...chats.values()].filter(c => Date.now() - c.lastSeen < KNOWN_MS).map(view).reverse(),
    // What the user wrote on the device is not kept.
    conversation(id) {
      const c = chats.get(id);
      return c ? { turns: c.answers.map(a => ({ answer: a.text, at: a.at })), steps: [] } : null;
    },
  };
}
