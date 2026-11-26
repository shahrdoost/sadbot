"""Billing E2E: the coach paywall, a dev-mode purchase and the unlocked action.

Run inside sadbot-tgsidecar, one phase per invocation. Prepare the quota with
SQL first (see the two snippets below) because the wall only appears at the
limit:

    # phase 1: free plans used up
    UPDATE bot_end_users
       SET state = jsonb_set(jsonb_set(state, '{data,quotas,free_plans_used}', '2'::jsonb),
                             '{data,quotas,plan_credits}', '0'::jsonb)
     WHERE bot_id='8d0af4c2-ab81-4a3a-946d-bce3df2ceb33' AND telegram_id=906919989;

    # phase 2: both free revisions used up
    UPDATE bot_end_users
       SET state = jsonb_set(jsonb_set(state, '{data,quotas,revisions_used}', '2'::jsonb),
                             '{data,quotas,revision_credits}', '0'::jsonb)
     WHERE bot_id='8d0af4c2-ab81-4a3a-946d-bce3df2ceb33' AND telegram_id=906919989;

    cat deploy/e2e/flow_billing.py | docker exec -i -e PYTHONPATH=/app \
      sadbot-tgsidecar python3 - plan
    cat deploy/e2e/flow_billing.py | docker exec -i -e PYTHONPATH=/app \
      sadbot-tgsidecar python3 - revise

The purchase itself is instant because PAYMENT_DEV_MODE=true whitelists the
test account. Without dev mode the paywall still creates a real gateway
payment; check the «بررسی پرداخت» button instead of an instant credit.
"""
import asyncio
import os
import shutil
import sys
import time

sys.path.insert(0, "/app")
from telethon import TelegramClient  # noqa: E402

ACCOUNT_ID = "9d65f63e35f447ebb1e3d077a6e5184b"
BOT = os.environ.get("COACH_BOT", "smartcoatch_bot").lstrip("@")
API_ID = int(os.environ["TG_API_ID"])
API_HASH = os.environ["TG_API_HASH"]
PHASE = sys.argv[1] if len(sys.argv) > 1 else "plan"

NEW_PLAN = "🔄 برنامه جدید"
EDIT_PLAN = "✏️ اصلاح برنامه"
REVISION = "فشار خون دارم، حرکات سنگین رو کم کن"


async def main():
    src = f"/data/sessions/{ACCOUNT_ID}.session"
    dst = f"/tmp/bill_{ACCOUNT_ID}.session"
    shutil.copyfile(src, dst)
    c = TelegramClient(dst.replace(".session", ""), API_ID, API_HASH)
    await c.connect()
    e = await c.get_entity(BOT)
    checks = []

    def rec(name, ok, note=""):
        checks.append((name, ok))
        print(("PASS " if ok else "FAIL ") + name + ((" — " + str(note)) if note else ""))

    def dump(tag, msgs):
        print(f"--- {tag}")
        for mid in sorted(msgs):
            print("   ", mid, msgs[mid].replace("\n", " | ")[:300])

    async def new_ids(before):
        msgs = [m async for m in c.iter_messages(e, limit=40)]
        return {m.id: (m.message or "").strip()
                for m in msgs if not m.out and m.id not in before and m.message}

    async def send(label):
        before = {m.id async for m in c.iter_messages(e, limit=40)}
        await c.send_message(e, label)
        return before

    async def wait_for(before, needles, wait=180.0, quiet=6.0):
        """Collect replies until one of `needles` appears, then let it settle."""
        deadline = time.time() + wait
        got = {}
        while time.time() < deadline:
            got.update(await new_ids(before))
            if needles and any(n in t for t in got.values() for n in needles):
                await asyncio.sleep(quiet)
                got.update(await new_ids(before))
                break
            await asyncio.sleep(1.0)
        return got

    if PHASE == "plan":
        got = await wait_for(await send(NEW_PLAN),
                             ["پرداخت آزمایشی تایید شد", "در دسترس نیست", "ناموفق"])
        dump("paywall(plan)", got)
        joined = " ".join(got.values())
        rec("plan paywall shown", "سهمیهٔ برنامه‌های رایگانت تمام شده" in joined)
        rec("plan price 250k", "۲۵۰٬۰۰۰" in joined)
        rec("dev payment confirmed", "پرداخت آزمایشی تایید شد" in joined)

        got = await wait_for(await send(NEW_PLAN),
                             ["برنامهٔ تمرینی", "ناموفق", "در دسترس نیست"], wait=240)
        dump("plan-after-credit", got)
        rec("plan generated from purchased credit",
            "برنامهٔ تمرینی" in " ".join(got.values()))
    else:
        await send(EDIT_PLAN)
        got = await wait_for(await send(REVISION),
                             ["پرداخت آزمایشی تایید شد", "در دسترس نیست", "ناموفق"])
        dump("paywall(revisions)", got)
        joined = " ".join(got.values())
        rec("revision paywall shown", "۲ اصلاح این برنامه تموم شده" in joined)
        rec("revision price 150k", "۱۵۰٬۰۰۰" in joined)
        rec("dev payment confirmed", "پرداخت آزمایشی تایید شد" in joined)

        await send(EDIT_PLAN)
        got = await wait_for(await send(REVISION),
                             ["برنامهٔ تمرینی", "ناموفق"], wait=240)
        dump("revision-after-credit", got)
        rec("revision applied from purchased pack",
            "برنامهٔ تمرینی" in " ".join(got.values()))

    ok = sum(1 for _, v in checks if v)
    print(f"BILLING_E2E[{PHASE}]: {'PASS' if ok == len(checks) else 'FAIL'} ({ok}/{len(checks)})")
    await c.disconnect()


asyncio.run(main())
