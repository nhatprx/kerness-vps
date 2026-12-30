Vendored from https://github.com/KarpelesLab/teamclaude at commit eac8cf4 (v1.1.36), MIT license (see LICENSE).
Only what runs is here: src/, package.json, LICENSE. Its plugin for Claude Code and its README are left out.

Local changes:
- VPS Control: `loginCodex` in `src/codex-auth.js` also lets the address be pasted, and waits 5 minutes instead of 2, when `TEAMCLAUDE_PASTE=1` says that a page stands in for the terminal.
- VPS Control: `src/own-server.js` (new), used in `src/index.js` wherever a command asks the running server: with `AGENT_POOL_OWN_PORT` the key only goes to a server of the same user.
- VPS Control: `src/model-requests.js` (new), asked in `src/server.js` for requests and upgrades and in `src/mitm.js` for CONNECT: a client key with the scope "inference" only gets requests to a model through. It opens no tunnel, and the `Host` it names chooses no provider.
- VPS Control: `classificationPath` in `src/classification-path.js` leaves out empty segments, and `src/server.js` also goes by it for `/v1/oauth/token` and `/api/event_logging`.
- VPS Control: `src/server.js` answers the websocket of Codex with 426, for every key: the relay led to Anthropic and without an account.
- `src/server.js`: the browser dashboard route (`GET /teamclaude/dashboard`) is removed; the Agent Pool app shows the same information.
- `src/server.js`: `GET /teamclaude/chats` lists the session ids seen lately, for the app's Telegram feature.
- `src/stop-guard.js` (new), its call in `forwardRequest` in `src/server.js`, `stopped` in `getStatus` in `src/account-manager.js`, and `stopWhenOut` in `src/index.js`: stops serving when the accounts the user chose are out of quota or, all of them, need a new sign-in.
- `src/pool-rules.js` (new) and its call in `forwardRequest` in `src/server.js`: adds the user's global rules to every model request.
- `src/refresh-lock.js` (new) and its call in `coordinateRefresh` in `src/credential-sync.js`: one renewal of a sign-in at a time among the processes that share the config, saved before the lock goes, and none while a new token could not be saved.
- `shutdown` in `src/index.js` and `finishRenewals` in `src/account-manager.js`: a stopping server starts no renewal and waits up to 10 s for those under way, whose new tokens would be lost, also after a second signal or when nobody reads its output any more.
- `onTokenRefresh` and the `accounts` command in `src/index.js`: they write a renewed token only onto a row that still holds the one it replaces (`replaceable` in `src/refresh-lock.js`).
- `ensureTokenFresh` in `src/account-manager.js`: renews once more when the sign-in it took from the disk has expired too.
- `src/renewal-failure.js` (new), used in `src/account-manager.js` and `src/oauth.js`: why a renewal failed in plain words, never the body of the answer, on the page, to the client and in the log.
- `notRenewed` in `getStatus` in `src/account-manager.js`: why an account with an expired token could not renew it, for the app's page.
- `src/server.js`: `pathRefusal` lets only request targets that are paths be forwarded, checked before an account is chosen.
- `src/server.js` (`relayHead` and its two calls, the refusal in `relayUpgrade`) and `serveLocalAIPassthrough` in `src/local-ai.js`: an answer whose status or headers cannot be passed on gives 502.
- `matchAccounts` in `src/identity.js`, `resolveAccountPin` in `src/server.js` and `id` in the accounts of `getStatus` in `src/account-manager.js`: an account id is taken where a command or a request names one account (not in routes), as a Claude and a Codex account can share a name.
- `src/claude-finder.js` (new), used in `src/index.js`, and the two options in `_spawnSpec` in `src/warmer.js`: keep-warm finds the Claude Code of an editor's extension, reaches the account it is for whatever the user's settings say, and leaves no chat behind.
- `src/warm-limits.js` (new), used in `src/warmer.js`, with `id` in its status and as its pin: keep-warm sends an account one message per window at most, also when the account does not say when that ends, none once its weekly quota is used up, and never through another account that shares its name or person.
- The `message` listener beside the signals in `src/index.js`: `{ type: 'shutdown' }` over IPC ends the server in order, for Windows, where a signal ends it at once.
