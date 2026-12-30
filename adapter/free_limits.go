package adapter

import (
	"bytes"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nextlevelbuilder/dewee-router/contract"
)

// freeRetrySignals returns a veto even for an empty, malformed or expired
// hint. An account or guardrail limit must never become a provider signal.
func freeRetrySignals(h http.Header, out *contract.TypedError) bool {
	stop := false
	for key, values := range h {
		// Include token/request suffixes and both common rate-limit spellings.
		name := strings.ReplaceAll(strings.ToLower(key), "-", "")
		switch {
		case name == "xshouldretry":
			for _, value := range values {
				for directive := range strings.SplitSeq(value, ",") {
					if strings.EqualFold(strings.TrimSpace(directive), "false") {
						out.DoNotRetry = true
					}
				}
			}
		case name == "retryafter":
			for _, value := range values {
				out.RetryAfter = max(out.RetryAfter, ParseRetryAfter(value))
			}
		case name == "xratelimitreset" && out.HTTPStatus == http.StatusTooManyRequests:
			// OpenRouter's free-account reset is a Unix epoch in milliseconds.
			for _, value := range values {
				value = strings.TrimSpace(value)
				if ms, err := strconv.ParseUint(value, 10, 63); err == nil && len(value) == 13 {
					out.RetryAfter = max(out.RetryAfter, time.Until(time.UnixMilli(int64(ms))))
				}
			}
		case strings.Contains(name, "ratelimit"), strings.Contains(name, "cooldown"),
			strings.Contains(name, "retryafter"), strings.Contains(name, "limitsource"),
			strings.Contains(name, "quota"), strings.Contains(name, "guardrail"):
		default:
			continue
		}
		stop = true
	}
	return stop
}

// Only accept the known refusal envelope. Duplicate keys, unexpected types,
// account fields (including limit_source or nested headers) and unrecognized
// metadata are ambiguous. Never infer capacity from message or raw text.
func providerCapacity(raw []byte) bool {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return false
	}
	envelope := limitFields(raw, "error", "user_id")
	err := limitFields(envelope["error"], "code", "message", "metadata")
	if code := err["code"]; code != nil && string(code) != "429" {
		return false
	}
	meta := limitFields(err["metadata"], "provider_name", "provider_code", "error_type", "raw")
	if meta == nil {
		return false
	}
	for _, field := range []json.RawMessage{envelope["user_id"], err["message"], meta["raw"]} {
		if field != nil && field[0] != '"' {
			return false
		}
	}
	if kind := meta["error_type"]; kind != nil && string(kind) != `"rate_limit_exceeded"` {
		return false
	}
	if code := meta["provider_code"]; code != nil && string(code) != `"rate_limited"` {
		return false
	}
	if value := meta["provider_name"]; value != nil {
		var name string
		if json.Unmarshal(value, &name) != nil {
			return false
		}
		name = strings.TrimSpace(name)
		normalized := providerSeparators.Replace(strings.ToLower(name))
		return providerLabel.MatchString(name) && !ambiguousProvider.MatchString(normalized)
	}
	return meta["error_type"] != nil && meta["provider_code"] != nil
}

var (
	providerLabel      = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9 ._-]{0,95}$`)
	providerSeparators = strings.NewReplacer(" ", "", "-", "", ".", "", "_", "")
	ambiguousProvider  = regexp.MustCompile(`openrouter|account|platform|unknown|quota|guardrail|^(null|none|na|undefined|unavailable|notavailable|provider|false|true)$`)
)

// The enclosing document is already valid and bounded. A map unmarshal
// alone would silently keep the last value of a conflicting duplicate key.
func limitFields(raw []byte, allowed ...string) map[string]json.RawMessage {
	d := json.NewDecoder(bytes.NewReader(raw))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage, len(allowed))
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] != nil || !slices.Contains(allowed, key) {
			return nil
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return nil
		}
		fields[key] = value
	}
	return fields
}
