// What an agent does or asks to do, in words: Telegram shows no code.

const file = p => String(p).split(/[\\/]/).filter(Boolean).slice(-2).join('/');
const line = s => String(s).replace(/\s+/g, ' ').trim().slice(0, 300);
const site = u => {
  try { return new URL(u).hostname; } catch { return 'a web page'; }
};

/** "Read the file src/a.js". `input` may be the JSON text Codex keeps. */
export function inWords(tool, input) {
  if (typeof input === 'string') { try { input = JSON.parse(input); } catch { input = { input }; } }
  input ??= {};
  const name = String(tool || 'a tool'), path = input.file_path || input.notebook_path;
  if (input.command || input.cmd || /^(bash|powershell|shell|exec_command)$/i.test(name)) return typeof input.description === 'string' && input.description.trim() ? line(input.description) : 'Run a command';
  if (/^(Edit|MultiEdit|NotebookEdit)$/.test(name) && path) return `Change the file ${file(path)}`;
  if (name === 'Write' && path) return `Write the file ${file(path)}`;
  if (name === 'Read' && path) return `Read the file ${file(path)}`;
  if (name === 'apply_patch') return 'Change files';
  if (/^(Grep|Glob|LS)$/.test(name)) return 'Search the files';
  if (name === 'WebFetch') return `Open ${site(input.url)}`;
  if (name === 'WebSearch') return `Search the web: ${line(input.query || '')}`;
  if (/^(Task|Agent)$/.test(name)) return `Start a helper: ${line(input.description || 'a task')}`;
  if (name === 'Skill') return `Use the skill ${line(input.skill || '')}`;
  if (name === 'TodoWrite' || name === 'update_plan') return 'Update the plan';
  if (name === 'AskUserQuestion') return 'Ask you a question';
  if (name === 'ExitPlanMode') return 'Show you the plan';
  const mcp = name.match(/^mcp__(.+?)__(.+)$/);
  return mcp ? `Use ${mcp[2].replace(/_/g, ' ')} (${mcp[1].replace(/_/g, ' ')})` : `Use ${name}`;
}

const PROGRAMS = new RegExp(String.raw`\b(?:${[
  'rm', 'rmdir', 'unlink', 'shred', 'dd', String.raw`mkfs\S*`, 'mv', 'truncate', 'del', 'Remove-Item',
  'sudo', 'chmod', 'chown', 'kill', 'killall', 'pkill', 'curl', 'wget', 'ssh', 'scp', 'rsync',
  String.raw`(?:npm|pnpm|yarn)\s+publish`, String.raw`gh\s+\w+`, 'docker', 'kubectl', 'terraform', 'aws',
].join('|')})\b`, 'g');
// What stands between git and its command: "-C <folder>", "-c <setting>", "--no-pager", ...
const GIT_NAMED = '(?:[Cc]|-(?:git-dir|work-tree|namespace))', VALUE = String.raw`(?:"[^"]*"|'[^']*'|[^\s"'])+`;
const GIT_OPTIONS = String.raw`(?:\s+(?:-${GIT_NAMED}\s+${VALUE}|-(?!${GIT_NAMED}\s)${VALUE}))*`;
const GIT = new RegExp(String.raw`\bgit${GIT_OPTIONS}\s+(push|reset|clean|checkout|restore|rebase)\b`, 'g');
const FIND_DELETE = /\bfind\b[^|;&\n]{0,400}\s-delete\b/;
/** Programs that run what is written in the command itself, and how each is told so. */
const INLINE = [
  /\b(bash|zsh|sh|dash)(?:\s+-\S+){0,9}?\s+-\w*c\b/g, /\b(python[\d.]*)(?:\s+-\S+){0,9}?\s+-\w*c\b/g,
  /\b(node|bun)(?:\s+-\S+){0,9}?\s+(?:-[ep]{1,2}|--eval|--print)\b/g, /\b(perl|ruby)(?:\s+-\S+){0,9}?\s+-\w*[eE]\b/g,
  /\b(php)\s+-r\b/g, /\b(osascript)\s+-e\b/g, /\b(deno)\s+eval\b/g,
  /\b(bash|zsh|sh|dash|python[\d.]*|node|bun|perl|ruby|php|osascript)(?:\s+-\S*)?\s*<<-?/g,
];

/** What in a command deletes, sends or changes what is hard to undo: the agent's own description may not say. */
export function risks(command) {
  const text = String(command || ''), found = [...text.matchAll(PROGRAMS)].map(m => [m.index, m[0].replace(/\s+/g, ' ')]);
  for (const m of text.matchAll(GIT)) found.push([m.index, `git ${m[1]}`]);
  const search = text.match(FIND_DELETE);
  if (search) found.push([search.index, 'find -delete']);
  for (const way of INLINE) for (const m of text.matchAll(way)) found.push([m.index, `a ${m[1]} script`]);
  return [...new Set(found.sort((a, b) => a[0] - b[0]).map(([, name]) => name))].slice(0, 6);
}

/** Markdown without its blocks of code. One line of code is kept, as plain words. */
export function prose(md) {
  let gone = 0;
  const out = String(md).replace(/^[ \t]*```[^\n]*\n([\s\S]*?)\n?[ \t]*```[ \t]*$/gm, (_, code) => {
    if (code.trim() && !code.trim().includes('\n')) return code.trim();
    gone++;
    return '\0';
  });
  const text = out.replace(/\n*\0(\s*\0)*\n*/g, '\n\n').trim();
  return gone ? `${text}${text ? '\n\n' : ''}(The code is in the chat on the computer.)` : text;
}
