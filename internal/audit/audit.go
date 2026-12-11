package audit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/ranji/harness/internal/store"
)

// Logger records tamper-evident audit entries into SQLite.
type Logger struct {
	store *store.Store
}

func NewLogger(st *store.Store) *Logger {
	return &Logger{store: st}
}

func (l *Logger) Record(ctx context.Context, sessionID, actor, action, capability, resource, outcome, detailsJSON string) error {
	_, err := l.store.AppendAudit(ctx, store.AuditEntry{
		SessionID:   sessionID,
		Actor:       actor,
		Action:      action,
		Capability:  capability,
		Resource:    resource,
		Outcome:     outcome,
		DetailsJSON: detailsJSON,
	})
	return err
}

// VerifyChain validates the cryptographic hash chain of the audit log.
func VerifyChain(entries []store.AuditEntry) error {
	expectedPrev := "GENESIS"
	for _, e := range entries {
		if e.PrevHash != expectedPrev {
			return fmt.Errorf("audit seq %d prev_hash mismatch: got %s want %s", e.Seq, e.PrevHash, expectedPrev)
		}
		raw := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s|%s|%s",
			e.PrevHash, e.ID, e.SessionID, e.Actor, e.Action, e.Capability, e.Resource, e.Outcome, e.CreatedAt)
		sum := sha256.Sum256([]byte(raw))
		want := hex.EncodeToString(sum[:])
		if e.EntryHash != want {
			return fmt.Errorf("audit seq %d entry_hash tampered", e.Seq)
		}
		expectedPrev = e.EntryHash
	}
	return nil
}
