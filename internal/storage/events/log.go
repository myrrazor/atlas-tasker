package events

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/myrrazor/atlas-tasker/internal/contracts"
	"github.com/myrrazor/atlas-tasker/internal/storage"
)

// Log is an append-only JSONL event store.
type Log struct {
	RootDir string
	mu      sync.Mutex
}

func (l *Log) AppendEvent(_ context.Context, event contracts.Event) error {
	event = contracts.NormalizeEvent(event)
	if err := event.Validate(); err != nil {
		return err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	eventsDir := storage.EventsDir(l.RootDir)
	if err := os.MkdirAll(eventsDir, 0o755); err != nil {
		return fmt.Errorf("create events dir: %w", err)
	}
	filePath := filepath.Join(eventsDir, event.Timestamp.UTC().Format("2006-01")+".jsonl")
	lastID, err := l.maxEventIDForProject(eventsDir, event.Project)
	if err != nil {
		return fmt.Errorf("read last event id: %w", err)
	}
	if event.EventID <= lastID {
		return fmt.Errorf("event_id %d must be greater than %d", event.EventID, lastID)
	}

	file, err := os.OpenFile(filePath, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("open event file: %w", err)
	}
	defer file.Close()

	raw, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("marshal event: %w", err)
	}
	// Readers accept valid older records that end at EOF without a final LF.
	// Keep the next event a separate record in the same append operation.
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("stat event file: %w", err)
	}
	if info.Size() > 0 {
		var last [1]byte
		if _, err := file.ReadAt(last[:], info.Size()-1); err != nil {
			return fmt.Errorf("read event terminator: %w", err)
		}
		if last[0] != '\n' {
			raw = append([]byte{'\n'}, raw...)
		}
	}
	if _, err := file.Write(append(raw, '\n')); err != nil {
		return fmt.Errorf("append event: %w", err)
	}
	return nil
}

func (l *Log) StreamEvents(_ context.Context, project string, afterEventID int64) ([]contracts.Event, error) {
	eventsDir := storage.EventsDir(l.RootDir)
	entries, err := os.ReadDir(eventsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []contracts.Event{}, nil
		}
		return nil, fmt.Errorf("read events dir: %w", err)
	}

	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		files = append(files, filepath.Join(eventsDir, entry.Name()))
	}
	sort.Strings(files)

	events := make([]contracts.Event, 0)
	for _, filePath := range files {
		fileEvents, err := readEventFile(filePath)
		if err != nil {
			return nil, err
		}
		for _, event := range fileEvents {
			if project != "" && event.Project != project {
				continue
			}
			if event.EventID <= afterEventID {
				continue
			}
			events = append(events, event)
		}
	}

	sort.Slice(events, func(i, j int) bool {
		if events[i].LogicalClock != events[j].LogicalClock {
			return events[i].LogicalClock < events[j].LogicalClock
		}
		if !events[i].Timestamp.Equal(events[j].Timestamp) {
			return events[i].Timestamp.Before(events[j].Timestamp)
		}
		if events[i].OriginWorkspaceID != events[j].OriginWorkspaceID {
			return events[i].OriginWorkspaceID < events[j].OriginWorkspaceID
		}
		return events[i].EventUID < events[j].EventUID
	})

	return events, nil
}

func readEventFile(path string) ([]contracts.Event, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open event file %s: %w", path, err)
	}
	defer file.Close()

	events := make([]contracts.Event, 0)
	line := 0
	for record, err := range storage.EventLines(file) {
		if err != nil {
			return nil, fmt.Errorf("scan event file %s: %w", path, err)
		}
		line++
		raw := bytes.TrimSpace(record)
		if len(raw) == 0 {
			continue
		}
		var event contracts.Event
		if err := json.Unmarshal(raw, &event); err != nil {
			return nil, fmt.Errorf("decode event line %d in %s: %w", line, path, err)
		}
		event = contracts.NormalizeEvent(event)
		if err := event.Validate(); err != nil {
			return nil, fmt.Errorf("invalid event line %d in %s: %w", line, path, err)
		}
		events = append(events, event)
	}
	return events, nil
}

func (l *Log) maxEventIDForProject(eventsDir string, project string) (int64, error) {
	entries, err := os.ReadDir(eventsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		files = append(files, filepath.Join(eventsDir, entry.Name()))
	}
	sort.Strings(files)
	var lastID int64
	for _, file := range files {
		events, err := readEventFile(file)
		if err != nil {
			return 0, err
		}
		for _, event := range events {
			if project != "" && event.Project != project {
				continue
			}
			if event.EventID > lastID {
				lastID = event.EventID
			}
		}
	}
	return lastID, nil
}
