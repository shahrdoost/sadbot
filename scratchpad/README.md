# scratchpad

One-off investigation scripts and fixtures used while debugging the bots. They
are kept for reference: they are **not** part of the build, not covered by CI and
not meant for production use. Run them from the repo root or paste them into a
container with `docker exec -i … python3 -` (see `docs/DEPLOYMENT.md`).

## Rules

- Secrets (`TG_API_ID`, `TG_API_HASH`, sidecar key, panel password) come from the
  environment or from prompts — never hardcode them here.
- Telegram session files are git-ignored (`*.session`); only account ids and
  chat ids are written inline.
- Anything that must survive belongs in `deploy/e2e/` or a `*_test.go`, not here.

## Files

| File | Purpose |
|---|---|
| `gateway_payment.js` | Local express + zibal gateway simulator on port 3334, used to exercise the payment callback flow without the real gateway |
| `ghost_cleanup.sql` | Repairs stuck ghost chats in the dating bot (`@ashnadbot`): closes joined chats with no partner, then removes the ghost rows |
| `proxy_links_e2e.py` | End-to-end demo of the proxy-post fix: three sample posts (dead `Server: Unknown` block, real server block, URL-shaped server) through the real collector |
| `proxy_sample_a.py` | Replays one real “Server: Unknown” + URL-button post through the collector |
| `px_forward_sample.py` | Forwards a real proxy post (with inline URL buttons) between two internal channels |
| `px_button_debug.py` | Prints the inline keyboard a proxy post carries, to verify `Button.url` survives the pipeline |
| `px_entities_debug.py` | Dumps message entities of a proxy post, to check that raw URLs are not duplicated as text |
| `px_send_debug.py` | Sends a single proxy link with a URL button to a test channel |
| `trader_post_send.py` | Posts the “آقای تریدر” strategy text to its channel through the panel API |
| `trader_strategy_post.txt` | The text fixture used by `trader_post_send.py` |
