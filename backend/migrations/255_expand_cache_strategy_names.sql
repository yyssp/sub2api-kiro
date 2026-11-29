ALTER TABLE cache_strategies
    ALTER COLUMN name TYPE VARCHAR(1024);

ALTER TABLE usage_logs
    ALTER COLUMN cache_strategy_name TYPE VARCHAR(1024);
