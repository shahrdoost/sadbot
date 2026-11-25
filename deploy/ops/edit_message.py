"""Edit the text of one channel message (repair tool used after a scrub).

    EDIT_CHANNEL=@mr_trader_here EDIT_ID=3836 EDIT_TEXT_B64=<base64 of the new text>
    cat deploy/ops/edit_message.py | ssh ... "docker exec -i ... python3 -"
"""
import asyncio
import base64
import os
import shutil
import sys

sys.path.insert(0, "/app")

from telethon import TelegramClient  # noqa: E402
from app import store  # noqa: E402

CHANNEL = os.environ["EDIT_CHANNEL"]
MSG_ID = int(os.environ["EDIT_ID"])
TEXT = base64.b64decode(os.environ["EDIT_TEXT_B64"]).decode()


async def edit(acc: str) -> None:
    src = f"/data/sessions/{acc}.session"
    if not os.path.exists(src):
        return
    dst = f"/tmp/edit_{acc}.session"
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
        await client.edit_message(ent, MSG_ID, TEXT)
        print(f"{acc}: edited id={MSG_ID}")
        m = await client.get_messages(ent, ids=MSG_ID)
        if m:
            print("--- new text ---")
            print(m.message or "")
    finally:
        await client.disconnect()
        try:
            os.unlink(dst)
        except OSError:
            pass


async def main() -> None:
    for acc in store.list_account_ids():
        try:
            await edit(acc)
        except Exception as e:  # noqa: BLE001
            print(f"{acc}: ERROR {e}")


asyncio.run(main())
