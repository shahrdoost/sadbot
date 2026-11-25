-- Coach template («مربی هوشمند من»): AI fitness-program builder.
-- The template keeps everything in bot_end_users.state (profile + latest
-- plan), so no new table is needed — only the allowed template key changes.
ALTER TABLE bots DROP CONSTRAINT IF EXISTS bots_template_key_check;
ALTER TABLE bots ADD CONSTRAINT bots_template_key_check
  CHECK (template_key IN ('welcome_menu','dating','content','bombland','duel','favaani','shlinks','whoseeme','faal','anonychat','tapearn','coach'));
