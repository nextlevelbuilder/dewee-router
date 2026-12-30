package core

import (
	"hash/fnv"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nextlevelbuilder/dewee-router/contract"
	"github.com/nextlevelbuilder/dewee-router/freeroute"
	"github.com/nextlevelbuilder/dewee-router/host"
)

// bindPlan makes a private snapshot and checks every destination before any
// credential lookup. Authorization and secret reads are repeated at dispatch.
func (e *Engine) bindPlan(scope host.RequestScope, plan contract.RoutePlan, op contract.OperationKind, model string, space *contract.EmbeddingSpace) (contract.RoutePlan, host.KeyRef, *contract.TypedError) {
	deny := func() (contract.RoutePlan, host.KeyRef, *contract.TypedError) {
		return contract.RoutePlan{}, host.KeyRef{}, &contract.TypedError{Code: contract.ErrEgressDenied, HTTPStatus: http.StatusForbidden, Operation: op, Message: "route plan not authorized for this operation"}
	}
	first := plan.Candidates[0]
	conn := first.Connection
	g := scope.Grant
	var key host.KeyRef
	if conn.Source == contract.FundingLocal {
		if g != nil {
			return deny()
		}
	} else {
		if !validGrant(scope, op) || e.cfg.Credentials == nil || e.cfg.Egress == nil || e.cfg.Privacy == nil {
			return deny()
		}
		if !g.Source.BYOK() && e.cfg.Budget == nil {
			return deny()
		}
		var ok bool
		key, ok = selectKey(g, conn.CredentialRef)
		if !ok {
			return deny()
		}
		// Even a host cache hit needs source, principal and credential
		// isolation. Retain caching exclusively for explicit local routes.
		plan.AllowCache = false
	}
	if model == freeroute.Alias || containsFreeRoute(plan) {
		if g == nil || validateFreePlan(plan, op, model) != nil {
			return deny()
		}
	}
	if space == nil && op == contract.OperationEmbedding {
		space = first.EmbeddingSpace
	}
	bound := make([]contract.RouteCandidate, 0, len(plan.Candidates))
	for i, r := range plan.Candidates {
		c := r.Connection
		if r.RouteID == "" || c.Source != conn.Source || c.Class != conn.Class ||
			r.AllowCrossBillingFallback || (r.Operation != "" && r.Operation != op) || !validEndpoint(c) {
			return deny()
		}
		a, ok := e.getAdapter(c.AdapterFamily)
		if !ok || !a.Supports(op) {
			return contract.RoutePlan{}, host.KeyRef{}, &contract.TypedError{Code: contract.ErrCapabilityUnsupported, HTTPStatus: http.StatusBadRequest, Operation: op, Message: "operation not supported by the selected adapter"}
		}
		r.Model = nonEmptyOr(r.Model, model)
		if op == contract.OperationEmbedding && space != nil {
			if err := verifyCandidateEmbeddingSpace(space, r, i > 0); err != nil {
				return contract.RoutePlan{}, host.KeyRef{}, err
			}
		}
		if g != nil {
			if c.Source != g.Source || c.ID != g.ConnectionID || c.OwnerID != g.OwnerID ||
				c.AccountID != g.AccountID || c.ProviderID != g.ProviderID || c.APIBase != g.APIBase ||
				c.CredentialRef != conn.CredentialRef || c.AdapterFamily != conn.AdapterFamily ||
				c.Region != conn.Region || c.LocalProcessingDeclared || len(c.Headers) != 0 ||
				(g.Source == contract.FundingStarter && !r.FreeOnly) {
				return deny()
			}
			if r.Model == freeroute.FinalModel && !g.AllowDynamicFree {
				continue
			}
			if op != contract.OperationModelDiscovery && (r.Model == "" || !slices.Contains(g.Models, r.Model)) {
				return deny()
			}
			r.Connection.CredentialRef = key.ID
		}
		bound = append(bound, r)
	}
	if len(bound) == 0 {
		return deny()
	}
	plan.Candidates = bound
	return plan, key, nil
}

func validGrant(s host.RequestScope, op contract.OperationKind) bool {
	g := s.Grant
	if g == nil || !g.ExpiresAt.After(time.Now()) || s.TenantID != g.TenantID || s.PrincipalID != g.PrincipalID ||
		s.AgentID != g.AgentID || s.Purpose != g.Purpose || !slices.Contains(g.Operations, op) {
		return false
	}
	for _, v := range []string{g.TenantID, g.PrincipalID, g.AgentID, g.Purpose, g.Revision, g.OwnerID, g.AccountID, g.ProviderID, g.ConnectionID, g.APIBase} {
		if strings.TrimSpace(v) == "" {
			return false
		}
	}
	switch g.Source {
	case contract.FundingPersonal:
		return g.OwnerID == s.PrincipalID
	case contract.FundingWorkspace:
		return g.OwnerID == s.TenantID
	case contract.FundingStarter:
		return true
	case contract.FundingManaged, contract.FundingPrepaid:
		return g.MaxCostMicrosUSD > 0
	default:
		return false
	}
}

// Only a host-approved group permits key selection. Spread different
// principals across the group while keeping one principal sticky. Neither
// status codes nor caller-provided request IDs can rotate the selected key.
func selectKey(g *host.Grant, pin string) (host.KeyRef, bool) {
	if len(g.Keys) == 0 || (len(g.Keys) > 1 && strings.TrimSpace(g.GroupID) == "") {
		return host.KeyRef{}, false
	}
	seen := map[string]bool{}
	var selected host.KeyRef
	for _, k := range g.Keys {
		if strings.TrimSpace(k.ID) == "" || strings.TrimSpace(k.Version) == "" || seen[k.ID] {
			return host.KeyRef{}, false
		}
		seen[k.ID] = true
		if k.ID == pin {
			selected = k
		}
	}
	if pin != "" {
		return selected, selected.ID != ""
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(strings.Join([]string{g.TenantID, g.PrincipalID, g.OwnerID, g.AccountID, g.GroupID}, "\x00")))
	return g.Keys[h.Sum64()%uint64(len(g.Keys))], true
}

func validEndpoint(c contract.ConnectionSpec) bool {
	u, err := url.Parse(c.APIBase)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return false
	}
	if c.AllowPrivateHosts {
		return (u.Scheme == "http" || u.Scheme == "https") && net.ParseIP(u.Hostname()).IsLoopback() &&
			c.Class != contract.ProviderClassCloudManaged && !c.Source.Paid() && c.Source != contract.FundingStarter
	}
	return c.Source != contract.FundingLocal && u.Scheme == "https"
}

// Only the credential reader may supply authorization. Avoid accidental
// second credentials or client-controlled routing through static headers.
func matchesKey(cred host.Credential, key host.KeyRef, grant *host.Grant) bool {
	if cred.Ref != key.ID || cred.Version != key.Version || strings.TrimSpace(cred.BearerToken) == "" ||
		strings.ContainsAny(cred.BearerToken, "\r\n") {
		return false
	}
	if cred.AuthHeader != "" && !strings.EqualFold(cred.AuthHeader, "Authorization") && !strings.EqualFold(cred.AuthHeader, "X-API-Key") {
		return false
	}
	headers := make(http.Header)
	for name, value := range cred.ExtraHeaders {
		if !grant.Source.Paid() || strings.TrimSpace(value) == "" || strings.ContainsAny(value, "\r\n") || headers.Get(name) != "" {
			return false
		}
		headers.Set(name, value)
	}
	if grant.Source == contract.FundingPrepaid {
		return len(headers) == 4 && headers.Get("Idempotency-Key") != "" &&
			headers.Get("X-Dewee-Turn-Account") == grant.AccountID &&
			headers.Get("X-Dewee-Turn-Project") == grant.ConnectionID &&
			validTurnLimit(headers, grant.MaxCostMicrosUSD)
	}
	return len(headers) == 0 || (len(headers) == 1 && headers.Get("Idempotency-Key") != "")
}

func validTurnLimit(headers http.Header, ceiling int64) bool {
	raw := headers.Get("X-Dewee-Turn-Limit-Micros")
	limit, err := strconv.ParseInt(raw, 10, 64)
	return err == nil && limit > 0 && limit <= ceiling && strconv.FormatInt(limit, 10) == raw
}
