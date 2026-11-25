"""One-off scrub for reported ad campaigns in a content channel.

Run inside sadbot-tgsidecar (piped from stdin):

    cat deploy/ops/scrub_promo_posts.py | /tmp/sb-ssh root@... \
      "docker exec -i -e PYTHONPATH=/app -e SCRUB_LIMIT=2000 -e APPLY=0 \
       sadbot-tgsidecar python3 -"

Behavior: copies each MTProto session (the live one is locked), scans the last
SCRUB_LIMIT messages of the channel, matches the reported ad signatures after
normalizing Persian spelling/digits, prints every match, then deletes them.
Set APPLY=1 to actually delete (dry-run is the default).
SCRUB_DELETE_IDS=1,2,3 deletes explicit ids in addition to signature matches
(review them first with deploy/ops/preview_messages.py).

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
# explicit ids to delete in addition to the signature matches, for one-off
# cleanups of ads the signatures do not cover (reviewed with the preview tool)
DELETE_IDS = {
    int(x)
    for x in os.environ.get("SCRUB_DELETE_IDS", "").replace(" ", "").split(",")
    if x
}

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
    ("match-fixing", lambda t: "تبانی" in t or ("صد درصد" in t and "شرط" in t)),
    ("signal-channel-join", lambda t: ("چنل" in t and "عضو" in t) or "سیگنال رایگان" in t or ("رایگان" in t and ("سیگنال" in t or "تحلیل" in t))),
]

# standalone source-credit lines, e.g. «اختصاصی از تیم طوفان 🌪 TOFAN CHANNEL».
# «از» is required: config posts start with «✅ اختصاصی کانال 🔱» ("exclusive
# to this channel"), which is not a credit and must never be rewritten.
ATTR_RE = re.compile(r"(?im)^[^\w\s]{0,4}\s*اختصاصی\s+از\s*(?:تیم|کانال)[^\n]*$")
# bare foreign channel/team line
FOREIGN_RE = re.compile(r"(?m)^\s*[A-Z0-9][A-Z0-9 ._|/&-]{2,}\s+(?:CHANNEL|TEAM)\s*$")
# inline English credit: «BTC 4h analysis by eman from TOFAN TEAM»
EN_CREDIT_RE = re.compile(
    r"\s*\b[Bb][Yy]\s+[A-Za-z0-9_.]+(?:\s+[A-Za-z0-9_.]+){0,2}\s+"
    r"[Ff][Rr][Oo][Mm]\s+[A-Z][A-Z0-9 ._&-]*\s+[Tt][Ee][Aa][Mm]\b"
)


# the channel's own promo footer («@mr_trader_here ✅ آپدیت‌های روز …»)
FOOTER_RE = re.compile(r"(?i)^\s*@\S+.*(?:دنبال|آپدیت|follow)")


def insert_credit_before_footer(res: str, credit: str) -> str:
    lines = res.splitlines()
    idx = -1
    for i in range(len(lines) - 1, -1, -1):
        if lines[i].strip():
            idx = i
            break
    if idx >= 0 and FOOTER_RE.match(lines[idx]):
        lines[idx:idx] = [credit, ""]
        return "\n".join(lines).strip()
    return f"{res}\n\n{credit}"


def rebrand_credit(text: str) -> tuple[str, bool]:
    credit = f"اختصاصی از تیم {BRAND_CREDIT}" if BRAND_CREDIT else ""
    replaced = False
    if EN_CREDIT_RE.search(text):
        text = EN_CREDIT_RE.sub("", text).strip()
        replaced = True
    if not replaced and "اختصاصی" not in text and not FOREIGN_RE.search(text):
        return text, False
    out, credited = [], False
    for ln in text.splitlines():
        if ATTR_RE.match(ln):
            replaced = True
            if credit and not credited:
                out.append(credit)
                credited = True
            continue
        if FOREIGN_RE.match(ln):
            replaced = True
            continue
        out.append(ln)
    res = re.sub(r"\n{3,}", "\n\n", "\n".join(out).strip())
    if replaced and not credited and credit and res:
        res = insert_credit_before_footer(res, credit)
    return res, replaced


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
            first = raw.strip().splitlines()[0][:70] if raw.strip() else "<no text>"
            if m.id in DELETE_IDS:
                hits.append((m.id, "explicit-id", first))
                continue
            # a post whose whole body is the brand footer is junk (the source
            # text was only links/branding) — «اینم متن بدرد نخوریه»
            body = [ln for ln in raw.splitlines() if ln.strip() and not FOOTER_RE.match(ln)]
            if raw.strip() and not body:
                hits.append((m.id, "empty-body", "<footer only>"))
                continue
            matched = None
            for name, fn in SIGS:
                if fn(t):
                    matched = name
                    break
            if matched:
                hits.append((m.id, matched, first))
                continue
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
