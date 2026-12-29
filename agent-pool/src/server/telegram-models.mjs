// The model of a chat and how long it thinks: asked for, shown and changed. In a chat that is open in the editor it
// changes there; in any other it is kept, for its next run in the background.

import { plainLabel } from './telegram-chats.mjs';
import { keyOf } from './telegram-text.mjs';

const EFFORTS = { low: 'low', medium: 'medium', high: 'high', xhigh: 'extra high', max: 'max' };
const MAX_KEPT = 50;
const effortName = v => EFFORTS[v] || v;

/** `map` with the choice for one more chat. */
export const chosen = (map, id, value) => Object.fromEntries([...Object.entries(map).filter(([x]) => x !== id), [id, value]].slice(-MAX_KEPT));

function modelName(list, v) {
  const m = list.find(x => x.value === v) || list.find(x => x.id === v && x.value !== 'default') || list.find(x => x.id === v);
  return m ? m.about?.split(' · ')[0] || m.name : v;
}
function levelsOf(have, model) {
  const m = have.models.find(x => x.value === model) || have.models.find(x => x.id === model);
  return m?.efforts ?? Object.keys(EFFORTS);
}
function effortButtons(chat, have, model) {
  const all = levelsOf(have, model).map(v => {
    const t = effortName(v);
    return { text: `${t[0].toUpperCase()}${t.slice(1)} effort`, callback_data: `g:${keyOf(chat.id)}:${v}`.slice(0, 64) };
  });
  return all.length ? [all.slice(0, 3), all.slice(3)].filter(r => r.length) : [];
}

/** @param t the parts of the bot (telegram.mjs) */
export function createModels(t) {
  const { link, chats, out, models, setModel, state } = t, { menu } = chats;

  const stateOf = async (chat, have) => {
    const { efforts, modes } = link.cfg;
    return (have.open ? await state(chat).catch(() => null) : { effort: efforts[chat.id], mode: modes[chat.id] || 'default' }) || {};
  };
  const tell = (chat, text, extra = {}) => out.push(`**${plainLabel(chat)}**\n${text}`, extra, chat.id);

  function choice(chat, have, st) {
    const kept = link.cfg.models[chat.id], now = kept && !have.open ? kept : have.model, turn = st.ultracode ? 'off' : 'on';
    const lead = [
      now && `The model is ${modelName(have.models, now)}.`, st.effort && `The effort is ${effortName(st.effort)}.`,
      st.ultracode && 'Ultracode is on.', 'Which one should it use?',
    ].filter(Boolean).join(' ');
    const list = have.models.map(m => `• **${m.name}**${m.about ? `: ${m.about}` : ''}`).join('\n');
    const about = `More effort thinks longer and uses more quota.${
      st.ultracodeOk ? ' Ultracode lets many agents work on one task, which uses far more.' : ''}`;
    const rows = [
      ...have.models.map(m => [{ text: m.name.slice(0, 60), callback_data: `m:${keyOf(chat.id)}:${m.value}`.slice(0, 64) }]),
      ...effortButtons(chat, have, now),
      ...(st.ultracodeOk ? [[{ text: `Turn ultracode ${turn}`, callback_data: `u:${keyOf(chat.id)}:${turn}` }]] : []),
    ];
    return tell(chat, `${lead}\n\n${list}\n\n${about}`, { reply_markup: { inline_keyboard: rows } });
  }
  /** Shows the choice, or takes the model that was typed. */
  async function ask(wanted) {
    const chat = chats.here();
    if (!chat) return;
    let have;
    try { have = models(chat); } catch (e) { return out.push(e.message, menu()); }
    if (!wanted) return choice(chat, have, await stateOf(chat, have));
    const m = have.models.find(x => [x.value, x.id, x.name].some(v => v?.toLowerCase() === wanted.toLowerCase()));
    return m ? use(chat, m.value) : out.push(`There is no model called ${wanted.slice(0, 60)}. Tap **Model** to see them.`, menu());
  }
  async function use(chat, value) {
    const have = models(chat), { models: list, open } = have;
    try {
      if (open) value = await setModel(chat, value);
      else await link.save({ models: chosen(link.cfg.models, chat.id, value) });
      const level = (await stateOf(chat, have)).effort, rows = effortButtons(chat, have, value);
      const effort = level && rows.length ? ` The effort is ${effortName(level)}.` : '';
      tell(chat, `The model is now ${modelName(list, value)}${open ? '' : ', from your next message on'}.${effort}`,
        rows.length ? { reply_markup: { inline_keyboard: rows } } : menu());
    } catch (e) { tell(chat, `The model was not changed: ${e.message}`); }
  }

  async function useEffort(chat, wanted) {
    const w = wanted.toLowerCase().trim();
    try {
      const have = models(chat), levels = levelsOf(have, have.open ? have.model : link.cfg.models[chat.id]);
      const value = levels.find(v => v === w || EFFORTS[v] === w);
      if (!value) {
        const some = `There is no effort called ${wanted.slice(0, 60)}. It can be ${levels.map(effortName).join(', ')}.`;
        return out.push(levels.length ? some : 'This model has no effort to choose.', menu());
      }
      if (have.open) {
        const got = (await state(chat, { effortLevel: value })).effort;
        if (got !== value) throw new Error(`this model stays at ${effortName(got) || 'its own'}.`);
      } else await link.save({ efforts: chosen(link.cfg.efforts, chat.id, value) });
      tell(chat, `The effort is now ${effortName(value)}${have.open ? '' : ', from your next message on'}.`, menu());
    } catch (e) { tell(chat, `The effort was not changed: ${e.message}`); }
  }
  async function useUltracode(chat, on) {
    try {
      if (!models(chat).open) throw new Error('it can only be switched in a chat that is open in the editor.');
      const got = await state(chat, { ultracode: on });
      if (got.ultracode !== on) throw new Error('it is not available with this model or account.');
      tell(chat, `Ultracode is now ${on ? 'on. It uses far more quota' : 'off'}.`, menu());
    } catch (e) { tell(chat, `Ultracode was not changed: ${e.message}`); }
  }
  return { ask, use, useEffort, useUltracode, stateOf };
}
