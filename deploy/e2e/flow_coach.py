"""Targeted flow test: coach onboarding + LLM plan + revision.

Piped into sadbot-tgsidecar as stdin:

    cat deploy/e2e/flow_coach.py | ssh ... \
      "docker exec -i -e PYTHONPATH=/app sadbot-tgsidecar python3 -"

The LLM calls can take a while, so the confirm/revision steps wait up to
120 seconds each. Nothing is written to the database by the test itself.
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
RESULTS = []


def open_client():
    src = f"/data/sessions/{ACCOUNT_ID}.session"
    dst = f"/tmp/e2e_coach_{ACCOUNT_ID}.session"
    shutil.copyfile(src, dst)
    return TelegramClient(dst.replace(".session", ""), API_ID, API_HASH)


class D:
    def __init__(self, client, user):
        self.c = client
        self.u = user
        self.e = None
        self.mk = None
        self.mk_id = None

    async def open(self):
        self.e = await self.c.get_entity(self.u)

    async def snap(self):
        s = {}
        async for m in self.c.iter_messages(self.e, limit=30):
            if m.out:
                continue
            s[m.id] = ((m.message or "").strip(), m.edit_date)
        return s

    def _track(self, msgs):
        best_id, best_mk = None, None
        for m in msgs:
            if not m.out and m.reply_markup is not None:
                if best_id is None or m.id > best_id:
                    best_id, best_mk = m.id, m.reply_markup
        if best_id is not None:
            self.mk, self.mk_id = best_mk, best_id

    async def _collect(self, before, wait, want=None):
        texts, deadline = [], time.time() + wait
        seen = set()
        while time.time() < deadline:
            cur = await self.snap()
            new = [t for mid, (t, _) in cur.items()
                   if mid not in before and mid not in seen and t]
            for mid, (t, _) in cur.items():
                if mid not in before and t:
                    seen.add(mid)
            if new:
                texts.extend(new)
                # Without a target, settle after the first response. With one
                # (the plan title), keep waiting through «⏳ generating» until
                # the model answer actually arrives.
                joined = "\n".join(texts)
                if want is None or want in joined:
                    deadline = min(deadline, time.time() + 4.0)
            await asyncio.sleep(1.0)
        msgs = [m async for m in self.c.iter_messages(self.e, limit=15)]
        self._track(msgs)
        return {"ok": bool(texts), "texts": texts}

    async def send(self, text, wait=15.0, want=None):
        before = await self.snap()
        await self.c.send_message(self.e, text)
        return await self._collect(before, wait, want)

    def labels(self):
        out = []
        if self.mk:
            for row in self.mk.rows:
                for b in row.buttons:
                    out.append((getattr(b, "text", "") or "").strip())
        return out


def rec(name, resp, expect=1, contains=None):
    joined = "\n".join(resp.get("texts") or [])
    ok = resp.get("ok") and len(resp.get("texts") or []) >= expect
    if contains and contains not in joined:
        ok = False
    RESULTS.append((name, "PASS" if ok else "FAIL", joined[:160]))
    print(f"  {'✅' if ok else '❌'} {name:42} {joined[:110]!r}", flush=True)
    return ok


async def main():
    c = open_client()
    await c.connect()
    if not await c.is_user_authorized():
        raise SystemExit("session not authorized")
    d = D(c, BOT)
    await d.open()

    # Start from a clean profile so the run is deterministic even if an earlier
    # attempt stopped mid-onboarding.
    r = await d.send("/new", wait=20.0)
    rec("/new", r, contains="مربی هوشمند")
    r = await d.send("/start", wait=20.0)
    rec("/start", r)

    answers = [
        ("gender", "👨 مرد"),
        ("age", "۲۸"),
        ("height", "۱۷۵"),
        ("weight", "۷۲.۵"),
        ("goal", "💪 عضله‌سازی"),
        ("activity", "🏃 فعال (ورزش ۳ بار در هفته)"),
        ("days", "۴ روز"),
        ("equipment", "🏋️ باشگاه کامل"),
        ("sport", "🏋️ بدنسازی / فیتنس"),
        ("level", "🟡 متوسط"),
        ("health", "ندارم"),
    ]
    for name, text in answers:
        r = await d.send(text, wait=25.0)
        rec(f"answer:{name}", r)

    # Summary screen.
    summary_labels = d.labels()
    if "✅ تایید و ساخت برنامه" not in summary_labels:
        rec("summary-keyboard", {"ok": False, "texts": [str(summary_labels)]})
    else:
        rec("summary-keyboard", {"ok": True, "texts": [str(summary_labels)]})

    # The LLM may take up to ~45s; 120s covers retries/slow models.
    r = await d.send("✅ تایید و ساخت برنامه", wait=120.0, want="برنامهٔ تمرینی")
    rec("generate-plan", r, contains="برنامهٔ تمرینی")

    main_labels = d.labels()
    if "📋 برنامه من" not in main_labels:
        rec("plan-keyboard", {"ok": False, "texts": [str(main_labels)]})
    else:
        rec("plan-keyboard", {"ok": True, "texts": [str(main_labels)]})

    # Free text after a plan must be treated as a revision request.
    r = await d.send("فشار خون دارم، حرکات سنگین رو کم کن", wait=120.0, want="برنامهٔ تمرینی")
    rec("revise-plan", r, contains="برنامهٔ تمرینی")

    fails = [x for x in RESULTS if x[1] != "PASS"]
    print(f"\nCOACH_E2E: {'PASS' if not fails else 'FAIL'} "
          f"({len(RESULTS) - len(fails)}/{len(RESULTS)})", flush=True)
    if fails:
        for name, status, note in fails:
            print(f"  {status} {name}: {note}", flush=True)
        raise SystemExit(1)

    await c.disconnect()


asyncio.run(main())
