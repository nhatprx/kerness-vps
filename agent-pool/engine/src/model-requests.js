// VPS Control: what the key of a device or a project is good for: requests to a model, and nothing else. The accounts are
// signed in with far more than that, and their provider would also show files, chats and the profile of their owner. So
// this is a list of what is let through, and not of what is kept out: whatever a provider adds later stays closed.
//
// It is the one list for both places that ask: the gateway (src/server/gateway-headers.mjs), and the proxy itself
// (server.js), which programs on the VPS reach without the gateway. It imports nothing.

const ALLOWED = new Set([
  'POST /v1/messages',                        // Claude Code, and every program made for the API of Anthropic
  'POST /v1/messages/count_tokens',           // how full a chat is, which Claude Code can only guess without it
  'GET /v1/models',                           // Claude Code, when it is told to look for models
  'POST /backend-api/codex/responses',        // Codex
  'POST /backend-api/codex/responses/compact',        // versions of Codex that let OpenAI shorten a long chat
  'GET /backend-api/codex/models',            // Codex, when it does not go by the models it came with
  'UPGRADE /backend-api/codex/responses',     // Codex with supports_websockets: the proxy tells it to go on over HTTP
]);
// One model by its name. The answer says nothing about the account.
const ONE_MODEL = /^GET \/v1\/models\/[A-Za-z0-9][A-Za-z0-9._-]*$/;

// Printable ASCII, without a fragment and without a backslash, which some take for a slash.
const TARGET = /^\/(?:(?![#\\])[!-~])*$/;
// Some servers go by such a header instead of the address and the method.
const OTHER_TARGET = /^x[-_](original|rewrite|rewritten|envoy|http[-_]method|http[-_]path)([-_]|$)|^x[-_](.+[-_])?override([-_]|$)|^(x[-_])?request[-_]ur[il]$|^x[-_](url|uri|path|host)$|^destination$/i;

const bad = message => ({ status: 400, type: 'invalid_request_error', message });

/** These are refused and never repaired: what is judged here has to be what the provider gets. */
function malformed(url, headers, rawHeaders) {
  if (!url.startsWith('/')) return bad('the address must be a path that starts with "/".');
  if (!TARGET.test(url)) return bad('the address has a character that does not belong there.');
  const at = url.indexOf('?'), path = at < 0 ? url : url.slice(0, at), query = at < 0 ? '' : url.slice(at);
  // Nothing on the list needs an escape, and servers do not agree on when and how often to undo one.
  if (path.includes('%')) return bad('the path must be written without %.');
  if (path !== '/' && path.slice(1).split('/').some(part => part === '' || part === '.' || part === '..')) {
    return bad('the path has an empty part, or one that is only dots.');
  }
  if (/%(?![0-9a-f]{2})|%([01][0-9a-f]|7f)/i.test(query)) return bad('the part after the ? cannot be read.');
  if (Object.keys(headers).some(name => OTHER_TARGET.test(name))) return bad('a header asks for another address or method.');
  if (rawHeaders.filter((name, i) => i % 2 === 0 && name.toLowerCase() === 'host').length > 1) return bad('it names more than one host.');
  return null;
}

/**
 * Why a request, or an upgrade, with the key of a device or a project is not let through, or null.
 * @param {{ method?: string, url?: string, headers?: Record<string, any>, rawHeaders?: string[] }} req
 * @param {boolean} [isUpgrade]
 * @returns {{ status: number, type: string, message: string }|null}
 */
export function notForModels({ method, url = '', headers = {}, rawHeaders = [] }, isUpgrade = false) {
  const wrong = malformed(url, headers, rawHeaders);
  if (wrong) return wrong;
  const isWebsocket = method === 'GET' && String(headers.upgrade).toLowerCase() === 'websocket';
  const asked = `${isUpgrade ? (isWebsocket ? 'UPGRADE' : 'OTHER') : method} ${url.split('?')[0]}`;
  if (ALLOWED.has(asked) || ONE_MODEL.test(asked)) return null;
  // The words of a server that does not have it. The clients take that for an answer and go on.
  return { status: 404, type: 'not_found_error', message: 'the key of a device or a project is only for requests to a model.' };
}
