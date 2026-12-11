package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

// Store wraps the SQLite persistent state engine.
type Store struct {
	db *sql.DB
}

// Open opens (or creates) a SQLite database at dsn and runs migrations.
// Use ":memory:" for an in-memory database during tests.
func Open(dsn string) (*Store, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// SQLite performs best with a single writer connection in WAL mode.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schemaSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	return &Store{db: db}, nil
}

// Close closes the underlying database connection.
func (s *Store) Close() error {
	return s.db.Close()
}

// DB exposes the underlying *sql.DB for advanced queries if needed.
func (s *Store) DB() *sql.DB {
	return s.db
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

func hashString(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

// Session represents a persistent runtime session.
type Session struct {
	ID                 string
	WorkspacePath      string
	Status             string
	ActiveCheckpointID string
	CreatedAt          string
	UpdatedAt          string
}

func (s *Store) CreateSession(ctx context.Context, workspacePath string) (*Session, error) {
	now := nowRFC3339()
	sess := &Session{
		ID:            uuid.NewString(),
		WorkspacePath: workspacePath,
		Status:        "active",
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (id, workspace_path, status, active_checkpoint_id, created_at, updated_at)
		 VALUES (?, ?, ?, '', ?, ?)`,
		sess.ID, sess.WorkspacePath, sess.Status, sess.CreatedAt, sess.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}
	return sess, nil
}

func (s *Store) GetSession(ctx context.Context, id string) (*Session, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, workspace_path, status, COALESCE(active_checkpoint_id, ''), created_at, updated_at
		 FROM sessions WHERE id = ?`, id,
	)
	var sess Session
	if err := row.Scan(&sess.ID, &sess.WorkspacePath, &sess.Status, &sess.ActiveCheckpointID, &sess.CreatedAt, &sess.UpdatedAt); err != nil {
		return nil, fmt.Errorf("get session: %w", err)
	}
	return &sess, nil
}

func (s *Store) ListSessions(ctx context.Context) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_path, status, COALESCE(active_checkpoint_id, ''), created_at, updated_at
		 FROM sessions ORDER BY updated_at DESC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		var sess Session
		if err := rows.Scan(&sess.ID, &sess.WorkspacePath, &sess.Status, &sess.ActiveCheckpointID, &sess.CreatedAt, &sess.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

func (s *Store) UpdateSessionCheckpoint(ctx context.Context, sessionID, checkpointID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET active_checkpoint_id = ?, updated_at = ? WHERE id = ?`,
		checkpointID, nowRFC3339(), sessionID,
	)
	return err
}

// Checkpoint captures recoverable session state.
type Checkpoint struct {
	ID                 string
	SessionID          string
	ParentCheckpointID string
	Summary            string
	StateHash          string
	SnapshotJSON       string
	CreatedAt          string
}

func (s *Store) CreateCheckpoint(ctx context.Context, sessionID, parentID, summary, snapshotJSON string) (*Checkpoint, error) {
	if snapshotJSON == "" {
		snapshotJSON = "{}"
	}
	cp := &Checkpoint{
		ID:                 uuid.NewString(),
		SessionID:          sessionID,
		ParentCheckpointID: parentID,
		Summary:            summary,
		StateHash:          hashString(sessionID + "|" + parentID + "|" + summary + "|" + snapshotJSON),
		SnapshotJSON:       snapshotJSON,
		CreatedAt:          nowRFC3339(),
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO checkpoints (id, session_id, parent_checkpoint_id, summary, state_hash, snapshot_json, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		cp.ID, cp.SessionID, cp.ParentCheckpointID, cp.Summary, cp.StateHash, cp.SnapshotJSON, cp.CreatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("create checkpoint: %w", err)
	}
	if err := s.UpdateSessionCheckpoint(ctx, sessionID, cp.ID); err != nil {
		return nil, fmt.Errorf("update session checkpoint: %w", err)
	}
	return cp, nil
}

func (s *Store) GetCheckpoint(ctx context.Context, id string) (*Checkpoint, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, session_id, COALESCE(parent_checkpoint_id, ''), summary, state_hash, snapshot_json, created_at
		 FROM checkpoints WHERE id = ?`, id,
	)
	var cp Checkpoint
	if err := row.Scan(&cp.ID, &cp.SessionID, &cp.ParentCheckpointID, &cp.Summary, &cp.StateHash, &cp.SnapshotJSON, &cp.CreatedAt); err != nil {
		return nil, fmt.Errorf("get checkpoint: %w", err)
	}
	return &cp, nil
}

func (s *Store) ListCheckpoints(ctx context.Context, sessionID string) ([]Checkpoint, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, session_id, COALESCE(parent_checkpoint_id, ''), summary, state_hash, snapshot_json, created_at
		 FROM checkpoints WHERE session_id = ? ORDER BY created_at DESC`, sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("list checkpoints: %w", err)
	}
	defer rows.Close()
	var out []Checkpoint
	for rows.Next() {
		var cp Checkpoint
		if err := rows.Scan(&cp.ID, &cp.SessionID, &cp.ParentCheckpointID, &cp.Summary, &cp.StateHash, &cp.SnapshotJSON, &cp.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, cp)
	}
	return out, rows.Err()
}

// Task represents a unit of work tracked by the harness.
type Task struct {
	ID                string
	SessionID         string
	ParentTaskID      string
	Title             string
	Description       string
	Status            string
	Priority          int
	AssignedCoroutine string
	TokenBudget       int
	TokensUsed        int
	ResultJSON        string
	CreatedAt         string
	UpdatedAt         string
}

func (s *Store) CreateTask(ctx context.Context, t Task) (*Task, error) {
	now := nowRFC3339()
	if t.ID == "" {
		t.ID = uuid.NewString()
	}
	if t.Status == "" {
		t.Status = "pending"
	}
	if t.ResultJSON == "" {
		t.ResultJSON = "{}"
	}
	t.CreatedAt = now
	t.UpdatedAt = now
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO tasks (id, session_id, parent_task_id, title, description, status, priority, assigned_coroutine, token_budget, tokens_used, result_json, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.SessionID, t.ParentTaskID, t.Title, t.Description, t.Status, t.Priority, t.AssignedCoroutine, t.TokenBudget, t.TokensUsed, t.ResultJSON, t.CreatedAt, t.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("create task: %w", err)
	}
	return &t, nil
}

func (s *Store) GetTask(ctx context.Context, id string) (*Task, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, session_id, COALESCE(parent_task_id, ''), title, description, status, priority, assigned_coroutine, token_budget, tokens_used, result_json, created_at, updated_at
		 FROM tasks WHERE id = ?`, id,
	)
	var t Task
	if err := row.Scan(&t.ID, &t.SessionID, &t.ParentTaskID, &t.Title, &t.Description, &t.Status, &t.Priority, &t.AssignedCoroutine, &t.TokenBudget, &t.TokensUsed, &t.ResultJSON, &t.CreatedAt, &t.UpdatedAt); err != nil {
		return nil, fmt.Errorf("get task: %w", err)
	}
	return &t, nil
}

func (s *Store) ListTasks(ctx context.Context, sessionID string) ([]Task, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, session_id, COALESCE(parent_task_id, ''), title, description, status, priority, assigned_coroutine, token_budget, tokens_used, result_json, created_at, updated_at
		 FROM tasks WHERE session_id = ? ORDER BY priority DESC, created_at ASC`, sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		var t Task
		if err := rows.Scan(&t.ID, &t.SessionID, &t.ParentTaskID, &t.Title, &t.Description, &t.Status, &t.Priority, &t.AssignedCoroutine, &t.TokenBudget, &t.TokensUsed, &t.ResultJSON, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) UpdateTaskStatus(ctx context.Context, id, status, resultJSON string) error {
	if resultJSON == "" {
		resultJSON = "{}"
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE tasks SET status = ?, result_json = ?, updated_at = ? WHERE id = ?`,
		status, resultJSON, nowRFC3339(), id,
	)
	return err
}

func (s *Store) AddTaskTokens(ctx context.Context, id string, delta int) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE tasks SET tokens_used = tokens_used + ?, updated_at = ? WHERE id = ?`,
		delta, nowRFC3339(), id,
	)
	return err
}

func (s *Store) AddTaskDependency(ctx context.Context, taskID, dependsOnID string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO task_dependencies (task_id, depends_on_task_id) VALUES (?, ?)`,
		taskID, dependsOnID,
	)
	return err
}

func (s *Store) GetTaskDependencies(ctx context.Context, taskID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT depends_on_task_id FROM task_dependencies WHERE task_id = ?`, taskID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var deps []string
	for rows.Next() {
		var dep string
		if err := rows.Scan(&dep); err != nil {
			return nil, err
		}
		deps = append(deps, dep)
	}
	return deps, rows.Err()
}

// BlackboardEntry is a shared-state record written/read by coroutines.
type BlackboardEntry struct {
	ID              string
	SessionID       string
	TaskID          string
	AuthorCoroutine string
	Kind            string
	Key             string
	ValueJSON       string
	Version         int
	CreatedAt       string
}

func (s *Store) PostBlackboard(ctx context.Context, e BlackboardEntry) (*BlackboardEntry, error) {
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	if e.ValueJSON == "" {
		e.ValueJSON = "{}"
	}
	e.CreatedAt = nowRFC3339()

	var maxVer sql.NullInt64
	if err := s.db.QueryRowContext(ctx,
		`SELECT MAX(version) FROM blackboard_entries WHERE session_id = ? AND key = ?`,
		e.SessionID, e.Key,
	).Scan(&maxVer); err != nil {
		return nil, err
	}
	e.Version = int(maxVer.Int64) + 1

	_, err := s.db.ExecContext(ctx,
		`INSERT INTO blackboard_entries (id, session_id, task_id, author_coroutine, kind, key, value_json, version, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.SessionID, e.TaskID, e.AuthorCoroutine, e.Kind, e.Key, e.ValueJSON, e.Version, e.CreatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("post blackboard: %w", err)
	}
	return &e, nil
}

func (s *Store) ListBlackboard(ctx context.Context, sessionID string) ([]BlackboardEntry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, session_id, task_id, author_coroutine, kind, key, value_json, version, created_at
		 FROM blackboard_entries WHERE session_id = ? ORDER BY created_at ASC`, sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("list blackboard: %w", err)
	}
	defer rows.Close()
	var out []BlackboardEntry
	for rows.Next() {
		var e BlackboardEntry
		if err := rows.Scan(&e.ID, &e.SessionID, &e.TaskID, &e.AuthorCoroutine, &e.Kind, &e.Key, &e.ValueJSON, &e.Version, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// MemoryItem is a persistent knowledge item indexed by FTS5.
type MemoryItem struct {
	ID          string
	SessionID   string
	Kind        string
	Title       string
	Body        string
	Tags        string
	ContentHash string
	CreatedAt   string
}

func (s *Store) AddMemory(ctx context.Context, m MemoryItem) (*MemoryItem, error) {
	if m.ID == "" {
		m.ID = uuid.NewString()
	}
	m.ContentHash = hashString(m.Kind + "|" + m.Title + "|" + m.Body)
	m.CreatedAt = nowRFC3339()

	_, err := s.db.ExecContext(ctx,
		`INSERT INTO memory_items (id, session_id, kind, title, body, tags, content_hash, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.SessionID, m.Kind, m.Title, m.Body, m.Tags, m.ContentHash, m.CreatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("add memory: %w", err)
	}
	return &m, nil
}

func (s *Store) SearchMemory(ctx context.Context, sessionID, query string, limit int) ([]MemoryItem, error) {
	if limit <= 0 {
		limit = 10
	}
	clean := sanitizeFTSQuery(query)
	if clean == "" {
		return nil, nil
	}
	var rows *sql.Rows
	var err error
	if sessionID != "" {
		rows, err = s.db.QueryContext(ctx,
			`SELECT m.id, m.session_id, m.kind, m.title, m.body, m.tags, m.content_hash, m.created_at
			 FROM memory_fts f
			 JOIN memory_items m ON m.rowid = f.rowid
			 WHERE memory_fts MATCH ? AND (m.session_id = ? OR m.session_id = '')
			 ORDER BY bm25(memory_fts) LIMIT ?`,
			clean, sessionID, limit,
		)
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT m.id, m.session_id, m.kind, m.title, m.body, m.tags, m.content_hash, m.created_at
			 FROM memory_fts f
			 JOIN memory_items m ON m.rowid = f.rowid
			 WHERE memory_fts MATCH ?
			 ORDER BY bm25(memory_fts) LIMIT ?`,
			clean, limit,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("search memory: %w", err)
	}
	defer rows.Close()
	var out []MemoryItem
	for rows.Next() {
		var m MemoryItem
		if err := rows.Scan(&m.ID, &m.SessionID, &m.Kind, &m.Title, &m.Body, &m.Tags, &m.ContentHash, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func sanitizeFTSQuery(q string) string {
	fields := strings.Fields(q)
	if len(fields) == 0 {
		return ""
	}
	quoted := make([]string, 0, len(fields))
	for _, f := range fields {
		f = strings.ReplaceAll(f, `"`, "")
		if f != "" {
			quoted = append(quoted, `"`+f+`"`)
		}
	}
	return strings.Join(quoted, " OR ")
}

// ExecutionEvent records a model call, tool call, verification, or error.
type ExecutionEvent struct {
	ID           string
	SessionID    string
	TaskID       string
	CoroutineID  string
	EventType    string
	Provider     string
	Model        string
	PayloadJSON  string
	InputTokens  int
	OutputTokens int
	LatencyMs    int64
	CreatedAt    string
}

func (s *Store) RecordEvent(ctx context.Context, ev ExecutionEvent) (*ExecutionEvent, error) {
	if ev.ID == "" {
		ev.ID = uuid.NewString()
	}
	if ev.PayloadJSON == "" {
		ev.PayloadJSON = "{}"
	}
	ev.CreatedAt = nowRFC3339()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO execution_events (id, session_id, task_id, coroutine_id, event_type, provider, model, payload_json, input_tokens, output_tokens, latency_ms, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.ID, ev.SessionID, ev.TaskID, ev.CoroutineID, ev.EventType, ev.Provider, ev.Model, ev.PayloadJSON, ev.InputTokens, ev.OutputTokens, ev.LatencyMs, ev.CreatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("record event: %w", err)
	}
	return &ev, nil
}

func (s *Store) ListEvents(ctx context.Context, sessionID string) ([]ExecutionEvent, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, session_id, task_id, coroutine_id, event_type, provider, model, payload_json, input_tokens, output_tokens, latency_ms, created_at
		 FROM execution_events WHERE session_id = ? ORDER BY created_at ASC`, sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	defer rows.Close()
	var out []ExecutionEvent
	for rows.Next() {
		var ev ExecutionEvent
		if err := rows.Scan(&ev.ID, &ev.SessionID, &ev.TaskID, &ev.CoroutineID, &ev.EventType, &ev.Provider, &ev.Model, &ev.PayloadJSON, &ev.InputTokens, &ev.OutputTokens, &ev.LatencyMs, &ev.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// PolicyRule defines a capability permission rule.
type PolicyRule struct {
	ID              string
	SessionID       string
	Capability      string
	ResourcePattern string
	Effect          string // allow | deny
	RequireApproval bool
	CreatedAt       string
}

func (s *Store) AddPolicy(ctx context.Context, p PolicyRule) (*PolicyRule, error) {
	if p.ID == "" {
		p.ID = uuid.NewString()
	}
	if p.ResourcePattern == "" {
		p.ResourcePattern = "*"
	}
	p.CreatedAt = nowRFC3339()
	reqInt := 0
	if p.RequireApproval {
		reqInt = 1
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO policies (id, session_id, capability, resource_pattern, effect, require_approval, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.SessionID, p.Capability, p.ResourcePattern, p.Effect, reqInt, p.CreatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("add policy: %w", err)
	}
	return &p, nil
}

func (s *Store) ListPolicies(ctx context.Context, sessionID string) ([]PolicyRule, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, session_id, capability, resource_pattern, effect, require_approval, created_at
		 FROM policies WHERE session_id = ? OR session_id = '' ORDER BY created_at ASC`, sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("list policies: %w", err)
	}
	defer rows.Close()
	var out []PolicyRule
	for rows.Next() {
		var p PolicyRule
		var reqInt int
		if err := rows.Scan(&p.ID, &p.SessionID, &p.Capability, &p.ResourcePattern, &p.Effect, &reqInt, &p.CreatedAt); err != nil {
			return nil, err
		}
		p.RequireApproval = reqInt != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

// Approval represents an explicit approval request for a gated operation.
type Approval struct {
	ID        string
	SessionID string
	Capability string
	Resource  string
	Reason    string
	Status    string // pending | approved | denied
	DecidedBy string
	CreatedAt string
	DecidedAt string
}

func (s *Store) CreateApproval(ctx context.Context, a Approval) (*Approval, error) {
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	if a.Status == "" {
		a.Status = "pending"
	}
	a.CreatedAt = nowRFC3339()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO approvals (id, session_id, capability, resource, reason, status, decided_by, created_at, decided_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, '')`,
		a.ID, a.SessionID, a.Capability, a.Resource, a.Reason, a.Status, a.DecidedBy, a.CreatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("create approval: %w", err)
	}
	return &a, nil
}

func (s *Store) ResolveApproval(ctx context.Context, id, status, decidedBy string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE approvals SET status = ?, decided_by = ?, decided_at = ? WHERE id = ?`,
		status, decidedBy, nowRFC3339(), id,
	)
	return err
}

func (s *Store) GetApproval(ctx context.Context, id string) (*Approval, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, session_id, capability, resource, reason, status, decided_by, created_at, decided_at
		 FROM approvals WHERE id = ?`, id,
	)
	var a Approval
	if err := row.Scan(&a.ID, &a.SessionID, &a.Capability, &a.Resource, &a.Reason, &a.Status, &a.DecidedBy, &a.CreatedAt, &a.DecidedAt); err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Store) ListApprovals(ctx context.Context, sessionID string) ([]Approval, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, session_id, capability, resource, reason, status, decided_by, created_at, decided_at
		 FROM approvals WHERE session_id = ? ORDER BY created_at DESC`, sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Approval
	for rows.Next() {
		var a Approval
		if err := rows.Scan(&a.ID, &a.SessionID, &a.Capability, &a.Resource, &a.Reason, &a.Status, &a.DecidedBy, &a.CreatedAt, &a.DecidedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AuditEntry is a tamper-evident hash-chained audit record.
type AuditEntry struct {
	Seq         int64
	ID          string
	SessionID   string
	Actor       string
	Action      string
	Capability  string
	Resource    string
	Outcome     string
	DetailsJSON string
	PrevHash    string
	EntryHash   string
	CreatedAt   string
}

func (s *Store) AppendAudit(ctx context.Context, e AuditEntry) (*AuditEntry, error) {
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	if e.DetailsJSON == "" {
		e.DetailsJSON = "{}"
	}
	e.CreatedAt = nowRFC3339()

	var prevHash string
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT entry_hash FROM audit_log ORDER BY seq DESC LIMIT 1), 'GENESIS')`).Scan(&prevHash)
	if err != nil {
		return nil, fmt.Errorf("read prev audit hash: %w", err)
	}
	e.PrevHash = prevHash
	e.EntryHash = hashString(fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s|%s|%s",
		e.PrevHash, e.ID, e.SessionID, e.Actor, e.Action, e.Capability, e.Resource, e.Outcome, e.CreatedAt))

	res, err := s.db.ExecContext(ctx,
		`INSERT INTO audit_log (id, session_id, actor, action, capability, resource, outcome, details_json, prev_hash, entry_hash, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.SessionID, e.Actor, e.Action, e.Capability, e.Resource, e.Outcome, e.DetailsJSON, e.PrevHash, e.EntryHash, e.CreatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("append audit: %w", err)
	}
	seq, _ := res.LastInsertId()
	e.Seq = seq
	return &e, nil
}

func (s *Store) ListAudit(ctx context.Context, sessionID string) ([]AuditEntry, error) {
	var rows *sql.Rows
	var err error
	if sessionID != "" {
		rows, err = s.db.QueryContext(ctx,
			`SELECT seq, id, session_id, actor, action, capability, resource, outcome, details_json, prev_hash, entry_hash, created_at
			 FROM audit_log WHERE session_id = ? ORDER BY seq ASC`, sessionID,
		)
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT seq, id, session_id, actor, action, capability, resource, outcome, details_json, prev_hash, entry_hash, created_at
			 FROM audit_log ORDER BY seq ASC`,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("list audit: %w", err)
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.Seq, &e.ID, &e.SessionID, &e.Actor, &e.Action, &e.Capability, &e.Resource, &e.Outcome, &e.DetailsJSON, &e.PrevHash, &e.EntryHash, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
