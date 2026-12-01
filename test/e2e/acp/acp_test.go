package acp_test

import (
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/masterkeysrd/tasksmith/test/e2e/driver"
)

func call[T any](t *testing.T, p *driver.ACPProc, method string, req any) T {
	t.Helper()

	raw, err := p.Call(t, method, req)
	if err != nil {
		t.Fatal(err)
	}

	var result T
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}

	return result
}

func TestACPCommandRoundTrip(t *testing.T) {
	d := driver.New(t, testEnv)
	if err := d.SetupFakeProvider(t); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		d.Env().OpenAI().NextTurn().ThinkAndReply("thinking", "reply")
	}

	p, err := d.ACP().Start(t)
	if err != nil {
		t.Fatal(err)
	}
	init := call[sdk.InitializeResponse](
		t,
		p,
		"initialize",
		sdk.InitializeRequest{ProtocolVersion: sdk.ProtocolVersionNumber},
	)

	caps := init.AgentCapabilities
	if !caps.LoadSession ||
		!caps.PromptCapabilities.Image ||
		!caps.PromptCapabilities.EmbeddedContext {
		t.Fatalf("capabilities: %+v", caps)
	}
	ws := d.Env().Workspace().Dir()

	created := call[sdk.NewSessionResponse](
		t,
		p,
		"session/new",
		sdk.NewSessionRequest{Cwd: ws, McpServers: []sdk.McpServer{}},
	)
	if created.Modes == nil || len(created.Modes.AvailableModes) != 5 {
		t.Fatalf("modes: %+v", created.Modes)
	}

	id := created.SessionId
	if _, err := p.Call(
		t,
		"session/set_mode",
		sdk.SetSessionModeRequest{SessionId: id, ModeId: "invalid"},
	); err == nil ||
		!strings.Contains(err.Error(), "-32602") {
		t.Fatalf("invalid mode: %v", err)
	}
	call[sdk.SetSessionModeResponse](t, p, "session/set_mode", sdk.SetSessionModeRequest{SessionId: id, ModeId: "ask"})

	for _, text := range []string{"hello", "hello again"} {
		r := call[sdk.PromptResponse](
			t,
			p,
			"session/prompt",
			sdk.PromptRequest{SessionId: id, Prompt: []sdk.ContentBlock{sdk.TextBlock(text)}},
		)
		if r.StopReason != sdk.StopReasonEndTurn {
			t.Fatalf("stop: %s", r.StopReason)
		}

		if _, err := p.WaitNotification(
			t,
			"session/update",
			func(raw json.RawMessage) bool { return strings.Contains(string(raw), "agent_message_chunk") },
		); err != nil {
			t.Fatal(err)
		}
	}

	loaded := call[sdk.LoadSessionResponse](t, p, "session/load", sdk.LoadSessionRequest{
		SessionId:  id,
		Cwd:        ws,
		McpServers: []sdk.McpServer{},
	})
	if loaded.Modes == nil || loaded.Modes.CurrentModeId != "ask" {
		t.Fatalf("load: %+v", loaded)
	}

	if err := p.CloseAndWait(t); err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	newResponse := false

	for line := range strings.SplitSeq(strings.TrimSpace(p.Transcript()), "\n") {
		var f struct {
			Result  struct{ SessionID sdk.SessionId }
			JSONRPC string
			Params  struct {
				Update struct {
					Content           struct{ Text string }
					SessionUpdate     string
					AvailableCommands []sdk.AvailableCommand
				}
			}
		}
		if err := json.Unmarshal([]byte(line), &f); err != nil || f.JSONRPC != "2.0" {
			t.Fatalf("invalid ACP stdout: %q", line)
		}

		if f.Result.SessionID == id {
			newResponse = true
		}

		if f.Params.Update.SessionUpdate == "available_commands_update" && !newResponse {
			t.Fatal("command notification preceded session/new response")
		}

		u := f.Params.Update
		if (u.SessionUpdate == "agent_message_chunk" && u.Content.Text != "reply") ||
			(u.SessionUpdate == "agent_thought_chunk" && u.Content.Text != "thinking") {
			t.Fatalf("unexpected content: %+v", u)
		}

		seen[f.Params.Update.SessionUpdate]++
		for _, c := range f.Params.Update.AvailableCommands {
			seen["/"+c.Name]++
		}
	}

	if seen["/compact"] != 2 ||
		seen["user_message_chunk"] != 2 ||
		seen["agent_message_chunk"] != 4 ||
		seen["agent_thought_chunk"] != 4 ||
		seen["current_mode_update"] != 1 {
		t.Fatalf("updates: %v", seen)
	}
}
