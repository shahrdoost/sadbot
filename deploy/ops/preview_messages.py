"""Preview messages of a content channel (read-only).

Two modes:
  PREVIEW_IDS=1,2,3        print those messages in full
  PREVIEW_GREP=طوفان|TOFAN scan the last PREVIEW_LIMIT messages and print every
                           message whose normalized text matches the regex

    cat deploy/ops/preview_messages.py | ssh ... \
      "docker exec -i -e PYTHONPATH=/app -e PREVIEW_CHANNEL=@mr_trader_here \
       -e PREVIEW_IDS=3179,3948 sadbot-tgsidecar python3 -"
"""
import asyncio
import os
import re
import shutil
import sys

sys.path.insert(0, "/app")

from telethon import TelegramClient  # noqa: E402
from app import store  # noqa: E402

CHANNEL = os.environ["PREVIEW_CHANNEL"]
IDS = [int(x) for x in os.environ.get("PREVIEW_IDS", "").split(",") if x.strip()]
GREP = os.environ.get("PREVIEW_GREP", "").strip()
LIMIT = int(os.environ.get("PREVIEW_LIMIT", "2000"))
GREP_RE = re.compile(GREP, re.I) if GREP else None


def norm_grep(s: str) -> str:
    return (s or "").replace("\u200c", "")


async def preview_account(acc: str) -> None:
    src = f"/data/sessions/{acc}.session"
    if not os.path.exists(src):
        return
    dst = f"/tmp/preview_{acc}.session"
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
            return
        ent = await client.get_entity(CHANNEL)
        if GREP_RE:
            found = 0
            async for m in client.iter_messages(ent, limit=LIMIT):
                body = m.message or ""
                if GREP_RE.search(norm_grep(body)):
                    found += 1
                    print(f"\n===== id={m.id} date={m.date:%Y-%m-%d %H:%M} media={bool(m.media)}")
                    print(body)
            print(f"\n[{acc}] grep matched {found} message(s) in last {LIMIT}")
            return
        msgs = await client.get_messages(ent, ids=IDS)
        for m in msgs:
            if not m:
                print(f"\n===== id=missing")
                continue
            print(f"\n===== id={m.id} date={m.date:%Y-%m-%d %H:%M} has_media={bool(m.media)}")
            print(m.message or "<no text>")
    finally:
        await client.disconnect()
        try:
            os.unlink(dst)
        except OSError:
            pass


async def main() -> None:
    for acc in store.list_account_ids():
        try:
            await preview_account(acc)
        except Exception as e:  # noqa: BLE001
            print(f"{acc}: ERROR {e}")


asyncio.run(main())
