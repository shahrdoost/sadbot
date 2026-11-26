-- Coach purchases: the payments.kind check only knew the original products,
-- so creating a coach_plan / coach_revisions payment failed with SQLSTATE 23514
-- ("payments_kind_check"). Widen the constraint to the coach product kinds.
ALTER TABLE payments DROP CONSTRAINT IF EXISTS payments_kind_check;
ALTER TABLE payments ADD CONSTRAINT payments_kind_check
  CHECK (kind IN ('coin_package','subscription','manual','coach_plan','coach_revisions'));
