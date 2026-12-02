package billing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	sdkaccess "github.com/router-for-me/CLIProxyAPI/v8/sdk/access"
)

const (
	LedgerEntryTypeTopUp      = "topup"
	LedgerEntryTypeAdjustment = "adjustment"
)

var (
	// ErrDatabaseUnavailable is returned when PostgreSQL is configured via DSN
	// but the connection is currently unavailable.
	ErrDatabaseUnavailable = errors.New("billing database is unavailable")

	// ErrInvalidTopUp is returned when a topup/adjustment request fails validation.
	ErrInvalidTopUp = errors.New("invalid topup request")

	// ErrIdempotencyConflict is returned when an idempotency_key is reused with
	// different key_hash, entry_type, or amount.
	ErrIdempotencyConflict = errors.New("idempotency key conflict")
)

// TopUpRequest describes one wallet top-up or manual adjustment operation.
type TopUpRequest struct {
	KeyHash        string
	KeyName        string
	Policy         sdkaccess.BillingPolicy
	Amount         float64
	EntryType      string
	Note           string
	Operator       string
	IdempotencyKey string
}

// LedgerEntry is one immutable record from api_key_wallet_ledger.
type LedgerEntry struct {
	ID             int64     `json:"id"`
	KeyHash        string    `json:"key_hash"`
	Name           string    `json:"name,omitempty"`
	Type           string    `json:"type"`
	Amount         float64   `json:"amount"`
	BalanceBefore  float64   `json:"balance_before"`
	BalanceAfter   float64   `json:"balance_after"`
	IdempotencyKey string    `json:"idempotency_key,omitempty"`
	Note           string    `json:"note,omitempty"`
	Operator       string    `json:"operator,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// TopUpResult is returned by Store.TopUp.
type TopUpResult struct {
	IdempotentReplay bool            `json:"idempotent_replay"`
	Entry            LedgerEntry     `json:"entry"`
	Account          AccountSnapshot `json:"account"`
}

// AccountListFilter filters Store.ListAccounts results.
type AccountListFilter struct {
	KeyHash     string
	Name        string
	BillingMode sdkaccess.BillingMode
}

// MonthlyUsageItem represents one row from api_key_monthly_usage.
type MonthlyUsageItem struct {
	KeyHash      string  `json:"key_hash"`
	Name         string  `json:"name,omitempty"`
	Month        string  `json:"month"`
	RequestCount int64   `json:"request_count"`
	TotalTokens  int64   `json:"total_tokens"`
	TotalUsed    float64 `json:"total_used"`
	PrepaidUsed  float64 `json:"prepaid_used"`
	CreditUsed   float64 `json:"credit_used"`
}

func normalizeTopUpRequest(req TopUpRequest) (TopUpRequest, error) {
	req.KeyHash = strings.TrimSpace(req.KeyHash)
	if req.KeyHash == "" {
		return req, fmt.Errorf("%w: key_hash is required", ErrInvalidTopUp)
	}
	req.KeyName = strings.TrimSpace(req.KeyName)
	req.Note = strings.TrimSpace(req.Note)
	req.Operator = strings.TrimSpace(req.Operator)
	req.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)
	req.EntryType = strings.ToLower(strings.TrimSpace(req.EntryType))
	if req.EntryType == "" {
		req.EntryType = LedgerEntryTypeTopUp
	}
	if math.IsNaN(req.Amount) || math.IsInf(req.Amount, 0) || req.Amount == 0 {
		return req, fmt.Errorf("%w: amount must be a non-zero finite number", ErrInvalidTopUp)
	}
	switch req.EntryType {
	case LedgerEntryTypeTopUp:
		if req.Amount <= 0 {
			return req, fmt.Errorf("%w: topup amount must be > 0", ErrInvalidTopUp)
		}
	case LedgerEntryTypeAdjustment:
		// Positive or negative non-zero adjustment allowed.
	default:
		return req, fmt.Errorf("%w: type must be %q or %q", ErrInvalidTopUp, LedgerEntryTypeTopUp, LedgerEntryTypeAdjustment)
	}
	if req.Policy.Mode == "" {
		req.Policy.Mode = sdkaccess.BillingModeUnlimited
	}
	return req, nil
}

func ledgerMatchesRequest(entry LedgerEntry, req TopUpRequest) bool {
	return entry.KeyHash == req.KeyHash &&
		entry.Type == req.EntryType &&
		math.Abs(entry.Amount-req.Amount) <= 1e-9
}

// TopUp atomically credits or adjusts a key's wallet balance.
func (s *Store) TopUp(ctx context.Context, req TopUpRequest) (*TopUpResult, error) {
	if s == nil {
		return nil, ErrDatabaseUnavailable
	}
	req, err := normalizeTopUpRequest(req)
	if err != nil {
		return nil, err
	}

	s.mu.RLock()
	dsn := s.dsn
	db := s.db
	s.mu.RUnlock()

	if dsn != "" && db == nil {
		return nil, ErrDatabaseUnavailable
	}
	if db != nil {
		return s.topUpPostgres(ctx, db, req)
	}
	return s.topUpMemory(req)
}

func (s *Store) topUpMemory(req TopUpRequest) (*TopUpResult, error) {
	now := time.Now().UTC()
	s.mu.Lock()
	if req.IdempotencyKey != "" {
		if existing, ok := s.ledgerByIdem[req.IdempotencyKey]; ok {
			s.mu.Unlock()
			if !ledgerMatchesRequest(existing, req) {
				return nil, fmt.Errorf("%w: idempotency_key %q already used with different parameters", ErrIdempotencyConflict, req.IdempotencyKey)
			}
			return &TopUpResult{
				IdempotentReplay: true,
				Entry:            existing,
				Account:          s.Snapshot(req.KeyHash, req.Policy, now),
			}, nil
		}
	}

	w := s.wallets[req.KeyHash]
	if w == nil {
		w = &WalletState{}
		s.wallets[req.KeyHash] = w
	}
	balanceBefore := w.Balance
	balanceAfter := balanceBefore + req.Amount
	if req.Policy.Mode == sdkaccess.BillingModePostpaid && balanceAfter < 0 {
		s.mu.Unlock()
		return nil, fmt.Errorf("%w: postpaid wallet balance cannot become negative (current %.4f, amount %.4f)", ErrInvalidTopUp, balanceBefore, req.Amount)
	}

	w.Balance = balanceAfter
	w.TotalTopup += req.Amount
	w.Version++
	w.UpdatedAt = now

	s.nextLedgerID++
	entry := LedgerEntry{
		ID:             s.nextLedgerID,
		KeyHash:        req.KeyHash,
		Name:           req.KeyName,
		Type:           req.EntryType,
		Amount:         req.Amount,
		BalanceBefore:  balanceBefore,
		BalanceAfter:   balanceAfter,
		IdempotencyKey: req.IdempotencyKey,
		Note:           req.Note,
		Operator:       req.Operator,
		CreatedAt:      now,
	}
	s.ledger = append(s.ledger, entry)
	if req.IdempotencyKey != "" {
		s.ledgerByIdem[req.IdempotencyKey] = entry
	}
	s.mu.Unlock()

	return &TopUpResult{
		IdempotentReplay: false,
		Entry:            entry,
		Account:          s.Snapshot(req.KeyHash, req.Policy, now),
	}, nil
}

func (s *Store) topUpPostgres(ctx context.Context, db *sql.DB, req TopUpRequest) (*TopUpResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	txCtx, cancel := context.WithTimeout(ctx, persistenceTimeout)
	defer cancel()

	tx, err := db.BeginTx(txCtx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin topup transaction: %w", err)
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	if req.IdempotencyKey != "" {
		existing, found, errLookup := lookupLedgerByIdempotencyKey(txCtx, tx, req.IdempotencyKey)
		if errLookup != nil {
			return nil, fmt.Errorf("lookup idempotency key: %w", errLookup)
		}
		if found {
			_ = tx.Rollback()
			tx = nil
			if !ledgerMatchesRequest(existing, req) {
				return nil, fmt.Errorf("%w: idempotency_key %q already used with different parameters", ErrIdempotencyConflict, req.IdempotencyKey)
			}
			s.refreshWalletFromDB(txCtx, db, req.KeyHash)
			return &TopUpResult{
				IdempotentReplay: true,
				Entry:            existing,
				Account:          s.Snapshot(req.KeyHash, req.Policy, time.Now()),
			}, nil
		}
	}

	if _, err = tx.ExecContext(txCtx, ensureWalletRowSQL, req.KeyHash, req.KeyName); err != nil {
		return nil, fmt.Errorf("ensure wallet row: %w", err)
	}

	var balanceBefore float64
	var version int64
	if err = tx.QueryRowContext(txCtx, lockWalletRowSQL, req.KeyHash).Scan(&balanceBefore, &version); err != nil {
		return nil, fmt.Errorf("lock wallet row: %w", err)
	}

	balanceAfter := balanceBefore + req.Amount
	if req.Policy.Mode == sdkaccess.BillingModePostpaid && balanceAfter < 0 {
		return nil, fmt.Errorf("%w: postpaid wallet balance cannot become negative (current %.4f, amount %.4f)", ErrInvalidTopUp, balanceBefore, req.Amount)
	}

	var updatedWallet WalletState
	if err = tx.QueryRowContext(txCtx, updateWalletTopUpSQL, req.KeyHash, req.KeyName, req.Amount).Scan(
		&updatedWallet.Balance,
		&updatedWallet.TotalTopup,
		&updatedWallet.TotalSpent,
		&updatedWallet.Version,
		&updatedWallet.UpdatedAt,
	); err != nil {
		return nil, fmt.Errorf("update wallet balance: %w", err)
	}

	entry := LedgerEntry{
		KeyHash:        req.KeyHash,
		Name:           req.KeyName,
		Type:           req.EntryType,
		Amount:         req.Amount,
		BalanceBefore:  balanceBefore,
		BalanceAfter:   updatedWallet.Balance,
		IdempotencyKey: req.IdempotencyKey,
		Note:           req.Note,
		Operator:       req.Operator,
	}
	if err = tx.QueryRowContext(txCtx, insertWalletLedgerSQL,
		entry.KeyHash, entry.Name, entry.Type, entry.Amount,
		entry.BalanceBefore, entry.BalanceAfter,
		entry.IdempotencyKey, entry.Note, entry.Operator,
	).Scan(&entry.ID, &entry.CreatedAt); err != nil {
		var pgErr *pgconn.PgError
		if req.IdempotencyKey != "" && errors.As(err, &pgErr) && pgErr.Code == "23505" {
			_ = tx.Rollback()
			tx = nil
			existing, found, errLookup := lookupLedgerByIdempotencyKey(txCtx, db, req.IdempotencyKey)
			if errLookup == nil && found {
				if !ledgerMatchesRequest(existing, req) {
					return nil, fmt.Errorf("%w: idempotency_key %q already used with different parameters", ErrIdempotencyConflict, req.IdempotencyKey)
				}
				s.refreshWalletFromDB(txCtx, db, req.KeyHash)
				return &TopUpResult{
					IdempotentReplay: true,
					Entry:            existing,
					Account:          s.Snapshot(req.KeyHash, req.Policy, time.Now()),
				}, nil
			}
		}
		return nil, fmt.Errorf("insert wallet ledger: %w", err)
	}

	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit topup transaction: %w", err)
	}
	tx = nil

	s.applyCommittedState(req.KeyHash, "", updatedWallet, nil)

	return &TopUpResult{
		IdempotentReplay: false,
		Entry:            entry,
		Account:          s.Snapshot(req.KeyHash, req.Policy, time.Now()),
	}, nil
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func lookupLedgerByIdempotencyKey(ctx context.Context, q queryRower, key string) (LedgerEntry, bool, error) {
	var e LedgerEntry
	err := q.QueryRowContext(ctx, selectLedgerByIdempotencyKeySQL, key).Scan(
		&e.ID, &e.KeyHash, &e.Name, &e.Type, &e.Amount,
		&e.BalanceBefore, &e.BalanceAfter,
		&e.IdempotencyKey, &e.Note, &e.Operator, &e.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return LedgerEntry{}, false, nil
	}
	if err != nil {
		return LedgerEntry{}, false, err
	}
	return e, true, nil
}

func (s *Store) refreshWalletFromDB(ctx context.Context, db *sql.DB, keyHash string) {
	if s == nil || db == nil || keyHash == "" {
		return
	}
	var w WalletState
	if err := db.QueryRowContext(ctx, selectWalletRowSQL, keyHash).Scan(
		&w.Balance, &w.TotalTopup, &w.TotalSpent, &w.Version, &w.UpdatedAt,
	); err == nil {
		s.applyCommittedState(keyHash, "", w, nil)
	}
}

// ListAccounts returns account snapshots for the given month and configured key metas.
func (s *Store) ListAccounts(ctx context.Context, month string, metas map[string]KeyMeta, filter AccountListFilter) ([]AccountSnapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	now := time.Now()
	refTime := now
	month = strings.TrimSpace(month)
	if month == "" {
		month = MonthKey(now)
	} else {
		parsed, err := time.ParseInLocation(YearMonthLayout, month, time.Local)
		if err != nil {
			return nil, fmt.Errorf("invalid month %q: expected YYYY-MM", month)
		}
		refTime = parsed
	}

	monthlyMap := make(map[string]MonthlySpend)
	walletMap := make(map[string]WalletState)

	if s != nil {
		s.mu.RLock()
		dsn := s.dsn
		db := s.db
		for k, w := range s.wallets {
			if w != nil {
				walletMap[k] = *w
			}
		}
		for k, m := range s.spends[month] {
			if m != nil {
				monthlyMap[k] = *m
			}
		}
		s.mu.RUnlock()

		if dsn != "" && db == nil {
			return nil, ErrDatabaseUnavailable
		}

		if db != nil {
			qCtx, cancel := context.WithTimeout(ctx, persistenceTimeout)
			defer cancel()

			rows, err := db.QueryContext(qCtx,
				`SELECT key_hash, cost_usd::double precision, prepaid_cost_usd::double precision, credit_cost_usd::double precision, request_count, total_tokens
				   FROM api_key_monthly_usage
				  WHERE year_month = $1`,
				month,
			)
			if err != nil {
				return nil, fmt.Errorf("query monthly usage: %w", err)
			}
			for rows.Next() {
				var kh string
				var m MonthlySpend
				if err := rows.Scan(&kh, &m.Total, &m.Prepaid, &m.Credit, &m.RequestCount, &m.TotalTokens); err != nil {
					_ = rows.Close()
					return nil, fmt.Errorf("scan monthly usage: %w", err)
				}
				monthlyMap[kh] = m
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("iterate monthly usage: %w", err)
			}
			_ = rows.Close()

			wRows, err := db.QueryContext(qCtx,
				`SELECT key_hash, wallet_balance::double precision, total_topup::double precision, total_spent::double precision, version, updated_at
				   FROM api_key_wallets`,
			)
			if err != nil {
				return nil, fmt.Errorf("query wallets: %w", err)
			}
			for wRows.Next() {
				var kh string
				var w WalletState
				if err := wRows.Scan(&kh, &w.Balance, &w.TotalTopup, &w.TotalSpent, &w.Version, &w.UpdatedAt); err != nil {
					_ = wRows.Close()
					return nil, fmt.Errorf("scan wallets: %w", err)
				}
				walletMap[kh] = w
			}
			if err := wRows.Err(); err != nil {
				_ = wRows.Close()
				return nil, fmt.Errorf("iterate wallets: %w", err)
			}
			_ = wRows.Close()
		}
	}

	keys := make([]string, 0, len(metas))
	for kh := range metas {
		keys = append(keys, kh)
	}
	sort.Slice(keys, func(i, j int) bool {
		ni, nj := metas[keys[i]].Name, metas[keys[j]].Name
		if ni != nj {
			return ni < nj
		}
		return keys[i] < keys[j]
	})

	result := make([]AccountSnapshot, 0, len(keys))
	for _, kh := range keys {
		meta := metas[kh]
		if filter.KeyHash != "" && kh != filter.KeyHash {
			continue
		}
		if filter.Name != "" && meta.Name != filter.Name {
			continue
		}
		mode := meta.Policy.Mode
		if mode == "" {
			mode = sdkaccess.BillingModeUnlimited
		}
		if filter.BillingMode != "" && mode != filter.BillingMode {
			continue
		}
		snap := buildAccountSnapshot(kh, meta.Name, meta.Policy, month, refTime, walletMap[kh], monthlyMap[kh])
		result = append(result, snap)
	}
	return result, nil
}

// ListMonthlyUsage returns historical monthly usage records ordered by year_month DESC.
func (s *Store) ListMonthlyUsage(ctx context.Context, keyHash, fromMonth, toMonth string) ([]MonthlyUsageItem, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	keyHash = strings.TrimSpace(keyHash)
	fromMonth = strings.TrimSpace(fromMonth)
	toMonth = strings.TrimSpace(toMonth)

	if s == nil {
		return []MonthlyUsageItem{}, nil
	}

	s.mu.RLock()
	dsn := s.dsn
	db := s.db
	s.mu.RUnlock()

	if dsn != "" && db == nil {
		return nil, ErrDatabaseUnavailable
	}

	if db != nil {
		qCtx, cancel := context.WithTimeout(ctx, persistenceTimeout)
		defer cancel()
		var clauses []string
		var args []any
		if keyHash != "" {
			args = append(args, keyHash)
			clauses = append(clauses, fmt.Sprintf("key_hash = $%d", len(args)))
		}
		if fromMonth != "" {
			args = append(args, fromMonth)
			clauses = append(clauses, fmt.Sprintf("year_month >= $%d", len(args)))
		}
		if toMonth != "" {
			args = append(args, toMonth)
			clauses = append(clauses, fmt.Sprintf("year_month <= $%d", len(args)))
		}
		query := `SELECT key_hash, key_name, year_month, request_count, total_tokens,
		                 cost_usd::double precision, prepaid_cost_usd::double precision, credit_cost_usd::double precision
		            FROM api_key_monthly_usage`
		if len(clauses) > 0 {
			query += " WHERE " + strings.Join(clauses, " AND ")
		}
		query += " ORDER BY year_month DESC, key_hash ASC"

		rows, err := db.QueryContext(qCtx, query, args...)
		if err != nil {
			return nil, fmt.Errorf("query monthly history: %w", err)
		}
		defer rows.Close()

		items := make([]MonthlyUsageItem, 0)
		for rows.Next() {
			var item MonthlyUsageItem
			if err := rows.Scan(
				&item.KeyHash, &item.Name, &item.Month,
				&item.RequestCount, &item.TotalTokens,
				&item.TotalUsed, &item.PrepaidUsed, &item.CreditUsed,
			); err != nil {
				return nil, fmt.Errorf("scan monthly history: %w", err)
			}
			if item.Name == "" {
				item.Name = s.KeyName(item.KeyHash)
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate monthly history: %w", err)
		}
		return items, nil
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]MonthlyUsageItem, 0)
	for month, byKey := range s.spends {
		if fromMonth != "" && month < fromMonth {
			continue
		}
		if toMonth != "" && month > toMonth {
			continue
		}
		for kh, m := range byKey {
			if m == nil {
				continue
			}
			if keyHash != "" && kh != keyHash {
				continue
			}
			items = append(items, MonthlyUsageItem{
				KeyHash:      kh,
				Name:         s.keyMetas[kh].Name,
				Month:        month,
				RequestCount: m.RequestCount,
				TotalTokens:  m.TotalTokens,
				TotalUsed:    m.Total,
				PrepaidUsed:  m.Prepaid,
				CreditUsed:   m.Credit,
			})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Month != items[j].Month {
			return items[i].Month > items[j].Month
		}
		return items[i].KeyHash < items[j].KeyHash
	})
	return items, nil
}

// ListLedger returns wallet top-up and adjustment ledger entries ordered newest-first.
func (s *Store) ListLedger(ctx context.Context, keyHash string, limit, offset int) ([]LedgerEntry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	keyHash = strings.TrimSpace(keyHash)
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}

	if s == nil {
		return []LedgerEntry{}, nil
	}

	s.mu.RLock()
	dsn := s.dsn
	db := s.db
	s.mu.RUnlock()

	if dsn != "" && db == nil {
		return nil, ErrDatabaseUnavailable
	}

	if db != nil {
		qCtx, cancel := context.WithTimeout(ctx, persistenceTimeout)
		defer cancel()

		var query string
		var args []any
		if keyHash != "" {
			query = `SELECT id, key_hash, key_name, entry_type, amount::double precision,
			                balance_before::double precision, balance_after::double precision,
			                COALESCE(idempotency_key, ''), note, operator, created_at
			           FROM api_key_wallet_ledger
			          WHERE key_hash = $1
			          ORDER BY created_at DESC, id DESC
			          LIMIT $2 OFFSET $3`
			args = []any{keyHash, limit, offset}
		} else {
			query = `SELECT id, key_hash, key_name, entry_type, amount::double precision,
			                balance_before::double precision, balance_after::double precision,
			                COALESCE(idempotency_key, ''), note, operator, created_at
			           FROM api_key_wallet_ledger
			          ORDER BY created_at DESC, id DESC
			          LIMIT $1 OFFSET $2`
			args = []any{limit, offset}
		}

		rows, err := db.QueryContext(qCtx, query, args...)
		if err != nil {
			return nil, fmt.Errorf("query wallet ledger: %w", err)
		}
		defer rows.Close()

		entries := make([]LedgerEntry, 0)
		for rows.Next() {
			var e LedgerEntry
			if err := rows.Scan(
				&e.ID, &e.KeyHash, &e.Name, &e.Type, &e.Amount,
				&e.BalanceBefore, &e.BalanceAfter,
				&e.IdempotencyKey, &e.Note, &e.Operator, &e.CreatedAt,
			); err != nil {
				return nil, fmt.Errorf("scan wallet ledger: %w", err)
			}
			entries = append(entries, e)
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate wallet ledger: %w", err)
		}
		return entries, nil
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	filtered := make([]LedgerEntry, 0, len(s.ledger))
	for i := len(s.ledger) - 1; i >= 0; i-- {
		e := s.ledger[i]
		if keyHash != "" && e.KeyHash != keyHash {
			continue
		}
		filtered = append(filtered, e)
	}
	if offset >= len(filtered) {
		return []LedgerEntry{}, nil
	}
	end := offset + limit
	if end > len(filtered) {
		end = len(filtered)
	}
	return filtered[offset:end], nil
}
