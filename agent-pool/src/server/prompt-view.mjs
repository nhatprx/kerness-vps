// What the user sees of a request for permission, or of a plan: its words, its buttons, and all of what is asked for.

import { tables } from './telegram-text.mjs';
import { inWords, prose, risks } from './words.mjs';

export const SHOWN = 2800;
const ENDS = 'Reply to this with text to refuse and say what to do instead.';

/** All of what is asked for, as it is. */
function whole(tool, input) {
  if (typeof input.command === 'string') return input.command;
  if (tool === 'Edit') return `${input.file_path}\n\nBefore:\n${input.old_string ?? ''}\n\nAfter:\n${input.new_string ?? ''}`;
  if (tool === 'Write') return `${input.file_path}\n\n${input.content ?? ''}`;
  return JSON.stringify(input, null, 2);
}

function planWords(label, input) {
  const plan = tables(prose(String(input.plan || ''))), long = plan.length > SHOWN;
  return {
    before: long ? `**${label}**\n\n${plan}` : undefined,
    text: `**${label}**\n${long ? 'Do you accept the plan above?' : `Do you accept this plan?\n\n${plan}`}\n\n${ENDS}`,
  };
}
function toolWords(label, tool, input) {
  const uses = risks(input.command), unknown = input.command ? '\nTap Details to see the exact command.' : '';
  return { text: `**${label}**\nAsks to: ${inWords(tool, input)}${uses.length ? `\nIt uses ${uses.join(', ')}.` : unknown}\n\n${ENDS}` };
}
/** @returns {{ before?: string, text: string, buttons: object[][], details: string | null }} before: a long plan, sent first */
export function requestView({ id, tool, input, label }) {
  const plan = tool === 'ExitPlanMode', button = (text, does) => ({ text, callback_data: `p:${id}:${does}` });
  const buttons = [[button('Accept', 'a'), button('Refuse', 'd')], ...(plan ? [] : [[button('Details', 'v')]])];
  return { ...(plan ? planWords(label, input) : toolWords(label, tool, input)), buttons, details: plan ? null : whole(tool, input) };
}
