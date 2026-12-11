<div align="center">

# Harness OS

**An open-source AI Operating System runtime — models are stateless, replaceable CPUs; the harness owns state, memory, budgets, sandboxing, and verification.**

[![CI](https://github.com/ranjith035/harness-os/actions/workflows/ci.yml/badge.svg)](https://github.com/ranjith035/harness-os/actions/workflows/ci.yml)
[![Go 1.24+](https://img.shields.io/badge/Go-1.24%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![SQLite FTS5](https://img.shields.io/badge/SQLite-FTS5-003B57?logo=sqlite&logoColor=white)](https://www.sqlite.org/fts5.html)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

</div>

---

## Why Harness OS?

Most AI coding tools are **model-centric wrappers** that:
- Re-send bloated prompt histories on every turn or duplicate context across multiple sub-agents.
- Give LLMs unrestricted shell access (`bash` / `powershell`) to mutate files directly on disk.
- Lock you into one vendor's runtime and claim "task complete" without independent verification.

**Harness OS flips the model:**

1. **Models are stateless, replaceable reasoning engines** — swap Ollama, OpenAI, Anthropic, Gemini, or any OpenAI-compatible API with one flag.
2. **Sessions & memory belong to the runtime** — persistent **SQLite + FTS5** state engine (`sessions`, `checkpoints`, `tasks`, `blackboard_entries`, `memory_fts`, `execution_events`, `audit_log`).
3. **One reasoning engine, multiple coroutines** — coordinate concurrent work over a shared SQLite blackboard instead of spawning N isolated agents with duplicated prompts.
4. **Zero-trust file & command execution** — edits stage in **ShadowFS**, verify via `go test` on an isolated temp snapshot, require `[y/N]` policy approval before disk commit, and log to a **SHA-256 hash-chained audit log**.
5. **Zero-CGO pure Go** — builds cleanly on Linux, macOS, and Windows (`modernc.org/sqlite` + `wazero` WASM sandbox).

---

## Architecture

```mermaid
flowchart TB
    Clients["CLI (harness) · JSON-RPC Daemon (harnessd) · Future IDE / API Clients"] --> Kernel

    subgraph Kernel["Harness OS Kernel"]
        SM["Session & Checkpoints"]
        CC["Context Compiler (FTS5 + Delta Dedup)"]
        TG["Token Governor (Budgets)"]
        CS["Coroutine Scheduler + Blackboard"]
        MR["Model Router"]
        IO["ShadowFS (Stage · Diff · SnapshotToTemp · Rollback)"]
        PE["Policy Engine + Injection Framing"]
        AE["Hash-Chained Audit Log"]
        VE["Verification Engine (go test / go build)"]
    end

    MR --> Providers["Ollama · OpenAI · Anthropic · Gemini · OpenRouter · Mock"]
    SM & CC & CS & AE --> DB["SQLite + FTS5 State Engine"]
    IO & VE --> Sandbox["Temp Snapshot · wazero WASM (fail-closed)"]
```

---

## Empirical Benchmarks (Live Local 3B Models)

Every benchmark runs **identical models, prompts, and tools** across three architectures:
1. `single_agent` — conventional linear conversation loop
2. `multi_agent` — isolated sub-agents + coordinator synthesis
3. `coroutine_shared_state` — single reasoning engine + context compiler + shared SQLite blackboard

### 1. Multi-Step Coding Suite (`cli-coding-suite`, 4 Subtasks)

| Model (4GB VRAM / Ollama) | Mode | Total Tokens | Input Tokens | Latency | Context Duplication |
| --- | --- | ---: | ---: | ---: | ---: |
| `qwen2.5-coder:3b` | `single_agent` | 6,962 | 4,077 | 64.1s | 0.75 |
| `qwen2.5-coder:3b` | `multi_agent` | 4,073 | 1,974 | 50.8s | 1.00 |
| `qwen2.5-coder:3b` | **`coroutine_shared_state`** | **1,493** *(−78.6%)* | **267** *(−93.5%)* | **25.5s** *(2.5× faster)* | **0.00** |
| `llama3.2:3b` | `single_agent` | 5,538 | 3,480 | 97.2s | 0.75 |
| `llama3.2:3b` | `multi_agent` | 5,401 | 2,415 | 90.1s | 1.00 |
| `llama3.2:3b` | **`coroutine_shared_state`** | **1,755** *(−68.3%)* | **283** *(−91.9%)* | **36.2s** *(2.7× faster)* | **0.00** |

### 2. Independently Verified Go Coding (`--verified bench`, real `go test -v ./...`)

| Model | Mode | Verified (`go test`) | Total Tokens | Latency | Tokens / Verified Task |
| --- | --- | :---: | ---: | ---: | ---: |
| `qwen2.5-coder:3b` | `single_agent` | 3/3 | 423 | 10.30s | 141.0 |
| `qwen2.5-coder:3b` | `multi_agent` | 3/3 | 508 | 5.78s | 169.3 |
| `qwen2.5-coder:3b` | **`coroutine_shared_state`** | **3/3** | **400** | **4.56s** | **133.3** |
| `llama3.2:3b` | `coroutine_shared_state` | 0/3 *(caught by verifier)* | 487 | 5.42s | — |

> **Why this matters**: Without `verify.Engine`, `llama3.2:3b` appears to "complete" every subtask. Independent `go test` verification catches `0/3` broken builds immediately, and swapping to `qwen2.5-coder:3b` jumps verification from **0% to 100%** with zero code changes.

---

## Quickstart

### Build
```bash
git clone https://github.com/ranjith035/harness-os.git
cd harness-os
go build -o harness ./cmd/harness
go build -o harnessd ./cmd/harnessd
```
*(On Windows, use `harness.exe` / `harnessd.exe`.)*

### Run with Local Ollama (`qwen2.5-coder:3b`)
```bash
# Interactive coding REPL (with /diff, /verify, /commit, /rollback, /audit)
./harness --verbose --provider ollama --model qwen2.5-coder:3b chat

# Single-shot task with ShadowFS + approval gate
./harness --verbose --provider ollama --model qwen2.5-coder:3b run "List the files in this repo and summarize the architecture"

# Reproduce the 3-way benchmarks yourself
./harness --provider ollama --model qwen2.5-coder:3b bench
./harness --provider ollama --model qwen2.5-coder:3b --verified bench
```

### Run with Cloud Models (OpenAI, Anthropic, Gemini, OpenRouter)
```bash
# OpenAI
export OPENAI_API_KEY="sk-..."
./harness --verbose --provider openai --model gpt-4o-mini chat

# Anthropic
export ANTHROPIC_API_KEY="sk-ant-..."
./harness --verbose --provider anthropic --model claude-sonnet-4-20250514 chat

# Google Gemini
export GEMINI_API_KEY="AIza..."
./harness --verbose --provider gemini --model gemini-2.5-flash chat

# Any OpenAI-compatible API (OpenRouter, DeepSeek, Groq, vLLM)
./harness --verbose --provider openai --base-url https://openrouter.ai/api/v1 --model qwen/qwen-2.5-coder-32b-instruct chat
```

---

## Security & Safety Guarantees

- **ShadowFS Isolation**: `propose_write` and `propose_edit` stage changes in memory; disk files are never modified until `fs.commit` is explicitly approved.
- **Pre-Commit Verification**: `run_verify` (and `/verify` in `chat`) materializes a temporary overlay (`ShadowFS.SnapshotToTemp`) and runs `go test ./...` / `go build ./...` before touching your working tree.
- **Capability Policy & Approval Gates**: `fs.commit` and `exec.host` (`exec_command`) require explicit `[y/N]` approval; `net.fetch` is denied by default.
- **Prompt Injection Framing**: Tool outputs are wrapped in `<untrusted_data>` boundary frames before entering compiled model context.
- **Tamper-Evident Audit Log**: Every action, policy decision, approval, and commit is recorded in SQLite with SHA-256 hash chaining (`prev_hash` → `entry_hash`).
- **Fail-Closed WASM Sandbox**: `internal/sandbox` (`wazero`) enforces memory/timeout limits with zero host FS or network access and fails closed on invalid configuration.

---

## Project Layout

| Package | Responsibility |
| --- | --- |
| `cmd/harness` | Interactive CLI (`chat`, `run`, `bench`, `session`) |
| `cmd/harnessd` | Kernel daemon exposing JSON-RPC 2.0 over HTTP (`session.*`, `task.run`, `shadow.diff`, `audit.list`, `bench.run`) |
| `internal/store` | SQLite + FTS5 persistent state engine (`schema.sql`) |
| `internal/session` | Persistent sessions, checkpoints, and rollback |
| `internal/provider` | Model-independent `Provider` interface (SSE streaming + tools) & `ModelRouter` |
| `internal/context` | FTS5 retrieval + blackboard delta compiler (content-hash deduplication) |
| `internal/governor` | Per-session and per-task token budgets & accounting |
| `internal/scheduler` | Coroutine scheduler over shared SQLite blackboard |
| `internal/io` | Structured IO (`read_range`, `search_pattern`, `ShadowFS`, `SnapshotToTemp`, `Rollback`) |
| `internal/policy` & `internal/audit` | Capability policy engine, approval gates, and hash-chained `audit_log` |
| `internal/sandbox` | `wazero` WASM capability sandbox (fail-closed) |
| `internal/verify` | Independent command/test verification engine |
| `internal/bench` | 3-way token, latency, and `go test`-verified benchmark suite |

---

## Testing

```bash
go vet ./...
go test -count=1 -v ./...
```

---

## License

[MIT](LICENSE)
