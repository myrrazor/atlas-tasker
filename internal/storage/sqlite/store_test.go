package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/myrrazor/atlas-tasker/internal/contracts"
	"github.com/myrrazor/atlas-tasker/internal/storage"
	eventstore "github.com/myrrazor/atlas-tasker/internal/storage/events"
	mdstore "github.com/myrrazor/atlas-tasker/internal/storage/markdown"
)

func TestApplyEventQueryHistoryBoardAndSearch(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()

	projectStore := mdstore.ProjectStore{RootDir: root}
	if err := projectStore.CreateProject(ctx, contracts.Project{
		Key:       "APP",
		Name:      "App Project",
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("create project: %v", err)
	}
	if err := projectStore.CreateProject(ctx, contracts.Project{
		Key:       "OPS",
		Name:      "Ops Project",
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("create ops project: %v", err)
	}

	now := time.Date(2026, 3, 22, 16, 0, 0, 0, time.UTC)
	ticketStore := mdstore.TicketStore{RootDir: root, Clock: func() time.Time { return now }}
	eventsLog := &eventstore.Log{RootDir: root}
	sqlitePath := filepath.Join(storage.TrackerDir(root), "index.sqlite")
	store, err := Open(sqlitePath, ticketStore, eventsLog)
	if err != nil {
		t.Fatalf("open sqlite store: %v", err)
	}
	defer store.Close()

	ticket := contracts.TicketSnapshot{
		ID:            "APP-1",
		Project:       "APP",
		Title:         "Build parser",
		Type:          contracts.TicketTypeTask,
		Status:        contracts.StatusReady,
		Priority:      contracts.PriorityHigh,
		Labels:        []string{"cli", "real-data", "progress-50", "with_underscore", "100%"},
		Assignee:      contracts.Actor("agent:builder-1"),
		CreatedAt:     now,
		UpdatedAt:     now,
		SchemaVersion: contracts.CurrentSchemaVersion,
		Summary:       "Parser summary",
		Description:   "CLI parser implementation",
		Schedule: &contracts.TicketSchedule{
			At:        now.Add(90 * time.Minute),
			CreatedAt: now,
			CreatedBy: contracts.Actor("human:owner"),
		},
	}
	if err := ticketStore.CreateTicket(ctx, ticket); err != nil {
		t.Fatalf("create ticket markdown: %v", err)
	}

	event := contracts.Event{
		EventID:       1,
		Timestamp:     now,
		Actor:         contracts.Actor("human:owner"),
		Type:          contracts.EventTicketCreated,
		Project:       "APP",
		TicketID:      "APP-1",
		Payload:       ticket,
		SchemaVersion: contracts.CurrentSchemaVersion,
	}
	if err := eventsLog.AppendEvent(ctx, event); err != nil {
		t.Fatalf("append source event: %v", err)
	}
	if err := store.ApplyEvent(ctx, event); err != nil {
		t.Fatalf("apply projection event: %v", err)
	}

	history, err := store.QueryHistory(ctx, "APP-1")
	if err != nil {
		t.Fatalf("query history: %v", err)
	}
	if len(history) != 1 || history[0].EventID != 1 {
		t.Fatalf("unexpected history: %#v", history)
	}

	board, err := store.QueryBoard(ctx, contracts.BoardQueryOptions{Project: "APP"})
	if err != nil {
		t.Fatalf("query board: %v", err)
	}
	if len(board.Columns[contracts.StatusReady]) != 1 {
		t.Fatalf("unexpected board projection: %#v", board.Columns)
	}

	search, err := store.QuerySearch(ctx, contracts.SearchQuery{Terms: []contracts.SearchTerm{{Kind: contracts.SearchTermTextLike, Value: "parser"}}})
	if err != nil {
		t.Fatalf("query search: %v", err)
	}
	if len(search) != 1 || search[0].ID != "APP-1" {
		t.Fatalf("unexpected search results: %#v", search)
	}
	for label, want := range map[string]int{"real_data": 0, "progress%": 0, "with_underscore": 1, "100%": 1, "CLI": 0} {
		got, err := store.QuerySearch(ctx, contracts.SearchQuery{Terms: []contracts.SearchTerm{{Kind: contracts.SearchTermLabel, Value: label}}})
		if err != nil || len(got) != want {
			t.Fatalf("label %q: got %d, want %d, err %v", label, len(got), want, err)
		}
	}
	projected, err := store.QueryTicket(ctx, ticket.ID)
	if err != nil {
		t.Fatalf("query ticket: %v", err)
	}
	if projected.Schedule == nil || !projected.Schedule.At.Equal(ticket.Schedule.At) || projected.Schedule.CreatedBy != ticket.Schedule.CreatedBy {
		t.Fatalf("schedule did not round trip through sqlite: %#v", projected.Schedule)
	}
}

func TestQueryBoardDerivesBlockedAndDoneColumns(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()

	projectStore := mdstore.ProjectStore{RootDir: root}
	if err := projectStore.CreateProject(ctx, contracts.Project{
		Key:       "APP",
		Name:      "App Project",
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("create project: %v", err)
	}

	now := time.Date(2026, 3, 22, 16, 30, 0, 0, time.UTC)
	ticketStore := mdstore.TicketStore{RootDir: root, Clock: func() time.Time { return now }}
	eventsLog := &eventstore.Log{RootDir: root}
	sqlitePath := filepath.Join(storage.TrackerDir(root), "index.sqlite")
	store, err := Open(sqlitePath, ticketStore, eventsLog)
	if err != nil {
		t.Fatalf("open sqlite store: %v", err)
	}
	defer store.Close()

	tickets := []contracts.TicketSnapshot{
		{
			ID:            "APP-1",
			Project:       "APP",
			Title:         "Blocked by link",
			Type:          contracts.TicketTypeBug,
			Status:        contracts.StatusBacklog,
			Priority:      contracts.PriorityHigh,
			BlockedBy:     []string{"APP-9"},
			CreatedAt:     now,
			UpdatedAt:     now,
			SchemaVersion: contracts.CurrentSchemaVersion,
		},
		{
			ID:            "APP-2",
			Project:       "APP",
			Title:         "Canceled work",
			Type:          contracts.TicketTypeTask,
			Status:        contracts.StatusCanceled,
			Priority:      contracts.PriorityLow,
			CreatedAt:     now,
			UpdatedAt:     now.Add(time.Minute),
			SchemaVersion: contracts.CurrentSchemaVersion,
		},
		{
			ID:            "OPS-1",
			Project:       "OPS",
			Title:         "Cross-project blocker is done",
			Type:          contracts.TicketTypeTask,
			Status:        contracts.StatusDone,
			Priority:      contracts.PriorityMedium,
			CreatedAt:     now,
			UpdatedAt:     now.Add(2 * time.Minute),
			SchemaVersion: contracts.CurrentSchemaVersion,
		},
		{
			ID:            "APP-3",
			Project:       "APP",
			Title:         "Depends on done external blocker",
			Type:          contracts.TicketTypeTask,
			Status:        contracts.StatusReady,
			Priority:      contracts.PriorityMedium,
			BlockedBy:     []string{"OPS-1"},
			CreatedAt:     now,
			UpdatedAt:     now.Add(3 * time.Minute),
			SchemaVersion: contracts.CurrentSchemaVersion,
		},
		{
			ID:            "APP-4",
			Project:       "APP",
			Title:         "Assigned backlog",
			Type:          contracts.TicketTypeTask,
			Status:        contracts.StatusBacklog,
			Priority:      contracts.PriorityMedium,
			Assignee:      contracts.Actor("agent:builder-1"),
			CreatedAt:     now,
			UpdatedAt:     now.Add(4 * time.Minute),
			SchemaVersion: contracts.CurrentSchemaVersion,
		},
	}

	for index, ticket := range tickets {
		if err := ticketStore.CreateTicket(ctx, ticket); err != nil {
			t.Fatalf("create ticket markdown: %v", err)
		}
		event := contracts.Event{
			EventID:       int64(index + 1),
			Timestamp:     ticket.UpdatedAt,
			Actor:         contracts.Actor("human:owner"),
			Type:          contracts.EventTicketCreated,
			Project:       ticket.Project,
			TicketID:      ticket.ID,
			Payload:       ticket,
			SchemaVersion: contracts.CurrentSchemaVersion,
		}
		if err := eventsLog.AppendEvent(ctx, event); err != nil {
			t.Fatalf("append event: %v", err)
		}
		if err := store.ApplyEvent(ctx, event); err != nil {
			t.Fatalf("apply event: %v", err)
		}
	}

	board, err := store.QueryBoard(ctx, contracts.BoardQueryOptions{Project: "APP"})
	if err != nil {
		t.Fatalf("query board: %v", err)
	}
	if len(board.Columns[contracts.StatusBlocked]) != 1 || board.Columns[contracts.StatusBlocked][0].ID != "APP-1" {
		t.Fatalf("expected APP-1 in blocked column, got %#v", board.Columns[contracts.StatusBlocked])
	}
	if len(board.Columns[contracts.StatusDone]) != 0 {
		t.Fatalf("expected done column to exclude canceled tickets, got %#v", board.Columns[contracts.StatusDone])
	}
	if len(board.Columns[contracts.StatusReady]) != 1 || board.Columns[contracts.StatusReady][0].ID != "APP-3" {
		t.Fatalf("expected cross-project done blocker to unblock APP-3, got %#v", board.Columns[contracts.StatusReady])
	}
	if len(board.Columns[contracts.StatusCanceled]) != 1 || board.Columns[contracts.StatusCanceled][0].ID != "APP-2" || board.Columns[contracts.StatusCanceled][0].Status != contracts.StatusCanceled {
		t.Fatalf("expected canceled ticket to preserve its own column and status, got %#v", board.Columns[contracts.StatusCanceled])
	}
	if len(board.Columns[contracts.StatusBacklog]) != 1 || board.Columns[contracts.StatusBacklog][0].ID != "APP-4" || board.Columns[contracts.StatusBacklog][0].Assignee != contracts.Actor("agent:builder-1") {
		t.Fatalf("expected assigned backlog ticket to stay visible with its assignee, got %#v", board.Columns[contracts.StatusBacklog])
	}
}

func TestApplyLinkEventKeepsWrappedSnapshotsMaterialized(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()

	projectStore := mdstore.ProjectStore{RootDir: root}
	if err := projectStore.CreateProject(ctx, contracts.Project{
		Key:       "APP",
		Name:      "App Project",
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("create project: %v", err)
	}

	now := time.Date(2026, 3, 22, 18, 0, 0, 0, time.UTC)
	ticketStore := mdstore.TicketStore{RootDir: root, Clock: func() time.Time { return now }}
	eventsLog := &eventstore.Log{RootDir: root}
	sqlitePath := filepath.Join(storage.TrackerDir(root), "index.sqlite")
	store, err := Open(sqlitePath, ticketStore, eventsLog)
	if err != nil {
		t.Fatalf("open sqlite store: %v", err)
	}
	defer store.Close()

	blocker := contracts.TicketSnapshot{
		ID:            "APP-2",
		Project:       "APP",
		Title:         "Task One",
		Type:          contracts.TicketTypeTask,
		Status:        contracts.StatusReady,
		Priority:      contracts.PriorityHigh,
		Blocks:        []string{"APP-4"},
		CreatedAt:     now,
		UpdatedAt:     now,
		SchemaVersion: contracts.CurrentSchemaVersion,
	}
	blocked := contracts.TicketSnapshot{
		ID:            "APP-4",
		Project:       "APP",
		Title:         "Bug",
		Type:          contracts.TicketTypeBug,
		Status:        contracts.StatusBacklog,
		Priority:      contracts.PriorityMedium,
		BlockedBy:     []string{"APP-2"},
		CreatedAt:     now,
		UpdatedAt:     now,
		SchemaVersion: contracts.CurrentSchemaVersion,
	}
	for _, ticket := range []contracts.TicketSnapshot{blocker, blocked} {
		if err := ticketStore.CreateTicket(ctx, ticket); err != nil {
			t.Fatalf("create ticket markdown: %v", err)
		}
	}

	event := contracts.Event{
		EventID:   1,
		Timestamp: now.Add(time.Minute),
		Actor:     contracts.Actor("human:owner"),
		Type:      contracts.EventTicketLinked,
		Project:   "APP",
		TicketID:  blocked.ID,
		Payload: map[string]any{
			"id":           blocked.ID,
			"other_id":     blocker.ID,
			"kind":         "blocked_by",
			"ticket":       blocked,
			"other_ticket": blocker,
		},
		SchemaVersion: contracts.CurrentSchemaVersion,
	}
	if err := store.ApplyEvent(ctx, event); err != nil {
		t.Fatalf("apply link event: %v", err)
	}

	board, err := store.QueryBoard(ctx, contracts.BoardQueryOptions{Project: "APP"})
	if err != nil {
		t.Fatalf("query board: %v", err)
	}
	if len(board.Columns[contracts.StatusBlocked]) != 1 || board.Columns[contracts.StatusBlocked][0].ID != "APP-4" {
		t.Fatalf("expected APP-4 in blocked column, got %#v", board.Columns[contracts.StatusBlocked])
	}
	if len(board.Columns[contracts.StatusReady]) != 1 || board.Columns[contracts.StatusReady][0].ID != "APP-2" {
		t.Fatalf("expected blocker to stay materialized, got %#v", board.Columns[contracts.StatusReady])
	}
}

func TestRebuildFromMarkdownAndEvents(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()

	projectStore := mdstore.ProjectStore{RootDir: root}
	if err := projectStore.CreateProject(ctx, contracts.Project{
		Key:       "APP",
		Name:      "App Project",
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("create project: %v", err)
	}

	now := time.Date(2026, 3, 22, 17, 0, 0, 0, time.UTC)
	ticketStore := mdstore.TicketStore{RootDir: root, Clock: func() time.Time { return now }}
	eventsLog := &eventstore.Log{RootDir: root}

	ticket := contracts.TicketSnapshot{
		ID:            "APP-2",
		Project:       "APP",
		Title:         "Rebuild me",
		Type:          contracts.TicketTypeBug,
		Status:        contracts.StatusBlocked,
		Priority:      contracts.PriorityCritical,
		CreatedAt:     now,
		UpdatedAt:     now,
		SchemaVersion: contracts.CurrentSchemaVersion,
		Description:   "Reindex projection test",
		Assignee:      contracts.Actor("human:owner"),
		Schedule: &contracts.TicketSchedule{
			At:        now.Add(24 * time.Hour),
			CreatedAt: now,
			CreatedBy: contracts.Actor("human:owner"),
		},
	}
	if err := ticketStore.CreateTicket(ctx, ticket); err != nil {
		t.Fatalf("create ticket markdown: %v", err)
	}

	event := contracts.Event{
		EventID:       1,
		Timestamp:     now,
		Actor:         contracts.Actor("agent:builder-1"),
		Type:          contracts.EventTicketCreated,
		Project:       "APP",
		TicketID:      "APP-2",
		Payload:       ticket,
		SchemaVersion: contracts.CurrentSchemaVersion,
	}
	if err := eventsLog.AppendEvent(ctx, event); err != nil {
		t.Fatalf("append event: %v", err)
	}

	sqlitePath := filepath.Join(storage.TrackerDir(root), "index.sqlite")
	store, err := Open(sqlitePath, ticketStore, eventsLog)
	if err != nil {
		t.Fatalf("open sqlite store: %v", err)
	}
	defer store.Close()

	if err := store.Rebuild(ctx, "APP"); err != nil {
		t.Fatalf("rebuild failed: %v", err)
	}

	board, err := store.QueryBoard(ctx, contracts.BoardQueryOptions{Project: "APP"})
	if err != nil {
		t.Fatalf("query board: %v", err)
	}
	if len(board.Columns[contracts.StatusBlocked]) != 1 {
		t.Fatalf("rebuild board mismatch: %#v", board.Columns)
	}
	if got := board.Columns[contracts.StatusBlocked][0].Schedule; got == nil || !got.At.Equal(ticket.Schedule.At) {
		t.Fatalf("rebuild lost schedule: %#v", got)
	}

	history, err := store.QueryHistory(ctx, "APP-2")
	if err != nil {
		t.Fatalf("query history: %v", err)
	}
	if len(history) != 1 {
		t.Fatalf("rebuild history mismatch: %#v", history)
	}
}

func TestRebuildRequiresSources(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	sqlitePath := filepath.Join(storage.TrackerDir(root), "index.sqlite")
	store, err := Open(sqlitePath, nil, nil)
	if err != nil {
		t.Fatalf("open sqlite store: %v", err)
	}
	defer store.Close()

	if err := store.Rebuild(ctx, ""); err == nil {
		t.Fatal("expected rebuild to fail without sources")
	}
}

func TestQueryCommentCountsAcrossChunks(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	now := time.Date(2026, 7, 3, 12, 0, 0, 0, time.UTC)
	tickets := mdstore.TicketStore{RootDir: root, Clock: func() time.Time { return now }}
	events := &eventstore.Log{RootDir: root}
	store, err := Open(filepath.Join(storage.TrackerDir(root), "index.sqlite"), tickets, events)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	seed := []struct {
		ticket string
		n      int
	}{{"WEB-1", 2}, {"WEB-950", 1}, {"WEB-2400", 3}}
	eventID := int64(0)
	for _, s := range seed {
		for i := 0; i < s.n; i++ {
			eventID++
			event := contracts.Event{
				EventID:       eventID,
				Timestamp:     now,
				Actor:         contracts.Actor("human:owner"),
				Type:          contracts.EventTicketCommented,
				Project:       "WEB",
				TicketID:      s.ticket,
				Payload:       map[string]any{"body": "note"},
				SchemaVersion: contracts.CurrentSchemaVersion,
			}
			if err := store.ApplyEvent(ctx, event); err != nil {
				t.Fatalf("apply event: %v", err)
			}
		}
	}
	// 2500 ids forces multiple IN-clause chunks; most ids simply have no rows
	ids := make([]string, 0, 2500)
	for i := 1; i <= 2500; i++ {
		ids = append(ids, fmt.Sprintf("WEB-%d", i))
	}
	counts, err := store.QueryCommentCounts(ctx, ids)
	if err != nil {
		t.Fatalf("query comment counts: %v", err)
	}
	if counts["WEB-1"] != 2 || counts["WEB-950"] != 1 || counts["WEB-2400"] != 3 {
		t.Fatalf("unexpected counts: %#v", counts)
	}
	if len(counts) != 3 {
		t.Fatalf("expected only commented tickets in result, got %d entries", len(counts))
	}
}

func TestReplayReportsInvalidStoredSnapshotBeforeNewerValidEdit(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	tickets := mdstore.TicketStore{RootDir: root}
	events := &eventstore.Log{RootDir: root}
	store, err := Open(filepath.Join(storage.TrackerDir(root), "index.sqlite"), tickets, events)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	event := seedTicket(t, root, tickets, events, "APP-1", 1, time.Now().UTC())
	if err := store.ApplyEvent(ctx, event); err != nil {
		t.Fatal(err)
	}
	invalid := event.Payload.(contracts.TicketSnapshot)
	invalid.Title = ""
	event.Type, event.EventID, event.Payload = contracts.EventTicketUpdated, 2, invalid
	if err := events.AppendEvent(ctx, event); err != nil {
		t.Fatal(err)
	}
	invalid.Title = "Valid again"
	event.EventID, event.Payload = 3, invalid
	if err := events.AppendEvent(ctx, event); err != nil {
		t.Fatal(err)
	}
	if err := store.Rebuild(ctx, ""); err == nil || !strings.Contains(err.Error(), "APP-1 in APP event 2") || !strings.Contains(err.Error(), "title") {
		t.Fatalf("missing replay diagnostic: %v", err)
	}
	if ticket, err := store.QueryTicket(ctx, "APP-1"); err != nil || ticket.Title != "Ticket APP-1" {
		t.Fatalf("expected failed rebuild to preserve the old projection, got %q, %v", ticket.Title, err)
	}
}
