"""Restore the «✅ اختصاصی کانال 🔱» header on config posts.

An earlier rebrandCredit bug rewrote that header to «اختصاصی از تیم …».
The repair only touches a line that starts with «اختصاصی از تیم»; everything
else is left byte-for-byte.

    REPAIR_CHANNEL=@mr_vpn_here REPAIR_IDS=23728,23729,23730 \
      cat deploy/ops/repair_config_headers.py | ssh ... \
      "docker exec -i -e PYTHONPATH=/app ... python3 -"
"""
import asyncio
import os
import shutil
import sys

sys.path.insert(0, "/app")

from telethon import TelegramClient  # noqa: E402
from app import store  # noqa: E402

CHANNEL = os.environ["REPAIR_CHANNEL"]
IDS = [int(x) for x in os.environ.get("REPAIR_IDS", "").split(",") if x.strip()]
HEADER = os.environ.get("REPAIR_HEADER", "✅ اختصاصی کانال 🔱")


async def repair(acc: str) -> None:
    src = f"/data/sessions/{acc}.session"
    if not os.path.exists(src):
        return
    dst = f"/tmp/repair_{acc}.session"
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
        for m in await client.get_messages(ent, ids=IDS):
            if not m:
                print(f"id missing")
                continue
            lines = (m.message or "").splitlines()
            changed = False
            for i, ln in enumerate(lines):
                if ln.strip().startswith("اختصاصی از تیم"):
                    lines[i] = HEADER
                    changed = True
            if not changed:
                print(f"id={m.id}: no corrupted header")
                continue
            await client.edit_message(ent, m.id, "\n".join(lines))
            print(f"id={m.id}: header restored")
    finally:
        await client.disconnect()
        try:
            os.unlink(dst)
        except OSError:
            pass


async def main() -> None:
    for acc in store.list_account_ids():
        try:
            await repair(acc)
        except Exception as e:  # noqa: BLE001
            print(f"{acc}: ERROR {e}")


asyncio.run(main())
