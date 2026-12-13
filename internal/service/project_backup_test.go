package service

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/myrrazor/atlas-tasker/internal/contracts"
	"github.com/myrrazor/atlas-tasker/internal/storage"
)

func TestProjectRestorePreservesOtherProjectsAcrossReindex(t *testing.T) {
	ctx := context.Background()
	const owner = "human:owner"
	root, actions, _, projects, tickets, events := newImportExportHarness(t)
	for _, key := range []string{"APP", "OPS"} {
		if err := projects.CreateProject(ctx, contracts.Project{Key: key, Name: key, CreatedAt: actions.now()}); err != nil {
			t.Fatal(err)
		}
		if _, err := actions.CreateTrackedTicket(ctx, contracts.TicketSnapshot{Project: key, Title: key, Type: "task", Priority: "medium", Status: "ready", CreatedAt: actions.now(), UpdatedAt: actions.now()}, owner, "seed"); err != nil {
			t.Fatal(err)
		}
	}
	backup, err := actions.CreateBackup(ctx, "project:APP", owner, "save APP")
	if err != nil {
		t.Fatal(err)
	}
	files, err := readBundleArchive(backup.ArchivePath)
	if err != nil {
		t.Fatal(err)
	}
	logPath := ".tracker/events/" + actions.now().Format("2006-01") + ".jsonl"
	if raw := files[logPath]; !bytes.Contains(raw, []byte("APP-1")) || bytes.Contains(raw, []byte("OPS-1")) {
		t.Fatalf("project backup mixed histories: %s", raw)
	}
	for _, id := range []string{"OPS-1", "APP-1"} {
		if _, err := actions.MutateTrackedTicket(ctx, id, owner, "change priority", "edit", func(ticket *contracts.TicketSnapshot) error { ticket.Priority = "critical"; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if err := actions.CommentTicket(ctx, "OPS-1", "keep my comment", owner, "progress"); err != nil {
		t.Fatal(err)
	}
	// Later months may have no counterpart in the archive.
	nextMonth := actions.now().AddDate(0, 1, 0)
	actions.Clock = func() time.Time { return nextMonth }
	for _, id := range []string{"OPS-1", "APP-1"} {
		if err := actions.CommentTicket(ctx, id, "next month", owner, "progress"); err != nil {
			t.Fatal(err)
		}
	}
	before, err := events.StreamEvents(ctx, "OPS", 0)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := actions.CreateRestorePlan(ctx, backup.ArchivePath, owner)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := actions.ApplyRestorePlan(ctx, plan.PlanID, owner, "restore APP", true); err != nil {
		t.Fatal(err)
	}
	after, err := events.StreamEvents(ctx, "OPS", 0)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("OPS events changed: %v, %v, %v", before, after, err)
	}
	app, err := events.StreamEvents(ctx, "APP", 0)
	if err != nil || len(app) != 1 {
		t.Fatalf("APP history: %v, %v", app, err)
	}
	for i := 0; i < 2; i++ {
		if i == 1 {
			if err := actions.Projection.Rebuild(ctx, ""); err != nil {
				t.Fatal(err)
			}
		}
		for id, want := range map[string]contracts.Priority{"OPS-1": "critical", "APP-1": "medium"} {
			md, err := tickets.GetTicket(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			row, err := actions.Projection.QueryTicket(ctx, id)
			if err != nil || row.Priority != want || md.Priority != want {
				t.Fatalf("%s, view %s, markdown %s, want %s: %v", id, row.Priority, md.Priority, want, err)
			}
		}
	}
	// Old archives could include OPS records and global settings. Preview
	// and apply must filter those records even with no local snapshot.
	legacyDir := t.TempDir()
	for _, rel := range []string{logPath, "projects/APP/project.md", "projects/APP/tickets/APP-1.md"} {
		if err := copyRegularFile(root, legacyDir, rel); err != nil {
			t.Fatal(err)
		}
	}
	const global = ".tracker/managed-mode.json"
	if err := os.WriteFile(filepath.Join(legacyDir, global), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	paths := []string{logPath, "projects/APP/project.md", "projects/APP/tickets/APP-1.md", global}
	legacyArchive := filepath.Join(t.TempDir(), "legacy.tar.gz")
	manifest, err := buildBundleManifest(legacyDir, "legacy", "project:APP", actions.now(), paths)
	if err != nil {
		t.Fatal(err)
	}
	manifestRaw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeBundleArchive(legacyDir, legacyArchive, manifestRaw, paths); err != nil {
		t.Fatal(err)
	}
	dst, target, _, _, _, targetEvents := newImportExportHarness(t)
	if _, err := target.CreateRestorePlan(ctx, legacyArchive, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := target.ApplyRestorePlan(ctx, legacyArchive, owner, "restore legacy", true); err != nil {
		t.Fatal(err)
	}
	if ops, err := targetEvents.StreamEvents(ctx, "OPS", 0); err != nil || len(ops) != 0 {
		t.Fatalf("restored unrelated legacy events: %v, %v", ops, err)
	}
	if _, err := os.Stat(storage.ManagedModeFile(dst)); !os.IsNotExist(err) {
		t.Fatalf("restored global settings: %v", err)
	}
}

func TestProjectRestoreRefusesCrossProjectSnapshot(t *testing.T) {
	ctx := context.Background()
	_, actions, _, projects, _, _ := newImportExportHarness(t)
	seedSyncWorkspace(t, ctx, actions, projects)
	if err := projects.CreateProject(ctx, contracts.Project{Key: "OPS", Name: "Ops", CreatedAt: actions.now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := actions.CreateTrackedTicket(ctx, contracts.TicketSnapshot{Project: "OPS", Title: "Ops", Type: "task", Priority: "medium", Status: "ready", CreatedAt: actions.now(), UpdatedAt: actions.now()}, "human:owner", "seed"); err != nil {
		t.Fatal(err)
	}
	backup, err := actions.CreateBackup(ctx, "project:APP", "human:owner", "save")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := actions.LinkTickets(ctx, "OPS-1", "APP-1", "blocks", "human:owner", "cross project"); err != nil {
		t.Fatal(err)
	}
	if _, err := actions.CreateRestorePlan(ctx, backup.Snapshot.BackupID, "human:owner"); err == nil || !strings.Contains(err.Error(), "across the selected") {
		t.Fatalf("incomplete restore should be refused: %v", err)
	}
	if _, err := actions.CreateBackup(ctx, "project:OPS", "human:owner", "second save"); err == nil || !strings.Contains(err.Error(), "across the selected") {
		t.Fatalf("incomplete backup should be refused: %v", err)
	}
}

func TestProjectRestoreRejectsEventCollisionAcrossMonths(t *testing.T) {
	ctx := context.Background()
	const owner = "human:owner"
	_, source, _, srcProjects, _, _ := newImportExportHarness(t)
	seedSyncWorkspace(t, ctx, source, srcProjects)
	if err := source.CommentTicket(ctx, "APP-1", "archive event 2", owner, "note"); err != nil {
		t.Fatal(err)
	}
	backup, err := source.CreateBackup(ctx, "project:APP", owner, "save")
	if err != nil {
		t.Fatal(err)
	}
	_, dest, _, dstProjects, _, events := newImportExportHarness(t)
	seedSyncWorkspace(t, ctx, dest, dstProjects)
	nextMonth := source.now().AddDate(0, 1, 0)
	dest.Clock = func() time.Time { return nextMonth }
	if _, err := dest.CreateTrackedTicket(ctx, contracts.TicketSnapshot{Project: "APP", Title: "local event 2", Type: "task", Priority: "medium", Status: "ready", CreatedAt: nextMonth, UpdatedAt: nextMonth}, owner, "seed"); err != nil {
		t.Fatal(err)
	}
	if _, err := dest.CreateRestorePlan(ctx, backup.ArchivePath, owner); err == nil || !strings.Contains(err.Error(), "duplicate event") {
		t.Fatalf("colliding history should fail preview: %v", err)
	}
	if logs, err := events.StreamEvents(ctx, "APP", 0); err != nil || len(logs) != 2 || logs[1].TicketID != "APP-2" {
		t.Fatalf("unexpected destination events: %+v, %v", logs, err)
	}
}

func TestProjectRestoreRequiresExternalParent(t *testing.T) {
	ctx := context.Background()
	_, actions, _, projects, _, _ := newImportExportHarness(t)
	seedSyncWorkspace(t, ctx, actions, projects)
	if err := projects.CreateProject(ctx, contracts.Project{Key: "OPS", Name: "Ops", CreatedAt: actions.now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := actions.CreateTrackedTicket(ctx, contracts.TicketSnapshot{Project: "OPS", Parent: "APP-1", Title: "Child", Type: "task", Priority: "medium", Status: "ready", CreatedAt: actions.now(), UpdatedAt: actions.now()}, "human:owner", "seed"); err != nil {
		t.Fatal(err)
	}
	backup, err := actions.CreateBackup(ctx, "project:OPS", "human:owner", "save")
	if err != nil {
		t.Fatal(err)
	}
	_, dest, _, targetProjects, _, _ := newImportExportHarness(t)
	if _, err := dest.CreateRestorePlan(ctx, backup.ArchivePath, "human:owner"); err == nil || !strings.Contains(err.Error(), "APP-1") {
		t.Fatalf("missing parent not reported: %v", err)
	}
	seedSyncWorkspace(t, ctx, dest, targetProjects)
	if _, err := dest.CreateRestorePlan(ctx, backup.ArchivePath, "human:owner"); err != nil {
		t.Fatalf("parent available: %v", err)
	}
}
