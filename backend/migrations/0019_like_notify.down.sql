DROP INDEX IF EXISTS idx_dating_likes_pending_notify;
ALTER TABLE dating_likes DROP COLUMN IF EXISTS notified_at;
