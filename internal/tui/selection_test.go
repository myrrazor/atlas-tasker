package tui

import (
	"context"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/myrrazor/atlas-tasker/internal/apperr"
	"github.com/myrrazor/atlas-tasker/internal/contracts"
)

func selectionModel(t *testing.T, secondStatus contracts.Status) model {
	t.Helper()
	m, err := newModel(seededTUIWorkspace(t), "human:owner")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.close)
	if secondStatus != "" {
		now := m.now()
		_, err := m.actions.CreateTrackedTicket(context.Background(), contracts.TicketSnapshot{
			Project: "APP", Title: "Second", Summary: "Second", Type: contracts.TicketTypeTask,
			Status: secondStatus, Priority: contracts.PriorityHigh, CreatedAt: now, UpdatedAt: now,
			SchemaVersion: contracts.CurrentSchemaVersion,
		}, "human:owner", "seed")
		if err != nil {
			t.Fatal(err)
		}
	}
	return applyLoad(t, m, m.refresh()())
}

func pressKey(m *model, key tea.KeyType) tea.Cmd {
	updated, cmd := m.Update(tea.KeyMsg{Type: key})
	*m = updated.(model)
	return cmd
}

func typeText(m *model, s string) tea.Cmd {
	var cmd tea.Cmd
	for _, ch := range s {
		var updated tea.Model
		updated, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{ch}})
		*m = updated.(model)
	}
	return cmd
}

func TestDetailActionsUseVisibleTicket(t *testing.T) {
	for _, viaTab := range []bool{true, false} {
		m := selectionModel(t, contracts.StatusReady)
		typeText(&m, "j")
		want := m.selectedTicketID()
		if want != "APP-2" {
			t.Fatalf("expected second ticket, got %q", want)
		}
		var cmd tea.Cmd
		if viaTab {
			pressKey(&m, tea.KeyTab)
			cmd = pressKey(&m, tea.KeyTab)
		} else {
			cmd = pressKey(&m, tea.KeyEnter)
		}
		if m.selectedTicketID() != "" || m.currentBulkTicketIDs() != nil {
			t.Fatal("actions must be disabled while loading Detail")
		}
		m = applyLoad(t, m, cmd())
		if m.screen != screenDetail || m.detail.Ticket.ID != want || m.selectedTicketID() != want || !strings.Contains(m.bodyView(), want) {
			t.Fatalf("detail mismatch: %s", m.bodyView())
		}
		typeText(&m, "m")
		typeText(&m, "in_progress")
		m = applyLoad(t, m, pressKey(&m, tea.KeyEnter)())
		for id, status := range map[string]contracts.Status{"APP-1": contracts.StatusReady, "APP-2": contracts.StatusInProgress} {
			ticket, err := m.actions.Tickets.GetTicket(context.Background(), id)
			if err != nil || ticket.Status != status {
				t.Fatalf("%s is %s, want %s: %v", id, ticket.Status, status, err)
			}
		}
	}
}

func TestSearchConsumesShortcutsAndClearsSelection(t *testing.T) {
	m := selectionModel(t, "")
	pressKey(&m, tea.KeyTab)
	cmd := pressKey(&m, tea.KeyTab)
	if cmd != nil {
		m = applyLoad(t, m, cmd())
	}
	pressKey(&m, tea.KeyTab)
	const query = "csqmnvpdy?"
	typeText(&m, query)
	if !m.search.Focused() || m.search.Value() != query || m.dialog.active() || m.showHelp {
		t.Fatalf("search lost keystrokes: %q", m.search.Value())
	}
	cmd = pressKey(&m, tea.KeyEnter)
	m = applyLoad(t, m, cmd())
	if m.selectedID != "" || m.selectedTicketID() != "" || len(m.searchHits) != 0 {
		t.Fatalf("stale search selection: %q", m.selectedID)
	}
	if typeText(&m, "c") != nil || typeText(&m, "s") != nil || m.dialog.active() {
		t.Fatal("empty results allowed hidden actions")
	}
	history, err := m.queries.History(context.Background(), "APP-1")
	if err != nil || len(history.Events) != 1 {
		t.Fatalf("unexpected writes: %v %v", history, err)
	}
}

func TestSavedQueueBulkUsesDisplayedRowsThroughRefresh(t *testing.T) {
	m := selectionModel(t, contracts.StatusBacklog)
	if err := m.queries.Views.SaveView(contracts.SavedView{Name: "ready", Kind: contracts.SavedViewKindQueue, Queue: contracts.SavedQueueConfig{Categories: []string{"ready_for_me"}}}); err != nil {
		t.Fatal(err)
	}
	m = applyLoad(t, m, m.loadSavedView("ready")())
	m = applyLoad(t, m, m.refresh()())
	want := []string{"APP-1"}
	if !slices.Equal(m.currentBulkTicketIDs(), want) || !strings.Contains(m.bodyView(), "APP-1") || strings.Contains(m.bodyView(), "APP-2") {
		t.Fatalf("queue scope mismatch: %s", m.bodyView())
	}
	typeText(&m, "b")
	typeText(&m, "assign human:owner")
	cmd := pressKey(&m, tea.KeyEnter)
	updated, _ := m.Update(cmd())
	m = updated.(model)
	if m.pendingBulk == nil || !slices.Equal(m.pendingBulk.TicketIDs, want) || !strings.Contains(m.bodyView(), "scope") {
		t.Fatalf("preview: %+v", m.pendingBulk)
	}
	cmd = typeText(&m, "y")
	updated, cmd = m.Update(cmd())
	m = applyLoad(t, updated.(model), cmd())
	for id, assignee := range map[string]contracts.Actor{"APP-1": "human:owner", "APP-2": ""} {
		ticket, err := m.actions.Tickets.GetTicket(context.Background(), id)
		if err != nil || ticket.Assignee != assignee {
			t.Fatalf("unexpected assignee on %s: %q (%v)", id, ticket.Assignee, err)
		}
	}
}

func TestEditPreservesMarkdownAndConcurrentChanges(t *testing.T) {
	m := selectionModel(t, "")
	change := func(body string) {
		t.Helper()
		_, err := m.actions.MutateTrackedTicket(context.Background(), "APP-1", "human:other", "change body", "edit", func(ticket *contracts.TicketSnapshot) error {
			ticket.Description = body
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	const original = "first line\n\n- A\n- B"
	change(original)
	m = applyLoad(t, m, m.refresh()())
	submit := func() loadedMsg {
		t.Helper()
		cmd := pressKey(&m, tea.KeyEnter)
		return cmd().(loadedMsg)
	}
	typeText(&m, "e")
	pressKey(&m, tea.KeyEnter)
	m = applyLoad(t, m, submit())
	if m.detail.Ticket.Description != original {
		t.Fatalf("no-op edit changed Markdown: %q", m.detail.Ticket.Description)
	}
	typeText(&m, "e")
	change("newer\ntext")
	typeText(&m, " title")
	pressKey(&m, tea.KeyEnter)
	m = applyLoad(t, m, submit())
	if m.detail.Ticket.Description != "newer\ntext" || m.detail.Ticket.Title != "Seed title" {
		t.Fatalf("title patch: %+v", m.detail.Ticket)
	}
	typeText(&m, "e")
	pressKey(&m, tea.KeyEnter)
	pressKey(&m, tea.KeyCtrlJ)
	typeText(&m, "- C")
	m = applyLoad(t, m, submit())
	if m.detail.Ticket.Description != "newer\ntext\n- C" {
		t.Fatalf("multiline edit: %q", m.detail.Ticket.Description)
	}
	typeText(&m, "e")
	pressKey(&m, tea.KeyEnter)
	typeText(&m, " conflict")
	change("latest")
	if msg := submit(); apperr.CodeOf(msg.err) != apperr.CodeConflict {
		t.Fatalf("expected edit conflict: %v", msg.err)
	}
	ticket, err := m.actions.Tickets.GetTicket(context.Background(), "APP-1")
	if err != nil || ticket.Description != "latest" {
		t.Fatalf("conflicting write persisted: %q %v", ticket.Description, err)
	}
}
