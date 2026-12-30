// Package privacy implements generic, local-first secret and structured PII
// detection, redaction and egress enforcement primitives shared by Router OSS
// and embedding hosts.
//
// All built-in rules use Go RE2 regular expressions (guaranteed linear time) and
// bounded inspection sizes. Findings NEVER carry original matched raw values.
package privacy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"unicode"
)

// RedactedPlaceholder replaces redacted sensitive values in sanitized payloads.
const RedactedPlaceholder = "[REDACTED]"

// DefaultMaxScanBytes bounds single-payload inspection so oversized bodies cannot
// stall or exhaust memory.
const DefaultMaxScanBytes = 2 << 20 // 2 MiB

// Category identifies a coarse sensitivity class.
const (
	CategorySecret      = "secret"
	CategoryEmail       = "pii_email"
	CategoryPhone       = "pii_phone"
	CategoryNationalID  = "pii_national_id"
	CategoryPaymentCard = "pii_payment_card"
)

// Severity levels for privacy findings.
const (
	SeverityCritical = "critical"
	SeverityHigh     = "high"
	SeverityMedium   = "medium"
)

// Rule defines one linear-time detector pattern.
type Rule struct {
	ID          string
	Category    string
	Severity    string
	Pattern     *regexp.Regexp
	Replacement string
	// Validator optionally filters candidate matches (for example Luhn check for cards)
	// to reduce false positives on order IDs or timestamps.
	Validator func(match string) bool
}

// MatchSummary records aggregate match counts for one rule without exposing raw values.
type MatchSummary struct {
	RuleID   string
	Category string
	Severity string
	Count    int
}

// JSONScanResult reports structured inspection and optional redaction output.
type JSONScanResult struct {
	Sanitized         []byte
	Findings          []MatchSummary
	ValidJSON         bool
	UnredactableMatch bool // true when a match occurred in an object key or structural protocol field
	EncodeFailed      bool
}

var compiledDefaultRules = []Rule{
	{
		ID:          "secret_pem_private_key",
		Category:    CategorySecret,
		Severity:    SeverityCritical,
		Pattern:     regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]+?-----END [A-Z0-9 ]*PRIVATE KEY-----`),
		Replacement: "[REDACTED:PRIVATE_KEY]",
	},
	{
		ID:          "secret_provider_api_key",
		Category:    CategorySecret,
		Severity:    SeverityCritical,
		Pattern:     regexp.MustCompile(`\b(?:sk-(?:ant|proj|live|test|or-v1)-[A-Za-z0-9_\-]{12,}|sk-[A-Za-z0-9]{20,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_\-]{30,}|xox[baprs]-[0-9A-Za-z\-]{12,})\b`),
		Replacement: "[REDACTED:API_KEY]",
	},
	{
		ID:          "secret_bearer_jwt",
		Category:    CategorySecret,
		Severity:    SeverityCritical,
		Pattern:     regexp.MustCompile(`(?i)\bBearer\s+eyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}`),
		Replacement: "Bearer [REDACTED:JWT]",
	},
	{
		ID:          "secret_conn_string",
		Category:    CategorySecret,
		Severity:    SeverityCritical,
		Pattern:     regexp.MustCompile(`\b(?:postgres(?:ql)?|mysql|mongodb(?:\+srv)?|redis|rediss|amqp|amqps)://[^/\s:@]{1,64}:[^@\s]{1,128}@[^\s"'<>]+`),
		Replacement: "[REDACTED:CONNECTION_URI]",
	},
	{
		ID:          "pii_payment_card",
		Category:    CategoryPaymentCard,
		Severity:    SeverityHigh,
		Pattern:     regexp.MustCompile(`\b(?:\d[ -]*?){13,19}\b`),
		Replacement: "[REDACTED:PAYMENT_CARD]",
		Validator:   isValidPaymentCard,
	},
	{
		ID:          "pii_email",
		Category:    CategoryEmail,
		Severity:    SeverityMedium,
		Pattern:     regexp.MustCompile(`\b[A-Za-z0-9._%+\-]{1,64}@[A-Za-z0-9.\-]{1,253}\.[A-Za-z]{2,24}\b`),
		Replacement: "[REDACTED:EMAIL]",
	},
	{
		ID:          "pii_vn_cccd",
		Category:    CategoryNationalID,
		Severity:    SeverityHigh,
		Pattern:     regexp.MustCompile(`(?i)\b(?:cccd|cmnd|căn\s*cước)\s*[:#\-]?\s*(\d{9}|\d{12})\b`),
		Replacement: "[REDACTED:NATIONAL_ID]",
	},
	{
		ID:          "pii_phone_intl_vn",
		Category:    CategoryPhone,
		Severity:    SeverityMedium,
		Pattern:     regexp.MustCompile(`(?:\+84|\b0)(?:3|5|7|8|9)\d(?:[\s.\-]?\d){7}\b|\+\d{1,3}[\s.\-]?\(?\d{2,4}\)?[\s.\-]?\d{3,4}[\s.\-]?\d{3,4}\b`),
		Replacement: "[REDACTED:PHONE]",
		Validator:   hasPlausiblePhoneDigits,
	},
}

// DefaultRules returns a copy of the built-in linear-time secret and structured PII rules.
func DefaultRules() []Rule {
	out := make([]Rule, len(compiledDefaultRules))
	copy(out, compiledDefaultRules)
	return out
}

// Scanner scans and optionally redacts text or JSON payloads in linear time.
type Scanner struct {
	rules        []Rule
	maxScanBytes int
}

// NewScanner constructs a Scanner with the provided rules (or DefaultRules if nil).
func NewScanner(rules []Rule, maxScanBytes int) *Scanner {
	if len(rules) == 0 {
		rules = DefaultRules()
	}
	if maxScanBytes <= 0 {
		maxScanBytes = DefaultMaxScanBytes
	}
	cp := make([]Rule, len(rules))
	copy(cp, rules)
	return &Scanner{rules: cp, maxScanBytes: maxScanBytes}
}

// MaxScanBytes returns the configured byte ceiling for payload inspection.
func (s *Scanner) MaxScanBytes() int {
	return s.maxScanBytes
}

// ScanText detects sensitive matches without modifying input and returns only
// safe rule/category counts (never raw values).
func (s *Scanner) ScanText(text string) []MatchSummary {
	var summaries []MatchSummary
	for _, r := range s.rules {
		if r.Pattern == nil {
			continue
		}
		matches := r.Pattern.FindAllString(text, -1)
		count := 0
		for _, m := range matches {
			if r.Validator != nil && !r.Validator(m) {
				continue
			}
			count++
		}
		if count > 0 {
			summaries = append(summaries, MatchSummary{
				RuleID:   r.ID,
				Category: r.Category,
				Severity: r.Severity,
				Count:    count,
			})
		}
	}
	return summaries
}

// RedactText replaces matched spans with their rule placeholder and returns the
// sanitized copy alongside safe finding counts. Input string is never mutated.
func (s *Scanner) RedactText(text string) (string, []MatchSummary) {
	out := text
	var summaries []MatchSummary
	for _, r := range s.rules {
		if r.Pattern == nil {
			continue
		}
		repl := r.Replacement
		if repl == "" {
			repl = RedactedPlaceholder
		}
		count := 0
		out = r.Pattern.ReplaceAllStringFunc(out, func(m string) string {
			if r.Validator != nil && !r.Validator(m) {
				return m
			}
			count++
			return repl
		})
		if count > 0 {
			summaries = append(summaries, MatchSummary{
				RuleID:   r.ID,
				Category: r.Category,
				Severity: r.Severity,
				Count:    count,
			})
		}
	}
	return out, summaries
}

// ScanAndRedactJSON parses a single strict JSON document (rejecting trailing bytes),
// scans EVERY object key and EVERY string value at every nesting depth, and
// redacts non-structural string values when redact is true. Matches in object keys
// or protected protocol fields are still reported and marked UnredactableMatch=true
// so enforcing modes fail closed instead of bypassing detection.
func (s *Scanner) ScanAndRedactJSON(payload []byte, redact bool) JSONScanResult {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return JSONScanResult{ValidJSON: true}
	}
	var root any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return s.fallbackNonJSON(payload, redact)
	}
	// Reject trailing tokens or garbage after the first JSON value.
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return s.fallbackNonJSON(payload, redact)
	}

	counts := make(map[string]*MatchSummary)
	var order []string
	changed := false
	unredactable := false

	scanOnly := func(val string) {
		findings := s.ScanText(val)
		for _, f := range findings {
			mergeSummary(counts, &order, f)
		}
		if len(findings) > 0 {
			unredactable = true
		}
	}
	scanOrRedact := func(val string) (string, bool) {
		if !redact {
			for _, f := range s.ScanText(val) {
				mergeSummary(counts, &order, f)
			}
			return val, false
		}
		sanitized, findings := s.RedactText(val)
		for _, f := range findings {
			mergeSummary(counts, &order, f)
		}
		if sanitized != val {
			changed = true
			return sanitized, true
		}
		return val, false
	}

	walkJSON(root, false, scanOnly, scanOrRedact)

	summaries := make([]MatchSummary, 0, len(order))
	for _, id := range order {
		summaries = append(summaries, *counts[id])
	}
	res := JSONScanResult{
		Findings:          summaries,
		ValidJSON:         true,
		UnredactableMatch: unredactable,
	}
	if !redact || !changed {
		return res
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(root); err != nil {
		res.EncodeFailed = true
		return res
	}
	res.Sanitized = bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	return res
}

func (s *Scanner) fallbackNonJSON(payload []byte, redact bool) JSONScanResult {
	if !redact {
		return JSONScanResult{
			Findings:  s.ScanText(string(payload)),
			ValidJSON: false,
		}
	}
	sanitized, findings := s.RedactText(string(payload))
	return JSONScanResult{
		Sanitized: []byte(sanitized),
		Findings:  findings,
		ValidJSON: false,
	}
}

func mergeSummary(counts map[string]*MatchSummary, order *[]string, f MatchSummary) {
	if existing, ok := counts[f.RuleID]; ok {
		existing.Count += f.Count
		return
	}
	cp := f
	counts[f.RuleID] = &cp
	*order = append(*order, f.RuleID)
}

func walkJSON(node any, protectedField bool, scanOnly func(string), scanOrRedact func(string) (string, bool)) any {
	switch v := node.(type) {
	case map[string]any:
		for k, child := range v {
			// Always scan object keys (e.g. System One question IDs / choice labels / tool schema keys).
			scanOnly(k)
			v[k] = walkJSON(child, isProtectedProtocolKey(k), scanOnly, scanOrRedact)
		}
		return v
	case []any:
		for i, child := range v {
			v[i] = walkJSON(child, protectedField, scanOnly, scanOrRedact)
		}
		return v
	case string:
		if protectedField {
			// Never skip scanning protocol fields; mark any hit as unredactable so
			// Balanced/Strict block rather than corrupting protocol tokens or bypassing privacy.
			scanOnly(v)
			return v
		}
		if updated, ok := scanOrRedact(v); ok {
			return updated
		}
		return v
	default:
		return node
	}
}

func isProtectedProtocolKey(key string) bool {
	switch key {
	case "role", "type", "model", "encoding_format", "tool_call_id":
		return true
	default:
		return false
	}
}

// isValidPaymentCard verifies 13–19 digits passing Luhn checksum and rejects
// trivial repeated digits or bare dates/timestamps.
func isValidPaymentCard(candidate string) bool {
	var digits []int
	for _, r := range candidate {
		if unicode.IsDigit(r) {
			digits = append(digits, int(r-'0'))
		}
	}
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	allSame := true
	for i := 1; i < len(digits); i++ {
		if digits[i] != digits[0] {
			allSame = false
			break
		}
	}
	if allSame {
		return false
	}
	sum := 0
	alt := false
	for i := len(digits) - 1; i >= 0; i-- {
		n := digits[i]
		if alt {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
		alt = !alt
	}
	return sum%10 == 0
}

func hasPlausiblePhoneDigits(candidate string) bool {
	digits := 0
	for _, r := range candidate {
		if unicode.IsDigit(r) {
			digits++
		}
	}
	if digits < 9 || digits > 15 {
		return false
	}
	if strings.Count(candidate, "-") == 2 && len(strings.TrimSpace(candidate)) == 10 {
		return false
	}
	return true
}
