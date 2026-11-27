import asyncio, json, os, shutil, urllib.request
from telethon import TelegramClient

ACC = "9d65f63e35f447ebb1e3d077a6e5184b"
SRC = -1001395363861
DST = -1004362422574
FWD = 52866  # real "Server: Unknown" post carrying 3 URL buttons


async def main():
    src = f"/data/sessions/{ACC}.session"
    dst = f"/tmp/pxfwd_{ACC}.session"
    shutil.copyfile(src, dst)
    c = TelegramClient(dst.replace(".session", ""), int(os.environ["TG_API_ID"]), os.environ["TG_API_HASH"])
    await c.connect()
    m = await c.forward_messages(DST, FWD, SRC)
    mid = m[0].id if isinstance(m, list) else m.id
    print("forwarded as", mid)
    await c.disconnect()
    return mid


mid = asyncio.run(main())
key = os.environ["KEY"]
r = urllib.request.Request(
    f"http://localhost:8000/accounts/{ACC}/chats/{DST}/messages?limit=3",
    headers={"X-Sidecar-Key": key})
msgs = json.load(urllib.request.urlopen(r, timeout=60)).get("messages") or []
for m in msgs:
    if m["id"] == mid:
        print("readback proxy_urls:", m.get("proxy_urls"))
        print("readback text:", (m.get("text") or "")[:80].replace("\n", " "))

# delete junk LLM-chatter post 1013 from the public channel
r = urllib.request.Request(
    f"http://localhost:8000/accounts/{ACC}/chats/-1004463474801/messages/1013",
    method="DELETE", headers={"X-Sidecar-Key": key})
print("delete 1013:", urllib.request.urlopen(r, timeout=60).status)
