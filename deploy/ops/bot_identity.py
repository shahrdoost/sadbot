"""Print a bot's display name/username as Telegram knows it (no token).

    BOT_USERNAME=smartcoatch_bot cat deploy/ops/bot_identity.py | ssh ... \
      "docker exec -i -e PYTHONPATH=/app -e BOT_USERNAME=... sadbot-tgsidecar python3 -"
"""
import asyncio
import os
import shutil
import sys

sys.path.insert(0, "/app")

from telethon import TelegramClient  # noqa: E402
from app import store  # noqa: E402

USERNAME = os.environ["BOT_USERNAME"].lstrip("@")


async def check(acc: str) -> bool:
    src = f"/data/sessions/{acc}.session"
    if not os.path.exists(src):
        return False
    dst = f"/tmp/ident_{acc}.session"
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
        ent = await client.get_entity(USERNAME)
        print(f"username=@{getattr(ent, 'username', '')!s} first_name={getattr(ent, 'first_name', '')!r} bot={getattr(ent, 'bot', False)}")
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
            if await check(acc):
                return
        except Exception as e:  # noqa: BLE001
            print(f"{acc}: ERROR {e}")


asyncio.run(main())
