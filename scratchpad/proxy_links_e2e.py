"""Proxy-link fix demo: 3 sample posts through the real collector pipeline
into @mr_vpn_here (published posts are kept for the user to inspect).

A: "Server: Unknown" block + URL buttons — the @ProxyMTProto pattern; the
   dead block must be replaced by the buttons' real connect links.
B: real-server block — the sidecar must build one "اتصال مستقیم" link and
   drop the "enter this secret" line.
C: URL-shaped server (host/path) — host must be extracted into the link.

Runs inside sadbot-tgsidecar (PYTHONPATH=/app) with SIDECAR_KEY + PANEL_PASS.
"""
import asyncio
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
SRC = "-1004362422574"   # claude-logs (test source channel)
DEST = "-1004463474801"  # @mr_vpn_here
FOLDER = "vpn"

SAMPLE_A = (
    "🔒 پروکسی MTProto جدید\n\n"
    "Server: Unknown\n"
    "Port: 7443\n"
    "Secret: AAAAAAAAAAAAAAAAAAAAABQ=\n\n"
    "برای اتصال رایگان از دکمه‌های زیر استفاده کنید."
)
A_BUTTONS = [
    ("🔒 اتصال ۱", "https://t.me/proxy?server=ccc.horizon555.co.uk&port=8443&secret=eeNEgYdJvXrFGRMCIMJdCQ"),
    ("🔒 اتصال ۲", "https://t.me/proxy?server=91.98.97.225&port=8443&secret=eeNEgYdJvXrFGRMCIMJdCQ"),
]
SAMPLE_B = (
    "🔒 پروکسی MTProto\n\n"
    "Server: 65.21.227.250\n"
    "Port: 443\n"
    "Secret: 3XnnAQIAAQAH8AMDhuJMOt0\n\n"
    "برای اتصال، این سکرت را در تنظیمات پروکسی تلگرام وارد کنید."
)
SAMPLE_C = (
    "🔒 پروکسی MTProto\n\n"
    "Server: http://love.piglio.online/c1c7b0001f2c\n"
    "Port: 443\n"
    "Secret: dd8fbaa0a0124101a02dde083cd3613e09"
)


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


async def send_samples():
    import shutil

    from telethon import Button, TelegramClient

    src = f"/data/sessions/{ACC}.session"
    dst = f"/tmp/proxylinks_{ACC}.session"
    shutil.copyfile(src, dst)
    client = TelegramClient(dst.replace(".session", ""),
                            int(os.environ["TG_API_ID"]), os.environ["TG_API_HASH"])
    await client.connect()
    msg_a = await client.send_message(
        int(SRC), SAMPLE_A,
        buttons=[[Button.url(label, url) for label, url in A_BUTTONS]],
    )
    msg_b = await client.send_message(int(SRC), SAMPLE_B)
    msg_c = await client.send_message(int(SRC), SAMPLE_C)
    await client.disconnect()
    return [m.id for m in (msg_a, msg_b, msg_c)]


def main():
    st, tok = req("POST", f"{PANEL}/auth/login",
                  {"email": "admin@sadbot.local", "password": PASS})
    if st >= 400:
        print("PANEL LOGIN FAILED", st, tok)
        sys.exit(1)
    A = {"Authorization": f"Bearer {tok['access_token']}", "X-Sidecar-Key": KEY}
    sacc = {"X-Sidecar-Key": KEY}

    # ---- snapshot state for exact restore ----
    st, folders = req("GET", f"{SIDECAR}/accounts/{ACC}/folders", headers=sacc)
    vpn_peers = next((f.get("peers") or [] for f in folders.get("folders", [])
                      if f.get("name") == FOLDER), [])
    saved_chats = [("@" + p["username"]) if p.get("username") else p.get("chat_id")
                   for p in vpn_peers]
    print("saved folder peers:", len(saved_chats))

    st, cur = req("GET", f"{PANEL}/bots/{BOT}/content/settings", headers=A)
    body = {k: cur[k] for k in SETTINGS_KEYS}
    body["backfill_limit"] = 20
    body["account_id"] = ACC
    st, r = req("PUT", f"{PANEL}/bots/{BOT}/content/settings", body, headers=A)
    print("settings backfill=20:", st, "ok" if st < 400 else r)

    before = req("GET", f"{PANEL}/bots/{BOT}/content/posts?page=1&size=1",
                 headers=A)[1].get("total", 0)
    print("ledger before:", before)
    base_dest = req("GET", f"{SIDECAR}/accounts/{ACC}/chats/{DEST}/messages?limit=1",
                    headers=sacc)[1].get("messages") or []
    dest_baseline = base_dest[0]["id"] if base_dest else 0
    print("dest baseline msg id:", dest_baseline)

    src_ids = asyncio.run(send_samples())
    print("sample source msg ids:", src_ids)

    # ---- add test source to the folder (replace = saved + claude-logs) ----
    st, r = req("POST", f"{SIDECAR}/accounts/{ACC}/folders",
                {"name": FOLDER, "chats": saved_chats + [SRC]}, headers=sacc)
    print("folder extended:", st, "ok" if st < 400 else r)
    if st >= 400:
        sys.exit(1)

    # ---- wait until ALL three sample rows land in the ledger ----
    want = set(src_ids)
    deadline = time.time() + 300
    ok = True
    while time.time() < deadline:
        st, led = req("GET", f"{PANEL}/bots/{BOT}/content/posts?page=1&size=30",
                      headers=A)
        rows = led.get("posts") or []
        done = {p.get("message_id") for p in rows
                if p.get("source_chat_id") in (-1004362422574, "-1004362422574")
                and p.get("status") in ("published", "no_content", "failed",
                                        "render_failed")}
        if want <= done:
            break
        time.sleep(10)
    else:
        print("WAIT TIMEOUT — samples not all processed; seen:", done)
        ok = False

    st, led = req("GET", f"{PANEL}/bots/{BOT}/content/posts?page=1&size=5", headers=A)
    for p in (led.get("posts") or [])[:5]:
        print("ledger:", p.get("status"), p.get("source_chat_id"), p.get("message_id"),
              "|", (p.get("cleaned_text") or "")[:70].replace("\n", " "))

    # ---- read destination and verify each sample ----
    st, r = req("GET", f"{SIDECAR}/accounts/{ACC}/chats/{DEST}/messages?limit=15",
                headers=sacc)
    msgs = [m for m in (r.get("messages") or []) if m.get("id", 0) > dest_baseline]
    print("\n--- destination (@mr_vpn_here) — posts published in this run ---")

    def find(server_frag):
        for m in msgs:
            urls = m.get("proxy_urls") or []
            if any(server_frag in u for u in urls):
                return m
            if server_frag in (m.get("text") or ""):
                return m
        return None

    checks = [
        ("A unknown+buttons", "horizon555", ["ccc.horizon555.co.uk", "91.98.97.225"],
         ["Server: Unknown"]),
        ("B real server", "65.21.227.250", ["server=65.21.227.250"], ["Server: 65.21"]),
        ("C host from URL", "love.piglio.online", ["server=love.piglio.online"], ["c1c7b0001f2c"]),
    ]
    for name, frag, want_urls, banned in checks:
        m = find(frag)
        if not m:
            print(f"[FAIL] {name}: published message not found")
            ok = False
            continue
        text = m.get("text") or ""
        urls = m.get("proxy_urls") or []
        missing = [w for w in want_urls if not any(w in u for u in urls)]
        leaked = [b for b in banned if b in text]
        good = not missing and not leaked
        ok = ok and good
        print(f"[{'PASS' if good else 'FAIL'}] {name} — msg {m['id']} "
              f"https://t.me/mr_vpn_here/{m['id']}")
        if missing:
            print("   missing urls:", missing, "| got:", urls)
        if leaked:
            print("   leaked plain text:", leaked)
        print("   text:", text[:160].replace("\n", " ⏎ "))

    # ---- cleanup: source msgs + folder + backfill (published posts kept) ----
    for mid in src_ids:
        st, r = req("DELETE", f"{SIDECAR}/accounts/{ACC}/chats/{SRC}/messages/{mid}",
                    headers=sacc)
        print("delete src", mid, ":", st)
    st, r = req("POST", f"{SIDECAR}/accounts/{ACC}/folders",
                {"name": FOLDER, "chats": saved_chats}, headers=sacc)
    print("restore folder:", st, "peers:", len(saved_chats))
    st, cur = req("GET", f"{PANEL}/bots/{BOT}/content/settings", headers=A)
    body = {k: cur[k] for k in SETTINGS_KEYS}
    body["backfill_limit"] = 4  # production value (vpn_add_sources.py)
    body["account_id"] = ACC
    st, r = req("PUT", f"{PANEL}/bots/{BOT}/content/settings", body, headers=A)
    print("restore backfill:", st)

    print("RESULT:", "PASS" if ok else "FAIL")
    sys.exit(0 if ok else 2)


if __name__ == "__main__":
    main()
