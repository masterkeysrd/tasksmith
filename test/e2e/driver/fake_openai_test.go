package driver

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestScriptedChatCompletions(t *testing.T) {
	f := &FakeOpenAI{}
	f.NextTurn().Reply("hello")
	f.NextTurn().CallTool("read", map[string]string{"file": "note"})
	f.NextTurn().CallTool("read", map[string]string{"file": "next"})
	f.NextTurn().StreamText("first", "second")
	f.NextTurn().FailHTTP(429, "quota", "try later")

	tests := []struct {
		name   string
		body   string
		status int
		parts  []string
	}{
		{
			name:   "reply",
			body:   `{}`,
			status: 200,
			parts:  []string{`"content":"hello"`, `"finish_reason":"stop"`},
		},
		{
			name:   "tool",
			body:   `{"stream":true}`,
			status: 200,
			parts:  []string{`"id":"call_1"`, `"name":"read"`, `\"file\":\"note\"`, `"finish_reason":"tool_calls"`},
		},
		{
			name:   "second tool call has next ID",
			body:   `{}`,
			status: 200,
			parts:  []string{`"id":"call_2"`, `\"file\":\"next\"`},
		},
		{
			name:   "chunks",
			body:   `{"stream":true}`,
			status: 200,
			parts:  []string{`"content":"first"`, `"content":"second"`, `data: [DONE]`},
		},
		{
			name:   "error",
			body:   `{}`,
			status: 429,
			parts:  []string{`"code":"quota"`, `"message":"try later"`},
		},
		{
			name:   "exhausted",
			body:   `{}`,
			status: 500,
			parts:  []string{"no scripted turn"},
		},
	}
	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(tc.body))
			f.serve(w, r)

			if w.Code != tc.status {
				t.Fatalf("status = %d; want %d", w.Code, tc.status)
			}

			for _, part := range tc.parts {
				if !strings.Contains(w.Body.String(), part) {
					t.Fatalf("missing %q in %s", part, w.Body.String())
				}
			}

			if got := f.Requests(); len(got) != i+1 || got[i] != tc.body {
				t.Errorf("unexpected requests: %q", got)
			}
		})
	}
}
