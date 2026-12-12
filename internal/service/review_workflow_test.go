package service

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/myrrazor/atlas-tasker/internal/apperr"
	"github.com/myrrazor/atlas-tasker/internal/contracts"
	"github.com/myrrazor/atlas-tasker/internal/domain"
)

func TestReviewGateCompletionWaitsForQA(t *testing.T) {
	_, ctx, actions, queries, tickets, now := setupAgentWakeupTest(t)
	ticket := testAgentWorkTicket("APP-1", "QA pending", contracts.StatusInProgress, now)
	ticket.Assignee, ticket.Reviewer = "agent:builder-1", "agent:reviewer"
	ticket.Policy.CompletionMode = contracts.CompletionModeReviewGate
	createWorkflowTicket(t, ctx, actions, ticket)
	run, err := actions.DispatchRun(ctx, ticket.ID, "builder-1", contracts.RunKindWork, "human:owner", "work")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := actions.StartRun(ctx, run.RunID, ticket.Assignee, "started", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := actions.CreateHandoff(ctx, run.RunID, ticket.Assignee, "qa", nil, nil, "", contracts.GateKindQA, ""); err != nil {
		t.Fatal(err)
	}
	requested, err := actions.RequestReview(ctx, ticket.ID, ticket.Assignee, "review")
	if err != nil || len(requested.OpenGateIDs) != 2 {
		t.Fatalf("review gates: %v %v", requested.OpenGateIDs, err)
	}
	work, err := queries.AgentWork(ctx, ticket.Reviewer)
	if err != nil || len(work.Available) != 0 || len(work.Pending) != 1 || work.Pending[0].Reason != AgentWorkReasonOpenGate {
		t.Fatalf("review work while QA pending: %#v %v", work, err)
	}
	before, err := actions.Events.StreamEvents(ctx, "APP", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := actions.ApproveTicket(ctx, ticket.ID, ticket.Reviewer, "approved"); apperr.CodeOf(err) != apperr.CodeConflict {
		t.Fatalf("expected QA conflict, got %v", err)
	}
	stored, err := tickets.GetTicket(ctx, ticket.ID)
	if err != nil || stored.Status != contracts.StatusInReview || stored.ReviewState != contracts.ReviewStatePending || !reflect.DeepEqual(stored.OpenGateIDs, requested.OpenGateIDs) {
		t.Fatalf("approval mutated ticket: %#v %v", stored, err)
	}
	after, err := actions.Events.StreamEvents(ctx, "APP", 0)
	if err != nil || len(after) != len(before) {
		t.Fatalf("denied approval wrote an event, %v", err)
	}
	for _, id := range stored.OpenGateIDs {
		gate, err := actions.Gates.LoadGate(ctx, id)
		if err != nil || gate.State != contracts.GateStateOpen {
			t.Fatalf("pending gate changed: %#v, %v", gate, err)
		}
		if gate.Kind == contracts.GateKindQA {
			if _, err := actions.WaiveGate(ctx, id, "human:owner", "QA handled"); err != nil {
				t.Fatal(err)
			}
		}
	}
	approved, err := actions.ApproveTicket(ctx, ticket.ID, ticket.Reviewer, "approved")
	if err != nil || approved.Status != contracts.StatusDone || len(approved.OpenGateIDs) != 0 {
		t.Fatalf("approval after QA: %#v %v", approved, err)
	}
}

func TestReviewMoveAndReassignmentKeepLeasesGatesAndWakeupsConsistent(t *testing.T) {
	root, ctx, actions, queries, _, now := setupAgentWakeupTest(t)
	ticket := testAgentWorkTicket("APP-1", "Review", contracts.StatusInProgress, now)
	ticket.Assignee, ticket.Reviewer = "agent:builder-1", "agent:reviewer"
	createWorkflowTicket(t, ctx, actions, ticket)
	marker := filepath.Join(root, "unexpected-review-launch")
	if _, err := actions.SetAgentAuto(ctx, "reviewer", AgentAutoModeCommand, []string{"/usr/bin/touch", marker}, "human:owner", "worker commands"); err != nil {
		t.Fatal(err)
	}
	if _, err := actions.ClaimTicket(ctx, ticket.ID, ticket.Assignee, "working"); err != nil {
		t.Fatal(err)
	}
	requested, err := actions.MoveTicket(ctx, ticket.ID, contracts.StatusInReview, ticket.Assignee, "submit")
	if err != nil || requested.Lease.Actor != "" || len(requested.OpenGateIDs) != 1 {
		t.Fatalf("move didn't submit review: %#v %v", requested, err)
	}
	if _, err := actions.MoveTicket(ctx, ticket.ID, contracts.StatusInReview, ticket.Assignee, "retry"); err != nil {
		t.Fatal(err)
	}
	if _, err := queries.Queue(ctx, ticket.Reviewer); err != nil {
		t.Fatal(err)
	}
	if _, err := actions.ClaimTicket(ctx, ticket.ID, ticket.Reviewer, "reviewing"); err != nil {
		t.Fatal(err)
	}
	for _, status := range []contracts.Status{contracts.StatusBlocked, contracts.StatusInProgress} {
		if _, err := actions.MoveTicket(ctx, ticket.ID, status, ticket.Assignee, "withdraw"); apperr.CodeOf(err) != apperr.CodeConflict || !strings.Contains(err.Error(), "ticket reject") {
			t.Fatalf("pending move to %s: %v", status, err)
		}
	}
	for _, reviewer := range []contracts.Actor{"agent:second", ticket.Reviewer} {
		changed, err := actions.MutateTrackedTicket(ctx, ticket.ID, "human:owner", "rotate", "edit reviewer", func(s *contracts.TicketSnapshot) error { s.Reviewer = reviewer; return nil })
		if err != nil || changed.Lease.Actor != "" {
			t.Fatalf("reassignment: %#v %v", changed, err)
		}
		gate, err := actions.Gates.LoadGate(ctx, requested.OpenGateIDs[0])
		if err != nil || gate.RequiredAgentID != string(reviewer) {
			t.Fatalf("gate reviewer: %#v %v", gate, err)
		}
	}
	for _, agent := range []string{"reviewer", "second"} {
		items, err := queries.AgentWakeups(ctx, agent)
		if err != nil || len(items) != 1 || items[0].Source != "review" || items[0].Metadata["gate_id"] != requested.OpenGateIDs[0] || items[0].Mode != AgentAutoModeNotify || items[0].State != AgentWakeupPending {
			t.Fatalf("review notifications %s: %#v %v", agent, items, err)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("review started a command: %v", err)
	}
	if _, err := actions.ClaimTicket(ctx, ticket.ID, ticket.Reviewer, "review again"); err != nil {
		t.Fatal(err)
	}
	rejected, err := actions.RejectTicket(ctx, ticket.ID, ticket.Reviewer, "more tests")
	if err != nil || rejected.Status != contracts.StatusInProgress || rejected.Lease.Actor != "" || len(rejected.OpenGateIDs) > 0 {
		t.Fatalf("reject did not return work: %#v %v", rejected, err)
	}
	if _, err := actions.ClaimTicket(ctx, ticket.ID, ticket.Assignee, "resume"); err != nil {
		t.Fatal(err)
	}
	if _, err := actions.RequestReview(ctx, ticket.ID, ticket.Assignee, "resubmit"); err != nil {
		t.Fatal(err)
	}
	if items, err := queries.AgentWakeups(ctx, "reviewer"); err != nil || len(items) != 2 {
		t.Fatalf("new gate should notify again: %#v %v", items, err)
	}
}

func TestReviewArchivePreservesDependencyOutcome(t *testing.T) {
	for _, status := range []contracts.Status{contracts.StatusDone, contracts.StatusCanceled} {
		t.Run(string(status), func(t *testing.T) {
			_, ctx, actions, queries, _, now := setupAgentWakeupTest(t)
			first := createWorkflowTicket(t, ctx, actions, testAgentWorkTicket("APP-1", "First", contracts.StatusInProgress, now))
			next := createWorkflowTicket(t, ctx, actions, testAgentWorkTicket("APP-2", "Next", contracts.StatusReady, now))
			if _, err := actions.LinkTickets(ctx, first.ID, next.ID, domain.LinkBlocks, "human:owner", "dependency"); err != nil {
				t.Fatal(err)
			}
			if status == contracts.StatusDone {
				if _, err := actions.CompleteTicket(ctx, first.ID, "human:owner", "finished"); err != nil {
					t.Fatal(err)
				}
			}
			archived, err := actions.DeleteTrackedTicket(ctx, first.ID, "human:owner", "archive")
			if err != nil || archived.Status != status || !archived.Archived {
				t.Fatalf("archive: %#v %v", archived, err)
			}
			column, category := contracts.StatusReady, QueueReadyForMe
			if status == contracts.StatusCanceled {
				column, category = contracts.StatusBlocked, QueueBlockedForMe
			}
			board, err := queries.Board(ctx, contracts.BoardQueryOptions{})
			if err != nil || len(board.Board.Columns[column]) != 1 || board.Board.Columns[column][0].ID != next.ID || len(board.Board.Columns[status]) != 0 {
				t.Fatalf("archive board: %#v %v", board, err)
			}
			queue, err := queries.Queue(ctx, "agent:builder-1")
			if err != nil || len(queue.Categories[category]) != 1 {
				t.Fatalf("queue: %#v %v", queue, err)
			}
			_, err = actions.MoveTicket(ctx, next.ID, contracts.StatusInProgress, "agent:builder-1", "begin")
			if (err == nil) != (status == contracts.StatusDone) {
				t.Fatalf("archived %s blocker: %v", status, err)
			}
		})
	}
}

func TestAutomationFailureDoesNotCancelIndependentRules(t *testing.T) {
	for _, badFirst := range []bool{true, false} {
		ctx, actions, _, projection, _, _ := setupAutomationTest(t)
		var warnings bytes.Buffer
		actions.Automation.Warnings = &warnings
		actionsByName := []contracts.AutomationAction{
			{Kind: contracts.AutomationActionMove, Status: contracts.StatusInProgress},
			{Kind: contracts.AutomationActionComment, Body: "independent"},
		}
		failed := "first"
		if !badFirst {
			actionsByName[0], actionsByName[1] = actionsByName[1], actionsByName[0]
			failed = "second"
		}
		for i, name := range []string{"first", "second"} {
			if err := actions.Automation.SaveRule(contracts.AutomationRule{Name: name, Enabled: true, Trigger: contracts.AutomationTrigger{EventTypes: []contracts.EventType{contracts.EventTicketCreated}}, Actions: []contracts.AutomationAction{actionsByName[i]}}); err != nil {
				t.Fatal(err)
			}
		}
		created := createWorkflowTicket(t, ctx, actions, testAgentWorkTicket("APP-2", "Trigger", contracts.StatusBacklog, actions.now()))
		history, err := projection.QueryHistory(ctx, created.ID)
		if err != nil || len(history) != 2 || history[1].Type != contracts.EventTicketCommented || history[1].Actor != "agent:automation" {
			t.Fatalf("expected one comment: %#v %v", history, err)
		}
		if !strings.Contains(warnings.String(), failed) || !strings.Contains(warnings.String(), "forbidden transition") || !strings.Contains(warnings.String(), created.ID) {
			t.Fatalf("missing warning: %q", warnings.String())
		}
	}
}

func TestWorkflowRejectsInvalidParentBeforeCreation(t *testing.T) {
	ctx, actions := newWorkflowReadinessActions(t)
	for _, parent := range []string{"APP-1", "APP-999"} {
		ticket := testAgentWorkTicket("", "bad parent", contracts.StatusBacklog, actions.now())
		ticket.Parent = parent
		if _, err := actions.CreateTrackedTicket(ctx, ticket, "human:owner", "invalid"); apperr.CodeOf(err) != apperr.CodeInvalidInput {
			t.Fatalf("parent %s accepted: %v", parent, err)
		}
	}
	history, err := actions.Events.StreamEvents(ctx, "APP", 0)
	if err != nil || len(history) != 0 {
		t.Fatalf("invalid creation wrote events: %v %v", history, err)
	}
	created := createWorkflowTicket(t, ctx, actions, testAgentWorkTicket("", "valid", contracts.StatusBacklog, actions.now()))
	if created.ID != "APP-1" {
		t.Fatalf("invalid creation consumed ID: %s", created.ID)
	}
}
