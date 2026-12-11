# Harness — Model-Agnostic AI Operating System Runtime

> **Models are stateless, replaceable reasoning engines. The harness owns sessions, memory, execution, policy, and verification.**

Harness is an independent, persistent, model-agnostic AI runtime written in Go, with software engineering as its first workload.

## Foundational Principles

1. **Models are stateless, replaceable reasoning engines.**
2. **Sessions and memory belong to the runtime** (SQLite + FTS5 persistent state engine).
3. **Tools operate through controlled capabilities** (structured IO, ShadowFS, policy engine, `wazero` WASM sandbox).
4. **Every action is observable, recoverable, and verifiable** (checkpoints, rollback, SHA-256 hash-chained `audit_log`, independent `verify.Engine` over shadow snapshots).
5. **Intelligence is measured by successful outcomes per token, not by the number of agents** (one primary reasoning engine coordinating coroutines over a shared SQLite blackboard).

## Quickstart

```powershell
# Build CLI & Daemon
go build -o harness.exe ./cmd/harness
go build -o harnessd.exe ./cmd/harnessd

# Interactive coding REPL (like claude / gemini CLI) with local Ollama
.\harness.exe --verbose --provider ollama --model qwen2.5-coder:3b chat

# Single-shot task with ShadowFS + approval gate
.\harness.exe --verbose --provider ollama --model qwen2.5-coder:3b run "List the files in this repo and summarize the architecture"

# Run 3-way benchmark (single_agent vs multi_agent vs coroutine_shared_state)
.\harness.exe --provider ollama --model qwen2.5-coder:3b bench
.\harness.exe --provider ollama --model qwen2.5-coder:3b --verified bench
```

## Live Benchmark Results (Local 3B Models via Ollama)

### `cli-coding-suite` (4 Subtasks)

| Model | Mode | Total Tokens | Input Tokens | Latency | Context Duplication |
| --- | --- | ---: | ---: | ---: | ---: |
| `qwen2.5-coder:3b` | `single_agent` | 6,962 | 4,077 | 64.1s | 0.75 |
| `qwen2.5-coder:3b` | `multi_agent` | 4,073 | 1,974 | 50.8s | 1.00 |
| `qwen2.5-coder:3b` | **`coroutine_shared_state`** | **1,493** | **267** | **25.5s** | **0.00** |
| `llama3.2:3b` | `single_agent` | 5,538 | 3,480 | 97.2s | 0.75 |
| `llama3.2:3b` | `multi_agent` | 5,401 | 2,415 | 90.1s | 1.00 |
| `llama3.2:3b` | **`coroutine_shared_state`** | **1,755** | **283** | **36.2s** | **0.00** |

### `verified-go-calc` (Real `go test -v ./...` Verification)

| Model | Mode | Verified | Total Tokens | Latency |
| --- | --- | :---: | ---: | ---: |
| `qwen2.5-coder:3b` | `single_agent` | 3/3 | 423 | 10.30s |
| `qwen2.5-coder:3b` | `multi_agent` | 3/3 | 508 | 5.78s |
| `qwen2.5-coder:3b` | **`coroutine_shared_state`** | **3/3** | **400** | **4.56s** |
| `llama3.2:3b` | `coroutine_shared_state` | 0/3 | 487 | 5.42s |

## Architecture

- `cmd/harnessd`: Kernel daemon exposing JSON-RPC 2.0 over HTTP
- `cmd/harness`: Thin CLI client (`chat`, `run`, `bench`, `session`)
- `internal/agent`: Streaming agent loop with `list_files`, `search_pattern`, `read_range`, `propose_write`, `propose_edit`, and `run_verify`
- `internal/store`: SQLite + FTS5 persistent state engine
- `internal/session`: Persistent session manager, checkpoints, and rollback
- `internal/provider`: Model-independent `Provider` interface (OpenAI-compatible/Ollama, Anthropic, Gemini, Mock) + `ModelRouter`
- `internal/context`: Context compiler (FTS5 retrieval, delta packing, content-hash deduplication)
- `internal/governor`: Token governor (per-task/session budgets)
- `internal/scheduler`: Coroutine scheduler + shared SQLite blackboard
- `internal/io`: Structured IO runtime + ShadowFS overlay (`Diff`, `SnapshotToTemp`, `Commit`, `Rollback`)
- `internal/policy` & `internal/audit`: Capability policy engine, approval gates, injection framing, and hash-chained `audit_log`
- `internal/sandbox`: Capability-isolated `wazero` WASM sandbox (fail-closed)
- `internal/verify`: Independent verification engine (`go test` / `go build`)
- `internal/bench`: 3-way benchmark & verified Go coding suite
