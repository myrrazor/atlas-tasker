package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/myrrazor/atlas-tasker/internal/apperr"
	"github.com/myrrazor/atlas-tasker/internal/contracts"
	"github.com/myrrazor/atlas-tasker/internal/storage"
	modernsqlite "modernc.org/sqlite"
)

const ticketSelectColumns = `
	id, project, title, type, status, priority, parent, labels_json, assignee, reviewer,
	blocked_by_json, blocks_json, created_at, updated_at, schema_version, archived,
	summary, description, acceptance_json, notes, policy_json, review_state,
	lease_actor, lease_kind, lease_acquired_at, lease_expires_at, lease_heartbeat_at,
	template, skill_hint, blueprint, progress_json,
	required_capabilities_json, dispatch_mode, allow_parallel_runs, runbook,
	latest_run_id, latest_handoff_id, open_gate_ids_json, last_dispatch_at,
	change_ids_json, change_ready_state, change_ready_reasons_json, permission_profiles_json,
	protected, sensitive, schedule_json
`

// Store is a SQLite-backed projection and query engine.
type Store struct {
	Path string
	DB   *sql.DB
	// tx is set only on a private copy while applying an atomic update.
	tx           *sql.Tx
	TicketSource contracts.TicketStore
	EventSource  contracts.EventLog
	// Root is the workspace root, used to fingerprint the sources this
	// projection was built from. Leave it empty and none of the freshness
	// bookkeeping runs — handy for stores opened without sources.
	Root string
	// live is one long-lived connection for PRAGMA data_version. It is a
	// pointer so transaction copies of Store share it. Closing a separate
	// fd on the database or its wal/shm files drops this process's POSIX
	// locks, so generation must come from a connection SQLite already owns.
	live *liveConn
}

// liveConn is the process's generation reader. Do not Close it on the poll
// path: database/sql Conn.Close returns the connection to the pool, and any
// real close of a sqlite fd drops every fcntl lock this process holds.
// indexInfo and shmInfo are the files this connection opened. A delete plus
// reindex replaces the index inode; the pinned connection would otherwise
// keep reading the unlinked file.
type liveConn struct {
	mu        sync.Mutex
	conn      *sql.Conn
	indexInfo os.FileInfo
	shmInfo   os.FileInfo
}

// sqliteDriver is a private modernc driver so every pooled connection can
// persist its WAL files. The process-wide "sqlite" driver is left alone.
const sqliteDriver = "atlas-sqlite"

var registerAtlasSQLite sync.Once

const sourceFingerprintKey = "source_fingerprint"

var _ contracts.ProjectionStore = (*Store)(nil)

func Open(path string, ticketSource contracts.TicketStore, eventSource contracts.EventLog) (*Store, error) {
	return open(path, ticketSource, eventSource, true)
}

func open(path string, ticketSource contracts.TicketStore, eventSource contracts.EventLog, discardOrphans bool) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create sqlite dir: %w", err)
	}
	if discardOrphans {
		if err := discardOrphanedSidecars(path); err != nil {
			return nil, err
		}
	}
	db, err := openDB(path)
	if err != nil {
		return nil, err
	}
	store := &Store{Path: path, DB: db, TicketSource: ticketSource, EventSource: eventSource, live: &liveConn{}}
	if err := store.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

// discardOrphanedSidecars removes -wal and -shm when the main index file is
// already gone. Those sidecars belong to the deleted database. Replaying them
// onto a new file returns SQLITE_IOERR_SHORT_READ while a live server still
// holds that shm, which is also how a later reopen shares the inode and
// SIGBUSes. The projection is rebuilt from markdown and events. Unlink does
// not truncate an inode the server still has mapped.
func discardOrphanedSidecars(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat index: %w", err)
	}
	return removeIndexSidecars(path)
}

// removeIndexSidecars unlinks the wal and shm directory entries. An open
// mapping keeps its inode; the next create gets a new file.
func removeIndexSidecars(path string) error {
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove index%s: %w", suffix, err)
		}
	}
	return nil
}

func openDB(path string) (*sql.DB, error) {
	// Driver DSN pragmas run on every pooled connection, with busy_timeout
	// first. Match the workspace writer lock's existing five-second wait.
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve sqlite path: %w", err)
	}
	dsn := url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
	params := url.Values{}
	params.Set("_txlock", "immediate")
	params.Add("_pragma", "busy_timeout(5000)")
	params.Add("_pragma", "synchronous(NORMAL)")
	dsn.RawQuery = params.Encode()
	registerAtlasSQLite.Do(func() {
		drv := &modernsqlite.Driver{}
		drv.RegisterConnectionHook(func(conn modernsqlite.ExecQuerierContext, _ string) error {
			fc, ok := conn.(modernsqlite.FileControl)
			if !ok {
				return fmt.Errorf("sqlite connection has no file control")
			}
			// The last connection out of a pool checkpoints and, unless this
			// is set, deletes the wal and shm by path. A retired pool's path
			// is the live index, so that delete removes the replacement's
			// sidecars.
			_, err := fc.FileControlPersistWAL("main", 1)
			return err
		})
		sql.Register(sqliteDriver, drv)
	})
	db, err := sql.Open(sqliteDriver, dsn.String())
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// SQLite can reject a concurrent WAL conversion without invoking its busy
	// handler. Retry that setup step using the workspace lock's existing wait
	// and poll interval, rather than failing a simultaneous first open.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		_, err := db.ExecContext(ctx, `PRAGMA journal_mode=WAL;`)
		if err == nil {
			break
		}
		var sqliteErr *modernsqlite.Error
		if !errors.As(err, &sqliteErr) || sqliteErr.Code()&0xff != 5 {
			_ = db.Close()
			return nil, fmt.Errorf("set journal mode: %w", err)
		}
		select {
		case <-ctx.Done():
			_ = db.Close()
			return nil, apperr.Wrap(apperr.CodeBusy, err, "index is busy while enabling WAL")
		case <-time.After(50 * time.Millisecond):
		}
	}
	return db, nil
}

// lockDB keeps pool retirement from racing with operation startup. Once a
// query or transaction has started, database/sql retains its driver connection
// until rows are closed or the transaction completes.
func (s *Store) lockDB() (*sql.DB, func()) {
	if s.live == nil {
		return s.DB, func() {}
	}
	s.live.mu.Lock()
	return s.DB, s.live.mu.Unlock
}

func (s *Store) execContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if s.tx != nil {
		return s.tx.ExecContext(ctx, query, args...)
	}
	db, unlock := s.lockDB()
	defer unlock()
	return db.ExecContext(ctx, query, args...)
}

func (s *Store) queryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if s.tx != nil {
		return s.tx.QueryContext(ctx, query, args...)
	}
	db, unlock := s.lockDB()
	defer unlock()
	return db.QueryContext(ctx, query, args...)
}

func (s *Store) queryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if s.tx != nil {
		return s.tx.QueryRowContext(ctx, query, args...)
	}
	db, unlock := s.lockDB()
	defer unlock()
	return db.QueryRowContext(ctx, query, args...)
}

func (s *Store) inTransaction(ctx context.Context, update func(*Store) error) error {
	db, unlock := s.lockDB()
	tx, err := db.BeginTx(ctx, nil)
	unlock()
	if err != nil {
		return fmt.Errorf("begin projection update: %w", err)
	}
	defer tx.Rollback()
	working := *s
	working.tx = tx
	if err := update(&working); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit projection update: %w", err)
	}
	return nil
}

// IsCorrupt reports whether err is sqlite refusing the index file itself
// (truncated, overwritten, or not sqlite at all). Matching message text is
// ugly, but it survives driver upgrades better than poking at driver-private
// error codes.
func IsCorrupt(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "file is not a database") || strings.Contains(msg, "database disk image is malformed")
}

func (s *Store) Close() error {
	if s.live != nil {
		s.live.mu.Lock()
		if s.live.conn != nil {
			_ = s.live.conn.Close()
			s.live.conn = nil
		}
		s.live.mu.Unlock()
	}
	if s.DB == nil {
		return nil
	}
	return s.DB.Close()
}

func sameFile(path string, prev os.FileInfo) bool {
	if prev == nil {
		return false
	}
	cur, err := os.Lstat(path)
	if err != nil {
		return false
	}
	return os.SameFile(prev, cur)
}

func (s *Store) noteIndexFilesLocked() {
	if info, err := os.Lstat(s.Path); err == nil {
		s.live.indexInfo = info
	}
	if info, err := os.Lstat(s.Path + "-shm"); err == nil {
		s.live.shmInfo = info
	}
}

// indexReplacedLocked reports whether the path names a different file from
// the one the pinned connection opened. A missing path is not a replacement
// yet: reindex may still be creating it. Stat does not open the database, so
// it does not drop this process's locks.
func (s *Store) indexReplacedLocked() bool {
	if s.live.indexInfo == nil {
		return false
	}
	cur, err := os.Lstat(s.Path)
	if err != nil {
		return false
	}
	return !os.SameFile(s.live.indexInfo, cur)
}

// reopenIndexLocked swaps the pool onto the index file that now occupies
// Path. Connections persist their wal files, so closing the retired pool
// cannot unlink the replacement's wal or shm by path. If the replacement
// left the previous shm in place (the main file was swapped and the sidecars
// were not), those sidecars belong to the old database and are removed
// before the new pool opens them. Unlink does not truncate an inode this
// process still has mapped, and the new pool then gets its own shm, so
// closing the old pool does not drop the new pool's locks.
func (s *Store) reopenIndexLocked() error {
	if sameFile(s.Path+"-shm", s.live.shmInfo) {
		if err := removeIndexSidecars(s.Path); err != nil {
			return err
		}
		// Unlink failed or the same shm is still at the path. Opening another
		// pool on that inode and closing it would drop this process's locks.
		if sameFile(s.Path+"-shm", s.live.shmInfo) {
			return fmt.Errorf("replaced index still uses the previous -shm file")
		}
	}
	fresh, err := openDB(s.Path)
	if err != nil {
		return err
	}
	if sameFile(s.Path+"-shm", s.live.shmInfo) {
		_ = fresh.Close()
		return fmt.Errorf("replaced index still uses the previous -shm file")
	}
	pinned := s.live.conn
	s.live.conn = nil
	old := s.DB
	s.DB = fresh
	s.live.indexInfo = nil
	s.live.shmInfo = nil
	if old == nil || old == fresh {
		if pinned != nil {
			_ = pinned.Close()
		}
		return nil
	}
	if pinned != nil {
		_ = pinned.Close()
	}
	_ = old.Close()
	return nil
}

func (s *Store) withLiveConn(ctx context.Context, fn func(*sql.Conn) error) error {
	if s == nil || s.live == nil {
		return fmt.Errorf("sqlite store is closed")
	}
	s.live.mu.Lock()
	defer s.live.mu.Unlock()
	if s.DB == nil {
		return fmt.Errorf("sqlite store is closed")
	}
	if s.live.conn != nil && s.indexReplacedLocked() {
		if err := s.reopenIndexLocked(); err != nil {
			return err
		}
	}
	if s.live.conn == nil {
		conn, err := s.DB.Conn(ctx)
		if err != nil {
			return err
		}
		s.live.conn = conn
		s.noteIndexFilesLocked()
	}
	return fn(s.live.conn)
}

// ProjectionGeneration is the SQLite data_version of one pinned connection.
// It changes when a different connection commits, and it stays put across
// idle polls. Callers must not open the database files themselves.
func (s *Store) ProjectionGeneration(ctx context.Context) (string, bool) {
	var version int64
	err := s.withLiveConn(ctx, func(conn *sql.Conn) error {
		return conn.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&version)
	})
	if err != nil {
		return "", false
	}
	return strconv.FormatInt(version, 10), true
}

// LiveSnapshot reads data_version and every ticket on the pinned connection,
// in one read transaction, so the generation cannot move ahead of the rows.
func (s *Store) LiveSnapshot(ctx context.Context) (string, []contracts.TicketSnapshot, error) {
	var version int64
	var tickets []contracts.TicketSnapshot
	err := s.withLiveConn(ctx, func(conn *sql.Conn) error {
		tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := tx.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&version); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+ticketSelectColumns+` FROM tickets`)
		if err != nil {
			return err
		}
		defer rows.Close()
		tickets = make([]contracts.TicketSnapshot, 0)
		for rows.Next() {
			ticket, err := scanTicket(rows)
			if err != nil {
				return err
			}
			tickets = append(tickets, ticket)
		}
		return rows.Err()
	})
	if err != nil {
		return "", nil, err
	}
	return strconv.FormatInt(version, 10), tickets, nil
}

func (s *Store) migrate() error {
	return s.inTransaction(context.Background(), func(working *Store) error { return working.migrateSchema() })
}

func (s *Store) migrateSchema() error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS tickets (
			id TEXT PRIMARY KEY,
			project TEXT NOT NULL,
			title TEXT NOT NULL,
			type TEXT NOT NULL,
			status TEXT NOT NULL,
			priority TEXT NOT NULL,
			parent TEXT,
			labels_json TEXT NOT NULL,
			assignee TEXT,
			reviewer TEXT,
			blocked_by_json TEXT NOT NULL,
			blocks_json TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			schema_version INTEGER NOT NULL,
			archived INTEGER NOT NULL DEFAULT 0,
			summary TEXT,
			description TEXT,
			acceptance_json TEXT NOT NULL,
			notes TEXT,
			policy_json TEXT NOT NULL DEFAULT '{}',
			review_state TEXT NOT NULL DEFAULT 'none',
			lease_actor TEXT,
			lease_kind TEXT,
			lease_acquired_at TEXT,
			lease_expires_at TEXT,
			lease_heartbeat_at TEXT,
			template TEXT,
			skill_hint TEXT,
			blueprint TEXT,
			progress_json TEXT NOT NULL DEFAULT '{}',
			required_capabilities_json TEXT NOT NULL DEFAULT '[]',
			dispatch_mode TEXT NOT NULL DEFAULT 'manual',
			allow_parallel_runs INTEGER NOT NULL DEFAULT 0,
			runbook TEXT,
			latest_run_id TEXT,
			latest_handoff_id TEXT,
			open_gate_ids_json TEXT NOT NULL DEFAULT '[]',
			last_dispatch_at TEXT,
			schedule_json TEXT NOT NULL DEFAULT 'null'
		);`,
		`CREATE INDEX IF NOT EXISTS idx_tickets_project_status ON tickets(project, status);`,
		`CREATE INDEX IF NOT EXISTS idx_tickets_project_updated ON tickets(project, updated_at);`,
		`CREATE INDEX IF NOT EXISTS idx_tickets_assignee ON tickets(assignee);`,
		`CREATE INDEX IF NOT EXISTS idx_tickets_review_state ON tickets(review_state);`,
		`CREATE INDEX IF NOT EXISTS idx_tickets_lease_expires ON tickets(lease_expires_at);`,
		`CREATE TABLE IF NOT EXISTS agents (
			agent_id TEXT PRIMARY KEY,
			display_name TEXT NOT NULL,
			provider TEXT NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 1,
			capabilities_json TEXT NOT NULL DEFAULT '[]',
			allowed_ticket_types_json TEXT NOT NULL DEFAULT '[]',
			default_runbook TEXT,
			max_active_runs INTEGER NOT NULL DEFAULT 0,
			preferred_roles_json TEXT NOT NULL DEFAULT '[]',
			routing_weight INTEGER NOT NULL DEFAULT 0,
			instruction_profile TEXT,
			launch_target TEXT,
			integration_template TEXT,
			notes TEXT
		);`,
		`CREATE TABLE IF NOT EXISTS runs (
			run_id TEXT PRIMARY KEY,
			ticket_id TEXT NOT NULL,
			project TEXT NOT NULL,
			agent_id TEXT,
			provider TEXT,
			status TEXT NOT NULL,
			kind TEXT NOT NULL,
			blueprint_stage TEXT,
			worktree_path TEXT,
			branch_name TEXT,
			created_at TEXT NOT NULL,
			started_at TEXT,
			completed_at TEXT,
			last_heartbeat_at TEXT,
			result TEXT,
			summary TEXT,
			handoff_to TEXT,
			supersedes_run_id TEXT,
			evidence_count INTEGER NOT NULL DEFAULT 0,
			session_provider TEXT,
			session_ref TEXT,
			schema_version INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_runs_ticket_status ON runs(ticket_id, status);`,
		`CREATE INDEX IF NOT EXISTS idx_runs_agent_status ON runs(agent_id, status);`,
		`CREATE TABLE IF NOT EXISTS gates (
			gate_id TEXT PRIMARY KEY,
			ticket_id TEXT NOT NULL,
			run_id TEXT,
			kind TEXT NOT NULL,
			state TEXT NOT NULL,
			required_role TEXT,
			required_agent_id TEXT,
			created_by TEXT NOT NULL,
			decided_by TEXT,
			decision_reason TEXT,
			evidence_requirements_json TEXT NOT NULL DEFAULT '[]',
			related_run_ids_json TEXT NOT NULL DEFAULT '[]',
			replaces_gate_id TEXT,
			created_at TEXT NOT NULL,
			decided_at TEXT,
			schema_version INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_gates_ticket_state ON gates(ticket_id, state);`,
		`CREATE TABLE IF NOT EXISTS evidence (
			evidence_id TEXT PRIMARY KEY,
			run_id TEXT NOT NULL,
			ticket_id TEXT NOT NULL,
			type TEXT NOT NULL,
			title TEXT,
			body TEXT,
			artifact_path TEXT,
			supersedes_evidence_id TEXT,
			actor TEXT NOT NULL,
			created_at TEXT NOT NULL,
			schema_version INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_evidence_run_created ON evidence(run_id, created_at);`,
		`CREATE TABLE IF NOT EXISTS handoffs (
			handoff_id TEXT PRIMARY KEY,
			source_run_id TEXT NOT NULL,
			ticket_id TEXT NOT NULL,
			actor TEXT NOT NULL,
			payload_json TEXT NOT NULL,
			generated_at TEXT NOT NULL,
			schema_version INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_handoffs_ticket_generated ON handoffs(ticket_id, generated_at);`,
		`CREATE TABLE IF NOT EXISTS changes (
			change_id TEXT PRIMARY KEY,
			provider TEXT NOT NULL,
			ticket_id TEXT NOT NULL,
			run_id TEXT,
			branch_name TEXT,
			base_branch TEXT,
			head_ref TEXT,
			url TEXT,
			external_id TEXT,
			status TEXT NOT NULL,
			checks_status TEXT,
			review_requested_from_json TEXT NOT NULL DEFAULT '[]',
			review_summary TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			schema_version INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_changes_ticket_status ON changes(ticket_id, status);`,
		`CREATE TABLE IF NOT EXISTS checks (
			check_id TEXT PRIMARY KEY,
			source TEXT NOT NULL,
			provider TEXT,
			scope TEXT NOT NULL,
			scope_id TEXT NOT NULL,
			name TEXT NOT NULL,
			status TEXT NOT NULL,
			conclusion TEXT NOT NULL,
			summary TEXT,
			url TEXT,
			started_at TEXT,
			completed_at TEXT,
			external_id TEXT,
			updated_at TEXT NOT NULL,
			schema_version INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_checks_scope ON checks(scope, scope_id);`,
		`CREATE TABLE IF NOT EXISTS permission_profiles (
			profile_id TEXT PRIMARY KEY,
			display_name TEXT,
			priority INTEGER NOT NULL DEFAULT 0,
			workspace_default INTEGER NOT NULL DEFAULT 0,
			projects_json TEXT NOT NULL DEFAULT '[]',
			agents_json TEXT NOT NULL DEFAULT '[]',
			runbooks_json TEXT NOT NULL DEFAULT '[]',
			allowed_projects_json TEXT NOT NULL DEFAULT '[]',
			allowed_ticket_types_json TEXT NOT NULL DEFAULT '[]',
			allowed_runbooks_json TEXT NOT NULL DEFAULT '[]',
			allowed_capabilities_json TEXT NOT NULL DEFAULT '[]',
			allow_actions_json TEXT NOT NULL DEFAULT '[]',
			deny_actions_json TEXT NOT NULL DEFAULT '[]',
			allowed_paths_json TEXT NOT NULL DEFAULT '[]',
			forbidden_paths_json TEXT NOT NULL DEFAULT '[]',
			requires_owner_for_sensitive_ops INTEGER NOT NULL DEFAULT 0,
			schema_version INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS import_jobs (
			job_id TEXT PRIMARY KEY,
			source_type TEXT NOT NULL,
			status TEXT NOT NULL,
			source_fingerprint TEXT,
			summary TEXT,
			warnings_json TEXT NOT NULL DEFAULT '[]',
			errors_json TEXT NOT NULL DEFAULT '[]',
			conflict_log_path TEXT,
			partial_applied INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			completed_at TEXT,
			schema_version INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS export_bundles (
			bundle_id TEXT PRIMARY KEY,
			scope TEXT,
			format TEXT,
			artifact_path TEXT,
			manifest_path TEXT,
			checksum_path TEXT,
			status TEXT NOT NULL,
			created_at TEXT NOT NULL,
			schema_version INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS retention_policies (
			policy_id TEXT PRIMARY KEY,
			target TEXT NOT NULL,
			max_age_days INTEGER NOT NULL DEFAULT 0,
			max_total_size_mb INTEGER NOT NULL DEFAULT 0,
			keep_last_n INTEGER NOT NULL DEFAULT 0,
			archive_instead_of_delete INTEGER NOT NULL DEFAULT 0,
			requires_confirmation INTEGER NOT NULL DEFAULT 0,
			schema_version INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS events (
			project TEXT NOT NULL,
			event_id INTEGER NOT NULL,
			ticket_id TEXT,
			ts TEXT NOT NULL,
			actor TEXT NOT NULL,
			reason TEXT,
			type TEXT NOT NULL,
			payload_json TEXT,
			metadata_json TEXT NOT NULL DEFAULT '{}',
			schema_version INTEGER NOT NULL,
			PRIMARY KEY (project, event_id)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_events_ticket ON events(ticket_id);`,
		`CREATE TABLE IF NOT EXISTS projection_meta (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);`,
	}
	for _, stmt := range statements {
		if _, err := s.execContext(context.Background(), stmt); err != nil {
			return fmt.Errorf("sqlite migrate failed: %w", err)
		}
	}

	columns := []struct {
		name       string
		definition string
	}{
		{name: "policy_json", definition: `TEXT NOT NULL DEFAULT '{}'`},
		{name: "review_state", definition: `TEXT NOT NULL DEFAULT 'none'`},
		{name: "lease_actor", definition: `TEXT`},
		{name: "lease_kind", definition: `TEXT`},
		{name: "lease_acquired_at", definition: `TEXT`},
		{name: "lease_expires_at", definition: `TEXT`},
		{name: "lease_heartbeat_at", definition: `TEXT`},
		{name: "template", definition: `TEXT`},
		{name: "skill_hint", definition: `TEXT`},
		{name: "blueprint", definition: `TEXT`},
		{name: "progress_json", definition: `TEXT NOT NULL DEFAULT '{}'`},
		{name: "required_capabilities_json", definition: `TEXT NOT NULL DEFAULT '[]'`},
		{name: "dispatch_mode", definition: `TEXT NOT NULL DEFAULT 'manual'`},
		{name: "allow_parallel_runs", definition: `INTEGER NOT NULL DEFAULT 0`},
		{name: "runbook", definition: `TEXT`},
		{name: "latest_run_id", definition: `TEXT`},
		{name: "latest_handoff_id", definition: `TEXT`},
		{name: "open_gate_ids_json", definition: `TEXT NOT NULL DEFAULT '[]'`},
		{name: "last_dispatch_at", definition: `TEXT`},
		{name: "change_ids_json", definition: `TEXT NOT NULL DEFAULT '[]'`},
		{name: "change_ready_state", definition: `TEXT`},
		{name: "change_ready_reasons_json", definition: `TEXT NOT NULL DEFAULT '[]'`},
		{name: "permission_profiles_json", definition: `TEXT NOT NULL DEFAULT '[]'`},
		{name: "protected", definition: `INTEGER NOT NULL DEFAULT 0`},
		{name: "sensitive", definition: `INTEGER NOT NULL DEFAULT 0`},
		{name: "schedule_json", definition: `TEXT NOT NULL DEFAULT 'null'`},
	}
	for _, column := range columns {
		if err := s.ensureTicketColumn(column.name, column.definition); err != nil {
			return err
		}
	}
	if err := s.ensureEventColumn("metadata_json", `TEXT NOT NULL DEFAULT '{}'`); err != nil {
		return err
	}
	return nil
}

func (s *Store) ensureTicketColumn(name string, definition string) error {
	rows, err := s.queryContext(context.Background(), `PRAGMA table_info(tickets)`)
	if err != nil {
		return fmt.Errorf("inspect tickets schema: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid        int
			columnName string
			typ        string
			notNull    int
			defaultVal sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &columnName, &typ, &notNull, &defaultVal, &pk); err != nil {
			return fmt.Errorf("scan table info: %w", err)
		}
		if columnName == name {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate table info: %w", err)
	}
	if _, err := s.execContext(context.Background(), `ALTER TABLE tickets ADD COLUMN `+name+` `+definition); err != nil {
		return fmt.Errorf("add tickets.%s: %w", name, err)
	}
	return nil
}

func (s *Store) ensureEventColumn(name string, definition string) error {
	rows, err := s.queryContext(context.Background(), `PRAGMA table_info(events)`)
	if err != nil {
		return fmt.Errorf("inspect events schema: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid        int
			columnName string
			typ        string
			notNull    int
			defaultVal sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &columnName, &typ, &notNull, &defaultVal, &pk); err != nil {
			return fmt.Errorf("scan events table info: %w", err)
		}
		if columnName == name {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate events table info: %w", err)
	}
	if _, err := s.execContext(context.Background(), `ALTER TABLE events ADD COLUMN `+name+` `+definition); err != nil {
		return fmt.Errorf("add events.%s: %w", name, err)
	}
	return nil
}

func (s *Store) ApplyEvent(ctx context.Context, event contracts.Event) error {
	return s.inTransaction(ctx, func(working *Store) error { return working.applyEvent(ctx, event) })
}

func (s *Store) applyEvent(ctx context.Context, event contracts.Event) error {
	event = contracts.NormalizeEvent(event)
	if err := event.Validate(); err != nil {
		return err
	}
	if err := s.insertEventOnly(ctx, event); err != nil {
		return err
	}
	tickets, err := extractTicketSnapshots(event)
	if err != nil {
		return err
	}
	for _, ticket := range tickets {
		if err := s.upsertTicket(ctx, ticket); err != nil {
			return err
		}
	}
	for _, agent := range extractAgentProfiles(event.Payload) {
		if err := s.upsertAgent(ctx, agent); err != nil {
			return err
		}
	}
	for _, run := range extractRunSnapshots(event.Payload) {
		if err := s.upsertRun(ctx, run); err != nil {
			return err
		}
	}
	for _, change := range extractChangeRefs(event.Payload) {
		if err := s.upsertChange(ctx, change); err != nil {
			return err
		}
	}
	for _, check := range extractCheckResults(event.Payload) {
		if err := s.upsertCheck(ctx, check); err != nil {
			return err
		}
	}
	for _, gate := range extractGateSnapshots(event.Payload) {
		if err := s.upsertGate(ctx, gate); err != nil {
			return err
		}
	}
	for _, evidence := range extractEvidenceItems(event.Payload) {
		if err := s.upsertEvidence(ctx, evidence); err != nil {
			return err
		}
	}
	for _, handoff := range extractHandoffPackets(event.Payload) {
		if err := s.upsertHandoff(ctx, handoff); err != nil {
			return err
		}
	}
	// the event line and the ticket file are already on disk by the time we
	// get here, so the counts we stamp are the ones the next open will see
	if err := s.recordSourceFingerprint(ctx, false); err != nil {
		return fmt.Errorf("record source fingerprint: %w", err)
	}
	return nil
}

// SetRoot wires the workspace root in after Open so fingerprints can be
// computed. Callers that build the store by hand can set Root directly.
func (s *Store) SetRoot(root string) {
	s.Root = root
}

// StoredSourceFingerprint is what the sources looked like the last time this
// projection was written to. ok is false on an index that predates the
// watermark or was never written.
func (s *Store) StoredSourceFingerprint(ctx context.Context) (string, bool, error) {
	var value string
	err := s.queryRowContext(ctx, `SELECT value FROM projection_meta WHERE key = ?`, sourceFingerprintKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read source fingerprint: %w", err)
	}
	return value, true, nil
}

func (s *Store) recordSourceFingerprint(ctx context.Context, completeRebuild bool) error {
	if s.Root == "" {
		return nil
	}
	current, err := storage.ComputeSourceFingerprint(s.Root)
	if err != nil {
		return err
	}
	if !completeRebuild {
		stored, ok, err := s.StoredSourceFingerprint(ctx)
		if err != nil {
			return err
		}
		var previous storage.SourceFingerprint
		if ok {
			if n, _ := fmt.Sscanf(stored, "events=%d tickets=%d", &previous.EventLines, &previous.TicketFiles); n != 2 {
				return nil
			}
		}
		// One successful apply can account for one appended source event.
		// Keep an older watermark if more than one append happened since it;
		// only a complete replay can prove that gap has been recovered. Use
		// source counts because imported duplicate events share projection IDs.
		if current.EventLines != previous.EventLines && current.EventLines != previous.EventLines+1 {
			return nil
		}
	}
	if _, err := s.execContext(ctx, `
		INSERT INTO projection_meta (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value
	`, sourceFingerprintKey, current.String()); err != nil {
		return fmt.Errorf("write source fingerprint: %w", err)
	}
	return nil
}

// IsStale compares the stamped fingerprint with the sources on disk. No stamp
// at all counts as the zero fingerprint: a workspace fresh from `tracker init`
// (nothing written, nothing stamped) reads as fresh, while an index from
// before the watermark existed rebuilds exactly once and is then stamped.
func (s *Store) IsStale(ctx context.Context) (stale bool, stored string, current string, err error) {
	if s.Root == "" {
		return false, "", "", nil
	}
	fp, err := storage.ComputeSourceFingerprint(s.Root)
	if err != nil {
		return false, "", "", err
	}
	stored, ok, err := s.StoredSourceFingerprint(ctx)
	if err != nil {
		return false, "", "", err
	}
	if !ok {
		stored = storage.SourceFingerprint{}.String()
	}
	current = fp.String()
	return stored != current, stored, current, nil
}

// Rebuild commits the complete projection atomically in the existing database.
// Other open processes continue reading their snapshot until commit, then see
// the rebuilt state without reopening or writing an unlinked database file.
//
// Damaged ticket files don't stop the rebuild: the healthy tickets are
// indexed, the damaged ones keep the state replayed from the event log, and
// a *storage.DamagedTicketsError naming them is returned after the commit.
func (s *Store) Rebuild(ctx context.Context, project string) error {
	var damaged []storage.DamagedTicketFile
	if err := s.inTransaction(ctx, func(working *Store) error {
		var err error
		damaged, err = working.rebuildInPlace(ctx, project)
		return err
	}); err != nil {
		return err
	}
	if len(damaged) > 0 {
		return &storage.DamagedTicketsError{Root: s.Root, Files: damaged}
	}
	return nil
}

type damageAwareTicketSource interface {
	ScanTickets(ctx context.Context, opts contracts.TicketListOptions) ([]contracts.TicketSnapshot, []storage.DamagedTicketFile, error)
}

func (s *Store) rebuildInPlace(ctx context.Context, project string) ([]storage.DamagedTicketFile, error) {
	if s.TicketSource == nil || s.EventSource == nil {
		return nil, fmt.Errorf("rebuild requires ticket and event sources")
	}
	if project == "" {
		if _, err := s.execContext(ctx, `DELETE FROM tickets`); err != nil {
			return nil, fmt.Errorf("clear tickets: %w", err)
		}
		if _, err := s.execContext(ctx, `DELETE FROM agents`); err != nil {
			return nil, fmt.Errorf("clear agents: %w", err)
		}
		if _, err := s.execContext(ctx, `DELETE FROM runs`); err != nil {
			return nil, fmt.Errorf("clear runs: %w", err)
		}
		if _, err := s.execContext(ctx, `DELETE FROM changes`); err != nil {
			return nil, fmt.Errorf("clear changes: %w", err)
		}
		if _, err := s.execContext(ctx, `DELETE FROM checks`); err != nil {
			return nil, fmt.Errorf("clear checks: %w", err)
		}
		if _, err := s.execContext(ctx, `DELETE FROM gates`); err != nil {
			return nil, fmt.Errorf("clear gates: %w", err)
		}
		if _, err := s.execContext(ctx, `DELETE FROM evidence`); err != nil {
			return nil, fmt.Errorf("clear evidence: %w", err)
		}
		if _, err := s.execContext(ctx, `DELETE FROM handoffs`); err != nil {
			return nil, fmt.Errorf("clear handoffs: %w", err)
		}
		if _, err := s.execContext(ctx, `DELETE FROM events`); err != nil {
			return nil, fmt.Errorf("clear events: %w", err)
		}
	} else {
		if _, err := s.execContext(ctx, `DELETE FROM tickets WHERE project = ?`, project); err != nil {
			return nil, fmt.Errorf("clear project tickets: %w", err)
		}
		if _, err := s.execContext(ctx, `DELETE FROM events WHERE project = ?`, project); err != nil {
			return nil, fmt.Errorf("clear project events: %w", err)
		}
	}

	events, err := s.EventSource.StreamEvents(ctx, project, 0)
	if err != nil {
		return nil, fmt.Errorf("load events from source: %w", err)
	}
	for _, event := range events {
		if err := s.insertEventOnly(ctx, event); err != nil {
			return nil, err
		}
		tickets, err := extractTicketSnapshots(event)
		if err != nil {
			return nil, err
		}
		for _, ticket := range tickets {
			if err := s.upsertTicket(ctx, ticket); err != nil {
				return nil, err
			}
		}
		for _, agent := range extractAgentProfiles(event.Payload) {
			if err := s.upsertAgent(ctx, agent); err != nil {
				return nil, err
			}
		}
		for _, run := range extractRunSnapshots(event.Payload) {
			if err := s.upsertRun(ctx, run); err != nil {
				return nil, err
			}
		}
		for _, change := range extractChangeRefs(event.Payload) {
			if err := s.upsertChange(ctx, change); err != nil {
				return nil, err
			}
		}
		for _, check := range extractCheckResults(event.Payload) {
			if err := s.upsertCheck(ctx, check); err != nil {
				return nil, err
			}
		}
		for _, gate := range extractGateSnapshots(event.Payload) {
			if err := s.upsertGate(ctx, gate); err != nil {
				return nil, err
			}
		}
		for _, evidence := range extractEvidenceItems(event.Payload) {
			if err := s.upsertEvidence(ctx, evidence); err != nil {
				return nil, err
			}
		}
		for _, handoff := range extractHandoffPackets(event.Payload) {
			if err := s.upsertHandoff(ctx, handoff); err != nil {
				return nil, err
			}
		}
	}

	listOpts := contracts.TicketListOptions{Project: project, IncludeArchived: true}
	var tickets []contracts.TicketSnapshot
	var damaged []storage.DamagedTicketFile
	if scanner, ok := s.TicketSource.(damageAwareTicketSource); ok {
		tickets, damaged, err = scanner.ScanTickets(ctx, listOpts)
	} else {
		tickets, err = s.TicketSource.ListTickets(ctx, listOpts)
	}
	if err != nil {
		return nil, fmt.Errorf("load tickets from source: %w", err)
	}
	for _, ticket := range tickets {
		if err := ticket.ValidateForCreate(); err != nil {
			return nil, apperr.Wrap(apperr.CodeRepairNeeded, err, "invalid ticket snapshot %s: %v", ticket.ID, err)
		}
		if err := s.insertTicketIfMissing(ctx, ticket); err != nil {
			return nil, err
		}
	}
	// a damaged file still exists on disk: keep its replayed row on the board
	if err := s.dropTicketsAbsentFromMarkdown(ctx, project, tickets, damaged); err != nil {
		return nil, err
	}

	// project-scoped rebuilds don't stamp: the fingerprint is workspace-wide
	// and a partial rebuild says nothing about the other projects
	if project == "" {
		if err := s.recordSourceFingerprint(ctx, true); err != nil {
			return nil, fmt.Errorf("record source fingerprint: %w", err)
		}
	}
	return damaged, nil
}

// dropTicketsAbsentFromMarkdown removes index rows whose markdown files are
// gone. Event replay would otherwise keep a deleted ticket on the board.
func (s *Store) dropTicketsAbsentFromMarkdown(ctx context.Context, project string, live []contracts.TicketSnapshot, damaged []storage.DamagedTicketFile) error {
	keep := make(map[string]struct{}, len(live)+len(damaged))
	for _, file := range damaged {
		keep[file.TicketID] = struct{}{}
	}
	for _, ticket := range live {
		id := strings.TrimSpace(ticket.ID)
		if id != "" {
			keep[id] = struct{}{}
		}
	}
	query := `SELECT id FROM tickets`
	args := make([]any, 0, 1)
	if project != "" {
		query += ` WHERE project = ?`
		args = append(args, project)
	}
	rows, err := s.queryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("list indexed tickets: %w", err)
	}
	var gone []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		if _, ok := keep[id]; !ok {
			gone = append(gone, id)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, id := range gone {
		if _, err := s.execContext(ctx, `DELETE FROM tickets WHERE id = ?`, id); err != nil {
			return fmt.Errorf("drop missing ticket %s: %w", id, err)
		}
	}
	return nil
}

func (s *Store) QueryBoard(ctx context.Context, opts contracts.BoardQueryOptions) (contracts.BoardView, error) {
	query := `SELECT ` + ticketSelectColumns + ` FROM tickets WHERE archived = 0`
	args := make([]any, 0)
	if opts.Project != "" {
		query += ` AND project = ?`
		args = append(args, opts.Project)
	}
	if opts.Assignee != "" {
		query += ` AND assignee = ?`
		args = append(args, string(opts.Assignee))
	}
	if opts.Type != "" {
		query += ` AND type = ?`
		args = append(args, string(opts.Type))
	}
	query += ` ORDER BY updated_at ASC, id ASC`

	rows, err := s.queryContext(ctx, query, args...)
	if err != nil {
		return contracts.BoardView{}, fmt.Errorf("query board: %w", err)
	}
	defer rows.Close()

	tickets := make([]contracts.TicketSnapshot, 0)
	for rows.Next() {
		ticket, err := scanTicket(rows)
		if err != nil {
			return contracts.BoardView{}, err
		}
		tickets = append(tickets, ticket)
	}
	if err := rows.Err(); err != nil {
		return contracts.BoardView{}, err
	}
	byID := make(map[string]contracts.Status, len(tickets))
	for _, ticket := range tickets {
		byID[ticket.ID] = ticket.Status
	}
	missingBlockers := make([]string, 0)
	seenMissing := map[string]struct{}{}
	for _, ticket := range tickets {
		for _, blockerID := range ticket.BlockedBy {
			blockerID = strings.TrimSpace(blockerID)
			if blockerID == "" {
				continue
			}
			if _, ok := byID[blockerID]; ok {
				continue
			}
			if _, ok := seenMissing[blockerID]; ok {
				continue
			}
			seenMissing[blockerID] = struct{}{}
			missingBlockers = append(missingBlockers, blockerID)
		}
	}
	if len(missingBlockers) > 0 {
		statuses, err := s.queryTicketStatuses(ctx, missingBlockers)
		if err != nil {
			return contracts.BoardView{}, err
		}
		for ticketID, status := range statuses {
			byID[ticketID] = status
		}
	}
	columns := map[contracts.Status][]contracts.TicketSnapshot{}
	for _, ticket := range tickets {
		boardTicket := ticket
		boardTicket.Status = projectedBoardStatus(ticket, byID)
		columns[boardTicket.Status] = append(columns[boardTicket.Status], boardTicket)
	}
	return contracts.BoardView{Columns: columns}, nil
}

func (s *Store) queryTicketStatuses(ctx context.Context, ticketIDs []string) (map[string]contracts.Status, error) {
	if len(ticketIDs) == 0 {
		return map[string]contracts.Status{}, nil
	}
	placeholders := make([]string, len(ticketIDs))
	args := make([]any, len(ticketIDs))
	for i, ticketID := range ticketIDs {
		placeholders[i] = "?"
		args[i] = ticketID
	}
	rows, err := s.queryContext(ctx, `SELECT id, status FROM tickets WHERE id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	statuses := map[string]contracts.Status{}
	for rows.Next() {
		var ticketID string
		var status contracts.Status
		if err := rows.Scan(&ticketID, &status); err != nil {
			return nil, err
		}
		statuses[ticketID] = status
	}
	return statuses, rows.Err()
}

func projectedBoardStatus(ticket contracts.TicketSnapshot, statuses map[string]contracts.Status) contracts.Status {
	if contracts.IsTerminalStatus(ticket.Status) {
		return ticket.Status
	}
	if ticket.Status == contracts.StatusBlocked {
		return contracts.StatusBlocked
	}
	for _, blockerID := range ticket.BlockedBy {
		blockerID = strings.TrimSpace(blockerID)
		if blockerID == "" {
			continue
		}
		status, ok := statuses[blockerID]
		if !ok || status != contracts.StatusDone {
			return contracts.StatusBlocked
		}
	}
	return ticket.Status
}

func (s *Store) QueryTicket(ctx context.Context, ticketID string) (contracts.TicketSnapshot, error) {
	row := s.queryRowContext(ctx, `SELECT `+ticketSelectColumns+` FROM tickets WHERE id = ?`, ticketID)
	ticket, err := scanTicket(row)
	if err != nil {
		return contracts.TicketSnapshot{}, fmt.Errorf("query ticket %s: %w", ticketID, err)
	}
	return ticket, nil
}

func (s *Store) QuerySearch(ctx context.Context, query contracts.SearchQuery) ([]contracts.TicketSnapshot, error) {
	base := `SELECT ` + ticketSelectColumns + ` FROM tickets WHERE 1=1`
	args := make([]any, 0)
	for _, term := range query.Terms {
		switch term.Kind {
		case contracts.SearchTermStatus:
			base += ` AND status = ?`
			args = append(args, term.Value)
		case contracts.SearchTermType:
			base += ` AND type = ?`
			args = append(args, term.Value)
		case contracts.SearchTermProject:
			base += ` AND project = ?`
			args = append(args, term.Value)
		case contracts.SearchTermAssignee:
			base += ` AND assignee = ?`
			args = append(args, term.Value)
		case contracts.SearchTermLabel:
			base += ` AND EXISTS (SELECT 1 FROM json_each(tickets.labels_json) WHERE value = ?)`
			args = append(args, term.Value)
		case contracts.SearchTermTextLike:
			base += ` AND (LOWER(COALESCE(id,'') || ' ' || COALESCE(title,'') || ' ' || COALESCE(summary,'') || ' ' || COALESCE(description,'') || ' ' || COALESCE(notes,'')) LIKE ? OR UPPER(id) = UPPER(?))`
			args = append(args, "%"+strings.ToLower(term.Value)+"%", term.Value)
		default:
			return nil, fmt.Errorf("unsupported search term kind: %s", term.Kind)
		}
	}
	base += ` ORDER BY updated_at DESC, id ASC`

	rows, err := s.queryContext(ctx, base, args...)
	if err != nil {
		return nil, fmt.Errorf("query search: %w", err)
	}
	defer rows.Close()

	result := make([]contracts.TicketSnapshot, 0)
	for rows.Next() {
		ticket, err := scanTicket(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, ticket)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Store) QueryHistory(ctx context.Context, ticketID string) ([]contracts.Event, error) {
	rows, err := s.queryContext(ctx, `
		SELECT event_id, ts, actor, reason, type, project, ticket_id, payload_json, metadata_json, schema_version
		FROM events
		WHERE ticket_id = ?
		ORDER BY event_id ASC
	`, ticketID)
	if err != nil {
		return nil, fmt.Errorf("query history: %w", err)
	}
	defer rows.Close()

	events := make([]contracts.Event, 0)
	for rows.Next() {
		var (
			event        contracts.Event
			ts           string
			actor        string
			eventType    string
			payloadJSON  sql.NullString
			metadataJSON sql.NullString
		)
		if err := rows.Scan(&event.EventID, &ts, &actor, &event.Reason, &eventType, &event.Project, &event.TicketID, &payloadJSON, &metadataJSON, &event.SchemaVersion); err != nil {
			return nil, err
		}
		parsedTS, err := time.Parse(time.RFC3339Nano, ts)
		if err != nil {
			return nil, fmt.Errorf("parse event timestamp: %w", err)
		}
		event.Timestamp = parsedTS
		event.Actor = contracts.Actor(actor)
		event.Type = contracts.EventType(eventType)
		if payloadJSON.Valid && payloadJSON.String != "" {
			var payload any
			if err := json.Unmarshal([]byte(payloadJSON.String), &payload); err != nil {
				return nil, fmt.Errorf("decode event payload: %w", err)
			}
			event.Payload = payload
		}
		if metadataJSON.Valid && metadataJSON.String != "" {
			if err := json.Unmarshal([]byte(metadataJSON.String), &event.Metadata); err != nil {
				return nil, fmt.Errorf("decode event metadata: %w", err)
			}
		}
		event = contracts.NormalizeEvent(event)
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return events, nil
}

// commentCountChunk stays far below SQLite bind-variable limits (999 in old
// builds, 32766 in current ones) so arbitrarily large boards can't overflow
// the IN clause.
const commentCountChunk = 900

// QueryCommentCounts returns the number of comment events per ticket —
// board cards need this for every visible ticket at once.
func (s *Store) QueryCommentCounts(ctx context.Context, ticketIDs []string) (map[string]int, error) {
	counts := make(map[string]int, len(ticketIDs))
	for start := 0; start < len(ticketIDs); start += commentCountChunk {
		end := min(start+commentCountChunk, len(ticketIDs))
		chunk := ticketIDs[start:end]
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		args := make([]any, 0, len(chunk)+1)
		args = append(args, string(contracts.EventTicketCommented))
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := s.queryContext(ctx, `
			SELECT ticket_id, COUNT(*)
			FROM events
			WHERE type = ? AND ticket_id IN (`+placeholders+`)
			GROUP BY ticket_id
		`, args...)
		if err != nil {
			return nil, fmt.Errorf("query comment counts: %w", err)
		}
		if err := func() error {
			defer rows.Close()
			for rows.Next() {
				var ticketID string
				var count int
				if err := rows.Scan(&ticketID, &count); err != nil {
					return err
				}
				counts[ticketID] = count
			}
			return rows.Err()
		}(); err != nil {
			return nil, err
		}
	}
	return counts, nil
}

func (s *Store) upsertTicket(ctx context.Context, ticket contracts.TicketSnapshot) error {
	ticket = contracts.NormalizeTicketSnapshot(ticket)
	labelsJSON, blockedByJSON, blocksJSON, acceptanceJSON, policyJSON, progressJSON, requiredCapabilitiesJSON, openGateIDsJSON, changeIDsJSON, changeReadyReasonsJSON, permissionProfilesJSON, scheduleJSON, err := marshalTicketJSON(ticket)
	if err != nil {
		return err
	}
	_, err = s.execContext(ctx, `
		INSERT INTO tickets (
			id, project, title, type, status, priority, parent, labels_json, assignee, reviewer,
			blocked_by_json, blocks_json, created_at, updated_at, schema_version, archived,
			summary, description, acceptance_json, notes, policy_json, review_state,
			lease_actor, lease_kind, lease_acquired_at, lease_expires_at, lease_heartbeat_at,
			template, skill_hint, blueprint, progress_json,
			required_capabilities_json, dispatch_mode, allow_parallel_runs, runbook,
			latest_run_id, latest_handoff_id, open_gate_ids_json, last_dispatch_at,
			change_ids_json, change_ready_state, change_ready_reasons_json, permission_profiles_json,
			protected, sensitive, schedule_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			title=excluded.title,
			type=excluded.type,
			status=excluded.status,
			priority=excluded.priority,
			parent=excluded.parent,
			labels_json=excluded.labels_json,
			assignee=excluded.assignee,
			reviewer=excluded.reviewer,
			blocked_by_json=excluded.blocked_by_json,
			blocks_json=excluded.blocks_json,
			updated_at=excluded.updated_at,
			schema_version=excluded.schema_version,
			archived=excluded.archived,
			summary=excluded.summary,
			description=excluded.description,
			acceptance_json=excluded.acceptance_json,
			notes=excluded.notes,
			policy_json=excluded.policy_json,
			review_state=excluded.review_state,
			lease_actor=excluded.lease_actor,
			lease_kind=excluded.lease_kind,
			lease_acquired_at=excluded.lease_acquired_at,
			lease_expires_at=excluded.lease_expires_at,
			lease_heartbeat_at=excluded.lease_heartbeat_at,
			template=excluded.template,
			skill_hint=excluded.skill_hint,
			blueprint=excluded.blueprint,
			progress_json=excluded.progress_json,
			required_capabilities_json=excluded.required_capabilities_json,
			dispatch_mode=excluded.dispatch_mode,
			allow_parallel_runs=excluded.allow_parallel_runs,
			runbook=excluded.runbook,
			latest_run_id=excluded.latest_run_id,
			latest_handoff_id=excluded.latest_handoff_id,
			open_gate_ids_json=excluded.open_gate_ids_json,
			last_dispatch_at=excluded.last_dispatch_at,
			change_ids_json=excluded.change_ids_json,
			change_ready_state=excluded.change_ready_state,
			change_ready_reasons_json=excluded.change_ready_reasons_json,
			permission_profiles_json=excluded.permission_profiles_json,
			protected=excluded.protected,
			sensitive=excluded.sensitive,
			schedule_json=excluded.schedule_json
	`,
		ticket.ID, ticket.Project, ticket.Title, string(ticket.Type), string(ticket.Status), string(ticket.Priority), nullable(ticket.Parent),
		labelsJSON, nullable(string(ticket.Assignee)), nullable(string(ticket.Reviewer)), blockedByJSON, blocksJSON,
		ticket.CreatedAt.UTC().Format(time.RFC3339Nano), ticket.UpdatedAt.UTC().Format(time.RFC3339Nano), ticket.SchemaVersion, boolToInt(ticket.Archived),
		nullable(ticket.Summary), nullable(ticket.Description), acceptanceJSON, nullable(ticket.Notes), policyJSON, string(ticket.ReviewState),
		nullable(string(ticket.Lease.Actor)), nullable(string(ticket.Lease.Kind)), nullableTime(ticket.Lease.AcquiredAt), nullableTime(ticket.Lease.ExpiresAt), nullableTime(ticket.Lease.LastHeartbeatAt),
		nullable(ticket.Template), nullable(ticket.SkillHint), nullable(ticket.Blueprint), progressJSON,
		requiredCapabilitiesJSON, string(ticket.DispatchMode), boolToInt(ticket.AllowParallelRuns), nullable(ticket.Runbook),
		nullable(ticket.LatestRunID), nullable(ticket.LatestHandoffID), openGateIDsJSON, nullableTime(ticket.LastDispatchAt),
		changeIDsJSON, nullable(string(ticket.ChangeReadyState)), changeReadyReasonsJSON, permissionProfilesJSON,
		boolToInt(ticket.Protected), boolToInt(ticket.Sensitive), scheduleJSON,
	)
	if err != nil {
		return fmt.Errorf("upsert ticket %s: %w", ticket.ID, err)
	}
	return nil
}

func (s *Store) insertTicketIfMissing(ctx context.Context, ticket contracts.TicketSnapshot) error {
	ticket = contracts.NormalizeTicketSnapshot(ticket)
	labelsJSON, blockedByJSON, blocksJSON, acceptanceJSON, policyJSON, progressJSON, requiredCapabilitiesJSON, openGateIDsJSON, changeIDsJSON, changeReadyReasonsJSON, permissionProfilesJSON, scheduleJSON, err := marshalTicketJSON(ticket)
	if err != nil {
		return err
	}
	_, err = s.execContext(ctx, `
		INSERT INTO tickets (
			id, project, title, type, status, priority, parent, labels_json, assignee, reviewer,
			blocked_by_json, blocks_json, created_at, updated_at, schema_version, archived,
			summary, description, acceptance_json, notes, policy_json, review_state,
			lease_actor, lease_kind, lease_acquired_at, lease_expires_at, lease_heartbeat_at,
			template, skill_hint, blueprint, progress_json,
			required_capabilities_json, dispatch_mode, allow_parallel_runs, runbook,
			latest_run_id, latest_handoff_id, open_gate_ids_json, last_dispatch_at,
			change_ids_json, change_ready_state, change_ready_reasons_json, permission_profiles_json,
			protected, sensitive, schedule_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO NOTHING
	`,
		ticket.ID, ticket.Project, ticket.Title, string(ticket.Type), string(ticket.Status), string(ticket.Priority), nullable(ticket.Parent),
		labelsJSON, nullable(string(ticket.Assignee)), nullable(string(ticket.Reviewer)), blockedByJSON, blocksJSON,
		ticket.CreatedAt.UTC().Format(time.RFC3339Nano), ticket.UpdatedAt.UTC().Format(time.RFC3339Nano), ticket.SchemaVersion, boolToInt(ticket.Archived),
		nullable(ticket.Summary), nullable(ticket.Description), acceptanceJSON, nullable(ticket.Notes), policyJSON, string(ticket.ReviewState),
		nullable(string(ticket.Lease.Actor)), nullable(string(ticket.Lease.Kind)), nullableTime(ticket.Lease.AcquiredAt), nullableTime(ticket.Lease.ExpiresAt), nullableTime(ticket.Lease.LastHeartbeatAt),
		nullable(ticket.Template), nullable(ticket.SkillHint), nullable(ticket.Blueprint), progressJSON,
		requiredCapabilitiesJSON, string(ticket.DispatchMode), boolToInt(ticket.AllowParallelRuns), nullable(ticket.Runbook),
		nullable(ticket.LatestRunID), nullable(ticket.LatestHandoffID), openGateIDsJSON, nullableTime(ticket.LastDispatchAt),
		changeIDsJSON, nullable(string(ticket.ChangeReadyState)), changeReadyReasonsJSON, permissionProfilesJSON,
		boolToInt(ticket.Protected), boolToInt(ticket.Sensitive), scheduleJSON,
	)
	if err != nil {
		return fmt.Errorf("insert missing ticket %s: %w", ticket.ID, err)
	}
	return nil
}

func (s *Store) insertEventOnly(ctx context.Context, event contracts.Event) error {
	event = contracts.NormalizeEvent(event)
	payloadJSON := ""
	if event.Payload != nil {
		raw, err := json.Marshal(event.Payload)
		if err != nil {
			return fmt.Errorf("marshal event payload: %w", err)
		}
		payloadJSON = string(raw)
	}
	metadataJSON := "{}"
	if raw, err := json.Marshal(event.Metadata); err == nil {
		metadataJSON = string(raw)
	} else {
		return fmt.Errorf("marshal event metadata: %w", err)
	}
	_, err := s.execContext(ctx, `
		INSERT INTO events (project, event_id, ticket_id, ts, actor, reason, type, payload_json, metadata_json, schema_version)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(project, event_id) DO NOTHING
	`, event.Project, event.EventID, event.TicketID, event.Timestamp.UTC().Format(time.RFC3339Nano), string(event.Actor), event.Reason, string(event.Type), payloadJSON, metadataJSON, event.SchemaVersion)
	if err != nil {
		return fmt.Errorf("insert event: %w", err)
	}
	return nil
}

func (s *Store) upsertAgent(ctx context.Context, profile contracts.AgentProfile) error {
	capabilitiesJSON, err := json.Marshal(profile.Capabilities)
	if err != nil {
		return fmt.Errorf("marshal agent capabilities: %w", err)
	}
	ticketTypesJSON, err := json.Marshal(profile.AllowedTicketTypes)
	if err != nil {
		return fmt.Errorf("marshal agent ticket types: %w", err)
	}
	rolesJSON, err := json.Marshal(profile.PreferredRoles)
	if err != nil {
		return fmt.Errorf("marshal agent preferred roles: %w", err)
	}
	_, err = s.execContext(ctx, `
		INSERT INTO agents (
			agent_id, display_name, provider, enabled, capabilities_json, allowed_ticket_types_json,
			default_runbook, max_active_runs, preferred_roles_json, routing_weight,
			instruction_profile, launch_target, integration_template, notes
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(agent_id) DO UPDATE SET
			display_name=excluded.display_name,
			provider=excluded.provider,
			enabled=excluded.enabled,
			capabilities_json=excluded.capabilities_json,
			allowed_ticket_types_json=excluded.allowed_ticket_types_json,
			default_runbook=excluded.default_runbook,
			max_active_runs=excluded.max_active_runs,
			preferred_roles_json=excluded.preferred_roles_json,
			routing_weight=excluded.routing_weight,
			instruction_profile=excluded.instruction_profile,
			launch_target=excluded.launch_target,
			integration_template=excluded.integration_template,
			notes=excluded.notes
	`, profile.AgentID, profile.DisplayName, string(profile.Provider), boolToInt(profile.Enabled), string(capabilitiesJSON), string(ticketTypesJSON),
		nullable(profile.DefaultRunbook), profile.MaxActiveRuns, string(rolesJSON), profile.RoutingWeight, nullable(profile.InstructionProfile),
		nullable(profile.LaunchTarget), nullable(profile.IntegrationTemplate), nullable(profile.Notes))
	if err != nil {
		return fmt.Errorf("upsert agent %s: %w", profile.AgentID, err)
	}
	return nil
}

func (s *Store) upsertRun(ctx context.Context, run contracts.RunSnapshot) error {
	if err := run.Validate(); err != nil {
		return err
	}
	_, err := s.execContext(ctx, `
		INSERT INTO runs (
			run_id, ticket_id, project, agent_id, provider, status, kind, blueprint_stage,
			worktree_path, branch_name, created_at, started_at, completed_at, last_heartbeat_at,
			result, summary, handoff_to, supersedes_run_id, evidence_count, session_provider,
			session_ref, schema_version
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(run_id) DO UPDATE SET
			ticket_id=excluded.ticket_id,
			project=excluded.project,
			agent_id=excluded.agent_id,
			provider=excluded.provider,
			status=excluded.status,
			kind=excluded.kind,
			blueprint_stage=excluded.blueprint_stage,
			worktree_path=excluded.worktree_path,
			branch_name=excluded.branch_name,
			created_at=excluded.created_at,
			started_at=excluded.started_at,
			completed_at=excluded.completed_at,
			last_heartbeat_at=excluded.last_heartbeat_at,
			result=excluded.result,
			summary=excluded.summary,
			handoff_to=excluded.handoff_to,
			supersedes_run_id=excluded.supersedes_run_id,
			evidence_count=excluded.evidence_count,
			session_provider=excluded.session_provider,
			session_ref=excluded.session_ref,
			schema_version=excluded.schema_version
	`,
		run.RunID,
		run.TicketID,
		run.Project,
		nullable(run.AgentID),
		nullable(string(run.Provider)),
		string(run.Status),
		string(run.Kind),
		nullable(run.BlueprintStage),
		nullable(run.WorktreePath),
		nullable(run.BranchName),
		run.CreatedAt.UTC().Format(time.RFC3339Nano),
		nullableTime(run.StartedAt),
		nullableTime(run.CompletedAt),
		nullableTime(run.LastHeartbeatAt),
		nullable(run.Result),
		nullable(run.Summary),
		nullable(run.HandoffTo),
		nullable(run.SupersedesRunID),
		run.EvidenceCount,
		nullable(string(run.SessionProvider)),
		nullable(run.SessionRef),
		run.SchemaVersion,
	)
	if err != nil {
		return fmt.Errorf("upsert run %s: %w", run.RunID, err)
	}
	return nil
}

func (s *Store) upsertChange(ctx context.Context, change contracts.ChangeRef) error {
	if err := change.Validate(); err != nil {
		return err
	}
	reviewRequestedFromJSON, err := json.Marshal(change.ReviewRequestedFrom)
	if err != nil {
		return fmt.Errorf("marshal change reviewers: %w", err)
	}
	_, err = s.execContext(ctx, `
		INSERT INTO changes (
			change_id, provider, ticket_id, run_id, branch_name, base_branch, head_ref, url,
			external_id, status, checks_status, review_requested_from_json, review_summary,
			created_at, updated_at, schema_version
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(change_id) DO UPDATE SET
			provider=excluded.provider,
			ticket_id=excluded.ticket_id,
			run_id=excluded.run_id,
			branch_name=excluded.branch_name,
			base_branch=excluded.base_branch,
			head_ref=excluded.head_ref,
			url=excluded.url,
			external_id=excluded.external_id,
			status=excluded.status,
			checks_status=excluded.checks_status,
			review_requested_from_json=excluded.review_requested_from_json,
			review_summary=excluded.review_summary,
			created_at=excluded.created_at,
			updated_at=excluded.updated_at,
			schema_version=excluded.schema_version
	`,
		change.ChangeID,
		string(change.Provider),
		change.TicketID,
		nullable(change.RunID),
		nullable(change.BranchName),
		nullable(change.BaseBranch),
		nullable(change.HeadRef),
		nullable(change.URL),
		nullable(change.ExternalID),
		string(change.Status),
		nullable(string(change.ChecksStatus)),
		string(reviewRequestedFromJSON),
		nullable(change.ReviewSummary),
		change.CreatedAt.UTC().Format(time.RFC3339Nano),
		change.UpdatedAt.UTC().Format(time.RFC3339Nano),
		change.SchemaVersion,
	)
	if err != nil {
		return fmt.Errorf("upsert change %s: %w", change.ChangeID, err)
	}
	return nil
}

func (s *Store) upsertCheck(ctx context.Context, check contracts.CheckResult) error {
	if err := check.Validate(); err != nil {
		return err
	}
	_, err := s.execContext(ctx, `
		INSERT INTO checks (
			check_id, source, provider, scope, scope_id, name, status, conclusion,
			summary, url, started_at, completed_at, external_id, updated_at, schema_version
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(check_id) DO UPDATE SET
			source=excluded.source,
			provider=excluded.provider,
			scope=excluded.scope,
			scope_id=excluded.scope_id,
			name=excluded.name,
			status=excluded.status,
			conclusion=excluded.conclusion,
			summary=excluded.summary,
			url=excluded.url,
			started_at=excluded.started_at,
			completed_at=excluded.completed_at,
			external_id=excluded.external_id,
			updated_at=excluded.updated_at,
			schema_version=excluded.schema_version
	`,
		check.CheckID,
		string(check.Source),
		nullable(string(check.Provider)),
		string(check.Scope),
		check.ScopeID,
		check.Name,
		string(check.Status),
		string(check.Conclusion),
		nullable(check.Summary),
		nullable(check.URL),
		nullableTime(check.StartedAt),
		nullableTime(check.CompletedAt),
		nullable(check.ExternalID),
		check.UpdatedAt.UTC().Format(time.RFC3339Nano),
		check.SchemaVersion,
	)
	if err != nil {
		return fmt.Errorf("upsert check %s: %w", check.CheckID, err)
	}
	return nil
}

func (s *Store) upsertGate(ctx context.Context, gate contracts.GateSnapshot) error {
	if err := gate.Validate(); err != nil {
		return err
	}
	evidenceRequirementsJSON, err := json.Marshal(gate.EvidenceRequirements)
	if err != nil {
		return fmt.Errorf("marshal gate evidence requirements: %w", err)
	}
	relatedRunIDsJSON, err := json.Marshal(gate.RelatedRunIDs)
	if err != nil {
		return fmt.Errorf("marshal gate related runs: %w", err)
	}
	_, err = s.execContext(ctx, `
		INSERT INTO gates (
			gate_id, ticket_id, run_id, kind, state, required_role, required_agent_id,
			created_by, decided_by, decision_reason, evidence_requirements_json,
			related_run_ids_json, replaces_gate_id, created_at, decided_at, schema_version
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(gate_id) DO UPDATE SET
			ticket_id=excluded.ticket_id,
			run_id=excluded.run_id,
			kind=excluded.kind,
			state=excluded.state,
			required_role=excluded.required_role,
			required_agent_id=excluded.required_agent_id,
			created_by=excluded.created_by,
			decided_by=excluded.decided_by,
			decision_reason=excluded.decision_reason,
			evidence_requirements_json=excluded.evidence_requirements_json,
			related_run_ids_json=excluded.related_run_ids_json,
			replaces_gate_id=excluded.replaces_gate_id,
			created_at=excluded.created_at,
			decided_at=excluded.decided_at,
			schema_version=excluded.schema_version
	`,
		gate.GateID,
		gate.TicketID,
		nullable(gate.RunID),
		string(gate.Kind),
		string(gate.State),
		nullable(string(gate.RequiredRole)),
		nullable(gate.RequiredAgentID),
		string(gate.CreatedBy),
		nullable(string(gate.DecidedBy)),
		nullable(gate.DecisionReason),
		string(evidenceRequirementsJSON),
		string(relatedRunIDsJSON),
		nullable(gate.ReplacesGateID),
		gate.CreatedAt.UTC().Format(time.RFC3339Nano),
		nullableTime(gate.DecidedAt),
		gate.SchemaVersion,
	)
	if err != nil {
		return fmt.Errorf("upsert gate %s: %w", gate.GateID, err)
	}
	return nil
}

func (s *Store) upsertEvidence(ctx context.Context, evidence contracts.EvidenceItem) error {
	if err := evidence.Validate(); err != nil {
		return err
	}
	_, err := s.execContext(ctx, `
		INSERT INTO evidence (
			evidence_id, run_id, ticket_id, type, title, body, artifact_path,
			supersedes_evidence_id, actor, created_at, schema_version
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(evidence_id) DO UPDATE SET
			run_id=excluded.run_id,
			ticket_id=excluded.ticket_id,
			type=excluded.type,
			title=excluded.title,
			body=excluded.body,
			artifact_path=excluded.artifact_path,
			supersedes_evidence_id=excluded.supersedes_evidence_id,
			actor=excluded.actor,
			created_at=excluded.created_at,
			schema_version=excluded.schema_version
	`,
		evidence.EvidenceID,
		evidence.RunID,
		evidence.TicketID,
		string(evidence.Type),
		nullable(evidence.Title),
		nullable(evidence.Body),
		nullable(evidence.ArtifactPath),
		nullable(evidence.SupersedesEvidenceID),
		string(evidence.Actor),
		evidence.CreatedAt.UTC().Format(time.RFC3339Nano),
		evidence.SchemaVersion,
	)
	if err != nil {
		return fmt.Errorf("upsert evidence %s: %w", evidence.EvidenceID, err)
	}
	return nil
}

func (s *Store) upsertHandoff(ctx context.Context, handoff contracts.HandoffPacket) error {
	if err := handoff.Validate(); err != nil {
		return err
	}
	payloadJSON, err := json.Marshal(handoff)
	if err != nil {
		return fmt.Errorf("marshal handoff payload: %w", err)
	}
	_, err = s.execContext(ctx, `
		INSERT INTO handoffs (
			handoff_id, source_run_id, ticket_id, actor, payload_json, generated_at, schema_version
		) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(handoff_id) DO UPDATE SET
			source_run_id=excluded.source_run_id,
			ticket_id=excluded.ticket_id,
			actor=excluded.actor,
			payload_json=excluded.payload_json,
			generated_at=excluded.generated_at,
			schema_version=excluded.schema_version
	`,
		handoff.HandoffID,
		handoff.SourceRunID,
		handoff.TicketID,
		string(handoff.Actor),
		string(payloadJSON),
		handoff.GeneratedAt.UTC().Format(time.RFC3339Nano),
		handoff.SchemaVersion,
	)
	if err != nil {
		return fmt.Errorf("upsert handoff %s: %w", handoff.HandoffID, err)
	}
	return nil
}

type ticketScanner interface {
	Scan(dest ...any) error
}

func scanTicket(scanner ticketScanner) (contracts.TicketSnapshot, error) {
	var (
		ticket                   contracts.TicketSnapshot
		typeValue                string
		statusValue              string
		priorityValue            string
		createdAt                string
		updatedAt                string
		archived                 int
		labelsJSON               string
		blockedByJSON            string
		blocksJSON               string
		acceptanceJSON           string
		policyJSON               string
		progressJSON             string
		requiredCapabilitiesJSON string
		dispatchMode             sql.NullString
		allowParallelRuns        int
		runbook                  sql.NullString
		latestRunID              sql.NullString
		latestHandoffID          sql.NullString
		openGateIDsJSON          string
		lastDispatchAt           sql.NullString
		changeIDsJSON            string
		changeReadyState         sql.NullString
		changeReadyReasonsJSON   string
		permissionProfilesJSON   string
		scheduleJSON             string
		protected                int
		sensitive                int
		parent                   sql.NullString
		assignee                 sql.NullString
		reviewer                 sql.NullString
		summary                  sql.NullString
		description              sql.NullString
		notes                    sql.NullString
		reviewState              sql.NullString
		leaseActor               sql.NullString
		leaseKind                sql.NullString
		leaseAcquiredAt          sql.NullString
		leaseExpiresAt           sql.NullString
		leaseHeartbeatAt         sql.NullString
		template                 sql.NullString
		skillHint                sql.NullString
		blueprint                sql.NullString
	)
	if err := scanner.Scan(
		&ticket.ID,
		&ticket.Project,
		&ticket.Title,
		&typeValue,
		&statusValue,
		&priorityValue,
		&parent,
		&labelsJSON,
		&assignee,
		&reviewer,
		&blockedByJSON,
		&blocksJSON,
		&createdAt,
		&updatedAt,
		&ticket.SchemaVersion,
		&archived,
		&summary,
		&description,
		&acceptanceJSON,
		&notes,
		&policyJSON,
		&reviewState,
		&leaseActor,
		&leaseKind,
		&leaseAcquiredAt,
		&leaseExpiresAt,
		&leaseHeartbeatAt,
		&template,
		&skillHint,
		&blueprint,
		&progressJSON,
		&requiredCapabilitiesJSON,
		&dispatchMode,
		&allowParallelRuns,
		&runbook,
		&latestRunID,
		&latestHandoffID,
		&openGateIDsJSON,
		&lastDispatchAt,
		&changeIDsJSON,
		&changeReadyState,
		&changeReadyReasonsJSON,
		&permissionProfilesJSON,
		&protected,
		&sensitive,
		&scheduleJSON,
	); err != nil {
		return contracts.TicketSnapshot{}, err
	}
	parsedCreatedAt, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return contracts.TicketSnapshot{}, err
	}
	parsedUpdatedAt, err := time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		return contracts.TicketSnapshot{}, err
	}
	if err := json.Unmarshal([]byte(labelsJSON), &ticket.Labels); err != nil {
		return contracts.TicketSnapshot{}, err
	}
	if err := json.Unmarshal([]byte(blockedByJSON), &ticket.BlockedBy); err != nil {
		return contracts.TicketSnapshot{}, err
	}
	if err := json.Unmarshal([]byte(blocksJSON), &ticket.Blocks); err != nil {
		return contracts.TicketSnapshot{}, err
	}
	if err := json.Unmarshal([]byte(acceptanceJSON), &ticket.AcceptanceCriteria); err != nil {
		return contracts.TicketSnapshot{}, err
	}
	if strings.TrimSpace(policyJSON) == "" {
		policyJSON = `{}`
	}
	if err := json.Unmarshal([]byte(policyJSON), &ticket.Policy); err != nil {
		return contracts.TicketSnapshot{}, err
	}
	if strings.TrimSpace(progressJSON) == "" {
		progressJSON = `{}`
	}
	if err := json.Unmarshal([]byte(progressJSON), &ticket.Progress); err != nil {
		return contracts.TicketSnapshot{}, err
	}
	if strings.TrimSpace(requiredCapabilitiesJSON) == "" {
		requiredCapabilitiesJSON = `[]`
	}
	if err := json.Unmarshal([]byte(requiredCapabilitiesJSON), &ticket.RequiredCapabilities); err != nil {
		return contracts.TicketSnapshot{}, err
	}
	if strings.TrimSpace(openGateIDsJSON) == "" {
		openGateIDsJSON = `[]`
	}
	if err := json.Unmarshal([]byte(openGateIDsJSON), &ticket.OpenGateIDs); err != nil {
		return contracts.TicketSnapshot{}, err
	}
	if strings.TrimSpace(changeIDsJSON) == "" {
		changeIDsJSON = `[]`
	}
	if err := json.Unmarshal([]byte(changeIDsJSON), &ticket.ChangeIDs); err != nil {
		return contracts.TicketSnapshot{}, err
	}
	if strings.TrimSpace(changeReadyReasonsJSON) == "" {
		changeReadyReasonsJSON = `[]`
	}
	if err := json.Unmarshal([]byte(changeReadyReasonsJSON), &ticket.ChangeReadyReasons); err != nil {
		return contracts.TicketSnapshot{}, err
	}
	if strings.TrimSpace(permissionProfilesJSON) == "" {
		permissionProfilesJSON = `[]`
	}
	if err := json.Unmarshal([]byte(permissionProfilesJSON), &ticket.PermissionProfiles); err != nil {
		return contracts.TicketSnapshot{}, err
	}
	if strings.TrimSpace(scheduleJSON) != "" && strings.TrimSpace(scheduleJSON) != "null" {
		var schedule contracts.TicketSchedule
		if err := json.Unmarshal([]byte(scheduleJSON), &schedule); err != nil {
			return contracts.TicketSnapshot{}, err
		}
		ticket.Schedule = &schedule
	}
	ticket.Type = contracts.TicketType(typeValue)
	ticket.Status = contracts.Status(statusValue)
	ticket.Priority = contracts.Priority(priorityValue)
	if dispatchMode.Valid {
		ticket.DispatchMode = contracts.DispatchMode(dispatchMode.String)
	}
	ticket.AllowParallelRuns = allowParallelRuns == 1
	ticket.Protected = protected == 1
	ticket.Sensitive = sensitive == 1
	ticket.CreatedAt = parsedCreatedAt
	ticket.UpdatedAt = parsedUpdatedAt
	ticket.Archived = archived == 1
	if parent.Valid {
		ticket.Parent = parent.String
	}
	if assignee.Valid {
		ticket.Assignee = contracts.Actor(assignee.String)
	}
	if reviewer.Valid {
		ticket.Reviewer = contracts.Actor(reviewer.String)
	}
	if summary.Valid {
		ticket.Summary = summary.String
	}
	if description.Valid {
		ticket.Description = description.String
	}
	if notes.Valid {
		ticket.Notes = notes.String
	}
	if reviewState.Valid {
		ticket.ReviewState = contracts.ReviewState(reviewState.String)
	}
	if leaseActor.Valid {
		ticket.Lease.Actor = contracts.Actor(leaseActor.String)
	}
	if leaseKind.Valid {
		ticket.Lease.Kind = contracts.LeaseKind(leaseKind.String)
	}
	if leaseAcquiredAt.Valid {
		ticket.Lease.AcquiredAt, err = time.Parse(time.RFC3339Nano, leaseAcquiredAt.String)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
	}
	if leaseExpiresAt.Valid {
		ticket.Lease.ExpiresAt, err = time.Parse(time.RFC3339Nano, leaseExpiresAt.String)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
	}
	if leaseHeartbeatAt.Valid {
		ticket.Lease.LastHeartbeatAt, err = time.Parse(time.RFC3339Nano, leaseHeartbeatAt.String)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
	}
	if template.Valid {
		ticket.Template = template.String
	}
	if skillHint.Valid {
		ticket.SkillHint = skillHint.String
	}
	if blueprint.Valid {
		ticket.Blueprint = blueprint.String
	}
	if runbook.Valid {
		ticket.Runbook = runbook.String
	}
	if latestRunID.Valid {
		ticket.LatestRunID = latestRunID.String
	}
	if latestHandoffID.Valid {
		ticket.LatestHandoffID = latestHandoffID.String
	}
	if lastDispatchAt.Valid {
		ticket.LastDispatchAt, err = time.Parse(time.RFC3339Nano, lastDispatchAt.String)
		if err != nil {
			return contracts.TicketSnapshot{}, err
		}
	}
	if changeReadyState.Valid {
		ticket.ChangeReadyState = contracts.ChangeReadyState(changeReadyState.String)
	}
	return contracts.NormalizeTicketSnapshot(ticket), nil
}

func marshalTicketJSON(ticket contracts.TicketSnapshot) (labelsJSON string, blockedByJSON string, blocksJSON string, acceptanceJSON string, policyJSON string, progressJSON string, requiredCapabilitiesJSON string, openGateIDsJSON string, changeIDsJSON string, changeReadyReasonsJSON string, permissionProfilesJSON string, scheduleJSON string, err error) {
	labelsRaw, err := json.Marshal(ticket.Labels)
	if err != nil {
		return "", "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("marshal labels: %w", err)
	}
	blockedByRaw, err := json.Marshal(ticket.BlockedBy)
	if err != nil {
		return "", "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("marshal blocked_by: %w", err)
	}
	blocksRaw, err := json.Marshal(ticket.Blocks)
	if err != nil {
		return "", "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("marshal blocks: %w", err)
	}
	acceptanceRaw, err := json.Marshal(ticket.AcceptanceCriteria)
	if err != nil {
		return "", "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("marshal acceptance criteria: %w", err)
	}
	policyRaw, err := json.Marshal(ticket.Policy)
	if err != nil {
		return "", "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("marshal policy: %w", err)
	}
	progressRaw, err := json.Marshal(ticket.Progress)
	if err != nil {
		return "", "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("marshal progress: %w", err)
	}
	requiredCapabilitiesRaw, err := json.Marshal(ticket.RequiredCapabilities)
	if err != nil {
		return "", "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("marshal required capabilities: %w", err)
	}
	openGateIDsRaw, err := json.Marshal(ticket.OpenGateIDs)
	if err != nil {
		return "", "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("marshal open gate ids: %w", err)
	}
	changeIDsRaw, err := json.Marshal(ticket.ChangeIDs)
	if err != nil {
		return "", "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("marshal change ids: %w", err)
	}
	changeReadyReasonsRaw, err := json.Marshal(ticket.ChangeReadyReasons)
	if err != nil {
		return "", "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("marshal change ready reasons: %w", err)
	}
	permissionProfilesRaw, err := json.Marshal(ticket.PermissionProfiles)
	if err != nil {
		return "", "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("marshal permission profiles: %w", err)
	}
	scheduleRaw, err := json.Marshal(ticket.Schedule)
	if err != nil {
		return "", "", "", "", "", "", "", "", "", "", "", "", fmt.Errorf("marshal schedule: %w", err)
	}
	return string(labelsRaw), string(blockedByRaw), string(blocksRaw), string(acceptanceRaw), string(policyRaw), string(progressRaw), string(requiredCapabilitiesRaw), string(openGateIDsRaw), string(changeIDsRaw), string(changeReadyReasonsRaw), string(permissionProfilesRaw), string(scheduleRaw), nil
}

func extractTicketSnapshots(event contracts.Event) ([]contracts.TicketSnapshot, error) {
	if event.Payload == nil {
		return nil, nil
	}
	raw, err := json.Marshal(event.Payload)
	if err != nil {
		return nil, err
	}
	var wrapped struct {
		Ticket      contracts.TicketSnapshot `json:"ticket"`
		OtherTicket contracts.TicketSnapshot `json:"other_ticket"`
	}
	var candidates []contracts.TicketSnapshot
	if err := json.Unmarshal(raw, &wrapped); err == nil {
		candidates = append(candidates, wrapped.Ticket, wrapped.OtherTicket)
	}
	var direct contracts.TicketSnapshot
	if err := json.Unmarshal(raw, &direct); err == nil {
		candidates = append(candidates, direct)
	}
	result := make([]contracts.TicketSnapshot, 0, 2)
	seen := map[string]bool{}
	for _, ticket := range candidates {
		if ticket.ID == "" || seen[ticket.ID] {
			continue
		}
		if err := ticket.ValidateForCreate(); err != nil {
			// Other event kinds can have an id, and legacy records can
			// contain partial data. Only reject identifiable full snapshots.
			if ticket.SchemaVersion == contracts.CurrentSchemaVersion && ticket.Project != "" && contracts.IsValidTicketID(ticket.ID) {
				return nil, apperr.Wrap(apperr.CodeRepairNeeded, err, "invalid ticket snapshot %s in %s event %d: %v", ticket.ID, event.Project, event.EventID, err)
			}
			continue
		}
		seen[ticket.ID] = true
		result = append(result, contracts.NormalizeTicketSnapshot(ticket))
	}
	return result, nil
}

func extractAgentProfiles(payload any) []contracts.AgentProfile {
	if payload == nil {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	var profile contracts.AgentProfile
	if err := json.Unmarshal(raw, &profile); err != nil {
		return nil
	}
	if profile.Validate() != nil {
		return nil
	}
	return []contracts.AgentProfile{profile}
}

func extractRunSnapshots(payload any) []contracts.RunSnapshot {
	if payload == nil {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil
	}

	result := make([]contracts.RunSnapshot, 0, 1)
	seen := map[string]struct{}{}
	appendRun := func(run contracts.RunSnapshot) {
		if run.SchemaVersion == 0 {
			run.SchemaVersion = contracts.CurrentSchemaVersion
		}
		if run.Status == "" {
			run.Status = contracts.RunStatusPlanned
		}
		if run.Kind == "" {
			run.Kind = contracts.RunKindWork
		}
		if run.Validate() != nil {
			return
		}
		if _, ok := seen[run.RunID]; ok {
			return
		}
		seen[run.RunID] = struct{}{}
		result = append(result, run)
	}

	var wrapped struct {
		Run contracts.RunSnapshot `json:"run"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil {
		appendRun(wrapped.Run)
	}

	var run contracts.RunSnapshot
	if err := json.Unmarshal(raw, &run); err == nil {
		appendRun(run)
	}

	return result
}

func extractChangeRefs(payload any) []contracts.ChangeRef {
	if payload == nil {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	result := make([]contracts.ChangeRef, 0, 1)
	seen := map[string]struct{}{}
	appendChange := func(change contracts.ChangeRef) {
		if change.Validate() != nil {
			return
		}
		if _, ok := seen[change.ChangeID]; ok {
			return
		}
		seen[change.ChangeID] = struct{}{}
		result = append(result, change)
	}
	var wrapped struct {
		Change contracts.ChangeRef `json:"change"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil {
		appendChange(wrapped.Change)
	}
	var change contracts.ChangeRef
	if err := json.Unmarshal(raw, &change); err == nil {
		appendChange(change)
	}
	return result
}

func extractCheckResults(payload any) []contracts.CheckResult {
	if payload == nil {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	result := make([]contracts.CheckResult, 0, 1)
	seen := map[string]struct{}{}
	appendCheck := func(check contracts.CheckResult) {
		if check.Validate() != nil {
			return
		}
		if _, ok := seen[check.CheckID]; ok {
			return
		}
		seen[check.CheckID] = struct{}{}
		result = append(result, check)
	}
	var wrapped struct {
		Check contracts.CheckResult `json:"check"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil {
		appendCheck(wrapped.Check)
	}
	var check contracts.CheckResult
	if err := json.Unmarshal(raw, &check); err == nil {
		appendCheck(check)
	}
	return result
}

func extractGateSnapshots(payload any) []contracts.GateSnapshot {
	if payload == nil {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	var wrapped struct {
		Gate  contracts.GateSnapshot   `json:"gate"`
		Gates []contracts.GateSnapshot `json:"gates"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil {
		items := make([]contracts.GateSnapshot, 0, 1+len(wrapped.Gates))
		if wrapped.Gate.Validate() == nil {
			items = append(items, wrapped.Gate)
		}
		for _, gate := range wrapped.Gates {
			if gate.Validate() == nil {
				items = append(items, gate)
			}
		}
		if len(items) > 0 {
			return items
		}
	}
	var gate contracts.GateSnapshot
	if err := json.Unmarshal(raw, &gate); err == nil && gate.Validate() == nil {
		return []contracts.GateSnapshot{gate}
	}
	return nil
}

func extractEvidenceItems(payload any) []contracts.EvidenceItem {
	if payload == nil {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	var wrapped struct {
		Evidence contracts.EvidenceItem `json:"evidence"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil && wrapped.Evidence.Validate() == nil {
		return []contracts.EvidenceItem{wrapped.Evidence}
	}
	var evidence contracts.EvidenceItem
	if err := json.Unmarshal(raw, &evidence); err == nil && evidence.Validate() == nil {
		return []contracts.EvidenceItem{evidence}
	}
	return nil
}

func extractHandoffPackets(payload any) []contracts.HandoffPacket {
	if payload == nil {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	var wrapped struct {
		Handoff contracts.HandoffPacket `json:"handoff"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil && wrapped.Handoff.Validate() == nil {
		return []contracts.HandoffPacket{wrapped.Handoff}
	}
	var handoff contracts.HandoffPacket
	if err := json.Unmarshal(raw, &handoff); err == nil && handoff.Validate() == nil {
		return []contracts.HandoffPacket{handoff}
	}
	return nil
}

func nullable(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func nullableTime(value time.Time) any {
	if value.IsZero() {
		return nil
	}
	return value.UTC().Format(time.RFC3339Nano)
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}
