// What a process prints, kept and streamed to the page as server-sent events.
// A target is { out, running, code, listeners }, and has an `id` when it is a job: then the stream ends with it.

const MAX_OUT = 512 * 1024;
const event = data => `data: ${JSON.stringify(data)}\n\n`;

export function emit(target, chunk) {
  target.out += chunk;
  if (target.out.length > MAX_OUT) target.out = target.out.slice(-MAX_OUT);
  for (const res of target.listeners) res.write(event({ t: chunk }));
}

export function finish(target, code) {
  target.code = code;
  target.running = false;
  for (const res of target.listeners) {
    res.write(event({ exit: code }));
    res.end();
  }
  target.listeners.clear();
}

export function stream(res, target) {
  res.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-store', connection: 'keep-alive' });
  if (target.out) res.write(event({ t: target.out }));
  if (!target.running && target.code !== undefined && target.code !== null && target.id) {
    res.write(event({ exit: target.code }));
    return res.end();
  }
  target.listeners.add(res);
  res.on('close', () => target.listeners.delete(res));
}
