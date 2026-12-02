package billing

import (
	"context"
	"errors"
	"testing"
	"time"

	sdkaccess "github.com/router-for-me/CLIProxyAPI/v8/sdk/access"
	coreusage "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

func fixedCostRecord(key string, at time.Time, tokens int64) coreusage.Record {
	// With input rate 1.0 per 1M tokens, 1_000_000 input tokens = 1.00.
	return coreusage.Record{
		APIKey:      key,
		Model:       "unit-model",
		Alias:       "unit-model",
		RequestedAt: at,
		Detail: coreusage.Detail{
			InputTokens: tokens,
			TotalTokens: tokens,
		},
	}
}

func installUnitPricing(t *testing.T) {
	t.Helper()
	ConfigurePricing([]RateEntry{{
		Model:   "unit-model",
		Pricing: Pricing{Input: 1.0},
	}})
	t.Cleanup(func() { ConfigurePricing(nil) })
}

func TestPostpaidPrepaidFirstSplitAndMonthlyReset(t *testing.T) {
	installUnitPricing(t)
	store := NewStore("")
	key := "alice-key"
	keyHash := HashAPIKey(key)
	policy := sdkaccess.BillingPolicy{Mode: sdkaccess.BillingModePostpaid, MonthlyCreditLimit: 10.0}
	store.SetKeyMetas(map[string]KeyMeta{
		keyHash: {Name: "alice", Policy: policy},
	})

	// Top up 3.00 into prepaid wallet.
	res, err := store.TopUp(context.Background(), TopUpRequest{
		KeyHash:        keyHash,
		KeyName:        "alice",
		Policy:         policy,
		Amount:         3.0,
		EntryType:      LedgerEntryTypeTopUp,
		IdempotencyKey: "alice-topup-1",
	})
	if err != nil {
		t.Fatalf("TopUp failed: %v", err)
	}
	if res.IdempotentReplay || !almostEqual(res.Entry.BalanceAfter, 3.0) {
		t.Fatalf("unexpected topup result: %+v", res)
	}

	// Single request costs 5.00 -> splits into 3.00 prepaid + 2.00 credit.
	nov := time.Date(2026, 11, 20, 12, 0, 0, 0, time.Local)
	store.HandleUsage(context.Background(), fixedCostRecord(key, nov, 5_000_000))

	snapNov := store.Snapshot(keyHash, policy, nov)
	if !almostEqual(snapNov.WalletBalance, 0) || !almostEqual(snapNov.PrepaidBalance, 0) {
		t.Fatalf("wallet should be 0, got %+v", snapNov)
	}
	if !almostEqual(snapNov.Monthly.TotalUsed, 5.0) ||
		snapNov.Monthly.PrepaidUsed == nil || !almostEqual(*snapNov.Monthly.PrepaidUsed, 3.0) ||
		snapNov.Monthly.CreditUsed == nil || !almostEqual(*snapNov.Monthly.CreditUsed, 2.0) ||
		snapNov.Monthly.CreditRemaining == nil || !almostEqual(*snapNov.Monthly.CreditRemaining, 8.0) ||
		snapNov.Available == nil || !almostEqual(*snapNov.Available, 8.0) {
		t.Fatalf("nov snapshot mismatch: %+v", snapNov)
	}

	// Exhaust remaining 8.00 credit -> blocked in Nov.
	store.HandleUsage(context.Background(), fixedCostRecord(key, nov, 8_000_000))
	if allowed, _ := store.CheckQuota(keyHash, policy, nov); allowed {
		t.Fatal("expected postpaid key to be blocked after exhausting monthly credit")
	}

	// Next month (Dec) automatically resets monthly credit to full 10.00!
	dec := time.Date(2026, 12, 1, 0, 1, 0, 0, time.Local)
	if allowed, reason := store.CheckQuota(keyHash, policy, dec); !allowed {
		t.Fatalf("expected postpaid key to reset in Dec, got blocked: %s", reason)
	}
	snapDec := store.Snapshot(keyHash, policy, dec)
	if snapDec.Available == nil || !almostEqual(*snapDec.Available, 10.0) {
		t.Fatalf("dec available = %+v, want 10.0", snapDec)
	}
}

func TestPrepaidOverdraftTopUpRefillAndMonthlyStats(t *testing.T) {
	installUnitPricing(t)
	store := NewStore("")
	key := "bob-key"
	keyHash := HashAPIKey(key)
	policy := sdkaccess.BillingPolicy{Mode: sdkaccess.BillingModePrepaid, OverdraftLimit: 10.0}
	store.SetKeyMetas(map[string]KeyMeta{
		keyHash: {Name: "bob", Policy: policy},
	})

	nov := time.Date(2026, 11, 15, 10, 0, 0, 0, time.Local)
	// Spend 3.50 from 0 balance -> wallet becomes -3.50, still allowed (overdraft 10).
	store.HandleUsage(context.Background(), fixedCostRecord(key, nov, 3_500_000))
	snap := store.Snapshot(keyHash, policy, nov)
	if !almostEqual(snap.WalletBalance, -3.5) || !almostEqual(snap.PrepaidBalance, 0) {
		t.Fatalf("wallet = %+v", snap)
	}
	if snap.Overdraft == nil || !almostEqual(snap.Overdraft.Used, 3.5) || !almostEqual(snap.Overdraft.Remaining, 6.5) {
		t.Fatalf("overdraft = %+v", snap.Overdraft)
	}
	if snap.Available == nil || !almostEqual(*snap.Available, 6.5) || snap.Exceeded {
		t.Fatalf("available/exceeded = %+v", snap)
	}
	if !almostEqual(snap.Monthly.TotalUsed, 3.5) {
		t.Fatalf("monthly total = %v, want 3.5", snap.Monthly.TotalUsed)
	}

	// Top up 50.00 -> automatically fills -3.50 debt, net balance = 46.50.
	res, err := store.TopUp(context.Background(), TopUpRequest{
		KeyHash: keyHash,
		KeyName: "bob",
		Policy:  policy,
		Amount:  50.0,
	})
	if err != nil {
		t.Fatalf("TopUp failed: %v", err)
	}
	if !almostEqual(res.Entry.BalanceBefore, -3.5) || !almostEqual(res.Entry.BalanceAfter, 46.5) {
		t.Fatalf("entry = %+v", res.Entry)
	}
	if res.Account.Overdraft == nil || !almostEqual(res.Account.Overdraft.Used, 0) || !almostEqual(*res.Account.Available, 56.5) {
		t.Fatalf("account after topup = %+v", res.Account)
	}

	// Monthly usage history still preserves Nov spend.
	history, err := store.ListMonthlyUsage(context.Background(), keyHash, "2026-01", "2026-12")
	if err != nil || len(history) != 1 || history[0].Month != "2026-11" || !almostEqual(history[0].TotalUsed, 3.5) {
		t.Fatalf("monthly history = %+v, err=%v", history, err)
	}
}

func TestTopUpIdempotencyConflictAndValidation(t *testing.T) {
	store := NewStore("")
	keyHash := HashAPIKey("alice-key")
	policy := sdkaccess.BillingPolicy{Mode: sdkaccess.BillingModePostpaid, MonthlyCreditLimit: 100}

	req := TopUpRequest{
		KeyHash:        keyHash,
		KeyName:        "alice",
		Policy:         policy,
		Amount:         25.0,
		EntryType:      LedgerEntryTypeTopUp,
		IdempotencyKey: "idem-001",
	}
	first, err := store.TopUp(context.Background(), req)
	if err != nil || first.IdempotentReplay {
		t.Fatalf("first topup = %+v, err=%v", first, err)
	}

	// Exact replay returns idempotent_replay: true without double-crediting.
	replay, err := store.TopUp(context.Background(), req)
	if err != nil || !replay.IdempotentReplay || replay.Entry.ID != first.Entry.ID {
		t.Fatalf("replay = %+v, err=%v", replay, err)
	}
	if got := store.WalletBalance(keyHash); !almostEqual(got, 25.0) {
		t.Fatalf("wallet = %v, want 25.0", got)
	}

	// Same idempotency_key with different amount -> 409 conflict.
	conflictReq := req
	conflictReq.Amount = 30.0
	if _, err := store.TopUp(context.Background(), conflictReq); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict, got %v", err)
	}

	// Postpaid negative adjustment that would make balance negative -> 400 invalid.
	_, err = store.TopUp(context.Background(), TopUpRequest{
		KeyHash:   keyHash,
		KeyName:   "alice",
		Policy:    policy,
		Amount:    -30.0,
		EntryType: LedgerEntryTypeAdjustment,
	})
	if !errors.Is(err, ErrInvalidTopUp) {
		t.Fatalf("expected ErrInvalidTopUp for negative postpaid balance, got %v", err)
	}

	// Store with configured DSN but nil db -> 503 ErrDatabaseUnavailable.
	disconnected := NewStore("postgres://unreachable:5432/db")
	if _, err := disconnected.TopUp(context.Background(), req); !errors.Is(err, ErrDatabaseUnavailable) {
		t.Fatalf("expected ErrDatabaseUnavailable, got %v", err)
	}
}

func TestApplyCommittedStateOutOfOrderPreservesMonthly(t *testing.T) {
	store := NewStore("")
	keyHash := HashAPIKey("race-key")
	month := "2026-12"

	// Concurrent TopUp commits version=2 first (no monthly payload).
	store.applyCommittedState(keyHash, "", WalletState{Balance: 100.0, Version: 2}, nil)

	// Earlier HandleUsage commits version=1 later (with monthly spend).
	store.applyCommittedState(keyHash, month, WalletState{Balance: 50.0, Version: 1}, &MonthlySpend{
		Total:        12.5,
		Prepaid:      0,
		Credit:       12.5,
		RequestCount: 1,
		TotalTokens:  5000,
	})

	// Wallet must keep newer version=2 balance (100.0), NOT revert to 50.0.
	if got := store.WalletBalance(keyHash); !almostEqual(got, 100.0) {
		t.Fatalf("wallet balance = %v, want 100.0", got)
	}
	// Monthly cache must still be updated despite lower wallet version.
	m := store.MonthlySpendForMonth(keyHash, month)
	if !almostEqual(m.Total, 12.5) || !almostEqual(m.Credit, 12.5) || m.RequestCount != 1 {
		t.Fatalf("monthly spend = %+v, want total=12.5 credit=12.5 request_count=1", m)
	}
}

func TestListAccountsHistoricalMonthResetsAt(t *testing.T) {
	store := NewStore("")
	keyHash := HashAPIKey("alice-key")
	policy := sdkaccess.BillingPolicy{Mode: sdkaccess.BillingModePostpaid, MonthlyCreditLimit: 500}
	metas := map[string]KeyMeta{
		keyHash: {Name: "alice", Policy: policy},
	}

	accounts, err := store.ListAccounts(nil, "2026-01", metas, AccountListFilter{})
	if err != nil {
		t.Fatalf("ListAccounts failed: %v", err)
	}
	if len(accounts) != 1 {
		t.Fatalf("accounts len = %d, want 1", len(accounts))
	}
	wantReset := time.Date(2026, 2, 1, 0, 0, 0, 0, time.Local).UTC().Format(time.RFC3339)
	if accounts[0].ResetsAt != wantReset {
		t.Fatalf("resets_at = %q, want %q", accounts[0].ResetsAt, wantReset)
	}
}
