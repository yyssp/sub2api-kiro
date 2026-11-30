ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS official_before_cost decimal(20,10);
ALTER TABLE usage_logs ADD COLUMN IF NOT EXISTS official_after_cost decimal(20,10);
COMMENT ON COLUMN usage_logs.official_before_cost IS 'Pre-shaping token cost at request-time model catalog prices, without group/channel prices or multipliers';
COMMENT ON COLUMN usage_logs.official_after_cost IS 'Post-shaping token cost using the same request-time model catalog as official_before_cost';
