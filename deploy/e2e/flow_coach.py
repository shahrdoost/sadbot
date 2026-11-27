"""Targeted flow test: coach onboarding + LLM plan + revision.

Piped into sadbot-tgsidecar as stdin:

    cat deploy/e2e/flow_coach.py | ssh ... \
      "docker exec -i -e PYTHONPATH=/app sadbot-tgsidecar python3 -"

The LLM calls can take a while, so the confirm/revision steps wait up to
120 seconds each. Nothing is written to the database by the test itself.
"""
import asyncio
import io
import os
import shutil
import sys
import time

sys.path.insert(0, "/app")

from telethon import TelegramClient  # noqa: E402
from telethon.tl.types import DocumentAttributeFilename  # noqa: E402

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

    async def file(self, data, name, caption="", wait=150.0):
        before = await self.snap()
        await self.c.send_file(
            self.e, io.BytesIO(data), force_document=True, caption=caption,
            mime_type="application/pdf",
            attributes=[DocumentAttributeFilename(name)])
        return await self._collect(before, wait)

    def labels(self):
        out = []
        if self.mk:
            for row in self.mk.rows:
                for b in row.buttons:
                    out.append((getattr(b, "text", "") or "").strip())
        return out

    async def ids(self):
        return {m.id async for m in self.c.iter_messages(self.e, limit=60)}

    async def photos_since(self, before, wait=90.0, settle=5.0):
        # Individual photos arrive over several seconds. Keep collecting until
        # no new photo has appeared for `settle` seconds. Only ids newer than
        # the click matter — a fixed history window would pick up old photos.
        min_id = max(before) if before else 0
        deadline = time.time() + wait
        got, last_new = {}, 0.0
        while time.time() < deadline:
            msgs = [m async for m in self.c.iter_messages(self.e, limit=80)]
            cur = {m.id: m for m in msgs if not m.out and m.id > min_id and m.photo}
            if len(cur) > len(got):
                got, last_new = cur, time.time()
            elif got and last_new and time.time() - last_new >= settle:
                break
            await asyncio.sleep(0.5)
        return list(got.values())


def make_pdf(lines):
    """Tiny one-page PDF with Helvetica text (for the programs upload test)."""
    content = "BT /F1 12 Tf 50 760 Td 14 TL " + " ".join(
        "(%s) Tj T*" % l.replace("(", "\\(").replace(")", "\\)") for l in lines
    ) + " ET"
    objs = [
        b"<< /Type /Catalog /Pages 2 0 R >>",
        b"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
        b"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
        b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
        ("<< /Length %d >>\nstream\n%s\nendstream" % (len(content), content)).encode(),
    ]
    out = bytearray(b"%PDF-1.4\n")
    offsets = []
    for i, o in enumerate(objs, 1):
        offsets.append(len(out))
        out += ("%d 0 obj\n" % i).encode() + o + b"\nendobj\n"
    xref = len(out)
    out += ("xref\n0 %d\n" % (len(objs) + 1)).encode() + b"0000000000 65535 f \n"
    for off in offsets:
        out += ("%010d 00000 n \n" % off).encode()
    out += ("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n" % (len(objs) + 1, xref)).encode()
    return bytes(out)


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
    ]
    for name, text in answers:
        r = await d.send(text, wait=25.0)
        rec(f"answer:{name}", r)

    # Intermediate users must be asked for their old program (photo/PDF).
    if "عکس یا PDF" not in "\n".join(r.get("texts") or []):
        rec("programs-prompt", {"ok": False, "texts": [str(r.get("texts"))]})
    else:
        rec("programs-prompt", {"ok": True, "texts": ["prompt ok"]})

    pdf = make_pdf([
        "Previous program - Week 1",
        "Day 1: Squat 3x10, Bench press 3x8, Plank 3x40s",
        "Day 2: Deadlift 3x5, Pull-ups 3x6",
        "Day 3: Running 5km easy",
    ])
    r = await d.file(pdf, "previous_plan.pdf", caption="برنامه قبلی من")
    rec("program-file-analyzed", r, contains="دریافت و تحلیل شد")

    r = await d.send("✅ تمام شد، ادامه بده", wait=25.0)
    rec("programs-done", r, contains="۱۱ از ۱۱")

    r = await d.send("ندارم", wait=25.0)
    rec("answer:health", r)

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

    # Profile and subscription status must be reachable straight from the menu.
    has_both = "👤 پروفایل من" in main_labels and "💳 اشتراک من" in main_labels
    rec("profile-account-buttons", {"ok": has_both, "texts": [str(main_labels)]})
    r = await d.send("👤 پروفایل من", wait=20.0, want="پروفایل من")
    rec("profile-screen", r, contains="جنسیت")
    r = await d.send("💳 اشتراک من", wait=20.0, want="وضعیت اشتراک")
    rec("account-screen", r, contains="برنامه‌های رایگان باقی‌مانده")
    # The subscription screen is also the upgrade screen (live price + buy button).
    rec("account-upgrade", r, contains="ارتقا اشتراک")

    # Multi-person: the people screen lists the active member and offers adding one.
    r = await d.send("👥 افراد", wait=20.0, want="افراد تحت مدیریت")
    rec("members-screen", r, contains="خودم")
    member_labels = d.labels()
    if "➕ افزودن نفر" not in member_labels:
        rec("members-add-button", {"ok": False, "texts": [str(member_labels)]})
    else:
        rec("members-add-button", {"ok": True, "texts": [str(member_labels)]})
    # Back to a menu whose buttons the next steps expect.
    r = await d.send("🏠 منوی اصلی", wait=15.0)

    # Every movement in the plan should come with its picture (media group).
    before_photos = await d.ids()
    r = await d.send("🖼 عکس حرکات", wait=30.0, want="تصاویر")
    rec("images-button", r, contains="تصاویر")
    photos = await d.photos_since(before_photos)
    photos.sort(key=lambda m: m.id)
    caption = (photos[0].message or "").strip() if photos else ""
    caps = [(m.message or "").strip() for m in photos]
    texts = r.get("texts") or []
    no_legend = not any("حرکات ۱ تا" in t for t in texts)
    numbered = bool(caps) and all(c[:1] and c[:1].isdigit() for c in caps)
    rec("exercise-images", {"ok": len(photos) >= 1 and no_legend and numbered,
                            "texts": [f"{len(photos)} photos; no_legend={no_legend}; numbered={numbered}; first caption={caption[:80]!r}"]})

    # Free text after a plan must be treated as a revision request.
    r = await d.send("فشار خون دارم، حرکات سنگین رو کم کن", wait=120.0, want="برنامهٔ تمرینی")
    rec("revise-plan", r, contains="برنامهٔ تمرینی")

    # The uploaded old program and both generated plans must be visible.
    r = await d.send("/history", wait=25.0)
    rec("history", r, contains="تاریخچهٔ تمرین")
    r = await d.send("📄 تاریخچه تمرین", wait=25.0)
    rec("history-button", r, contains="برنامه‌های قبلی")

    fails = [x for x in RESULTS if x[1] != "PASS"]
    print(f"\nCOACH_E2E: {'PASS' if not fails else 'FAIL'} "
          f"({len(RESULTS) - len(fails)}/{len(RESULTS)})", flush=True)
    if fails:
        for name, status, note in fails:
            print(f"  {status} {name}: {note}", flush=True)
        raise SystemExit(1)

    await c.disconnect()


asyncio.run(main())
