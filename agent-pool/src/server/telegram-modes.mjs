// What the agent of a chat may do without asking: shown and changed from Telegram.

import { plainLabel } from './telegram-chats.mjs';
import { chosen } from './telegram-models.mjs';
import { keyOf } from './telegram-text.mjs';

const MODES = {
  default: ['Manual', 'asks before it changes files or runs commands'],
  acceptEdits: ['Accept edits', 'changes files without asking, asks before most commands'],
  plan: ['Plan', 'only reads, and writes a plan for you to accept'],
  auto: ['Auto', 'seldom asks, as a safety check looks at each action instead of you'],
};
const nameOf = v => MODES[v]?.[0] || v;

/** @param t the parts of the bot (telegram.mjs) */
export function createModes(t) {
  const { link, chats, out, models, state } = t, { menu } = chats;
  const tell = (chat, text, extra = {}) => out.push(`**${plainLabel(chat)}**\n${text}`, extra, chat.id);

  /** Shows the choice, or takes the mode that was typed. */
  async function ask(wanted) {
    const chat = chats.here();
    if (!chat) return;
    let have;
    try { have = models(chat); } catch {
      return out.push('The mode can only be changed in Claude Code chats on this computer.', menu());
    }
    if (wanted) return use(chat, wanted);
    const now = (await t.model.stateOf(chat, have)).mode;
    const list = Object.values(MODES).map(([n, about]) => `• **${n}**: ${about}`).join('\n');
    const button = ([v, [n]]) => ({ text: n, callback_data: `d:${keyOf(chat.id)}:${v}` });
    const all = Object.entries(MODES).map(button);
    tell(chat, `${now ? `The mode is ${nameOf(now)}. ` : ''}What may it do without asking?\n\n${list}`,
      { reply_markup: { inline_keyboard: [all.slice(0, 2), all.slice(2)] } });
  }
  async function use(chat, wanted) {
    const w = wanted.toLowerCase().trim(), v = Object.keys(MODES).find(k => k.toLowerCase() === w || MODES[k][0].toLowerCase() === w);
    if (!v) return out.push(`There is no mode called ${wanted.slice(0, 60)}. Tap **Mode** to see them.`, menu());
    try {
      const { open } = models(chat);
      if (open) {
        const got = (await state(chat, { mode: v })).mode;
        if (got !== v) throw new Error(`it stays at ${nameOf(got) || 'what it was'}.`);
      } else await link.save({ modes: chosen(link.cfg.modes, chat.id, v) });
      tell(chat, `The mode is now ${nameOf(v)}: it ${MODES[v][1]}.${open ? '' : ' That holds from your next message on.'}`, menu());
    } catch (e) { tell(chat, `The mode was not changed: ${e.message}`); }
  }
  return { ask, use };
}
