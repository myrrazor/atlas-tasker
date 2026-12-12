package service

import (
	"github.com/myrrazor/atlas-tasker/internal/contracts"
	"github.com/myrrazor/atlas-tasker/internal/storage/markdown"
)

// Migration checks need the raw UID, before decoding supplies defaults.
type ticketConflictFrontmatter struct {
	ID        string `yaml:"id"`
	Project   string `yaml:"project"`
	TicketUID string `yaml:"ticket_uid"`
}

func decodeTicketConflictSnapshot(doc string) (contracts.TicketSnapshot, error) {
	return markdown.DecodeTicketMarkdown(doc)
}
