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

	"github.com/masterkeysrd/tasksmith/api"
)

type FakeOpenAI struct {
	URL       string
	mu        sync.Mutex
	turns     []turn
	requests  []string
	toolCalls int
}

type TurnBuilder struct{ server *FakeOpenAI }
type turn struct {
	thought   string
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
		f.URL = s.URL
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
    type: none
  config:
    apiMode: responses
  models:
    - id: test
      name: test
      capabilities:
        completion: true
`, f.URL))
	}
}

func (d *Driver) SetupFakeProvider(t testing.TB) error {
	t.Helper()

	if d.env.ai == nil {
		WithFakeOpenAI()(t, d.env)
	}

	c, err := d.daemon.Client(t)
	if err != nil {
		return err
	}

	if _, err := c.Health(t.Context()); err != nil {
		if _, err := d.daemon.Serve(t); err != nil {
			return err
		}
	}

	return c.TrustWorkspace(t.Context(), api.TrustScopeFolder)
}

func (f *FakeOpenAI) NextTurn() TurnBuilder { return TurnBuilder{server: f} }
func (b TurnBuilder) enqueue(v turn) {
	f := b.server
	f.mu.Lock()
	defer f.mu.Unlock()
	f.turns = append(f.turns, v)
}

func (b TurnBuilder) ThinkAndReply(thought, text string) {
	b.enqueue(turn{thought: thought, chunks: []string{text}})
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
	if strings.Contains(string(body), "You will generate a short title based on the first message") {
		return turn{chunks: []string{"Test session"}}
	}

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
	if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(object{"object": "list", "data": []object{{"id": "test", "object": "model"}}})

		return
	}

	completion := r.URL.Path == "/v1/chat/completions" || r.URL.Path == "/v1/responses"
	if r.Method != http.MethodPost || !completion {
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

	if r.URL.Path == "/v1/responses" {
		v.respond(w, req.Model, req.Stream)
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

func (v turn) respond(w http.ResponseWriter, model string, stream bool) {
	response := object{"id": "resp_test", "object": "response", "model": model, "status": "completed"}

	var output []object
	if v.thought != "" {
		output = append(
			output,
			object{
				"type":    "reasoning",
				"id":      "rs_test",
				"summary": []object{{"type": "summary_text", "text": v.thought}},
			},
		)
	}

	item := object{
		"type":    "message",
		"id":      "msg_test",
		"role":    "assistant",
		"content": []object{{"type": "output_text", "text": strings.Join(v.chunks, "")}},
	}
	if v.tool != "" {
		args, err := json.Marshal(v.args)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		item = object{
			"type":      "function_call",
			"id":        "fc_test",
			"call_id":   v.callID,
			"name":      v.tool,
			"arguments": string(args),
		}
	}

	response["output"] = append(output, item)
	if !stream {
		_ = json.NewEncoder(w).Encode(response)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(kind string, data object) {
		data["type"] = kind
		b, _ := json.Marshal(data)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
		w.(http.Flusher).Flush()
	}
	send("response.created", object{"response": object{"id": "resp_test", "status": "in_progress"}})

	if v.thought != "" {
		send("response.reasoning_text.delta", object{"item_id": "rs_test", "delta": v.thought})
	}
	send("response.output_item.added", object{"item": item, "output_index": len(output)})

	if v.tool != "" {
		send(
			"response.function_call_arguments.delta",
			object{"item_id": item["id"], "output_index": len(output), "delta": item["arguments"]},
		)
	}

	for _, text := range v.chunks {
		send("response.output_text.delta", object{"item_id": item["id"], "delta": text})
	}
	send("response.output_item.done", object{"item": item, "output_index": len(output)})
	send("response.completed", object{"response": response})
}
