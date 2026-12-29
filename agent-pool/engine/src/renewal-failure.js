// Agent Pool: why a sign-in could not be renewed, in one plain clause for the page and for the answer to a client.
// Never the words of the other side: the body of a refusal can hold an address or a name.
import { isRoutingFailure } from './account-routing.js';

/** Codes of errors made here, whose own words are fit to be shown. */
const OWN = new Set(['RENEWAL_NOT_SAVABLE', 'RENEWAL_BUSY', 'RENEWAL_STOPPING', 'CALLBACK_LOCK_UNAVAILABLE']);

/** @param {any} err what a renewal threw
 * @returns {string} */
export function renewalFailure(err) {
  if (OWN.has(err?.code)) return String(err.message);
  if (isRoutingFailure(err)) return "the account's own proxy could not be reached";
  const status = err?.status;
  if (status === 429) return 'the sign-in service asks to wait (429)';
  if (status >= 500) return `the sign-in service has a fault (${status})`;
  if (status) return `the sign-in service refused it (${status})`;
  if (err?.name === 'TimeoutError' || err?.name === 'AbortError' || /ran out of time/.test(err?.message)) {
    return 'the sign-in service did not answer in time';
  }
  if (err instanceof SyntaxError || /no access_token/.test(err?.message)) return 'the sign-in service gave an answer that makes no sense';
  return 'the sign-in service could not be reached';
}
