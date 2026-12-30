package privacy

import (
	"context"

	"github.com/nextlevelbuilder/dewee-router/host"
)

// LocalConfig configures the built-in local PrivacyEnforcer.
type LocalConfig struct {
	Mode          host.PrivacyMode
	PolicyVersion string
	Scanner       *Scanner
	// BlockCategories specifies categories that trigger hard Block in Balanced mode
	// (defaults to CategorySecret). In Strict mode ANY finding blocks.
	BlockCategories map[string]bool
	// AllowCacheOnClean permits scope-safe caching when no sensitive findings exist.
	AllowCacheOnClean bool
}

// LocalEnforcer implements host.PrivacyEnforcer locally without any remote DLP
// service. Standalone Router uses this directly; Dewee Gateway may compose it
// beneath its policy, tokenization and restoration engine.
type LocalEnforcer struct {
	mode              host.PrivacyMode
	policyVersion     string
	scanner           *Scanner
	blockCategories   map[string]bool
	allowCacheOnClean bool
}

// NewLocalEnforcer builds a LocalEnforcer with safe defaults.
// An empty Mode defaults to PrivacyModeBalanced; unrecognized modes fail closed at InspectPayload.
func NewLocalEnforcer(cfg LocalConfig) *LocalEnforcer {
	mode := cfg.Mode
	if mode == "" {
		mode = host.PrivacyModeBalanced
	}
	scanner := cfg.Scanner
	if scanner == nil {
		scanner = NewScanner(nil, DefaultMaxScanBytes)
	}
	policyVer := cfg.PolicyVersion
	if policyVer == "" {
		policyVer = "local-v1"
	}
	blockCats := make(map[string]bool)
	if len(cfg.BlockCategories) == 0 {
		blockCats[CategorySecret] = true
	} else {
		for k, v := range cfg.BlockCategories {
			if v {
				blockCats[k] = true
			}
		}
	}
	return &LocalEnforcer{
		mode:              mode,
		policyVersion:     policyVer,
		scanner:           scanner,
		blockCategories:   blockCats,
		allowCacheOnClean: cfg.AllowCacheOnClean,
	}
}

// InspectPayload evaluates the final serialized outbound payload according to
// the configured mode (off / monitor / balanced / strict). Unknown modes fail closed.
func (e *LocalEnforcer) InspectPayload(_ context.Context, _ host.RequestScope, _ host.EgressTarget, serializedPayload []byte) (host.PrivacyDecision, error) {
	switch e.mode {
	case host.PrivacyModeOff:
		return host.PrivacyDecision{
			Mode:          e.mode,
			Action:        host.PrivacyActionAllow,
			PolicyVersion: e.policyVersion,
			AllowCache:    e.allowCacheOnClean,
		}, nil
	case host.PrivacyModeMonitor, host.PrivacyModeBalanced, host.PrivacyModeStrict:
		// valid enforcing/monitoring modes continue below
	default:
		return host.PrivacyDecision{
			Mode:          e.mode,
			Action:        host.PrivacyActionBlock,
			PolicyVersion: e.policyVersion,
			Reason:        "unknown privacy mode: failing closed",
			AllowCache:    false,
		}, nil
	}

	if len(serializedPayload) > e.scanner.MaxScanBytes() {
		if e.mode == host.PrivacyModeStrict || e.mode == host.PrivacyModeBalanced {
			return host.PrivacyDecision{
				Mode:          e.mode,
				Action:        host.PrivacyActionBlock,
				PolicyVersion: e.policyVersion,
				Reason:        "payload exceeds privacy inspection byte limit",
				AllowCache:    false,
			}, nil
		}
		return host.PrivacyDecision{
			Mode:          e.mode,
			Action:        host.PrivacyActionAllow,
			PolicyVersion: e.policyVersion,
			Reason:        "monitor: payload exceeded inspection limit (degraded coverage)",
			AllowCache:    false,
		}, nil
	}

	redact := e.mode == host.PrivacyModeBalanced
	scanRes := e.scanner.ScanAndRedactJSON(serializedPayload, redact)

	// In Strict mode, malformed or trailing-garbage non-JSON payloads fail closed.
	if e.mode == host.PrivacyModeStrict && !scanRes.ValidJSON && len(serializedPayload) > 0 {
		return host.PrivacyDecision{
			Mode:          e.mode,
			Action:        host.PrivacyActionBlock,
			PolicyVersion: e.policyVersion,
			Reason:        "strict mode rejects unparseable outbound payload",
			AllowCache:    false,
		}, nil
	}

	findings := make([]host.PrivacyFinding, 0, len(scanRes.Findings))
	hasBlockingCategory := false
	for _, s := range scanRes.Findings {
		findings = append(findings, host.PrivacyFinding{
			Category: s.Category,
			Severity: s.Severity,
			Detector: "router_local_re2",
			RuleID:   s.RuleID,
			Count:    s.Count,
		})
		if e.blockCategories[s.Category] {
			hasBlockingCategory = true
		}
	}

	if len(findings) == 0 {
		return host.PrivacyDecision{
			Mode:          e.mode,
			Action:        host.PrivacyActionAllow,
			PolicyVersion: e.policyVersion,
			AllowCache:    e.allowCacheOnClean,
		}, nil
	}

	switch e.mode {
	case host.PrivacyModeMonitor:
		return host.PrivacyDecision{
			Mode:          e.mode,
			Action:        host.PrivacyActionAllow,
			PolicyVersion: e.policyVersion,
			Reason:        "monitor mode recorded sensitive findings without blocking",
			Findings:      findings,
			AllowCache:    false,
		}, nil

	case host.PrivacyModeStrict:
		return host.PrivacyDecision{
			Mode:          e.mode,
			Action:        host.PrivacyActionBlock,
			PolicyVersion: e.policyVersion,
			Reason:        "strict mode blocked outbound payload containing sensitive data",
			Findings:      findings,
			AllowCache:    false,
		}, nil

	case host.PrivacyModeBalanced:
		if hasBlockingCategory {
			return host.PrivacyDecision{
				Mode:          e.mode,
				Action:        host.PrivacyActionBlock,
				PolicyVersion: e.policyVersion,
				Reason:        "balanced mode blocked outbound payload containing protected secret",
				Findings:      findings,
				AllowCache:    false,
			}, nil
		}
		if scanRes.UnredactableMatch {
			return host.PrivacyDecision{
				Mode:          e.mode,
				Action:        host.PrivacyActionBlock,
				PolicyVersion: e.policyVersion,
				Reason:        "balanced mode blocked sensitive match inside non-redactable JSON key or protocol field",
				Findings:      findings,
				AllowCache:    false,
			}, nil
		}
		if scanRes.EncodeFailed || len(scanRes.Sanitized) == 0 {
			return host.PrivacyDecision{
				Mode:          e.mode,
				Action:        host.PrivacyActionBlock,
				PolicyVersion: e.policyVersion,
				Reason:        "balanced mode failed to produce sanitized payload: failing closed",
				Findings:      findings,
				AllowCache:    false,
			}, nil
		}
		return host.PrivacyDecision{
			Mode:             e.mode,
			Action:           host.PrivacyActionRedact,
			PolicyVersion:    e.policyVersion,
			Reason:           "balanced mode redacted sensitive PII before egress",
			Findings:         findings,
			SanitizedPayload: scanRes.Sanitized,
			AllowCache:       false,
		}, nil

	default:
		return host.PrivacyDecision{
			Mode:          e.mode,
			Action:        host.PrivacyActionBlock,
			PolicyVersion: e.policyVersion,
			Reason:        "unknown privacy mode: failing closed",
			Findings:      findings,
			AllowCache:    false,
		}, nil
	}
}
