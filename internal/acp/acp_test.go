package acp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/coder/acp-go-sdk"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/acp"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type editor struct {
	sdk.Client
	commands   chan struct{}
	childScope sdk.SessionId
	choices    chan sdk.PermissionOptionId
	prompts    chan sdk.RequestPermissionRequest
	forms      chan sdk.CreateElicitationRequest
	responses  chan sdk.CreateElicitationResponse
}

func (e editor) CreateElicitation(
	ctx context.Context,
	r sdk.CreateElicitationRequest,
) (sdk.CreateElicitationResponse, error) {
	select {
	case e.forms <- r:
	case <-ctx.Done():
		return sdk.CreateElicitationResponse{}, ctx.Err()
	}

	select {
	case response := <-e.responses:
		return response, nil
	case <-ctx.Done():
		return sdk.CreateElicitationResponse{}, ctx.Err()
	}
}

func (e editor) SessionUpdate(_ context.Context, n sdk.SessionNotification) error {
	if e.commands != nil && n.Update.AvailableCommandsUpdate != nil {
		e.commands <- struct{}{}
	}

	return nil
}

func (e editor) RequestPermission(
	ctx context.Context,
	r sdk.RequestPermissionRequest,
) (sdk.RequestPermissionResponse, error) {
	select {
	case choice := <-e.choices:
		if e.prompts != nil {
			e.prompts <- r
		}

		if r.ToolCall.ToolCallId == "child-perm" && r.SessionId != e.childScope {
			return sdk.RequestPermissionResponse{}, fmt.Errorf("unexpected permission scope %s", r.SessionId)
		}

		if choice == "" {
			return sdk.RequestPermissionResponse{Outcome: sdk.NewRequestPermissionOutcomeCancelled()}, nil
		}

		for _, o := range r.Options {
			if o.OptionId == choice {
				return sdk.RequestPermissionResponse{Outcome: sdk.NewRequestPermissionOutcomeSelected(choice)}, nil
			}
		}

		return sdk.RequestPermissionResponse{}, fmt.Errorf("missing choice %q", choice)
	case <-ctx.Done():
		return sdk.RequestPermissionResponse{}, ctx.Err()
	}
}

func TestEditorEventBridge(t *testing.T) {
	for _, caps := range []struct{ forms, children bool }{
		{},
		{
			true,
			false,
		},
		{
			true,
			true,
		},
	} {
		name := fmt.Sprintf("forms=%t/subagents=%t", caps.forms, caps.children)
		t.Run(name, func(t *testing.T) { testEditorBridge(t, caps.forms, caps.children) })
	}
}

func testEditorBridge(t *testing.T, rich, children bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	ws := t.TempDir()
	streams := make(chan chan<- api.EventPayload)
	sends := make(chan api.SendRequest, 10)
	cancelled := make(chan struct{}, 1)
	childCancelled := make(chan struct{}, 2)

	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(api.HeaderCWD) != ws {
			t.Errorf("unexpected workspace")
		}

		switch r.URL.Path {
		case "/v1/sessions":
			_, _ = fmt.Fprint(w, `{"id":"s","config":{"model":"one"},`+
				`"diagnostics":[{"message":"Agent setting unavailable"}]}`)
		case "/v1/sessions/s":
			if r.Method == http.MethodGet {
				_, _ = fmt.Fprint(w, `{"id":"s","config":{"model":"one","mode":"ask"}}`)
				return
			}

			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusNoContent)
				return
			}

			var patch api.UpdateSessionRequest
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				t.Error(err)
			}

			switch cfg := patch.Config; {
			case cfg.Model == "text-only" && !patch.Force:
				http.Error(w, `{"code":"capability_mismatch","message":"image input unsupported"}`, http.StatusConflict)
				return
			case cfg.Model == "text-only" && patch.Force:
			case cfg.Model == "invalid" || cfg.Mode == "auto":
				http.Error(w, `{"message":"unsupported configuration"}`, http.StatusBadRequest)
				return
			case cfg.Model == "two", cfg.Mode == "plan", cfg.Agent == "main":
			case cfg.Thinking != nil && cfg.Thinking.Type == "effort" && cfg.Thinking.Effort == "high":
			default:
				t.Errorf("unexpected patch: %+v", cfg)
			}
			patch.Config.Model = "two"
			_ = json.NewEncoder(w).Encode(api.Session{
				ID:     "s",
				Config: patch.Config,
			})
		case "/v1/workspace":
			_, _ = fmt.Fprint(w, `{"default_agent":"team"}`)
		case "/v1/agents":
			_, _ = fmt.Fprint(w, `[{"name":"main"},{"name":"team"}]`)
		case "/v1/models":
			_, _ = fmt.Fprint(w, `[{"id":"one"},{"id":"two"}]`)
		case "/v1/commands":
			_, _ = fmt.Fprint(w, `[{"name":"review","description":"Review changes"}]`)
		case "/v1/sessions/s/send", "/v1/sessions/child/send":
			var req api.SendRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}

			childReply := (req.Decision != nil && strings.HasPrefix(req.Decision.RequestID, "child:")) ||
				(req.Question != nil && strings.HasPrefix(req.Question.RequestID, "child:")) ||
				(req.PlanReview != nil && strings.HasPrefix(req.PlanReview.RequestID, "child:"))
			if childReply != (r.URL.Path == "/v1/sessions/child/send") {
				t.Errorf("misrouted reply: %+v on %s", req, r.URL.Path)
			}
			sends <- req
		case "/v1/permissions":
			var rule api.PermissionRuleRequest
			if err := json.NewDecoder(r.Body).Decode(&rule); err != nil ||
				rule.Rule != "edit(file)" ||
				rule.Scope != api.ScopeProject ||
				rule.Effect != api.EffectDeny {
				t.Errorf("deny rule: %+v %v", rule, err)
			}
			_, _ = fmt.Fprint(w, `{}`)
		case "/v1/sessions/child/cancel":
			childCancelled <- struct{}{}
		case "/v1/sessions/s/cancel":
			cancelled <- struct{}{}
		case "/v1/sessions/s/timeline":
			_, _ = fmt.Fprint(w, `[]`)
		case "/v1/events/subscribe":
			var sub api.SubscriptionRequest
			if err := json.NewDecoder(r.Body).Decode(&sub); err != nil || sub.Since == "" ||
				len(sub.Topics) != 1 || sub.Topics[0] != api.SessionStreamTopic("child") {
				t.Errorf("unexpected child subscription: %+v, %v", sub, err)
			}
			_, _ = fmt.Fprint(w, `{}`)
		case "/v1/events":
			if r.URL.Query().Get("since") != "" {
				t.Error("new subscription should be live-only")
			}

			events := make(chan api.EventPayload, 32)
			select {
			case streams <- events:
			case <-r.Context().Done():
				return
			}

			w.Header().Set(api.HeaderSubscriberID, "sub")
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()

			for {
				select {
				case p := <-events:
					topic := api.SessionStreamTopic("s")
					switch v := p.(type) {
					case api.SessionCreatedEvent, api.SessionUpdatedEvent:
						topic = api.TopicSessions
					case api.PermissionRequestedEvent:
						if v.SessionID != "" {
							topic = api.SessionStreamTopic(v.SessionID)
						}
					case api.QuestionRequestedEvent:
						if v.SessionID != "" {
							topic = api.SessionStreamTopic(v.SessionID)
						}
					case api.PlanReviewRequestedEvent:
						if v.SessionID != "" {
							topic = api.SessionStreamTopic(v.SessionID)
						}
					case api.ChunkEvent:
						if v.SessionID != "" {
							topic = api.SessionStreamTopic(v.SessionID)
						}
					case api.CompletedEvent:
						if v.SessionID != "" {
							topic = api.SessionStreamTopic(v.SessionID)
						}
					}

					b, err := json.Marshal(api.Event{
						ID:      client.NewCursor(),
						Type:    api.EventType(p.EventType()),
						Topic:   topic,
						Payload: p,
					})
					if err != nil {
						t.Error(err)
						return
					}

					if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
						return
					}
					w.(http.Flusher).Flush()
				case <-r.Context().Done():
					return
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer s.Close()

	u, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}

	hc := &http.Client{
		Transport: transport(func(r *http.Request) (*http.Response, error) {
			r.URL.Host = u.Host
			return s.Client().Transport.RoundTrip(r)
		}),
	}

	c, err := client.New("test.sock", client.WithHTTPClient(hc))
	if err != nil {
		t.Fatal(err)
	}

	in, send := io.Pipe()
	out, recv := io.Pipe()

	defer func() {
		_ = in.Close()
		_ = out.Close()
		_ = recv.Close()
		_ = send.Close()
	}()

	var frames bytes.Buffer

	done := make(chan error, 1)
	go func() {
		done <- acp.Serve(ctx, c, in, io.MultiWriter(&frames, recv))
	}()

	ed := editor{
		choices:   make(chan sdk.PermissionOptionId, 8),
		prompts:   make(chan sdk.RequestPermissionRequest, 8),
		forms:     make(chan sdk.CreateElicitationRequest, 1),
		responses: make(chan sdk.CreateElicitationResponse, 1),
	}

	ed.childScope = "s"
	if children {
		ed.childScope = "child"
	}
	peer := sdk.NewClientSideConnection(ed, send, out)

	var caps sdk.ClientCapabilities
	if rich {
		caps = sdk.ClientCapabilities{
			Elicitation: &sdk.ElicitationCapabilities{
				Form: &sdk.ElicitationFormCapabilities{},
			},
			Plan: &sdk.PlanCapabilities{},

			Session: &sdk.ClientSessionCapabilities{
				Compaction: &sdk.CompactionCapabilities{},
				Notices:    &sdk.NoticeCapabilities{},
			},
		}
	}

	if children {
		caps.Subagents = &sdk.SubagentCapabilities{}
	}

	init, err := peer.Initialize(ctx, sdk.InitializeRequest{
		ProtocolVersion:    2,
		ClientCapabilities: caps,
	})
	if err != nil || init.ProtocolVersion != 1 || init.AgentInfo.Name != "tasksmith" {
		t.Fatalf("init: %+v, %v", init, err)
	}

	created, err := peer.NewSession(ctx, sdk.NewSessionRequest{
		Cwd:        ws,
		McpServers: []sdk.McpServer{},
	})
	if err != nil || len(created.ConfigOptions) != 4 {
		t.Fatalf("new: %+v %v", created, err)
	}

	if created.ConfigOptions[3].Select.CurrentValue != "team" {
		t.Fatalf("default agent = %v", created.ConfigOptions[3])
	}

	opts, err := peer.SetSessionConfigOption(ctx, sdk.SetSessionConfigOptionRequest{
		ValueId: &sdk.SetSessionConfigOptionValueId{
			SessionId: "s",
			ConfigId:  "model",
			Value:     "two",
		},
	})
	if err != nil || opts.ConfigOptions[0].Select.CurrentValue != "two" {
		t.Fatalf("models: %+v %v", opts, err)
	}

	if rich {
		ed.responses <- sdk.CreateElicitationResponse{Accept: &sdk.CreateElicitationAccept{
			Content: map[string]sdk.ElicitationContentValue{"confirm": sdk.NewElicitationContentValueBoolean(true)},
		}}
	}

	_, err = peer.SetSessionConfigOption(ctx, sdk.SetSessionConfigOptionRequest{
		ValueId: &sdk.SetSessionConfigOptionValueId{SessionId: "s", ConfigId: "model", Value: "text-only"},
	})
	if rich {
		if err != nil {
			t.Fatal(err)
		}

		form := <-ed.forms
		if form.Form == nil || !strings.Contains(form.Form.Message, "image input unsupported") {
			t.Fatal(form)
		}
	} else {
		assertRPCCode(t, err, -32602)
	}

	for key, value := range map[sdk.SessionConfigId]sdk.SessionConfigValueId{
		"agent":         "main",
		"mode":          "plan",
		"thought_level": "high",
	} {
		updated, err := peer.SetSessionConfigOption(ctx, sdk.SetSessionConfigOptionRequest{
			ValueId: &sdk.SetSessionConfigOptionValueId{
				SessionId: "s",
				ConfigId:  key,
				Value:     value,
			},
		})
		if err != nil || len(updated.ConfigOptions) != 4 {
			t.Fatalf("set %s: %+v, %v", key, updated, err)
		}
	}

	_, err = peer.SetSessionConfigOption(ctx, sdk.SetSessionConfigOptionRequest{
		ValueId: &sdk.SetSessionConfigOptionValueId{
			SessionId: "s",
			ConfigId:  "model",
			Value:     "invalid",
		},
	})
	assertRPCCode(t, err, -32602)
	_, err = peer.SetSessionMode(ctx, sdk.SetSessionModeRequest{
		SessionId: "s",
		ModeId:    "auto",
	})
	assertRPCCode(t, err, -32602)

	result := make(chan sdk.PromptResponse, 1)
	start := func(text string) chan<- api.EventPayload {
		t.Helper()

		go func() {
			res, e := peer.Prompt(ctx, sdk.PromptRequest{
				SessionId: "s",
				Prompt:    []sdk.ContentBlock{sdk.TextBlock(text)},
			})
			if e != nil {
				t.Errorf("prompt: %v", e)
			}
			result <- res
		}()

		return receive(t, ctx, streams)
	}

	next := func() api.SendRequest {
		t.Helper()

		select {
		case v := <-sends:
			return v
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return api.SendRequest{}
		}
	}

	stop := func(want sdk.StopReason) {
		t.Helper()

		select {
		case v := <-result:
			if v.StopReason != want {
				t.Fatalf("stop = %s", v.StopReason)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}

	events := start("/review HEAD")

	if next().Content != "/review HEAD" {
		t.Fatal("slash command changed")
	}

	for i, choice := range []sdk.PermissionOptionId{
		"allow_once",
		"session:0",
		"project:0",
		"deny:0",
		"reject",
	} {
		requestID := fmt.Sprintf("request-%d", i)
		ed.choices <- choice
		events <- api.PermissionRequestedEvent{
			SessionID: "s",
			Permissions: []api.PermissionRequest{
				{
					ID:            requestID,
					ToolCallID:    "call",
					ToolName:      "edit",
					GrantPatterns: []string{"edit(file)"},
				},
			},
		}

		d := next().Decision
		if d == nil || d.RequestID != requestID || d.ToolCallID != "call" {
			t.Fatalf("decision %+v", d)
		}

		switch choice {
		case "allow_once":
			if d.Kind != api.DecisionAllowOnce {
				t.Fatal(d)
			}
		case "reject", "deny:0", "":
			if d.Kind != api.DecisionReject {
				t.Fatal(d)
			}
		default:
			if d.Kind != api.DecisionAllowSession ||
				d.GrantPattern != "edit(file)" ||
				string(d.Scope) != strings.Split(string(choice), ":")[0] {
				t.Fatal(d)
			}
		}
	}

	for len(ed.prompts) > 0 {
		<-ed.prompts
	}

	ed.choices <- "session:0"
	events <- api.PermissionRequestedEvent{
		SessionID: "s",
		Permissions: []api.PermissionRequest{
			{
				ID:              "request-repeat",
				ToolCallID:      "call",
				ToolName:        "bash",
				Target:          "go test ./...",
				GrantPatterns:   []string{"bash(go test *)", "bash(go *)"},
				RepeatInSession: 2,
				SuggestedScope:  api.ScopeSession,
			},
		},
	}

	repeat := <-ed.prompts

	title, _ := repeat.ToolCall.Title.Value()
	if !strings.Contains(title, "allowed 2") {
		t.Fatalf("repeat title = %q", title)
	}

	var suggested []string

	for _, option := range repeat.Options {
		if strings.Contains(option.Name, "suggested") {
			suggested = append(suggested, option.Name)
		}
	}

	if len(suggested) != 1 || !strings.Contains(suggested[0], "bash(go test *) in this session") {
		t.Fatalf("suggested options = %v", suggested)
	}

	if d := next().Decision; d == nil ||
		d.Kind != api.DecisionAllowSession ||
		d.GrantPattern != "bash(go test *)" ||
		d.Scope != api.ScopeSession {
		t.Fatalf("repeat decision = %+v", d)
	}

	ed.choices <- "allow_once"
	events <- api.PermissionRequestedEvent{
		SessionID: "s",
		Permissions: []api.PermissionRequest{
			{
				ID:         "request-parts",
				ToolCallID: "call",
				ToolName:   "bash",
				Target:     "go test ./... && git push origin main",
				PerPart:    true,
				Parts: []api.PermissionPart{
					{ID: "p1", Command: "go test ./...", Covered: true},
					{
						ID:            "p2",
						Command:       "git push origin main",
						GrantPatterns: []string{"bash(git push *)"},
					},
				},
				GrantPatterns: []string{"bash(git push *)"},
			},
		},
	}

	split := <-ed.prompts

	content, _ := split.ToolCall.Content.Value()
	if len(content) != 1 || content[0].Content == nil || content[0].Content.Content.Text == nil {
		t.Fatalf("per-part request content = %+v, want one text block listing the commands", content)
	}

	listing := content[0].Content.Content.Text.Text
	for _, want := range []string{
		"go test ./... (covered by an existing rule)",
		"git push origin main (needs approval)",
		"Allow once approves every command that needs approval",
	} {
		if !strings.Contains(listing, want) {
			t.Fatalf("per-part listing %q is missing %q", listing, want)
		}
	}

	var ruleOptions []string

	for _, option := range split.Options {
		if option.Kind == sdk.PermissionOptionKindAllowAlways {
			ruleOptions = append(ruleOptions, option.Name)
		}
	}

	if len(ruleOptions) != 2 || !strings.Contains(ruleOptions[0], "bash(git push *)") {
		t.Fatalf("rule options = %v, want session and project options for the uncovered pattern only", ruleOptions)
	}

	if d := next().Decision; d == nil ||
		d.Kind != api.DecisionAllowOnce ||
		d.RequestID != "request-parts" ||
		len(d.Parts) != 0 ||
		d.GrantPattern != "" {
		t.Fatalf("per-part fallback must answer the whole call once, got %+v", d)
	}

	entry := func(m api.Message) {
		events <- api.EntryAddedEvent{
			SessionID: "s",
			Entry:     api.TimelineEntry{Message: &m},
		}
	}

	for _, name := range []string{
		"edit",
		"write",
		"remove",
	} {
		entry(api.Message{
			Role: api.RoleAssistant,
			Content: []api.Block{
				{
					Type: api.BlockToolCall,
					ToolCall: &api.ToolCall{
						ID:   name,
						Name: name,
						Args: map[string]any{
							"path":     "file",
							"old_text": "old",
							"new_text": "new",
							"content":  "written",
						},
					},
				},
			},
		})
		events <- api.StatusChangedEvent{Status: api.StatusExecuting}
		entry(api.Message{
			Role:       api.RoleTool,
			ToolCallID: name,
			IsError:    name == "remove",
		})
	}

	events <- api.ChunkEvent{
		Chunk: api.Chunk{
			Content: []api.Block{
				{
					Type: api.BlockReasoning,
					Text: "thinking",
				},
				{
					Type: api.BlockText,
					Text: "reply",
				},
			},
		},
	}
	events <- api.TodosUpdatedEvent{
		Todos: []api.TodoItem{
			{
				Content: "verify",
				Status:  "completed",
			},
		},
	}
	events <- api.TodosUpdatedEvent{}
	events <- api.SessionUpdatedEvent{
		Session: api.Session{
			ID:        "s",
			Title:     "New title",
			UpdatedAt: time.Now(),
		},
	}
	events <- api.ContextUpdatedEvent{
		Context: api.ContextState{
			UsedTokens: 25,
			MaxTokens:  100,
		},
	}
	events <- api.UsageUpdatedEvent{
		Usage: api.SessionUsage{
			Totals: api.UsageGroup{CostNano: 500_000_000},
		},
	}
	events <- api.CompactionStartedEvent{ID: "compaction"}
	events <- api.EntryAddedEvent{
		Entry: api.TimelineEntry{
			ID:        "record",
			Compacted: &api.CompactedRecord{Summary: "summary"},
		},
	}
	events <- api.QuotaUpdatedEvent{
		Quota: api.ModelQuota{
			Model: "one",
			Buckets: []api.QuotaBucket{
				{RemainingFraction: 0},
			},
		},
	}
	events <- api.EntryAddedEvent{
		Entry: api.TimelineEntry{
			Mode: &api.ModeChange{To: "ask"},
		},
	}
	events <- api.SessionCreatedEvent{
		Session: api.Session{
			ID:       "child",
			ParentID: "s",
			WorkDir:  ws,
			Title:    "Worker",
			Status:   api.StatusExecuting,
		},
	}
	ed.choices <- "allow_once"
	events <- api.PermissionRequestedEvent{
		SessionID: "child",
		Permissions: []api.PermissionRequest{
			{
				ID:         "child:perm",
				ToolCallID: "child-perm",
				ToolName:   "view",
			},
		},
	}

	if r := next(); r.Decision == nil || r.Decision.RequestID != "child:perm" {
		t.Fatal(r)
	}

	if rich {
		shown := sdk.SessionId("s")
		if children {
			shown = "child"
		}
		testForms(t, ctx, ed, events, next, "child", shown)
	} else {
		for _, p := range []api.EventPayload{
			api.QuestionRequestedEvent{SessionID: "child"},
			api.PlanReviewRequestedEvent{SessionID: "child"},
		} {
			events <- p

			select {
			case <-childCancelled:
			case <-ctx.Done():
				t.Fatal("child remained blocked")
			}
		}
	}

	if children {
		events <- api.ChunkEvent{
			SessionID: "child",
			Chunk: api.Chunk{
				Content: []api.Block{
					{
						Type: api.BlockText,
						Text: "child reply",
					},
				},
			},
		}
		events <- api.CompletedEvent{SessionID: "child"}
	}

	if rich {
		testForms(t, ctx, ed, events, next, "s", "s")
	}
	events <- api.CompletedEvent{}
	stop(sdk.StopReasonEndTurn)

	if !rich {
		for _, request := range []api.EventPayload{
			api.QuestionRequestedEvent{},
			api.PlanReviewRequestedEvent{},
		} {
			turnEvents := start("requires input")
			next()
			turnEvents <- request
			stop(sdk.StopReasonCancelled)
			<-cancelled
		}
	}

	start("/compact keep tests")

	if v := next(); v.Compact == nil || v.Compact.Focus != "keep tests" {
		t.Fatal(v)
	}

	if err = peer.Cancel(ctx, sdk.CancelNotification{SessionId: "s"}); err != nil {
		t.Fatal(err)
	}
	stop(sdk.StopReasonCancelled)

	select {
	case <-cancelled:
	case <-ctx.Done():
		t.Fatal("daemon not cancelled")
	}

	start("close during turn")
	next()

	if _, err = peer.CloseSession(ctx, sdk.CloseSessionRequest{SessionId: "s"}); err != nil {
		t.Fatal(err)
	}
	stop(sdk.StopReasonCancelled)
	<-cancelled
	_, err = peer.CloseSession(ctx, sdk.CloseSessionRequest{SessionId: "s"})
	assertRPCCode(t, err, -32002)

	resumed, err := peer.ResumeSession(ctx, sdk.ResumeSessionRequest{
		Cwd:       ws,
		SessionId: "s",
	})
	if err != nil || resumed.Modes == nil || len(resumed.ConfigOptions) != 4 {
		t.Fatalf("resume: %+v, %v", resumed, err)
	}

	if _, err = peer.CloseSession(ctx, sdk.CloseSessionRequest{SessionId: "s"}); err != nil {
		t.Fatal(err)
	}

	if _, err = peer.DeleteSession(ctx, sdk.DeleteSessionRequest{SessionId: "s"}); err != nil {
		t.Fatal(err)
	}
	_, err = peer.Prompt(ctx, sdk.PromptRequest{
		SessionId: "s",
		Prompt:    []sdk.ContentBlock{sdk.TextBlock("deleted")},
	})
	assertRPCCode(t, err, -32002)

	if err = send.Close(); err != nil {
		t.Fatal(err)
	}

	if err = <-done; err != nil {
		t.Fatal(err)
	}

	for _, kind := range []string{
		"compaction_update",
		"compaction_summary_chunk",
		"notice",
		"plan_update",
		"plan_removed",
	} {
		if got := strings.Contains(frames.String(), `"sessionUpdate":"`+kind+`"`); got != rich {
			t.Errorf("%s present=%t with capabilities=%t", kind, got, rich)
		}
	}

	for _, warning := range []string{
		"Agent setting unavailable",
		"Rate limit reached for one",
	} {
		if strings.Contains(frames.String(), warning) != rich {
			t.Errorf("incorrect capability gate for %q", warning)
		}
	}

	if strings.Contains(frames.String(), "retry in the terminal UI") == rich {
		t.Error("incorrect elicitation fallback")
	}

	if strings.Contains(frames.String(), `"sessionUpdate":"plan"`) == rich {
		t.Error("incorrect legacy plan fallback")
	}

	if strings.Contains(frames.String(), `"sessionUpdate":"subagent_update"`) != children ||
		strings.Contains(frames.String(), `"state":"requires_action"`) != children {
		t.Fatal("incorrect child capability gating")
	}

	if !strings.Contains(frames.String(), `"currentModeId":"ask"`) ||
		!strings.Contains(frames.String(), `"sessionUpdate":"config_option_update"`) ||
		!strings.Contains(frames.String(), `"currentValue":"ask"`) {
		t.Fatal("live mode/configuration change was not synchronized")
	}

	if children {
		var idle, content bool

		for line := range strings.SplitSeq(strings.TrimSpace(frames.String()), "\n") {
			var frame struct {
				Params sdk.SessionNotification
				Method string
			}
			if err := json.Unmarshal([]byte(line), &frame); err != nil ||
				frame.Method != sdk.ClientMethodSessionUpdate {
				continue
			}

			n := frame.Params
			if u := n.Update.AgentMessageChunk; n.SessionId == "child" && u != nil &&
				u.Content.Text.Text == "child reply" {
				content = true
			}

			if n.SessionId == "s" && n.Update.SubagentUpdate != nil && strings.Contains(line, `"state":"idle"`) {
				idle = true
			}
		}

		if !idle || !content {
			t.Fatalf("child: idle=%t content=%t", idle, content)
		}
	}

	encodedFilePath, err := json.Marshal(filepath.Join(ws, "file"))
	if err != nil {
		t.Fatal(err)
	}

	for _, text := range []string{
		`"sessionUpdate":"agent_thought_chunk"`,
		`"sessionUpdate":"agent_message_chunk"`,
		`"status":"pending"`,
		`"status":"in_progress"`,
		`"status":"failed"`,
		`"status":"completed"`,
		`"sessionUpdate":"usage_update"`,
		`"sessionUpdate":"session_info_update"`,
		`"amount":0.5`,
		`"used":25`,
		`"name":"edit"`,
		`"oldText":"old"`,
		`"newText":"new"`,
		`"newText":"written"`,
		string(encodedFilePath),
	} {
		if !strings.Contains(frames.String(), text) {
			t.Errorf("missing %s in ACP stream", text)
		}
	}
}

func TestListPagesAndMissingSessions(t *testing.T) {
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	sessions := make([]api.Session, 51)
	for i := range sessions {
		sessions[i].ID = fmt.Sprint(i)
	}
	sessions[0].UpdatedAt = when

	body, err := json.Marshal(sessions)
	if err != nil {
		t.Fatal(err)
	}

	f := newFixture(t, func(mux *http.ServeMux) {
		mux.HandleFunc("GET /v1/sessions", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
	})
	a := f.peer
	ws := f.cwd
	ctx := f.ctx

	first, err := a.ListSessions(ctx, sdk.ListSessionsRequest{})
	if err != nil || len(first.Sessions) != 50 || first.NextCursor == nil ||
		*first.Sessions[0].UpdatedAt != when.Format(time.RFC3339) || first.Sessions[1].UpdatedAt != nil {
		t.Fatalf("first page: %+v, %v", first, err)
	}

	last, err := a.ListSessions(ctx, sdk.ListSessionsRequest{Cursor: first.NextCursor})
	if err != nil || last.NextCursor != nil || len(last.Sessions) != 1 || last.Sessions[0].SessionId != "50" {
		t.Fatalf("last page: %+v, %v", last, err)
	}

	for _, cursor := range []string{
		"",
		"!",
		"NTE",
		"LTE",
	} {
		_, err := a.ListSessions(ctx, sdk.ListSessionsRequest{Cursor: &cursor})
		assertRPCCode(t, err, -32602)
	}

	_, err = a.Initialize(ctx, sdk.InitializeRequest{})
	assertRPCCode(t, err, -32602)
	_, err = a.LoadSession(ctx, sdk.LoadSessionRequest{
		SessionId:  "missing",
		McpServers: []sdk.McpServer{},
		Cwd:        ws,
	})
	assertRPCCode(t, err, -32002)
	_, err = a.ResumeSession(ctx, sdk.ResumeSessionRequest{
		SessionId:  "missing",
		McpServers: []sdk.McpServer{},
		Cwd:        ws,
	})
	assertRPCCode(t, err, -32002)
	_, err = a.DeleteSession(ctx, sdk.DeleteSessionRequest{SessionId: "missing"})
	assertRPCCode(t, err, -32002)

	if err := a.Cancel(ctx, sdk.CancelNotification{SessionId: "missing"}); err != nil {
		t.Fatal(err)
	}
	f.open(sdk.ClientCapabilities{})
	s, done := f.start()
	f.finish(s, done)

	select {
	case path := <-f.cancelled:
		t.Fatalf("unexpected daemon cancel %s", path)
	default:
	}
	_, err = a.SetSessionMode(ctx, sdk.SetSessionModeRequest{
		SessionId: "missing",
		ModeId:    "ask",
	})
	assertRPCCode(t, err, -32002)
	_, err = a.ResumeSession(ctx, sdk.ResumeSessionRequest{
		SessionId:  "missing",
		McpServers: []sdk.McpServer{},
		Cwd:        "relative",
	})
	assertRPCCode(t, err, -32602)
	_, err = a.ResumeSession(ctx, sdk.ResumeSessionRequest{
		SessionId: "missing",
		Cwd:       ws,
		McpServers: []sdk.McpServer{
			{},
		},
	})
	assertRPCCode(t, err, -32602)
}

func assertRPCCode(t *testing.T, err error, want int) {
	t.Helper()

	rpc, ok := errors.AsType[*sdk.RequestError](err)
	if !ok || rpc.Code != want {
		t.Fatalf("got %v, want RPC code %d", err, want)
	}
}

func testForms(
	t *testing.T,
	ctx context.Context,
	ed editor,
	events chan<- api.EventPayload,
	next func() api.SendRequest,
	target string,
	shown sdk.SessionId,
) {
	t.Helper()
	form := func() *sdk.CreateElicitationForm {
		t.Helper()

		select {
		case r := <-ed.forms:
			if r.Form == nil || r.Form.Session.SessionId != shown {
				t.Fatalf("unexpected form: %+v", r)
			}

			return r.Form
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return nil
		}
	}

	options := []api.QuestionOption{
		{
			ID:    "a",
			Label: "A",
		},
		{
			ID:    "b",
			Label: "B",
		},
	}
	for i, response := range []sdk.CreateElicitationResponse{
		{
			Accept: &sdk.CreateElicitationAccept{
				Content: map[string]sdk.ElicitationContentValue{
					"question_1": sdk.NewElicitationContentValueString("a"),
					"question_2": sdk.NewElicitationContentValueStringArray("a", "b"),
					"question_3": sdk.NewElicitationContentValueString("text"),
					"question_4": sdk.NewElicitationContentValueBoolean(false),
				},
			},
		},
		{
			Decline: &sdk.CreateElicitationDecline{},
		},
		{
			Cancel: &sdk.CreateElicitationCancel{},
		},
	} {
		q := api.QuestionRequest{
			ID:         fmt.Sprintf("%s:q%d", target, i),
			ToolCallID: "ask",
			Questions: []api.Question{
				{
					Question: "One?",
					Type:     "single",
					Options:  options,
				},
				{
					Question: "Several?",
					Type:     "multi",
					Options:  options,
				},
				{
					Question: "Why?",
					Type:     "text",
				},
				{
					Question: "Sure?",
					Type:     "confirm",
				},
			},
		}
		events <- api.QuestionRequestedEvent{
			SessionID: target,
			Questions: []api.QuestionRequest{
				q,
				q,
			},
		}

		if len(form().RequestedSchema.Required) != 4 {
			t.Fatal("missing required questions")
		}
		ed.responses <- response

		r := next().Question
		if r == nil || r.RequestID != q.ID || r.Canceled != (i != 0) {
			t.Fatalf("question response: %+v", r)
		}

		if i == 0 && (len(r.Answers) != 4 || r.Answers[0].Selected[0] != "a" ||
			len(r.Answers[1].Selected) != 2 || r.Answers[2].Text != "text" || *r.Answers[3].Confirmed) {
			t.Fatalf("answers: %+v", r.Answers)
		}
	}

	for _, decision := range []string{
		"approve_auto",
		"approve_default",
		"approve_accept_edits",
		"revise",
		"cancel",
	} {
		q := api.PlanReviewRequest{
			ID:         target + ":" + decision,
			ToolCallID: "review",
			Path:       "plan.md",
			Content:    "The plan",
		}
		events <- api.PlanReviewRequestedEvent{
			SessionID:   target,
			PlanReviews: []api.PlanReviewRequest{q},
		}

		if !strings.Contains(form().Message, q.Content) {
			t.Fatal("missing plan excerpt")
		}

		if decision == "cancel" {
			ed.responses <- sdk.CreateElicitationResponse{
				Cancel: &sdk.CreateElicitationCancel{},
			}
		} else {
			ed.responses <- sdk.CreateElicitationResponse{
				Accept: &sdk.CreateElicitationAccept{
					Content: map[string]sdk.ElicitationContentValue{
						"decision": sdk.NewElicitationContentValueString(decision),
						"feedback": sdk.NewElicitationContentValueString("feedback"),
					},
				},
			}
		}
		r := next().PlanReview

		mode, approve := strings.CutPrefix(decision, "approve_")
		if r == nil || r.RequestID != q.ID || r.Approved != approve || r.Canceled != (decision == "cancel") ||
			(approve && string(r.Mode) != mode) || (decision == "revise" && r.Feedback != "feedback") {
			t.Fatalf("plan response: %+v", r)
		}
	}
}

type failUpdates struct {
	io.Writer
	once             sync.Once
	blocked, release chan struct{}
	fail             atomic.Bool
}

func (w *failUpdates) Write(p []byte) (int, error) {
	if w.fail.Load() && strings.Contains(string(p), `"method":"session/update"`) {
		if w.blocked != nil {
			w.once.Do(func() {
				close(w.blocked)
			})
			<-w.release
		}

		return 0, errors.New("failed to notify")
	}

	return w.Writer.Write(p)
}

func TestTurnCleanup(t *testing.T) {
	for _, cause := range []string{
		"EOF",
		"shutdown",
		"request",
		"permission",
		"notify",
		"blocked",
	} {
		t.Run(cause, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()

			running, shutdown := context.WithCancel(ctx)
			defer shutdown()

			sent := make(chan struct{})
			cancelled := make(chan struct{}, 2)
			var connected atomic.Bool

			feed := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/sessions":
					_, _ = fmt.Fprint(w, `{"id":"s","config":{"model":"one"}}`)
				case "/v1/models", "/v1/commands", "/v1/agents":
					_, _ = fmt.Fprint(w, "[]")
				case "/v1/events":
					connected.Store(true)
					w.Header().Set("Content-Type", "text/event-stream")
					w.(http.Flusher).Flush()

					select {
					case data := <-feed:
						_, _ = fmt.Fprint(w, data)
						w.(http.Flusher).Flush()
						<-r.Context().Done()
					case <-r.Context().Done():
					}
				case "/v1/sessions/s/send":
					if !connected.Load() {
						t.Error("send before subscription")
					}
					close(sent)
				case "/v1/sessions/s/cancel":
					cancelled <- struct{}{}
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)

			u, err := url.Parse(server.URL)
			if err != nil {
				t.Fatal(err)
			}

			c, err := client.New(
				"test",
				client.WithHTTPClient(&http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
					if r.URL.Path == "/v1/sessions/s/cancel" {
						if r.Context().Err() != nil {
							t.Error("cleanup context expired")
						}

						if _, ok := r.Context().Deadline(); !ok {
							t.Error("unbounded cleanup")
						}
					}
					r.URL.Host = u.Host

					return server.Client().Transport.RoundTrip(r)
				})}),
			)
			if err != nil {
				t.Fatal(err)
			}

			in, send := io.Pipe()
			out, recv := io.Pipe()

			defer func() {
				_ = in.Close()
				_ = send.Close()
				_ = out.Close()
				_ = recv.Close()
			}()

			wire := &failUpdates{Writer: recv}

			done := make(chan error, 1)
			go func() {
				done <- acp.Serve(running, c, in, wire)
			}()

			ed := editor{choices: make(chan sdk.PermissionOptionId, 1)}

			peer := sdk.NewClientSideConnection(ed, send, out)
			if _, err = peer.NewSession(ctx, sdk.NewSessionRequest{
				Cwd:        t.TempDir(),
				McpServers: []sdk.McpServer{},
			}); err != nil {
				t.Fatal(err)
			}

			prompt, stopPrompt := context.WithCancel(ctx)
			defer stopPrompt()
			result := make(chan error, 1)

			go func() {
				_, err := peer.Prompt(prompt, sdk.PromptRequest{
					SessionId: "s",
					Prompt:    []sdk.ContentBlock{sdk.TextBlock("hello")},
				})
				result <- err
			}()

			select {
			case <-sent:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}

			switch cause {
			case "EOF":
				_ = send.Close()
			case "shutdown":
				shutdown()
			case "request":
				stopPrompt()
			case "permission":
				ed.choices <- ""
				feed <- `data: {"type":"permission_requested","payload":{"session_id":"s",` +
					`"permissions":[{"id":"req","tool_name":"edit","tool_call_id":"call"}]}}` + "\n\n"
			case "notify", "blocked":
				if cause == "blocked" {
					wire.blocked = make(chan struct{})
					wire.release = make(chan struct{})
				}
				wire.fail.Store(true)
				feed <- `data: {"type":"chunk","payload":{"session_id":"s",` +
					`"chunk":{"content":[{"type":"text","text":"hello"}]}}}` + "\n\n"
			}

			if cause == "blocked" {
				select {
				case <-wire.blocked:
					shutdown()
				case <-ctx.Done():
					t.Fatal("no blocked notification")
				}
			}

			select {
			case <-cancelled:
				if cause == "blocked" {
					close(wire.release)
				}
			case <-ctx.Done():
				t.Fatal("daemon did not receive cancel")
			}

			if cause == "notify" {
				select {
				case e := <-result:
					if e == nil {
						t.Fatal("missing notification error")
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}

			_ = send.Close()

			select {
			case err := <-done:
				if !errors.Is(err, running.Err()) {
					t.Fatalf("shutdown: got %v, want %v", err, running.Err())
				}
			case <-ctx.Done():
				t.Fatal("adapter shutdown blocked")
			}
		})
	}
}

type frames struct {
	sync.Mutex
	bytes.Buffer
}

func (f *frames) Write(p []byte) (int, error) {
	f.Lock()
	defer f.Unlock()

	return f.Buffer.Write(p)
}

func (f *frames) updates(t *testing.T) []sdk.SessionNotification {
	t.Helper()
	f.Lock()
	defer f.Unlock()
	var out []sdk.SessionNotification

	for line := range strings.SplitSeq(strings.TrimSpace(f.String()), "\n") {
		if line == "" {
			continue
		}

		var msg struct {
			Method string
			Params json.RawMessage
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatal(err)
		}

		if msg.Method == sdk.ClientMethodSessionUpdate {
			var n sdk.SessionNotification
			if err := json.Unmarshal(msg.Params, &n); err != nil {
				t.Fatal(err)
			}
			out = append(out, n)
		}
	}
	f.Reset()

	return out
}

type stream struct {
	query  url.Values
	events chan api.Event
	done   chan struct{}
}

type daemonSend struct {
	session string
	api.SendRequest
}

type fixture struct {
	t         *testing.T
	ctx       context.Context
	cwd       string
	peer      *sdk.ClientSideConnection
	editor    editor
	wire      frames
	streams   chan stream
	sends     chan daemonSend
	cancelled chan string
}

func receive[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()

	select {
	case v := <-ch:
		return v
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		var zero T

		return zero
	}
}

func newFixture(t *testing.T, setup func(*http.ServeMux)) *fixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	t.Cleanup(cancel)
	f := &fixture{
		t:         t,
		ctx:       ctx,
		cwd:       t.TempDir(),
		streams:   make(chan stream, 8),
		sends:     make(chan daemonSend, 16),
		cancelled: make(chan string, 8),
		editor: editor{
			commands:   make(chan struct{}, 8),
			choices:    make(chan sdk.PermissionOptionId, 4),
			forms:      make(chan sdk.CreateElicitationRequest, 4),
			responses:  make(chan sdk.CreateElicitationResponse, 4),
			childScope: "child",
		},
	}

	mux := http.NewServeMux()
	if setup != nil {
		setup(mux)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/sessions", "/v1/sessions/s":
			_, _ = fmt.Fprint(w, `{"id":"s","status":"idle","config":{"model":"one"}}`)
		case "/v1/models", "/v1/commands", "/v1/agents", "/v1/sessions/s/timeline":
			_, _ = fmt.Fprint(w, "[]")
		case "/v1/events/subscribe":
			_, _ = fmt.Fprint(w, "{}")
		case "/v1/sessions/s/send", "/v1/sessions/child/send":
			var req api.SendRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				return
			}
			f.sends <- daemonSend{strings.Split(r.URL.Path, "/")[3], req}
		case "/v1/events":
			w.Header().Set(api.HeaderSubscriberID, "subscriber")
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()

			s := stream{
				query:  r.URL.Query(),
				events: make(chan api.Event),
				done:   make(chan struct{}),
			}
			defer close(s.done)
			f.streams <- s
			for {
				select {
				case e, ok := <-s.events:
					if !ok {
						return
					}

					b, err := json.Marshal(e)
					if err != nil {
						t.Error(err)
						return
					}
					_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
					w.(http.Flusher).Flush()
				case <-r.Context().Done():
					return
				}
			}
		default:
			if strings.HasSuffix(r.URL.Path, "/cancel") {
				f.cancelled <- r.URL.Path
				return
			}
			http.NotFound(w, r)
		}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	hc := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		r.URL.Host = u.Host
		return server.Client().Transport.RoundTrip(r)
	})}

	c, err := client.New("test", client.WithCWD(f.cwd), client.WithHTTPClient(hc))
	if err != nil {
		t.Fatal(err)
	}
	in, send := io.Pipe()
	out, recv := io.Pipe()

	done := make(chan error, 1)
	go func() { done <- acp.Serve(ctx, c, in, io.MultiWriter(&f.wire, recv)) }()
	f.peer = sdk.NewClientSideConnection(f.editor, send, out)
	t.Cleanup(func() {
		_ = send.Close()
		_ = in.Close()
		_ = recv.Close()
		_ = out.Close()
		cancel()

		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})

	return f
}

func (f *fixture) open(caps sdk.ClientCapabilities) sdk.NewSessionResponse {
	f.t.Helper()

	_, err := f.peer.Initialize(f.ctx, sdk.InitializeRequest{ProtocolVersion: 1, ClientCapabilities: caps})
	if err != nil {
		f.t.Fatal(err)
	}

	res, err := f.peer.NewSession(f.ctx, sdk.NewSessionRequest{
		Cwd:        f.cwd,
		McpServers: []sdk.McpServer{},
	})
	if err != nil {
		f.t.Fatal(err)
	}
	receive(f.t, f.ctx, f.editor.commands)
	f.wire.updates(f.t)

	return res
}

func (f *fixture) load() {
	f.t.Helper()

	_, err := f.peer.LoadSession(
		f.ctx,
		sdk.LoadSessionRequest{
			SessionId:  "s",
			Cwd:        f.cwd,
			McpServers: []sdk.McpServer{},
		},
	)
	if err != nil {
		f.t.Fatal(err)
	}
}

type outcome struct {
	sdk.PromptResponse
	err error
}

func (f *fixture) prompt(blocks ...sdk.ContentBlock) <-chan outcome {
	ch := make(chan outcome, 1)

	go func() {
		r, err := f.peer.Prompt(f.ctx, sdk.PromptRequest{SessionId: "s", Prompt: blocks})
		ch <- outcome{r, err}
	}()

	return ch
}

func (f *fixture) nextStream() stream {
	f.t.Helper()
	return receive(f.t, f.ctx, f.streams)
}

func (f *fixture) nextSend() daemonSend {
	f.t.Helper()
	return receive(f.t, f.ctx, f.sends)
}

func (f *fixture) emit(s stream, topic, id string, p api.EventPayload) {
	f.t.Helper()

	select {
	case s.events <- api.Event{
		Type:    api.EventType(p.EventType()),
		Topic:   topic,
		ID:      id,
		Payload: p,
	}:
	case <-s.done:
		f.t.Fatal("stream closed")
	case <-f.ctx.Done():
		f.t.Fatal(f.ctx.Err())
	}
}

func (f *fixture) event(s stream, p api.EventPayload) {
	f.t.Helper()
	f.emit(s, api.SessionStreamTopic("s"), client.NewCursor(), p)
}

func (f *fixture) finish(s stream, ch <-chan outcome) {
	f.t.Helper()
	f.event(s, api.CompletedEvent{SessionID: "s"})
	f.ended(ch)
}

func (f *fixture) ended(ch <-chan outcome) {
	f.t.Helper()

	r := receive(f.t, f.ctx, ch)
	if r.err != nil || r.StopReason != sdk.StopReasonEndTurn {
		f.t.Fatalf("prompt = %+v", r)
	}
}

func (f *fixture) start() (stream, <-chan outcome) {
	f.t.Helper()
	ch := f.prompt(sdk.TextBlock("input"))

	s := f.nextStream()
	if req := f.nextSend(); req.Content != "input" {
		f.t.Fatal(req)
	}

	return s, ch
}

func (f *fixture) chunks(want ...string) {
	f.t.Helper()
	var got []string

	for _, n := range f.wire.updates(f.t) {
		u := n.Update
		switch {
		case u.AgentMessageChunk != nil && u.AgentMessageChunk.Content.ResourceLink != nil:
			link := u.AgentMessageChunk.Content.ResourceLink
			got = append(got, "link:"+link.Name+" "+link.Uri)
		case u.AgentMessageChunk != nil:
			got = append(got, "text:"+u.AgentMessageChunk.Content.Text.Text)
		case u.AgentThoughtChunk != nil:
			got = append(got, "thought:"+u.AgentThoughtChunk.Content.Text.Text)
		case u.UserMessageChunk != nil:
			got = append(got, "user:"+u.UserMessageChunk.Content.Text.Text)
		}
	}

	if !slices.Equal(got, want) {
		f.t.Fatalf("chunks = %q, want %q", got, want)
	}
}

func chunk(blocks ...api.Block) api.ChunkEvent {
	return api.ChunkEvent{
		Chunk: api.Chunk{ID: "provider", Content: blocks},
	}
}

func message(role api.Role, blocks ...api.Block) api.TimelineEntry {
	return api.TimelineEntry{
		Message: &api.Message{
			ID:      "journal",
			Role:    role,
			Content: blocks,
		},
	}
}

func added(entry api.TimelineEntry) api.EntryAddedEvent { return api.EntryAddedEvent{Entry: entry} }

func serveJSON(mux *http.ServeMux, path string, value any) {
	mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(value) })
}

func TestChunkFinalization(t *testing.T) {
	text := api.Block{Type: api.BlockText, Text: "answer"}
	thought := api.Block{Type: api.BlockReasoning, Text: "thought"}

	entry := message(api.RoleAssistant, text, thought)
	for _, first := range []api.Block{text, thought} {
		t.Run(string(first.Type), func(t *testing.T) {
			f := newFixture(
				t,
				func(mux *http.ServeMux) { serveJSON(mux, "/v1/sessions/s/timeline", []api.TimelineEntry{entry}) },
			)
			f.open(sdk.ClientCapabilities{})
			s, done := f.start()
			f.event(s, chunk(first))
			f.event(s, added(message(api.RoleUser)))
			f.event(s, added(entry))
			f.event(s, added(entry))
			f.event(s, chunk(text, thought))
			f.finish(s, done)

			want := []string{"text:answer", "thought:thought"}
			if first.Type == api.BlockReasoning {
				slices.Reverse(want)
			}
			f.chunks(append(want, "text:answer", "thought:thought", "text:answer", "thought:thought")...)
			f.load()
			f.chunks("text:answer", "thought:thought")
		})
	}
}

func TestAssistantMediaUpdates(t *testing.T) {
	audio := func(text string) api.Block {
		return api.Block{
			Type:  api.BlockAudio,
			Media: &api.Media{ID: "voice", Transcript: text},
		}
	}
	video := api.Block{
		Type:  api.BlockVideo,
		Media: &api.Media{DisplayName: "clip.mp4"},
	}
	image := api.Block{
		Type:  api.BlockImage,
		Media: &api.Media{Thought: true},
	}
	entry := message(api.RoleAssistant, image, video, audio("hello world"))
	f := newFixture(t, func(mux *http.ServeMux) {
		serveJSON(mux, "/v1/sessions/s/timeline", []api.TimelineEntry{entry})
	})
	f.open(sdk.ClientCapabilities{})

	s, done := f.start()
	f.event(s, chunk(image, video, audio("he")))
	f.event(s, chunk(audio("llo")))
	f.event(s, added(entry))
	f.finish(s, done)

	notes := []string{"thought:[image]\n", "text:[video: clip.mp4]\n", "text:[audio]\n"}
	f.chunks(append(notes, "text:he", "text:llo", "text: world")...)
	f.load()
	f.chunks(append(notes, "text:hello world")...)
}

func TestGeneratedImageAnnouncement(t *testing.T) {
	image := api.Block{
		Type: api.BlockImage,
		Media: &api.Media{
			SHA256:      "3f9a",
			MIMEType:    "image/png",
			DisplayName: "logo.png",
			Source:      api.MediaSourceGenerated,
			Path:        "/store/media/3f9a",
		},
	}
	viewed := api.Block{
		Type:  api.BlockImage,
		Media: &api.Media{SHA256: "b7d2", MIMEType: "image/png", DisplayName: "ui.png"},
	}
	entry := message(api.RoleAssistant, image, viewed)
	f := newFixture(t, func(mux *http.ServeMux) {
		serveJSON(mux, "/v1/sessions/s/timeline", []api.TimelineEntry{entry})
	})
	f.open(sdk.ClientCapabilities{})

	s, done := f.start()
	f.event(s, chunk(image, viewed))
	f.event(s, added(entry))
	f.finish(s, done)

	notes := []string{
		"text:Image generated (PNG) · Saved to /store/media/3f9a\n",
		"text:[image: ui.png]\n",
	}
	f.chunks(notes...)
	f.load()
	f.chunks(notes...)
}

func TestGeneratedToolImageIsListedInResult(t *testing.T) {
	call := message(
		api.RoleAssistant,
		api.Block{
			Type:     api.BlockToolCall,
			ToolCall: &api.ToolCall{ID: "call", Name: "notes__shot", Args: map[string]any{}},
		},
	)
	result := api.TimelineEntry{
		Message: &api.Message{
			Role:       api.RoleTool,
			ToolCallID: "call",
			Content: []api.Block{
				{
					Type: api.BlockImage,
					Media: &api.Media{
						SHA256:      "3f9a",
						MIMEType:    "image/png",
						DisplayName: "shot.png",
						Source:      api.MediaSourceTool,
						Path:        "/store/media/3f9a",
					},
				},
				{Type: api.BlockImage, Media: &api.Media{SHA256: "b7d2", DisplayName: "viewed.png"}},
			},
		},
	}
	f := newFixture(t, nil)
	f.open(sdk.ClientCapabilities{})

	s, done := f.start()
	f.event(s, added(call))
	f.event(s, added(result))
	f.finish(s, done)

	var texts []string

	for _, n := range f.wire.updates(t) {
		if u := n.Update.ToolCallUpdate; u != nil {
			content, _ := u.Content.Value()
			for _, c := range content {
				texts = append(texts, c.Content.Content.Text.Text)
			}
		}
	}

	want := []string{"Image generated (PNG) · Saved to /store/media/3f9a"}
	if !slices.Equal(texts, want) {
		t.Fatalf("tool result content = %q, want %q", texts, want)
	}
}

func TestAssistantCitations(t *testing.T) {
	named := api.Annotation{
		Type:  api.AnnotationCitation,
		URL:   "https://example.org/first",
		Title: "First source",
	}
	untitled := api.Annotation{Type: api.AnnotationCitation, URL: "https://example.org/second"}
	entry := message(api.RoleAssistant, api.Block{
		Type:        api.BlockText,
		Text:        "first",
		Annotations: []api.Annotation{named},
	}, api.Block{
		Type:        api.BlockText,
		Text:        " second",
		Annotations: []api.Annotation{named, untitled},
	})
	f := newFixture(t, func(mux *http.ServeMux) {
		serveJSON(mux, "/v1/sessions/s/timeline", []api.TimelineEntry{entry})
	})
	f.open(sdk.ClientCapabilities{})

	s, done := f.start()
	f.event(s, chunk(api.Block{Type: api.BlockText, Text: "first"}))
	f.event(s, chunk(api.Block{Type: api.BlockText, Annotations: []api.Annotation{named, untitled}}))
	f.event(s, chunk(api.Block{Type: api.BlockText, Text: " second"}))
	f.event(s, added(entry))
	f.finish(s, done)

	want := []string{
		"text:first",
		"text: second",
		"link:" + named.Title + " " + named.URL,
		"link:" + untitled.URL + " " + untitled.URL,
	}
	f.chunks(want...)

	f.load()
	f.chunks(want...)
}

func TestAnnotationOnlyReplay(t *testing.T) {
	citation := api.Annotation{Type: api.AnnotationCitation, URL: "https://example.org/first"}
	entry := message(api.RoleAssistant, api.Block{
		Type:        api.BlockText,
		Annotations: []api.Annotation{citation},
	})
	f := newFixture(t, func(mux *http.ServeMux) {
		serveJSON(mux, "/v1/sessions/s/timeline", []api.TimelineEntry{entry})
	})
	f.open(sdk.ClientCapabilities{})

	f.load()
	f.chunks("link:" + citation.URL + " " + citation.URL)
}

func TestPartialChunkRecovery(t *testing.T) {
	anchor := make(chan string, 1)
	f := newFixture(t, func(mux *http.ServeMux) {
		mux.HandleFunc("/v1/sessions/s/timeline", func(w http.ResponseWriter, _ *http.Request) {
			user := message(api.RoleUser)
			user.Message.ID = <-anchor
			entry := message(
				api.RoleAssistant,
				api.Block{Type: api.BlockText, Text: "answer"},
				api.Block{Type: api.BlockReasoning, Text: "thought"},
			)
			entry.ID = "final"
			_ = json.NewEncoder(w).Encode([]api.TimelineEntry{user, entry})
		})
	})
	f.open(sdk.ClientCapabilities{})
	done := f.prompt(sdk.TextBlock("input"))
	s := f.nextStream()
	anchor <- f.nextSend().ID
	f.emit(
		s,
		api.SessionStreamTopic("s"),
		"",
		chunk(api.Block{Type: api.BlockText, Text: "an"}, api.Block{Type: api.BlockReasoning, Text: "th"}),
	)
	close(s.events)
	f.nextStream()
	f.ended(done)
	f.chunks("text:an", "thought:th", "text:swer", "thought:ought")
}

func TestModeChangeReplay(t *testing.T) {
	entry := api.TimelineEntry{
		Mode: &api.ModeChange{From: "ask", To: "plan"},
	}
	f := newFixture(
		t,
		func(mux *http.ServeMux) { serveJSON(mux, "/v1/sessions/s/timeline", []api.TimelineEntry{entry}) },
	)
	f.open(sdk.ClientCapabilities{})
	f.load()

	for _, n := range f.wire.updates(t) {
		if n.Update.CurrentModeUpdate != nil {
			t.Fatal(n)
		}
	}
	s, done := f.start()
	f.event(s, added(entry))
	f.finish(s, done)
	var modes []sdk.SessionModeId

	for _, n := range f.wire.updates(t) {
		if u := n.Update.CurrentModeUpdate; u != nil {
			modes = append(modes, u.CurrentModeId)
		}
	}

	if !slices.Equal(modes, []sdk.SessionModeId{"plan"}) {
		t.Fatal(modes)
	}
}

func TestPromptCommandsAndMentions(t *testing.T) {
	f := newFixture(t, func(mux *http.ServeMux) {
		mux.HandleFunc("POST /v1/sessions", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, `{"id":"s","config":{"model":"one","thinking":{"type":"budget_tokens","budget":128}}}`)
		})
		serveJSON(
			mux,
			"/v1/sessions/s/timeline",
			[]api.TimelineEntry{
				{
					Kind:    api.TimelineKindCommand,
					Command: &api.CommandRecord{Command: "pwd", Output: "project"},
				},
			},
		)
	})
	res := f.open(sdk.ClientCapabilities{})

	data, _ := json.Marshal(res.ConfigOptions)
	if !strings.Contains(string(data), `"currentValue":"budget:128"`) {
		t.Fatal(string(data))
	}
	done := f.prompt(sdk.TextBlock("!pwd"))

	s := f.nextStream()
	if req := f.nextSend(); req.Command != "pwd" || req.Content != "" {
		t.Fatal(req)
	}
	f.finish(s, done)
	done = f.prompt(sdk.TextBlock("@file:test.go#L2 @rule:style @skill:review @mcp:docs:index"))

	s = f.nextStream()
	if req := f.nextSend(); len(req.Attachments) != 4 || req.Attachments[0].StartLine != 2 {
		t.Fatal(req)
	}
	f.finish(s, done)
	f.wire.updates(t)
	f.load()
	f.chunks("user:!pwd", "text:project\n(exit 0)")
}

func TestPromptResourcesAndMedia(t *testing.T) {
	var fail atomic.Bool
	f := newFixture(t, func(mux *http.ServeMux) {
		mux.HandleFunc("/v1/sessions/s/media", func(w http.ResponseWriter, r *http.Request) {
			if fail.Load() {
				http.Error(w, "media unavailable", 500)
				return
			}

			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}

			mime := r.Header.Get("Content-Type")
			switch {
			case mime == "image/png" && string(data) == "img":
				_, _ = fmt.Fprint(w, `{"sha256":"image-hash","mime_type":"image/png"}`)
			case mime == "audio/wav" && string(data) == "audio":
				_, _ = fmt.Fprint(w, `{"sha256":"audio-hash","mime_type":"audio/wav"}`)
			default:
				t.Errorf("upload: %s %q", mime, data)
			}
		})
	})
	f.open(sdk.ClientCapabilities{})
	blocks := []sdk.ContentBlock{
		sdk.TextBlock("Inspect"),
		sdk.ResourceLinkBlock("notes", "test:notes"),
		sdk.ResourceBlock(
			sdk.EmbeddedResourceResource{
				TextResourceContents: &sdk.TextResourceContents{Uri: "test:context", Text: "contents"},
			},
		),
		sdk.ImageBlock("aW1n", "image/png"),
		sdk.AudioBlock("YXVkaW8=", "audio/wav"),
	}
	done := f.prompt(blocks...)
	s := f.nextStream()

	req := f.nextSend()
	if len(req.Attachments) != 2 || req.Attachments[0].Target != "image-hash" ||
		req.Attachments[1].Target != "audio-hash" ||
		req.Content != "Inspect\nnotes: test:notes\ntest:context\ncontents\n[Image #1]\n[Audio #2]" {
		t.Fatal(req)
	}
	f.finish(s, done)
	fail.Store(true)

	if r := receive(t, f.ctx, f.prompt(blocks...)); r.err == nil {
		t.Fatal("missing media error")
	}
}

func TestHunkContent(t *testing.T) {
	patch := "--- a/notes\n+++ b/notes\n@@ -1,2 +1,2 @@\n context\n-original\n+replacement\n" +
		"@@ -8 +8 @@\n-second\n+last\n"
	raw, _ := json.Marshal(api.WriteOutput{Path: "notes", Diff: patch})
	call := message(
		api.RoleAssistant,
		api.Block{
			Type: api.BlockToolCall,
			ToolCall: &api.ToolCall{
				ID:   "call",
				Name: "edit",
				Args: map[string]any{"path": "notes"},
			},
		},
	)
	result := api.TimelineEntry{
		Message: &api.Message{
			Role:              api.RoleTool,
			ToolCallID:        "call",
			StructuredContent: raw,
		},
	}
	f := newFixture(t, nil)
	f.open(sdk.ClientCapabilities{})
	s, done := f.start()
	f.event(s, added(call))
	f.event(s, added(result))
	f.finish(s, done)
	var changes []sdk.ToolCallContent

	for _, n := range f.wire.updates(t) {
		if u := n.Update.ToolCallUpdate; u != nil {
			content, _ := u.Content.Value()
			changes = append(changes, content...)
		}
	}

	if len(changes) != 2 || *changes[0].Diff.OldText != "context\noriginal\n" ||
		changes[0].Diff.NewText != "context\nreplacement\n" ||
		changes[1].Diff.NewText != "last\n" {
		t.Fatal(changes)
	}
}

func formCaps() sdk.ClientCapabilities {
	return sdk.ClientCapabilities{
		Elicitation: &sdk.ElicitationCapabilities{
			Form: &sdk.ElicitationFormCapabilities{},
		},
	}
}

func TestStreamBuffersDuringReview(t *testing.T) {
	f := newFixture(t, nil)
	f.open(formCaps())
	s, done := f.start()
	f.event(s, api.PlanReviewRequestedEvent{
		PlanReviews: []api.PlanReviewRequest{
			{ID: "review", Path: "plan"},
		},
	})
	receive(t, f.ctx, f.editor.forms)

	for _, v := range []string{"one", "two", "three"} {
		f.event(s, chunk(api.Block{Type: api.BlockText, Text: v}))
	}
	f.event(s, api.CompletedEvent{})
	close(s.events)
	receive(t, f.ctx, s.done)

	if updates := f.wire.updates(t); len(updates) != 0 {
		t.Fatalf("updates before review resolved: %+v", updates)
	}

	f.editor.responses <- sdk.CreateElicitationResponse{
		Decline: &sdk.CreateElicitationDecline{},
	}

	if req := f.nextSend(); req.PlanReview == nil || req.PlanReview.RequestID != "review" {
		t.Fatal(req)
	}
	f.ended(done)

	updates := f.wire.updates(t)

	want := []string{"one", "two", "three"}
	if len(updates) != len(want) {
		t.Fatalf("received %d updates after review, want %d", len(updates), len(want))
	}

	for i, n := range updates {
		chunk := n.Update.AgentMessageChunk
		if n.SessionId != "s" || chunk == nil || chunk.Content.Text.Text != want[i] {
			t.Fatalf("update %d = %+v, want message %q on s", i, n, want[i])
		}
	}
}

func TestChildTerminalReason(t *testing.T) {
	for _, tc := range []struct {
		name   string
		event  api.EventPayload
		reason string
	}{
		{
			"failed",
			api.ErrorEvent{Error: "provider failed"},
			"error",
		},
		{
			"interrupted",
			added(api.TimelineEntry{Kind: api.TimelineKindInterrupted}),
			"cancelled",
		},
		{
			"finished",
			api.CompletedEvent{},
			"end_turn",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, nil)
			f.open(sdk.ClientCapabilities{
				Subagents: &sdk.SubagentCapabilities{},
			})
			s, done := f.start()
			child := api.Session{
				ID:       "child",
				ParentID: "s",
				Status:   api.StatusExecuting,
			}
			f.event(s, api.SessionCreatedEvent{Session: child})
			topic := api.SessionStreamTopic("child")
			f.emit(s, topic, client.NewCursor(), tc.event)
			f.emit(s, topic, client.NewCursor(), api.CompletedEvent{})
			child.Status = api.StatusIdle
			f.event(s, api.SessionUpdatedEvent{Session: child})
			f.finish(s, done)
			var reasons []string

			for _, n := range f.wire.updates(t) {
				if u := n.Update.SubagentUpdate; u != nil {
					var data struct{ State struct{ StopReason string } }

					b, _ := json.Marshal(u)
					if err := json.Unmarshal(b, &data); err != nil {
						t.Fatal(err)
					}

					if data.State.StopReason != "" {
						reasons = append(reasons, data.State.StopReason)
					}
				}
			}

			if !slices.Equal(reasons, []string{tc.reason, tc.reason}) {
				t.Fatal(reasons)
			}
		})
	}
}

func TestRecoverMixedInteractions(t *testing.T) {
	for stop := 0; stop <= 3; stop++ {
		t.Run(fmt.Sprintf("stop=%d", stop), func(t *testing.T) {
			var calls atomic.Int32
			got := make(chan string, 4)
			f := newFixture(t, func(mux *http.ServeMux) {
				serveJSON(
					mux,
					"GET /v1/sessions/s",
					api.Session{
						ID:     "s",
						Status: api.StatusIdle,
						PendingPermissions: []api.PermissionRequest{
							{
								ID:         "permission",
								ToolName:   "edit",
								ToolCallID: "edit",
							},
						},
						PendingQuestions: []api.QuestionRequest{
							{ID: "question", ToolCallID: "ask"},
						},
						PendingPlanReviews: []api.PlanReviewRequest{
							{
								ID:         "plan",
								Path:       "plan",
								ToolCallID: "review",
							},
						},
					},
				)
				mux.HandleFunc("/v1/sessions/s/send", func(w http.ResponseWriter, r *http.Request) {
					var req api.SendRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
						return
					}

					switch {
					case req.Decision != nil:
						got <- req.Decision.RequestID
					case req.Question != nil:
						got <- req.Question.RequestID
					case req.PlanReview != nil:
						got <- req.PlanReview.RequestID
					default:
						got <- req.Content
						return
					}

					if int(calls.Add(1)) == stop {
						http.Error(w, `{"message":"decision refused"}`, 400)
					}
				})
			})
			f.open(formCaps())
			done := f.prompt(sdk.TextBlock("input"))

			s := f.nextStream()
			if v := receive(t, f.ctx, got); v != "input" {
				t.Fatal(v)
			}
			close(s.events)
			s = f.nextStream()
			f.editor.choices <- "allow_once"

			n := stop
			if n == 0 {
				n = 3
			}

			for i, want := range []string{"permission", "question", "plan"}[:n] {
				if i > 0 {
					form := receive(t, f.ctx, f.editor.forms)
					if form.Form == nil || form.Form.Session.SessionId != "s" {
						t.Fatal(form)
					}
					f.editor.responses <- sdk.CreateElicitationResponse{
						Decline: &sdk.CreateElicitationDecline{},
					}
				}

				if actual := receive(t, f.ctx, got); actual != want {
					t.Fatalf("got %q, want %q", actual, want)
				}
			}

			if stop == 0 {
				f.finish(s, done)
			} else if r := receive(t, f.ctx, done); r.err == nil {
				t.Fatal("missing rejected interaction error")
			}

			if int(calls.Load()) != n {
				t.Fatal(calls.Load())
			}
		})
	}
}

func TestRecoverActiveDelegatedChild(t *testing.T) {
	var snapshots, subscriptions atomic.Int32
	f := newFixture(t, func(mux *http.ServeMux) {
		mux.HandleFunc("GET /v1/sessions/s", func(w http.ResponseWriter, _ *http.Request) {
			if snapshots.Add(1) == 1 {
				_, _ = fmt.Fprint(w, `{"id":"s"}`)
				return
			}
			_, _ = fmt.Fprint(
				w,
				`{"id":"s","status":"idle","subagents":[
 {"id":"child","parent_id":"s","status":"running","command_delegated":true}]}`,
			)
		})
		mux.HandleFunc("/v1/events/subscribe", func(w http.ResponseWriter, r *http.Request) {
			var req api.SubscriptionRequest
			if err := json.NewDecoder(r.Body).
				Decode(&req); err != nil ||
				!slices.Equal(req.Topics, []string{api.SessionStreamTopic("child")}) {
				t.Error(req, err)
			}
			subscriptions.Add(1)
			_, _ = fmt.Fprint(w, "{}")
		})
		mux.HandleFunc("GET /v1/sessions/child", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(
				w,
				`{"id":"child","pending_permissions":[
 {"id":"child-perm","tool_call_id":"child-perm","tool_name":"edit"}]}`,
			)
		})
	})
	f.open(sdk.ClientCapabilities{
		Subagents: &sdk.SubagentCapabilities{},
	})
	s, done := f.start()
	close(s.events)
	s = f.nextStream()
	f.editor.choices <- "allow_once"

	if req := f.nextSend(); req.session != "child" || req.Decision == nil || req.Decision.RequestID != "child-perm" {
		t.Fatal(req)
	}
	f.emit(
		s,
		api.SessionStreamTopic("child"),
		client.NewCursor(),
		chunk(api.Block{Type: api.BlockText, Text: "child reply"}),
	)
	f.finish(s, done)
	var observed []string

	for _, n := range f.wire.updates(t) {
		switch {
		case n.Update.SubagentUpdate != nil:
			if len(observed) == 0 {
				observed = append(observed, string(n.SessionId)+":announcement")
			}
		case n.Update.AgentMessageChunk != nil:
			observed = append(observed, string(n.SessionId)+":"+n.Update.AgentMessageChunk.Content.Text.Text)
		}
	}

	if subscriptions.Load() != 1 || !slices.Equal(observed, []string{"s:announcement", "child:child reply"}) {
		t.Fatal(subscriptions.Load(), observed)
	}
}

func TestChildSubscriptionRecovery(t *testing.T) {
	for _, code := range []int{404, 409} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			cursor := client.NewCursor()
			topic := api.SessionStreamTopic("child")
			var calls atomic.Int32
			f := newFixture(t, func(mux *http.ServeMux) {
				mux.HandleFunc("/v1/events/subscribe", func(w http.ResponseWriter, r *http.Request) {
					var req api.SubscriptionRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
					}

					if calls.Add(1) == 1 {
						if req.Since != cursor {
							t.Error(req.Since)
						}

						if code == 404 {
							http.Error(w, `{"message":"subscriber not found"}`, code)
							return
						}
						http.Error(w, `{"code":"need_sync"}`, code)

						return
					}

					if req.Since != "" || code != 409 {
						t.Error(req)
					}
					_, _ = fmt.Fprint(w, "{}")
				})
				mux.HandleFunc("/v1/sessions/child", func(w http.ResponseWriter, _ *http.Request) {
					_, _ = fmt.Fprint(w, `{"id":"child","pending_questions":[{"id":"q","tool_call_id":"ask"}]}`)
				})
			})
			f.open(formCaps())
			s, done := f.start()
			f.emit(
				s,
				api.TopicSessions,
				cursor,
				api.SessionCreatedEvent{
					Session: api.Session{ID: "child", ParentID: "s"},
				},
			)

			if code == 404 {
				s = f.nextStream()
				if !slices.Contains(s.query["topic"], topic) {
					t.Fatal(s.query)
				}
			}

			form := receive(t, f.ctx, f.editor.forms)
			if form.Form == nil {
				t.Fatal(form)
			}
			f.editor.responses <- sdk.CreateElicitationResponse{
				Decline: &sdk.CreateElicitationDecline{},
			}

			if req := f.nextSend(); req.session != "child" || req.Question == nil || req.Question.RequestID != "q" {
				t.Fatal(req)
			}
			f.finish(s, done)

			want := int32(1)
			if code == 409 {
				want = 2
			}

			if calls.Load() != want || len(f.sends) != 0 {
				t.Fatal(calls.Load(), len(f.sends))
			}
		})
	}
}

func TestStreamReconnect(t *testing.T) {
	for _, stale := range []bool{false, true} {
		t.Run(fmt.Sprint("stale=", stale), func(t *testing.T) {
			cursor := client.NewCursor()
			var connections atomic.Int32
			sent := make(chan struct{})
			anchor := make(chan string, 1)
			f := newFixture(t, func(mux *http.ServeMux) {
				mux.HandleFunc("/v1/events", func(w http.ResponseWriter, r *http.Request) {
					n := connections.Add(1)

					since := r.URL.Query().Get("since")
					if (n == 2 && since != cursor) || (n != 2 && since != "") {
						t.Errorf("connection %d cursor = %q", n, since)
					}

					if n == 2 && stale {
						http.Error(w, `{"code":"need_sync"}`, http.StatusConflict)
						return
					}
					w.Header().Set("Content-Type", "text/event-stream")
					w.Header().Set(api.HeaderSubscriberID, "sub")
					w.(http.Flusher).Flush()

					switch n {
					case 1:
						select {
						case <-sent:
						case <-r.Context().Done():
							return
						}
						_, _ = fmt.Fprintf(
							w,
							"data: {\"id\":%q,\"type\":\"chunk\",\"payload\":{\"chunk\":{\"content\":[]}}}\n\n",
							cursor,
						)
					case 2:
						_, _ = fmt.Fprint(w, "data: {\"type\":\"completed\",\"payload\":{}}\n\n")
					case 3:
						<-r.Context().Done()
					default:
						t.Error(n)
					}
				})
				mux.HandleFunc("/v1/sessions/s/timeline", func(w http.ResponseWriter, _ *http.Request) {
					_, _ = fmt.Fprintf(
						w,
						`[
 {"id":"past","message":{"role":"assistant","content":[{"type":"text","text":"old"}]}},
 {"id":"anchor","message":{"role":"user","id":%q}},
 {"id":"missing","message":{"role":"assistant","content":[{"type":"text","text":"final"}]}}]`,
						<-anchor,
					)
				})
			})
			f.open(sdk.ClientCapabilities{})
			done := f.prompt(sdk.TextBlock("input"))

			req := f.nextSend()
			if connections.Load() != 1 || req.Content != "input" || req.ID == "" {
				t.Fatal(req)
			}
			anchor <- req.ID
			close(sent)
			f.ended(done)

			if stale {
				f.chunks("text:final")
			} else {
				f.chunks()
			}

			want := int32(2)
			if stale {
				want = 3
			}

			if connections.Load() != want || len(f.sends) != 0 {
				t.Fatal(connections.Load(), len(f.sends))
			}
		})
	}
}
