"""Sample A demo: real "Server: Unknown" + URL-buttons post (forwarded to
claude-logs, msg 4802) through the collector — published post must carry the
buttons' numbered connect links instead of the dead block.
"""
import json
import os
import sys
import time
import urllib.error
import urllib.request

PANEL = os.environ.get("PANEL", "http://sadbot-backend:8080/api/v1")
SIDECAR = os.environ.get("SIDECAR", "http://tgsidecar:8000")
KEY = os.environ["SIDECAR_KEY"]
PASS = os.environ["PANEL_PASS"]
BOT = "2d86d7bb-c9e2-4559-89e3-cb78aac3bfb8"
ACC = "9d65f63e35f447ebb1e3d077a6e5184b"
SRC = "-1004362422574"   # claude-logs
DEST = "-1004463474801"  # @mr_vpn_here
FOLDER = "vpn"
FWD_FROM = -1001395363861
FWD_ID = 52866  # real "Server: Unknown" post carrying 3 URL buttons
MSG = None  # set by forward_sample()


def forward_sample():
    import asyncio
    import shutil

    from telethon import TelegramClient

    async def go():
        src = f"/data/sessions/{ACC}.session"
        dst = f"/tmp/pxfwd_{ACC}.session"
        shutil.copyfile(src, dst)
        c = TelegramClient(dst.replace(".session", ""),
                           int(os.environ["TG_API_ID"]), os.environ["TG_API_HASH"])
        await c.connect()
        m = await c.forward_messages(int(SRC), FWD_ID, FWD_FROM)
        await c.disconnect()
        return (m[0].id if isinstance(m, list) else m.id)

    return asyncio.run(go())


def req(method, url, body=None, headers=None, timeout=90):
    h = dict(headers or {})
    data = None
    if body is not None:
        data = json.dumps(body).encode()
        h.setdefault("Content-Type", "application/json")
    r = urllib.request.Request(url, data=data, headers=h, method=method)
    try:
        with urllib.request.urlopen(r, timeout=timeout) as resp:
            return resp.status, json.loads(resp.read() or b"{}")
    except urllib.error.HTTPError as e:
        try:
            return e.code, json.loads(e.read() or b"{}")
        except ValueError:
            return e.code, {"raw": e.read().decode(errors="replace")[:300]}


SETTINGS_KEYS = (
    "version", "folder", "channel", "publish_via", "exclude", "keywords",
    "poll_minutes", "backfill_limit", "min_length", "skip_forwarded",
    "skip_replies", "render_card_summary", "text_only", "brand_key",
    "brand_name_en", "brand_name_fa", "brand_handle", "brand_glow_a",
    "brand_glow_b", "brand_glow_c", "brand_accent", "clean_prompt", "card_prompt")


def main():
    st, tok = req("POST", f"{PANEL}/auth/login",
                  {"email": "admin@sadbot.local", "password": PASS})
    if st >= 400:
        print("PANEL LOGIN FAILED", st, tok)
        sys.exit(1)
    A = {"Authorization": f"Bearer {tok['access_token']}", "X-Sidecar-Key": KEY}
    sacc = {"X-Sidecar-Key": KEY}

    st, folders = req("GET", f"{SIDECAR}/accounts/{ACC}/folders", headers=sacc)
    vpn_peers = next((f.get("peers") or [] for f in folders.get("folders", [])
                      if f.get("name") == FOLDER), [])
    saved_chats = [("@" + p["username"]) if p.get("username") else p.get("chat_id")
                   for p in vpn_peers]
    print("saved folder peers:", len(saved_chats))

    msg = forward_sample()
    print("forwarded sample A as msg", msg)

    st, cur = req("GET", f"{PANEL}/bots/{BOT}/content/settings", headers=A)
    orig = {k: cur[k] for k in SETTINGS_KEYS}
    body = dict(orig)
    body["backfill_limit"] = 20
    body["skip_forwarded"] = False
    body["account_id"] = ACC
    st, r = req("PUT", f"{PANEL}/bots/{BOT}/content/settings", body, headers=A)
    print("settings backfill=20, skip_forwarded=false:", st, "ok" if st < 400 else r)

    base_dest = req("GET", f"{SIDECAR}/accounts/{ACC}/chats/{DEST}/messages?limit=1",
                    headers=sacc)[1].get("messages") or []
    dest_baseline = base_dest[0]["id"] if base_dest else 0
    print("dest baseline msg id:", dest_baseline)

    st, r = req("POST", f"{SIDECAR}/accounts/{ACC}/folders",
                {"name": FOLDER, "chats": saved_chats + [SRC]}, headers=sacc)
    print("folder extended:", st, "ok" if st < 400 else r)

    deadline = time.time() + 300
    status = None
    while time.time() < deadline:
        st, led = req("GET", f"{PANEL}/bots/{BOT}/content/posts?page=1&size=30",
                      headers=A)
        for p in (led.get("posts") or []):
            if (p.get("message_id") == msg
                    and p.get("source_chat_id") in (-1004362422574, "-1004362422574")
                    and p.get("status") in ("published", "no_content", "failed",
                                            "render_failed")):
                status = p.get("status")
                print("ledger row:", status, "|",
                      (p.get("cleaned_text") or "")[:90].replace("\n", " "))
                break
        if status:
            break
        time.sleep(10)
    else:
        print("WAIT TIMEOUT — msg not processed")
        status = None

    ok = False
    if status == "published":
        st, r = req("GET", f"{SIDECAR}/accounts/{ACC}/chats/{DEST}/messages?limit=15",
                    headers=sacc)
        msgs = [m for m in (r.get("messages") or []) if m.get("id", 0) > dest_baseline]
        for m in msgs:
            text = m.get("text") or ""
            urls = m.get("proxy_urls") or []
            if any("horizon555" in u for u in urls):
                servers = ["ccc.horizon555.co.uk", "one.horizon555.co.uk", "91.98.97.225"]
                missing = [s for s in servers if not any(s in u for u in urls)]
                leaked = "Server: Unknown" in text
                ok = not missing and not leaked
                print(f"[{'PASS' if ok else 'FAIL'}] A unknown+buttons — msg {m['id']} "
                      f"https://t.me/mr_vpn_here/{m['id']}")
                if missing:
                    print("   missing servers:", missing, "| got:", urls)
                if leaked:
                    print("   leaked plain text: Server: Unknown")
                print("   text:", text[:200].replace("\n", " ⏎ "))
                break
        else:
            print("[FAIL] A: published message not found")
    else:
        print("[FAIL] A: status =", status)

    # cleanup: restore folder + settings (published post kept for inspection)
    st, r = req("POST", f"{SIDECAR}/accounts/{ACC}/folders",
                {"name": FOLDER, "chats": saved_chats}, headers=sacc)
    print("restore folder:", st, "peers:", len(saved_chats))
    st, cur = req("GET", f"{PANEL}/bots/{BOT}/content/settings", headers=A)
    body = {k: cur[k] for k in SETTINGS_KEYS}
    for k, v in orig.items():
        if k != "version":
            body[k] = v
    body["account_id"] = ACC
    st, r = req("PUT", f"{PANEL}/bots/{BOT}/content/settings", body, headers=A)
    print("restore settings:", st)

    print("RESULT:", "PASS" if ok else "FAIL")
    sys.exit(0 if ok else 2)


if __name__ == "__main__":
    main()
