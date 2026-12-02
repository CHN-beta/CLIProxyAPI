package management

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/billing"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	sdkaccess "github.com/router-for-me/CLIProxyAPI/v8/sdk/access"
)

// queryIndex parses an optional ?index= query parameter.
func queryIndex(c *gin.Context) (*int, bool) {
	raw := strings.TrimSpace(c.Query("index"))
	if raw == "" {
		return nil, false
	}
	index, err := strconv.Atoi(raw)
	if err != nil {
		return nil, false
	}
	return &index, true
}

// APIKeyEntryView is the Management API representation of a client API key with
// its current billing state. The billing fields are read-only.
type APIKeyEntryView struct {
	Key                string                `json:"key"`
	Name               string                `json:"name,omitempty"`
	BillingMode        sdkaccess.BillingMode `json:"billing-mode,omitempty"`
	MonthlyCreditLimit *float64              `json:"monthly-credit-limit,omitempty"`
	OverdraftLimit     *float64              `json:"overdraft-limit,omitempty"`
	Models             []string              `json:"models,omitempty"`
	ExcludedModels     []string              `json:"excluded-models,omitempty"`
	Used               float64               `json:"used"`
	WalletBalance      float64               `json:"wallet-balance"`
	PrepaidBalance     float64               `json:"prepaid-balance"`
	MonthlyCreditUsed  float64               `json:"monthly-credit-used"`
	Available          *float64              `json:"available,omitempty"`
	CurrentMonth       string                `json:"current-month"`
	KeyHash            string                `json:"key-hash"`
}

// apiKeyViews enriches configured entries with current-month billing state.
func (h *Handler) apiKeyViews(entries []config.APIKeyEntry) []APIKeyEntryView {
	now := time.Now()
	month := billing.MonthKey(now)
	views := make([]APIKeyEntryView, 0, len(entries))
	for _, entry := range entries {
		key := strings.TrimSpace(entry.Key)
		if key == "" {
			continue
		}
		keyHash := billing.HashAPIKey(key)
		policy, err := entry.ResolveBillingPolicy()
		if err != nil {
			policy = sdkaccess.BillingPolicy{Mode: sdkaccess.BillingModeUnlimited}
		}
		snap := billing.Snapshot(keyHash, policy, now)
		creditUsed := 0.0
		if snap.Monthly.CreditUsed != nil {
			creditUsed = *snap.Monthly.CreditUsed
		}
		views = append(views, APIKeyEntryView{
			Key:                key,
			Name:               strings.TrimSpace(entry.Name),
			BillingMode:        policy.Mode,
			MonthlyCreditLimit: entry.MonthlyCreditLimit,
			OverdraftLimit:     entry.OverdraftLimit,
			Models:             append([]string(nil), entry.Models...),
			ExcludedModels:     append([]string(nil), entry.ExcludedModels...),
			Used:               snap.Monthly.TotalUsed,
			WalletBalance:      snap.WalletBalance,
			PrepaidBalance:     snap.PrepaidBalance,
			MonthlyCreditUsed:  creditUsed,
			Available:          snap.Available,
			CurrentMonth:       month,
			KeyHash:            keyHash,
		})
	}
	return views
}

func parseAPIKeyEntryList(data []byte) ([]config.APIKeyEntry, error) {
	var entries []config.APIKeyEntry
	if err := json.Unmarshal(data, &entries); err == nil && entries != nil {
		return entries, nil
	}
	var wrapper struct {
		Items   []config.APIKeyEntry `json:"items"`
		APIKeys []config.APIKeyEntry `json:"api-keys"`
	}
	if err := json.Unmarshal(data, &wrapper); err != nil {
		return nil, err
	}
	if wrapper.APIKeys != nil {
		return wrapper.APIKeys, nil
	}
	if wrapper.Items != nil {
		return wrapper.Items, nil
	}
	return nil, fmt.Errorf("invalid body")
}

type apiKeyPatchBody struct {
	Old   *config.APIKeyEntry `json:"old"`
	New   *config.APIKeyEntry `json:"new"`
	Index *int                `json:"index"`
	Value *config.APIKeyEntry `json:"value"`
}

func parseAPIKeyPatch(data []byte) (apiKeyPatchBody, error) {
	var body apiKeyPatchBody
	if err := json.Unmarshal(data, &body); err != nil {
		return body, err
	}
	return body, nil
}

// applyAPIKeyEntryPatch mutates entries according to the shared PATCH contract.
func applyAPIKeyEntryPatch(entries []config.APIKeyEntry, body apiKeyPatchBody) ([]config.APIKeyEntry, error) {
	if body.Index != nil && body.Value != nil {
		index := *body.Index
		if index < 0 || index >= len(entries) {
			return nil, fmt.Errorf("invalid index")
		}
		incoming := *body.Value
		// A PATCH that omits a model-policy field must not silently drop the
		// existing restriction. An explicit empty array ([] -> non-nil empty
		// slice) still clears that field.
		if incoming.Models == nil {
			incoming.Models = entries[index].Models
		}
		if incoming.ExcludedModels == nil {
			incoming.ExcludedModels = entries[index].ExcludedModels
		}
		if incoming.BillingMode == "" && incoming.MonthlyCreditLimit == nil && incoming.OverdraftLimit == nil {
			incoming.BillingMode = entries[index].BillingMode
			incoming.MonthlyCreditLimit = entries[index].MonthlyCreditLimit
			incoming.OverdraftLimit = entries[index].OverdraftLimit
		}
		value, err := normalizeAPIKeyEntry(incoming)
		if err != nil {
			return nil, err
		}
		entries[index] = value
		return entries, nil
	}
	if body.Old != nil && body.New != nil {
		incoming := *body.New
		oldKey := strings.TrimSpace(body.Old.Key)
		for i := range entries {
			if strings.TrimSpace(entries[i].Key) == oldKey {
				if incoming.Models == nil {
					incoming.Models = entries[i].Models
				}
				if incoming.BillingMode == "" && incoming.MonthlyCreditLimit == nil && incoming.OverdraftLimit == nil {
					incoming.BillingMode = entries[i].BillingMode
					incoming.MonthlyCreditLimit = entries[i].MonthlyCreditLimit
					incoming.OverdraftLimit = entries[i].OverdraftLimit
				}
				if incoming.ExcludedModels == nil {
					incoming.ExcludedModels = entries[i].ExcludedModels
				}
				value, err := normalizeAPIKeyEntry(incoming)
				if err != nil {
					return nil, err
				}
				entries[i] = value
				return entries, nil
			}
		}
		value, err := normalizeAPIKeyEntry(incoming)
		if err != nil {
			return nil, err
		}
		return append(entries, value), nil
	}
	return nil, fmt.Errorf("missing fields")
}

func normalizeAPIKeyEntry(entry config.APIKeyEntry) (config.APIKeyEntry, error) {
	key := strings.TrimSpace(entry.Key)
	if key == "" {
		return config.APIKeyEntry{}, fmt.Errorf("key is required")
	}
	policy, err := entry.ResolveBillingPolicy()
	if err != nil {
		return config.APIKeyEntry{}, err
	}
	normalized := config.APIKeyEntry{
		Key:            key,
		Name:           strings.TrimSpace(entry.Name),
		Models:         config.NormalizeExcludedModels(entry.Models),
		ExcludedModels: config.NormalizeExcludedModels(entry.ExcludedModels),
	}
	if entry.BillingMode != "" {
		normalized.BillingMode = policy.Mode
	}
	if entry.MonthlyCreditLimit != nil {
		limit := *entry.MonthlyCreditLimit
		normalized.MonthlyCreditLimit = &limit
	}
	if entry.OverdraftLimit != nil {
		limit := *entry.OverdraftLimit
		normalized.OverdraftLimit = &limit
	}
	return normalized, nil
}

func normalizeAPIKeyEntries(entries []config.APIKeyEntry) ([]config.APIKeyEntry, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	normalized := make([]config.APIKeyEntry, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for i, entry := range entries {
		if strings.TrimSpace(entry.Key) == "" {
			continue
		}
		value, err := normalizeAPIKeyEntry(entry)
		if err != nil {
			return nil, fmt.Errorf("api-keys[%d]: %w", i, err)
		}
		if _, exists := seen[value.Key]; exists {
			continue
		}
		seen[value.Key] = struct{}{}
		normalized = append(normalized, value)
	}
	if len(normalized) == 0 {
		return nil, nil
	}
	return normalized, nil
}

// deleteAPIKeyEntries removes entries by index or by raw key value.
func deleteAPIKeyEntries(entries []config.APIKeyEntry, index *int, value string) ([]config.APIKeyEntry, bool) {
	if index != nil {
		if *index < 0 || *index >= len(entries) {
			return entries, false
		}
		return append(entries[:*index], entries[*index+1:]...), true
	}
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return entries, false
	}
	filtered := make([]config.APIKeyEntry, 0, len(entries))
	for _, entry := range entries {
		if strings.TrimSpace(entry.Key) != trimmed {
			filtered = append(filtered, entry)
		}
	}
	return filtered, true
}

// api-keys (v0)
func (h *Handler) GetAPIKeys(c *gin.Context) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c.JSON(200, gin.H{"api-keys": h.apiKeyViews(h.cfg.APIKeys)})
}

func (h *Handler) PutAPIKeys(c *gin.Context) {
	data, err := c.GetRawData()
	if err != nil {
		c.JSON(400, gin.H{"error": "failed to read body"})
		return
	}
	entries, err := parseAPIKeyEntryList(data)
	if err != nil {
		c.JSON(400, gin.H{"error": "invalid body"})
		return
	}
	normalized, err := normalizeAPIKeyEntries(entries)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cfg.APIKeys = normalized
	h.persistLocked(c)
}

func (h *Handler) PatchAPIKeys(c *gin.Context) {
	data, err := c.GetRawData()
	if err != nil {
		c.JSON(400, gin.H{"error": "failed to read body"})
		return
	}
	body, err := parseAPIKeyPatch(data)
	if err != nil {
		c.JSON(400, gin.H{"error": "invalid body"})
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	entries, err := applyAPIKeyEntryPatch(append([]config.APIKeyEntry(nil), h.cfg.APIKeys...), body)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	h.cfg.APIKeys = entries
	h.persistLocked(c)
}

func (h *Handler) DeleteAPIKeys(c *gin.Context) {
	h.mu.Lock()
	defer h.mu.Unlock()
	index, hasIndex := queryIndex(c)
	value := c.Query("value")
	if !hasIndex && strings.TrimSpace(value) == "" {
		c.JSON(400, gin.H{"error": "missing index or value"})
		return
	}
	entries, ok := deleteAPIKeyEntries(h.cfg.APIKeys, index, value)
	if !ok {
		c.JSON(400, gin.H{"error": "missing index or value"})
		return
	}
	h.cfg.APIKeys = entries
	h.persistLocked(c)
}
