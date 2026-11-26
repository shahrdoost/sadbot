-- Revert to the original payment kinds. Rows with coach kinds must be removed
-- (or re-typed) first, otherwise the constraint cannot be re-added.
ALTER TABLE payments DROP CONSTRAINT IF EXISTS payments_kind_check;
ALTER TABLE payments ADD CONSTRAINT payments_kind_check
  CHECK (kind IN ('coin_package','subscription','manual'));
