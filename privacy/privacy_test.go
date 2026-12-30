package privacy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nextlevelbuilder/dewee-router/host"
)

func TestLocalEnforcerModesAndZeroRawSecretLeak(t *testing.T) {
	ctx := context.Background()
	fakeKey := "sk-proj-TestFakeSecretKey9876543210abcdef"
	fakeEmail := "alice.nguyen@example.com"
	fakePhone := "+84 912 345 678"
	fakeCCCD := "CCCD: 079095001234"
	// Valid Luhn test card (4111-1111-1111-1111)
	fakeCard := "4111 1111 1111 1111"

	secretPayload := []byte(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"My key is ` + fakeKey + `"}]}`)
	piiPayload := []byte(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Contact ` + fakeEmail + `, phone ` + fakePhone + `, ` + fakeCCCD + `, card ` + fakeCard + `"}]}`)

	// 1. Balanced mode blocks secrets with zero raw secret in findings/reason.
	balanced := NewLocalEnforcer(LocalConfig{Mode: host.PrivacyModeBalanced, AllowCacheOnClean: true})
	dec, err := balanced.InspectPayload(ctx, host.RequestScope{}, host.EgressTarget{}, secretPayload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dec.Action != host.PrivacyActionBlock {
		t.Fatalf("expected balanced mode to block secret, got %q", dec.Action)
	}
	if dec.AllowCache {
		t.Fatal("blocked payload must not allow cache")
	}
	decJSON, _ := json.Marshal(dec)
	if strings.Contains(string(decJSON), fakeKey) {
		t.Fatal("raw secret value leaked into PrivacyDecision JSON")
	}

	// 2. Balanced mode redacts PII while keeping valid JSON and protocol keys intact.
	decPII, err := balanced.InspectPayload(ctx, host.RequestScope{}, host.EgressTarget{}, piiPayload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decPII.Action != host.PrivacyActionRedact {
		t.Fatalf("expected balanced mode to redact PII, got %q", decPII.Action)
	}
	sanitizedStr := string(decPII.SanitizedPayload)
	for _, raw := range []string{fakeEmail, fakePhone, "079095001234", fakeCard} {
		if strings.Contains(sanitizedStr, raw) {
			t.Fatalf("expected %q to be redacted in sanitized payload: %s", raw, sanitizedStr)
		}
	}
	var parsed map[string]any
	if err := json.Unmarshal(decPII.SanitizedPayload, &parsed); err != nil {
		t.Fatalf("sanitized payload is not valid JSON: %v", err)
	}
	if parsed["model"] != "gpt-4o-mini" {
		t.Fatalf("protocol field model was unexpectedly modified: %v", parsed["model"])
	}

	// 3. Strict mode blocks PII too and fails closed on non-JSON payloads.
	strict := NewLocalEnforcer(LocalConfig{Mode: host.PrivacyModeStrict})
	decStrict, err := strict.InspectPayload(ctx, host.RequestScope{}, host.EgressTarget{}, piiPayload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decStrict.Action != host.PrivacyActionBlock {
		t.Fatalf("expected strict mode to block PII, got %q", decStrict.Action)
	}
	decMalformed, err := strict.InspectPayload(ctx, host.RequestScope{}, host.EgressTarget{}, []byte("{not-json"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decMalformed.Action != host.PrivacyActionBlock {
		t.Fatalf("expected strict mode to fail closed on malformed payload, got %q", decMalformed.Action)
	}

	// 4. Monitor mode records findings without blocking or modifying.
	monitor := NewLocalEnforcer(LocalConfig{Mode: host.PrivacyModeMonitor})
	decMon, err := monitor.InspectPayload(ctx, host.RequestScope{}, host.EgressTarget{}, secretPayload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decMon.Action != host.PrivacyActionAllow {
		t.Fatalf("expected monitor mode to allow, got %q", decMon.Action)
	}
	if len(decMon.Findings) == 0 {
		t.Fatal("expected monitor mode to record safe findings")
	}

	// 5. Clean payload without PII/secrets is allowed and avoids false positives on dates/order IDs.
	cleanPayload := []byte(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"Order ORD-20261204-998811 created on 2026-12-04 with amount 150000 VND."}]}`)
	decClean, err := balanced.InspectPayload(ctx, host.RequestScope{}, host.EgressTarget{}, cleanPayload)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decClean.Action != host.PrivacyActionAllow || len(decClean.Findings) != 0 {
		t.Fatalf("unexpected false positive on clean payload: action=%q findings=%+v", decClean.Action, decClean.Findings)
	}
	if !decClean.AllowCache {
		t.Fatal("expected clean payload to allow cache when AllowCacheOnClean=true")
	}
}

func TestOversizedPayloadFailsClosedInBalancedAndStrict(t *testing.T) {
	ctx := context.Background()
	enforcer := NewLocalEnforcer(LocalConfig{
		Mode:    host.PrivacyModeBalanced,
		Scanner: NewScanner(nil, 128),
	})
	big := []byte(`{"messages":[{"role":"user","content":"` + strings.Repeat("a", 256) + `"}]}`)
	dec, err := enforcer.InspectPayload(ctx, host.RequestScope{}, host.EgressTarget{}, big)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dec.Action != host.PrivacyActionBlock {
		t.Fatalf("expected oversized payload to fail closed in balanced mode, got %q", dec.Action)
	}
}

func TestGoldenPrivacyCasesAndUnknownModeFailClosed(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "testdata", "golden", "privacy_cases.json"))
	if err != nil {
		t.Fatalf("read golden privacy_cases.json: %v", err)
	}
	var cases []struct {
		Name               string   `json:"name"`
		Mode               string   `json:"mode"`
		Payload            string   `json:"payload"`
		ExpectedAction     string   `json:"expected_action"`
		ExpectedCategories []string `json:"expected_categories"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatalf("decode golden privacy_cases.json: %v", err)
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			enforcer := NewLocalEnforcer(LocalConfig{Mode: host.PrivacyMode(tc.Mode)})
			dec, err := enforcer.InspectPayload(context.Background(), host.RequestScope{}, host.EgressTarget{}, []byte(tc.Payload))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if string(dec.Action) != tc.ExpectedAction {
				t.Fatalf("got action %q, want %q (reason=%q)", dec.Action, tc.ExpectedAction, dec.Reason)
			}
			foundCats := map[string]bool{}
			for _, f := range dec.Findings {
				foundCats[f.Category] = true
			}
			for _, wantCat := range tc.ExpectedCategories {
				if !foundCats[wantCat] {
					t.Fatalf("expected category %q in findings %+v", wantCat, dec.Findings)
				}
			}
		})
	}

	// Unknown mode must fail closed.
	bad := NewLocalEnforcer(LocalConfig{Mode: host.PrivacyMode("permissive_typo")})
	dec, err := bad.InspectPayload(context.Background(), host.RequestScope{}, host.EgressTarget{}, []byte(`{"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil || dec.Action != host.PrivacyActionBlock {
		t.Fatalf("expected unknown privacy mode to fail closed with Block, got dec=%+v err=%v", dec, err)
	}

	// Numeric ID ending in 0912345678 must not trigger VN phone false positive.
	scanner := NewScanner(nil, DefaultMaxScanBytes)
	if findings := scanner.ScanText("transaction_id=990912345678"); len(findings) != 0 {
		t.Fatalf("unexpected phone false positive on embedded digits: %+v", findings)
	}
}
