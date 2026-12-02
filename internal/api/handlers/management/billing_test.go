package management

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/billing"
)

func billingTestRouter(h *Handler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	v8 := r.Group("/v8/management")
	v8.POST("/billing/topup", h.PostBillingTopUp)
	v8.GET("/billing/accounts", h.GetBillingAccounts)
	v8.GET("/billing/monthly", h.GetBillingMonthly)
	v8.GET("/billing/ledger", h.GetBillingLedger)
	return r
}

func TestManagementBillingEndpoints(t *testing.T) {
	billing.ResetForTesting()
	t.Cleanup(billing.ResetForTesting)

	h, _ := writeAPIKeysTestConfig(t, `config-version: 8
server: {port: 8317}
access:
  api-keys:
    - key: alice-key
      name: alice
      billing-mode: postpaid
      monthly-credit-limit: 500
    - key: bob-key
      name: bob
      billing-mode: prepaid
      overdraft-limit: 10
    - key: dup-key-1
      name: dup
    - key: dup-key-2
      name: dup
`)
	router := billingTestRouter(h)

	// 1. TopUp bob by name with idempotency_key.
	req := httptest.NewRequest(http.MethodPost, "/v8/management/billing/topup", strings.NewReader(
		`{"name":"bob","amount":100,"type":"topup","note":"wechat","operator":"chn","idempotency_key":"tx-1"}`,
	))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("topup status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var topupResp struct {
		Status           string                  `json:"status"`
		IdempotentReplay bool                    `json:"idempotent_replay"`
		Entry            billing.LedgerEntry     `json:"entry"`
		Account          billing.AccountSnapshot `json:"account"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &topupResp); err != nil {
		t.Fatalf("decode topup: %v", err)
	}
	if topupResp.Status != "ok" || topupResp.IdempotentReplay || topupResp.Entry.BalanceAfter != 100 || *topupResp.Account.Available != 110 {
		t.Fatalf("unexpected topupResp: %+v", topupResp)
	}

	// 2. Duplicate name returns 409 Conflict.
	reqDup := httptest.NewRequest(http.MethodPost, "/v8/management/billing/topup", strings.NewReader(`{"name":"dup","amount":10}`))
	reqDup.Header.Set("Content-Type", "application/json")
	recDup := httptest.NewRecorder()
	router.ServeHTTP(recDup, reqDup)
	if recDup.Code != http.StatusConflict {
		t.Fatalf("dup name status = %d, want 409", recDup.Code)
	}

	// 3. Unknown name returns 404.
	req404 := httptest.NewRequest(http.MethodPost, "/v8/management/billing/topup", strings.NewReader(`{"name":"nobody","amount":10}`))
	req404.Header.Set("Content-Type", "application/json")
	rec404 := httptest.NewRecorder()
	router.ServeHTTP(rec404, req404)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("unknown name status = %d, want 404", rec404.Code)
	}

	// 4. GET /billing/accounts?billing_mode=prepaid
	recAcc := httptest.NewRecorder()
	router.ServeHTTP(recAcc, httptest.NewRequest(http.MethodGet, "/v8/management/billing/accounts?billing_mode=prepaid", nil))
	if recAcc.Code != http.StatusOK {
		t.Fatalf("accounts status = %d, body = %s", recAcc.Code, recAcc.Body.String())
	}
	var accResp struct {
		Accounts []billing.AccountSnapshot `json:"accounts"`
	}
	if err := json.Unmarshal(recAcc.Body.Bytes(), &accResp); err != nil {
		t.Fatalf("decode accounts: %v", err)
	}
	if len(accResp.Accounts) != 1 || accResp.Accounts[0].Name != "bob" || accResp.Accounts[0].WalletBalance != 100 {
		t.Fatalf("accounts = %+v", accResp.Accounts)
	}

	// 5. GET /billing/ledger?name=bob
	recLed := httptest.NewRecorder()
	router.ServeHTTP(recLed, httptest.NewRequest(http.MethodGet, "/v8/management/billing/ledger?name=bob", nil))
	if recLed.Code != http.StatusOK {
		t.Fatalf("ledger status = %d, body = %s", recLed.Code, recLed.Body.String())
	}
	var ledResp struct {
		Entries []billing.LedgerEntry `json:"entries"`
	}
	if err := json.Unmarshal(recLed.Body.Bytes(), &ledResp); err != nil {
		t.Fatalf("decode ledger: %v", err)
	}
	if len(ledResp.Entries) != 1 || ledResp.Entries[0].IdempotencyKey != "tx-1" {
		t.Fatalf("ledger = %+v", ledResp.Entries)
	}

	// 6. GET /billing/monthly?name=bob
	recMon := httptest.NewRecorder()
	router.ServeHTTP(recMon, httptest.NewRequest(http.MethodGet, "/v8/management/billing/monthly?name=bob", nil))
	if recMon.Code != http.StatusOK {
		t.Fatalf("monthly status = %d, body = %s", recMon.Code, recMon.Body.String())
	}
}

func TestManagementBillingValidationAndRetiredKeyHash(t *testing.T) {
	billing.ResetForTesting()
	t.Cleanup(billing.ResetForTesting)

	h, _ := writeAPIKeysTestConfig(t, `config-version: 8
server: {port: 8317}
access:
  api-keys:
    - key: alice-key
      name: alice
      billing-mode: postpaid
      monthly-credit-limit: 500
`)
	router := billingTestRouter(h)

	// Invalid YYYY-MM rejected with 400.
	for _, url := range []string{
		"/v8/management/billing/accounts?month=2026-13",
		"/v8/management/billing/monthly?from=bad",
		"/v8/management/billing/monthly?to=202601",
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, url, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("GET %s status = %d, want 400 body=%s", url, rec.Code, rec.Body.String())
		}
	}

	// Retired key_hash not in current config can still query monthly & ledger directly.
	retiredHash := billing.HashAPIKey("retired-key")
	billing.AddSpendForTesting(retiredHash, "2026-01", 42.0)

	recMon := httptest.NewRecorder()
	router.ServeHTTP(recMon, httptest.NewRequest(http.MethodGet, "/v8/management/billing/monthly?key_hash="+retiredHash, nil))
	if recMon.Code != http.StatusOK {
		t.Fatalf("retired monthly status = %d, want 200 body=%s", recMon.Code, recMon.Body.String())
	}
	recLed := httptest.NewRecorder()
	router.ServeHTTP(recLed, httptest.NewRequest(http.MethodGet, "/v8/management/billing/ledger?key_hash="+retiredHash, nil))
	if recLed.Code != http.StatusOK {
		t.Fatalf("retired ledger status = %d, want 200 body=%s", recLed.Code, recLed.Body.String())
	}

	// PUT /api-keys with invalid billing policy returns 400 and does NOT drop existing keys.
	keysRouter := apiKeysTestRouter(h)
	serveAPIKeysRequest(t, keysRouter, http.MethodPut, "/v0/management/api-keys",
		`[{"key":"alice-key","name":"alice","billing-mode":"postpaid"}]`, http.StatusBadRequest)
	if len(h.cfg.APIKeys) != 1 || h.cfg.APIKeys[0].Key != "alice-key" {
		t.Fatalf("existing key was dropped after invalid PUT: %+v", h.cfg.APIKeys)
	}
	serveAPIKeysRequest(t, keysRouter, http.MethodPut, "/v8/management/config/access/api-keys",
		`[{"key":"alice-key","name":"alice","billing-mode":"postpaid","monthly-credit-limit":-5}]`, http.StatusBadRequest)
	if len(h.cfg.APIKeys) != 1 || h.cfg.APIKeys[0].Key != "alice-key" {
		t.Fatalf("existing key was dropped after invalid v8 PUT: %+v", h.cfg.APIKeys)
	}
}
