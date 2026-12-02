package billing

const createUsageRecordsTable = `
CREATE TABLE IF NOT EXISTS api_key_usage_records (
	id BIGSERIAL PRIMARY KEY,
	request_id TEXT NOT NULL DEFAULT '',
	trace_id TEXT NOT NULL DEFAULT '',
	requested_at TIMESTAMPTZ NOT NULL,
	year_month TEXT NOT NULL,
	key_hash TEXT NOT NULL,
	key_name TEXT NOT NULL DEFAULT '',
	provider TEXT NOT NULL DEFAULT '',
	model TEXT NOT NULL DEFAULT '',
	input_tokens BIGINT NOT NULL DEFAULT 0,
	uncached_input_tokens BIGINT NOT NULL DEFAULT 0,
	cache_read_tokens BIGINT NOT NULL DEFAULT 0,
	cache_write_tokens BIGINT NOT NULL DEFAULT 0,
	output_tokens BIGINT NOT NULL DEFAULT 0,
	reasoning_tokens BIGINT NOT NULL DEFAULT 0,
	total_tokens BIGINT NOT NULL DEFAULT 0,
	cost_usd NUMERIC(20, 10) NOT NULL DEFAULT 0,
	billing_mode TEXT NOT NULL DEFAULT '',
	prepaid_cost_usd NUMERIC(20, 10) NOT NULL DEFAULT 0,
	credit_cost_usd NUMERIC(20, 10) NOT NULL DEFAULT 0,
	wallet_balance_after NUMERIC(20, 10)
)`

const createMonthlyUsageTable = `
CREATE TABLE IF NOT EXISTS api_key_monthly_usage (
	key_hash TEXT NOT NULL,
	year_month TEXT NOT NULL,
	key_name TEXT NOT NULL DEFAULT '',
	request_count BIGINT NOT NULL DEFAULT 0,
	input_tokens BIGINT NOT NULL DEFAULT 0,
	uncached_input_tokens BIGINT NOT NULL DEFAULT 0,
	cache_read_tokens BIGINT NOT NULL DEFAULT 0,
	cache_write_tokens BIGINT NOT NULL DEFAULT 0,
	output_tokens BIGINT NOT NULL DEFAULT 0,
	reasoning_tokens BIGINT NOT NULL DEFAULT 0,
	total_tokens BIGINT NOT NULL DEFAULT 0,
	cost_usd NUMERIC(20, 10) NOT NULL DEFAULT 0,
	prepaid_cost_usd NUMERIC(20, 10) NOT NULL DEFAULT 0,
	credit_cost_usd NUMERIC(20, 10) NOT NULL DEFAULT 0,
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	PRIMARY KEY (key_hash, year_month)
)`

const createWalletsTable = `
CREATE TABLE IF NOT EXISTS api_key_wallets (
	key_hash TEXT PRIMARY KEY,
	key_name TEXT NOT NULL DEFAULT '',
	wallet_balance NUMERIC(20, 10) NOT NULL DEFAULT 0,
	total_topup NUMERIC(20, 10) NOT NULL DEFAULT 0,
	total_spent NUMERIC(20, 10) NOT NULL DEFAULT 0,
	version BIGINT NOT NULL DEFAULT 0,
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
)`

const createWalletLedgerTable = `
CREATE TABLE IF NOT EXISTS api_key_wallet_ledger (
	id BIGSERIAL PRIMARY KEY,
	key_hash TEXT NOT NULL,
	key_name TEXT NOT NULL DEFAULT '',
	entry_type TEXT NOT NULL CHECK (entry_type IN ('topup', 'adjustment')),
	amount NUMERIC(20, 10) NOT NULL CHECK (amount <> 0),
	balance_before NUMERIC(20, 10) NOT NULL,
	balance_after NUMERIC(20, 10) NOT NULL,
	idempotency_key TEXT,
	note TEXT NOT NULL DEFAULT '',
	operator TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
)`

const createSchemaMigrationsTable = `
CREATE TABLE IF NOT EXISTS billing_schema_migrations (
	name TEXT PRIMARY KEY,
	applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
)`

const backfillMonthlyCreditMigrationName = "backfill_monthly_credit_v2"

const backfillMonthlyCreditSQL = `
UPDATE api_key_monthly_usage
   SET credit_cost_usd = cost_usd
 WHERE cost_usd > 0
   AND prepaid_cost_usd = 0
   AND credit_cost_usd = 0`

var schemaMigrations = []string{
	createSchemaMigrationsTable,
	createUsageRecordsTable,
	createMonthlyUsageTable,
	createWalletsTable,
	createWalletLedgerTable,
	`ALTER TABLE api_key_monthly_usage
		ADD COLUMN IF NOT EXISTS prepaid_cost_usd NUMERIC(20, 10) NOT NULL DEFAULT 0,
		ADD COLUMN IF NOT EXISTS credit_cost_usd NUMERIC(20, 10) NOT NULL DEFAULT 0`,
	`ALTER TABLE api_key_usage_records
		ADD COLUMN IF NOT EXISTS billing_mode TEXT NOT NULL DEFAULT '',
		ADD COLUMN IF NOT EXISTS prepaid_cost_usd NUMERIC(20, 10) NOT NULL DEFAULT 0,
		ADD COLUMN IF NOT EXISTS credit_cost_usd NUMERIC(20, 10) NOT NULL DEFAULT 0,
		ADD COLUMN IF NOT EXISTS wallet_balance_after NUMERIC(20, 10)`,
	`CREATE INDEX IF NOT EXISTS api_key_usage_records_key_requested_idx ON api_key_usage_records (key_hash, requested_at DESC)`,
	`CREATE INDEX IF NOT EXISTS api_key_usage_records_month_key_idx ON api_key_usage_records (year_month, key_hash)`,
	`CREATE INDEX IF NOT EXISTS api_key_wallet_ledger_key_created_idx ON api_key_wallet_ledger (key_hash, created_at DESC, id DESC)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS api_key_wallet_ledger_idempotency_uidx ON api_key_wallet_ledger (idempotency_key) WHERE idempotency_key IS NOT NULL AND idempotency_key <> ''`,
}

const selectWalletRowSQL = `
SELECT wallet_balance::double precision, total_topup::double precision, total_spent::double precision, version, updated_at
  FROM api_key_wallets
 WHERE key_hash = $1`

const ensureWalletRowSQL = `
INSERT INTO api_key_wallets (key_hash, key_name)
VALUES ($1, $2)
ON CONFLICT (key_hash) DO NOTHING`

const lockWalletRowSQL = `
SELECT wallet_balance::double precision, version
  FROM api_key_wallets
 WHERE key_hash = $1
   FOR UPDATE`

const updateWalletUsageSQL = `
UPDATE api_key_wallets
   SET key_name = CASE WHEN $2 <> '' THEN $2 ELSE key_name END,
       wallet_balance = wallet_balance + $3,
       total_spent = total_spent + $4,
       version = version + 1,
       updated_at = NOW()
 WHERE key_hash = $1
RETURNING wallet_balance::double precision, total_topup::double precision, total_spent::double precision, version, updated_at`

const insertUsageRecordSQL = `
INSERT INTO api_key_usage_records (
	request_id, trace_id, requested_at, year_month, key_hash, key_name,
	provider, model, input_tokens, uncached_input_tokens, cache_read_tokens,
	cache_write_tokens, output_tokens, reasoning_tokens, total_tokens,
	cost_usd, billing_mode, prepaid_cost_usd, credit_cost_usd, wallet_balance_after
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)`

const upsertMonthlyUsageSQL = `
INSERT INTO api_key_monthly_usage (
	key_hash, year_month, key_name, request_count,
	input_tokens, uncached_input_tokens, cache_read_tokens, cache_write_tokens,
	output_tokens, reasoning_tokens, total_tokens,
	cost_usd, prepaid_cost_usd, credit_cost_usd, updated_at
) VALUES ($1, $2, $3, 1, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, NOW())
ON CONFLICT (key_hash, year_month) DO UPDATE SET
	key_name = CASE WHEN EXCLUDED.key_name <> '' THEN EXCLUDED.key_name ELSE api_key_monthly_usage.key_name END,
	request_count = api_key_monthly_usage.request_count + 1,
	input_tokens = api_key_monthly_usage.input_tokens + EXCLUDED.input_tokens,
	uncached_input_tokens = api_key_monthly_usage.uncached_input_tokens + EXCLUDED.uncached_input_tokens,
	cache_read_tokens = api_key_monthly_usage.cache_read_tokens + EXCLUDED.cache_read_tokens,
	cache_write_tokens = api_key_monthly_usage.cache_write_tokens + EXCLUDED.cache_write_tokens,
	output_tokens = api_key_monthly_usage.output_tokens + EXCLUDED.output_tokens,
	reasoning_tokens = api_key_monthly_usage.reasoning_tokens + EXCLUDED.reasoning_tokens,
	total_tokens = api_key_monthly_usage.total_tokens + EXCLUDED.total_tokens,
	cost_usd = api_key_monthly_usage.cost_usd + EXCLUDED.cost_usd,
	prepaid_cost_usd = api_key_monthly_usage.prepaid_cost_usd + EXCLUDED.prepaid_cost_usd,
	credit_cost_usd = api_key_monthly_usage.credit_cost_usd + EXCLUDED.credit_cost_usd,
	updated_at = NOW()
RETURNING cost_usd::double precision, prepaid_cost_usd::double precision, credit_cost_usd::double precision, request_count, total_tokens`

const updateWalletTopUpSQL = `
UPDATE api_key_wallets
   SET key_name = CASE WHEN $2 <> '' THEN $2 ELSE key_name END,
       wallet_balance = wallet_balance + $3,
       total_topup = total_topup + $3,
       version = version + 1,
       updated_at = NOW()
 WHERE key_hash = $1
RETURNING wallet_balance::double precision, total_topup::double precision, total_spent::double precision, version, updated_at`

const insertWalletLedgerSQL = `
INSERT INTO api_key_wallet_ledger (
	key_hash, key_name, entry_type, amount, balance_before, balance_after,
	idempotency_key, note, operator
) VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), $8, $9)
RETURNING id, created_at`

const selectLedgerByIdempotencyKeySQL = `
SELECT id, key_hash, key_name, entry_type, amount::double precision,
       balance_before::double precision, balance_after::double precision,
       COALESCE(idempotency_key, ''), note, operator, created_at
  FROM api_key_wallet_ledger
 WHERE idempotency_key = $1`
