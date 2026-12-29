// Sends an answer to the page, and reads what it sent.

export function send(res, code, body, type = 'application/json; charset=utf-8') {
  res.writeHead(code, {
    'content-type': type,
    'cache-control': 'no-store',
    'x-content-type-options': 'nosniff',
    'referrer-policy': 'no-referrer',
  });
  res.end(typeof body === 'string' || Buffer.isBuffer(body) ? body : JSON.stringify(body));
}

export function readBody(req, max = 64 * 1024) {
  return new Promise((res, rej) => {
    let b = '';
    req.setEncoding('utf8');   // a character may be split between two chunks
    req.on('data', d => {
      b += d;
      if (b.length <= max) return;
      rej(new Error('body too large'));
      req.destroy();
    });
    req.on('end', () => {
      try { res(b ? JSON.parse(b) : {}); } catch (e) { rej(e); }
    });
  });
}
