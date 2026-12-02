package api

import (
	"crypto/subtle"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	configaccess "github.com/router-for-me/CLIProxyAPI/v8/internal/access/config_access"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/billing"
	sdkaccess "github.com/router-for-me/CLIProxyAPI/v8/sdk/access"
)

// quotaKeyEntry is a config API key snapshot taken under the config lock so the
// response cannot race with a concurrent config reload or management edit.
type quotaKeyEntry struct {
	key    string
	name   string
	policy sdkaccess.BillingPolicy
}

// handleClientQuota serves the client API key's own monthly quota and usage.
// It is registered outside AuthMiddleware on purpose: a key whose quota is
// exhausted must still be able to read its usage instead of receiving 429.
func (s *Server) handleClientQuota(c *gin.Context) {
	candidates, provided := configaccess.RequestAPIKeyCandidates(c.Request)
	if !provided {
		abortQuotaAuth(c, "Missing API key")
		return
	}
	entry, ok := s.lookupQuotaAPIKey(candidates)
	if !ok {
		abortQuotaAuth(c, "Invalid API key")
		return
	}

	now := time.Now()
	keyHash := billing.HashAPIKey(entry.key)
	snap := billing.Snapshot(keyHash, entry.policy, now)
	if snap.Name == "" {
		snap.Name = entry.name
	}

	c.JSON(http.StatusOK, snap)
}

// lookupQuotaAPIKey resolves the first credential candidate that matches a
// configured API key, preserving the config access provider's source order.
func (s *Server) lookupQuotaAPIKey(candidates []configaccess.APIKeyCandidate) (quotaKeyEntry, bool) {
	if s == nil {
		return quotaKeyEntry{}, false
	}
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	if s.cfg == nil {
		return quotaKeyEntry{}, false
	}

	for _, candidate := range candidates {
		value := candidate.Value
		if value == "" {
			continue
		}
		for i := range s.cfg.APIKeys {
			configured := strings.TrimSpace(s.cfg.APIKeys[i].Key)
			if configured == "" {
				continue
			}
			if subtle.ConstantTimeCompare([]byte(configured), []byte(value)) != 1 {
				continue
			}
			policy, err := s.cfg.APIKeys[i].ResolveBillingPolicy()
			if err != nil {
				policy = sdkaccess.BillingPolicy{Mode: sdkaccess.BillingModeUnlimited}
			}
			entry := quotaKeyEntry{
				key:    configured,
				name:   strings.TrimSpace(s.cfg.APIKeys[i].Name),
				policy: policy,
			}
			return entry, true
		}
	}

	return quotaKeyEntry{}, false
}

// nextMonthReset returns the start of the month after now in now's local
// timezone, encoded as UTC RFC3339 so clients can render the reset instant
// without guessing the server's zone.
func nextMonthReset(now time.Time) string {
	return billing.NextMonthReset(now)
}

// abortQuotaAuth writes the standard OpenAI-compatible authentication error.
func abortQuotaAuth(c *gin.Context, message string) {
	c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": gin.H{
		"message": message,
		"type":    "authentication_error",
		"code":    "invalid_api_key",
	}})
}
