-- Revert the coach template key (coach bots must be removed/retemplated first).
ALTER TABLE bots DROP CONSTRAINT IF EXISTS bots_template_key_check;
ALTER TABLE bots ADD CONSTRAINT bots_template_key_check
  CHECK (template_key IN ('welcome_menu','dating','content','bombland','duel','favaani','shlinks','whoseeme','faal','anonychat','tapearn'));
