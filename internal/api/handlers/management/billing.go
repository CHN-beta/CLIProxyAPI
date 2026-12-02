package management

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/billing"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	sdkaccess "github.com/router-for-me/CLIProxyAPI/v8/sdk/access"
)

type billingTopUpRequest struct {
	Name           string  `json:"name"`
	KeyHash        string  `json:"key_hash"`
	Key            string  `json:"key"`
	Amount         float64 `json:"amount"`
	Type           string  `json:"type"`
	Note           string  `json:"note"`
	Operator       string  `json:"operator"`
	IdempotencyKey string  `json:"idempotency_key"`
}

func (h *Handler) configuredBillingMetasLocked() map[string]billing.KeyMeta {
	metas := make(map[string]billing.KeyMeta)
	if h.cfg == nil {
		return metas
	}
	for _, entry := range h.cfg.APIKeys {
		key := strings.TrimSpace(entry.Key)
		if key == "" {
			continue
		}
		policy, err := entry.ResolveBillingPolicy()
		if err != nil {
			policy = sdkaccess.BillingPolicy{Mode: sdkaccess.BillingModeUnlimited}
		}
		metas[billing.HashAPIKey(key)] = billing.KeyMeta{
			Name:   strings.TrimSpace(entry.Name),
			Policy: policy,
		}
	}
	return metas
}

// resolveBillingTarget resolves a target API key by name, key_hash, or raw key.
// Returns (keyHash, meta, statusCode, errMsg).
func (h *Handler) resolveBillingTargetLocked(name, keyHash, rawKey string) (string, billing.KeyMeta, int, string) {
	name = strings.TrimSpace(name)
	keyHash = strings.ToLower(strings.TrimSpace(keyHash))
	rawKey = strings.TrimSpace(rawKey)

	selectors := 0
	if name != "" {
		selectors++
	}
	if keyHash != "" {
		selectors++
	}
	if rawKey != "" {
		selectors++
	}
	if selectors == 0 {
		return "", billing.KeyMeta{}, http.StatusBadRequest, "one of name, key_hash, or key is required"
	}
	if selectors > 1 {
		return "", billing.KeyMeta{}, http.StatusBadRequest, "specify only one of name, key_hash, or key"
	}

	var entries []config.APIKeyEntry
	if h.cfg != nil {
		entries = h.cfg.APIKeys
	}

	if rawKey != "" {
		keyHash = billing.HashAPIKey(rawKey)
	}

	if keyHash != "" {
		for _, entry := range entries {
			key := strings.TrimSpace(entry.Key)
			if key == "" {
				continue
			}
			kh := billing.HashAPIKey(key)
			if kh == keyHash {
				policy, err := entry.ResolveBillingPolicy()
				if err != nil {
					policy = sdkaccess.BillingPolicy{Mode: sdkaccess.BillingModeUnlimited}
				}
				return kh, billing.KeyMeta{Name: strings.TrimSpace(entry.Name), Policy: policy}, http.StatusOK, ""
			}
		}
		return "", billing.KeyMeta{}, http.StatusNotFound, "api key not found"
	}

	var matchedHash string
	var matchedMeta billing.KeyMeta
	matches := 0
	for _, entry := range entries {
		key := strings.TrimSpace(entry.Key)
		if key == "" {
			continue
		}
		if strings.TrimSpace(entry.Name) == name {
			matches++
			policy, err := entry.ResolveBillingPolicy()
			if err != nil {
				policy = sdkaccess.BillingPolicy{Mode: sdkaccess.BillingModeUnlimited}
			}
			matchedHash = billing.HashAPIKey(key)
			matchedMeta = billing.KeyMeta{Name: name, Policy: policy}
		}
	}
	if matches == 0 {
		return "", billing.KeyMeta{}, http.StatusNotFound, "api key name not found"
	}
	if matches > 1 {
		return "", billing.KeyMeta{}, http.StatusConflict, "multiple api keys share the same name; use key_hash instead"
	}
	return matchedHash, matchedMeta, http.StatusOK, ""
}

// PostBillingTopUp handles POST .../billing/topup.
func (h *Handler) PostBillingTopUp(c *gin.Context) {
	var body billingTopUpRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid json body"})
		return
	}

	h.mu.Lock()
	keyHash, meta, status, errMsg := h.resolveBillingTargetLocked(body.Name, body.KeyHash, body.Key)
	h.mu.Unlock()
	if status != http.StatusOK {
		c.JSON(status, gin.H{"error": errMsg})
		return
	}

	result, err := billing.Default().TopUp(c.Request.Context(), billing.TopUpRequest{
		KeyHash:        keyHash,
		KeyName:        meta.Name,
		Policy:         meta.Policy,
		Amount:         body.Amount,
		EntryType:      body.Type,
		Note:           body.Note,
		Operator:       body.Operator,
		IdempotencyKey: body.IdempotencyKey,
	})
	if err != nil {
		switch {
		case errors.Is(err, billing.ErrDatabaseUnavailable):
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
		case errors.Is(err, billing.ErrIdempotencyConflict):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		case errors.Is(err, billing.ErrInvalidTopUp):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		}
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"status":            "ok",
		"idempotent_replay": result.IdempotentReplay,
		"entry":             result.Entry,
		"account":           result.Account,
	})
}

// GetBillingAccounts handles GET .../billing/accounts.
func isValidYearMonth(s string) bool {
	if len(s) != len(billing.YearMonthLayout) {
		return false
	}
	_, err := time.Parse(billing.YearMonthLayout, s)
	return err == nil
}

// GetBillingAccounts handles GET .../billing/accounts.
func (h *Handler) GetBillingAccounts(c *gin.Context) {
	month := strings.TrimSpace(c.Query("month"))
	if month != "" && !isValidYearMonth(month) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid month: expected YYYY-MM"})
		return
	}
	name := strings.TrimSpace(c.Query("name"))
	keyHash := strings.ToLower(strings.TrimSpace(c.Query("key_hash")))
	mode := sdkaccess.BillingMode(strings.ToLower(strings.TrimSpace(c.Query("billing_mode"))))
	if mode != "" && mode != sdkaccess.BillingModeUnlimited && mode != sdkaccess.BillingModePostpaid && mode != sdkaccess.BillingModePrepaid {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid billing_mode"})
		return
	}

	h.mu.Lock()
	metas := h.configuredBillingMetasLocked()
	h.mu.Unlock()

	accounts, err := billing.Default().ListAccounts(c.Request.Context(), month, metas, billing.AccountListFilter{
		KeyHash:     keyHash,
		Name:        name,
		BillingMode: mode,
	})
	if err != nil {
		if errors.Is(err, billing.ErrDatabaseUnavailable) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"accounts": accounts})
}

// GetBillingMonthly handles GET .../billing/monthly.
func (h *Handler) GetBillingMonthly(c *gin.Context) {
	name := strings.TrimSpace(c.Query("name"))
	keyHash := strings.ToLower(strings.TrimSpace(c.Query("key_hash")))
	fromMonth := strings.TrimSpace(c.Query("from"))
	toMonth := strings.TrimSpace(c.Query("to"))
	if fromMonth != "" && !isValidYearMonth(fromMonth) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid from: expected YYYY-MM"})
		return
	}
	if toMonth != "" && !isValidYearMonth(toMonth) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid to: expected YYYY-MM"})
		return
	}

	if name != "" {
		if keyHash != "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "specify only one of name or key_hash"})
			return
		}
		h.mu.Lock()
		resolvedHash, _, status, errMsg := h.resolveBillingTargetLocked(name, "", "")
		h.mu.Unlock()
		if status != http.StatusOK {
			c.JSON(status, gin.H{"error": errMsg})
			return
		}
		keyHash = resolvedHash
	}

	items, err := billing.Default().ListMonthlyUsage(c.Request.Context(), keyHash, fromMonth, toMonth)
	if err != nil {
		if errors.Is(err, billing.ErrDatabaseUnavailable) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// GetBillingLedger handles GET .../billing/ledger.
func (h *Handler) GetBillingLedger(c *gin.Context) {
	name := strings.TrimSpace(c.Query("name"))
	keyHash := strings.ToLower(strings.TrimSpace(c.Query("key_hash")))
	limit := 50
	offset := 0
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid limit"})
			return
		}
		limit = v
	}
	if raw := strings.TrimSpace(c.Query("offset")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid offset"})
			return
		}
		offset = v
	}

	if name != "" {
		if keyHash != "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "specify only one of name or key_hash"})
			return
		}
		h.mu.Lock()
		resolvedHash, _, status, errMsg := h.resolveBillingTargetLocked(name, "", "")
		h.mu.Unlock()
		if status != http.StatusOK {
			c.JSON(status, gin.H{"error": errMsg})
			return
		}
		keyHash = resolvedHash
	}

	entries, err := billing.Default().ListLedger(c.Request.Context(), keyHash, limit, offset)
	if err != nil {
		if errors.Is(err, billing.ErrDatabaseUnavailable) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"entries": entries})
}
