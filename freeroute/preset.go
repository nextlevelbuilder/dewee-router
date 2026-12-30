// Package freeroute defines the host-approved dewee/free chat preset.
//
// It is independent of the host's credentials, transport, ACLs and ledger.
// Keep this policy identical for embedded and standalone callers.
package freeroute

import (
	"errors"
	"net/http"
	"slices"
)

const (
	// Alias is local to the host and must never be sent to OpenRouter.
	Alias   = "dewee/free"
	APIBase = "https://openrouter.ai/api/v1"
	KeyEnv  = "OPENROUTER_API_KEY"
	// FinalModel delegates only the last attempt to OpenRouter's free pool.
	FinalModel = "openrouter/free"
)

// Models returns an independent, ordered plan. A catalogue update cannot add
// a paid model, change priority or grant permission to call a new processor.
func Models() []string {
	return []string{
		"z-ai/glm-5.3:free",
		"nvidia/nemotron-3.5-lightning:free",
		"google/gemma-4-31b-it:free",
		FinalModel,
	}
}

// IsFreeModel accepts only concrete targets from this preset.
func IsFreeModel(model string) bool { return slices.Contains(Models(), model) }

// ValidatePlan allows hosts to narrow the approved set, never expand it,
// repeat a candidate, or move the free pool ahead of a curated model.
func ValidatePlan(models []string) error {
	remaining := Models()
	if len(models) == 0 {
		return errors.New("empty free model plan")
	}
	for _, model := range models {
		i := slices.Index(remaining, model)
		if i < 0 {
			return errors.New("unsupported or out-of-order free model")
		}
		remaining = remaining[i+1:]
	}
	return nil
}

// Preferences returns a new provider policy for each request. All prices are
// explicit, including zero. Dewee is the sole owner of the attempt sequence.
func Preferences() map[string]any {
	return map[string]any{
		"require_parameters": true,
		"allow_fallbacks":    false,
		"data_collection":    "deny",
		"zdr":                true,
		"max_price": map[string]int{
			"prompt": 0, "completion": 0, "request": 0, "image": 0,
		},
	}
}

// CanAdvance classifies clear HTTP refusals before any content or tool
// output. The host still rechecks scope, remaining budget and cancellation.
// Unattributed 429s can be account-wide. Never spend the rest of the plan
// retrying an exhausted account or defeating an upstream cooldown.
func CanAdvance(status int, retryAfter bool, providerLimited bool) bool {
	if retryAfter {
		return false
	}
	switch status {
	case http.StatusNotFound, http.StatusServiceUnavailable:
		return true
	case http.StatusTooManyRequests:
		return providerLimited
	default:
		return false
	}
}
