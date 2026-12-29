// Agent Pool: the `claude` that keep-warm starts. The app knows more places than PATH, such as the program that comes with
// an editor's extension, and names the file that looks there in AGENT_POOL_CLAUDE_FINDER.
import { resolveClaudeCommand } from './warmer.js';

const file = process.env.AGENT_POOL_CLAUDE_FINDER;
/** @type {{ findClaude?: () => string|null }} */
const { findClaude } = file ? await import(file).catch(() => ({})) : {};

/** @returns {string} */
export const claudeCommand = () => findClaude?.() || resolveClaudeCommand();
