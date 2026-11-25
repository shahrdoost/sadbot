"""One-off scrub for reported ad campaigns in a content channel.

Run inside sadbot-tgsidecar (piped from stdin):

    cat deploy/ops/scrub_promo_posts.py | /tmp/sb-ssh root@... \
      "docker exec -i -e PYTHONPATH=/app -e SCRUB_LIMIT=2000 -e APPLY=0 \
       sadbot-tgsidecar python3 -"

Behavior: copies each MTProto session (the live one is locked), scans the last
SCRUB_LIMIT messages of the channel, matches the reported ad signatures after
normalizing Persian spelling/digits, prints every match, then deletes them.
Set APPLY=1 to actually delete (dry-run is the default).

It also rebrands a reposted analysis that credits another team: a line like
«اختصاصی از تیم طوفان 🌪 TOFAN CHANNEL» is replaced with
«اختصاصی از تیم $BRAND_CREDIT» (pass the brand's Persian name) via edit_message.
Bare foreign "TOFAN CHANNEL" lines are dropped.

The content_posts ledger is intentionally untouched: its rows are the dedup
guard that keeps the collector from re-posting.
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
BRAND_CREDIT = os.environ.get("BRAND_CREDIT", "").strip()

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


# delete signatures — one per reported ad campaign
SIGS = [
    ("blackfriday", lambda t: ("بلک فرایدی" in t or "blackfriday" in t) and ("تخفیف" in t or "ربات خرید" in t)),
    ("derby-bet", lambda t: "دربی بت" in t or "دربیبت" in t),
    ("football-profit", lambda t: "کسب سود روزانه" in t and "فوتبال" in t),
    ("toobit-giveaway", lambda t: ("toobit" in t or "توبیت" in t) and ("جایزه" in t or "کوپن" in t or "بونس" in t)),
    ("trading-course", lambda t: "نقشه سودگیری" in t or "ربات نوسان" in t),
]

# standalone source-credit lines, e.g. «اختصاصی از تیم طوفان 🌪 TOFAN CHANNEL»
ATTR_RE = re.compile(r"(?im)^[^\w\s]{0,4}\s*اختصاصی\s*(?:از\s*)?(?:تیم|کانال)[^\n]*$")
# bare foreign channel/team line
FOREIGN_RE = re.compile(r"(?m)^\s*[A-Z0-9][A-Z0-9 ._|/&-]{2,}\s+(?:CHANNEL|TEAM)\s*$")


def rebrand_credit(text: str) -> tuple[str, bool]:
    if "اختصاصی" not in text and not FOREIGN_RE.search(text):
        return text, False
    credit = f"اختصاصی از تیم {BRAND_CREDIT}" if BRAND_CREDIT else ""
    out, credited, changed = [], False, False
    for ln in text.splitlines():
        if ATTR_RE.match(ln):
            changed = True
            if credit and not credited:
                out.append(credit)
                credited = True
            continue
        if FOREIGN_RE.match(ln):
            changed = True
            continue
        out.append(ln)
    return "\n".join(out).strip(), changed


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
        hits, edits = [], []
        async for m in client.iter_messages(ent, limit=SCAN_LIMIT):
            raw = m.message or ""
            t = norm(raw)
            for name, fn in SIGS:
                if fn(t):
                    first = raw.strip().splitlines()[0][:70]
                    hits.append((m.id, name, first))
                    break
            new_text, changed = rebrand_credit(raw)
            if changed and new_text and new_text != raw.strip():
                edits.append((m.id, new_text))
        print(f"{acc}: {len(hits)} delete match(es), {len(edits)} rebrand(s) in last {SCAN_LIMIT} messages")
        for mid, name, first in sorted(hits):
            print(f"  DEL id={mid} [{name}] {first}")
        for mid, new_text in sorted(edits):
            print(f"  EDIT id={mid} -> {new_text.splitlines()[-1][:70]}")
        if APPLY and hits:
            await client.delete_messages(ent, [h[0] for h in hits])
            print(f"{acc}: DELETED {len(hits)} message(s) from {CHANNEL}")
        if APPLY:
            for mid, new_text in edits:
                try:
                    await client.edit_message(ent, mid, new_text)
                    print(f"{acc}: REBRANDED id={mid}")
                except Exception as e:  # noqa: BLE001 - keep going on one failure
                    print(f"{acc}: edit id={mid} failed: {e}")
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
