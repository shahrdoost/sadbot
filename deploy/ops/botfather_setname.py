"""Rename a bot through BotFather from the panel's MTProto session.

    BOT_USERNAME=smartcoatch_bot NEW_BOT_NAME='مربی هوشمند من' \
      cat deploy/ops/botfather_setname.py | ssh ... \
      "docker exec -i -e PYTHONPATH=/app -e BOT_USERNAME=... -e NEW_BOT_NAME=... \
       sadbot-tgsidecar python3 -"

Flow: /setname → pick the bot in BotFather's inline keyboard (paging if the
list is long) → send the new name → print BotFather's answer. Nothing secret
is involved; the bot token is never touched.
"""
import asyncio
import os
import shutil
import sys
import time

sys.path.insert(0, "/app")

from telethon import TelegramClient  # noqa: E402
from app import store  # noqa: E402

BOT = os.environ["BOT_USERNAME"].lstrip("@").lower()
NEW_NAME = os.environ["NEW_BOT_NAME"].strip()
COMMAND = os.environ.get("BOFA_COMMAND", "/setname")
PICK_HINT = os.environ.get("BOFA_PICK_HINT", BOT).lstrip("@").lower()

NEXT_LABELS = {"»", "›", "→", "next", ">"}


async def wait_reply(client, min_id, timeout=30):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        msgs = await client.get_messages("BotFather", min_id=min_id, limit=5)
        if msgs:
            return msgs[0]
        await asyncio.sleep(1)
    raise TimeoutError("BotFather did not answer")


def buttons_of(msg):
    return [b for row in (msg.buttons or []) for b in row]


async def rename(client) -> None:
    start = await client.send_message("BotFather", COMMAND)
    prompt = await wait_reply(client, start.id)
    seen = set()
    for _ in range(8):
        buttons = buttons_of(prompt)
        target = None
        for b in buttons:
            label = (b.text or "").strip().lstrip("@").lower()
            if PICK_HINT and PICK_HINT in label:
                target = b
                break
        if target is not None:
            await target.click()
            prompt = await wait_reply(client, prompt.id)
            sent = await client.send_message("BotFather", NEW_NAME)
            answer = await wait_reply(client, sent.id)
            print("BOTFATHER_ANSWER:")
            print(answer.message or "<no text>")
            return
        nxt = next((b for b in buttons if (b.text or "").strip().lower() in NEXT_LABELS), None)
        if nxt is None or prompt.id in seen:
            break
        seen.add(prompt.id)
        await nxt.click()
        prompt = await wait_reply(client, prompt.id)
    print("BOT_NOT_FOUND_IN_LIST")
    print((prompt.message or "")[:300])


async def main() -> None:
    acc = store.list_account_ids()[0]
    src = f"/data/sessions/{acc}.session"
    dst = f"/tmp/setname_{acc}.session"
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
            raise RuntimeError("session not authorized")
        await rename(client)
    finally:
        await client.disconnect()
        try:
            os.unlink(dst)
        except OSError:
            pass


asyncio.run(main())
