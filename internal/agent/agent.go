package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ranji/harness/internal/audit"
	contextcompiler "github.com/ranji/harness/internal/context"
	"github.com/ranji/harness/internal/governor"
	shadowio "github.com/ranji/harness/internal/io"
	"github.com/ranji/harness/internal/policy"
	"github.com/ranji/harness/internal/provider"
	"github.com/ranji/harness/internal/session"
	"github.com/ranji/harness/internal/store"
	"github.com/ranji/harness/internal/verify"
)

// ApprovalFunc asks the caller/user whether a gated capability should proceed.
type ApprovalFunc func(capability, resource, reason string) bool

// Runner executes a stateful, policy-gated coding agent loop over ShadowFS.
type Runner struct {
	store     *store.Store
	sessMgr   *session.Manager
	prov      provider.Provider
	model     string
	compiler  *contextcompiler.Compiler
	governor  *governor.Governor
	shadow    *shadowio.ShadowFS
	policy    *policy.Engine
	audit     *audit.Logger
	workspace string
	sessionID string
	approve   ApprovalFunc
	verbose   bool
	history   []provider.Message
}

type Config struct {
	Store     *store.Store
	Provider  provider.Provider
	Model     string
	Workspace string
	SessionID string
	Approve   ApprovalFunc
	Verbose   bool
}

func NewRunner(ctx context.Context, cfg Config) (*Runner, error) {
	if cfg.Workspace == "" {
		cfg.Workspace = "."
	}
	absWS, err := filepath.Abs(cfg.Workspace)
	if err != nil {
		return nil, err
	}
	sessMgr := session.NewManager(cfg.Store)
	sessID := cfg.SessionID
	if sessID == "" {
		s, err := sessMgr.Create(ctx, absWS)
		if err != nil {
			return nil, err
		}
		sessID = s.ID
	}
	sfs, err := shadowio.NewShadowFS(absWS)
	if err != nil {
		return nil, err
	}
	approve := cfg.Approve
	if approve == nil {
		approve = defaultStdinApprove
	}
	return &Runner{
		store:     cfg.Store,
		sessMgr:   sessMgr,
		prov:      cfg.Provider,
		model:     cfg.Model,
		compiler:  contextcompiler.NewCompiler(cfg.Store),
		governor:  governor.NewGovernor(cfg.Store, governor.Budget{SessionMaxTokens: 200000, TaskMaxTokens: 50000}),
		shadow:    sfs,
		policy:    policy.NewEngine(cfg.Store),
		audit:     audit.NewLogger(cfg.Store),
		workspace: absWS,
		sessionID: sessID,
		approve:   approve,
		verbose:   cfg.Verbose,
	}, nil
}

func (r *Runner) SessionID() string     { return r.sessionID }
func (r *Runner) Shadow() *shadowio.ShadowFS { return r.shadow }

func defaultStdinApprove(capability, resource, reason string) bool {
	fmt.Printf("\n[APPROVAL REQUIRED] capability=%s resource=%s (%s)\nApprove? [y/N]: ", capability, resource, reason)
	reader := bufio.NewReader(os.Stdin)
	line, _ := reader.ReadString('\n')
	ans := strings.TrimSpace(strings.ToLower(line))
	return ans == "y" || ans == "yes"
}

func toolSpecs() []provider.ToolSpec {
	return []provider.ToolSpec{
		{
			Name:        "list_files",
			Description: "List files in the workspace (relative paths).",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{"subdir": map[string]any{"type": "string"}}},
		},
		{
			Name:        "read_range",
			Description: "Read a line range from a workspace or shadow file.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":       map[string]any{"type": "string"},
					"start_line": map[string]any{"type": "integer"},
					"end_line":   map[string]any{"type": "integer"},
				},
				"required": []string{"path"},
			},
		},
		{
			Name:        "propose_write",
			Description: "Stage a new or updated file in the shadow filesystem (does not overwrite disk until approved).",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":    map[string]any{"type": "string"},
					"content": map[string]any{"type": "string"},
				},
				"required": []string{"path", "content"},
			},
		},
		{
			Name:        "propose_edit",
			Description: "Replace an exact text snippet in a file in the shadow filesystem.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":     map[string]any{"type": "string"},
					"old_text": map[string]any{"type": "string"},
					"new_text": map[string]any{"type": "string"},
				},
				"required": []string{"path", "old_text", "new_text"},
			},
		},
		{
			Name:        "search_pattern",
			Description: "Search workspace and shadow files for a text pattern (returns path:line: text).",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pattern": map[string]any{"type": "string"},
					"subdir":  map[string]any{"type": "string"},
				},
				"required": []string{"pattern"},
			},
		},
		{
			Name:        "run_verify",
			Description: "Run verification (go_test or go_build) against staged ShadowFS changes in an isolated temp snapshot.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"check": map[string]any{"type": "string", "enum": []string{"go_test", "go_build"}},
				},
			},
		},
		{
			Name:        "exec_command",
			Description: "Execute a host command (e.g. python, pip, pytest) in the workspace after explicit user approval.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"command": map[string]any{"type": "string"},
					"args":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
				"required": []string{"command"},
			},
		},
	}
}

// RunTurn executes a user prompt with up to maxSteps tool iterations.
func (r *Runner) RunTurn(ctx context.Context, userPrompt string, maxSteps int) (string, error) {
	if maxSteps <= 0 {
		maxSteps = 6
	}
	task, err := r.store.CreateTask(ctx, store.Task{
		SessionID:   r.sessionID,
		Title:       truncate(userPrompt, 80),
		Description: userPrompt,
		TokenBudget: 50000,
	})
	if err != nil {
		return "", err
	}

	compiled, err := r.compiler.Compile(ctx, contextcompiler.CompileRequest{
		SessionID: r.sessionID,
		TaskID:    task.ID,
		Query:     userPrompt,
		MaxTokens: 3000,
	})
	if err != nil {
		return "", err
	}
	if r.verbose {
		fmt.Printf("[verbose] compiled context: est_tokens=%d included=%d skipped_dupes=%d\n",
			compiled.EstimatedToken, len(compiled.IncludedKeys), compiled.SkippedDupes)
	}

	sysPrompt := `You are a coding assistant running inside the Harness AI runtime.
Available tools: list_files(subdir), search_pattern(pattern, subdir), read_range(path, start_line, end_line), propose_write(path, content), propose_edit(path, old_text, new_text), run_verify(check), exec_command(command, args).
Rules:
- Only use propose_write or propose_edit if the user explicitly asks to create or modify files.
- For questions or summaries, only use list_files, search_pattern, and read_range, then reply in plain text (no JSON).
- Always call read_range on a file before calling propose_edit on it.
- After staging Go edits, call run_verify(check="go_test"). Use exec_command(command, args) when asked to install/run Python, Node, or other host commands.
If native tool calling is unavailable, reply with a single JSON block: {"tool":"<name>","args":{...}}.`

	msgs := []provider.Message{{Role: provider.RoleSystem, Content: sysPrompt}}
	msgs = append(msgs, compiled.Messages...)
	if len(r.history) > 0 {
		msgs = append(msgs, r.history...)
	}
	msgs = append(msgs, provider.Message{Role: provider.RoleUser, Content: userPrompt})

	var finalOutput string
	var lastErrSig string
	repeatErrCount := 0
	for step := 0; step < maxSteps; step++ {
		planned := provider.EstimateMessagesTokens(msgs)
		if err := r.governor.CheckAllow(ctx, r.sessionID, task.ID, planned); err != nil {
			return "", err
		}

		start := time.Now()
		if r.verbose {
			fmt.Printf("● Step %d/%d · %s (%s) · %d planned tokens\n",
				step+1, maxSteps, r.prov.Name(), r.model, planned)
		}
		var resp *provider.CompletionResponse
		if r.prov.Capabilities().SupportsStream {
			ch, err := r.prov.Stream(ctx, provider.CompletionRequest{
				Model:    r.model,
				Messages: msgs,
				Tools:    toolSpecs(),
			})
			if err != nil {
				return "", err
			}
			printedHeader := false
			for ev := range ch {
				if ev.Err != nil {
					return "", ev.Err
				}
				if ev.Delta != "" {
					if !printedHeader {
						fmt.Print("  ")
						printedHeader = true
					}
					fmt.Print(ev.Delta)
				}
				if ev.Done && ev.Response != nil {
					resp = ev.Response
				}
			}
			if printedHeader {
				fmt.Println()
			}
		} else {
			resp, err = r.prov.Complete(ctx, provider.CompletionRequest{
				Model:    r.model,
				Messages: msgs,
				Tools:    toolSpecs(),
			})
			if err != nil {
				return "", err
			}
			if resp.Content != "" {
				fmt.Println("  " + resp.Content)
			}
		}
		latency := time.Since(start).Milliseconds()
		if resp == nil {
			return "", fmt.Errorf("empty response from provider")
		}
		if r.verbose {
			fmt.Printf("  ⎿  done in %dms · %d in / %d out tokens · %d tool_call(s)\n",
				latency, resp.Usage.InputTokens, resp.Usage.OutputTokens, len(resp.ToolCalls))
		}
		_ = r.governor.RecordUsage(ctx, r.sessionID, task.ID, "main", resp.Provider, resp.Model, resp.Usage.InputTokens, resp.Usage.OutputTokens, latency)

		calls := resp.ToolCalls
		if len(calls) == 0 {
			calls = parseFallbackToolCalls(resp.Content)
		}

		if len(calls) == 0 {
			finalOutput = resp.Content
			break
		}

		msgs = append(msgs, provider.Message{Role: provider.RoleAssistant, Content: resp.Content, ToolCalls: calls})
		for _, tc := range calls {
			fmt.Printf("● %s(%v)\n", tc.Name, tc.Arguments)
			out, err := r.execTool(ctx, tc)
			if err != nil {
				out = "ERROR: " + err.Error()
				sig := fmt.Sprintf("%s:%v:%s", tc.Name, tc.Arguments, out)
				if sig == lastErrSig {
					repeatErrCount++
				} else {
					lastErrSig = sig
					repeatErrCount = 1
				}
				if repeatErrCount >= 2 {
					out += "\nHINT: You already tried this exact failing call. Stop repeating it; call read_range first or answer the user directly."
				}
			} else {
				lastErrSig = ""
				repeatErrCount = 0
			}
			fmt.Printf("  ⎿  %s\n", truncate(strings.ReplaceAll(out, "\n", " | "), 120))
			framed := policy.FrameUntrusted("tool:"+tc.Name, out)
			msgs = append(msgs, provider.Message{
				Role:       provider.RoleTool,
				Name:       tc.Name,
				ToolCallID: tc.ID,
				Content:    framed,
			})
		}
	}

	_, _ = r.store.AddMemory(ctx, store.MemoryItem{
		SessionID: r.sessionID,
		Kind:      "turn",
		Title:     truncate(userPrompt, 60),
		Body:      truncate(finalOutput, 500),
		Tags:      "chat",
	})
	if finalOutput != "" {
		r.history = append(r.history,
			provider.Message{Role: provider.RoleUser, Content: userPrompt},
			provider.Message{Role: provider.RoleAssistant, Content: truncate(finalOutput, 800)},
		)
		if len(r.history) > 6 {
			r.history = r.history[len(r.history)-6:]
		}
	}
	_ = r.store.UpdateTaskStatus(ctx, task.ID, "completed", "{}")
	return finalOutput, nil
}

func (r *Runner) execTool(ctx context.Context, tc provider.ToolCall) (string, error) {
	switch tc.Name {
	case "list_files":
		subdir, _ := tc.Arguments["subdir"].(string)
		root := filepath.Join(r.workspace, filepath.Clean(subdir))
		var files []string
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			if !d.IsDir() {
				rel, _ := filepath.Rel(r.workspace, p)
				files = append(files, filepath.ToSlash(rel))
				if len(files) >= 100 {
					return filepath.SkipAll
				}
			}
			return nil
		})
		_ = r.audit.Record(ctx, r.sessionID, "agent", "tool.list_files", policy.CapFSRead, subdir, "allow", "{}")
		return strings.Join(files, "\n"), err

	case "read_range":
		path, _ := tc.Arguments["path"].(string)
		startLine := intArg(tc.Arguments["start_line"], 1)
		endLine := intArg(tc.Arguments["end_line"], 200)
		dec, err := r.policy.Evaluate(ctx, r.sessionID, policy.CapFSRead, path)
		if err != nil || !dec.Allowed {
			_ = r.audit.Record(ctx, r.sessionID, "agent", "tool.read_range", policy.CapFSRead, path, "deny", "{}")
			return "", fmt.Errorf("policy denied read on %s", path)
		}
		content, err := r.shadow.ReadRange(path, startLine, endLine)
		_ = r.audit.Record(ctx, r.sessionID, "agent", "tool.read_range", policy.CapFSRead, path, "allow", "{}")
		return content, err

	case "propose_write":
		path, _ := tc.Arguments["path"].(string)
		content, _ := tc.Arguments["content"].(string)
		dec, err := r.policy.Evaluate(ctx, r.sessionID, policy.CapFSWriteShadow, path)
		if err != nil || !dec.Allowed {
			return "", fmt.Errorf("policy denied shadow write on %s", path)
		}
		err = r.shadow.ProposeWrite(path, []byte(content))
		_ = r.audit.Record(ctx, r.sessionID, "agent", "tool.propose_write", policy.CapFSWriteShadow, path, "allow", "{}")
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("staged %s (%d bytes) in shadow filesystem", path, len(content)), nil

	case "propose_edit":
		path, _ := tc.Arguments["path"].(string)
		oldText, _ := tc.Arguments["old_text"].(string)
		newText, _ := tc.Arguments["new_text"].(string)
		err := r.shadow.ProposeEdit(path, oldText, newText)
		_ = r.audit.Record(ctx, r.sessionID, "agent", "tool.propose_edit", policy.CapFSWriteShadow, path, "allow", "{}")
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("staged edit to %s in shadow filesystem", path), nil

	case "search_pattern":
		pattern, _ := tc.Arguments["pattern"].(string)
		subdir, _ := tc.Arguments["subdir"].(string)
		dec, err := r.policy.Evaluate(ctx, r.sessionID, policy.CapFSRead, subdir)
		if err != nil || !dec.Allowed {
			_ = r.audit.Record(ctx, r.sessionID, "agent", "tool.search_pattern", policy.CapFSRead, subdir, "deny", "{}")
			return "", fmt.Errorf("policy denied search in %s", subdir)
		}
		matches, err := r.shadow.SearchPattern(pattern, subdir, 40)
		_ = r.audit.Record(ctx, r.sessionID, "agent", "tool.search_pattern", policy.CapFSRead, pattern, "allow", "{}")
		if err != nil {
			return "", err
		}
		if len(matches) == 0 {
			return "no matches found", nil
		}
		lines := make([]string, 0, len(matches))
		for _, m := range matches {
			lines = append(lines, fmt.Sprintf("%s:%d: %s", m.Path, m.Line, m.Text))
		}
		return strings.Join(lines, "\n"), nil

	case "run_verify":
		check, _ := tc.Arguments["check"].(string)
		if check == "" {
			check = "go_test"
		}
		tmpDir, err := r.shadow.SnapshotToTemp()
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(tmpDir)

		eng := verify.NewEngine(tmpDir)
		var res verify.CheckResult
		switch check {
		case "go_build":
			res = eng.RunCommand(ctx, "go_build", "go", "build", "./...")
		default:
			res = eng.RunCommand(ctx, "go_test", "go", "test", "./...")
		}
		outcome := "pass"
		if !res.Passed {
			outcome = "fail"
		}
		_ = r.audit.Record(ctx, r.sessionID, "agent", "tool.run_verify", policy.CapExecHost, check, outcome, "{}")
		return fmt.Sprintf("passed=%v duration_ms=%d\n%s", res.Passed, res.DurationMs, truncate(res.Output, 1500)), nil

	case "exec_command":
		bin, _ := tc.Arguments["command"].(string)
		if bin == "" {
			return "", fmt.Errorf("exec_command requires command")
		}
		var args []string
		if rawArgs, ok := tc.Arguments["args"].([]any); ok {
			for _, a := range rawArgs {
				if s, ok := a.(string); ok {
					args = append(args, s)
				}
			}
		}
		fullCmd := strings.TrimSpace(bin + " " + strings.Join(args, " "))
		dec, err := r.policy.Evaluate(ctx, r.sessionID, policy.CapExecHost, fullCmd)
		if err != nil || !dec.Allowed {
			_ = r.audit.Record(ctx, r.sessionID, "agent", "tool.exec_command", policy.CapExecHost, fullCmd, "deny", "{}")
			return "", fmt.Errorf("policy denied exec_command: %s", dec.Reason)
		}
		if dec.RequireApproval {
			if !r.approve(policy.CapExecHost, fullCmd, dec.Reason) {
				_ = r.audit.Record(ctx, r.sessionID, "user", "tool.exec_command", policy.CapExecHost, fullCmd, "denied_by_user", "{}")
				return "", fmt.Errorf("command rejected by user")
			}
		}
		runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(runCtx, bin, args...)
		cmd.Dir = r.workspace
		out, err := cmd.CombinedOutput()
		outcome := "allow"
		if err != nil {
			outcome = "error"
		}
		_ = r.audit.Record(ctx, r.sessionID, "user", "tool.exec_command", policy.CapExecHost, fullCmd, outcome, "{}")
		if err != nil {
			return "", fmt.Errorf("%v\n%s", err, truncate(string(out), 1500))
		}
		return truncate(string(out), 1500), nil

	default:
		return "", fmt.Errorf("unknown tool %q", tc.Name)
	}
}

// CommitShadow checks policy + explicit approval before committing staged changes to disk.
func (r *Runner) CommitShadow(ctx context.Context) ([]string, error) {
	diffs, err := r.shadow.Diff()
	if err != nil {
		return nil, err
	}
	if len(diffs) == 0 {
		return nil, nil
	}
	dec, err := r.policy.Evaluate(ctx, r.sessionID, policy.CapFSCommit, "*")
	if err != nil || !dec.Allowed {
		_ = r.audit.Record(ctx, r.sessionID, "agent", "shadow.commit", policy.CapFSCommit, "*", "deny", "{}")
		return nil, fmt.Errorf("policy denied commit: %s", dec.Reason)
	}
	if dec.RequireApproval {
		if !r.approve(policy.CapFSCommit, fmt.Sprintf("%d file(s)", len(diffs)), dec.Reason) {
			_ = r.audit.Record(ctx, r.sessionID, "user", "shadow.commit", policy.CapFSCommit, "*", "denied_by_user", "{}")
			return nil, fmt.Errorf("commit rejected by user")
		}
	}
	committed, err := r.shadow.Commit()
	if err != nil {
		return nil, err
	}
	_ = r.audit.Record(ctx, r.sessionID, "user", "shadow.commit", policy.CapFSCommit, strings.Join(committed, ","), "allow", "{}")
	_, _ = r.sessMgr.Checkpoint(ctx, r.sessionID, "committed shadow edits", session.Snapshot{Summary: strings.Join(committed, ",")})
	return committed, nil
}

func parseFallbackToolCalls(text string) []provider.ToolCall {
	var calls []provider.ToolCall
	idx := 0
	for idx < len(text) {
		rel := strings.IndexByte(text[idx:], '{')
		if rel == -1 {
			break
		}
		start := idx + rel
		dec := json.NewDecoder(strings.NewReader(text[start:]))
		var obj struct {
			Tool      string         `json:"tool"`
			Args      map[string]any `json:"args"`
			Name      string         `json:"name"`
			Function  string         `json:"function"`
			Action    string         `json:"action"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := dec.Decode(&obj); err != nil {
			idx = start + 1
			continue
		}
		name := obj.Tool
		if name == "" {
			name = obj.Name
		}
		if name == "" {
			name = obj.Function
		}
		if name == "" {
			name = obj.Action
		}
		args := obj.Args
		if len(args) == 0 {
			args = obj.Arguments
		}
		if name != "" {
			calls = append(calls, provider.ToolCall{
				ID:        fmt.Sprintf("fallback-%d", len(calls)+1),
				Name:      name,
				Arguments: args,
			})
		}
		consumed := int(dec.InputOffset())
		if consumed <= 0 {
			consumed = 1
		}
		idx = start + consumed
	}
	return calls
}

func intArg(v any, def int) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	default:
		return def
	}
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
