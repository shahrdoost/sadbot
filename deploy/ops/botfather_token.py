"""Find a bot token in the account's BotFather chat (never prints the token).

Runs inside sadbot-tgsidecar with the MTProto user session. BotFather's
creation message carries the HTTP API token; the display name is the user
message a few steps earlier in the same chat, so we look back from each
"Use this token" message for a line equal to BOFA_TARGET_NAME.

Output: BOFA_OUT (default /tmp/botfather_token.json) with
{"name", "username", "token"} — the caller copies it out and deletes it.
Only the name/username are printed here.

    BOFA_TARGET_NAME='مربی هوشمند من' \
      cat deploy/ops/botfather_token.py | ssh ... \
      "docker exec -i -e PYTHONPATH=/app -e BOFA_TARGET_NAME='...' \
       sadbot-tgsidecar python3 -"
"""
import asyncio
import json
import os
import re
import shutil
import sys

sys.path.insert(0, "/app")

from telethon import TelegramClient  # noqa: E402
from app import store  # noqa: E402

TARGET = os.environ.get("BOFA_TARGET_NAME", "").strip()
OUT = os.environ.get("BOFA_OUT", "/tmp/botfather_token.json")
SCAN = int(os.environ.get("BOFA_SCAN", "400"))
TOKEN_RE = re.compile(r"\b(\d{6,}:[A-Za-z0-9_-]{30,})\b")
LINK_RE = re.compile(r"t\.me/([A-Za-z0-9_]{4,})")


async def find(acc: str) -> bool:
    src = f"/data/sessions/{acc}.session"
    if not os.path.exists(src):
        return False
    dst = f"/tmp/bofa_{acc}.session"
    shutil.copyfile(src, dst)
    client = TelegramClient(
        dst[: -len(".session")],
        int(os.environ["TG_API_ID"]),
        os.environ["TG_API_HASH"],
        **store._proxy_args(),
    )
    try:
        await client.connect()
        if not await client.is_user_authorized():
            return False
        msgs = [m async for m in client.iter_messages("BotFather", limit=SCAN)]
        msgs.reverse()  # oldest → newest
        found = []
        for i, m in enumerate(msgs):
            text = m.message or ""
            if "Use this token to access the HTTP API" not in text:
                continue
            tok = TOKEN_RE.search(text)
            if not tok:
                continue
            username = ""
            link = LINK_RE.search(text)
            if link:
                username = link.group(1)
            name = ""
            window = msgs[max(0, i - 8):i]
            for prev in reversed(window):
                if (prev.message or "").strip() == TARGET and TARGET:
                    name = TARGET
                    break
            if not name:
                for prev in reversed(window):
                    cand = (prev.message or "").strip()
                    if 0 < len(cand) <= 64 and TOKEN_RE.search(cand) is None and LINK_RE.search(cand) is None:
                        name = cand
                        break
            found.append({"id": m.id, "name": name, "username": username, "token": tok.group(1)})
        chosen = None
        if TARGET:
            for c in reversed(found):
                if c["name"] == TARGET:
                    chosen = c
                    break
        if chosen is None and found:
            chosen = found[-1]
        if chosen is None:
            print(f"{acc}: no bot-creation message found")
            return False
        with open(OUT, "w", encoding="utf-8") as f:
            json.dump(chosen, f)
        print(f"{acc}: picked id={chosen['id']} name={chosen['name']!r} username=@{chosen['username'] or '?'}")
        print(f"{acc}: wrote token to {OUT}")
        return True
    finally:
        await client.disconnect()
        try:
            os.unlink(dst)
        except OSError:
            pass


async def main() -> None:
    for acc in store.list_account_ids():
        try:
            if await find(acc):
                return
        except Exception as e:  # noqa: BLE001
            print(f"{acc}: ERROR {e}")


asyncio.run(main())
