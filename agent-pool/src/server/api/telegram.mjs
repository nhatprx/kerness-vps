// API: Telegram: link a bot, choose which chats it reports.

import { HOSTED } from '../environment.mjs';
import { readBody, send } from '../http-io.mjs';

export function telegramRoutes({ telegram, chats, deliver, hook }) {
  const view = () => ({
    ...telegram.view(), reachesEditors: hook.reachesEditors(), editorProblem: hook.editorProblem(),
    setsEditors: hook.setsEditors(), setupProblem: hook.setupProblem(),
  });
  /** Takes back the option that was just turned on, when it cannot be put in place. */
  async function takeBack(body) {
    if (!body.prompts && !body.control) return;
    await telegram.setOptions(body.prompts ? { prompts: false } : { control: false });
    await hook.sync().catch(() => {});
  }

  const actions = {
    connect: body => telegram.connect(body.token),
    async disconnect() {
      await telegram.disconnect();
      deliver.stop();
      await hook.sync();
    },
    follow: body => telegram.setFollow({ id: body.id, on: body.on, all: body.all, send: body.send }),
    async options(body) {
      if (!telegram.linked) throw new Error('Link Telegram first.');
      // VPS Control
      if (HOSTED && (body.control || body.prompts)) throw new Error('Agents cannot be written to from here: they run on your other devices.');
      await telegram.setOptions(body);
      if (body.control === false) deliver.stop();
      try {
        await hook.sync();
      } catch (e) {
        await takeBack(body);
        throw e;
      }
    },
    test: () => telegram.test(),
  };

  return [
    ['GET', '/api/telegram', async ({ res }) => {
      if (telegram.linked) await chats.scan().catch(() => {});
      send(res, 200, view());
    }],
    ['POST', new RegExp(`^/api/telegram/(${Object.keys(actions).join('|')})$`), async ({ req, res, match }) => {
      const body = await readBody(req);
      try { await actions[match[1]](body); } catch (e) { return send(res, 409, { error: e.message }); }
      send(res, 200, view());
    }],
  ];
}
