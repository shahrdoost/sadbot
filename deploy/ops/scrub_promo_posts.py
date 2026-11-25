"""One-off scrub: delete the three reported ad posts from @mr_vpn_here.

Run inside sadbot-tgsidecar (piped from stdin):

    cat deploy/ops/scrub_promo_posts.py | /tmp/sb-ssh root@... \
      "docker exec -i -e PYTHONPATH=/app -e SCRUB_LIMIT=2000 -e APPLY=0 \
       sadbot-tgsidecar python3 -"

Dry-run is the default; set APPLY=1 to actually delete.

Behavior: copies each MTProto session (the live one is locked), scans the last
SCAN_LIMIT messages of the channel, matches the reported ad signatures after
normalizing Persian spelling/digits, prints every match, then deletes them
(APPLY=0 for a dry run). The content_posts ledger is intentionally untouched:
its rows are the dedup guard that keeps the collector from re-posting.
"""
import asyncio
import os
import re
import shutil
import sys

sys.path.insert(0, "/app")

from telethon import TelegramClient  # noqa: E402
from app import store  # noqa: E402

CHANNEL = os.environ.get("SCRUB_CHANNEL", "@mr_vpn_here")
SCAN_LIMIT = int(os.environ.get("SCRUB_LIMIT", "300"))
APPLY = os.environ.get("APPLY", "0") == "1"

FA = "۰۱۲۳۴۵۶۷۸۹"
AR = "٠١٢٣٤٥٦٧٨٩"


def norm(s: str) -> str:
    s = (s or "").lower().replace("\u200c", "")
    s = s.replace("ي", "ی").replace("ك", "ک")
    out = []
    for ch in s:
        if ch in FA:
            out.append(str(FA.index(ch)))
        elif ch in AR:
            out.append(str(AR.index(ch)))
        else:
            out.append(ch)
    return "".join(out)


SIGS = [
    ("blackfriday", lambda t: ("بلک فرایدی" in t or "blackfriday" in t) and ("تخفیف" in t or "ربات خرید" in t)),
    ("derby-bet", lambda t: "دربی بت" in t or "دربیبت" in t),
    ("football-profit", lambda t: "کسب سود روزانه" in t and "فوتبال" in t),
]


async def scrub_account(acc: str) -> None:
    src = f"/data/sessions/{acc}.session"
    if not os.path.exists(src):
        return
    dst = f"/tmp/scrub_{acc}.session"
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
        try:
            ent = await client.get_entity(CHANNEL)
        except Exception as e:  # noqa: BLE001 - session may not know the channel
            print(f"{acc}: no access to {CHANNEL}: {e}")
            return
        hits = []
        async for m in client.iter_messages(ent, limit=SCAN_LIMIT):
            t = norm(m.message or "")
            for name, fn in SIGS:
                if fn(t):
                    first = (m.message or "").strip().splitlines()[0][:70]
                    hits.append((m.id, name, first))
                    break
        print(f"{acc}: {len(hits)} match(es) in last {SCAN_LIMIT} messages")
        for mid, name, first in sorted(hits):
            print(f"  id={mid} [{name}] {first}")
        if APPLY and hits:
            await client.delete_messages(ent, [h[0] for h in hits])
            print(f"{acc}: DELETED {len(hits)} message(s) from {CHANNEL}")
    finally:
        await client.disconnect()
        try:
            os.unlink(dst)
        except OSError:
            pass


async def main() -> None:
    accounts = store.list_account_ids()
    print(f"accounts: {accounts}")
    for acc in accounts:
        try:
            await scrub_account(acc)
        except Exception as e:  # noqa: BLE001 - keep scanning the other sessions
            print(f"{acc}: ERROR {e}")


asyncio.run(main())
