// The token of this launch: the page gets it with its HTML and sends it with every request to the API.

import { randomBytes, timingSafeEqual } from 'node:crypto';

export const TOKEN = randomBytes(24).toString('base64url');

export function tokenOk(req, url) {
  const got = req.headers['x-ui-token'] || url.searchParams.get('token') || '';
  const a = Buffer.from(String(got)), b = Buffer.from(TOKEN);
  return a.length === b.length && timingSafeEqual(a, b);
}
