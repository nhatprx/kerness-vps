/** A line of a .env file: `NAME=value`, `export NAME="value"`, with quotes also over several lines. */
const LINE = /^[ \t]*(?:export[ \t]+)?([A-Za-z_][A-Za-z0-9_]*)[ \t]*=[ \t]*(?:"((?:\\[^]|[^"\\])*)"|'([^']*)'|`([^`]*)`|([^\r\n]*))[^\r\n]*$/gm
const ESCAPED: Record<string, string> = { n: '\n', r: '\r', t: '\t' }

/** Reads the text of a .env file, as somebody pastes it. The last one of a name counts, as for the programs that read such files. */
export function parseEnv(text: string): { name: string; value: string }[] {
  const found = new Map<string, string>()
  for (const [, name, double, single, tilted, plain] of text.matchAll(LINE)) {
    found.set(name!, double !== undefined ? double.replace(/\\([^])/g, (all, one: string) => ESCAPED[one] ?? (one === '"' || one === '\\' || one === '$' ? one : all))
      // Without quotes, a comment begins after a space.
      : single ?? tilted ?? plain!.replace(/(^|\s)#.*$/, '').trim())
  }
  return [...found].map(([name, value]) => ({ name, value }))
}
