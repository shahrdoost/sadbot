-- Like notifications: an anonymous «someone liked you» prompt per recipient.
-- notified_at marks the like rows already covered by a sent prompt so a burst
-- of likes is announced once instead of one message per like.
ALTER TABLE dating_likes ADD COLUMN notified_at timestamptz;

CREATE INDEX idx_dating_likes_pending_notify
    ON dating_likes (bot_id, to_user_id, created_at DESC)
    WHERE notified_at IS NULL AND kind IN ('like', 'super');
