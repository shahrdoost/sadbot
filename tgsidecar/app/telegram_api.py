import os
import re
import tempfile
from pathlib import Path
from typing import Optional

from fastapi import APIRouter, Depends, Header, HTTPException
from fastapi.responses import FileResponse
from starlette.background import BackgroundTask
from pydantic import BaseModel
from telethon import Button, errors
from telethon.tl.types import MessageEntityPre, MessageEntityTextUrl

from . import store
from .schemas import (
    LoginCompleteRequest,
    LoginStartRequest,
    UserInfo,
    serialize_chat,
    serialize_message,
    serialize_user,
)

router = APIRouter()

MAX_PHOTO_BYTES = 10 * 1024 * 1024


def require_key(x_sidecar_key: Optional[str] = Header(default=None)) -> None:
    if not store.SIDECAR_KEY or x_sidecar_key != store.SIDECAR_KEY:
        raise HTTPException(status_code=401, detail="unauthorized")


def flood(e: errors.FloodWaitError) -> HTTPException:
    return HTTPException(status_code=429, detail={"error": "FLOOD_WAIT", "seconds": e.seconds})


# protocol URIs users tap-to-copy out of the channel
_CONFIG_URI_RE = re.compile(
    r"(?:vless|vmess|ss|ssr|trojan|tuic|hysteria2?|wireguard|wg|socks)://[^\s]+",
    re.IGNORECASE,
)
_URI_TRAIL = ")]}>,.،؛!؟:;\"'"


def _utf16_len(s: str) -> int:
    return len(s.encode("utf-16-le")) // 2


# MTProto proxy blocks ("Server: x / Port: 1 / Secret: abc") → one tappable
# proxy link. Telegram clients open the connect dialog straight from it,
# while pasted Server/Port/Secret text needs manual entry.
# ^\W* tolerates emoji/bullet prefixes ("🖥 سرور: …"). The host value is
# optional: sources often ship a broken "Server:" line and put the real
# endpoint on a URL button — that dead block must be dropped, not published.
_PROXY_HOST_RE = re.compile(
    r"^\W*(?:server|host|سرور|هاست|آدرس\s*سرور|آی\s*پی|آیپی)"
    r"(?:\s*(?:ip|address|آدرس))?\s*[:：]\s*(\S*)\s*$",
    re.I,
)
_PROXY_PORT_RE = re.compile(r"^\W*(?:port|پورت)\s*[:：]\s*([0-9۰-۹٠-٩]{1,5})\s*$", re.I)
_PROXY_SECRET_RE = re.compile(
    r"^\W*(?:secret|سکرت|رمز|کلید)\s*[:：]\s*([0-9A-Za-z+/_=-]{8,})\s*$", re.I
)
# lines telling the user to paste the secret/settings by hand — obsolete once the
# post carries a one-tap link. Persian + English families.
_PROXY_INSTR_RES = [
    re.compile(r"در\s+تنظیمات\s+پروکسی", re.I),
    re.compile(r"تنظیمات\s+پروکسی\s*تلگرام", re.I),
    re.compile(r"(?:settings|تنظیمات)\s*(?:→|->|>|/)\s*(?:data\s+and\s+storage|داده)", re.I),
    re.compile(r"\bdata\s+and\s+storage\b", re.I),
    re.compile(r"\badd\s+proxy\b", re.I),
    re.compile(r"(?:کپی|copy)\s*(?:کن|کنید|کنین)?.*(?:تلگرام|telegram|پروکسی|proxy|پست)", re.I),
    re.compile(r"(?:سکرت|secret|رمز)\s*(?:را|رو)?\s*(?:کپی|وارد|enter|paste)", re.I),
    re.compile(r"(?:وارد|enter|paste)\s*(?:کن|کنید|کنین)?.*(?:سکرت|secret)", re.I),
    re.compile(r"(?:این|همین)\s+(?:سکرت|secret)\s+را?.*(?:وارد|enter|paste)", re.I),
]

# any tappable proxy deep-link already present in the text (collector-injected
# or source-carried); a bare t.me/proxy resolves to the @proxy profile
_PROXY_LINK_ANY_RE = re.compile(r"(?:https?://t\.me/|tg://)(?:proxy|webproxy|socks)\?", re.I)

_PROXY_LABEL = "🔒 اتصال مستقیم به پروکسی — روی همین دکمه بزن"


def _proxy_instr(line: str) -> bool:
    return any(re.search(line) for re in _PROXY_INSTR_RES)


def _ascii_digits(s: str) -> str:
    out = []
    for ch in s:
        if "۰" <= ch <= "۹":
            out.append(str(ord(ch) - ord("۰")))
        elif "٠" <= ch <= "٩":
            out.append(str(ord(ch) - ord("٠")))
        else:
            out.append(ch)
    return "".join(out)


def _valid_proxy_url(raw: str) -> bool:
    """Only real, connectable t.me/tg proxy links (non-empty real server)."""
    from urllib.parse import parse_qs, urlparse

    try:
        u = urlparse(raw.strip())
    except ValueError:
        return False
    if u.scheme in ("http", "https"):
        if (u.hostname or "").lower() not in ("t.me", "telegram.me", "telegram.dog"):
            return False
        kind = (u.path or "").strip("/").lower()
        if kind not in ("proxy", "webproxy", "socks"):
            return False
    elif u.scheme == "tg":
        kind = (u.netloc or "").lower()
        if kind not in ("proxy", "webproxy", "socks"):
            return False
    else:
        return False
    q = parse_qs(u.query)
    server = (q.get("server") or [""])[0]
    port = _ascii_digits((q.get("port") or [""])[0])
    secret = (q.get("secret") or [""])[0]
    return (
        _hostish(server)
        and port.isdigit()
        and 1 <= int(port) <= 65535
        and (kind == "socks" or bool(secret.strip()))
    )


def _proxy_links(text: str) -> str:
    """Rewrite every Server/Port/Secret block into a tg://proxy markdown link.

    Runs before _copyable so the block's fields never survive as plain text to
    be copied by hand. An unusable host (placeholder like "Unknown" or a
    missing value) is removed completely — publishing a half-filled block is
    the config error users hit. If the text already carries a connect link, the
    block is still dropped (the link is the real endpoint).
    """
    if not text:
        return text
    has_link = bool(_PROXY_LINK_ANY_RE.search(text))
    lines = text.split("\n")
    out: list[str] = []
    used = False
    i = 0
    while i < len(lines):
        first = lines[i].replace("*", "").replace("`", "")
        if not (_PROXY_HOST_RE.match(first) or _PROXY_PORT_RE.match(first)):
            out.append(lines[i])
            i += 1
            continue
        j, server, port, secret = i, None, None, None
        # fields may be separated by blank lines or an emoji bullet
        while j < len(lines) and j <= i + 6:
            ln = lines[j].split("•")[-1].replace("*", "").replace("`", "")
            if ln.strip() == "":
                j += 1
                continue
            m_host = _PROXY_HOST_RE.match(ln)
            m_port = _PROXY_PORT_RE.match(ln)
            m_sec = _PROXY_SECRET_RE.match(ln)
            if m_host and server is None:
                server = m_host.group(1)
            elif m_port and not port:
                port = _ascii_digits(m_port.group(1))
            elif m_sec and not secret:
                secret = m_sec.group(1)
            else:
                break
            j += 1
        if not port or not secret:
            out.append(lines[i])
            i += 1
            continue
        # "http://host/path" or "host/path" — MTProto connects to the bare host
        host = re.sub(r"^[a-z][a-z0-9+.-]*://", "", server or "", flags=re.I)
        host = host.split("/")[0].split("?")[0]
        used = True
        if not has_link and _hostish(host):
            out.append(f"[{_PROXY_LABEL}](https://t.me/proxy?server={host}&port={port}&secret={secret})")
        # otherwise drop the dead/duplicate block outright: no Server: leak
        i = j
    if used:
        out = [ln for ln in out if not _proxy_instr(ln)]
        while out and out[-1].strip() == "":
            out.pop()
        return re.sub(r"\n{3,}", "\n\n", "\n".join(out)).strip()
    return "\n".join(out)


def _hostish(host: str) -> bool:
    """Reject obvious placeholders ("Unknown", "ناشناخته") that can't connect."""
    return (
        re.fullmatch(r"[A-Za-z0-9._:-]+", host) is not None
        and host.strip("._-").lower() not in {"unknown", "ناشناخته", "n/a", "na", "none"}
    )


_PROXY_BUTTON_RE = re.compile(
    r"^\[([^\]\n]+)\]\(((?:https?://(?:t\.me|telegram\.me|telegram\.dog)/(?:proxy|webproxy|socks)|tg://(?:proxy|webproxy|socks))\?[^)\s]+)\)$",
    re.I,
)


def _split_proxy_buttons(text: str):
    """Move standalone proxy connect links out of the text into URL buttons.

    A text link saying «روی همین دکمه بزن» is not a button; the published post
    must carry a real inline keyboard button, and the label line is removed.
    """
    out: list[str] = []
    buttons: list[tuple[str, str]] = []
    for line in (text or "").split("\n"):
        m = _PROXY_BUTTON_RE.match(line.strip())
        if m and _valid_proxy_url(m.group(2)):
            buttons.append((m.group(1), m.group(2)))
            continue
        out.append(line)
    cleaned = "\n".join(out)
    if buttons:
        cleaned = re.sub(r"\n{3,}", "\n\n", cleaned).strip()
    return cleaned, buttons


_MD_LINK_RE = re.compile(r"\[([^\]\n]+)\]\(((?:https?://t\.me/|tg://)(?:proxy|webproxy|socks)[^)\s]*)\)")


def _copyable(text: str):
    """Strip stray markdown fences and mark each config URI as a Pre block.

    Telegram's monospace (Pre) entity is tap-to-copy. parse_mode=markdown is
    unusable for these posts: underscores in hosts (V2ry_Proxy, *.ir paths)
    open accidental italics and the model's ``` fences end up literal.
    Offsets are UTF-16 code units — emoji in the Persian intro shift them.
    """
    if not text:
        return text, None
    # strip stray markdown emphasis first so block matching never sees **Server:**
    text = text.replace("```", "").replace("**", "").replace("`", "")
    cleaned = _proxy_links(text)
    entities = []
    # offsets must be computed on the post-substitution text: each
    # [label](url) collapses to label, shifting every later entity left
    dropped = 0
    for m in _MD_LINK_RE.finditer(cleaned):
        entities.append(
            MessageEntityTextUrl(
                offset=_utf16_len(cleaned[: m.start()]) - dropped,
                length=_utf16_len(m.group(1)),
                url=m.group(2),
            )
        )
        dropped += _utf16_len(m.group(0)) - _utf16_len(m.group(1))
    cleaned = _MD_LINK_RE.sub(lambda m: m.group(1), cleaned)
    for m in _CONFIG_URI_RE.finditer(cleaned):
        uri = m.group(0).rstrip(_URI_TRAIL)
        if not uri:
            continue
        entities.append(
            MessageEntityPre(offset=_utf16_len(cleaned[: m.start()]), length=_utf16_len(uri), language="")
        )
    entities.sort(key=lambda e: e.offset)
    return cleaned, entities or None


async def _account_or_404(account_id: str):
    try:
        return await store.get_client(account_id)
    except KeyError:
        raise HTTPException(status_code=404, detail="account not found")


@router.get("/healthz")
async def healthz() -> dict:
    return {"status": "ok"}


@router.post("/login/start", dependencies=[Depends(require_key)])
async def login_start(body: LoginStartRequest) -> dict:
    async with store.login_lock:
        pending_id, tmp = store.new_pending_session()
        client = store.make_client(tmp)
        await client.connect()
        try:
            sent = await client.send_code_request(body.phone)
        except errors.FloodWaitError as e:
            await client.disconnect()
            raise flood(e)
        except Exception:
            await client.disconnect()
            raise
        store.new_login_state(pending_id, body.phone, sent.phone_code_hash, client)
    return {"ok": True, "pending_id": pending_id}


@router.post("/login/complete", dependencies=[Depends(require_key)])
async def login_complete(body: LoginCompleteRequest) -> dict:
    async with store.login_lock:
        state = store.pop_login_state(body.pending_id)
        if state is None or state.phone != body.phone:
            raise HTTPException(status_code=404, detail="login session expired; start again")
        try:
            await state.client.sign_in(phone=body.phone, code=body.code, phone_code_hash=state.phone_code_hash)
        except errors.SessionPasswordNeededError:
            if not body.password:
                # keep the state so the client can retry with the password
                store.restore_login_state(body.pending_id, state)
                raise HTTPException(status_code=401, detail="PASSWORD_NEEDED")
            try:
                await state.client.sign_in(password=body.password)
            except errors.PasswordHashInvalidError:
                store.restore_login_state(body.pending_id, state)
                raise HTTPException(status_code=401, detail="WRONG_PASSWORD")
        except errors.FloodWaitError as e:
            store.restore_login_state(body.pending_id, state)
            raise flood(e)
        except errors.PhoneCodeInvalidError:
            raise HTTPException(status_code=400, detail="INVALID_CODE")

        account_id = store.finalize_login(body.pending_id, state)
        me = await state.client.get_me()
    return {"account_id": account_id, "user": serialize_user(me, phone=body.phone)}


@router.get("/accounts", dependencies=[Depends(require_key)])
async def list_accounts() -> dict:
    out = []
    for account_id in store.list_account_ids():
        try:
            client = await store.get_client(account_id)
            me = await client.get_me()
            out.append({"account_id": account_id, "user": serialize_user(me)})
        except Exception:
            out.append({"account_id": account_id, "user": UserInfo(id="", first_name="؟")})
    return {"accounts": out}


@router.delete("/accounts/{account_id}", dependencies=[Depends(require_key)])
async def delete_account(account_id: str) -> dict:
    existed = await store.delete_account(account_id)
    if not existed:
        raise HTTPException(status_code=404, detail="account not found")
    return {"ok": True}


@router.get("/accounts/{account_id}/chats", dependencies=[Depends(require_key)])
async def list_chats(account_id: str) -> dict:
    client = await _account_or_404(account_id)
    try:
        dialogs = await client.get_dialogs()
    except errors.FloodWaitError as e:
        raise flood(e)
    chats = [serialize_chat(d) for d in dialogs]
    # pinned first, then most-recent activity — so a chat with a new message
    # bubbles to the top on every poll.
    from datetime import datetime

    def ts(c):
        if not c.last_message or not c.last_message.date:
            return 0.0
        try:
            return datetime.fromisoformat(c.last_message.date).timestamp()
        except ValueError:
            return 0.0

    chats.sort(key=ts, reverse=True)  # newest first (stable)
    chats.sort(key=lambda c: not c.pinned)  # pinned first (stable)
    return {"chats": chats}


@router.get("/accounts/{account_id}/folders", dependencies=[Depends(require_key)])
async def list_folders(account_id: str) -> dict:
    """Dialog folders (Telegram chat folders) with their included peers."""
    client = await _account_or_404(account_id)
    from telethon import functions, types, utils

    try:
        result = await client(functions.messages.GetDialogFiltersRequest())
    except errors.FloodWaitError as e:
        raise flood(e)

    folders = []
    for flt in getattr(result, "filters", []) or []:
        # only plain folders — skip the default "All chats" and chatlist invites
        if not isinstance(flt, types.DialogFilter):
            continue
        peers = []
        for peer in flt.include_peers or []:
            try:
                entity = await client.get_entity(peer)
            except Exception:
                continue
            if isinstance(entity, types.Channel):
                kind = "channel" if entity.broadcast else "group"
            elif isinstance(entity, types.Chat):
                kind = "group"
            else:
                kind = "user"
            peers.append(
                {
                    # marked id (-100…) — same shape as dialog.id in /chats
                    "chat_id": str(utils.get_peer_id(entity)),
                    "title": getattr(entity, "title", None) or "",
                    "username": getattr(entity, "username", None) or "",
                    "type": kind,
                }
            )
        # flt.title is a TextWithEntities from the wire — take its .text
        title = flt.title
        title = getattr(title, "text", None) or (title if isinstance(title, str) else "")
        folders.append({"name": title, "peers": peers})
    return {"folders": folders}


class JoinChatRequest(BaseModel):
    # @username or a numeric chat_id (-100… form or bare)
    chat: str


async def _resolve_chat(client, ref: str):
    """@username / bare display-name / numeric chat_id (-100…) → entity or None.

    A numeric STRING must first become an int — telethon treats a str as a
    username, so folder adds silently 404'd on ids like "-1004362422574".
    Channels with no username (claude-logs) are only reachable via dialogs.
    """
    ref = (ref or "").strip()
    if not ref:
        return None
    if ref.lstrip("-").isdigit():
        try:
            return await client.get_entity(int(ref))
        except Exception:
            return None
    try:
        return await client.get_entity(ref)
    except Exception:
        pass
    low = ref.lstrip("@").lower()
    try:
        async for d in client.iter_dialogs():
            ent = d.entity
            title = (getattr(ent, "title", None) or getattr(ent, "first_name", None) or "")
            uname = (getattr(ent, "username", None) or "")
            if low in (title.lower(), uname.lower()) or low == str(getattr(ent, "id", "")):
                return ent
    except Exception:
        return None
    return None


@router.post("/accounts/{account_id}/join", dependencies=[Depends(require_key)])
async def join_chat(account_id: str, body: JoinChatRequest) -> dict:
    """Join a public channel by @username or chat_id (already-member = ok)."""
    ref = (body.chat or "").strip()
    if not ref:
        raise HTTPException(status_code=400, detail="EMPTY_CHAT")
    client = await _account_or_404(account_id)
    from telethon.tl.functions.channels import JoinChannelRequest

    try:
        entity = await _resolve_chat(client, ref)
        if entity is None:
            raise HTTPException(status_code=404, detail="CHAT_NOT_FOUND")
        await client(JoinChannelRequest(entity))
    except errors.FloodWaitError as e:
        raise flood(e)
    except errors.UserAlreadyParticipantError:
        return {"ok": True, "already_member": True}
    except errors.RPCError as e:
        raise HTTPException(status_code=400, detail=f"RPC_ERROR: {e}")
    except (ValueError, TypeError):
        raise HTTPException(status_code=404, detail="CHAT_NOT_FOUND")
    return {"ok": True}


class EnsureFolderRequest(BaseModel):
    name: str
    chats: list[str]  # @usernames and/or numeric chat_ids


@router.post("/accounts/{account_id}/folders", dependencies=[Depends(require_key)])
async def ensure_folder(account_id: str, body: EnsureFolderRequest) -> dict:
    """Create (or replace the peer list of) a dialog folder by name — the
    collector only reads GetDialogFilters, so a content bot's folder has to
    exist on the ACCOUNT side. Same-name folder keeps its id; other folders
    untouched."""
    name = (body.name or "").strip()
    if not name:
        raise HTTPException(status_code=400, detail="EMPTY_NAME")
    if not body.chats:
        raise HTTPException(status_code=400, detail="EMPTY_CHATS")
    client = await _account_or_404(account_id)
    from telethon import functions, types
    from telethon.tl.functions.channels import JoinChannelRequest

    # resolve every chat → InputPeer (join first if public and not a member)
    peers = []
    for ref in body.chats:
        ref = ref.strip()
        if not ref:
            continue
        entity = await _resolve_chat(client, ref)
        if entity is None:
            raise HTTPException(status_code=404, detail=f"CHAT_NOT_FOUND: {ref}")
        try:
            await client(JoinChannelRequest(entity))
        except errors.FloodWaitError as fh:
            raise flood(fh)
        except errors.RPCError:
            pass  # private/already-member — get_input_entity below decides
        peers.append(await client.get_input_entity(entity))
    if not peers:
        raise HTTPException(status_code=400, detail="EMPTY_CHATS")

    try:
        current = await client(functions.messages.GetDialogFiltersRequest())
    except errors.FloodWaitError as e:
        raise flood(e)
    filters = list(getattr(current, "filters", []) or [])

    target = None
    for flt in filters:
        if not isinstance(flt, types.DialogFilter):
            continue
        t = flt.title
        t = getattr(t, "text", None) or (t if isinstance(t, str) else "")
        if t == name:
            target = flt
            break

    if target is None:
        used_ids = {flt.id for flt in filters if isinstance(flt, types.DialogFilter)}
        # Telegram rejects id 0/1 (0 is the "no folder" sentinel) → the first
        # free id ≥ 2 creates the folder (verified live: 2 accepted, 0/1 →
        # FILTER_ID_INVALID). telethon 1.45 has no CreateDialogFilterRequest —
        # UpdateDialogFilterRequest + a fresh id doubles as create.
        new_id = next((i for i in range(2, 1000) if i not in used_ids), None)
        if new_id is None:
            raise HTTPException(status_code=409, detail="FOLDER_LIMIT")
        new_filter = types.DialogFilter(
            id=new_id,
            title=types.TextWithEntities(text=name, entities=[]),
            include_peers=peers,
            exclude_peers=[],
            pinned_peers=[],
        )
        req = functions.messages.UpdateDialogFilterRequest(id=new_id, filter=new_filter)
    else:
        new_filter = types.DialogFilter(
            id=target.id,
            title=target.title,
            include_peers=peers,
            exclude_peers=getattr(target, "exclude_peers", []) or [],
            pinned_peers=getattr(target, "pinned_peers", []) or [],
        )
        req = functions.messages.UpdateDialogFilterRequest(id=target.id, filter=new_filter)

    try:
        ok = await client(req)
    except errors.FloodWaitError as e:
        raise flood(e)
    except errors.RPCError as e:
        raise HTTPException(status_code=400, detail=f"RPC_ERROR: {e}")
    if ok is False:
        raise HTTPException(status_code=400, detail="FOLDER_SAVE_REFUSED")
    return {"ok": True, "name": name, "count": len(peers)}


@router.get("/accounts/{account_id}/chats/{chat_id}/photo", dependencies=[Depends(require_key)])
async def chat_photo(account_id: str, chat_id: str) -> FileResponse:
    client = await _account_or_404(account_id)
    try:
        entity = await client.get_entity(int(chat_id))
    except errors.FloodWaitError as e:
        raise flood(e)
    except (ValueError, TypeError):
        raise HTTPException(status_code=404, detail="chat not found")
    tmp = Path(tempfile.gettempdir()) / f"tgchatphoto_{os.urandom(8).hex()}"
    try:
        path = await client.download_profile_photo(entity, file=str(tmp))
        if not path:
            raise HTTPException(status_code=404, detail="no photo")
        path = Path(path)
        if path.stat().st_size > MAX_PHOTO_BYTES:
            path.unlink(missing_ok=True)
            raise HTTPException(status_code=413, detail="photo too large")
        return FileResponse(path, media_type="image/jpeg", filename="chat.jpg", background=BackgroundTask(path.unlink, missing_ok=True))
    except errors.FloodWaitError as e:
        tmp.unlink(missing_ok=True)
        raise flood(e)


@router.get("/accounts/{account_id}/chats/{chat_id}/messages", dependencies=[Depends(require_key)])
async def list_messages(account_id: str, chat_id: str, limit: int = 50, offset_id: int = 0) -> dict:
    client = await _account_or_404(account_id)
    limit = max(1, min(limit, 100))
    try:
        msgs = await client.get_messages(int(chat_id), limit=limit, offset_id=offset_id)
    except errors.FloodWaitError as e:
        raise flood(e)
    except (ValueError, TypeError):
        raise HTTPException(status_code=404, detail="chat not found")
    # Telethon returns newest-first; the panel renders top→bottom as oldest→newest
    messages = [serialize_message(m) for m in reversed(msgs)]
    oldest = min((m.id for m in msgs), default=0)
    return {"messages": messages, "oldest_id": oldest}


@router.get("/accounts/{account_id}/chats/{chat_id}/messages/{msg_id}/photo", dependencies=[Depends(require_key)])
async def message_photo(account_id: str, chat_id: str, msg_id: int) -> FileResponse:
    client = await _account_or_404(account_id)
    try:
        msg = await client.get_messages(int(chat_id), ids=msg_id)
    except errors.FloodWaitError as e:
        raise flood(e)
    if msg is None or not getattr(msg, "photo", None):
        raise HTTPException(status_code=404, detail="photo not found")
    tmp = Path(tempfile.gettempdir()) / f"tgphoto_{os.urandom(8).hex()}"
    try:
        path = await client.download_media(msg.photo, file=str(tmp))
        if not path:
            raise HTTPException(status_code=404, detail="download failed")
        path = Path(path)
        if path.stat().st_size > MAX_PHOTO_BYTES:
            path.unlink(missing_ok=True)
            raise HTTPException(status_code=413, detail="photo too large")
        return FileResponse(path, media_type="image/jpeg", filename="photo.jpg", background=BackgroundTask(path.unlink, missing_ok=True))
    except errors.FloodWaitError as e:
        tmp.unlink(missing_ok=True)
        raise flood(e)


@router.get("/accounts/{account_id}/chats/{chat_id}/participant", dependencies=[Depends(require_key)])
async def get_participant(account_id: str, chat_id: str, user_id: int) -> dict:
    """Is this user a member of the chat? 200 {participant:...} | 404 NOT_MEMBER."""
    from telethon.tl.functions.channels import GetParticipantRequest

    client = await _account_or_404(account_id)
    try:
        entity = await client.get_entity(int(chat_id))
        res = await client(GetParticipantRequest(channel=entity, participant=user_id))
    except (ValueError, TypeError):
        raise HTTPException(status_code=404, detail="chat not found")
    except errors.RPCError:
        raise HTTPException(status_code=404, detail="NOT_MEMBER")
    kind = type(res.participant).__name__
    return {"participant": {
        "user_id": user_id,
        "kind": kind,
        "banned": "Banned" in kind,
        "left": "Left" in kind,
    }}


@router.delete("/accounts/{account_id}/chats/{chat_id}/messages/{msg_id}", dependencies=[Depends(require_key)])
async def delete_message(account_id: str, chat_id: str, msg_id: int) -> dict:
    """Delete one message (cleanup of verification posts)."""
    client = await _account_or_404(account_id)
    try:
        await client.delete_messages(int(chat_id), [msg_id])
    except errors.FloodWaitError as e:
        raise flood(e)
    except errors.RPCError:
        raise HTTPException(status_code=400, detail="RPC_ERROR")
    except (ValueError, TypeError):
        raise HTTPException(status_code=404, detail="chat not found")
    return {"ok": True, "deleted": msg_id}


class SendMessageRequest(BaseModel):
    text: str


@router.post("/accounts/{account_id}/chats/{chat_id}/messages", dependencies=[Depends(require_key)])
async def send_message(account_id: str, chat_id: str, body: SendMessageRequest) -> dict:
    text = (body.text or "").strip()
    if not text:
        raise HTTPException(status_code=400, detail="EMPTY_TEXT")
    if len(text) > 4096:
        raise HTTPException(status_code=400, detail="TEXT_TOO_LONG")
    client = await _account_or_404(account_id)
    linked = _proxy_links(text)
    plain, buttons = _split_proxy_buttons(linked)
    body_text, ents = _copyable(plain)
    kwargs: dict = {}
    if buttons:
        kwargs["buttons"] = [[Button.url(label, url)] for label, url in buttons]
    if ents:
        kwargs["formatting_entities"] = ents
        kwargs["parse_mode"] = None
    try:
        msg = await client.send_message(int(chat_id), body_text, **kwargs)
    except errors.FloodWaitError as e:
        raise flood(e)
    except errors.ChatWriteForbiddenError:
        raise HTTPException(status_code=400, detail="WRITE_FORBIDDEN")
    except errors.ChannelPrivateError:
        raise HTTPException(status_code=400, detail="CHANNEL_PRIVATE")
    except errors.UserIsBlockedError:
        raise HTTPException(status_code=400, detail="USER_BLOCKED_BOT")
    except errors.PeerIdInvalidError:
        raise HTTPException(status_code=400, detail="PEER_INVALID")
    except errors.RPCError:
        raise HTTPException(status_code=400, detail="RPC_ERROR")
    except (ValueError, TypeError):
        raise HTTPException(status_code=404, detail="chat not found")
    return {"message": serialize_message(msg)}


class SendPhotoRequest(BaseModel):
    # PNG bytes, base64 (phone can't take raw binary in JSON)
    image_b64: str
    filename: str = "photo.png"
    caption: str = ""


@router.post("/accounts/{account_id}/chats/{chat_id}/photo", dependencies=[Depends(require_key)])
async def send_photo(account_id: str, chat_id: str, body: SendPhotoRequest) -> dict:
    """Publish a photo with caption from the MTProto account (sadcontent's old
    telethon path — used when the destination channel has no bot admin)."""
    import base64

    if not body.image_b64:
        raise HTTPException(status_code=400, detail="EMPTY_IMAGE")
    try:
        data = base64.b64decode(body.image_b64)
    except Exception:
        raise HTTPException(status_code=400, detail="INVALID_B64")
    if len(data) > MAX_PHOTO_BYTES:
        raise HTTPException(status_code=413, detail="image too large")
    caption = body.caption or ""
    client = await _account_or_404(account_id)
    linked = _proxy_links(caption)
    plain, buttons = _split_proxy_buttons(linked)
    cap_text, cap_ents = _copyable(plain)
    cap_text = cap_text[:1024]
    kwargs: dict = {}
    if buttons:
        kwargs["buttons"] = [[Button.url(label, url)] for label, url in buttons]
    if cap_ents:
        kwargs["formatting_entities"] = cap_ents
        kwargs["parse_mode"] = None
    try:
        import io as _io

        buf = _io.BytesIO(data)
        # telethon decides photo-vs-document from the file extension
        # (utils.is_image → _get_extension): a bare BytesIO has no .name, so
        # every card would land as a captionless document.
        buf.name = body.filename or "card.png"
        msg = await client.send_file(
            int(chat_id),
            file=buf,
            caption=cap_text or None,
            **kwargs,
        )
    except errors.FloodWaitError as e:
        raise flood(e)
    except errors.ChatWriteForbiddenError:
        raise HTTPException(status_code=400, detail="WRITE_FORBIDDEN")
    except errors.ChannelPrivateError:
        raise HTTPException(status_code=400, detail="CHANNEL_PRIVATE")
    except errors.RPCError:
        raise HTTPException(status_code=400, detail="RPC_ERROR")
    except (ValueError, TypeError):
        raise HTTPException(status_code=404, detail="chat not found")
    return {"message": serialize_message(msg)}


class BotFatherCreateRequest(BaseModel):
    name: str
    username_hint: Optional[str] = None


@router.post("/accounts/{account_id}/botfather/create-bot", dependencies=[Depends(require_key)])
async def botfather_create_bot(account_id: str, body: BotFatherCreateRequest) -> dict:
    if not body.name or not body.name.strip():
        raise HTTPException(status_code=400, detail="name required")
    client = await _account_or_404(account_id)
    from . import botfather

    async with store.bf_lock(account_id):
        try:
            return await botfather.create_bot(client, body.name.strip(), body.username_hint)
        except botfather.FloodRetry as e:
            raise HTTPException(status_code=429, detail={"error": "FLOOD_WAIT", "seconds": e.seconds})
        except botfather.NoUsername:
            raise HTTPException(status_code=409, detail="NO_FREE_USERNAME")
        except botfather.Timeout:
            raise HTTPException(status_code=504, detail="BOTFATHER_TIMEOUT")
        except botfather.FlowError as e:
            raise HTTPException(status_code=409, detail=f"BOTFATHER_ERROR: {e}")