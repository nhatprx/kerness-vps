// API: engine commands, as jobs with streamed output or run to the end.

import { checkArgs } from '../command-policy.mjs';
import { refusedNow } from '../hosted.mjs';
import { readBody, send } from '../http-io.mjs';
import { runCapture } from '../jobs.mjs';
import { stream } from '../live-output.mjs';

export function commandRoutes({ jobs }) {
  return [
    ['POST', '/api/run', async ({ req, res }) => {
      const { args } = await readBody(req);
      const bad = checkArgs(args);
      if (bad) return send(res, 400, { error: bad });
      const busy = await refusedNow(args, jobs);           // VPS Control
      if (busy) return send(res, 409, { error: busy });
      send(res, 200, { id: jobs.start(args).id });
    }],
    ['POST', '/api/capture', async ({ req, res }) => {
      const { args } = await readBody(req);
      const bad = checkArgs(args);
      if (bad) return send(res, 400, { error: bad });
      send(res, 200, await runCapture(args));
    }],
    ['GET', /^\/api\/jobs\/(\d+)\/stream$/, ({ res, match }) => {
      const job = jobs.get(match[1]);
      if (!job) return send(res, 404, { error: 'no job' });
      stream(res, job);
    }],
    ['POST', /^\/api\/jobs\/(\d+)\/stdin$/, async ({ req, res, match }) => {
      const job = jobs.get(match[1]);
      if (!job || !job.running) return send(res, 404, { error: 'job not running' });
      const { text } = await readBody(req);
      job.child.stdin.write(String(text ?? '') + '\n');
      send(res, 200, { ok: true });
    }],
    ['POST', /^\/api\/jobs\/(\d+)\/kill$/, ({ res, match }) => {
      const job = jobs.get(match[1]);
      if (job?.running) job.child.kill('SIGTERM');
      send(res, 200, { ok: true });
    }],
  ];
}
