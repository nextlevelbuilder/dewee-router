// Package server implements the thin standalone HTTP server distribution of
// Dewee Router OSS. It wraps router/core directly with minimal local config,
// constant-time API key authentication, per-key scope isolation, bounded
// request/rate/concurrency controls and local privacy primitives.
//
// Standalone mode does NOT provide Gateway-level contextual tokenization
// restoration, tenant-wide egress governance, commercial billing or user accounts.
package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/nextlevelbuilder/dewee-router/contract"
	"github.com/nextlevelbuilder/dewee-router/freeroute"
	"github.com/nextlevelbuilder/dewee-router/host"
)

const (
	// DefaultListenAddr binds strictly to loopback by default for local safety.
	DefaultListenAddr = "127.0.0.1:8080"
	// DefaultMaxRequestBodyBytes bounds incoming HTTP JSON bodies (1 MiB).
	DefaultMaxRequestBodyBytes int64 = 1 << 20
	// DefaultTimeoutSeconds bounds per-attempt upstream calls.
	DefaultTimeoutSeconds = 60
	// DefaultCacheTTLSeconds bounds opt-in response cache lifetime.
	DefaultCacheTTLSeconds = 300
)

// Config defines the standalone dewee-router server configuration.
// Secret values are referenced by environment variable names (*Env) so config
// files remain safe to store and review without embedded plaintext credentials.
type Config struct {
	ListenAddr          string         `json:"listen_addr"`
	PolicyVersion       string         `json:"policy_version,omitempty"`
	PrivacyMode         string         `json:"privacy_mode,omitempty"` // "off", "monitor", "balanced" (default), "strict"
	CacheEnabled        bool           `json:"cache_enabled,omitempty"`
	CacheTTLSeconds     int            `json:"cache_ttl_seconds,omitempty"`
	MaxRequestBodyBytes int64          `json:"max_request_body_bytes,omitempty"`
	APIKeys             []APIKeyConfig `json:"api_keys"`
	Routes              []RouteConfig  `json:"routes"`
}

// APIKeyConfig defines one standalone caller credential and its isolated scope.
type APIKeyConfig struct {
	ID                string   `json:"id"`
	ScopeID           string   `json:"scope_id"`
	KeyEnv            string   `json:"key_env,omitempty"`
	KeyLiteral        string   `json:"-"` // test-only in-memory override; never loaded from JSON
	AllowedRoutes     []string `json:"allowed_routes,omitempty"`
	RequestsPerMinute int      `json:"requests_per_minute,omitempty"`
	MaxConcurrent     int      `json:"max_concurrent,omitempty"`
	// MaxTokens caps cumulative non-cached tokens for this key (0 = unlimited).
	MaxTokens int64 `json:"max_tokens,omitempty"`
}

// RouteConfig defines one upstream inference route backed by a host-approved connection.
type RouteConfig struct {
	Source           contract.FundingSource `json:"source"`
	OwnerID          string                 `json:"owner_id,omitempty"`
	AccountID        string                 `json:"account_id,omitempty"`
	AllowDynamicFree bool                   `json:"allow_dynamic_free,omitempty"`
	GroupID          string                 `json:"group_id,omitempty"`
	Keys             []KeyConfig            `json:"keys,omitempty"`
	// Preset binds one public alias to its private ordered targets.
	Preset                  string                   `json:"preset,omitempty"`
	ID                      string                   `json:"id"`
	ProviderID              string                   `json:"provider_id"`
	Class                   contract.ProviderClass   `json:"class,omitempty"`
	AdapterFamily           string                   `json:"adapter_family"` // "openai_compat", "systemone_jev", "systemone_clef"
	APIBase                 string                   `json:"api_base"`
	APIKeyEnv               string                   `json:"api_key_env,omitempty"`
	APIKeyLiteral           string                   `json:"-"` // test-only in-memory override; never loaded from JSON
	DefaultModel            string                   `json:"default_model,omitempty"`
	Models                  []string                 `json:"models,omitempty"`
	Operations              []contract.OperationKind `json:"operations"`
	EmbeddingSpace          *contract.EmbeddingSpace `json:"embedding_space,omitempty"`
	Headers                 map[string]string        `json:"headers,omitempty"`
	AllowPrivateHosts       bool                     `json:"allow_private_hosts,omitempty"`
	LocalProcessingDeclared bool                     `json:"local_processing_declared,omitempty"`
	TimeoutSeconds          int                      `json:"timeout_seconds,omitempty"`
	NonIdempotent           bool                     `json:"non_idempotent,omitempty"`
}

// LoadConfigFile reads and parses a standalone JSON config file and applies defaults.
func LoadConfigFile(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config %q: %w", path, err)
	}
	var cfg Config
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&cfg) != nil || dec.Decode(new(any)) != io.EOF {
		return Config{}, errors.New("invalid config or unknown field")
	}
	cfg.ApplyDefaults()
	return cfg, nil
}

// ApplyDefaults populates safe defaults without overriding explicit settings.
func (c *Config) ApplyDefaults() {
	if strings.TrimSpace(c.ListenAddr) == "" {
		c.ListenAddr = DefaultListenAddr
	}
	if strings.TrimSpace(c.PolicyVersion) == "" {
		c.PolicyVersion = "standalone-v1"
	}
	if strings.TrimSpace(c.PrivacyMode) == "" {
		c.PrivacyMode = string(host.PrivacyModeBalanced)
	}
	if c.MaxRequestBodyBytes <= 0 {
		c.MaxRequestBodyBytes = DefaultMaxRequestBodyBytes
	}
	if c.CacheTTLSeconds <= 0 {
		c.CacheTTLSeconds = DefaultCacheTTLSeconds
	}
}

// Validate checks startup safety invariants before binding a socket.
// Error messages never print secret values.
func (c *Config) Validate() error {
	c.ApplyDefaults()

	if _, _, err := net.SplitHostPort(c.ListenAddr); err != nil {
		return fmt.Errorf("invalid listen_addr %q: %w", c.ListenAddr, err)
	}
	switch host.PrivacyMode(c.PrivacyMode) {
	case host.PrivacyModeOff, host.PrivacyModeMonitor, host.PrivacyModeBalanced, host.PrivacyModeStrict:
	default:
		return fmt.Errorf("unsupported privacy_mode %q (expected off, monitor, balanced, or strict)", c.PrivacyMode)
	}
	if len(c.APIKeys) == 0 {
		return errors.New("at least one api_keys entry is required")
	}
	if len(c.Routes) == 0 {
		return errors.New("at least one routes entry is required")
	}

	routeIDs := make(map[string]RouteConfig, len(c.Routes))
	upstreams := make(map[[32]byte]string)
	for i, r := range c.Routes {
		if strings.TrimSpace(r.ID) == "" {
			return fmt.Errorf("routes[%d].id is required", i)
		}
		if _, dup := routeIDs[r.ID]; dup {
			return fmt.Errorf("duplicate route id %q", r.ID)
		}
		routeIDs[r.ID] = r
		if err := validatePreset(r); err != nil {
			return err
		}
		if strings.TrimSpace(r.ProviderID) == "" {
			return fmt.Errorf("route %q: provider_id is required", r.ID)
		}
		switch r.AdapterFamily {
		case "openai_compat", "systemone_jev", "systemone_clef":
		default:
			return fmt.Errorf("route %q: unsupported adapter_family %q", r.ID, r.AdapterFamily)
		}
		if strings.TrimSpace(r.APIBase) == "" {
			return fmt.Errorf("route %q: api_base is required", r.ID)
		}
		parsedURL, err := url.Parse(strings.TrimSpace(r.APIBase))
		if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
			return fmt.Errorf("route %q: api_base must be a valid http(s) URL with non-empty host", r.ID)
		}
		if len(r.Operations) == 0 {
			return fmt.Errorf("route %q: at least one operation must be declared", r.ID)
		}
		if err := r.validateBinding(parsedURL, upstreams); err != nil {
			return err
		}
	}

	callers := make(map[[32]byte]bool)
	keyIDs := make(map[string]struct{}, len(c.APIKeys))
	for i, k := range c.APIKeys {
		if strings.TrimSpace(k.ID) == "" {
			return fmt.Errorf("api_keys[%d].id is required", i)
		}
		if _, dup := keyIDs[k.ID]; dup {
			return fmt.Errorf("duplicate api_key id %q", k.ID)
		}
		keyIDs[k.ID] = struct{}{}
		if strings.TrimSpace(k.ScopeID) == "" {
			return fmt.Errorf("api_key %q: scope_id is required", k.ID)
		}
		secret := k.resolvedSecret()
		if len(secret) < 8 {
			if k.KeyEnv != "" {
				return fmt.Errorf("api_key %q: environment variable %s must hold a secret of at least 8 characters", k.ID, k.KeyEnv)
			}
			return fmt.Errorf("api_key %q: key_env is required", k.ID)
		}
		digest := sha256.Sum256([]byte(secret))
		if callers[digest] || upstreams[digest] != "" || k.KeyEnv == freeroute.KeyEnv {
			return fmt.Errorf("api_key %q: expected a unique caller credential distinct from upstream keys", k.ID)
		}
		callers[digest] = true
		if len(k.AllowedRoutes) == 0 {
			return fmt.Errorf("api_key %q: explicit allowed_routes required", k.ID)
		}
		first := routeIDs[k.AllowedRoutes[0]]
		for _, rid := range k.AllowedRoutes {
			r, ok := routeIDs[rid]
			if !ok || r.Source != first.Source || r.OwnerID != first.OwnerID || r.AccountID != first.AccountID ||
				(r.Source == contract.FundingPersonal && r.OwnerID != k.ID) ||
				(r.Source == contract.FundingWorkspace && r.OwnerID != k.ScopeID) {
				return fmt.Errorf("api_key %q: unapproved route or conflicting funding scope", k.ID)
			}
		}
	}
	return nil
}

func (k APIKeyConfig) resolvedSecret() string {
	if k.KeyLiteral != "" {
		return k.KeyLiteral
	}
	if k.KeyEnv != "" {
		return strings.TrimSpace(os.Getenv(k.KeyEnv))
	}
	return ""
}

func (r RouteConfig) resolvedUpstreamKey() string {
	if r.APIKeyLiteral != "" {
		return r.APIKeyLiteral
	}
	if r.APIKeyEnv != "" {
		return strings.TrimSpace(os.Getenv(r.APIKeyEnv))
	}
	return ""
}

func (r RouteConfig) timeout() time.Duration {
	if r.TimeoutSeconds > 0 {
		return time.Duration(r.TimeoutSeconds) * time.Second
	}
	return DefaultTimeoutSeconds * time.Second
}

func (r RouteConfig) supportsOp(op contract.OperationKind) bool {
	for _, declared := range r.Operations {
		if declared == op {
			return true
		}
	}
	return false
}

// A caller can see and select the alias only. Never advertise an upstream
// catalogue or accept a paid slug on the operator's credential.
func validatePreset(r RouteConfig) error {
	if r.Preset == "" {
		if r.DefaultModel == freeroute.Alias || containsString(r.Models, freeroute.Alias) {
			return fmt.Errorf("route %q: dewee/free requires a matching preset", r.ID)
		}
		return nil
	}
	if r.Preset != freeroute.Alias || r.ProviderID != "openrouter" || r.Class != contract.ProviderClassAggregator ||
		r.APIBase != freeroute.APIBase || r.AdapterFamily != "openai_compat" ||
		r.AllowPrivateHosts || r.LocalProcessingDeclared || len(r.Headers) != 0 ||
		r.DefaultModel != freeroute.Alias || len(r.Models) != 1 || r.Models[0] != freeroute.Alias {
		return fmt.Errorf("route %q: invalid free chat preset, see examples/free.json", r.ID)
	}
	for _, op := range r.Operations {
		if op != contract.OperationChat && op != contract.OperationChatStream {
			return fmt.Errorf("route %q: free chat does not support operation %q", r.ID, op)
		}
	}
	return nil
}

// KeyConfig defines a single member of an explicitly selected group. A
// route with just one key may use api_key_env instead of a group.
type KeyConfig struct {
	ID  string `json:"id"`
	Env string `json:"env"`
}

func (r RouteConfig) keyRefs() []KeyConfig {
	if len(r.Keys) > 0 {
		return r.Keys
	}
	return []KeyConfig{{ID: r.ID, Env: r.APIKeyEnv}}
}

func (r RouteConfig) validateBinding(u *url.URL, upstreams map[[32]byte]string) error {
	bad := fmt.Errorf("route %q: invalid source, destination, key binding or model allowlist", r.ID)
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || len(r.Headers) > 0 ||
		r.DefaultModel == "" || !containsString(r.Models, r.DefaultModel) || r.TimeoutSeconds < 0 || r.TimeoutSeconds > 3600 {
		return bad
	}
	for _, model := range r.Models {
		if strings.TrimSpace(model) == "" || model == "*" || (model == freeroute.FinalModel && !r.AllowDynamicFree) {
			return bad
		}
	}
	for _, op := range r.Operations {
		switch op {
		case contract.OperationChat, contract.OperationChatStream, contract.OperationEmbedding, contract.OperationModelDiscovery:
			if r.AdapterFamily != "openai_compat" {
				return bad
			}
		case contract.OperationSystemOne:
			if r.AdapterFamily == "openai_compat" {
				return bad
			}
		default:
			return bad
		}
	}
	switch r.Source {
	case contract.FundingLocal:
		if !r.AllowPrivateHosts || !net.ParseIP(u.Hostname()).IsLoopback() || r.Preset != "" || len(r.Keys) > 0 || r.Class == contract.ProviderClassCloudManaged || r.APIKeyEnv == freeroute.KeyEnv {
			return bad
		}
		if r.APIKeyEnv == "" && r.APIKeyLiteral == "" {
			return nil
		}
	case contract.FundingPersonal, contract.FundingWorkspace, contract.FundingStarter:
		if strings.TrimSpace(r.OwnerID) == "" || strings.TrimSpace(r.AccountID) == "" || r.LocalProcessingDeclared ||
			r.AllowPrivateHosts || u.Scheme != "https" || (r.Class != "" && r.Class != contract.ProviderClassAggregator && r.Class != contract.ProviderClassDirectAPI) {
			return bad
		}
		if r.Source == contract.FundingStarter && (r.Preset != freeroute.Alias || r.APIKeyEnv != freeroute.KeyEnv) {
			return bad
		}
	default:
		// Standalone has no paid reservation or reconciliation service.
		return bad
	}
	if len(r.Keys) > 0 && (r.APIKeyEnv != "" || r.APIKeyLiteral != "" || strings.TrimSpace(r.GroupID) == "") {
		return bad
	}
	seen := map[string]bool{}
	for _, k := range r.keyRefs() {
		if strings.TrimSpace(k.ID) == "" || seen[k.ID] || (k.Env == freeroute.KeyEnv && r.Source != contract.FundingStarter) {
			return bad
		}
		seen[k.ID] = true
		secret := r.APIKeyLiteral
		if secret == "" {
			secret = strings.TrimSpace(os.Getenv(k.Env))
		}
		if secret == "" {
			return fmt.Errorf("route %q: missing upstream credential", r.ID)
		}
		hash := sha256.Sum256([]byte(secret))
		if other := upstreams[hash]; other != "" && (r.Source != contract.FundingLocal || other != "local") {
			return bad
		}
		upstreams[hash] = string(r.Source)
	}
	return nil
}
