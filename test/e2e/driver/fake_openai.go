package driver

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

type FakeOpenAI struct {
	mu        sync.Mutex
	turns     []turn
	requests  []string
	toolCalls int
}

type TurnBuilder struct{ server *FakeOpenAI }
type turn struct {
	chunks    []string
	tool      string
	callID    string
	args      any
	status    int
	code, msg string
}

type object = map[string]any

func WithFakeOpenAI() Option {
	return func(t testing.TB, e *TestEnv) {
		f := &FakeOpenAI{}
		s := httptest.NewServer(http.HandlerFunc(f.serve))
		t.Cleanup(s.Close)
		e.ai = f
		e.ws.WithManifest(`---
apiVersion: warp/v1alpha1
kind: Workspace
metadata:
  name: e2e
spec:
  projects: ["."]
  defaultProvider: test
  defaultModels:
    completion: test/test
  modelAliases:
    default: test/test
---
`)
		e.ws.WithProvider("test", fmt.Sprintf(`apiVersion: warp/v1alpha1
kind: ModelProvider
metadata:
  name: test
spec:
  type: openai
  endpoint: %s/v1
  defaultModels:
    completion: test
  auth:
    type: bearer
    token: test
  config:
    apiMode: chat_completions
  models:
    - id: test
      name: test
      capabilities:
        completion: true
`, s.URL))
	}
}

func (f *FakeOpenAI) NextTurn() TurnBuilder { return TurnBuilder{server: f} }
func (b TurnBuilder) enqueue(v turn) {
	f := b.server
	f.mu.Lock()
	defer f.mu.Unlock()
	f.turns = append(f.turns, v)
}

func (b TurnBuilder) Reply(text string)              { b.StreamText(text) }
func (b TurnBuilder) StreamText(chunks ...string)    { b.enqueue(turn{chunks: slices.Clone(chunks)}) }
func (b TurnBuilder) CallTool(name string, args any) { b.enqueue(turn{tool: name, args: args}) }
func (b TurnBuilder) FailHTTP(status int, code, msg string) {
	b.enqueue(turn{
		status: status,
		code:   code,
		msg:    msg,
	})
}

func (f *FakeOpenAI) Requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.requests)
}

func (f *FakeOpenAI) pop(body []byte) turn {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.requests = append(f.requests, string(body))
	if len(f.turns) == 0 {
		return turn{status: 500, msg: "no scripted turn"}
	}
	v := f.turns[0]
	f.turns = f.turns[1:]

	if v.tool != "" {
		f.toolCalls++
		v.callID = fmt.Sprintf("call_%d", f.toolCalls)
	}

	return v
}

func (f *FakeOpenAI) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
		http.NotFound(w, r)
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	var req struct {
		Stream bool
		Model  string
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	v := f.pop(body)
	w.Header().Set("Content-Type", "application/json")

	enc := json.NewEncoder(w)
	if v.status != 0 {
		w.WriteHeader(v.status)
		_ = enc.Encode(object{"error": object{"code": v.code, "message": v.msg}})

		return
	}
	msg := object{"role": "assistant"}
	reason := "stop"

	if v.tool != "" {
		args, err := json.Marshal(v.args)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}

		call := object{
			"id":       v.callID,
			"type":     "function",
			"function": object{"name": v.tool, "arguments": string(args)},
		}
		if req.Stream {
			call["index"] = 0
		}
		msg["tool_calls"] = []object{call}
		reason = "tool_calls"
	}
	response := func(kind string, choice object) object {
		return object{"id": "chatcmpl-test", "model": req.Model, "object": kind, "choices": []object{choice}}
	}

	if !req.Stream {
		if v.tool == "" {
			msg["content"] = strings.Join(v.chunks, "")
		}
		_ = enc.Encode(response("chat.completion", object{"index": 0, "message": msg, "finish_reason": reason}))

		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(delta object, finish any) {
		data, _ := json.Marshal(
			response("chat.completion.chunk", object{"index": 0, "delta": delta, "finish_reason": finish}),
		)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
		w.(http.Flusher).Flush()
	}
	send(msg, nil)

	for _, s := range v.chunks {
		send(object{"content": s}, nil)
	}
	send(object{}, reason)
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
}
