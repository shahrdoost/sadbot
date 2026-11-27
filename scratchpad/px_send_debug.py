import asyncio, os, shutil
import telethon
from telethon import Button, TelegramClient

ACC = "9d65f63e35f447ebb1e3d077a6e5184b"
SRC = -1004362422574
URL = "https://t.me/proxy?server=ccc.horizon555.co.uk&port=8443&secret=eeNEgYdJvXrFGRMCIMJdCQ"


async def main():
    print("telethon", telethon.__version__)
    src = f"/data/sessions/{ACC}.session"
    dst = f"/tmp/pxsend_{ACC}.session"
    shutil.copyfile(src, dst)
    c = TelegramClient(dst.replace(".session", ""), int(os.environ["TG_API_ID"]), os.environ["TG_API_HASH"])
    await c.connect()

    m1 = await c.send_message(SRC, "DBG1", buttons=[[Button.url("c1", URL)]])
    print("m1", m1.id, "markup:", type(getattr(m1, "reply_markup", None)).__name__)

    m2 = await c.send_message(SRC, "DBG2", buttons=[Button.url("c1", URL)])
    print("m2", m2.id, "markup:", type(getattr(m2, "reply_markup", None)).__name__)

    from telethon.tl.functions.messages import SendMessageRequest
    from telethon.tl.types import (
        KeyboardButtonUrl, KeyboardInlineButton, ReplyInlineMarkup, KeyboardButtonRow,
    )
    try:
        m3 = await c(SendMessageRequest(
            peer=SRC, message="DBG3",
            reply_markup=ReplyInlineMarkup(rows=[KeyboardButtonRow(buttons=[
                KeyboardInlineButton(text="c1", url=URL)])]),
        ))
        mid3 = m3.updates[0].message.id if hasattr(m3, "updates") else "?"
        print("m3 raw-KeyboardInlineButton sent id:", mid3)
    except Exception as e:
        print("m3 ERR", type(e).__name__, e)

    try:
        m4 = await c(SendMessageRequest(
            peer=SRC, message="DBG4",
            reply_markup=ReplyInlineMarkup(rows=[KeyboardButtonRow(buttons=[
                KeyboardButtonUrl(text="c1", url=URL)])]),
        ))
        mid4 = m4.updates[0].message.id if hasattr(m4, "updates") else "?"
        print("m4 raw-KeyboardButtonUrl sent id:", mid4)
    except Exception as e:
        print("m4 ERR", type(e).__name__, e)

    await asyncio.sleep(3)
    for mid in (m1.id, m2.id):
        m = await c.get_messages(SRC, ids=mid)
        print("readback", mid, "markup:", type(getattr(m, "reply_markup", None)).__name__,
              "buttons:", type(getattr(m, "buttons", None)).__name__)
    await c.disconnect()


asyncio.run(main())
