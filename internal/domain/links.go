package domain

import (
	"fmt"
	"strings"

	"github.com/myrrazor/atlas-tasker/internal/apperr"
	"github.com/myrrazor/atlas-tasker/internal/contracts"
)

// LinkKind identifies the relationship type between two tickets.
type LinkKind string

const (
	LinkBlocks    LinkKind = "blocks"
	LinkBlockedBy LinkKind = "blocked_by"
	LinkParent    LinkKind = "parent"
)

// ApplyLink updates ticket relationships in-memory with v1 validation rules.
func ApplyLink(tickets map[string]contracts.TicketSnapshot, id string, otherID string, kind LinkKind) error {
	id = strings.TrimSpace(id)
	otherID = strings.TrimSpace(otherID)
	if err := validateLinkInput(tickets, id, otherID, kind); err != nil {
		return err
	}
	self := tickets[id]
	other := tickets[otherID]

	// Walk from the proposed prerequisite back towards its prerequisites.
	// Reaching the dependent would leave everyone in that cycle waiting.
	dependent, prerequisite := id, otherID
	if kind == LinkBlocks {
		dependent, prerequisite = otherID, id
	}
	if err := validateLineage(tickets, kind, []string{prerequisite}, dependent); err != nil {
		return err
	}
	switch kind {
	case LinkBlocks:
		self.Blocks = addUnique(self.Blocks, otherID)
		other.BlockedBy = addUnique(other.BlockedBy, id)
	case LinkBlockedBy:
		self.BlockedBy = addUnique(self.BlockedBy, otherID)
		other.Blocks = addUnique(other.Blocks, id)
	case LinkParent:
		self.Parent = otherID
	default:
		return fmt.Errorf("unsupported link kind: %s", kind)
	}

	tickets[id] = self
	tickets[otherID] = other
	return nil
}

// RemoveLink removes relationships and keeps symmetric fields consistent.
func RemoveLink(tickets map[string]contracts.TicketSnapshot, id string, otherID string) error {
	id = strings.TrimSpace(id)
	otherID = strings.TrimSpace(otherID)
	if strings.TrimSpace(id) == "" || strings.TrimSpace(otherID) == "" {
		return fmt.Errorf("ticket ids are required")
	}
	self, ok := tickets[id]
	if !ok {
		return fmt.Errorf("ticket not found: %s", id)
	}
	other, ok := tickets[otherID]
	if !ok {
		return fmt.Errorf("ticket not found: %s", otherID)
	}

	self.Blocks = removeValue(self.Blocks, otherID)
	self.BlockedBy = removeValue(self.BlockedBy, otherID)
	other.Blocks = removeValue(other.Blocks, id)
	other.BlockedBy = removeValue(other.BlockedBy, id)

	if self.Parent == otherID {
		self.Parent = ""
	}
	if other.Parent == id {
		other.Parent = ""
	}

	tickets[id] = self
	tickets[otherID] = other
	return nil
}

func validateLinkInput(tickets map[string]contracts.TicketSnapshot, id string, otherID string, kind LinkKind) error {
	id = strings.TrimSpace(id)
	otherID = strings.TrimSpace(otherID)
	if id == "" || otherID == "" {
		return fmt.Errorf("ticket ids are required")
	}
	if id == otherID {
		return fmt.Errorf("self-link is not allowed")
	}
	if _, ok := tickets[id]; !ok {
		return fmt.Errorf("ticket not found: %s", id)
	}
	if _, ok := tickets[otherID]; !ok {
		return fmt.Errorf("ticket not found: %s", otherID)
	}
	switch kind {
	case LinkBlocks, LinkBlockedBy, LinkParent:
		return nil
	default:
		return fmt.Errorf("unsupported link kind: %s", kind)
	}
}

// ValidateRelationships checks a complete workspace without rewriting old links.
func ValidateRelationships(tickets []contracts.TicketSnapshot) error {
	byID := make(map[string]contracts.TicketSnapshot, len(tickets))
	ids := make([]string, 0, len(tickets))
	for _, ticket := range tickets {
		byID[ticket.ID] = ticket
		ids = append(ids, ticket.ID)
	}
	if err := validateLineage(byID, LinkParent, ids, ""); err != nil {
		return err
	}
	return validateLineage(byID, LinkBlockedBy, ids, "")
}

func validateLineage(tickets map[string]contracts.TicketSnapshot, kind LinkKind, roots []string, dependent string) error {
	// Only revisit a node on the current path to detect a cycle. Multiple
	// tickets may safely share the same prerequisite.
	visiting := map[string]bool{}
	if dependent != "" {
		visiting[dependent] = true
	}
	var visit func(string, string) error
	visit = func(from, id string) error {
		if active, seen := visiting[id]; seen {
			if active {
				return apperr.New(apperr.CodeConflict, fmt.Sprintf("%s link creates cycle: %s -> %s", kind, from, id))
			}
			return nil
		}
		ticket, ok := tickets[id]
		if !ok {
			return fmt.Errorf("%s has a missing %s ticket: %s", from, kind, id)
		}
		visiting[id] = true
		links := ticket.BlockedBy
		if kind == LinkParent {
			links = []string{ticket.Parent}
		}
		for _, next := range links {
			if next = strings.TrimSpace(next); next != "" {
				if err := visit(id, next); err != nil {
					return err
				}
			}
		}
		visiting[id] = false
		return nil
	}
	for _, root := range roots {
		if err := visit(dependent, root); err != nil {
			return err
		}
	}
	return nil
}

func addUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func removeValue(values []string, value string) []string {
	trimmed := values[:0]
	for _, existing := range values {
		if existing != value {
			trimmed = append(trimmed, existing)
		}
	}
	result := make([]string, len(trimmed))
	copy(result, trimmed)
	return result
}
