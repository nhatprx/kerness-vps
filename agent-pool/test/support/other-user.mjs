// A test cannot start a program as another user. This makes the app take itself for another one instead, while the file
// OTHER_USER names exists: whoever listens on the port of the proxy then is a stranger to it.
import { existsSync } from 'node:fs';

const real = process.getuid();
process.getuid = () => (existsSync(process.env.OTHER_USER) ? real + 1 : real);
