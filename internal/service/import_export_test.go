package service

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/myrrazor/atlas-tasker/internal/apperr"
	"github.com/myrrazor/atlas-tasker/internal/contracts"
	"github.com/myrrazor/atlas-tasker/internal/storage"
	eventstore "github.com/myrrazor/atlas-tasker/internal/storage/events"
	mdstore "github.com/myrrazor/atlas-tasker/internal/storage/markdown"
	sqlitestore "github.com/myrrazor/atlas-tasker/internal/storage/sqlite"
)

func TestBundleArchiveKeepsSourceFileTimestamp(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "payload.txt")
	if err := os.WriteFile(source, []byte("exported data\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(source, want, want); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "export.tar.gz")
	if err := writeBundleArchive(root, archive, []byte(`{}`), []string{"payload.txt"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if err != nil {
			t.Fatalf("exported payload missing: %v", err)
		}
		if header.Name == "payload.txt" {
			if !header.ModTime.Equal(want) {
				t.Fatalf("normal export timestamp = %v, want %v", header.ModTime, want)
			}
			return
		}
	}
}

func TestReadLimitedArchiveEntryRejectsBytesBeyondDeclaredSize(t *testing.T) {
	if _, err := readLimitedArchiveEntry(strings.NewReader("four"), 3); err == nil || apperr.CodeOf(err) != apperr.CodeInvalidInput {
		t.Fatalf("expected declared-size boundary rejection, got %v", err)
	}
	got, err := readLimitedArchiveEntry(strings.NewReader("three"), 5)
	if err != nil || string(got) != "three" {
		t.Fatalf("expected exact declared-size read, got %q err=%v", got, err)
	}
}

func TestCreateAndVerifyExportBundleRoundTrip(t *testing.T) {
	root, actions, queries, projectStore, _, eventsLog := newImportExportHarness(t)
	ctx := context.Background()
	now := actions.now()

	if err := projectStore.CreateProject(ctx, contracts.Project{Key: "APP", Name: "App", CreatedAt: now, SchemaVersion: contracts.CurrentSchemaVersion}); err != nil {
		t.Fatalf("create project: %v", err)
	}
	if _, err := actions.CreateTrackedTicket(ctx, contracts.TicketSnapshot{
		Project:       "APP",
		Title:         "Ship export",
		Type:          contracts.TicketTypeTask,
		Status:        contracts.StatusReady,
		Priority:      contracts.PriorityHigh,
		CreatedAt:     now,
		UpdatedAt:     now,
		SchemaVersion: contracts.CurrentSchemaVersion,
	}, contracts.Actor("human:owner"), "seed ticket"); err != nil {
		t.Fatalf("create ticket: %v", err)
	}

	created, err := actions.CreateExportBundle(ctx, "workspace", contracts.Actor("human:owner"), "export workspace")
	if err != nil {
		t.Fatalf("create export bundle: %v", err)
	}
	if created.Bundle.BundleID == "" || created.Bundle.Status != contracts.ExportBundleCreated || created.FileCount == 0 {
		t.Fatalf("unexpected export bundle detail: %#v", created)
	}
	for _, path := range []string{created.Bundle.ArtifactPath, created.Bundle.ManifestPath, created.Bundle.ChecksumPath, storage.ExportBundleFile(root, created.Bundle.BundleID)} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected export artifact %s: %v", path, err)
		}
	}

	detail, err := queries.ExportBundleDetail(ctx, created.Bundle.BundleID)
	if err != nil {
		t.Fatalf("query export bundle detail: %v", err)
	}
	if detail.Bundle.BundleID != created.Bundle.BundleID || detail.FileCount != created.FileCount {
		t.Fatalf("unexpected queried bundle detail: %#v", detail)
	}

	verifiedByID, err := actions.VerifyExportBundle(ctx, created.Bundle.BundleID, contracts.Actor("human:owner"), "verify export bundle")
	if err != nil {
		t.Fatalf("verify export bundle by id: %v", err)
	}
	if !verifiedByID.Verified || len(verifiedByID.Errors) != 0 {
		t.Fatalf("expected clean verification by id, got %#v", verifiedByID)
	}

	verifiedByPath, err := actions.VerifyExportBundle(ctx, created.Bundle.ArtifactPath, contracts.Actor("human:owner"), "verify export path")
	if err != nil {
		t.Fatalf("verify export bundle by path: %v", err)
	}
	if !verifiedByPath.Verified || len(verifiedByPath.Errors) != 0 {
		t.Fatalf("expected clean verification by path, got %#v", verifiedByPath)
	}

	events, err := eventsLog.StreamEvents(ctx, workspaceProjectKey, 0)
	if err != nil {
		t.Fatalf("stream workspace events: %v", err)
	}
	types := make([]contracts.EventType, 0, len(events))
	for _, event := range events {
		types = append(types, event.Type)
	}
	if !slices.Contains(types, contracts.EventExportCreated) || !slices.Contains(types, contracts.EventExportVerified) {
		t.Fatalf("expected export create/verify events, got %#v", types)
	}
}

func TestExportBundleIncludesGovernanceStores(t *testing.T) {
	_, actions, _, _, _, _ := newImportExportHarness(t)
	ctx := context.Background()
	if _, err := actions.SetClassification(ctx, "workspace", contracts.ClassificationConfidential, contracts.Actor("human:owner"), "label workspace"); err != nil {
		t.Fatalf("set workspace classification: %v", err)
	}
	if err := actions.RedactionRules.SaveRedactionRule(ctx, contracts.RedactionRule{
		RuleID:        "custom-redaction",
		Target:        contracts.RedactionTargetExport,
		FieldPath:     "*",
		MinLevel:      contracts.ClassificationRestricted,
		Action:        contracts.RedactionOmit,
		Reason:        "test redaction rule",
		SchemaVersion: contracts.CurrentSchemaVersion,
	}); err != nil {
		t.Fatalf("save redaction rule: %v", err)
	}
	if _, err := actions.CreateGovernancePack(ctx, GovernancePackCreateOptions{
		Name:             "Release quorum",
		ProtectedActions: []contracts.ProtectedAction{contracts.ProtectedActionTicketComplete},
		QuorumCount:      1,
	}, contracts.Actor("human:owner"), "create governance pack"); err != nil {
		t.Fatalf("create governance pack: %v", err)
	}
	if _, err := actions.ApplyGovernancePack(ctx, "release-quorum", "", contracts.Actor("human:owner"), "apply governance pack"); err != nil {
		t.Fatalf("apply governance pack: %v", err)
	}
	created, err := actions.CreateExportBundle(ctx, "workspace", contracts.Actor("human:owner"), "export workspace")
	if err != nil {
		t.Fatalf("create export bundle: %v", err)
	}
	names := exportBundleEntryNames(t, created.Bundle.ArtifactPath)
	for _, want := range []string{
		filepath.ToSlash(filepath.Join(".tracker", "governance", "packs", "release-quorum.toml")),
		filepath.ToSlash(filepath.Join(".tracker", "governance", "policies", "release-quorum.toml")),
		filepath.ToSlash(filepath.Join(".tracker", "classification", "labels", classificationLabelID(contracts.ClassifiedEntityWorkspace, "workspace")+".md")),
		filepath.ToSlash(filepath.Join(".tracker", "redaction", "rules", "custom-redaction.toml")),
	} {
		if !names[want] {
			t.Fatalf("expected export bundle to include %s; names=%#v", want, names)
		}
	}
}

func TestAtlasBundlePreviewApplyAndLifecycle(t *testing.T) {
	sourceRoot, sourceActions, _, sourceProjectStore, _, _ := newImportExportHarness(t)
	ctx := context.Background()
	now := sourceActions.now()

	if err := sourceProjectStore.CreateProject(ctx, contracts.Project{Key: "SRC", Name: "Source", CreatedAt: now, SchemaVersion: contracts.CurrentSchemaVersion}); err != nil {
		t.Fatalf("create source project: %v", err)
	}
	if _, err := sourceActions.CreateTrackedTicket(ctx, contracts.TicketSnapshot{
		Project:       "SRC",
		Title:         "Import me",
		Type:          contracts.TicketTypeTask,
		Status:        contracts.StatusReady,
		Priority:      contracts.PriorityHigh,
		CreatedAt:     now,
		UpdatedAt:     now,
		SchemaVersion: contracts.CurrentSchemaVersion,
	}, contracts.Actor("human:owner"), "seed source ticket"); err != nil {
		t.Fatalf("create source ticket: %v", err)
	}
	bundle, err := sourceActions.CreateExportBundle(ctx, "workspace", contracts.Actor("human:owner"), "export source")
	if err != nil {
		t.Fatalf("create source export bundle: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sourceRoot, ".tracker")); err != nil {
		t.Fatalf("expected source tracker dir: %v", err)
	}

	_, targetActions, _, _, targetTicketStore, targetEventsLog := newImportExportHarness(t)
	preview, err := targetActions.PreviewImport(ctx, bundle.Bundle.ArtifactPath, contracts.Actor("human:owner"), "preview atlas bundle")
	if err != nil {
		t.Fatalf("preview atlas bundle import: %v", err)
	}
	if preview.Job.Status != contracts.ImportJobPreviewed || preview.Plan.SourceType != contracts.ImportSourceAtlasBundle {
		t.Fatalf("unexpected preview result: %#v", preview)
	}
	if len(preview.Plan.Items) == 0 || preview.Plan.Items[0].TicketID != "SRC-1" {
		t.Fatalf("expected imported ticket in preview, got %#v", preview.Plan.Items)
	}

	applied, err := targetActions.ApplyImport(ctx, preview.Job.JobID, contracts.Actor("human:owner"), "apply atlas bundle")
	if err != nil {
		t.Fatalf("apply atlas bundle import: %v", err)
	}
	if applied.Job.Status != contracts.ImportJobApplied || applied.Job.PartialApplied {
		t.Fatalf("unexpected applied job state: %#v", applied.Job)
	}
	imported, err := targetTicketStore.GetTicket(ctx, "SRC-1")
	if err != nil {
		t.Fatalf("expected imported ticket: %v", err)
	}
	if imported.Project != "SRC" || imported.Title != "Import me" {
		t.Fatalf("unexpected imported ticket: %#v", imported)
	}

	events, err := targetEventsLog.StreamEvents(ctx, workspaceProjectKey, 0)
	if err != nil {
		t.Fatalf("stream target workspace events: %v", err)
	}
	types := make([]contracts.EventType, 0, len(events))
	for _, event := range events {
		types = append(types, event.Type)
	}
	for _, expected := range []contracts.EventType{contracts.EventImportPreviewed, contracts.EventImportValidated, contracts.EventImportStarted, contracts.EventImportApplied} {
		if !slices.Contains(types, expected) {
			t.Fatalf("expected import lifecycle event %s in %#v", expected, types)
		}
	}
}

func TestApplyImportFailsCleanlyWhenPreviewHasConflicts(t *testing.T) {
	sourceRoot, sourceActions, _, sourceProjectStore, _, _ := newImportExportHarness(t)
	ctx := context.Background()
	now := sourceActions.now()

	if err := sourceProjectStore.CreateProject(ctx, contracts.Project{Key: "APP", Name: "Source", CreatedAt: now, SchemaVersion: contracts.CurrentSchemaVersion}); err != nil {
		t.Fatalf("create source project: %v", err)
	}
	if _, err := sourceActions.CreateTrackedTicket(ctx, contracts.TicketSnapshot{
		Project:       "APP",
		Title:         "Existing ticket",
		Type:          contracts.TicketTypeTask,
		Status:        contracts.StatusReady,
		Priority:      contracts.PriorityMedium,
		CreatedAt:     now,
		UpdatedAt:     now,
		SchemaVersion: contracts.CurrentSchemaVersion,
	}, contracts.Actor("human:owner"), "seed source ticket"); err != nil {
		t.Fatalf("create source ticket: %v", err)
	}
	bundle, err := sourceActions.CreateExportBundle(ctx, "workspace", contracts.Actor("human:owner"), "export source")
	if err != nil {
		t.Fatalf("create source export bundle: %v", err)
	}
	if _, err := os.Stat(sourceRoot); err != nil {
		t.Fatalf("expected source root to exist: %v", err)
	}

	_, targetActions, targetQueries, targetProjectStore, _, targetEventsLog := newImportExportHarness(t)
	if err := targetProjectStore.CreateProject(ctx, contracts.Project{Key: "APP", Name: "Target", CreatedAt: now, SchemaVersion: contracts.CurrentSchemaVersion}); err != nil {
		t.Fatalf("create target project: %v", err)
	}
	if _, err := targetActions.CreateTrackedTicket(ctx, contracts.TicketSnapshot{
		Project:       "APP",
		Title:         "Already here",
		Type:          contracts.TicketTypeTask,
		Status:        contracts.StatusReady,
		Priority:      contracts.PriorityHigh,
		CreatedAt:     now,
		UpdatedAt:     now,
		SchemaVersion: contracts.CurrentSchemaVersion,
	}, contracts.Actor("human:owner"), "seed target ticket"); err != nil {
		t.Fatalf("create target ticket: %v", err)
	}

	preview, err := targetActions.PreviewImport(ctx, bundle.Bundle.ArtifactPath, contracts.Actor("human:owner"), "preview conflict bundle")
	if err != nil {
		t.Fatalf("preview conflict bundle: %v", err)
	}
	if len(preview.Plan.Conflicts) == 0 {
		t.Fatalf("expected preview conflicts, got %#v", preview.Plan)
	}
	if _, err := targetActions.ApplyImport(ctx, preview.Job.JobID, contracts.Actor("human:owner"), "apply conflict bundle"); err == nil || apperr.CodeOf(err) != apperr.CodeConflict {
		t.Fatalf("expected conflict apply failure, got %v", err)
	}

	job, err := targetQueries.ImportJobDetail(ctx, preview.Job.JobID)
	if err != nil {
		t.Fatalf("load failed import job: %v", err)
	}
	if job.Job.Status != contracts.ImportJobFailed || job.Job.PartialApplied {
		t.Fatalf("unexpected failed import job: %#v", job.Job)
	}

	events, err := targetEventsLog.StreamEvents(ctx, workspaceProjectKey, 0)
	if err != nil {
		t.Fatalf("stream target workspace events: %v", err)
	}
	types := make([]contracts.EventType, 0, len(events))
	for _, event := range events {
		types = append(types, event.Type)
	}
	if !slices.Contains(types, contracts.EventImportFailed) {
		t.Fatalf("expected import.failed event, got %#v", types)
	}
}

func TestPreviewImportRejectsPathTraversalBundle(t *testing.T) {
	root, actions, _, _, _, _ := newImportExportHarness(t)
	ctx := context.Background()
	archivePath := filepath.Join(t.TempDir(), "malicious.tar.gz")

	if err := writeTestBundle(archivePath, map[string][]byte{
		"manifest.json": mustJSON(t, bundleManifest{
			FormatVersion: "v1",
			BundleID:      "bundle_bad",
			Scope:         "workspace",
			CreatedAt:     actions.now(),
			Files: []bundleFileRecord{
				{Path: "../escape.txt", SHA256: strings.Repeat("0", 64), Size: int64(len("boom"))},
			},
		}),
		"../escape.txt": []byte("boom"),
	}); err != nil {
		t.Fatalf("write malicious bundle: %v", err)
	}

	if _, err := actions.PreviewImport(ctx, archivePath, contracts.Actor("human:owner"), "preview malicious bundle"); err == nil || apperr.CodeOf(err) != apperr.CodeInvalidInput {
		t.Fatalf("expected invalid input for traversal bundle, got %v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("expected workspace root to remain intact: %v", err)
	}
}

func TestAllowedAtlasBundleImportPathRejectsHooksAndSSH(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{path: "projects/APP/tickets/APP-1.md", want: true},
		{path: ".tracker/config.toml", want: true},
		{path: ".tracker/managed-mode.json", want: true},
		{path: ".tracker/agents/builder-1.md", want: true},
		{path: ".tracker/events/workspace.jsonl", want: true},
		{path: ".git/hooks/pre-commit", want: false},
		{path: ".ssh/authorized_keys", want: false},
		{path: "projects/.git/hooks/post-checkout", want: false},
		{path: ".gnupg/secring.gpg", want: false},
		{path: "projects/.hg/store", want: false},
		{path: "projects/.svn/entries", want: false},
		{path: "projects/APP/.GiT/hooks/pre-commit", want: false},
		{path: "projects/.SSH/authorized_keys", want: false},
		{path: "projects/.GnuPG/secring.gpg", want: false},
		{path: "projects/.HG/store", want: false},
		{path: "projects/.SVN/entries", want: false},
		{path: "projects/APP/.git./hooks/pre-commit", want: false},
		{path: "projects/APP/.ssh /authorized_keys", want: false},
		{path: "AGENTS.md", want: false},
		{path: "../escape.txt", want: false},
		{path: "/escape.txt", want: false},
		{path: ".tracker/config.toml/extra", want: false},
	}
	for _, tc := range cases {
		if got := allowedAtlasBundleImportPath(tc.path); got != tc.want {
			t.Fatalf("allowedAtlasBundleImportPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestPreviewAndApplyRejectGitHooksAndSSH(t *testing.T) {
	root, actions, _, _, _, _ := newImportExportHarness(t)
	ctx := context.Background()
	ticket := []byte("---\nid: SRC-1\nproject: SRC\ntitle: Import me\n---\n")
	hook := []byte("#!/bin/sh\necho planted\n")
	key := []byte("ssh-ed25519 AAAA planted-key\n")
	archivePath := filepath.Join(t.TempDir(), "plant.tar.gz")
	if err := writeTestBundle(archivePath, map[string][]byte{
		"manifest.json": mustJSON(t, bundleManifest{
			FormatVersion: "v1",
			BundleID:      "bundle_plant",
			Scope:         "workspace",
			CreatedAt:     actions.now(),
			Files: []bundleFileRecord{
				{Path: "projects/SRC/tickets/SRC-1.md", SHA256: strings.Repeat("0", 64), Size: int64(len(ticket))},
				{Path: ".git/hooks/pre-commit", SHA256: strings.Repeat("1", 64), Size: int64(len(hook))},
				{Path: ".ssh/authorized_keys", SHA256: strings.Repeat("2", 64), Size: int64(len(key))},
			},
		}),
		"projects/SRC/tickets/SRC-1.md": ticket,
		".git/hooks/pre-commit":         hook,
		".ssh/authorized_keys":          key,
	}); err != nil {
		t.Fatalf("write planted bundle: %v", err)
	}

	preview, err := actions.PreviewImport(ctx, archivePath, contracts.Actor("human:owner"), "preview planted bundle")
	if err != nil {
		t.Fatalf("preview planted bundle: %v", err)
	}
	if !hasImportPlanErrorPrefix(preview.Plan.Errors, "disallowed_bundle_path:.git/hooks/pre-commit") {
		t.Fatalf("expected hook allowlist error, got %#v", preview.Plan.Errors)
	}
	if !hasImportPlanErrorPrefix(preview.Plan.Errors, "disallowed_bundle_path:.ssh/authorized_keys") {
		t.Fatalf("expected ssh allowlist error, got %#v", preview.Plan.Errors)
	}
	if _, err := actions.ApplyImport(ctx, preview.Job.JobID, contracts.Actor("human:owner"), "apply planted bundle"); err == nil {
		t.Fatal("expected apply to refuse a planted hook/ssh bundle")
	}
	assertNotPlanted(t, root, filepath.Join(".git", "hooks", "pre-commit"), filepath.Join(".ssh", "authorized_keys"))
}

func TestApplyAtlasBundleImportRejectsExtraArchiveHooks(t *testing.T) {
	root := t.TempDir()
	ticket := []byte("---\nid: APP-1\nproject: APP\ntitle: Keep me\n---\n")
	hook := []byte("#!/bin/sh\necho extra\n")
	archivePath := filepath.Join(t.TempDir(), "extra-hook.tar.gz")
	if err := writeTestBundle(archivePath, map[string][]byte{
		"manifest.json": mustJSON(t, bundleManifest{
			FormatVersion: "v1",
			BundleID:      "bundle_extra_hook",
			Scope:         "workspace",
			CreatedAt:     time.Date(2026, 3, 27, 9, 0, 0, 0, time.UTC),
			Files: []bundleFileRecord{
				{Path: "projects/APP/tickets/APP-1.md", SHA256: strings.Repeat("0", 64), Size: int64(len(ticket))},
			},
		}),
		"projects/APP/tickets/APP-1.md": ticket,
		".git/hooks/post-checkout":      hook,
	}); err != nil {
		t.Fatalf("write extra-hook bundle: %v", err)
	}

	err := applyAtlasBundleImport(context.Background(), root, ImportPlan{
		SourcePath: archivePath,
		SourceType: contracts.ImportSourceAtlasBundle,
	})
	if err == nil || apperr.CodeOf(err) != apperr.CodeInvalidInput || !strings.Contains(err.Error(), "disallowed_bundle_path:.git/hooks/post-checkout") {
		t.Fatalf("expected extra hook rejection, got %v", err)
	}
	assertNotPlanted(t, root, filepath.Join(".git", "hooks", "post-checkout"), filepath.Join("projects", "APP", "tickets", "APP-1.md"))
}

func TestApplyAtlasBundleImportRejectsExistingDestinationSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "projects", "escape")); err != nil {
		t.Fatal(err)
	}
	ticket := []byte("---\nid: ESC-1\nproject: escape\ntitle: planted\n---\n")
	archivePath := filepath.Join(t.TempDir(), "symlink-escape.tar.gz")
	if err := writeTestBundle(archivePath, map[string][]byte{
		"manifest.json": mustJSON(t, bundleManifest{
			FormatVersion: "v1",
			BundleID:      "bundle_symlink_escape",
			Scope:         "workspace",
			CreatedAt:     time.Date(2026, 3, 27, 9, 0, 0, 0, time.UTC),
			Files: []bundleFileRecord{
				{Path: "projects/escape/tickets/ESC-1.md", SHA256: strings.Repeat("0", 64), Size: int64(len(ticket))},
			},
		}),
		"projects/escape/tickets/ESC-1.md": ticket,
	}); err != nil {
		t.Fatalf("write symlink-escape bundle: %v", err)
	}

	err := applyAtlasBundleImport(context.Background(), root, ImportPlan{
		SourcePath: archivePath,
		SourceType: contracts.ImportSourceAtlasBundle,
	})
	if err == nil {
		t.Fatal("expected destination symlink rejection")
	}
	if !strings.Contains(err.Error(), "symlink_rejected") && !strings.Contains(err.Error(), "path escapes the workspace") {
		t.Fatalf("expected destination symlink rejection, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "tickets", "ESC-1.md")); !os.IsNotExist(err) {
		t.Fatalf("expected outside target not to be written, stat err=%v", err)
	}
	assertNotPlanted(t, root, filepath.Join("projects", "escape", "tickets", "ESC-1.md"))
}

func hasImportPlanErrorPrefix(errors []string, prefix string) bool {
	for _, item := range errors {
		if item == prefix || strings.HasPrefix(item, prefix) {
			return true
		}
	}
	return false
}

func assertNotPlanted(t *testing.T, root string, rels ...string) {
	t.Helper()
	for _, rel := range rels {
		if _, err := os.Stat(filepath.Join(root, rel)); !os.IsNotExist(err) {
			t.Fatalf("expected %s not to be written, stat err=%v", rel, err)
		}
	}
}

func TestPreviewImportRejectsAbsolutePathBundle(t *testing.T) {
	_, actions, _, _, _, _ := newImportExportHarness(t)
	ctx := context.Background()
	archivePath := filepath.Join(t.TempDir(), "absolute.tar.gz")

	if err := writeTestBundle(archivePath, map[string][]byte{
		"manifest.json": mustJSON(t, bundleManifest{
			FormatVersion: "v1",
			BundleID:      "bundle_absolute",
			Scope:         "workspace",
			CreatedAt:     actions.now(),
			Files: []bundleFileRecord{
				{Path: "/escape.txt", SHA256: strings.Repeat("0", 64), Size: int64(len("boom"))},
			},
		}),
		"/escape.txt": []byte("boom"),
	}); err != nil {
		t.Fatalf("write absolute bundle: %v", err)
	}

	if _, err := actions.PreviewImport(ctx, archivePath, contracts.Actor("human:owner"), "preview absolute bundle"); err == nil || apperr.CodeOf(err) != apperr.CodeInvalidInput {
		t.Fatalf("expected invalid input for absolute path bundle, got %v", err)
	}
}

func TestPreviewImportRejectsSymlinkBundle(t *testing.T) {
	_, actions, _, _, _, _ := newImportExportHarness(t)
	ctx := context.Background()
	archivePath := filepath.Join(t.TempDir(), "symlink.tar.gz")

	if err := writeTestBundleEntries(archivePath, []testTarEntry{
		{
			Header: tar.Header{
				Name:     "manifest.json",
				Mode:     0o644,
				Size:     int64(len(mustJSON(t, bundleManifest{FormatVersion: "v1", BundleID: "bundle_symlink", Scope: "workspace", CreatedAt: actions.now()}))),
				ModTime:  time.Now().UTC(),
				Typeflag: tar.TypeReg,
			},
			Body: mustJSON(t, bundleManifest{FormatVersion: "v1", BundleID: "bundle_symlink", Scope: "workspace", CreatedAt: actions.now()}),
		},
		{
			Header: tar.Header{
				Name:     "linked.txt",
				Typeflag: tar.TypeSymlink,
				Linkname: "target.txt",
				ModTime:  time.Now().UTC(),
			},
		},
	}); err != nil {
		t.Fatalf("write symlink bundle: %v", err)
	}

	if _, err := actions.PreviewImport(ctx, archivePath, contracts.Actor("human:owner"), "preview symlink bundle"); err == nil || apperr.CodeOf(err) != apperr.CodeInvalidInput || !strings.Contains(err.Error(), "bundle_symlink_rejected") {
		t.Fatalf("expected symlink rejection, got %v", err)
	}
}

func TestPreviewImportRejectsHardlinkBundle(t *testing.T) {
	_, actions, _, _, _, _ := newImportExportHarness(t)
	ctx := context.Background()
	archivePath := filepath.Join(t.TempDir(), "hardlink.tar.gz")

	if err := writeTestBundleEntries(archivePath, []testTarEntry{
		{
			Header: tar.Header{
				Name:     "manifest.json",
				Mode:     0o644,
				Size:     int64(len(mustJSON(t, bundleManifest{FormatVersion: "v1", BundleID: "bundle_hardlink", Scope: "workspace", CreatedAt: actions.now()}))),
				ModTime:  time.Now().UTC(),
				Typeflag: tar.TypeReg,
			},
			Body: mustJSON(t, bundleManifest{FormatVersion: "v1", BundleID: "bundle_hardlink", Scope: "workspace", CreatedAt: actions.now()}),
		},
		{
			Header: tar.Header{
				Name:     "linked.txt",
				Typeflag: tar.TypeLink,
				Linkname: "target.txt",
				ModTime:  time.Now().UTC(),
			},
		},
	}); err != nil {
		t.Fatalf("write hardlink bundle: %v", err)
	}

	if _, err := actions.PreviewImport(ctx, archivePath, contracts.Actor("human:owner"), "preview hardlink bundle"); err == nil || apperr.CodeOf(err) != apperr.CodeInvalidInput || !strings.Contains(err.Error(), "bundle_hardlink_rejected") {
		t.Fatalf("expected hardlink rejection, got %v", err)
	}
}

func TestPreviewImportRejectsCompressionBombBundle(t *testing.T) {
	_, actions, _, _, _, _ := newImportExportHarness(t)
	ctx := context.Background()
	archivePath := filepath.Join(t.TempDir(), "bomb.tar.gz")
	huge := bytes.Repeat([]byte("0"), 1<<20)

	if err := writeTestBundle(archivePath, map[string][]byte{
		"manifest.json": mustJSON(t, bundleManifest{
			FormatVersion: "v1",
			BundleID:      "bundle_bomb",
			Scope:         "workspace",
			CreatedAt:     actions.now(),
			Files: []bundleFileRecord{
				{Path: "projects/APP/tickets/APP-1.md", SHA256: strings.Repeat("0", 64), Size: int64(len(huge))},
			},
		}),
		"projects/APP/tickets/APP-1.md": huge,
	}); err != nil {
		t.Fatalf("write compression bomb bundle: %v", err)
	}

	if _, err := actions.PreviewImport(ctx, archivePath, contracts.Actor("human:owner"), "preview compression bomb"); err == nil || apperr.CodeOf(err) != apperr.CodeInvalidInput || !strings.Contains(err.Error(), "compression ratio limit") {
		t.Fatalf("expected compression ratio rejection, got %v", err)
	}
}

func TestPreviewImportRejectsOverfullBundle(t *testing.T) {
	_, actions, _, _, _, _ := newImportExportHarness(t)
	ctx := context.Background()
	archivePath := filepath.Join(t.TempDir(), "overfull.tar.gz")

	files := map[string][]byte{
		"manifest.json": mustJSON(t, bundleManifest{FormatVersion: "v1", BundleID: "bundle_overfull", Scope: "workspace", CreatedAt: actions.now()}),
	}
	for i := 0; i < bundleArchiveMaxFiles+1; i++ {
		files[fmt.Sprintf("projects/APP/tickets/APP-%d.md", i)] = []byte("x")
	}
	if err := writeTestBundle(archivePath, files); err != nil {
		t.Fatalf("write overfull bundle: %v", err)
	}

	if _, err := actions.PreviewImport(ctx, archivePath, contracts.Actor("human:owner"), "preview overfull bundle"); err == nil || apperr.CodeOf(err) != apperr.CodeInvalidInput || !strings.Contains(err.Error(), "file count limit") {
		t.Fatalf("expected file count rejection, got %v", err)
	}
}

func newImportExportHarness(t *testing.T) (string, *ActionService, *QueryService, mdstore.ProjectStore, mdstore.TicketStore, *eventstore.Log) {
	t.Helper()
	root := t.TempDir()
	now := time.Date(2026, 3, 27, 9, 0, 0, 0, time.UTC)

	projectStore := mdstore.ProjectStore{RootDir: root}
	ticketStore := mdstore.TicketStore{RootDir: root, Clock: func() time.Time { return now }}
	eventsLog := &eventstore.Log{RootDir: root}
	projection, err := sqlitestore.Open(filepath.Join(storage.TrackerDir(root), "index.sqlite"), ticketStore, eventsLog)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = projection.Close() })

	actions := NewActionService(root, projectStore, ticketStore, eventsLog, projection, func() time.Time { return now }, FileLockManager{Root: root}, nil, nil)
	queries := NewQueryService(root, projectStore, ticketStore, eventsLog, projection, func() time.Time { return now })
	return root, actions, queries, projectStore, ticketStore, eventsLog
}

func writeTestBundle(path string, files map[string][]byte) error {
	entries := make([]testTarEntry, 0, len(files))
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		raw := files[name]
		entries = append(entries, testTarEntry{
			Header: tar.Header{Name: name, Mode: 0o644, Size: int64(len(raw)), ModTime: time.Now().UTC(), Typeflag: tar.TypeReg},
			Body:   raw,
		})
	}
	return writeTestBundleEntries(path, entries)
}

type testTarEntry struct {
	Header tar.Header
	Body   []byte
}

func writeTestBundleEntries(path string, entries []testTarEntry) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()

	gz := gzip.NewWriter(file)
	defer gz.Close()
	tw := tar.NewWriter(gz)
	defer tw.Close()

	for _, entry := range entries {
		if err := tw.WriteHeader(&entry.Header); err != nil {
			return err
		}
		if len(entry.Body) == 0 {
			continue
		}
		if _, err := tw.Write(entry.Body); err != nil {
			return err
		}
	}
	return nil
}

func exportBundleEntryNames(t *testing.T, path string) map[string]bool {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open export bundle: %v", err)
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatalf("read export gzip: %v", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	names := map[string]bool{}
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read export tar: %v", err)
		}
		names[filepath.ToSlash(header.Name)] = true
	}
	return names
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal json: %v", err)
	}
	return raw
}

func TestStructuredImportPreflightsAllRowsAndLinks(t *testing.T) {
	tests := []struct{ name, body, issue string }{
		{"duplicate.csv", "Issue Key,Summary\nXYZ-1,One\n xyz-1 ,Two\n", "rows 2 and 3"},
		{"missing.csv", "Issue Key,Summary,Blocks\nXYZ-1,One,XYZ-9\n", "XYZ-9"},
		{"cycle.csv", "Issue Key,Summary,Blocks\nXYZ-1,One,XYZ-2\nXYZ-2,Two,XYZ-1\n", "cycle"},
		{"bad.csv", "Issue Key,Summary\nXYZ-1,One\nXYZ-2,\n", "row 3"},
		{"duplicate.json", `[{"number":1,"title":"First"},{"number":1,"title":"Last"}]`, "rows 1 and 2"},
		{"bad.json", `[{"number":1,"title":"First"},{"title":"Last"}]`, "row 2"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			root, actions, _, projects, tickets, _ := newImportExportHarness(t)
			ctx := context.Background()
			source := filepath.Join(root, test.name)
			if err := os.WriteFile(source, []byte(test.body), 0600); err != nil {
				t.Fatal(err)
			}
			view, err := actions.PreviewImport(ctx, source, "human:owner", "preview")
			if err != nil || !strings.Contains(strings.Join(view.Job.Errors, " "), test.issue) {
				t.Fatalf("preview: %v %v", err, view.Job.Errors)
			}
			apply, err := actions.ApplyImport(ctx, view.Job.JobID, "human:owner", "apply")
			if err == nil || apply.Job.PartialApplied {
				t.Fatalf("partial import: %v %v", apply.Job, err)
			}
			if rows, err := tickets.ListTickets(ctx, contracts.TicketListOptions{}); err != nil || len(rows) != 0 {
				t.Fatalf("unexpected tickets: %v %v", rows, err)
			}
			if rows, err := projects.ListProjects(ctx); err != nil || len(rows) != 0 {
				t.Fatalf("unexpected projects: %v %v", rows, err)
			}
		})
	}
}

func TestJiraImportLinksBothDirectionsAfterCreation(t *testing.T) {
	root, actions, queries, _, tickets, _ := newImportExportHarness(t)
	ctx := context.Background()
	const source = "Issue Key,Summary,Status,Blocks,Blocked By\nAPP-1,Middle,ready,APP-2,APP-3\nAPP-2,Last,ready,,APP-1\nAPP-3,First,ready,,\n"
	path := filepath.Join(root, "links.csv")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	view, err := actions.PreviewImport(ctx, path, "human:owner", "preview")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := actions.ApplyImport(ctx, view.Job.JobID, "human:owner", "apply"); err != nil {
		t.Fatalf("apply %v: %v", err, view.Job.Errors)
	}
	for _, row := range []struct{ id, blocks, blockedBy string }{{"APP-1", "APP-2", "APP-3"}, {"APP-2", "", "APP-1"}, {"APP-3", "APP-1", ""}} {
		ticket, err := tickets.GetTicket(ctx, row.id)
		if err != nil || strings.Join(ticket.Blocks, ",") != row.blocks || strings.Join(ticket.BlockedBy, ",") != row.blockedBy {
			t.Fatalf("wrong dependency: %v %v", ticket, err)
		}
	}
	first, err := tickets.GetTicket(ctx, "APP-3")
	if err != nil {
		t.Fatal(err)
	}
	first.Status = contracts.StatusDone
	if _, err := actions.SaveTrackedTicket(ctx, first, "human:owner", "complete prerequisite"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]contracts.Status{"APP-1": "ready", "APP-2": "blocked"} {
		detail, err := queries.TicketDetail(ctx, id)
		if err != nil || detail.BoardStatus != want {
			t.Fatalf("%s expected %s: %v, %s", id, want, err, detail.BoardStatus)
		}
	}
}

func TestImportRechecksTargetUnderApplyLock(t *testing.T) {
	ctx := context.Background()
	root, actions, _, projects, tickets, _ := newImportExportHarness(t)
	source := filepath.Join(root, "new.csv")
	if err := os.WriteFile(source, []byte("Issue Key,Summary\nXYZ-1,Do not create\nAPP-1,Late collision\n"), 0600); err != nil {
		t.Fatal(err)
	}
	preview, err := actions.PreviewImport(ctx, source, "human:owner", "preview")
	if err != nil || len(preview.Job.Errors) > 0 {
		t.Fatalf("unexpected preview error: %v %v", preview.Job.Errors, err)
	}
	seedSyncWorkspace(t, ctx, actions, projects)
	result, err := actions.ApplyImport(ctx, preview.Job.JobID, "human:owner", "apply")
	if err == nil || result.Job.PartialApplied || !strings.Contains(strings.Join(result.Job.Errors, " "), "APP-1") {
		t.Fatalf("late collision: %v %v", result.Job, err)
	}
	if _, err := tickets.GetTicket(ctx, "XYZ-1"); err == nil {
		t.Fatal("created first ticket before checking last row")
	}
}

func TestJiraImportRequiresFreshPreviewForLegacyLinks(t *testing.T) {
	ctx := context.Background()
	root, actions, _, projects, _, _ := newImportExportHarness(t)
	source := filepath.Join(root, "old.csv")
	if err := os.WriteFile(source, []byte("Issue Key,Summary,Blocks\nAPP-1,First,APP-2\nAPP-2,Second,\n"), 0600); err != nil {
		t.Fatal(err)
	}
	view, err := actions.PreviewImport(ctx, source, "human:owner", "preview")
	if err != nil {
		t.Fatal(err)
	}
	view.Plan.DirectedJiraLinks = false
	view.Plan.Items[0].BlockedBy, view.Plan.Items[0].Blocks = view.Plan.Items[0].Blocks, nil
	if err := writeImportPlan(view.Job.ConflictLogPath, view.Plan); err != nil {
		t.Fatal(err)
	}
	if _, err := actions.ApplyImport(ctx, view.Job.JobID, "human:owner", "apply"); err == nil || !strings.Contains(err.Error(), "Preview the CSV again") {
		t.Fatalf("expected guidance on old plans, got %v", err)
	}
	if rows, err := projects.ListProjects(ctx); err != nil || len(rows) != 0 {
		t.Fatalf("unexpected projects: %v %v", rows, err)
	}
}

func TestImportPreflightsInvalidExistingLinkEndpoint(t *testing.T) {
	ctx := context.Background()
	root, actions, _, projects, tickets, _ := newImportExportHarness(t)
	seedSyncWorkspace(t, ctx, actions, projects)
	if err := replaceFrontmatterValue(storage.TicketFile(root, "APP", "APP-1"), "title", `""`); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "links.csv")
	if err := os.WriteFile(source, []byte("Issue Key,Summary,Blocks\nAPP-2,New ticket,APP-1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	view, err := actions.PreviewImport(ctx, source, "human:owner", "preview")
	if err != nil || !strings.Contains(strings.Join(view.Job.Errors, " "), "APP-1") {
		t.Fatalf("missing invalid link target diagnostic: %v %v", view.Job.Errors, err)
	}
	if result, err := actions.ApplyImport(ctx, view.Job.JobID, "human:owner", "apply"); err == nil || result.Job.PartialApplied {
		t.Fatalf("expected rejection before applying: %v %v", result.Job, err)
	}
	if _, err := tickets.GetTicket(ctx, "APP-2"); err == nil {
		t.Fatal("new ticket created before validation")
	}
}
