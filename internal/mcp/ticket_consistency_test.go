package mcp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/myrrazor/atlas-tasker/internal/apperr"
	"github.com/myrrazor/atlas-tasker/internal/contracts"
	"github.com/myrrazor/atlas-tasker/internal/service"
	"github.com/myrrazor/atlas-tasker/internal/storage"
)

func seededTicketServer(t *testing.T) *Server {
	t.Helper()
	root, now := seedWorkspace(t)
	ws, err := OpenWorkspace(root, nil, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ws.Close)
	return NewServer(ws, Options{Profile: ProfileWorkflow})
}

func ticketToolResult(t *testing.T, s *Server, name string, args map[string]any) map[string]any {
	t.Helper()
	result, err := s.CallTool(t.Context(), name, args)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	raw, err := json.Marshal(result)
	if err != nil || len(raw) > s.Options.MaxResultBytes {
		t.Fatalf("%s: result has %d bytes, err %v", name, len(raw), err)
	}
	return result
}

func TestBulkReceiptSurvivesResultCap(t *testing.T) {
	s := seededTicketServer(t)
	var ids []string
	for i := range 13 {
		created := ticketToolResult(t, s, "atlas.ticket.create", map[string]any{
			"project": "APP", "title": fmt.Sprintf("Large %d", i), "type": "task", "description": strings.Repeat("x", 11000),
			"actor": "human:owner", "reason": "seed",
		})
		ids = append(ids, payloadTicketID(t, created))
	}
	args := map[string]any{"kind": "assign", "assignee": "human:alex", "actor": "human:owner",
		"reason": "batch", "ticket_ids": append(ids, "APP-999"), "confirm": true}
	result := ticketToolResult(t, s, "atlas.ticket.bulk", args)
	payload := mustPayload[map[string]any](t, result)
	summary, ok := payload["summary"].(service.BulkSummary)
	if !ok || summary.Total != 14 || summary.Succeeded != 13 || summary.Failed != 1 || payload["truncated"] != true {
		t.Fatalf("missing receipt: %#v", payload)
	}
	failures := payload["results"].([]service.BulkTicketResult)
	if len(failures) != 1 || failures[0].TicketID != "APP-999" || failures[0].Code == "" || failures[0].Error == "" {
		t.Fatalf("wrong failures: %#v", failures)
	}
	for _, id := range ids {
		ticket, err := s.Workspace.Queries.Tickets.GetTicket(t.Context(), id)
		if err != nil || ticket.Assignee != "human:alex" {
			t.Fatalf("%s was not assigned: %v", id, err)
		}
	}
	// If even a receipt would not fit, reject the call before making changes.
	s.Options.MaxResultBytes = 512
	args["assignee"] = "human:tom"
	if _, err := s.CallTool(t.Context(), "atlas.ticket.bulk", args); apperr.CodeOf(err) != apperr.CodeInvalidInput {
		t.Fatalf("expected rejection before applying the batch: %v", err)
	}
	ticket, err := s.Workspace.Queries.Tickets.GetTicket(t.Context(), ids[0])
	if err != nil || ticket.Assignee != "human:alex" {
		t.Fatalf("rejected bulk changed ticket: %v", err)
	}
}

func TestLargeTicketDetailAndHistoryRemainReadable(t *testing.T) {
	s := seededTicketServer(t)
	s.Options.MaxResultBytes = 8000
	for i := range 8 {
		ticketToolResult(t, s, "atlas.ticket.comment", map[string]any{
			"ticket_id": "APP-1", "body": fmt.Sprintf("%d: %s", i, strings.Repeat("x", 1800)),
			"actor": "human:owner", "reason": "progress",
		})
	}
	for _, tool := range []string{"atlas.ticket.view", "atlas.ticket.inspect"} {
		raw := ticketToolResult(t, s, tool, map[string]any{"ticket_id": "APP-1"})
		detail := mustPayload[map[string]any](t, raw)
		if detail["ticket"] == nil || detail["history_total"] != 9 || !strings.Contains(fmt.Sprint(detail["hint"]), "atlas.ticket.history") {
			t.Fatalf("%s missing ticket or history link: %#v", tool, detail)
		}
	}
	args := map[string]any{"ticket_id": "APP-1"}
	var previous int64
	count := 0
	for {
		raw := ticketToolResult(t, s, "atlas.ticket.history", args)
		payload := mustPayload[map[string]any](t, raw)
		history := payload["history"].(service.HistoryView)
		if len(history.Events) == 0 || payload["total"] != 9 {
			t.Fatalf("missing history: %#v", payload)
		}
		for _, event := range history.Events {
			if event.EventID <= previous || event.Payload == nil {
				t.Fatalf("missing or duplicate event: %#v", event)
			}
			previous = event.EventID
			count++
		}
		if payload["next_cursor"] == "" {
			break
		}
		args["cursor"] = payload["next_cursor"]
	}
	if count != 9 {
		t.Fatalf("got %d events, want 9", count)
	}
}

func TestActivityScopeBeforePaging(t *testing.T) {
	s := seededTicketServer(t)
	ticketToolResult(t, s, "atlas.project.create", map[string]any{"key": "OPS", "name": "Ops"})
	for range 21 {
		ticketToolResult(t, s, "atlas.ticket.comment", map[string]any{"ticket_id": "APP-1", "body": "working", "actor": "human:owner", "reason": "update"})
	}
	ticketToolResult(t, s, "atlas.ticket.create", map[string]any{"project": "OPS", "title": "Unrelated", "type": "task", "actor": "human:owner", "reason": "seed"})
	args := map[string]any{"project": "app", "limit": 1}
	for i := 23; i > 0; i-- {
		response := ticketToolResult(t, s, "atlas.activity", args)
		page := mustPayload[pageResult](t, response)
		events := page.Items.([]contracts.Event)
		if page.Total != 23 || len(events) != 1 || events[0].Project != "APP" || events[0].EventID != int64(i) || (page.NextCursor == "") != (i == 1) {
			t.Fatalf("bad page for event %d: %#v", i, page)
		}
		args["cursor"] = page.NextCursor
	}
}

func TestAttentionScopesBeforeLimit(t *testing.T) {
	t.Setenv("TRACKER_ACTOR", "human:owner")
	outside := t.TempDir()
	machine := testGlobalMachine(t, outside)
	s := NewGlobalServer(machine, Options{Profile: ProfileWorkflow})
	for _, dir := range []string{"a", "b"} {
		id := initRegisteredWorkspace(t, machine, filepath.Join(outside, dir))
		ticketToolResult(t, s, "atlas.project.create", map[string]any{"workspace_id": id, "key": "APP", "name": "App"})
		for i := range 2 {
			ticketToolResult(t, s, "atlas.ticket.create", map[string]any{"workspace_id": id, "project": "APP", "title": fmt.Sprintf("%s-%d", dir, i),
				"type": "task", "status": "ready", "assignee": "human:owner", "actor": "human:owner", "reason": "seed"})
		}
	}
	all := mustPayload[map[string]any](t, ticketToolResult(t, s, "atlas.attention", nil))
	items := all["items"].([]map[string]any)
	if len(items) != 4 {
		t.Fatalf("expected both workspaces: %#v", all)
	}
	id := items[3]["workspace_id"]
	args := map[string]any{"workspace_id": id, "limit": 1}
	for i := 2; i < 4; i++ {
		page := mustPayload[map[string]any](t, ticketToolResult(t, s, "atlas.attention", args))
		rows := page["items"].([]map[string]any)
		if page["total"] != 2 || len(rows) != 1 || rows[0]["workspace_id"] != id || rows[0]["ticket_id"] != items[i]["ticket_id"] {
			t.Fatalf("lost requested workspace: %#v", page)
		}
		args["cursor"] = page["next_cursor"]
	}
}

func TestStatusAndSearchAgreeWithBoardAndCLI(t *testing.T) {
	s := seededTicketServer(t)
	args := map[string]any{"project": "app", "limit": 1}
	first := mustPayload[statusPayload](t, ticketToolResult(t, s, "atlas.status", args))
	if first.Project != "APP" || first.CountsByStatus["ready"] != 2 || first.Board.ShownCards != 1 || len(first.Ready) != 1 {
		t.Fatalf("status: %#v", first)
	}
	args["cursor_by_status"] = first.Pagination["board"].(map[string]any)["next_cursor_by_status"]
	second := mustPayload[statusPayload](t, ticketToolResult(t, s, "atlas.status", args))
	if len(second.Ready) != 1 || second.Ready[0].ID == first.Ready[0].ID || second.Board.TotalCards != 2 || second.Board.ShownCards != 1 {
		t.Fatalf("status page 2: %#v", second)
	}
	page := mustPayload[pageResult](t, ticketToolResult(t, s, "atlas.search", map[string]any{"query": "APP-1"}))
	if page.Total != 1 || page.Items.([]contracts.TicketSnapshot)[0].ID != "APP-1" {
		t.Fatalf("simple search: %#v", page)
	}
	if _, err := s.CallTool(t.Context(), "atlas.search", map[string]any{"query": "typo=APP"}); apperr.CodeOf(err) != apperr.CodeInvalidInput {
		t.Fatalf("bad query error: %v", err)
	}
}

func TestTicketCreateResolvesTemplateDefaultsAndOverrides(t *testing.T) {
	s := seededTicketServer(t)
	dir := filepath.Join(storage.TrackerDir(s.Workspace.Root), "templates")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := "---\ntype: bug\nlabels: [regression]\nreviewer: human:lee\ncompletion_mode: review_gate\nblueprint: fix\nskill_hint: tests\n---\n## Description\nReproduce\n## Acceptance Criteria\n- Covered\n"
	if err := os.WriteFile(filepath.Join(dir, "test.md"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"project": "APP", "title": "Apply defaults", "template": "test", "actor": "human:owner", "reason": "seed"}
	result := mustPayload[map[string]any](t, ticketToolResult(t, s, "atlas.ticket.create", args))
	created := result["ticket"].(contracts.TicketSnapshot)
	if created.Type != "bug" || created.Reviewer != "human:lee" || created.Blueprint != "fix" || created.SkillHint != "tests" ||
		created.Policy.CompletionMode != "review_gate" || created.Description != "Reproduce" || !slices.Equal(created.AcceptanceCriteria, []string{"Covered"}) || !slices.Equal(created.Labels, []string{"regression"}) {
		t.Fatalf("template values missing: %#v", created)
	}
	args["type"], args["reviewer"], args["labels"] = "task", "human:terry", []string{"override"}
	args["description"], args["acceptance"] = "Specified", []string{"Pass"}
	result = mustPayload[map[string]any](t, ticketToolResult(t, s, "atlas.ticket.create", args))
	created = result["ticket"].(contracts.TicketSnapshot)
	if created.Type != "task" || created.Reviewer != "human:terry" || created.Description != "Specified" ||
		!slices.Equal(created.Labels, []string{"override"}) || !slices.Equal(created.AcceptanceCriteria, []string{"Pass"}) {
		t.Fatalf("template overrode explicit fields: %#v", created)
	}
	args["template"] = "missing"
	result = mustPayload[map[string]any](t, ticketToolResult(t, s, "atlas.ticket.create", args))
	if !strings.Contains(fmt.Sprint(result["warnings"]), "template_not_found") {
		t.Fatal("missing metadata-only warning")
	}
	delete(args, "type")
	if _, err := s.CallTool(t.Context(), "atlas.ticket.create", args); apperr.CodeOf(err) != apperr.CodeInvalidInput {
		t.Fatalf("expected missing template/type rejection, got: %v", err)
	}
}

func TestDependencyCycleIsConflictNotBusy(t *testing.T) {
	s := seededTicketServer(t)
	link := func(id, other string) error {
		t.Helper()
		_, err := s.CallTool(t.Context(), "atlas.ticket.link", map[string]any{
			"ticket_id": id, "other_id": other, "kind": "blocked_by", "actor": "human:owner", "reason": "dependency",
		})
		return err
	}
	if err := link("APP-2", "APP-1"); err != nil {
		t.Fatal(err)
	}
	err := link("APP-1", "APP-2")
	if apperr.CodeOf(err) != apperr.CodeConflict || apperr.ExitCode(err) != 4 {
		t.Fatalf("code=%s exit=%d err=%v", apperr.CodeOf(err), apperr.ExitCode(err), err)
	}
	_, env := redactCallToolError(err, false)
	raw, marshalErr := json.Marshal(env)
	if marshalErr != nil || !strings.Contains(string(raw), `"code":"conflict"`) || strings.Contains(string(raw), `"busy"`) || strings.Contains(string(raw), `"exit":6`) {
		t.Fatalf("envelope %s err %v", raw, marshalErr)
	}
}
