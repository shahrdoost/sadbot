-- Ashna bot: end the 4 stuck ghost chats normally, then remove every ghost.
BEGIN;

-- 1) end chats (same as EndChatNoRating: joined + partner cleared)
UPDATE dating_profiles
SET status = 'joined', partner_user_id = NULL, last_seen_at = now()
WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot')
  AND user_id IN (1088, 1091, 1094, 1103, 1177, 1462, 1140, 2091)
  AND status = 'chatting';

DELETE FROM dating_pending_rates
WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot')
  AND (user_id IN (1088, 1091, 1094, 1103, 1177, 1462, 1140, 2091)
    OR partner_user_id IN (1088, 1091, 1094, 1103, 1177, 1462, 1140, 2091));

UPDATE bot_end_users
SET state = jsonb_set(jsonb_set(state, '{scene}', '"home"'), '{step}', '""')
WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot')
  AND id IN (1177, 1462, 1140, 2091);

-- 2) wipe every ghost and its references (ghosts = negative telegram ids)
DELETE FROM dating_msg_refs
WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot')
  AND (viewer_user_id IN (SELECT id FROM bot_end_users
        WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot') AND telegram_id < 0)
    OR partner_user_id IN (SELECT id FROM bot_end_users
        WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot') AND telegram_id < 0));

DELETE FROM dating_likes
WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot')
  AND (from_user_id IN (SELECT id FROM bot_end_users
        WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot') AND telegram_id < 0)
    OR to_user_id IN (SELECT id FROM bot_end_users
        WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot') AND telegram_id < 0));

DELETE FROM dating_block_pairs
WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot')
  AND (blocker_id IN (SELECT id FROM bot_end_users
        WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot') AND telegram_id < 0)
    OR blocked_id IN (SELECT id FROM bot_end_users
        WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot') AND telegram_id < 0));

DELETE FROM dating_search_requests
WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot')
  AND user_id IN (SELECT id FROM bot_end_users
        WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot') AND telegram_id < 0);

DELETE FROM dating_pending_rates
WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot')
  AND (user_id IN (SELECT id FROM bot_end_users
        WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot') AND telegram_id < 0)
    OR partner_user_id IN (SELECT id FROM bot_end_users
        WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot') AND telegram_id < 0));

DELETE FROM dating_profiles
WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot')
  AND is_ghost;

DELETE FROM bot_end_users
WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot')
  AND telegram_id < 0;

COMMIT;

SELECT count(*) AS ghosts_left FROM dating_profiles
WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot') AND is_ghost;
SELECT count(*) AS negative_tg_users FROM bot_end_users
WHERE bot_id = (SELECT id FROM bots WHERE telegram_username = '@ashnadbot') AND telegram_id < 0;
