package helps

import (
	"context"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/cache"
	internalsignature "github.com/router-for-me/CLIProxyAPI/v8/internal/signature"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/signature/signaturetest"
)

func TestScrubForeignAntigravityThoughtSignaturesDuplicateParentKeys(t *testing.T) {
	cache.ClearAntigravityCredentialSignatures()
	t.Cleanup(cache.ClearAntigravityCredentialSignatures)

	foreignGeminiSig1 := signaturetest.GeminiTinkEnvelope(0x21)
	foreignGeminiSig2 := signaturetest.GeminiTinkEnvelope(0x22)
	for _, sig := range []string{foreignGeminiSig1, foreignGeminiSig2} {
		if !internalsignature.IsValidGeminiThoughtSignature(sig, internalsignature.GeminiThoughtSignatureValidationOptions{RequireKnownEnvelope: true}) {
			t.Fatalf("expected valid Gemini Tink envelope fixture, got %q", sig)
		}
	}
	foreignClaudeSig1 := signaturetest.AntigravityCAQSWithChannel(21)
	foreignClaudeSig2 := signaturetest.AntigravityCAQSWithChannel(22)
	sentinel := internalsignature.GeminiSkipThoughtSignatureValidator

	t.Run("gemini duplicate parts and duplicate functionCall keys", func(t *testing.T) {
		raw := []byte(`{
			"request": {
				"contents": [
					{"role": "user", "parts": [{"text": "run"}]},
					{
						"role": "model",
						"parts": [{"text": "decoy", "thoughtSignature": "` + foreignGeminiSig1 + `"}],
						"parts": [
							{
								"functionCall": {"id": "call-1", "name": "read", "args": {}},
								"functionCall": {"id": "call-1", "name": "read", "args": {"path": "/a"}, "thoughtSignature": "` + foreignGeminiSig2 + `"},
								"extra_content": {"google": {"thought_signature": "` + foreignGeminiSig1 + `"}},
								"extra_content": {"google": {"thought_signature": "` + foreignGeminiSig2 + `", "keep": "ok"}}
							}
						]
					},
					{"role": "user", "parts": [{"functionResponse": {"id": "call-1", "name": "read", "response": {"ok": true}}}]}
				]
			}
		}`)
		doc := ojson.NewDoc(raw)
		ScrubForeignAntigravityThoughtSignaturesForScopeDoc(context.Background(), doc, "scope-b", "gemini-4-carbon-high", true)
		out := doc.String()
		if strings.Contains(out, foreignGeminiSig1) || strings.Contains(out, foreignGeminiSig2) {
			t.Fatalf("scrubbed Gemini payload leaked foreign signature across duplicate parent keys: %s", out)
		}
		if got := doc.Get("request.contents.1.parts.0.thoughtSignature").String(); got != sentinel {
			t.Fatalf("first functionCall thoughtSignature = %q, want %q; body=%s", got, sentinel, out)
		}
		if got := doc.Get("request.contents.1.parts.0.functionCall.args.path").String(); got != "/a" {
			t.Fatalf("surviving functionCall args.path = %q, want /a; body=%s", got, out)
		}
		if got := doc.Get("request.contents.1.parts.0.extra_content.google.keep").String(); got != "ok" {
			t.Fatalf("extra_content.google.keep = %q, want ok; body=%s", got, out)
		}
	})

	t.Run("claude duplicate parts with foreign thought block drops turn cleanly", func(t *testing.T) {
		raw := []byte(`{
			"request": {
				"contents": [
					{"role": "user", "parts": [{"text": "hello"}]},
					{
						"role": "model",
						"parts": [{"text": "shadowed decoy", "thoughtSignature": "` + foreignClaudeSig1 + `"}],
						"parts": [
							{"text": "secret reasoning", "thought": true, "thoughtSignature": "` + foreignClaudeSig2 + `"}
						]
					},
					{"role": "user", "parts": [{"text": "next"}]}
				]
			}
		}`)
		doc := ojson.NewDoc(raw)
		ScrubForeignAntigravityThoughtSignaturesForScopeDoc(context.Background(), doc, "scope-b", "claude-sonnet-5-5-high", true)
		out := doc.String()
		if strings.Contains(out, foreignClaudeSig1) || strings.Contains(out, foreignClaudeSig2) {
			t.Fatalf("scrubbed Claude payload leaked foreign signature across duplicate parts: %s", out)
		}
		if strings.Contains(out, sentinel) {
			t.Fatalf("Claude scrubbing must never inject Gemini bypass sentinel: %s", out)
		}
		contents := doc.Get("request.contents").Array()
		if len(contents) != 1 {
			t.Fatalf("contents length = %d, want 1 after dropping emptied Claude model turn and merging adjacent user turns; body=%s", len(contents), out)
		}
		if got := contents[0].Get("role").String(); got != "user" {
			t.Fatalf("merged turn role = %q, want user; body=%s", got, out)
		}
		if got := contents[0].Get("parts.0.text").String(); got != "hello" {
			t.Fatalf("merged parts.0.text = %q, want hello; body=%s", got, out)
		}
		if got := contents[0].Get("parts.1.text").String(); got != "next" {
			t.Fatalf("merged parts.1.text = %q, want next; body=%s", got, out)
		}
	})

	t.Run("non-failover scrubs known foreign signature while preserving owned signature", func(t *testing.T) {
		sigA := signaturetest.GeminiTinkEnvelope(0x23)
		sigB := signaturetest.GeminiTinkEnvelope(0x24)
		for _, sig := range []string{sigA, sigB} {
			if !internalsignature.IsValidGeminiThoughtSignature(sig, internalsignature.GeminiThoughtSignatureValidationOptions{RequireKnownEnvelope: true}) {
				t.Fatalf("expected valid Gemini Tink envelope fixture, got %q", sig)
			}
		}
		cache.RecordAntigravityCredentialSignature("scope-a", sigA)
		cache.RecordAntigravityCredentialSignature("scope-b", sigB)

		raw := []byte(`{
			"request": {
				"contents": [
					{"role": "user", "parts": [{"text": "turn 1"}]},
					{"role": "model", "parts": [{"functionCall": {"id": "c1", "name": "read", "args": {}}, "thoughtSignature": "` + sigA + `"}]},
					{"role": "user", "parts": [{"functionResponse": {"id": "c1", "name": "read", "response": {"ok": true}}}]},
					{"role": "model", "parts": [{"functionCall": {"id": "c2", "name": "write", "args": {}}, "thoughtSignature": "` + sigB + `"}]},
					{"role": "user", "parts": [{"functionResponse": {"id": "c2", "name": "write", "response": {"ok": true}}}]}
				]
			}
		}`)
		doc := ojson.NewDoc(raw)
		// Deliberately forceFailover=false (simulating non-affinity Turn 3 on Account B).
		ScrubForeignAntigravityThoughtSignaturesForScopeDoc(context.Background(), doc, "scope-b", "gemini-4-carbon-high", false)
		out := doc.String()
		if strings.Contains(out, sigA) {
			t.Fatalf("non-failover request leaked Account A signature to Account B: %s", out)
		}
		if got := doc.Get("request.contents.1.parts.0.thoughtSignature").String(); got != sentinel {
			t.Fatalf("Turn 1 foreign functionCall signature = %q, want %q", got, sentinel)
		}
		if got := doc.Get("request.contents.3.parts.0.thoughtSignature").String(); got != sigB {
			t.Fatalf("Turn 2 Account B own signature was altered: got %q, want %q", got, sigB)
		}
	})

	t.Run("mixed payload with request object and top-level contents scrubs both containers for gemini", func(t *testing.T) {
		raw := []byte(`{
			"request": {
				"labels": {"env": "test"},
				"contents": [
					{"role": "user", "parts": [{"text": "nested"}]},
					{"role": "model", "parts": [{"functionCall": {"id": "cn1", "name": "read", "args": {}}, "thoughtSignature": "` + foreignGeminiSig1 + `"}]}
				]
			},
			"contents": [
				{"role": "user", "parts": [{"text": "top-level"}]},
				{"role": "model", "parts": [{"functionCall": {"id": "ct1", "name": "write", "args": {}}, "thoughtSignature": "` + foreignGeminiSig2 + `"}]}
			]
		}`)
		doc := ojson.NewDoc(raw)
		ScrubForeignAntigravityThoughtSignaturesForScopeDoc(context.Background(), doc, "scope-b", "gemini-4-carbon-high", true)
		out := doc.String()
		if strings.Contains(out, foreignGeminiSig1) || strings.Contains(out, foreignGeminiSig2) {
			t.Fatalf("mixed Gemini payload leaked foreign signature: %s", out)
		}
		if got := doc.Get("request.contents.1.parts.0.thoughtSignature").String(); got != sentinel {
			t.Fatalf("request.contents sentinel = %q, want %q; body=%s", got, sentinel, out)
		}
		if got := doc.Get("contents.1.parts.0.thoughtSignature").String(); got != sentinel {
			t.Fatalf("top-level contents sentinel = %q, want %q; body=%s", got, sentinel, out)
		}
	})

	t.Run("mixed payload with request labels only and top-level contents scrubs top-level for gemini and claude", func(t *testing.T) {
		geminiRaw := []byte(`{
			"request": {"labels": {}},
			"contents": [
				{"role": "user", "parts": [{"text": "go"}]},
				{"role": "model", "parts": [{"functionCall": {"id": "c1", "name": "read", "args": {}}, "thoughtSignature": "` + foreignGeminiSig1 + `"}]}
			]
		}`)
		gDoc := ojson.NewDoc(geminiRaw)
		ScrubForeignAntigravityThoughtSignaturesForScopeDoc(context.Background(), gDoc, "scope-b", "gemini-4-carbon-high", true)
		gOut := gDoc.String()
		if strings.Contains(gOut, foreignGeminiSig1) {
			t.Fatalf("mixed Gemini payload with request.labels leaked top-level signature: %s", gOut)
		}
		if got := gDoc.Get("contents.1.parts.0.thoughtSignature").String(); got != sentinel {
			t.Fatalf("mixed Gemini top-level contents thoughtSignature = %q, want %q; body=%s", got, sentinel, gOut)
		}

		claudeRaw := []byte(`{
			"request": {"labels": {}},
			"contents": [
				{"role": "user", "parts": [{"text": "go"}]},
				{"role": "model", "parts": [
					{"text": "hidden thought", "thought": true, "thoughtSignature": "` + foreignClaudeSig1 + `"},
					{"text": "visible answer", "thoughtSignature": "` + foreignClaudeSig2 + `"}
				]}
			]
		}`)
		cDoc := ojson.NewDoc(claudeRaw)
		ScrubForeignAntigravityThoughtSignaturesForScopeDoc(context.Background(), cDoc, "scope-b", "claude-sonnet-5-5-high", true)
		cOut := cDoc.String()
		if strings.Contains(cOut, foreignClaudeSig1) || strings.Contains(cOut, foreignClaudeSig2) {
			t.Fatalf("mixed Claude payload with request.labels leaked top-level signature: %s", cOut)
		}
		if strings.Contains(cOut, sentinel) {
			t.Fatalf("mixed Claude payload unexpectedly received Gemini sentinel: %s", cOut)
		}
		if strings.Contains(cOut, "hidden thought") {
			t.Fatalf("mixed Claude payload retained foreign thinking block: %s", cOut)
		}
		if got := cDoc.Get("contents.1.parts.0.text").String(); got != "visible answer" {
			t.Fatalf("mixed Claude surviving part = %q, want visible answer; body=%s", got, cOut)
		}
	})
}

func TestScrubForeignAntigravityThoughtSignaturesMergesAdjacentUserTurnsForAnthropicAliases(t *testing.T) {
	cache.ClearAntigravityCredentialSignatures()
	t.Cleanup(cache.ClearAntigravityCredentialSignatures)

	foreignClaudeSig := signaturetest.AntigravityCAQSWithChannel(29)
	sentinel := internalsignature.GeminiSkipThoughtSignatureValidator

	for _, model := range []string{"claude-sonnet-5-5-high", "fable-1-high", "opus-4-6", "sonnet-4-6", "haiku-4-5"} {
		t.Run(model, func(t *testing.T) {
			raw := []byte(`{
				"request": {
					"contents": [
						{"role": "user", "parts": [{"text": "turn 1"}]},
						{"role": "model", "parts": [{"text": "foreign thought 1", "thought": true, "thoughtSignature": "` + foreignClaudeSig + `"}]},
						{"role": "user", "parts": [{"functionResponse": {"id": "call-1", "name": "read", "response": {"ok": true}}}]},
						{"role": "model", "parts": [{"text": "foreign thought 2", "thought": true, "thoughtSignature": "` + foreignClaudeSig + `"}]},
						{"role": "user", "parts": [{"text": "turn 3"}]},
						{"role": "model", "parts": [{"text": "surviving answer"}]},
						{"role": "user", "parts": [{"text": "turn 4"}]}
					]
				}
			}`)
			doc := ojson.NewDoc(raw)
			ScrubForeignAntigravityThoughtSignaturesForScopeDoc(context.Background(), doc, "scope-b", model, true)
			out := doc.String()
			if strings.Contains(out, foreignClaudeSig) {
				t.Fatalf("model %q leaked foreign signature: %s", model, out)
			}
			if strings.Contains(out, sentinel) {
				t.Fatalf("model %q unexpectedly received Gemini bypass sentinel: %s", model, out)
			}

			contents := doc.Get("request.contents").Array()
			if len(contents) != 3 {
				t.Fatalf("model %q contents len = %d, want 3 ([merged user, model, user]); body=%s", model, len(contents), out)
			}
			if contents[0].Get("role").String() != "user" ||
				contents[1].Get("role").String() != "model" ||
				contents[2].Get("role").String() != "user" {
				t.Fatalf("model %q roles did not alternate: %s", model, out)
			}
			mergedParts := contents[0].Get("parts").Array()
			if len(mergedParts) != 3 {
				t.Fatalf("model %q merged user parts len = %d, want 3; body=%s", model, len(mergedParts), out)
			}
			if mergedParts[0].Get("text").String() != "turn 1" ||
				mergedParts[1].Get("functionResponse.id").String() != "call-1" ||
				mergedParts[2].Get("text").String() != "turn 3" {
				t.Fatalf("model %q merged user parts order mismatch: %s", model, out)
			}
			if contents[1].Get("parts.0.text").String() != "surviving answer" ||
				contents[2].Get("parts.0.text").String() != "turn 4" {
				t.Fatalf("model %q trailing turns mutated unexpectedly: %s", model, out)
			}
		})
	}

	t.Run("multiple_runs_and_duplicate_or_missing_parts_preserve_order", func(t *testing.T) {
		raw := []byte(`{
			"request": {
				"contents": [
					{"role": "user", "parts": [{"text": "stale"}], "parts": [{"text": "run1-a"}]},
					{"role": "model", "parts": [{"text": "drop 1", "thought": true, "thoughtSignature": "` + foreignClaudeSig + `"}]},
					{"role": "user", "parts": [{"text": "run1-b"}]},
					{"role": "model", "parts": [{"text": "keep middle"}]},
					{"role": "user"},
					{"role": "model", "parts": [{"text": "drop 2", "thought": true, "thoughtSignature": "` + foreignClaudeSig + `"}]},
					{"role": "user", "parts": [{"text": "run2-a"}]},
					{"role": "model", "parts": [{"text": "drop 3", "thought": true, "thoughtSignature": "` + foreignClaudeSig + `"}]},
					{"role": "user", "parts": [{"text": "run2-b"}]}
				]
			}
		}`)
		doc := ojson.NewDoc(raw)
		ScrubForeignAntigravityThoughtSignaturesForScopeDoc(context.Background(), doc, "scope-b", "opus-4-6", true)
		out := doc.String()
		contents := doc.Get("request.contents").Array()
		if len(contents) != 3 {
			t.Fatalf("contents len = %d, want 3 ([run1, model, run2]); body=%s", len(contents), out)
		}
		run1Parts := contents[0].Get("parts").Array()
		if len(run1Parts) != 2 || run1Parts[0].Get("text").String() != "run1-a" || run1Parts[1].Get("text").String() != "run1-b" {
			t.Fatalf("run1 parts = %s, want [run1-a, run1-b]; body=%s", contents[0].Get("parts").Raw, out)
		}
		if contents[1].Get("role").String() != "model" || contents[1].Get("parts.0.text").String() != "keep middle" {
			t.Fatalf("middle model turn mutated unexpectedly: %s", out)
		}
		run2Parts := contents[2].Get("parts").Array()
		if len(run2Parts) != 2 || run2Parts[0].Get("text").String() != "run2-a" || run2Parts[1].Get("text").String() != "run2-b" {
			t.Fatalf("run2 parts = %s, want [run2-a, run2-b]; body=%s", contents[2].Get("parts").Raw, out)
		}
	})
}

func TestScrubForeignAntigravityThoughtSignaturesNonFailoverUnverifiedAndCamelCase(t *testing.T) {
	cache.ClearAntigravityCredentialSignatures()
	t.Cleanup(cache.ClearAntigravityCredentialSignatures)

	const scope = "scope-current"
	ownedGeminiSig := signaturetest.GeminiTinkEnvelope(0x31)
	unverifiedGeminiSig1 := signaturetest.GeminiTinkEnvelope(0x32)
	unverifiedGeminiSig2 := signaturetest.GeminiTinkEnvelope(0x33)
	unverifiedClaudeSig := signaturetest.AntigravityCAQSWithChannel(34)
	sentinel := internalsignature.GeminiSkipThoughtSignatureValidator

	cache.RecordAntigravityCredentialSignatureContext(context.Background(), scope, ownedGeminiSig)

	t.Run("gemini non-failover scrubs unverified signatures while preserving owned signature", func(t *testing.T) {
		raw := []byte(`{
			"request": {
				"contents": [
					{"role": "user", "parts": [{"text": "hi"}]},
					{"role": "model", "parts": [
						{"text": "thinking", "thought": true, "thoughtSignature": "` + unverifiedGeminiSig1 + `"},
						{"functionCall": {"name": "search", "args": {}}, "thoughtSignature": "` + unverifiedGeminiSig1 + `"},
						{"functionCall": {"name": "fetch", "args": {}}, "thoughtSignature": "` + unverifiedGeminiSig2 + `"},
						{"text": "answer", "thoughtSignature": "` + unverifiedGeminiSig2 + `"}
					]},
					{"role": "user", "parts": [{"text": "next"}]},
					{"role": "model", "parts": [
						{"functionCall": {"name": "owned_tool", "args": {}}, "thoughtSignature": "` + ownedGeminiSig + `"}
					]}
				]
			}
		}`)
		doc := ojson.NewDoc(raw)
		ScrubForeignAntigravityThoughtSignaturesForScopeDoc(context.Background(), doc, scope, "gemini-3-flash", false)

		if !AntigravityRequestSignaturesOwned(context.Background(), doc, scope) {
			t.Fatalf("expected scrubbed doc to pass ownership check: %s", doc.String())
		}
		if got := doc.Get("request.contents.1.parts.0.thoughtSignature").String(); got != "" {
			t.Fatalf("thought part signature should be stripped, got %q", got)
		}
		if got := doc.Get("request.contents.1.parts.1.thoughtSignature").String(); got != sentinel {
			t.Fatalf("first functionCall signature = %q, want %q", got, sentinel)
		}
		if got := doc.Get("request.contents.1.parts.2.thoughtSignature").String(); got != "" {
			t.Fatalf("second functionCall signature should be stripped, got %q", got)
		}
		if got := doc.Get("request.contents.1.parts.3.thoughtSignature").String(); got != "" {
			t.Fatalf("text part signature should be stripped, got %q", got)
		}
		if got := doc.Get("request.contents.3.parts.0.thoughtSignature").String(); got != ownedGeminiSig {
			t.Fatalf("owned signature should be preserved, got %q", got)
		}
	})

	t.Run("claude non-failover drops unverified thought block and merges adjacent user turns without sentinel", func(t *testing.T) {
		raw := []byte(`{
			"request": {
				"contents": [
					{"role": "user", "parts": [{"text": "turn 1"}]},
					{"role": "model", "parts": [{"text": "unverified thought", "thought": true, "thoughtSignature": "` + unverifiedClaudeSig + `"}]},
					{"role": "user", "parts": [{"text": "turn 2"}]}
				]
			}
		}`)
		doc := ojson.NewDoc(raw)
		ScrubForeignAntigravityThoughtSignaturesForScopeDoc(context.Background(), doc, scope, "claude-sonnet-4-6", false)
		out := doc.String()

		if !AntigravityRequestSignaturesOwned(context.Background(), doc, scope) {
			t.Fatalf("expected scrubbed claude doc to pass ownership check: %s", out)
		}
		if strings.Contains(out, sentinel) {
			t.Fatalf("claude scrub must not inject gemini sentinel: %s", out)
		}
		contents := doc.Get("request.contents").Array()
		if len(contents) != 1 {
			t.Fatalf("contents len = %d, want 1 merged user turn; body=%s", len(contents), out)
		}
		parts := contents[0].Get("parts").Array()
		if len(parts) != 2 || parts[0].Get("text").String() != "turn 1" || parts[1].Get("text").String() != "turn 2" {
			t.Fatalf("merged user parts = %s, want [turn 1, turn 2]", contents[0].Get("parts").Raw)
		}
	})

	t.Run("camelCase extraContent.google.thoughtSignature is scrubbed completely", func(t *testing.T) {
		raw := []byte(`{
			"request": {
				"contents": [
					{"role": "user", "parts": [{"text": "hi"}]},
					{"role": "model", "parts": [
						{"text": "hello", "extraContent": {"google": {"thoughtSignature": "` + unverifiedGeminiSig1 + `"}}}
					]}
				]
			}
		}`)
		doc := ojson.NewDoc(raw)
		ScrubForeignAntigravityThoughtSignaturesForScopeDoc(context.Background(), doc, scope, "gemini-3-flash", false)
		out := doc.String()

		if !AntigravityRequestSignaturesOwned(context.Background(), doc, scope) {
			t.Fatalf("expected doc with scrubbed extraContent to pass ownership check: %s", out)
		}
		if doc.Get("request.contents.1.parts.0.extraContent").Exists() {
			t.Fatalf("empty extraContent should be removed after scrubbing, body=%s", out)
		}
		if strings.Contains(out, unverifiedGeminiSig1) {
			t.Fatalf("unverified signature leaked in body: %s", out)
		}
	})

	t.Run("empty scope and context-bound empty scope align with AntigravityRequestSignaturesOwned", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			ctx  context.Context
		}{
			{name: "bare_context_empty_scope", ctx: context.Background()},
			{name: "bound_empty_scope_in_context", ctx: cache.WithSignatureCacheScope(context.Background(), "")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				raw := []byte(`{
					"request": {
						"contents": [
							{"role": "user", "parts": [{"text": "hi"}]},
							{"role": "model", "parts": [
								{"functionCall": {"name": "tool", "args": {}}, "thoughtSignature": "` + unverifiedGeminiSig1 + `"},
								{"text": "ans", "thoughtSignature": "` + unverifiedGeminiSig2 + `"}
							]}
						]
					}
				}`)
				doc := ojson.NewDoc(raw)
				ScrubForeignAntigravityThoughtSignaturesForScopeDoc(tc.ctx, doc, "", "gemini-3-flash", false)
				if !AntigravityRequestSignaturesOwned(tc.ctx, doc, "") {
					t.Fatalf("expected scrubbed doc with empty scope to pass ownership check: %s", doc.String())
				}
				if got := doc.Get("request.contents.1.parts.0.thoughtSignature").String(); got != sentinel {
					t.Fatalf("first functionCall signature = %q, want %q", got, sentinel)
				}
				if doc.Get("request.contents.1.parts.1.thoughtSignature").Exists() {
					t.Fatalf("text part signature should be stripped: %s", doc.String())
				}
			})
		}
	})

	t.Run("claude non-failover drops thought with mixed unverified and gemini sentinel and preserves owned", func(t *testing.T) {
		ownedClaudeSig := signaturetest.AntigravityCAQSWithChannel(35)
		cache.RecordAntigravityCredentialSignatureContext(context.Background(), scope, ownedClaudeSig)
		raw := []byte(`{
			"request": {
				"contents": [
					{"role": "user", "parts": [{"text": "turn 1"}]},
					{"role": "model", "parts": [
						{"text": "bad thought", "thought": true, "thoughtSignature": "` + unverifiedClaudeSig + `", "thought_signature": "` + sentinel + `"},
						{"text": "good thought", "thought": true, "thoughtSignature": "` + ownedClaudeSig + `"}
					]},
					{"role": "user", "parts": [{"text": "turn 2"}]}
				]
			}
		}`)
		doc := ojson.NewDoc(raw)
		ScrubForeignAntigravityThoughtSignaturesForScopeDoc(context.Background(), doc, scope, "claude-sonnet-4-6", false)
		out := doc.String()

		if !AntigravityRequestSignaturesOwned(context.Background(), doc, scope) {
			t.Fatalf("expected scrubbed claude doc to pass ownership check: %s", out)
		}
		if strings.Contains(out, sentinel) || strings.Contains(out, unverifiedClaudeSig) {
			t.Fatalf("claude scrub leaked sentinel or unverified sig: %s", out)
		}
		parts := doc.Get("request.contents.1.parts").Array()
		if len(parts) != 1 || parts[0].Get("text").String() != "good thought" || parts[0].Get("thoughtSignature").String() != ownedClaudeSig {
			t.Fatalf("expected only owned claude thought to survive, got %s", doc.Get("request.contents.1.parts").Raw)
		}
	})

	t.Run("systemInstruction and system_instruction duplicate keys and non-text parts are scrubbed", func(t *testing.T) {
		raw := []byte(`{
			"request": {
				"systemInstruction": {"parts": [{"text": "stale dup", "thoughtSignature": "` + unverifiedGeminiSig1 + `"}]},
				"systemInstruction": {"parts": [
					{"inlineData": {"mimeType": "text/plain", "data": "aGk="}, "thoughtSignature": "` + unverifiedGeminiSig1 + `"},
					{"text": "owned sys", "thoughtSignature": "` + ownedGeminiSig + `"}
				]},
				"system_instruction": {"parts": [{"text": "snake sys", "thoughtSignature": "` + unverifiedGeminiSig2 + `"}]},
				"contents": [{"role": "user", "parts": [{"text": "hello"}]}]
			}
		}`)
		doc := ojson.NewDoc(raw)
		ScrubForeignAntigravityThoughtSignaturesForScopeDoc(context.Background(), doc, scope, "gemini-3-flash", false)
		out := doc.String()

		if !AntigravityRequestSignaturesOwned(context.Background(), doc, scope) {
			t.Fatalf("expected scrubbed systemInstruction doc to pass ownership check: %s", out)
		}
		if strings.Contains(out, unverifiedGeminiSig1) || strings.Contains(out, unverifiedGeminiSig2) || strings.Contains(out, sentinel) {
			t.Fatalf("systemInstruction leaked unverified sig or injected sentinel: %s", out)
		}
		if doc.Get("request.systemInstruction.parts.0.thoughtSignature").Exists() {
			t.Fatalf("non-text systemInstruction part signature should be stripped: %s", out)
		}
		if got := doc.Get("request.systemInstruction.parts.1.thoughtSignature").String(); got != ownedGeminiSig {
			t.Fatalf("owned systemInstruction signature should be preserved, got %q", got)
		}
		if doc.Get("request.system_instruction.parts.0.thoughtSignature").Exists() {
			t.Fatalf("snake_case system_instruction signature should be stripped: %s", out)
		}
	})

	t.Run("extraContent preserves sibling google fields and deduplicates duplicate extraContent keys", func(t *testing.T) {
		raw := []byte(`{
			"request": {
				"contents": [
					{"role": "user", "parts": [{"text": "hi"}]},
					{"role": "model", "parts": [
						{
							"text": "hello",
							"extraContent": {"google": {"thoughtSignature": "` + unverifiedGeminiSig1 + `"}},
							"extraContent": {"google": {"thoughtSignature": "` + unverifiedGeminiSig2 + `", "keepMe": "yes"}}
						}
					]}
				]
			}
		}`)
		doc := ojson.NewDoc(raw)
		ScrubForeignAntigravityThoughtSignaturesForScopeDoc(context.Background(), doc, scope, "gemini-3-flash", false)
		out := doc.String()

		if !AntigravityRequestSignaturesOwned(context.Background(), doc, scope) {
			t.Fatalf("expected doc with deduplicated extraContent to pass ownership check: %s", out)
		}
		if strings.Contains(out, unverifiedGeminiSig1) || strings.Contains(out, unverifiedGeminiSig2) {
			t.Fatalf("unverified signature leaked in body: %s", out)
		}
		if got := doc.Get("request.contents.1.parts.0.extraContent.google.keepMe").String(); got != "yes" {
			t.Fatalf("expected sibling google field keepMe=yes to be preserved, body=%s", out)
		}
		if doc.Get("request.contents.1.parts.0.extraContent.google.thoughtSignature").Exists() {
			t.Fatalf("thoughtSignature inside extraContent.google should be deleted, body=%s", out)
		}
	})
}
