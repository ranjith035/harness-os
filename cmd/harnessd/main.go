package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/ranji/harness/internal/agent"
	"github.com/ranji/harness/internal/audit"
	"github.com/ranji/harness/internal/bench"
	"github.com/ranji/harness/internal/provider"
	"github.com/ranji/harness/internal/session"
	"github.com/ranji/harness/internal/store"
	"github.com/ranji/harness/pkg/rpc"
)

func newRPCHandler(st *store.Store, prov provider.Provider, model string) http.Handler {
	sessMgr := session.NewManager(st)
	aud := audit.NewLogger(st)
	var mu sync.Mutex
	runners := make(map[string]*agent.Runner)

	getOrCreateRunner := func(ctx context.Context, sessionID, ws string) (*agent.Runner, error) {
		mu.Lock()
		defer mu.Unlock()
		if r, ok := runners[sessionID]; ok {
			return r, nil
		}
		r, err := agent.NewRunner(ctx, agent.Config{
			Store:     st,
			Provider:  prov,
			Model:     model,
			Workspace: ws,
			SessionID: sessionID,
			Approve:   func(cap, res, reason string) bool { return false }, // require explicit RPC approval
		})
		if err != nil {
			return nil, err
		}
		runners[r.SessionID()] = r
		return r, nil
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/rpc", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req rpc.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeRPC(w, rpc.Response{JSONRPC: rpc.Version, Error: &rpc.RPCError{Code: -32700, Message: err.Error()}})
			return
		}
		ctx := r.Context()
		params, _ := req.Params.(map[string]any)

		switch req.Method {
		case "session.create":
			ws, _ := params["workspace"].(string)
			if ws == "" {
				ws = "."
			}
			s, err := sessMgr.Create(ctx, ws)
			if err != nil {
				writeRPC(w, rpc.Response{JSONRPC: rpc.Version, ID: req.ID, Error: &rpc.RPCError{Code: -32000, Message: err.Error()}})
				return
			}
			_ = aud.Record(ctx, s.ID, "harnessd", "session.create", "session.manage", s.ID, "allow", "{}")
			writeRPC(w, rpc.Response{JSONRPC: rpc.Version, ID: req.ID, Result: s})

		case "session.resume":
			sid, _ := params["session_id"].(string)
			s, cp, err := sessMgr.Resume(ctx, sid)
			if err != nil {
				writeRPC(w, rpc.Response{JSONRPC: rpc.Version, ID: req.ID, Error: &rpc.RPCError{Code: -32000, Message: err.Error()}})
				return
			}
			writeRPC(w, rpc.Response{JSONRPC: rpc.Version, ID: req.ID, Result: map[string]any{"session": s, "checkpoint": cp}})

		case "session.list":
			list, err := st.ListSessions(ctx)
			if err != nil {
				writeRPC(w, rpc.Response{JSONRPC: rpc.Version, ID: req.ID, Error: &rpc.RPCError{Code: -32000, Message: err.Error()}})
				return
			}
			writeRPC(w, rpc.Response{JSONRPC: rpc.Version, ID: req.ID, Result: list})

		case "task.run":
			sid, _ := params["session_id"].(string)
			prompt, _ := params["prompt"].(string)
			ws, _ := params["workspace"].(string)
			runner, err := getOrCreateRunner(ctx, sid, ws)
			if err != nil {
				writeRPC(w, rpc.Response{JSONRPC: rpc.Version, ID: req.ID, Error: &rpc.RPCError{Code: -32000, Message: err.Error()}})
				return
			}
			out, err := runner.RunTurn(ctx, prompt, 8)
			if err != nil {
				writeRPC(w, rpc.Response{JSONRPC: rpc.Version, ID: req.ID, Error: &rpc.RPCError{Code: -32000, Message: err.Error()}})
				return
			}
			diffs, _ := runner.Shadow().Diff()
			writeRPC(w, rpc.Response{JSONRPC: rpc.Version, ID: req.ID, Result: map[string]any{
				"session_id": runner.SessionID(),
				"output":     out,
				"diffs":      diffs,
			}})

		case "shadow.diff":
			sid, _ := params["session_id"].(string)
			runner, err := getOrCreateRunner(ctx, sid, ".")
			if err != nil {
				writeRPC(w, rpc.Response{JSONRPC: rpc.Version, ID: req.ID, Error: &rpc.RPCError{Code: -32000, Message: err.Error()}})
				return
			}
			diffs, err := runner.Shadow().Diff()
			if err != nil {
				writeRPC(w, rpc.Response{JSONRPC: rpc.Version, ID: req.ID, Error: &rpc.RPCError{Code: -32000, Message: err.Error()}})
				return
			}
			writeRPC(w, rpc.Response{JSONRPC: rpc.Version, ID: req.ID, Result: diffs})

		case "audit.list":
			sid, _ := params["session_id"].(string)
			entries, err := st.ListAudit(ctx, sid)
			if err != nil {
				writeRPC(w, rpc.Response{JSONRPC: rpc.Version, ID: req.ID, Error: &rpc.RPCError{Code: -32000, Message: err.Error()}})
				return
			}
			writeRPC(w, rpc.Response{JSONRPC: rpc.Version, ID: req.ID, Result: entries})

		case "bench.run":
			res, err := bench.RunAll(ctx, prov, model, bench.BenchmarkTask{
				Name:     "rpc-benchmark",
				Subtasks: []string{"analyze", "implement", "test", "verify"},
			})
			if err != nil {
				writeRPC(w, rpc.Response{JSONRPC: rpc.Version, ID: req.ID, Error: &rpc.RPCError{Code: -32000, Message: err.Error()}})
				return
			}
			writeRPC(w, rpc.Response{JSONRPC: rpc.Version, ID: req.ID, Result: res})

		default:
			writeRPC(w, rpc.Response{JSONRPC: rpc.Version, ID: req.ID, Error: &rpc.RPCError{Code: -32601, Message: "method not found"}})
		}
	})
	return mux
}

func main() {
	addr := flag.String("addr", "127.0.0.1:7777", "listen address")
	dbPath := flag.String("db", "harness.db", "SQLite database path")
	flag.Parse()

	st, err := store.Open(*dbPath)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer st.Close()

	mockProv := provider.NewMockProvider("mock", nil)
	srv := &http.Server{Addr: *addr, Handler: newRPCHandler(st, mockProv, "mock-1")}
	go func() {
		log.Printf("harnessd listening on %s (db=%s)", *addr, *dbPath)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

func writeRPC(w http.ResponseWriter, resp rpc.Response) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}
