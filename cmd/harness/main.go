package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/ranji/harness/internal/agent"
	"github.com/ranji/harness/internal/bench"
	"github.com/ranji/harness/internal/provider"
	"github.com/ranji/harness/internal/session"
	"github.com/ranji/harness/internal/store"
	"github.com/ranji/harness/internal/verify"
)

func main() {
	dbPath := flag.String("db", "harness.db", "SQLite database path")
	workspace := flag.String("workspace", ".", "Workspace root directory")
	provName := flag.String("provider", "mock", "Provider: mock | openai | ollama | anthropic | gemini")
	baseURL := flag.String("base-url", "", "OpenAI-compatible base URL (default for ollama: http://localhost:11434/v1)")
	model := flag.String("model", "mock-1", "Model ID (e.g. qwen2.5-coder:3b)")
	apiKey := flag.String("api-key", "", "API key (or set OPENAI_API_KEY / ANTHROPIC_API_KEY / GEMINI_API_KEY)")
	sessionID := flag.String("session", "", "Existing session ID to resume")
	verbose := flag.Bool("verbose", false, "Print verbose progress, token counts, and tool calls")
	verified := flag.Bool("verified", false, "For bench: run real Go coding tasks verified with go test")
	flag.Parse()

	args := flag.Args()
	if len(args) == 0 {
		printUsage()
		os.Exit(1)
	}

	ctx := context.Background()
	prov, resolvedModel, err := buildProvider(*provName, *baseURL, *model, *apiKey)
	if err != nil {
		fmt.Fprintf(os.Stderr, "provider error: %v\n", err)
		os.Exit(1)
	}

	switch args[0] {
	case "run":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "Usage: harness [flags] run \"<prompt>\"")
			os.Exit(1)
		}
		prompt := strings.Join(args[1:], " ")
		st, err := store.Open(*dbPath)
		if err != nil {
			fatalf("open store: %v", err)
		}
		defer st.Close()

		runner, err := agent.NewRunner(ctx, agent.Config{
			Store:     st,
			Provider:  prov,
			Model:     resolvedModel,
			Workspace: *workspace,
			SessionID: *sessionID,
			Verbose:   *verbose,
		})
		if err != nil {
			fatalf("init runner: %v", err)
		}
		fmt.Printf("[session %s | %s/%s]\n", runner.SessionID(), prov.Name(), resolvedModel)
		if _, err := runner.RunTurn(ctx, prompt, 8); err != nil {
			fatalf("run failed: %v", err)
		}
		printDiffAndCommit(ctx, runner)

	case "chat":
		st, err := store.Open(*dbPath)
		if err != nil {
			fatalf("open store: %v", err)
		}
		defer st.Close()

		runner, err := agent.NewRunner(ctx, agent.Config{
			Store:     st,
			Provider:  prov,
			Model:     resolvedModel,
			Workspace: *workspace,
			SessionID: *sessionID,
			Verbose:   *verbose,
		})
		if err != nil {
			fatalf("init runner: %v", err)
		}
		fmt.Printf("Harness AI OS (%s / %s) | session=%s\n", prov.Name(), resolvedModel, runner.SessionID())
		fmt.Println("Commands: /diff, /verify, /commit, /rollback, /audit, /exit")

		scanner := bufio.NewScanner(os.Stdin)
		for {
			fmt.Print("\nharness> ")
			if !scanner.Scan() {
				break
			}
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			switch line {
			case "/exit", "/quit":
				return
			case "/diff":
				diffs, err := runner.Shadow().Diff()
				if err != nil {
					fmt.Printf("diff error: %v\n", err)
					continue
				}
				if len(diffs) == 0 {
					fmt.Println("(no staged shadow changes)")
					continue
				}
				for _, d := range diffs {
					fmt.Printf("  %s: %d -> %d bytes\n", d.Path, d.OrigBytes, d.NewBytes)
				}
			case "/verify":
				tmpDir, err := runner.Shadow().SnapshotToTemp()
				if err != nil {
					fmt.Printf("snapshot error: %v\n", err)
					continue
				}
				res := verify.NewEngine(tmpDir).RunCommand(ctx, "go_test", "go", "test", "./...")
				_ = os.RemoveAll(tmpDir)
				fmt.Printf("verify passed=%v (%dms)\n%s\n", res.Passed, res.DurationMs, res.Output)
			case "/commit":
				committed, err := runner.CommitShadow(ctx)
				if err != nil {
					fmt.Printf("commit: %v\n", err)
				} else if len(committed) == 0 {
					fmt.Println("(nothing to commit)")
				} else {
					fmt.Printf("committed: %s\n", strings.Join(committed, ", "))
				}
			case "/rollback":
				if err := runner.Shadow().Rollback(); err != nil {
					fmt.Printf("rollback error: %v\n", err)
				} else {
					fmt.Println("rolled back last commit")
				}
			case "/audit":
				entries, err := st.ListAudit(ctx, runner.SessionID())
				if err != nil {
					fmt.Printf("audit error: %v\n", err)
					continue
				}
				for _, e := range entries {
					fmt.Printf("#%d [%s] %s %s %s -> %s\n", e.Seq, e.Actor, e.Action, e.Capability, e.Resource, e.Outcome)
				}
			default:
				if _, err := runner.RunTurn(ctx, line, 8); err != nil {
					fmt.Printf("error: %v\n", err)
					continue
				}
			}
		}

	case "session":
		st, err := store.Open(*dbPath)
		if err != nil {
			fatalf("open store: %v", err)
		}
		defer st.Close()
		mgr := session.NewManager(st)
		if len(args) >= 2 && args[1] == "new" {
			ws := *workspace
			if len(args) >= 3 {
				ws = args[2]
			}
			s, err := mgr.Create(ctx, ws)
			if err != nil {
				fatalf("create session: %v", err)
			}
			fmt.Printf("created session %s (checkpoint=%s)\n", s.ID, s.ActiveCheckpointID)
			return
		}
		list, err := st.ListSessions(ctx)
		if err != nil {
			fatalf("list sessions: %v", err)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(list)

	case "bench":
		if *verified {
			fmt.Printf("Running 3-way VERIFIED Go coding benchmark with provider=%s model=%s...\n", prov.Name(), resolvedModel)
			metrics, err := bench.RunVerifiedAll(ctx, prov, resolvedModel)
			if err != nil {
				fatalf("verified benchmark failed: %v", err)
			}
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(metrics)
			return
		}
		fmt.Printf("Running 3-way benchmark with provider=%s model=%s...\n", prov.Name(), resolvedModel)
		metrics, err := bench.RunAll(ctx, prov, resolvedModel, bench.BenchmarkTask{
			Name:     "cli-coding-suite",
			Subtasks: []string{"inspect repo", "edit parser", "write tests", "verify build"},
		})
		if err != nil {
			fatalf("benchmark failed: %v", err)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(metrics)

	default:
		printUsage()
		os.Exit(1)
	}
}

func buildProvider(name, baseURL, model, apiKey string) (provider.Provider, string, error) {
	switch strings.ToLower(name) {
	case "mock":
		return provider.NewMockProvider("mock", nil), model, nil
	case "ollama":
		if baseURL == "" {
			baseURL = "http://localhost:11434/v1"
		}
		if model == "mock-1" || model == "" {
			model = "qwen2.5-coder:3b"
		}
		return provider.NewOpenAICompatProvider("ollama", baseURL, apiKey, true), model, nil
	case "openai":
		if baseURL == "" {
			baseURL = "https://api.openai.com/v1"
		}
		if apiKey == "" {
			apiKey = os.Getenv("OPENAI_API_KEY")
		}
		return provider.NewOpenAICompatProvider("openai", baseURL, apiKey, strings.Contains(baseURL, "localhost") || strings.Contains(baseURL, "127.0.0.1")), model, nil
	case "anthropic":
		if apiKey == "" {
			apiKey = os.Getenv("ANTHROPIC_API_KEY")
		}
		return provider.NewAnthropicProvider(apiKey), model, nil
	case "gemini":
		if apiKey == "" {
			apiKey = os.Getenv("GEMINI_API_KEY")
		}
		return provider.NewGeminiProvider(apiKey), model, nil
	default:
		return nil, "", fmt.Errorf("unknown provider %q", name)
	}
}

func printDiffAndCommit(ctx context.Context, runner *agent.Runner) {
	diffs, err := runner.Shadow().Diff()
	if err != nil || len(diffs) == 0 {
		return
	}
	fmt.Println("\n[Staged ShadowFS Changes]")
	for _, d := range diffs {
		fmt.Printf("  %s: %d -> %d bytes\n", d.Path, d.OrigBytes, d.NewBytes)
	}
	committed, err := runner.CommitShadow(ctx)
	if err != nil {
		fmt.Printf("Shadow commit skipped: %v\n", err)
		return
	}
	fmt.Printf("Committed %d file(s): %s\n", len(committed), strings.Join(committed, ", "))
}

func printUsage() {
	fmt.Println(`Usage: harness [flags] <command>

Commands:
  chat                  Interactive REPL (with /diff, /commit, /rollback, /audit, /exit)
  run "<prompt>"        Single-shot coding task with ShadowFS & approval gate
  bench                 Run 3-way benchmark (single_agent vs multi_agent vs coroutine_shared_state)
  session [new]         Create or list persistent SQLite sessions

Flags:
  --provider            mock | ollama | openai | anthropic | gemini (default: mock)
  --base-url            Custom OpenAI-compatible URL (ollama default: http://localhost:11434/v1)
  --model               Model ID (ollama default: qwen2.5-coder:3b)
  --workspace           Workspace directory (default: .)
  --db                  SQLite DB path (default: harness.db)
  --verbose             Print verbose progress, token counts, and tool calls
  --verified            For bench: run real Go coding tasks verified with go test`)
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
