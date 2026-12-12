package markdown

import (
	"reflect"
	"testing"
	"time"

	"github.com/myrrazor/atlas-tasker/internal/contracts"
)

func TestEncodeDecodeTicketMarkdownRoundTrip(t *testing.T) {
	now := time.Date(2026, 3, 22, 12, 0, 0, 0, time.UTC)
	ticket := contracts.TicketSnapshot{
		ID:                 "APP-1",
		Project:            "APP",
		Title:              "Add parser",
		Type:               contracts.TicketTypeTask,
		Status:             contracts.StatusInProgress,
		Priority:           contracts.PriorityHigh,
		Labels:             []string{"cli", "parser"},
		Assignee:           contracts.Actor("agent:builder-1"),
		Reviewer:           contracts.Actor("human:owner"),
		BlockedBy:          []string{"APP-2"},
		Blocks:             []string{"APP-3"},
		CreatedAt:          now,
		UpdatedAt:          now,
		SchemaVersion:      contracts.CurrentSchemaVersion,
		Summary:            "One line",
		Description:        "Long body",
		AcceptanceCriteria: []string{"works", "tested"},
		Notes:              "tracking notes",
		Schedule: &contracts.TicketSchedule{
			At:          now.Add(3 * time.Hour),
			CreatedAt:   now,
			CreatedBy:   contracts.Actor("human:owner"),
			TriggeredAt: now.Add(3 * time.Hour),
			WakeupID:    "wakeup_APP-1_schedule",
		},
	}
	raw, err := EncodeTicketMarkdown(ticket)
	if err != nil {
		t.Fatalf("encode failed: %v", err)
	}
	decoded, err := DecodeTicketMarkdown(raw)
	if err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	want := contracts.NormalizeTicketSnapshot(ticket)
	if !reflect.DeepEqual(decoded, want) {
		t.Fatalf("round trip mismatch:\n got: %#v\nwant: %#v", decoded, ticket)
	}
}

func TestReservedHeadingsAndEscapesAreLiteralTicketText(t *testing.T) {
	body := "Paragraph\n# Summary\n## Description\n  ## Acceptance Criteria\n## Notes\n```md\n## Notes\n```\n\\## Notes\n\\\\backslash"
	ticket := contracts.TicketSnapshot{Summary: body, Description: body, AcceptanceCriteria: []string{body, "Second"}, Notes: body}
	raw, err := EncodeTicketMarkdown(ticket)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeTicketMarkdown(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Summary != body || got.Description != body || got.Notes != body || !reflect.DeepEqual(got.AcceptanceCriteria, ticket.AcceptanceCriteria) {
		t.Fatalf("unexpected round trip: %#v\n%s", got, raw)
	}
	legacy := "---\nid: APP-1\n---\n# Summary\n\nTitle\n\n## Description\n\nstep\n## Notes\nretain\n\\literal\n\n## Acceptance Criteria\n\n- done\n\n## Notes\n\nEnd\n"
	got, err = DecodeTicketMarkdown(legacy)
	if err != nil || got.Description != "step\n## Notes\nretain\n\\literal" || got.Notes != "End" {
		t.Fatalf("legacy ticket: %#v, %v", got, err)
	}
}
