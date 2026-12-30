package host

import (
	"context"
	"time"

	"github.com/nextlevelbuilder/dewee-router/contract"
)

// Grant is a trusted host assertion for exactly one source, owner, billing
// account and destination. Keys are opaque references to the same binding.
// Multiple keys require an explicitly authorized GroupID. The engine pins
// one member for the entire operation, including all fallback attempts.
// Never populate a grant directly from a caller's request.
type Grant struct {
	TenantID, PrincipalID, AgentID, Purpose string
	Source                                  contract.FundingSource
	OwnerID, AccountID, Revision            string
	ConnectionID, ProviderID, APIBase       string
	ExpiresAt                               time.Time
	Keys                                    []KeyRef
	GroupID                                 string
	Models                                  []string
	Operations                              []contract.OperationKind
	AllowDynamicFree                        bool
	MaxCostMicrosUSD                        int64
}

type KeyRef struct {
	ID      string
	Version string
}

// PendingReconciler is an optional notification hook for paid attempts that
// may already have executed. Their reservations remain held until reconciled.
type PendingReconciler interface {
	MarkUnknown(context.Context, RequestScope, BudgetReservation) error
}
