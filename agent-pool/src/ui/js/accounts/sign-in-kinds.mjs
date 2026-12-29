// The ways to add an account: the command each one runs, and what the page says meanwhile.

import { $ } from '../base/dom.mjs';
import { HOSTED } from '../base/hosted.mjs';

const PASTE = 'Open the sign-in page, sign in, then paste the code below.';
const accountName = () => $('#wzName').value.trim();

// VPS Control: the browser is on another computer than the command, so what the sign-in ends with is carried over by hand.
// Only vps-connect can bring the answer of OpenAI back by itself.
const CLAUDE = HOSTED ? { args: ['login', '--token'], wait: PASTE }
  : { args: ['login', '--oauth'], wait: 'Waiting for you to sign in in the browser…' };
const CODEX = HOSTED ? {
  wait: 'Open the sign-in page and sign in to ChatGPT. On a computer with vps-connect it then finishes by itself. Elsewhere the '
    + 'browser ends on a page that does not load: copy the address of that page and paste it below.',
  paste: 'Paste the address of the page that does not load', example: 'http://localhost:1455/auth/callback?code=…',
} : { wait: 'Waiting for you to sign in to ChatGPT in the browser…' };

// form: asks for something first. valid: whether that is filled in. paste, example: what is pasted, when it is not a code.
export const KINDS = {
  oauth: { title: 'Claude', args: () => CLAUDE.args, wait: CLAUDE.wait },
  codex: { title: 'Codex', args: () => ['login', '--codex'], ...CODEX },
  token: { title: 'Claude (paste code)', args: () => ['login', '--token'], wait: PASTE },
  api: {
    title: 'API key',
    args: () => ['login', '--api'],
    form: true,
    hint: 'By default an API key is only used once every other account is out of quota.',
    valid: () => $('#wzKey').value.trim().length > 10,
    wait: 'Saving the API key…',
  },
  longlived: {
    title: '1-year token',
    args: () => ['login', '--long-lived', '--name', accountName()],
    form: true,
    hint: 'The next step shows a sign-in link; after signing in, paste the code the page shows.',
    valid: () => accountName().length > 0,
    wait: PASTE,
  },
  import: {
    title: 'Import from Claude Code',
    args: () => ['import'],
    form: true,
    valid: () => true,
    next: 'Import',
    wait: 'Importing…',
  },
};
