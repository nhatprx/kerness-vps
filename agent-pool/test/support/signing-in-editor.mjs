// An editor whose extension has a made-up Claude Code, which only answers `auth status` and notes how it was asked.
import { mkdirSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { editor } from './editor-home.mjs';

export const VERSION = '2.1.41';
/** What Claude Code does: its answer, and a failure code when signed out. A credential of the user's own counts. */
export const STATUS = {
  out: `if [ -n "$ANTHROPIC_AUTH_TOKEN$ANTHROPIC_API_KEY$CLAUDE_CODE_OAUTH_TOKEN" ]; then echo '{"loggedIn":true}'; exit 0; fi
echo '{"loggedIn":false}'; exit 1`,
  in: `echo '{"loggedIn":true}'`,
};

export function signingInEditor(text, script, version = VERSION) {
  const world = editor(text, { extension: false }), asked = join(world.home, 'asked');
  const dir = join(world.home, '.vscode', 'extensions', `anthropic.claude-code-${version}-darwin-arm64`, 'resources', 'native-binary');
  mkdirSync(dir, { recursive: true });
  const becomes = next => writeFileSync(join(dir, 'claude'), `#!/bin/sh\n{ echo "$@"; env; } > "${asked}"\n${next}\n`, { mode: 0o755 });
  becomes(script);
  return { ...world, becomes, asked: () => (existsSync(asked) ? readFileSync(asked, 'utf8').split('\n') : null) };
}
