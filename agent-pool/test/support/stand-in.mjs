// Puts a script in the place of a program on Windows (stand-in.cs). Elsewhere a "#!" line does that.
import { execFileSync } from 'node:child_process';
import { readFileSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
const CALLS = resolve(HERE, '..', '..', 'src', 'windows', 'win32-calls.cs');
// Part of Windows; scripts/build-windows-launcher.mjs uses the same one.
const COMPILER = join(process.env.WINDIR || 'C:\\Windows', 'Microsoft.NET', 'Framework64', 'v4.0.30319', 'csc.exe');

let built = null;

/** `program` (an .exe) then runs `script` with this Node. The compiler is started once for a file of tests. */
export function putStandIn(program, script) {
  if (built) {
    writeFileSync(program, built);
  } else {
    execFileSync(COMPILER, ['/nologo', '/target:winexe', '/platform:x64', `/out:${program}`, join(HERE, 'stand-in.cs'), CALLS]);
    built = readFileSync(program);
  }
  writeFileSync(program.replace(/\.exe$/, '.txt'), `${process.execPath}\n${script}\n`);
}
