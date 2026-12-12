package domain

import (
	"strings"
	"testing"

	"github.com/myrrazor/atlas-tasker/internal/apperr"
	"github.com/myrrazor/atlas-tasker/internal/contracts"
)

func baseTickets() map[string]contracts.TicketSnapshot {
	return map[string]contracts.TicketSnapshot{
		"APP-1": {ID: "APP-1", Project: "APP"},
		"APP-2": {ID: "APP-2", Project: "APP"},
		"APP-3": {ID: "APP-3", Project: "APP"},
	}
}

func TestApplyBlocksLinkSymmetric(t *testing.T) {
	tickets := baseTickets()
	if err := ApplyLink(tickets, "APP-1", "APP-2", LinkBlocks); err != nil {
		t.Fatalf("apply blocks link failed: %v", err)
	}
	if len(tickets["APP-1"].Blocks) != 1 || tickets["APP-1"].Blocks[0] != "APP-2" {
		t.Fatalf("expected APP-1 blocks APP-2, got %#v", tickets["APP-1"].Blocks)
	}
	if len(tickets["APP-2"].BlockedBy) != 1 || tickets["APP-2"].BlockedBy[0] != "APP-1" {
		t.Fatalf("expected APP-2 blocked by APP-1, got %#v", tickets["APP-2"].BlockedBy)
	}
}

func TestApplyParentLinkRejectsCycle(t *testing.T) {
	tickets := baseTickets()
	ticket := tickets["APP-2"]
	ticket.Parent = "APP-1"
	tickets["APP-2"] = ticket

	if err := ApplyLink(tickets, "APP-1", "APP-2", LinkParent); err == nil {
		t.Fatal("expected parent cycle detection error")
	}
}

func TestApplyLinkRejectsSelfLink(t *testing.T) {
	tickets := baseTickets()
	if err := ApplyLink(tickets, "APP-1", "APP-1", LinkBlocks); err == nil {
		t.Fatal("expected self-link rejection")
	}
}

func TestApplyLinkRejectsBlockingCyclesAndAllowsSharedPrerequisites(t *testing.T) {
	tickets := baseTickets()
	tickets["OPS-1"] = contracts.TicketSnapshot{ID: "OPS-1", Project: "OPS"}
	for _, pair := range [][2]string{{"APP-1", "APP-2"}, {"APP-2", "APP-3"}, {"APP-1", "OPS-1"}, {"OPS-1", "APP-3"}} {
		if err := ApplyLink(tickets, pair[0], pair[1], LinkBlocks); err != nil {
			t.Fatal(err)
		}
	}
	if err := ApplyLink(tickets, "APP-2", "APP-1", LinkBlocks); err == nil {
		t.Fatal("accepted mutual blockers")
	}
	if err := ApplyLink(tickets, "APP-1", "APP-3", LinkBlockedBy); err == nil {
		t.Fatal("accepted a three-ticket cycle")
	}
	all := []contracts.TicketSnapshot{tickets["APP-1"], tickets["APP-2"], tickets["APP-3"], tickets["OPS-1"]}
	if err := ValidateRelationships(all); err != nil {
		t.Fatalf("valid graph changed after rejected link: %v", err)
	}
	all[0].BlockedBy = []string{"APP-3"}
	if err := ValidateRelationships(all); err == nil {
		t.Fatal("existing cycle not detected")
	}
	all[0].BlockedBy = nil
	all[0].Parent = "APP-99"
	if err := ValidateRelationships(all); err == nil {
		t.Fatal("existing missing parent not detected")
	}
}

func TestRemoveLinkClearsSymmetry(t *testing.T) {
	tickets := baseTickets()
	if err := ApplyLink(tickets, "APP-1", "APP-2", LinkBlocks); err != nil {
		t.Fatalf("apply blocks link failed: %v", err)
	}
	if err := RemoveLink(tickets, "APP-1", "APP-2"); err != nil {
		t.Fatalf("remove link failed: %v", err)
	}
	if len(tickets["APP-1"].Blocks) != 0 || len(tickets["APP-2"].BlockedBy) != 0 {
		t.Fatalf("expected symmetric links cleared, got %#v %#v", tickets["APP-1"], tickets["APP-2"])
	}
}

func TestCycleErrorIsConflictNotBusy(t *testing.T) {
	for _, kind := range []LinkKind{LinkBlocks, LinkBlockedBy, LinkParent} {
		tickets := baseTickets()
		var err error
		switch kind {
		case LinkParent:
			ticket := tickets["APP-2"]
			ticket.Parent = "APP-1"
			tickets["APP-2"] = ticket
			err = ApplyLink(tickets, "APP-1", "APP-2", LinkParent)
		default:
			if err = ApplyLink(tickets, "APP-1", "APP-2", kind); err != nil {
				t.Fatal(err)
			}
			err = ApplyLink(tickets, "APP-2", "APP-1", kind)
		}
		if apperr.CodeOf(err) != apperr.CodeConflict || apperr.ExitCode(err) != 4 {
			t.Fatalf("%s cycle code=%s exit=%d err=%v", kind, apperr.CodeOf(err), apperr.ExitCode(err), err)
		}
		if apperr.CodeOf(err) == apperr.CodeBusy || strings.Contains(strings.ToLower(err.Error()), "busy") {
			t.Fatalf("%s cycle classified as busy: %v", kind, err)
		}
		if !strings.Contains(err.Error(), "cycle") {
			t.Fatalf("%s message %q", kind, err.Error())
		}
	}
}

func TestApplyLinkTrimsIDs(t *testing.T) {
	tickets := baseTickets()
	if err := ApplyLink(tickets, " APP-1 ", " APP-2 ", LinkBlocks); err != nil {
		t.Fatalf("apply trimmed blocks link failed: %v", err)
	}
	if len(tickets["APP-1"].Blocks) != 1 || tickets["APP-1"].Blocks[0] != "APP-2" {
		t.Fatalf("expected trimmed ids to map correctly, got %#v", tickets["APP-1"].Blocks)
	}
}
