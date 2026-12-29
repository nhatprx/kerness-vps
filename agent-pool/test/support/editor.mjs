// Claude Code as the editor's extension runs it: stream-json both ways, through the wrapper of Agent Pool.
import { spawn } from 'node:child_process';
import { join } from 'node:path';
import { exited, track } from './cleanup.mjs';
import { CLAUDE } from './claude-program.mjs';

const ARGS = ['--output-format', 'stream-json', '--verbose', '--input-format', 'stream-json', '--permission-prompt-tool=stdio',
  '--replay-user-messages',
  // The extension always says which mode to start in. Left out, Claude Code picks by itself, and may pick Auto.
  '--permission-mode', 'default'];

function readLines(child, lines) {
  let rest = '';
  child.stdout.setEncoding('utf8').on('data', data => {
    const parts = (rest + data).split('\n');
    rest = parts.pop();
    for (const part of parts) lines.push(JSON.parse(part));
  });
}

/** `wrapped: false` is a chat opened before the editor's setting was there. */
export function openEditor({ data, work, env, proxyUrl }, { args = [], wrapped = true } = {}) {
  const program = wrapped ? join(data, 'claude-in-editor.sh') : CLAUDE;
  const child = track(spawn(program, [...(wrapped ? [CLAUDE] : []), ...ARGS, ...args], {
    cwd: work, env: { ...env, CLAUDE_CODE_ENTRYPOINT: 'claude-vscode', ANTHROPIC_BASE_URL: proxyUrl }, stdio: ['pipe', 'pipe', 'ignore'],
  }));
  const lines = [], write = message => child.stdin.write(`${JSON.stringify(message)}\n`);
  write({ type: 'control_request', request_id: 'init', request: { subtype: 'initialize' } });
  readLines(child, lines);
  return {
    child, lines,
    gone: () => exited(child),
    type: text => write({ type: 'user', message: { role: 'user', content: text } }),
    allow() {
      const asked = lines.findLast(l => l.type === 'control_request');
      const response = { behavior: 'allow', updatedInput: asked.request.input };
      write({ type: 'control_response', response: { subtype: 'success', request_id: asked.request_id, response } });
    },
    shown: pattern => lines.some(l => l.type === 'user' && l.isReplay && pattern.test(JSON.stringify(l.message.content))),
    session: () => lines.find(l => l.subtype === 'init').session_id,
    mode: () => lines.findLast(l => l.type === 'system' && l.permissionMode)?.permissionMode,
    model: () => lines.findLast(l => l.type === 'assistant').message.model,
    end: () => child.stdin.end(),
  };
}
