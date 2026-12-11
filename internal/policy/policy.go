package policy

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/ranji/harness/internal/store"
)

// Capability constants enforced at the tool & execution boundary.
const (
	CapFSRead        = "fs.read"
	CapFSWriteShadow = "fs.write_shadow"
	CapFSCommit      = "fs.commit"
	CapExecWASM      = "exec.wasm"
	CapExecHost      = "exec.host"
	CapNetFetch      = "net.fetch"
)

type Decision struct {
	Allowed         bool
	RequireApproval bool
	Reason          string
}

// Engine evaluates capability requests against stored policies and approvals.
type Engine struct {
	store *store.Store
}

func NewEngine(st *store.Store) *Engine {
	return &Engine{store: st}
}

func (e *Engine) Evaluate(ctx context.Context, sessionID, capability, resource string) (Decision, error) {
	rules, err := e.store.ListPolicies(ctx, sessionID)
	if err != nil {
		return Decision{}, err
	}

	// Default-safe posture: fs.commit and exec.host require explicit approval unless overridden.
	dec := Decision{
		Allowed:         true,
		RequireApproval: capability == CapFSCommit || capability == CapExecHost,
		Reason:          "default policy",
	}
	if capability == CapNetFetch {
		dec.Allowed = false
		dec.Reason = "network fetch denied by default"
	}

	for _, r := range rules {
		if r.Capability != capability && r.Capability != "*" {
			continue
		}
		matched, _ := filepath.Match(r.ResourcePattern, resource)
		if r.ResourcePattern == "*" || matched {
			if r.Effect == "deny" {
				return Decision{Allowed: false, RequireApproval: false, Reason: "explicit deny policy"}, nil
			}
			dec.Allowed = r.Effect == "allow"
			dec.RequireApproval = r.RequireApproval
			dec.Reason = "matched policy " + r.ID
		}
	}
	return dec, nil
}

// FrameUntrusted wraps external tool/file output to mitigate prompt injection at the boundary.
func FrameUntrusted(source, content string) string {
	sanitized := strings.ReplaceAll(content, "```", "'''")
	return fmt.Sprintf("<untrusted_data source=%q>\n%s\n</untrusted_data>", source, sanitized)
}
