package billing

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	sdkaccess "github.com/router-for-me/CLIProxyAPI/v8/sdk/access"
	coreusage "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
	log "github.com/sirupsen/logrus"
)

const (
	// YearMonthLayout is the billing month key format.
	YearMonthLayout = "2006-01"

	// UsagePostgresDSNEnv is the environment fallback for the usage database.
	UsagePostgresDSNEnv = "CLIPROXY_USAGE_POSTGRES_DSN"

	persistenceTimeout = 5 * time.Second
)

// KeyMeta stores the configured display name and billing policy for a key hash.
type KeyMeta struct {
	Name   string
	Policy sdkaccess.BillingPolicy
}

// MonthlySpend tracks aggregated spend for one key in one calendar month.
type MonthlySpend struct {
	Total        float64
	Prepaid      float64
	Credit       float64
	RequestCount int64
	TotalTokens  int64
}

// WalletState tracks the persistent wallet balance for one key.
type WalletState struct {
	Balance    float64
	TotalTopup float64
	TotalSpent float64
	Version    int64
	UpdatedAt  time.Time
}
// MonthlySnapshot is the structured monthly usage view for one account.
type MonthlySnapshot struct {
	Month           string   `json:"month"`
	TotalUsed       float64  `json:"total_used"`
	PrepaidUsed     *float64 `json:"prepaid_used,omitempty"`
	CreditUsed      *float64 `json:"credit_used,omitempty"`
	CreditLimit     *float64 `json:"credit_limit,omitempty"`
	CreditRemaining *float64 `json:"credit_remaining,omitempty"`
	RequestCount    int64    `json:"request_count,omitempty"`
	TotalTokens     int64    `json:"total_tokens,omitempty"`
}

// OverdraftSnapshot is the structured overdraft view for a prepaid account.
type OverdraftSnapshot struct {
	Limit     float64 `json:"limit"`
	Used      float64 `json:"used"`
	Remaining float64 `json:"remaining"`
}

// AccountSnapshot is the complete billing snapshot for one client API key.
type AccountSnapshot struct {
	Name           string                `json:"name,omitempty"`
	KeyHash        string                `json:"key_hash"`
	BillingMode    sdkaccess.BillingMode `json:"billing_mode"`
	CurrentMonth   string                `json:"current_month"`
	ResetsAt       string                `json:"resets_at,omitempty"`
	Exceeded       bool                  `json:"exceeded"`
	WalletBalance  float64               `json:"wallet_balance"`
	PrepaidBalance float64               `json:"prepaid_balance"`
	Available      *float64              `json:"available"`
	Monthly        MonthlySnapshot       `json:"monthly"`
	Overdraft      *OverdraftSnapshot    `json:"overdraft,omitempty"`
}

// Store tracks API key wallets and monthly spending in memory and, when
// configured, persists them atomically to PostgreSQL.
type Store struct {
	mu           sync.RWMutex
	spends       map[string]map[string]*MonthlySpend
	wallets      map[string]*WalletState
	keyMetas     map[string]KeyMeta
	ledger       []LedgerEntry
	ledgerByIdem map[string]LedgerEntry
	nextLedgerID int64
	db           *sql.DB
	dsn          string
}

// NewStore constructs an empty store. A non-empty DSN is connected lazily by
// Configure, so constructing a store never performs I/O.
func NewStore(dsn string) *Store {
	return &Store{
		spends:       make(map[string]map[string]*MonthlySpend),
		wallets:      make(map[string]*WalletState),
		keyMetas:     make(map[string]KeyMeta),
		ledgerByIdem: make(map[string]LedgerEntry),
		dsn:          strings.TrimSpace(dsn),
	}
}

// HashAPIKey returns the lowercase SHA-256 hex digest of a raw client API key.
func HashAPIKey(key string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(key)))
	return hex.EncodeToString(sum[:])
}

// MonthKey renders the billing month for a timestamp in the local timezone.
func MonthKey(at time.Time) string {
	return at.In(time.Local).Format(YearMonthLayout)
}

// NextMonthReset returns the start of the month after now in now's local
// timezone, encoded as UTC RFC3339.
func NextMonthReset(now time.Time) string {
	localNow := now.Local()
	return time.Date(localNow.Year(), localNow.Month()+1, 1, 0, 0, 0, 0, localNow.Location()).
		UTC().
		Format(time.RFC3339)
}

// SpentUSD returns the recorded total spend for a key hash in the month of at.
func (s *Store) SpentUSD(keyHash string, at time.Time) float64 {
	if s == nil {
		return 0
	}
	return s.SpentUSDForMonth(keyHash, MonthKey(at))
}

// SpentUSDForMonth returns the recorded total spend for an explicit month key.
func (s *Store) SpentUSDForMonth(keyHash, yearMonth string) float64 {
	if s == nil {
		return 0
	}
	keyHash = strings.TrimSpace(keyHash)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if m := s.spends[yearMonth][keyHash]; m != nil {
		return m.Total
	}
	return 0
}

// MonthlySpendForMonth returns a copy of the monthly spend breakdown for a key.
func (s *Store) MonthlySpendForMonth(keyHash, yearMonth string) MonthlySpend {
	if s == nil {
		return MonthlySpend{}
	}
	keyHash = strings.TrimSpace(keyHash)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if m := s.spends[yearMonth][keyHash]; m != nil {
		return *m
	}
	return MonthlySpend{}
}

// WalletBalance returns the current wallet balance for a key hash.
func (s *Store) WalletBalance(keyHash string) float64 {
	if s == nil {
		return 0
	}
	keyHash = strings.TrimSpace(keyHash)
	s.mu.RLock()
	defer s.mu.RUnlock()
	if w := s.wallets[keyHash]; w != nil {
		return w.Balance
	}
	return 0
}

// SetKeyMetas replaces the key-hash to metadata (name + billing policy) mapping.
func (s *Store) SetKeyMetas(metas map[string]KeyMeta) {
	if s == nil {
		return
	}
	cloned := make(map[string]KeyMeta, len(metas))
	for hash, meta := range metas {
		hash = strings.TrimSpace(hash)
		if hash == "" {
			continue
		}
		meta.Name = strings.TrimSpace(meta.Name)
		if meta.Policy.Mode == "" {
			meta.Policy.Mode = sdkaccess.BillingModeUnlimited
		}
		cloned[hash] = meta
	}
	s.mu.Lock()
	s.keyMetas = cloned
	s.mu.Unlock()
}

// SetKeyNames replaces only the display names while preserving existing policies.
func (s *Store) SetKeyNames(names map[string]string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make(map[string]KeyMeta, len(names))
	for hash, name := range names {
		hash = strings.TrimSpace(hash)
		if hash == "" {
			continue
		}
		meta := s.keyMetas[hash]
		meta.Name = strings.TrimSpace(name)
		if meta.Policy.Mode == "" {
			meta.Policy.Mode = sdkaccess.BillingModeUnlimited
		}
		next[hash] = meta
	}
	s.keyMetas = next
}

// KeyName returns the configured display name for a key hash.
func (s *Store) KeyName(keyHash string) string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.keyMetas[strings.TrimSpace(keyHash)].Name
}

// KeyMetaFor returns the configured metadata for a key hash.
func (s *Store) KeyMetaFor(keyHash string) (KeyMeta, bool) {
	if s == nil {
		return KeyMeta{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	meta, ok := s.keyMetas[strings.TrimSpace(keyHash)]
	return meta, ok
}
// CheckQuota checks whether a key with policy is allowed to start a new request at time at.
func (s *Store) CheckQuota(keyHash string, policy sdkaccess.BillingPolicy, at time.Time) (bool, string) {
	snap := s.Snapshot(keyHash, policy, at)
	if !snap.Exceeded {
		return true, ""
	}
	switch snap.BillingMode {
	case sdkaccess.BillingModePostpaid:
		creditUsed := 0.0
		if snap.Monthly.CreditUsed != nil {
			creditUsed = *snap.Monthly.CreditUsed
		}
		return false, fmt.Sprintf(
			"API key monthly credit limit exceeded (credit used %.4f / %.2f, prepaid balance %.4f)",
			creditUsed,
			policy.MonthlyCreditLimit,
			snap.PrepaidBalance,
		)
	case sdkaccess.BillingModePrepaid:
		if policy.OverdraftLimit <= 0 {
			return false, fmt.Sprintf("API key prepaid balance exhausted (balance %.4f)", snap.WalletBalance)
		}
		return false, fmt.Sprintf(
			"API key prepaid balance and overdraft limit exhausted (balance %.4f, overdraft limit %.2f)",
			snap.WalletBalance,
			policy.OverdraftLimit,
		)
	default:
		return true, ""
	}
}

// Snapshot builds a consistent point-in-time billing snapshot for a key.
func (s *Store) Snapshot(keyHash string, policy sdkaccess.BillingPolicy, at time.Time) AccountSnapshot {
	keyHash = strings.TrimSpace(keyHash)
	month := MonthKey(at)

	var (
		name    string
		wallet  WalletState
		monthly MonthlySpend
	)
	if s != nil {
		s.mu.RLock()
		name = s.keyMetas[keyHash].Name
		if w := s.wallets[keyHash]; w != nil {
			wallet = *w
		}
		if m := s.spends[month][keyHash]; m != nil {
			monthly = *m
		}
		s.mu.RUnlock()
	}

	return buildAccountSnapshot(keyHash, name, policy, month, at, wallet, monthly)
}

func buildAccountSnapshot(
	keyHash, name string,
	policy sdkaccess.BillingPolicy,
	month string,
	at time.Time,
	wallet WalletState,
	monthly MonthlySpend,
) AccountSnapshot {
	mode := policy.Mode
	if mode == "" {
		mode = sdkaccess.BillingModeUnlimited
	}
	prepaidBalance := math.Max(wallet.Balance, 0)

	snap := AccountSnapshot{
		Name:           name,
		KeyHash:        keyHash,
		BillingMode:    mode,
		CurrentMonth:   month,
		WalletBalance:  wallet.Balance,
		PrepaidBalance: prepaidBalance,
		Monthly: MonthlySnapshot{
			Month:        month,
			TotalUsed:    monthly.Total,
			RequestCount: monthly.RequestCount,
			TotalTokens:  monthly.TotalTokens,
		},
	}

	switch mode {
	case sdkaccess.BillingModePostpaid:
		creditLimit := policy.MonthlyCreditLimit
		creditRemaining := math.Max(0, creditLimit-monthly.Credit)
		available := prepaidBalance + creditRemaining
		prepaidUsed := monthly.Prepaid
		creditUsed := monthly.Credit
		snap.ResetsAt = NextMonthReset(at)
		snap.Available = &available
		snap.Exceeded = available <= 0
		snap.Monthly.PrepaidUsed = &prepaidUsed
		snap.Monthly.CreditUsed = &creditUsed
		snap.Monthly.CreditLimit = &creditLimit
		snap.Monthly.CreditRemaining = &creditRemaining

	case sdkaccess.BillingModePrepaid:
		overdraftLimit := math.Max(0, policy.OverdraftLimit)
		overdraftUsed := math.Max(0, -wallet.Balance)
		overdraftRemaining := math.Max(0, overdraftLimit-overdraftUsed)
		available := math.Max(0, wallet.Balance+overdraftLimit)
		prepaidUsed := monthly.Prepaid
		creditUsed := monthly.Credit
		snap.Available = &available
		snap.Exceeded = available <= 0
		snap.Monthly.PrepaidUsed = &prepaidUsed
		snap.Monthly.CreditUsed = &creditUsed
		snap.Overdraft = &OverdraftSnapshot{
			Limit:     overdraftLimit,
			Used:      overdraftUsed,
			Remaining: overdraftRemaining,
		}

	default:
		snap.BillingMode = sdkaccess.BillingModeUnlimited
		snap.ResetsAt = NextMonthReset(at)
		snap.Available = nil
		snap.Exceeded = false
	}

	return snap
}

func computeUsageSplit(mode sdkaccess.BillingMode, walletBalance, cost float64) (fromPrepaid, fromCredit, deltaWallet float64) {
	if cost <= 0 {
		return 0, 0, 0
	}
	switch mode {
	case sdkaccess.BillingModePostpaid:
		fromPrepaid = math.Min(math.Max(walletBalance, 0), cost)
		fromCredit = cost - fromPrepaid
		deltaWallet = -fromPrepaid
		return fromPrepaid, fromCredit, deltaWallet
	case sdkaccess.BillingModePrepaid:
		fromPrepaid = math.Min(math.Max(walletBalance, 0), cost)
		fromCredit = cost - fromPrepaid
		deltaWallet = -cost
		return fromPrepaid, fromCredit, deltaWallet
	default:
		return 0, 0, 0
	}
}

// HandleUsage prices one usage record, deducts from wallet/credit according to
// the key's billing policy, and persists atomically to PostgreSQL when configured.
func (s *Store) HandleUsage(ctx context.Context, record coreusage.Record) {
	if s == nil || record.Failed {
		return
	}
	rawKey := strings.TrimSpace(record.APIKey)
	if rawKey == "" && ctx != nil {
		rawKey = strings.TrimSpace(coreusage.APIKeyFromContext(ctx))
	}
	if rawKey == "" {
		return
	}
	requestedAt := record.RequestedAt
	if requestedAt.IsZero() {
		requestedAt = time.Now()
	}
	keyHash := HashAPIKey(rawKey)
	yearMonth := MonthKey(requestedAt)
	cost, tokens := CostUSDForRecord(record)

	s.mu.RLock()
	meta := s.keyMetas[keyHash]
	db := s.db
	s.mu.RUnlock()

	mode := meta.Policy.Mode
	if mode == "" {
		mode = sdkaccess.BillingModeUnlimited
	}

	if db != nil {
		if s.persistUsage(db, record, requestedAt, yearMonth, keyHash, meta.Name, mode, tokens, cost) {
			return
		}
	}

	// In-memory fallback (no DB configured, or DB transaction failed).
	// When DB is configured (db != nil), do NOT bump w.Version so the next
	// authoritative DB commit can always overwrite the fallback wallet state.
	outputTotal := tokens.Output + tokens.Reasoning
	totalTokens := tokens.Input + outputTotal
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.wallets[keyHash]
	if w == nil {
		w = &WalletState{}
		s.wallets[keyHash] = w
	}
	fromPrepaid, fromCredit, deltaWallet := computeUsageSplit(mode, w.Balance, cost)
	w.Balance += deltaWallet
	w.TotalSpent += cost
	if db == nil {
		w.Version++
	}
	w.UpdatedAt = requestedAt

	monthSpends := s.spends[yearMonth]
	if monthSpends == nil {
		monthSpends = make(map[string]*MonthlySpend)
		s.spends[yearMonth] = monthSpends
	}
	m := monthSpends[keyHash]
	if m == nil {
		m = &MonthlySpend{}
		monthSpends[keyHash] = m
	}
	m.Total += cost
	m.Prepaid += fromPrepaid
	m.Credit += fromCredit
	m.RequestCount++
	m.TotalTokens += totalTokens
}

func (s *Store) persistUsage(
	db *sql.DB,
	record coreusage.Record,
	requestedAt time.Time,
	yearMonth, keyHash, keyName string,
	mode sdkaccess.BillingMode,
	tokens TokenCounts,
	cost float64,
) bool {
	outputTotal := tokens.Output + tokens.Reasoning
	totalTokens := tokens.Input + outputTotal

	ctx, cancel := context.WithTimeout(context.Background(), persistenceTimeout)
	defer cancel()

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		log.WithError(err).Warn("billing: failed to begin usage transaction")
		return false
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	if _, err = tx.ExecContext(ctx, ensureWalletRowSQL, keyHash, keyName); err != nil {
		log.WithError(err).Warn("billing: failed to ensure wallet row")
		return false
	}

	var currentBalance float64
	var currentVersion int64
	if err = tx.QueryRowContext(ctx, lockWalletRowSQL, keyHash).Scan(&currentBalance, &currentVersion); err != nil {
		log.WithError(err).Warn("billing: failed to lock wallet row")
		return false
	}

	fromPrepaid, fromCredit, deltaWallet := computeUsageSplit(mode, currentBalance, cost)

	var updatedWallet WalletState
	if err = tx.QueryRowContext(ctx, updateWalletUsageSQL, keyHash, keyName, deltaWallet, cost).Scan(
		&updatedWallet.Balance,
		&updatedWallet.TotalTopup,
		&updatedWallet.TotalSpent,
		&updatedWallet.Version,
		&updatedWallet.UpdatedAt,
	); err != nil {
		log.WithError(err).Warn("billing: failed to update wallet for usage")
		return false
	}

	if _, err = tx.ExecContext(ctx, insertUsageRecordSQL,
		record.RequestID, record.TraceID, requestedAt, yearMonth, keyHash, keyName,
		record.Provider, record.Model,
		tokens.Input, tokens.UncachedInput, tokens.CacheRead, tokens.CacheWrite,
		outputTotal, tokens.Reasoning, totalTokens,
		cost, string(mode), fromPrepaid, fromCredit, updatedWallet.Balance,
	); err != nil {
		log.WithError(err).Warn("billing: failed to record usage")
		return false
	}

	var updatedMonthly MonthlySpend
	if err = tx.QueryRowContext(ctx, upsertMonthlyUsageSQL,
		keyHash, yearMonth, keyName,
		tokens.Input, tokens.UncachedInput, tokens.CacheRead, tokens.CacheWrite,
		outputTotal, tokens.Reasoning, totalTokens,
		cost, fromPrepaid, fromCredit,
	).Scan(
		&updatedMonthly.Total,
		&updatedMonthly.Prepaid,
		&updatedMonthly.Credit,
		&updatedMonthly.RequestCount,
		&updatedMonthly.TotalTokens,
	); err != nil {
		log.WithError(err).Warn("billing: failed to update monthly usage")
		return false
	}

	if err = tx.Commit(); err != nil {
		log.WithError(err).Warn("billing: failed to commit usage transaction")
		return false
	}
	tx = nil

	s.applyCommittedState(keyHash, yearMonth, updatedWallet, &updatedMonthly)
	return true
}

func (s *Store) applyCommittedState(keyHash, yearMonth string, wallet WalletState, monthly *MonthlySpend) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cached := s.wallets[keyHash]
	if cached == nil || wallet.Version > cached.Version {
		w := wallet
		s.wallets[keyHash] = &w
	}
	if monthly != nil && yearMonth != "" {
		monthSpends := s.spends[yearMonth]
		if monthSpends == nil {
			monthSpends = make(map[string]*MonthlySpend)
			s.spends[yearMonth] = monthSpends
		}
		existing := monthSpends[keyHash]
		if existing == nil || monthly.RequestCount > existing.RequestCount {
			m := *monthly
			monthSpends[keyHash] = &m
		}
	}
}

// initialize connects to PostgreSQL, runs idempotent DDL migrations & backfill,
// and warms the in-memory current-month and wallet caches.
func (s *Store) initialize() {
	if s == nil || s.dsn == "" {
		return
	}
	db, err := sql.Open("pgx", s.dsn)
	if err != nil {
		log.WithError(err).Warn("billing: failed to open usage database; continuing with in-memory accounting")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), persistenceTimeout)
	defer cancel()
	if err = db.PingContext(ctx); err != nil {
		_ = db.Close()
		log.WithError(err).Warn("billing: usage database unreachable; continuing with in-memory accounting")
		return
	}
	for _, statement := range schemaMigrations {
		if _, err = db.ExecContext(ctx, statement); err != nil {
			log.WithError(err).Warn("billing: failed to prepare billing schema; continuing with in-memory accounting")
			_ = db.Close()
			return
		}
	}
	if err = runOneTimeBackfill(ctx, db); err != nil {
		log.WithError(err).Warn("billing: failed to run one-time monthly credit backfill; continuing with in-memory accounting")
		_ = db.Close()
		return
	}
	s.warmMonth(ctx, db, MonthKey(time.Now()))
	s.warmWallets(ctx, db)
	s.mu.Lock()
	s.db = db
	s.mu.Unlock()
}

func runOneTimeBackfill(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()
	var applied string
	err = tx.QueryRowContext(ctx, `SELECT name FROM billing_schema_migrations WHERE name = $1`, backfillMonthlyCreditMigrationName).Scan(&applied)
	if err == nil {
		return nil
	}
	if err != sql.ErrNoRows {
		return err
	}
	if _, err = tx.ExecContext(ctx, backfillMonthlyCreditSQL); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO billing_schema_migrations (name) VALUES ($1) ON CONFLICT (name) DO NOTHING`, backfillMonthlyCreditMigrationName); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	tx = nil
	return nil
}

func (s *Store) warmMonth(ctx context.Context, db *sql.DB, yearMonth string) {
	rows, err := db.QueryContext(ctx,
		`SELECT key_hash, year_month, cost_usd::double precision, prepaid_cost_usd::double precision, credit_cost_usd::double precision, request_count, total_tokens
		   FROM api_key_monthly_usage
		  WHERE year_month = $1`,
		yearMonth,
	)
	if err != nil {
		log.WithError(err).Warn("billing: failed to warm monthly usage cache")
		return
	}
	defer rows.Close()

	s.mu.Lock()
	defer s.mu.Unlock()
	for rows.Next() {
		var keyHash, month string
		var m MonthlySpend
		if err = rows.Scan(&keyHash, &month, &m.Total, &m.Prepaid, &m.Credit, &m.RequestCount, &m.TotalTokens); err != nil {
			log.WithError(err).Warn("billing: failed to scan monthly usage row")
			return
		}
		monthSpends := s.spends[month]
		if monthSpends == nil {
			monthSpends = make(map[string]*MonthlySpend)
			s.spends[month] = monthSpends
		}
		copyM := m
		monthSpends[keyHash] = &copyM
	}
	if err = rows.Err(); err != nil {
		log.WithError(err).Warn("billing: error iterating monthly usage rows")
	}
}

func (s *Store) warmWallets(ctx context.Context, db *sql.DB) {
	rows, err := db.QueryContext(ctx,
		`SELECT key_hash, wallet_balance::double precision, total_topup::double precision, total_spent::double precision, version, updated_at
		   FROM api_key_wallets`,
	)
	if err != nil {
		log.WithError(err).Warn("billing: failed to warm wallet cache")
		return
	}
	defer rows.Close()

	s.mu.Lock()
	defer s.mu.Unlock()
	for rows.Next() {
		var keyHash string
		var w WalletState
		if err = rows.Scan(&keyHash, &w.Balance, &w.TotalTopup, &w.TotalSpent, &w.Version, &w.UpdatedAt); err != nil {
			log.WithError(err).Warn("billing: failed to scan wallet row")
			return
		}
		copyW := w
		s.wallets[keyHash] = &copyW
	}
	if err = rows.Err(); err != nil {
		log.WithError(err).Warn("billing: error iterating wallet rows")
	}
}

// adoptMemory copies in-memory state from a previous store so a DSN change
// does not reset already observed spending or wallets.
func (s *Store) adoptMemory(previous *Store) {
	if s == nil || previous == nil {
		return
	}
	previous.mu.RLock()
	spends := make(map[string]map[string]*MonthlySpend, len(previous.spends))
	for month, entries := range previous.spends {
		cloned := make(map[string]*MonthlySpend, len(entries))
		for keyHash, m := range entries {
			if m != nil {
				copyM := *m
				cloned[keyHash] = &copyM
			}
		}
		spends[month] = cloned
	}
	wallets := make(map[string]*WalletState, len(previous.wallets))
	for keyHash, w := range previous.wallets {
		if w != nil {
			copyW := *w
			wallets[keyHash] = &copyW
		}
	}
	metas := make(map[string]KeyMeta, len(previous.keyMetas))
	for keyHash, meta := range previous.keyMetas {
		metas[keyHash] = meta
	}
	ledger := append([]LedgerEntry(nil), previous.ledger...)
	ledgerByIdem := make(map[string]LedgerEntry, len(previous.ledgerByIdem))
	for k, v := range previous.ledgerByIdem {
		ledgerByIdem[k] = v
	}
	nextID := previous.nextLedgerID
	previous.mu.RUnlock()

	s.mu.Lock()
	s.spends = spends
	s.wallets = wallets
	s.keyMetas = metas
	s.ledger = ledger
	s.ledgerByIdem = ledgerByIdem
	s.nextLedgerID = nextID
	s.mu.Unlock()
}

// Close releases the database handle, if any.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	db := s.db
	s.db = nil
	s.mu.Unlock()
	if db != nil {
		return db.Close()
	}
	return nil
}

var (
	defaultMu    sync.RWMutex
	defaultStore = NewStore("")
)

// Default returns the process-wide billing store.
func Default() *Store {
	defaultMu.RLock()
	store := defaultStore
	defaultMu.RUnlock()
	if store != nil {
		return store
	}
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if defaultStore == nil {
		defaultStore = NewStore("")
	}
	return defaultStore
}

// Configure points the process-wide store at dsn (falling back to
// UsagePostgresDSNEnv) and refreshes the key metadata (names + billing policies).
// Reconfiguring with the same DSN only updates metadata.
func Configure(dsn string, keyMetas map[string]KeyMeta) {
	resolved := strings.TrimSpace(dsn)
	if resolved == "" {
		resolved = strings.TrimSpace(os.Getenv(UsagePostgresDSNEnv))
	}

	defaultMu.Lock()
	defer defaultMu.Unlock()
	if defaultStore != nil && defaultStore.dsn == resolved {
		defaultStore.SetKeyMetas(keyMetas)
		return
	}
	next := NewStore(resolved)
	next.SetKeyMetas(keyMetas)
	if defaultStore != nil {
		next.adoptMemory(defaultStore)
	}
	if resolved != "" {
		next.initialize()
	}
	previous := defaultStore
	defaultStore = next
	if previous != nil {
		_ = previous.Close()
	}
}

// SpentUSD returns the current store's total spend for a key hash in the month of at.
func SpentUSD(keyHash string, at time.Time) float64 {
	return Default().SpentUSD(keyHash, at)
}

// SpentUSDForMonth returns the current store's total spend for an explicit month.
func SpentUSDForMonth(keyHash, yearMonth string) float64 {
	return Default().SpentUSDForMonth(keyHash, yearMonth)
}

// KeyName returns the configured name for a key hash from the default store.
func KeyName(keyHash string) string {
	return Default().KeyName(keyHash)
}

// CheckQuota checks quota against the default store.
func CheckQuota(keyHash string, policy sdkaccess.BillingPolicy, at time.Time) (bool, string) {
	return Default().CheckQuota(keyHash, policy, at)
}

// Snapshot builds a billing snapshot from the default store.
func Snapshot(keyHash string, policy sdkaccess.BillingPolicy, at time.Time) AccountSnapshot {
	return Default().Snapshot(keyHash, policy, at)
}

// ResetForTesting replaces the process-wide store with a fresh in-memory one.
func ResetForTesting() {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	previous := defaultStore
	defaultStore = NewStore("")
	if previous != nil {
		_ = previous.Close()
	}
}

// ConfigureForTesting injects monthly credit spend without touching a database.
func ConfigureForTesting(spends map[string]map[string]float64) {
	store := NewStore("")
	for month, entries := range spends {
		cloned := make(map[string]*MonthlySpend, len(entries))
		for keyHash, cost := range entries {
			cloned[keyHash] = &MonthlySpend{Total: cost, Credit: cost}
		}
		store.spends[month] = cloned
	}
	defaultMu.Lock()
	defer defaultMu.Unlock()
	previous := defaultStore
	defaultStore = store
	if previous != nil {
		_ = previous.Close()
	}
}

// AddSpendForTesting adds monthly credit spend to the default store.
func AddSpendForTesting(keyHash, yearMonth string, cost float64) {
	store := Default()
	store.mu.Lock()
	defer store.mu.Unlock()
	monthSpends := store.spends[yearMonth]
	if monthSpends == nil {
		monthSpends = make(map[string]*MonthlySpend)
		store.spends[yearMonth] = monthSpends
	}
	m := monthSpends[keyHash]
	if m == nil {
		m = &MonthlySpend{}
		monthSpends[keyHash] = m
	}
	m.Total += cost
	m.Credit += cost
}

// SetWalletBalanceForTesting sets the in-memory wallet balance for a key hash.
func SetWalletBalanceForTesting(keyHash string, balance float64) {
	store := Default()
	store.mu.Lock()
	defer store.mu.Unlock()
	w := store.wallets[keyHash]
	if w == nil {
		w = &WalletState{}
		store.wallets[keyHash] = w
	}
	w.Balance = balance
	w.Version++
	w.UpdatedAt = time.Now().UTC()
}
