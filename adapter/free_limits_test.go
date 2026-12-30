package adapter

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nextlevelbuilder/dewee-router/contract"
)

const limitPair = `"error_type":"rate_limit_exceeded","provider_code":"rate_limited"`
const limitEnvelope = `{"error":{"code":429,"message":"private text","metadata":{` + limitPair + `}}}`

func capacityError(body string, header http.Header, free bool) *contract.TypedError {
	resp := &http.Response{StatusCode: 429, Header: header, Body: io.NopCloser(strings.NewReader(body))}
	prep := &PreparedRequest{Operation: contract.OperationChat, Route: contract.RouteCandidate{FreeOnly: free}}
	return chatHTTPError(resp, prep)
}

func TestFreeLimitAttribution(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		advance      bool
	}{
		{"typed pair", limitPair, true},
		{"named provider", `"provider_name":"Example Provider"`, true},
		{"both with raw details", limitPair + `,"provider_name":"Example","raw":"private text"`, true},
		{"account", limitPair + `,"limit_source":"openrouter_new_account"`, false},
		{"guardrail", `"provider_name":"Example","limit_source":"openrouter_guardrail_rate_limit"`, false},
		{"scope", limitPair + `,"scope":"api_key"`, false},
		{"retry hint", limitPair + `,"retry_after":15`, false},
		{"nested limits", limitPair + `,"headers":{"X-RateLimit-Remaining":"0"}`, false},
		{"platform name", limitPair + `,"provider_name":" oPeNRoUTer "`, false},
		{"platform alias", limitPair + `,"provider_name":"OpenRouter.ai"`, false},
		{"placeholder", `"provider_name":"Unknown Provider"`, false},
		{"invalid name", limitPair + `,"provider_name":null`, false},
		{"blank name", limitPair + `,"provider_name":" "`, false},
		{"null code", `"provider_name":"Example","provider_code":null`, false},
		{"wrong code", `"provider_name":"Example","provider_code":"quota_exceeded"`, false},
		{"wrong error", `"provider_name":"Example","error_type":"server"`, false},
		{"code alone", `"provider_code":"rate_limited"`, false},
		{"type alone", `"error_type":"rate_limit_exceeded"`, false},
		{"raw text only", `"raw":"provider_code=rate_limited"`, false},
		{"unknown", limitPair + `,"extra":true`, false},
		{"duplicate", `"provider_name":"OpenRouter","provider_name":"Example"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"error":{"code":429,"message":"private text","metadata":{` + tc.fields + `}},"user_id":"private text"}`
			got := capacityError(body, nil, true)
			if got.Code != contract.ErrRateLimited || got.AllowsFallback() != tc.advance ||
				got.ProviderLimited != tc.advance || got.StopFallback == tc.advance {
				t.Fatal("unexpected 429 classification")
			}
			b, err := json.Marshal(got)
			if err != nil || strings.Contains(string(b)+got.Error(), "private text") {
				t.Fatal("unredacted upstream error")
			}
		})
	}
	if capacityError(limitEnvelope, nil, false).AllowsFallback() {
		t.Fatal("free preset must not affect other routes")
	}
}

func TestInvalidLimitEnvelopesStop(t *testing.T) {
	for _, body := range []string{
		"", "{}", limitEnvelope + "{}", limitEnvelope[:len(limitEnvelope)-1],
		limitEnvelope + strings.Repeat(" ", int(DefaultMaxErrorBodyBytes)),
		strings.Replace(limitEnvelope, "private text", "\xff", 1),
		strings.Replace(limitEnvelope, "429", "403", 1),
		strings.Replace(limitEnvelope, "429", `"429"`, 1),
		strings.Replace(limitEnvelope, `"private text"`, "null", 1),
		strings.Replace(limitEnvelope, `"error":`, `"error":{},"error":`, 1),
		strings.Replace(limitEnvelope, `"metadata":`, `"metadata":{},"metadata":`, 1),
		strings.Replace(limitEnvelope, `"metadata":`, `"limit_source":"account","metadata":`, 1),
		strings.Replace(limitEnvelope, `"error":`, `"choices":[{}],"error":`, 1),
	} {
		if capacityError(body, nil, true).AllowsFallback() {
			t.Fatal("invalid or ambiguous response advanced")
		}
	}
}

func TestFreeLimitHeaderVeto(t *testing.T) {
	for key, value := range map[string]string{
		"Retry-After": "", "Retry-After-Ms": "1", "X-Should-Retry": "true",
		"x-ratelimit-limit": "20", "X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "invalid",
		"X-RateLimit-Remaining-Requests": "1", "X-RateLimit-Reset-Tokens": "8s",
		"RateLimit-Policy": "private text", "X-Cooldown": "0", "X-Limit-Source": "unknown",
	} {
		t.Run(key, func(t *testing.T) {
			if got := capacityError(limitEnvelope, http.Header{key: {value}}, true); got.AllowsFallback() ||
				!got.StopFallback || got.ProviderLimited || got.DoNotRetry || got.RetryAfter != 0 {
				t.Fatal("unexpected limit header handling")
			}
		})
	}
	h := http.Header{"X-Should-Retry": {"false", "FALSE"}, "Retry-After": {"10", "25"}}
	if got := capacityError(limitEnvelope, h, true); !got.DoNotRetry || got.AllowsFallback() || got.RetryAfter != 25*time.Second {
		t.Fatal("explicit stop or cooldown lost")
	}
	h = http.Header{"Retry-After": {"18446744074"}}
	if got := capacityError(limitEnvelope, h, true); got.AllowsFallback() || got.RetryAfter != 0 {
		t.Fatal("oversized cooldown overflow")
	}
	for _, ms := range []int64{time.Now().Unix(), time.Now().Add(-time.Minute).UnixMilli(), time.Now().UnixMicro()} {
		h = http.Header{"X-RateLimit-Reset": {strconv.FormatInt(ms, 10)}}
		if got := capacityError(limitEnvelope, h, true); got.AllowsFallback() || got.RetryAfter != 0 {
			t.Fatal("invalid or elapsed account reset")
		}
	}
	reset := time.Now().Add(30 * time.Minute)
	h = http.Header{"X-RateLimit-Reset": {strconv.FormatInt(reset.UnixMilli(), 10)}, "Retry-After": {"20"}}
	if got := capacityError(limitEnvelope, h, true); got.AllowsFallback() || got.RetryAfter < 29*time.Minute || got.RetryAfter > 30*time.Minute {
		t.Fatal("lost free account reset")
	}
}
