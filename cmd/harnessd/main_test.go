package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ranji/harness/internal/provider"
	"github.com/ranji/harness/internal/store"
	"github.com/ranji/harness/pkg/rpc"
)

func TestDaemonRPCSessionTaskAudit(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	h := newRPCHandler(st, provider.NewMockProvider("mock", nil), "mock-1")

	call := func(method string, params map[string]any) rpc.Response {
		body, _ := json.Marshal(rpc.Request{JSONRPC: rpc.Version, ID: 1, Method: method, Params: params})
		req := httptest.NewRequest(http.MethodPost, "/rpc", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var resp rpc.Response
		if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
			t.Fatalf("decode rpc %s: %v", method, err)
		}
		if resp.Error != nil {
			t.Fatalf("rpc %s error: %+v", method, resp.Error)
		}
		return resp
	}

	sResp := call("session.create", map[string]any{"workspace": t.TempDir()})
	sMap := sResp.Result.(map[string]any)
	sid := sMap["ID"].(string)

	call("session.resume", map[string]any{"session_id": sid})
	call("task.run", map[string]any{"session_id": sid, "prompt": "hello daemon"})
	call("shadow.diff", map[string]any{"session_id": sid})
	call("audit.list", map[string]any{"session_id": sid})
}
