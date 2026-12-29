// Requests to the server of this app. The only file that reads the token index.html carries.

const HEADERS = { 'content-type': 'application/json', 'x-ui-token': TOKEN };

// GET without a body, POST with one. Throws with the server's own words.
export async function api(path, body) {
  const post = { method: 'POST', headers: HEADERS, body: JSON.stringify(body) };
  const r = await fetch(path, body === undefined ? { headers: HEADERS } : post);
  const answer = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(answer.error || r.statusText);
  return answer;
}

// A stream cannot send headers, so its token goes in the address.
export const jobStream = id => new EventSource(`/api/jobs/${id}/stream?token=${TOKEN}`);
export const proxyStream = () => new EventSource(`/api/proxy/stream?token=${TOKEN}`);

export const startJob = args => api('/api/run', { args });
export const answerJob = (id, text) => api(`/api/jobs/${id}/stdin`, { text });
// A command that has already ended cannot be stopped; that is no fault.
export const killJob = id => api(`/api/jobs/${id}/kill`, {}).catch(() => null);
