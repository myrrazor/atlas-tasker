package cli

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/myrrazor/atlas-tasker/internal/service"
)

func TestSavedViewBulkScope(t *testing.T) {
	withTempWorkspace(t)
	t.Setenv("TRACKER_ACTOR", "")
	must := func(out any, args ...string) {
		t.Helper()
		raw, err := runCLI(t, append(args, "--json")...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if out != nil {
			if err := json.Unmarshal([]byte(raw), out); err != nil {
				t.Fatalf("%v: %v", args, err)
			}
		}
	}
	must(nil, "init", "--no-agents", "--no-backup")
	must(nil, "project", "create", "APP", "App")
	must(nil, "project", "create", "OPS", "Ops")
	for _, item := range []struct{ project, assignee, status, kind string }{
		{"APP", "human:one", "ready", "task"},
		{"APP", "human:two", "ready", "task"},
		{"APP", "human:one", "backlog", "task"},
		{"APP", "human:one", "ready", "bug"},
		{"OPS", "human:one", "ready", "task"},
	} {
		must(nil, "ticket", "create", "--project", item.project, "--title", "Item", "--type", item.kind, "--assignee", item.assignee, "--status", item.status, "--actor", "human:owner", "--reason", "seed")
	}
	must(nil, "views", "save", "tasks", "--kind", "search", "--query", "status=ready", "--project", "APP", "--assignee", "human:one", "--type", "task")
	for _, kind := range []string{"queue", "next"} {
		must(nil, "views", "save", kind, "--kind", kind, "--project", "APP", "--type", "task", "--queue-category", "ready_for_me")
	}
	check := func(name string, flags ...string) {
		t.Helper()
		var view service.SavedViewResult
		must(&view, append([]string{"views", "run", name}, flags...)...)
		want := []string{"APP-1"}
		if ids := savedViewTicketIDs(view); !slices.Equal(ids, want) {
			t.Fatalf("%s selected %v, want %v", name, ids, want)
		}
		var preview service.BulkOperationResult
		must(&preview, append([]string{"bulk", "assign", "human:owner", "--view", name, "--dry-run", "--reason", "preview"}, flags...)...)
		if !slices.Equal(preview.Preview.TicketIDs, want) {
			t.Fatalf("%s bulk preview selected %v", name, preview.Preview.TicketIDs)
		}
		var dispatch struct {
			Payload struct{ Items []bulkDispatchEntry }
		}
		must(&dispatch, append([]string{"dispatch", "bulk", "--view", name, "--dry-run", "--reason", "preview"}, flags...)...)
		if items := dispatch.Payload.Items; len(items) != 1 || items[0].TicketID != "APP-1" {
			t.Fatalf("%s dispatch preview selected %#v", name, items)
		}
	}
	check("queue", "--actor", "human:one")
	t.Setenv("TRACKER_ACTOR", "human:two")
	for _, name := range []string{"queue", "next", "tasks"} {
		check(name, "--actor", "human:one")
	}
	must(nil, "views", "save", "pinned", "--kind", "queue", "--project", "APP", "--type", "task", "--queue-category", "ready_for_me", "--actor", "human:one")
	check("pinned")
	var applied service.BulkOperationResult
	must(&applied, "bulk", "assign", "human:owner", "--view", "queue", "--yes", "--actor", "human:one", "--reason", "assign scoped work")
	if applied.Summary.Succeeded != 1 || len(applied.Results) != 1 || applied.Results[0].TicketID != "APP-1" {
		t.Fatalf("unexpected application: %+v", applied)
	}
	for _, flags := range [][]string{
		{"--kind", "search", "--query", "status=ready", "--column", "ready"},
		{"--kind", "board", "--queue-category", "ready_for_me"},
		{"--kind", "next", "--column", "backlog"},
	} {
		if _, err := runCLI(t, append([]string{"views", "save", "invalid"}, flags...)...); err == nil {
			t.Fatalf("saved unsupported filters %v", flags)
		}
	}
}
