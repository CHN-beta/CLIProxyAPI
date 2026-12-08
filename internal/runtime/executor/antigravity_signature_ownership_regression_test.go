package executor

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/cache"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	internalsignature "github.com/router-for-me/CLIProxyAPI/v8/internal/signature"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/signature/signaturetest"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func TestAntigravityFinalPayloadRejectsUnverifiedSignatureBeforeTransport(t *testing.T) {
	cache.ClearAntigravityCredentialSignatures()
	t.Cleanup(cache.ClearAntigravityCredentialSignatures)
	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"totalTokens":1}`))
	}))
	defer server.Close()
	const model = "gemini-3-flash"
	sig := signaturetest.AntigravityCAQSWithChannel(29)
	payload := []byte(`{"request":{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}}`)
	opts := cliproxyexecutor.Options{OriginalRequest: payload, SourceFormat: sdktranslator.FormatAntigravity}
	credential := testAntigravityAuth(server.URL)
	credential.ID = "account-a"
	credential.Metadata["project_id"] = "project-a"
	other := testAntigravityAuth(server.URL)
	other.ID = "account-b"
	other.Metadata["access_token"] = "different-token"
	cache.RecordAntigravityCredentialSignatureContext(t.Context(), antigravitySignatureOwnershipScope(other), sig)
	cfg := &config.Config{Payload: config.PayloadConfig{Override: []config.PayloadRule{{
		Models: []config.PayloadModelRule{{Name: "gemini-*"}},
		Params: map[string]any{"contents.0.parts.0.thoughtSignature": sig},
	}}}}
	exec := NewAntigravityExecutor(cfg)
	req := cliproxyexecutor.Request{Model: model, Payload: payload}
	if _, err := exec.CountTokens(t.Context(), credential, req, opts); err == nil {
		t.Fatal("configured payload reintroduced another account's signature")
	}
	if got := upstreamCalls.Load(); got != 0 {
		t.Fatalf("final ownership check was bypassed: %d upstream calls", got)
	}

	cache.ClearAntigravityCredentialSignatures()
	cache.RecordAntigravityCredentialSignatureContext(t.Context(), antigravitySignatureOwnershipScope(credential), sig)
	if _, err := exec.CountTokens(t.Context(), credential, req, opts); err != nil {
		t.Fatalf("the verified owner could not use its signature: %v", err)
	}
	if got := upstreamCalls.Load(); got != 1 {
		t.Fatalf("expected one verified upstream call, got %d", got)
	}
}

func TestAntigravityFinalOwnershipChecksSystemInstructionsWithoutScanningApplicationData(t *testing.T) {
	cache.ClearAntigravityCredentialSignatures()
	t.Cleanup(cache.ClearAntigravityCredentialSignatures)
	sig := signaturetest.AntigravityCAQSWithChannel(32)
	cache.RecordAntigravityCredentialSignatureContext(t.Context(), "issuing-account", sig)
	other := cache.WithSignatureCacheScope(t.Context(), "other-account")
	owner := cache.WithSignatureCacheScope(t.Context(), "issuing-account")
	for _, payload := range []string{
		`{"systemInstruction":{"parts":[{"text":"instruction","thoughtSignature":"` + sig + `"}]}}`,
		`{"request":{"system_instruction":{"parts":[{"function_call":{"name":"f","thought_signature":"` + sig + `"}}]}}}`,
		`{"request":{"systemInstruction":{"parts":[{"extraContent":{"google":{"thought_signature":"` + sig + `"}}}]},"systemInstruction":{"parts":[{"text":"duplicate key"}]}}}`,
	} {
		if err := validateAntigravityPostFinalizeRequest(other, nil, ojson.NewDocString(payload)); err == nil {
			t.Fatalf("current account did not own finalized instruction signature: %s", payload)
		}
		if err := validateAntigravityPostFinalizeRequest(owner, nil, ojson.NewDocString(payload)); err != nil {
			t.Fatalf("verified instruction signature was rejected: %v", err)
		}
	}
	data := `{"request":{"system_instruction":{"parts":[{"function_call":{"name":"f","args":{"thought_signature":"application data"}}},{"functionResponse":{"response":{"thoughtSignature":"application data"}}}]},"tools":[{"functionDeclarations":[{"parameters":{"properties":{"thoughtSignature":{"type":"string"}}}}]}]}}`
	if err := validateAntigravityPostFinalizeRequest(other, nil, ojson.NewDocString(data)); err != nil {
		t.Fatalf("tool data or schema was misclassified as signature metadata: %v", err)
	}
}

func TestAntigravityCountTokensRequiresIssuingAccountForUpstreamSignature(t *testing.T) {
	cache.ClearAntigravityCredentialSignatures()
	t.Cleanup(cache.ClearAntigravityCredentialSignatures)
	const model = "gemini-3-flash"
	sig := testGeminiSignaturePayload()
	countRequests := make(chan []byte, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == antigravityCountTokensPath {
			body, errRead := io.ReadAll(r.Body)
			if errRead != nil {
				t.Error(errRead)
				return
			}
			countRequests <- body
			_, _ = w.Write([]byte(`{"totalTokens":1}`))
			return
		}
		_, _ = w.Write([]byte(`{"response":{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"id":"call","name":"tool","args":{}},"thoughtSignature":"` + sig + `"}]},"finishReason":"STOP"}]}}`))
	}))
	defer server.Close()
	a := testAntigravityAuth(server.URL)
	a.ID = "count-owner"
	a.Metadata["project_id"] = "project"
	exec := NewAntigravityExecutor(&config.Config{})
	opts := cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatAntigravity}
	first := cliproxyexecutor.Request{Model: model, Payload: []byte(`{"request":{"contents":[{"role":"user","parts":[{"text":"first"}]}]}}`)}
	if _, err := exec.Execute(t.Context(), a, first, opts); err != nil {
		t.Fatal(err)
	}
	count := func(auth *cliproxyauth.Auth, signature string) error {
		req := cliproxyexecutor.Request{Model: model, Payload: []byte(`{"request":{"contents":[{"role":"user","parts":[{"text":"first"}]},{"role":"model","parts":[{"functionCall":{"id":"call","name":"tool","args":{}},"thoughtSignature":"` + signature + `"}]},{"role":"user","parts":[{"functionResponse":{"id":"call","name":"tool","response":{"ok":true}}}]}]}}`)}
		_, err := exec.CountTokens(t.Context(), auth, req, opts)
		return err
	}
	check := func(auth *cliproxyauth.Auth, given, want string, mayReject bool) {
		t.Helper()
		err := count(auth, given)
		select {
		case body := <-countRequests:
			got := ojson.GetBytes(body, "request.contents.1.parts.0.thoughtSignature").String()
			if err != nil || (want != "" && got != want) || (want == "" && got == given) {
				t.Fatalf("unexpected signature on CountTokens wire: %q (err=%v)", got, err)
			}
		default:
			if err == nil || !mayReject {
				t.Fatalf("no CountTokens request reached upstream: %v", err)
			}
		}
	}
	check(a, sig, sig, false)
	check(a, "signature", "", true)
	other := a.Clone()
	other.ID = "count-foreign"
	other.Metadata["access_token"] = "other-token"
	check(other, "skip_thought_signature_validator", "skip_thought_signature_validator", false)
	check(other, sig, "", true)
}

func TestAntigravityExecutor401RefreshReturnsRequestStop(t *testing.T) {
	original := statusErr{code: http.StatusForbidden, msg: "stop while refreshing", requestStop: true}
	got, ok := antigravity401RefreshErrorToReturn(original)
	if !ok || got == nil || got.Error() != original.Error() {
		t.Fatalf("refresh policy stop became the previous unauthorized response: (%v, %t)", got, ok)
	}
}

func TestAntigravityNonFailoverScrubsUnverifiedAndCamelCaseSignaturesEndToEnd(t *testing.T) {
	cache.ClearAntigravityCredentialSignatures()
	t.Cleanup(cache.ClearAntigravityCredentialSignatures)

	const model = "gemini-3-flash"
	ownedSig := signaturetest.GeminiTinkEnvelope(0x41)
	unverifiedSig := signaturetest.GeminiTinkEnvelope(0x42)
	camelSig := signaturetest.GeminiTinkEnvelope(0x43)
	sentinel := internalsignature.GeminiSkipThoughtSignatureValidator

	seenBodies := make(chan []byte, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, errRead := io.ReadAll(r.Body)
		if errRead != nil {
			t.Error(errRead)
			return
		}
		seenBodies <- body
		if r.URL.Path == antigravityCountTokensPath {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"totalTokens":42}`))
			return
		}
		if strings.Contains(r.URL.Path, "streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"ok\"}]},\"finishReason\":\"STOP\"}]}}\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}}`))
	}))
	defer server.Close()

	credential := testAntigravityAuth(server.URL)
	credential.ID = "account-unverified-e2e"
	credential.Metadata["project_id"] = "project-unverified-e2e"
	cache.RecordAntigravityCredentialSignatureContext(t.Context(), antigravitySignatureOwnershipScope(credential), ownedSig)

	payload := []byte(`{
		"contents": [
			{"role": "user", "parts": [{"text": "start"}]},
			{"role": "model", "parts": [
				{"text": "thinking", "thought": true, "thoughtSignature": "` + unverifiedSig + `"},
				{"functionCall": {"name": "lookup", "args": {}}, "thoughtSignature": "` + unverifiedSig + `"},
				{"text": "camel", "extraContent": {"google": {"thoughtSignature": "` + camelSig + `"}}}
			]},
			{"role": "user", "parts": [{"functionResponse": {"name": "lookup", "response": {"ok": true}}}]},
			{"role": "model", "parts": [
				{"functionCall": {"name": "owned_call", "args": {}}, "thoughtSignature": "` + ownedSig + `"}
			]},
			{"role": "user", "parts": [{"functionResponse": {"name": "owned_call", "response": {"ok": true}}}]}
		]
	}`)
	exec := NewAntigravityExecutor(&config.Config{})
	opts := cliproxyexecutor.Options{OriginalRequest: payload, SourceFormat: sdktranslator.FormatGemini}
	req := cliproxyexecutor.Request{Model: model, Payload: payload}

	verifyWire := func(t *testing.T, label string) {
		t.Helper()
		var body []byte
		select {
		case body = <-seenBodies:
		default:
			t.Fatalf("%s: expected upstream request to be sent", label)
		}
		raw := string(body)
		if strings.Contains(raw, unverifiedSig) || strings.Contains(raw, camelSig) {
			t.Fatalf("%s: unverified signature leaked to upstream: %s", label, raw)
		}
		if ojson.GetBytes(body, "request.contents.1.parts.0.thoughtSignature").Exists() {
			t.Fatalf("%s: thought part signature should be stripped: %s", label, raw)
		}
		if got := ojson.GetBytes(body, "request.contents.1.parts.1.thoughtSignature").String(); got != sentinel {
			t.Fatalf("%s: first functionCall signature = %q, want %q", label, got, sentinel)
		}
		if ojson.GetBytes(body, "request.contents.1.parts.2.extraContent").Exists() {
			t.Fatalf("%s: camelCase extraContent should be stripped: %s", label, raw)
		}
		if got := ojson.GetBytes(body, "request.contents.1.parts.2.text").String(); got != "camel" {
			t.Fatalf("%s: text part content should be preserved, got %q", label, got)
		}
		if got := ojson.GetBytes(body, "request.contents.3.parts.0.thoughtSignature").String(); got != ownedSig {
			t.Fatalf("%s: owned signature should be preserved, got %q", label, got)
		}
	}

	if _, err := exec.Execute(t.Context(), credential, req, opts); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	verifyWire(t, "Execute")

	streamRes, err := exec.ExecuteStream(t.Context(), credential, req, opts)
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}
	for chunk := range streamRes.Chunks {
		if chunk.Err != nil {
			t.Fatalf("ExecuteStream chunk error: %v", chunk.Err)
		}
	}
	verifyWire(t, "ExecuteStream")

	if _, err := exec.CountTokens(t.Context(), credential, req, opts); err != nil {
		t.Fatalf("CountTokens failed: %v", err)
	}
	verifyWire(t, "CountTokens")
}

func TestAntigravityClaudeNonFailoverDropsUnverifiedThoughtSignatureWithoutSentinel(t *testing.T) {
	cache.ClearAntigravityCredentialSignatures()
	t.Cleanup(cache.ClearAntigravityCredentialSignatures)

	const model = "claude-sonnet-4-6"
	unverifiedClaudeSig := signaturetest.AntigravityCAQSWithChannel(44)
	sentinel := internalsignature.GeminiSkipThoughtSignatureValidator

	seenBodies := make(chan []byte, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, errRead := io.ReadAll(r.Body)
		if errRead != nil {
			t.Error(errRead)
			return
		}
		seenBodies <- body
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}]}}`))
	}))
	defer server.Close()

	credential := testAntigravityAuth(server.URL)
	credential.ID = "account-claude-unverified"
	credential.Metadata["project_id"] = "project-claude-unverified"

	payload := []byte(`{
		"request": {
			"contents": [
				{"role": "user", "parts": [{"text": "turn 1"}]},
				{"role": "model", "parts": [{"text": "stale thought", "thought": true, "thoughtSignature": "` + unverifiedClaudeSig + `"}]},
				{"role": "user", "parts": [{"text": "turn 2"}]}
			]
		}
	}`)
	exec := NewAntigravityExecutor(&config.Config{})
	opts := cliproxyexecutor.Options{OriginalRequest: payload, SourceFormat: sdktranslator.FormatAntigravity}
	req := cliproxyexecutor.Request{Model: model, Payload: payload}

	if _, err := exec.Execute(t.Context(), credential, req, opts); err != nil {
		t.Fatalf("Claude Execute failed: %v", err)
	}
	var body []byte
	select {
	case body = <-seenBodies:
	default:
		t.Fatal("expected upstream request to be sent")
	}
	raw := string(body)
	if strings.Contains(raw, unverifiedClaudeSig) {
		t.Fatalf("unverified Claude signature leaked to upstream: %s", raw)
	}
	if strings.Contains(raw, sentinel) {
		t.Fatalf("Claude request must not inject Gemini sentinel: %s", raw)
	}
	contents := ojson.GetBytes(body, "request.contents").Array()
	if len(contents) != 1 {
		t.Fatalf("expected adjacent user turns to merge into 1 turn, got %d: %s", len(contents), raw)
	}
	parts := contents[0].Get("parts").Array()
	if len(parts) != 2 || parts[0].Get("text").String() != "turn 1" || parts[1].Get("text").String() != "turn 2" {
		t.Fatalf("unexpected merged user parts: %s", contents[0].Get("parts").Raw)
	}
}
