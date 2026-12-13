package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/myrrazor/atlas-tasker/internal/contracts"
)

func storageWorkspace(t *testing.T) func(...string) string {
	t.Helper()
	withTempWorkspace(t)
	t.Setenv("TRACKER_ACTOR", "human:owner")
	must := func(args ...string) string {
		t.Helper()
		out, err := runCLI(t, args...)
		if err != nil {
			t.Fatalf("%s: %v, %s", args[0], err, out)
		}
		return out
	}
	must("init", "--no-agents", "--no-backup")
	must("project", "create", "APP", "App")
	must("ticket", "create", "--project", "APP", "--type", "task", "--title", "First", "--labels", "real_data", "--actor", "human:owner", "--reason", "test")
	return must
}

func TestLargeCommentAndReservedHeadingsSurviveEditAndRepair(t *testing.T) {
	must := storageWorkspace(t)
	body := "Step one\n\n## Notes\nRetain this detail\n```md\n# Summary\n## Description\n## Acceptance Criteria\n```"
	must("ticket", "edit", "APP-1", "--description", strings.ReplaceAll(body, "\n", "\r\n"), "--reason", "test")
	must("doctor")
	comment := strings.Repeat("Example build output\n", 3400) + "Finished"
	must("ticket", "comment", "APP-1", "--body", comment, "--reason", "test")
	must("ticket", "comment", "APP-1", "--body", "Follow up", "--reason", "test")
	must("ticket", "priority", "APP-1", "critical", "--reason", "test")
	must("reindex")
	must("doctor", "--repair")
	var detail struct {
		Ticket   contracts.TicketSnapshot
		Comments []string
	}
	if err := json.Unmarshal([]byte(must("ticket", "view", "APP-1", "--json")), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Ticket.Description != body || detail.Ticket.Priority != "critical" || !strings.Contains(strings.Join(detail.Comments, ""), comment) {
		t.Fatal("ticket content changed during edit or recovery")
	}
}

func TestInvalidTicketEditNeverWrites(t *testing.T) {
	must := storageWorkspace(t)
	must("schedule", "set", "APP-1", "--runner", "human:alex", "--at", "2099-01-01T00:00:00Z", "--reason", "test")
	const path = "projects/APP/tickets/APP-1.md"
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	history := must("ticket", "history", "APP-1", "--json")
	for _, field := range []string{"--title", "--assignee"} {
		if _, err := runCLI(t, "ticket", "edit", "APP-1", field, "", "--actor", "human:owner", "--reason", "invalid"); err == nil || !strings.Contains(err.Error(), "APP-1") {
			t.Fatalf("%s: %v", field, err)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || string(before) != string(after) || history != must("ticket", "history", "APP-1", "--json") {
		t.Fatal("invalid edit changed markdown or history")
	}
	must("ticket", "priority", "APP-1", "critical", "--reason", "valid")
	must("reindex")
	must("doctor")
	if !strings.Contains(must("ticket", "view", "APP-1", "--json"), `"priority": "critical"`) {
		t.Fatal("valid update failed")
	}
	// Simulate a previous restore replacing the log without its Markdown.
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := runCLI(t, "doctor"); err == nil || !strings.Contains(err.Error(), "APP-1") {
		t.Fatalf("missed divergent projection: %v", err)
	}
}

func TestExportIntoInitializedWorkspacePreservesDestinationConfig(t *testing.T) {
	must := storageWorkspace(t)
	var export struct {
		Payload struct{ Bundle contracts.ExportBundle }
	}
	if err := json.Unmarshal([]byte(must("export", "create", "--reason", "copy", "--json")), &export); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	must("init", "--no-agents", "--no-backup")
	must("config", "set", "actor.default", "human:destination")
	const path = ".tracker/config.toml"
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var preview struct {
		Payload struct{ Job contracts.ImportJob }
	}
	out := must("import", "preview", export.Payload.Bundle.ArtifactPath, "--reason", "preview", "--json")
	if err := json.Unmarshal([]byte(out), &preview); err != nil || !strings.Contains(out, "atlas_bundle_destination_config_preserved") {
		t.Fatalf("preview: %v %s", err, out)
	}
	must("import", "apply", preview.Payload.Job.JobID, "--reason", "apply")
	must("ticket", "view", "APP-1")
	after, err := os.ReadFile(path)
	if err != nil || string(before) != string(after) {
		t.Fatal("import replaced destination settings")
	}
}

func TestExactLabelBulkPreview(t *testing.T) {
	must := storageWorkspace(t)
	must("ticket", "create", "--project", "APP", "--type", "task", "--title", "Second", "--labels", "real-data", "--reason", "test")
	must("views", "save", "matching", "--kind", "search", "--query", "label=real_data")
	for _, out := range []string{must("search", "label=real_data", "--json"), must("bulk", "move", "ready", "--view", "matching", "--dry-run", "--json")} {
		if !strings.Contains(out, "APP-1") || strings.Contains(out, "APP-2") {
			t.Fatalf("unexpected label match: %s", out)
		}
	}
}
