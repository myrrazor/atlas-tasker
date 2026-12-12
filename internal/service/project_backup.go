package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/myrrazor/atlas-tasker/internal/apperr"
	"github.com/myrrazor/atlas-tasker/internal/contracts"
	"github.com/myrrazor/atlas-tasker/internal/storage"
)

// Older project backups also included workspace-wide policies, audit reports
// and key records. Leave them alone even when restoring an old archive by path.
func projectBackupPath(rel, project string) bool {
	if strings.HasPrefix(rel, "projects/"+project+"/") {
		return true
	}
	for _, prefix := range []string{".tracker/events/", ".tracker/runs/", ".tracker/gates/", ".tracker/evidence/", ".tracker/handoffs/", ".tracker/changes/", ".tracker/checks/"} {
		if strings.HasPrefix(rel, prefix) {
			return true
		}
	}
	return false
}

// Keep original bytes and event identities, even for pre-migration records.
// A link event with two ticket snapshots cannot safely be split by project.
func splitProjectEvents(raw []byte, project string, tickets map[string]bool) (selected, rest []byte, err error) {
	for line := range bytes.Lines(raw) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var event contracts.Event
		if err := json.Unmarshal(line, &event); err != nil {
			return nil, nil, fmt.Errorf("decode project history: %w", err)
		}
		if err := contracts.NormalizeEvent(event).Validate(); err != nil {
			return nil, nil, fmt.Errorf("invalid project history: %w", err)
		}
		inScope := event.Project == project && (tickets == nil || event.TicketID == "" || tickets[event.TicketID])
		if payload, ok := event.Payload.(map[string]any); ok {
			if other, ok := payload["other_ticket"].(map[string]any); ok {
				otherProject, _ := other["project"].(string)
				otherID, _ := other["id"].(string)
				if inScope != (otherProject == project && (tickets == nil || tickets[otherID])) {
					return nil, nil, apperr.New(apperr.CodeConflict, fmt.Sprintf("event %s links tickets across the selected restore scope. Use a workspace backup for these tickets", event.EventUID))
				}
			}
		}
		if inScope {
			selected = append(selected, line...)
		} else {
			rest = append(rest, line...)
		}
	}
	return selected, rest, nil
}

func stageProjectBackup(root, dest, project string, files []string) error {
	for _, rel := range files {
		if !strings.HasPrefix(rel, ".tracker/events/") {
			if err := copyRegularFile(root, dest, rel); err != nil {
				return err
			}
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			return err
		}
		selected, _, err := splitProjectEvents(raw, project, nil)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(target, selected, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// Project restore is an overlay. Replace the histories of archived tickets
// across all months, retaining other projects and tickets created later.
// Both preview and the locked apply compare the resulting bytes, while their
// source hashes continue to bind the original archive.
func (s *ActionService) mergeProjectHistory(ctx context.Context, project string, manifest *bundleManifest, files map[string][]byte) error {
	root := s.Root
	tickets := map[string]bool{}
	var archived []contracts.TicketSnapshot
	months := map[string]bool{}
	for _, file := range manifest.Files {
		if key, id, ok := parseTicketPath(file.Path); ok && key == project {
			ticket, err := decodeTicketConflictSnapshot(string(files[file.Path]))
			if err != nil || ticket.Project != project || ticket.ID != id {
				return apperr.New(apperr.CodeConflict, "invalid archived ticket: "+file.Path)
			}
			if err := ticket.ValidateForCreate(); err != nil {
				return apperr.Wrap(apperr.CodeConflict, err, "invalid archived ticket %s: %v", id, err)
			}
			tickets[id] = true
			archived = append(archived, ticket)
		}
		if strings.HasPrefix(file.Path, ".tracker/events/") {
			months[file.Path] = true
		}
	}
	// A ticket created with a parent can reference another project without
	// a two-ticket link event. Its prerequisite must exist at the destination.
	for _, ticket := range archived {
		for _, id := range append(ticket.BlockedBy, ticket.Parent) {
			if id != "" && !tickets[id] {
				if _, err := s.Tickets.GetTicket(ctx, id); err != nil {
					return apperr.Wrap(apperr.CodeConflict, err, "cannot restore %s without referenced ticket %s", ticket.ID, id)
				}
			}
		}
	}
	entries, err := os.ReadDir(storage.EventsDir(root))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, entry := range entries {
		rel := ".tracker/events/" + entry.Name()
		if entry.IsDir() || !strings.HasSuffix(rel, ".jsonl") || months[rel] {
			continue
		}
		manifest.Files = append(manifest.Files, bundleFileRecord{Path: rel})
	}
	seen := map[int64]bool{}
	for i, file := range manifest.Files {
		if !strings.HasPrefix(file.Path, ".tracker/events/") {
			continue
		}
		local, err := os.ReadFile(filepath.Join(root, file.Path))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		current, rest, err := splitProjectEvents(local, project, tickets)
		if err != nil {
			return err
		}
		var selected []byte
		if months[file.Path] {
			selected, _, err = splitProjectEvents(files[file.Path], project, nil)
			if err != nil {
				return err
			}
		}
		merged := local
		if !bytes.Equal(current, selected) {
			if len(rest) > 0 && rest[len(rest)-1] != '\n' {
				rest = append(rest, '\n')
			}
			merged = append(rest, selected...)
			if len(merged) > 0 && merged[len(merged)-1] != '\n' {
				merged = append(merged, '\n')
			}
		}
		// SQLite identifies events by (project,event_id). Even events from
		// different workspaces or months must not share a key after merging.
		for line := range bytes.Lines(merged) {
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			var key struct {
				Project string `json:"project"`
				ID      int64  `json:"event_id"`
			}
			if err := json.Unmarshal(line, &key); err != nil {
				return err
			}
			if key.Project != project {
				continue
			}
			if seen[key.ID] {
				return apperr.New(apperr.CodeConflict, fmt.Sprintf("restore would duplicate event %d in project %s", key.ID, project))
			}
			seen[key.ID] = true
		}
		files[file.Path] = merged
		manifest.Files[i].SHA256 = hashBytes(merged)
	}
	return nil
}
