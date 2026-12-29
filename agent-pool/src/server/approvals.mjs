// Permission prompts and questions of Claude Code, answered from Telegram.
//
// Claude Code calls its PermissionRequest hook when it is about to ask the user something: to run a
// tool, to pick an answer (AskUserQuestion), to accept a plan (ExitPlanMode). The hook is an HTTP
// request to this app (hook-server.mjs), held open until the user answers in Telegram. Its own dialog is open meanwhile
// and the first answer counts. Claude Code does not close the request when that is the dialog's, so the
// transcript tells (settle). No answer from here means Claude Code asks as it always does.

import { randomBytes } from 'node:crypto';
import { SHOWN, requestView } from './prompt-view.mjs';
import { split } from './telegram-text.mjs';
import { prose } from './words.mjs';

/**
 * The open requests. `ui` sends, edits: ask(text, buttons, chatId) -> message id; edit(id, text, buttons);
 * file(name, text, chatId); say(text, chatId) -> its messages, sent in the background: { id, dropped, trying }.
 */
export function createPrompts(ui) {
  const open = new Map();        // request id -> prompt
  const byMessage = new Map();   // Telegram message id -> { p: prompt, q: number of the question in it }
  const stale = new Set();       // ids of messages that were sent again, to be deleted

  function finish(p, decision, note) {
    if (!open.delete(p.id)) return;
    for (const [m, x] of byMessage) if (x.p === p) byMessage.delete(m);
    p.note = note;
    p.resolve(decision ? { hookSpecificOutput: { hookEventName: 'PermissionRequest', decision } } : null);
    if (p.message) close(p, note);
  }
  /** Takes the buttons off the message of a request, and off older ones that /clear could not delete. */
  function close(p, note) {
    const ids = [p.message, ...p.older.splice(0)];
    return Promise.all(ids.map(id => ui.edit(id, `${p.text}\n\n${note}`, []).catch(() => {})));
  }
  /**
   * Sends what p.view() says now. One at a time for a request, so that only one message of it is open.
   * note: what became of the message before. top: send all of it again, if any of it is not after this message.
   */
  function show(p, { note, top } = {}) {
    const run = p.turn.then(async () => {
      if (!open.has(p.id) || (top && (p.shown !== p.q || ![p.message, ...p.plan.map(m => m.id)].some(id => id && id <= top)))) return;
      if (note) await close(p, note);
      if (!open.has(p.id)) return;
      const q = p.q, { before, text, buttons } = p.view();
      if (before && !top) p.plan = ui.say(before, p.chat) || [];
      if (top) await planAgain(p, before, top);
      const message = await ui.ask(text, buttons, p.chat, p.details);
      if (top) await replaced(p);
      Object.assign(p, { message, text, shown: q });
      if (!open.has(p.id)) return void close(p, p.note);      // answered while it was being sent
      byMessage.set(message, { p, q });
      const ticked = p.q === q && p.view().buttons;
      if (ticked && JSON.stringify(ticked) !== JSON.stringify(buttons)) ui.edit(message, text, ticked).catch(() => {});
    });
    p.turn = run.catch(() => {});
    return run;
  }
  /** Sends the plan again. Tried again for the same /clear, it goes on where it stopped. */
  async function planAgain(p, before, top) {
    if (p.resent?.top !== top) p.resent = { top, plan: [] };
    for (const part of split(before || '').slice(p.resent.plan.length)) p.resent.plan.push({ id: await ui.ask(part, [], p.chat) });
  }
  /** All of the request is there again: what there was of it before can go, also what is still on its way. */
  async function replaced(p) {
    for (const m of p.plan) {
      m.dropped = true;
      await m.trying?.catch(() => {});
      if (m.id) stale.add(m.id);
    }
    stale.add(p.message);
    p.older.push(p.message);
    p.plan = p.resent.plan;
  }
  const qButtons = (p, q) => [
    ...q.options.map((o, i) => [{ text: `${p.picked.has(i) ? '[x] ' : ''}${o.label}`.slice(0, 100), callback_data: `q:${p.id}:${p.q}:${i}` }]),
    ...(q.multiSelect ? [[{ text: 'Done', callback_data: `q:${p.id}:${p.q}:done` }]] : []),
  ];
  function questionView(p) {
    const q = p.questions[p.q];
    const list = q.options.map(o => `• **${String(o.label).replace(/\*/g, '')}**${o.description ? `: ${prose(o.description)}` : ''}`).join('\n');
    const text = [
      `**${p.label}**\n${p.questions.length > 1 ? `Question ${p.q + 1} of ${p.questions.length}` : 'Question'}`, prose(q.question), list,
      q.multiSelect ? 'Tap one or more, then Done. Or type your own answer.' : 'Tap an answer, or type your own.',
    ].join('\n\n').slice(0, 3900);
    return { text, buttons: qButtons(p, q) };
  }
  function askQuestion(p, note) {
    p.picked = new Set();
    return show(p, { note });
  }
  function answered(p, value) {
    p.answers[p.questions[p.q].question] = value;
    if (++p.q < p.questions.length) return void askQuestion(p, `Answered: ${value}`).catch(() => finish(p, null, 'Answer on the computer.'));
    finish(p, { behavior: 'allow', updatedInput: { ...p.input, answers: p.answers } }, `Answered: ${value}`);
  }

  return {
    /** Resolves with the hook's answer; null leaves the question to the computer. `signal` aborts when it was answered there. */
    ask({ session, tool, input, label, chat, signal }) {
      return new Promise(resolve => {
        const p = {
          id: randomBytes(5).toString('hex'), session, tool, input: input || {}, label, chat, resolve, at: Date.now(), q: 0,
          older: [], plan: [], turn: Promise.resolve(),
        };
        open.set(p.id, p);
        signal?.addEventListener('abort', () => finish(p, null, 'No longer waiting.'), { once: true });
        let sent;
        if (tool === 'AskUserQuestion' && Array.isArray(p.input.questions) && p.input.questions.length) {
          Object.assign(p, { questions: p.input.questions.map(q => ({ ...q, options: Array.isArray(q.options) ? q.options : [] })), answers: {}, view: () => questionView(p) });
          sent = askQuestion(p);
        } else {
          const view = requestView(p);
          Object.assign(p, { view: () => view, details: view.details });
          sent = show(p);
        }
        sent.catch(() => finish(p, null, ''));    // Telegram cannot be reached: ask on the computer only
      });
    },
    /** Before the messages up to `top` are deleted: asks again below what still waits. Throws when that fails; then none may be deleted.
     *  Returns the ids after `top` that are to be deleted too: a copy that an earlier /clear sent, or was sending. */
    async askAgain(top) {
      for (const p of [...open.values()]) await show(p, { top });
      return [...stale].filter(id => id > top);
    },
    /** @param gone (id) => whether that message was deleted */
    deleted(gone) {
      for (const id of stale) if (gone(id)) stale.delete(id);
      for (const p of open.values()) p.older = p.older.filter(id => !gone(id));
    },
    /** A button press. Returns the short notice shown in Telegram. */
    press(data) {
      const [kind, id, a, b] = data.split(':'), p = open.get(id);
      if (!p) return 'This is no longer waiting for an answer.';
      if (kind === 'p') {
        if (a === 'a') finish(p, { behavior: 'allow', ...(p.tool === 'ExitPlanMode' ? { updatedInput: p.input } : {}) }, 'Accepted.');
        else if (a === 'd') finish(p, { behavior: 'deny', message: 'The user refused this from Telegram.' }, 'Refused.');
        else if (a === 'v') {
          // Exactly what will be done, for who wants to see it: the words above are the agent's own.
          const all = p.details;
          if (all.length <= SHOWN) ui.say(`\`\`\`fold\n${all.replace(/```/g, "'''")}\n\`\`\``, p.chat);
          else ui.file('details.txt', all, p.chat).catch(() => {});
        }
        return '';
      }
      if (Number(a) !== p.q) return '';           // a button of an earlier question
      const q = p.questions[p.q];
      if (b === 'done' && !p.picked.size) return 'Choose at least one.';
      if (b !== 'done' && !q.options[b]) return '';
      if (b === 'done' || !q.multiSelect) {
        answered(p, b === 'done' ? [...p.picked].sort().map(i => q.options[i].label).join(', ') : q.options[b].label);
        return '';
      }
      const i = Number(b);
      if (!p.picked.delete(i)) p.picked.add(i);
      if (p.shown === p.q) ui.edit(p.message, p.text, qButtons(p, q)).catch(() => {});
      return '';
    },
    /** A text reply to a prompt's message. False when it was not one. */
    reply(messageId, text) {
      const { p, q } = byMessage.get(messageId) || {};
      if (!p) return false;
      if (q !== p.q) ui.say('That question is answered already, so nothing was changed. Answer the newest one.', p.chat);
      else if (p.questions) answered(p, text);
      else finish(p, { behavior: 'deny', message: `The user refused this and says: ${text}` }, `Refused: ${text.slice(0, 200)}`);
      return true;
    },
    /** Text typed in a chat that waits for an answer to a question. False when it does not. */
    typed(session, text) {
      const p = [...open.values()].findLast(x => x.session === session && x.questions && x.message);
      if (!p) return false;
      if (p.shown === p.q) answered(p, text);
      else ui.say('That came before the next question was shown, so it was not used. Answer it below.', p.chat);
      return true;
    },
    /** The transcript shows this call is over: it was answered on the computer (or here, and is gone already). */
    settle(session, tool, input) {
      const same = [...open.values()].filter(p => p.session === session && p.tool === tool);
      const p = same.find(x => JSON.stringify(x.input) === JSON.stringify(input)) || (/^(AskUserQuestion|ExitPlanMode)$/.test(tool) ? same[0] : null);
      if (p) finish(p, null, 'Answered on the computer.');
    },
    /** The turn is over, so nothing in this chat waits any more. */
    settleAll(session, at) { for (const p of [...open.values()]) if (p.session === session && p.at < at) finish(p, null, 'No longer waiting.'); },
    /** Whether the chat is waiting for the user. */
    asks: session => [...open.values()].some(p => p.session === session),
    closeAll() {
      stale.clear();        // another bot has other messages with these ids
      for (const p of [...open.values()]) finish(p, null, 'No longer waiting here. Answer on the computer.');
    },
  };
}
