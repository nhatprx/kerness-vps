// The ways to add an account: the command each one runs, and what the page says meanwhile.

import { $ } from '../base/dom.mjs';

const PASTE = 'Open the sign-in page, sign in, then paste the code below.';
const accountName = () => $('#wzName').value.trim();

// form: asks for something first. valid: whether that is filled in.
export const KINDS = {
  oauth: { title: 'Claude', args: () => ['login', '--oauth'], wait: 'Waiting for you to sign in in the browser…' },
  codex: { title: 'Codex', args: () => ['login', '--codex'], wait: 'Waiting for you to sign in to ChatGPT in the browser…' },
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
