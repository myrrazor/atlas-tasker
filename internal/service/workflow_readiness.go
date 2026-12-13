package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/myrrazor/atlas-tasker/internal/apperr"
	"github.com/myrrazor/atlas-tasker/internal/contracts"
	"github.com/myrrazor/atlas-tasker/internal/domain"
)

const dependencyBlockedReason = "dependency_blocked"

func validateTicketMove(ticket contracts.TicketSnapshot, to contracts.Status) error {
	if err := domain.ValidateTransition(ticket.Status, to); err != nil {
		return err
	}
	if ticket.Status == contracts.StatusInReview && ticket.ReviewState == contracts.ReviewStatePending && to != contracts.StatusDone {
		return apperr.New(apperr.CodeConflict, fmt.Sprintf("ticket %s is awaiting review. The reviewer or human:owner must use ticket reject with a reason to return it to in_progress", ticket.ID))
	}
	return nil
}

func requireClosedGates(ticket contracts.TicketSnapshot) error {
	if len(ticket.OpenGateIDs) > 0 {
		return apperr.New(apperr.CodeConflict, fmt.Sprintf("ticket %s cannot complete while gates are open", ticket.ID))
	}
	return nil
}

func workerAllowedByPolicy(policy EffectivePolicyView, actor contracts.Actor) bool {
	return len(policy.AllowedWorkers) == 0 || actor == "human:owner" || actorInList(actor, policy.AllowedWorkers)
}

func canReviewTicket(ticket contracts.TicketSnapshot, policy EffectivePolicyView, actor contracts.Actor, now time.Time) bool {
	_, allowed := approvalReviewerForActor(ticket, policy, actor, now)
	return allowed || actor == "human:owner"
}

// Approval in review_gate mode closes one review gate and completes the
// ticket. A second open gate (or a lone non-review gate) prevents completion.
func (s *QueryService) approvalBlockedByGate(ctx context.Context, ticket contracts.TicketSnapshot, policy EffectivePolicyView) (bool, error) {
	if policy.CompletionMode != contracts.CompletionModeReviewGate || len(ticket.OpenGateIDs) == 0 {
		return false, nil
	}
	if len(ticket.OpenGateIDs) > 1 {
		return true, nil
	}
	gate, err := s.Gates.LoadGate(ctx, ticket.OpenGateIDs[0])
	if err != nil {
		return false, err
	}
	return gate.Kind != contracts.GateKindReview || gate.State != contracts.GateStateOpen || gate.TicketID != ticket.ID, nil
}

type dependencyOverrideKey struct{}

type DependencyOverrideContext struct {
	Actor  contracts.Actor
	Reason string
}

func WithDependencyOverride(ctx context.Context, actor contracts.Actor, reason string) context.Context {
	return context.WithValue(ctx, dependencyOverrideKey{}, DependencyOverrideContext{Actor: actor, Reason: strings.TrimSpace(reason)})
}

func effectiveReviewer(ticket contracts.TicketSnapshot, policy EffectivePolicyView) contracts.Actor {
	if ticket.Reviewer != "" {
		return ticket.Reviewer
	}
	return policy.RequiredReviewer
}

func approvalReviewerForActor(ticket contracts.TicketSnapshot, policy EffectivePolicyView, actor contracts.Actor, now time.Time) (contracts.Actor, bool) {
	reviewer := effectiveReviewer(ticket, policy)
	if reviewer != "" {
		return reviewer, actor == reviewer
	}
	if ticket.Assignee != "" && actor == ticket.Assignee {
		return actor, true
	}
	if ticket.Lease.Kind == contracts.LeaseKindWork && ticket.Lease.Active(now) && ticket.Lease.Actor == actor {
		return actor, true
	}
	return "", false
}

func validateRequestedReviewer(ticket contracts.TicketSnapshot, policy EffectivePolicyView, reviewer contracts.Actor) error {
	if reviewer == "" {
		return nil
	}
	if !reviewer.IsValid() {
		return apperr.New(apperr.CodeInvalidInput, fmt.Sprintf("invalid reviewer actor: %s", reviewer))
	}
	if policy.RequiredReviewer != "" && reviewer != policy.RequiredReviewer {
		return apperr.New(apperr.CodePermissionDenied, fmt.Sprintf("reviewer_policy_mismatch: effective policy requires %s", policy.RequiredReviewer))
	}
	return nil
}

func unsafeDependencyProgress(status contracts.Status) bool {
	switch status {
	case contracts.StatusInProgress, contracts.StatusInReview, contracts.StatusDone:
		return true
	default:
		return false
	}
}

func boardStatusForDependencies(ticket contracts.TicketSnapshot, hasUnresolvedBlocker bool) contracts.Status {
	if contracts.IsTerminalStatus(ticket.Status) {
		return ticket.Status
	}
	if ticket.Status == contracts.StatusBlocked || hasUnresolvedBlocker {
		return contracts.StatusBlocked
	}
	return ticket.Status
}

func unresolvedBlockersFromStore(ctx context.Context, tickets contracts.TicketStore, ticket contracts.TicketSnapshot) ([]string, error) {
	unresolved := make([]string, 0, len(ticket.BlockedBy))
	for _, blockerID := range ticket.BlockedBy {
		blockerID = strings.TrimSpace(blockerID)
		if blockerID == "" {
			continue
		}
		blocker, err := tickets.GetTicket(ctx, blockerID)
		if err != nil {
			unresolved = append(unresolved, blockerID)
			continue
		}
		if blocker.Status != contracts.StatusDone {
			unresolved = append(unresolved, blocker.ID)
		}
	}
	return unresolved, nil
}

func dependencyBlockedError(ticket contracts.TicketSnapshot, blockers []string) error {
	return apperr.New(apperr.CodeConflict, fmt.Sprintf("%s: ticket %s is blocked by unresolved tickets: %s", dependencyBlockedReason, ticket.ID, strings.Join(blockers, ", ")))
}

func (s *ActionService) requireNoUnresolvedDependencies(ctx context.Context, ticket contracts.TicketSnapshot) error {
	blockers, err := unresolvedBlockersFromStore(ctx, s.Tickets, ticket)
	if err != nil {
		return err
	}
	if len(blockers) > 0 {
		override, ok := ctx.Value(dependencyOverrideKey{}).(DependencyOverrideContext)
		if ok {
			if override.Actor != contracts.Actor("human:owner") {
				return apperr.New(apperr.CodePermissionDenied, "dependency_override_requires_owner")
			}
			if strings.TrimSpace(override.Reason) == "" {
				return apperr.New(apperr.CodeInvalidInput, "dependency_override_requires_reason")
			}
			return nil
		}
		return dependencyBlockedError(ticket, blockers)
	}
	return nil
}

func (s *ActionService) dependencyOverridePayload(ctx context.Context, ticket contracts.TicketSnapshot) (map[string]any, error) {
	override, ok := ctx.Value(dependencyOverrideKey{}).(DependencyOverrideContext)
	if !ok {
		return nil, nil
	}
	blockers, err := unresolvedBlockersFromStore(ctx, s.Tickets, ticket)
	if err != nil {
		return nil, err
	}
	if len(blockers) == 0 {
		return nil, nil
	}
	return map[string]any{
		"applied":             true,
		"actor":               override.Actor,
		"reason":              strings.TrimSpace(override.Reason),
		"unresolved_blockers": blockers,
	}, nil
}

func (s *QueryService) BoardStatus(ctx context.Context, ticket contracts.TicketSnapshot) (contracts.Status, error) {
	blockers, err := unresolvedBlockersFromStore(ctx, s.Tickets, ticket)
	if err != nil {
		return "", err
	}
	return boardStatusForDependencies(ticket, len(blockers) > 0), nil
}
