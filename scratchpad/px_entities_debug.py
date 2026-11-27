import asyncio, os, shutil
from telethon import TelegramClient

ACC = "9d65f63e35f447ebb1e3d077a6e5184b"


async def main():
    src = f"/data/sessions/{ACC}.session"
    dst = f"/tmp/pxent_{ACC}.session"
    shutil.copyfile(src, dst)
    c = TelegramClient(dst.replace(".session", ""), int(os.environ["TG_API_ID"]), os.environ["TG_API_HASH"])
    await c.connect()
    m = await c.get_messages(-1004463474801, ids=1016)
    print("text repr:", repr(m.message))
    for e in (m.entities or []):
        print(type(e).__name__, "offset", e.offset, "len", e.length,
              "url=", getattr(e, "url", None))
    await c.disconnect()


asyncio.run(main())
