package core

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"

	"github.com/nextlevelbuilder/dewee-router/contract"
	"github.com/nextlevelbuilder/dewee-router/host"
)

// DefaultMaxCachedBodyBytes caps individual cached entries (256 KiB).
const DefaultMaxCachedBodyBytes = 256 << 10

// CacheKeyInput holds every isolation dimension required before caching a response.
type CacheKeyInput struct {
	TenantID             string
	ConnectionID         string
	RouteID              string
	EndpointURL          string
	Operation            contract.OperationKind
	Model                string
	PolicyVersion        string
	PrivacyPolicyVersion string
	CacheEpoch           string
	CredentialVersion    string
	SanitizedPayload     []byte
}

// ComputeCacheKey produces a domain-separated HMAC-SHA256 cache key so distinct
// tenants, routes, endpoints, policy versions, epochs or credentials never collide.
func ComputeCacheKey(secret []byte, in CacheKeyInput) string {
	mac := hmac.New(sha256.New, secret)
	writeField := func(label, val string) {
		_, _ = mac.Write([]byte(label))
		_, _ = mac.Write([]byte{0})
		_, _ = mac.Write([]byte(val))
		_, _ = mac.Write([]byte{0xff})
	}
	writeField("v", contract.ContractVersion)
	writeField("tenant", in.TenantID)
	writeField("conn", in.ConnectionID)
	writeField("route", in.RouteID)
	writeField("endpoint", in.EndpointURL)
	writeField("op", string(in.Operation))
	writeField("model", in.Model)
	writeField("policy", in.PolicyVersion)
	writeField("privacy", in.PrivacyPolicyVersion)
	writeField("epoch", in.CacheEpoch)
	writeField("cred", in.CredentialVersion)
	payloadSum := sha256.Sum256(in.SanitizedPayload)
	writeField("payload", hex.EncodeToString(payloadSum[:]))
	return hex.EncodeToString(mac.Sum(nil))
}

// ScopeKey identifies the invalidation bucket for a tenant+connection pair.
func ScopeKey(tenantID, connectionID string) string {
	return tenantID + "\x00" + connectionID
}

type cachedItem struct {
	scopeKey string
	entry    host.CacheEntry
}

// MemoryCache is an opt-in, concurrency-safe, bounded in-memory host.ResponseCache
// with explicit per-scope invalidation for credential rotation and policy changes.
type MemoryCache struct {
	mu         sync.RWMutex
	entries    map[string]cachedItem
	scopeIndex map[string]map[string]struct{}
	maxEntries int
	now        func() time.Time
}

// NewMemoryCache creates a bounded in-memory ResponseCache.
func NewMemoryCache(maxEntries int) *MemoryCache {
	if maxEntries <= 0 {
		maxEntries = 1024
	}
	return &MemoryCache{
		entries:    make(map[string]cachedItem),
		scopeIndex: make(map[string]map[string]struct{}),
		maxEntries: maxEntries,
		now:        time.Now,
	}
}

func (c *MemoryCache) Get(_ context.Context, key string) (host.CacheEntry, bool) {
	c.mu.RLock()
	item, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok {
		return host.CacheEntry{}, false
	}
	if !item.entry.ExpiresAt.IsZero() && c.now().After(item.entry.ExpiresAt) {
		// Re-check under write lock to avoid TOCTOU deletion of a concurrently refreshed entry.
		c.mu.Lock()
		if cur, exists := c.entries[key]; exists && !cur.entry.ExpiresAt.IsZero() && c.now().After(cur.entry.ExpiresAt) {
			c.deleteLocked(key)
		}
		c.mu.Unlock()
		return host.CacheEntry{}, false
	}
	cp := item.entry
	cp.Body = append([]byte(nil), item.entry.Body...)
	return cp, true
}

func (c *MemoryCache) Put(_ context.Context, scopeKey, key string, entry host.CacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// If replacing an existing key, clean up its previous scopeIndex entry first and skip eviction.
	if _, exists := c.entries[key]; exists {
		c.deleteLocked(key)
	} else if len(c.entries) >= c.maxEntries {
		now := c.now()
		for k, it := range c.entries {
			if !it.entry.ExpiresAt.IsZero() && now.After(it.entry.ExpiresAt) {
				c.deleteLocked(k)
			}
		}
		if len(c.entries) >= c.maxEntries {
			for k := range c.entries {
				c.deleteLocked(k)
				break
			}
		}
	}

	cp := entry
	cp.Body = append([]byte(nil), entry.Body...)
	c.entries[key] = cachedItem{scopeKey: scopeKey, entry: cp}
	if c.scopeIndex[scopeKey] == nil {
		c.scopeIndex[scopeKey] = make(map[string]struct{})
	}
	c.scopeIndex[scopeKey][key] = struct{}{}
}

func (c *MemoryCache) InvalidateScope(_ context.Context, scopeKey string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	keys := c.scopeIndex[scopeKey]
	for k := range keys {
		delete(c.entries, k)
	}
	delete(c.scopeIndex, scopeKey)
}

func (c *MemoryCache) deleteLocked(key string) {
	item, ok := c.entries[key]
	if !ok {
		return
	}
	delete(c.entries, key)
	if bucket := c.scopeIndex[item.scopeKey]; bucket != nil {
		delete(bucket, key)
		if len(bucket) == 0 {
			delete(c.scopeIndex, item.scopeKey)
		}
	}
}

func newRandomCacheSecret() []byte {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return b
}
