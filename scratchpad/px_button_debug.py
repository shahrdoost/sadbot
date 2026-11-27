import asyncio, os, shutil
from telethon import TelegramClient

ACC = "9d65f63e35f447ebb1e3d077a6e5184b"


async def main():
    src = f"/data/sessions/{ACC}.session"
    dst = f"/tmp/pxdbg_{ACC}.session"
    shutil.copyfile(src, dst)
    c = TelegramClient(dst.replace(".session", ""), int(os.environ["TG_API_ID"]), os.environ["TG_API_HASH"])
    await c.connect()

    for chat, mid in ((-1004362422574, 4795), (-1001395363861, 52866)):
        m = await c.get_messages(chat, ids=mid)
        print("== msg", chat, mid, "reply_markup:", type(getattr(m, "reply_markup", None)).__name__,
              "buttons:", type(getattr(m, "buttons", None)).__name__)
        rows = getattr(m, "buttons", None)
        print("   .buttons rows:", rows)
        if rows:
            for row in rows:
                for b in row:
                    print("   wrapper:", type(b).__name__, "url=", getattr(b, "url", "<none>"))
        mk = getattr(m, "reply_markup", None)
        for row in getattr(mk, "rows", None) or []:
            for b in getattr(row, "buttons", None) or []:
                print("   raw:", type(b).__name__, "url=", getattr(b, "url", "<none>"))
    await c.disconnect()


asyncio.run(main())
