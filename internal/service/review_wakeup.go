package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"strconv"

	"github.com/myrrazor/atlas-tasker/internal/contracts"
)

// Keep an open review and its lease in sync with a reviewer edit. The caller
// holds the workspace write lock and saves the gate with the ticket.
func (s *ActionService) reviewGateReassignment(ctx context.Context, ticket *contracts.TicketSnapshot) (*contracts.GateSnapshot, *contracts.GateSnapshot, error) {
	if ticket.Status != contracts.StatusInReview || ticket.ReviewState != contracts.ReviewStatePending {
		return nil, nil, nil
	}
	previous, err := s.Tickets.GetTicket(ctx, ticket.ID)
	if err != nil || previous.Reviewer == ticket.Reviewer {
		return nil, nil, err
	}
	policy, err := resolveEffectivePolicy(ctx, s.Root, s.Projects, s.Tickets, *ticket)
	if err != nil {
		return nil, nil, err
	}
	if err := validateRequestedReviewer(*ticket, policy, ticket.Reviewer); err != nil {
		return nil, nil, err
	}
	reviewer := effectiveReviewer(*ticket, policy)
	if ticket.Lease.Kind == contracts.LeaseKindReview && ticket.Lease.Actor != reviewer {
		ticket.Lease = contracts.LeaseState{}
	}
	for _, id := range ticket.OpenGateIDs {
		gate, err := s.Gates.LoadGate(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		if gate.Kind == contracts.GateKindReview && gate.State == contracts.GateStateOpen && gate.TicketID == ticket.ID {
			before := gate
			gate.RequiredAgentID = string(reviewer)
			return &before, &gate, nil
		}
	}
	return nil, nil, nil
}

// Review notices are local notifications only. Never load or run a worker's
// automatic command when that same agent is asked to review someone else's work.
func (s *ActionService) emitReviewWakeups(ctx context.Context, cause contracts.Event) {
	var gates []contracts.GateSnapshot
	switch cause.Type {
	case contracts.EventTicketReviewRequested, contracts.EventTicketUpdated:
		payload, _ := cause.Payload.(map[string]any)
		if gate, ok := payload["gate"].(contracts.GateSnapshot); ok {
			gates = append(gates, gate)
		}
	case contracts.EventRunHandoffRequested:
		payload, _ := cause.Payload.(runMutationPayload)
		gates = payload.Gates
	default:
		return
	}
	store := AgentWakeupStore{Root: s.Root}
	for _, gate := range gates {
		reviewer := contracts.Actor(gate.RequiredAgentID)
		agentID := agentIDFromActor(reviewer)
		if gate.Kind != contracts.GateKindReview || gate.State != contracts.GateStateOpen || agentID == "" {
			continue
		}
		id := fmt.Sprintf("review_%x", sha256.Sum256([]byte(gate.GateID+"\x00"+string(reviewer))))
		if store.Exists(id) {
			continue
		}
		wakeup := AgentWakeup{
			WakeupID: id, TicketID: gate.TicketID, AgentID: agentID, Actor: reviewer,
			Mode: AgentAutoModeNotify, State: AgentWakeupPending, Source: "review",
			Reason: "review requested", CreatedAt: s.now(),
			Metadata: map[string]string{"gate_id": gate.GateID, "causation_event_id": strconv.FormatInt(cause.EventID, 10)},
		}
		if err := s.commitAgentWakeup(ctx, cause.Project, wakeup); err != nil {
			fmt.Fprintf(os.Stderr, "[tracker] warning: review saved for %s but reviewer notification failed: %v\n", gate.TicketID, err)
		}
	}
}
