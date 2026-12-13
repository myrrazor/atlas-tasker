package cli

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/myrrazor/atlas-tasker/internal/apperr"
	"github.com/myrrazor/atlas-tasker/internal/service"
	"github.com/myrrazor/atlas-tasker/internal/slashcmd"
	mdstore "github.com/myrrazor/atlas-tasker/internal/storage/markdown"
)

func TestAgentWorkflowCommandsFollowReviewLifecycle(t *testing.T) {
	withTempWorkspace(t)
	must := func(args ...string) string {
		t.Helper()
		out, err := runCLI(t, args...)
		if err != nil {
			t.Fatalf("%v failed: %v\n%s", args, err, out)
		}
		return out
	}
	must("init", "--no-agents", "--no-backup")
	must("project", "create", "APP", "App")
	must("ticket", "create", "--project", "APP", "--type", "task", "--title", "test", "--status", "ready", "--assignee", "agent:builder", "--reviewer", "agent:reviewer", "--actor", "human:owner", "--reason", "create")
	must("ticket", "policy", "set", "APP-1", "--completion-mode", "dual_gate", "--actor", "human:owner", "--reason", "require approval")
	commands := func(actor, action string) []string {
		t.Helper()
		var result struct{ Payload service.AgentWorkView }
		raw := must("agent", "available", "--actor", actor, "--json")
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		entries := result.Payload.Available
		if action == "" && len(entries) == 0 {
			return nil
		}
		if len(entries) != 1 || entries[0].Action != action || len(entries[0].Suggested) == 0 {
			t.Fatalf("expected %q for %s, got %s", action, actor, raw)
		}
		return entries[0].Suggested
	}
	execute := func(suggestion string) {
		t.Helper()
		args, err := slashcmd.Parse("/" + strings.TrimPrefix(suggestion, "tracker "))
		if err != nil {
			t.Fatal(err)
		}
		must(args...)
	}
	commands("agent:reviewer", "")
	commands("human:owner", "")
	for _, suggestion := range commands("agent:builder", "start") {
		execute(suggestion)
	}
	for _, suggestion := range commands("agent:builder", "continue") {
		execute(suggestion)
	}
	submit := func() { must("ticket", "move", "APP-1", "in_review", "--actor", "agent:builder", "--reason", "submit") }
	submit()
	first := commands("agent:reviewer", "review")
	if len(first) != 2 {
		t.Fatalf("missing review actions: %v", first)
	}
	execute(first[1])
	submit()
	execute(commands("agent:reviewer", "review")[0])
	commands("agent:reviewer", "")
	owner := must("next", "--actor", "human:owner", "--json")
	if strings.Contains(owner, "needs_review") || !strings.Contains(owner, "awaiting_owner") {
		t.Fatalf("approved work: %s", owner)
	}
	execute(commands("human:owner", "complete")[0])
	for _, actor := range []string{"agent:builder", "agent:reviewer", "human:owner"} {
		commands(actor, "")
		for _, surface := range []string{"queue", "next"} {
			if raw := must(surface, "--actor", actor, "--json"); strings.Contains(raw, "APP-1") {
				t.Fatalf("completed work for %s: %s", actor, raw)
			}
		}
	}

	must("ticket", "create", "--project", "APP", "--type", "task", "--title", "another", "--status", "ready", "--actor", "human:owner", "--reason", "create")
	must("ticket", "claim", "APP-2", "--actor", "agent:builder", "--reason", "working")
	if raw := must("next", "--actor", "agent:other", "--json"); strings.Contains(raw, "ready_for_me") {
		t.Fatalf("leased work for someone else: %s", raw)
	}
	commands("agent:other", "")
}

func TestDoctorReportsExistingInvalidRelationshipsWithoutChangingTickets(t *testing.T) {
	withTempWorkspace(t)
	for _, args := range [][]string{{"init", "--no-agents", "--no-backup"}, {"project", "create", "APP", "App"}, {"ticket", "create", "--project", "APP", "--type", "task", "--title", "legacy", "--actor", "human:owner", "--reason", "fixture"}} {
		if _, err := runCLI(t, args...); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	store := mdstore.TicketStore{RootDir: root}
	ticket, err := store.GetTicket(context.Background(), "APP-1")
	if err != nil {
		t.Fatal(err)
	}
	ticket.Parent = "APP-99"
	if err := store.UpdateTicket(context.Background(), ticket); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"doctor"}, {"doctor", "--repair"}} {
		if _, err := runCLI(t, args...); apperr.CodeOf(err) != apperr.CodeRepairNeeded || !strings.Contains(err.Error(), "APP-99") {
			t.Fatalf("invalid parent: %v", err)
		}
	}
	if got, err := store.GetTicket(context.Background(), ticket.ID); err != nil || got.Parent != ticket.Parent {
		t.Fatalf("doctor changed parent: %q %v", got.Parent, err)
	}
}
