"""Check whether Telegram usernames are free (read-only).

    CHECK_USERNAMES=smartcoach_bot,other_bot \
      cat deploy/ops/username_available.py | ssh ... \
      "docker exec -i -e PYTHONPATH=/app -e CHECK_USERNAMES=... sadbot-tgsidecar python3 -"
"""
import asyncio
import os
import shutil
import sys

sys.path.insert(0, "/app")

from telethon import TelegramClient  # noqa: E402
from telethon.errors import UsernameNotOccupiedError  # noqa: E402
from app import store  # noqa: E402

NAMES = [x.strip().lstrip("@") for x in os.environ.get("CHECK_USERNAMES", "").split(",") if x.strip()]


async def check(acc: str) -> None:
    src = f"/data/sessions/{acc}.session"
    if not os.path.exists(src):
        return
    dst = f"/tmp/uname_{acc}.session"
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
        for name in NAMES:
            try:
                ent = await client.get_entity(name)
                kind = "bot" if getattr(ent, "bot", False) else type(ent).__name__
                print(f"@{name}: TAKEN ({kind})")
            except UsernameNotOccupiedError:
                print(f"@{name}: FREE")
            except ValueError:
                print(f"@{name}: FREE")
            except Exception as e:  # noqa: BLE001
                print(f"@{name}: ERROR {type(e).__name__}")
    finally:
        await client.disconnect()
        try:
            os.unlink(dst)
        except OSError:
            pass


async def main() -> None:
    for acc in store.list_account_ids():
        try:
            await check(acc)
            return
        except Exception as e:  # noqa: BLE001
            print(f"{acc}: ERROR {e}")


asyncio.run(main())
