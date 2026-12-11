package session

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ranji/harness/internal/store"
)

// Snapshot captures resumable session state stored in a checkpoint.
type Snapshot struct {
	Summary       string   `json:"summary"`
	DeliveredKeys []string `json:"delivered_keys,omitempty"`
}

// Manager coordinates persistent sessions, checkpoints, and state recovery.
type Manager struct {
	store *store.Store
}

// NewManager creates a new session Manager backed by st.
func NewManager(st *store.Store) *Manager {
	return &Manager{store: st}
}

func (m *Manager) Create(ctx context.Context, workspacePath string) (*store.Session, error) {
	sess, err := m.store.CreateSession(ctx, workspacePath)
	if err != nil {
		return nil, err
	}
	if _, err := m.Checkpoint(ctx, sess.ID, "session initialized", Snapshot{Summary: "initial"}); err != nil {
		return nil, err
	}
	return m.store.GetSession(ctx, sess.ID)
}

func (m *Manager) Resume(ctx context.Context, sessionID string) (*store.Session, *store.Checkpoint, error) {
	sess, err := m.store.GetSession(ctx, sessionID)
	if err != nil {
		return nil, nil, err
	}
	var cp *store.Checkpoint
	if sess.ActiveCheckpointID != "" {
		cp, err = m.store.GetCheckpoint(ctx, sess.ActiveCheckpointID)
		if err != nil {
			return nil, nil, fmt.Errorf("load active checkpoint: %w", err)
		}
	}
	return sess, cp, nil
}

func (m *Manager) Checkpoint(ctx context.Context, sessionID, summary string, snap Snapshot) (*store.Checkpoint, error) {
	sess, err := m.store.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return nil, err
	}
	return m.store.CreateCheckpoint(ctx, sessionID, sess.ActiveCheckpointID, summary, string(raw))
}

func (m *Manager) Rollback(ctx context.Context, sessionID, checkpointID string) (*store.Checkpoint, error) {
	cp, err := m.store.GetCheckpoint(ctx, checkpointID)
	if err != nil {
		return nil, err
	}
	if cp.SessionID != sessionID {
		return nil, fmt.Errorf("checkpoint %s does not belong to session %s", checkpointID, sessionID)
	}
	if err := m.store.UpdateSessionCheckpoint(ctx, sessionID, cp.ID); err != nil {
		return nil, err
	}
	return cp, nil
}
