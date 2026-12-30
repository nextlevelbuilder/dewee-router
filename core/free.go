package core

import (
	"context"
	"net/http"
	"time"

	"github.com/nextlevelbuilder/dewee-router/contract"
	"github.com/nextlevelbuilder/dewee-router/freeroute"
	"github.com/nextlevelbuilder/dewee-router/host"
)

func containsFreeRoute(plan contract.RoutePlan) bool {
	for _, r := range plan.Candidates {
		if r.FreeOnly {
			return true
		}
	}
	return false
}

// Reject a mixed plan before sending any prompt. A free alias, even if it
// matched a wildcard provider, can never route to that provider or its paid
// fallback. Actual permission and budget are rechecked inside each attempt.
func validateFreePlan(plan contract.RoutePlan, op contract.OperationKind, requested string) *contract.TypedError {
	deny := &contract.TypedError{
		Code: contract.ErrEgressDenied, HTTPStatus: http.StatusForbidden,
		Operation: op, Message: "invalid free chat route plan",
	}
	if (requested != "" && requested != freeroute.Alias) ||
		(op != contract.OperationChat && op != contract.OperationChatStream) {
		return deny
	}
	first := plan.Candidates[0].Connection
	models := make([]string, 0, len(plan.Candidates))
	for _, route := range plan.Candidates {
		c := route.Connection
		if !route.FreeOnly || route.AllowCrossBillingFallback ||
			c.ID != first.ID || c.CredentialRef != first.CredentialRef || c.Class != first.Class ||
			c.ProviderID != "openrouter" || c.APIBase != freeroute.APIBase || c.AdapterFamily != "openai_compat" ||
			c.AllowPrivateHosts || c.LocalProcessingDeclared || len(c.Headers) > 0 {
			return deny
		}
		models = append(models, route.Model)
	}
	if freeroute.ValidatePlan(models) != nil {
		return deny
	}
	return nil
}

// Disconnects must not cancel accounting. An ambiguous paid attempt
// retains its hold for host reconciliation. No second request is sent.
func closeReservation(ctx context.Context, scope host.RequestScope, budget host.BudgetAdmitter, res host.BudgetReservation, usage *contract.UsageEvent, pending bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if pending {
		if rec, ok := budget.(host.PendingReconciler); ok {
			return rec.MarkUnknown(ctx, scope, res)
		}
		return nil
	}
	if usage != nil {
		return budget.Settle(ctx, scope, res, *usage)
	}
	return budget.Release(ctx, scope, res, "attempt_failed")
}
