package permreview_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
	"unicode/utf8"

	"github.com/masterkeysrd/loom/decision"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/loom/profile"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/daemon/metrics"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permreview"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

const (
	maxCardEvidenceBytes = 16384
	maxUserIntentBytes   = 2000
)

type recordedCall struct {
	questions []decision.Question
	state     json.RawMessage
}

// fakeDecisionProvider is a scripted decision.Provider capturing every
// outbound request so tests can assert the exact wire payload.
type fakeDecisionProvider struct {
	mu       sync.Mutex
	calls    []recordedCall
	resp     *decision.Response
	err      error
	errAfter int  // fail on call index errAfter (0 = never)
	waitCtx  bool // block until the caller's context ends, then return its error
}

func (p *fakeDecisionProvider) Name() string { return "fakedec" }

func (p *fakeDecisionProvider) Evaluate(ctx context.Context, req *decision.Request) (*decision.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	raw := []byte(req.Input.Text())

	p.mu.Lock()
	p.calls = append(p.calls, recordedCall{questions: req.Questions, state: raw})
	wait := p.waitCtx
	p.mu.Unlock()

	if wait {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.errAfter > 0 && len(p.calls) == p.errAfter {
		return nil, p.err
	}

	if p.err != nil && p.errAfter == 0 {
		return nil, p.err
	}

	if p.resp != nil {
		return p.resp, nil
	}

	return cannedResponse(0.97, false), nil
}

func (p *fakeDecisionProvider) lastCall(t *testing.T, calls int) recordedCall {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()

	if len(p.calls) != calls {
		t.Fatalf("model calls = %d, want %d", len(p.calls), calls)
	}

	return p.calls[calls-1]
}

func (p *fakeDecisionProvider) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()

	return len(p.calls)
}

func cannedResponse(probApprove float64, refused bool) *decision.Response {
	return cannedClassification("exec", probApprove, "safe", probApprove, "yes", probApprove, refused)
}

func cannedClassification(
	action string,
	probAction float64,
	safety string,
	probSafety float64,
	requested string,
	probRequested float64,
	refused bool,
) *decision.Response {
	otherAction := "read"
	if action == otherAction {
		otherAction = "exec"
	}

	otherSafety := "unsafe"
	if safety == otherSafety {
		otherSafety = "safe"
	}

	otherReq := "no"
	if requested == otherReq {
		otherReq = "yes"
	}

	return &decision.Response{
		Model: "fakedec-model",
		Answers: map[string]decision.Answer{
			"action": decision.ChoiceAnswer{
				AnswerMeta: decision.AnswerMeta{
					Name:       "action",
					Refused:    refused,
					Confidence: 2*probAction - 1,
				},
				Choice: action,
				ChoiceProbabilities: []decision.OptionProbability{
					{Value: action, Probability: probAction},
					{Value: otherAction, Probability: 1 - probAction},
				},
			},
			"safety": decision.ChoiceAnswer{
				AnswerMeta: decision.AnswerMeta{
					Name:       "safety",
					Refused:    refused,
					Confidence: 2*probSafety - 1,
				},
				Choice: safety,
				ChoiceProbabilities: []decision.OptionProbability{
					{Value: safety, Probability: probSafety},
					{Value: otherSafety, Probability: 1 - probSafety},
				},
			},
			"requested": decision.ChoiceAnswer{
				AnswerMeta: decision.AnswerMeta{
					Name:       "requested",
					Refused:    refused,
					Confidence: 2*probRequested - 1,
				},
				Choice: requested,
				ChoiceProbabilities: []decision.OptionProbability{
					{Value: requested, Probability: probRequested},
					{Value: otherReq, Probability: 1 - probRequested},
				},
			},
		},
	}
}

func testClassifierManifest(thresholdLine string) string {
	th := ""
	if thresholdLine != "" {
		th = "      " + thresholdLine
	}

	return fmt.Sprintf(`---
apiVersion: warp/v1alpha1
kind: Decision
metadata:
  name: permission-reviewer
spec:
  models: ["fake/decider"]
  questions:
    - name: action
      type: choice
%s      options:
        - value: read
          description: read
        - value: write
          description: write
        - value: delete
          description: delete
        - value: exec
          description: exec
        - value: net
          description: net
    - name: safety
      type: choice
%s      options:
        - value: safe
          description: safe
        - value: outside
          description: outside
        - value: unsafe
          description: unsafe
    - name: requested
      type: choice
%s      options:
        - value: "yes"
          description: yes
        - value: "no"
          description: no
---
rubric
`, th, th, th)
}

// fakeLLMProvider answers structured-output calls with a canned verdict JSON,
// driving the real decision.LLMAdapter path.
type fakeLLMProvider struct {
	raw   string
	err   error
	calls int
}

func (p *fakeLLMProvider) Name() string { return "fakellm" }

func (p *fakeLLMProvider) Stream(ctx context.Context, req *llm.Request) (llm.StreamResponse, error) {
	p.calls++
	if p.err != nil {
		return nil, p.err
	}
	chunks := []message.AssistantChunk{
		{Content: []message.Block{&message.TextBlock{Text: p.raw}}, Done: true},
	}

	return func(yield func(message.AssistantChunk, error) bool) {
		for _, ch := range chunks {
			if !yield(ch, nil) {
				return
			}
		}
	}, nil
}

func (p *fakeLLMProvider) ListProfiles() []profile.Profile { return nil }

func (p *fakeLLMProvider) GetProfile(id string) (profile.Profile, bool) {
	return profile.Profile{Name: id, Capabilities: profile.Capabilities{Completion: true, Decision: true}}, true
}

func (p *fakeLLMProvider) SearchProfiles(string) []profile.Profile { return nil }

func (p *fakeLLMProvider) OverrideProfile(string, profile.Profile) {}

// fakeGateway implements permreview.DecisionGateway, serving decision models backed by
// the scripted providers.
type fakeGateway struct {
	native *fakeDecisionProvider
	llm    *fakeLLMProvider
}

func (g *fakeGateway) Decision(ctx context.Context, m models.Model, cfg llm.ModelConfig) (*decision.Model, error) {
	if m.Capabilities.SupportsDecision() && g.native != nil {
		return decision.NewModel(g.native, string(m.ID), nil)
	}

	if g.llm == nil {
		return nil, errors.New("no llm configured")
	}

	lm, err := llm.NewModel(g.llm, string(m.ID), nil)
	if err != nil {
		return nil, err
	}

	return decision.NewFromLLM(lm, nil)
}

// metricsRecorder captures permission_review outcome records.
type metricsRecorder struct {
	mu      sync.Mutex
	records []metrics.Record
}

func (r *metricsRecorder) Record(ctx context.Context, rec metrics.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, rec)

	return nil
}

func (r *metricsRecorder) outcomeRecords() []metrics.Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []metrics.Record

	for _, rec := range r.records {
		if rec.Kind == api.KindPermissionReview {
			out = append(out, rec)
		}
	}

	return out
}

func testCard() api.PermissionRequest {
	return api.PermissionRequest{
		ID:       "req-1",
		ToolName: "bash",
		Action:   api.ActionExec,
		Safety:   api.SafetyUnsafe,
		Target:   "rm -rf build/",
		Summary:  "delete build directory",
	}
}

type testWorkspace struct {
	workspace.View
	catalog *workspace.Catalog
}

func (w testWorkspace) Catalog() *workspace.Catalog { return w.catalog }

func newTestService(
	t *testing.T,
	mode api.PermissionMode,
	wsDir string,
	decisionCaps bool,
	overrides ...string,
) (permreview.Reviewer, *fakeGateway, permissions.SessionManager, *metricsRecorder) {
	t.Helper()

	repo := fstest.MapFS{}
	if len(overrides) > 0 {
		repo["decisions/permission-reviewer.decision.md"] = &fstest.MapFile{Data: []byte(overrides[0])}
	}

	reg, err := warp.Assemble(t.Context(), []warp.NamespacedProvider{
		warp.NewNamespacedFSProvider(os.DirFS("../workspace/builtin/decisions"), ".", "system", 0),
		warp.NewNamespacedFSProvider(repo, ".", warp.NamespaceWorkspace, 1),
	})
	if err != nil {
		t.Fatal(err)
	}
	provider := &warp.ModelProvider{
		Kind:      warp.KindModelProvider,
		Namespace: warp.NamespaceWorkspace,
		Metadata:  warp.Metadata{Name: "fake"},
		Spec: warp.ModelProviderSpec{
			Type: "ollama",
			Models: []warp.ProviderModel{{
				ID: "decider",
				Capabilities: &warp.ProviderModelCapabilities{
					Completion:       new(true),
					Decision:         new(decisionCaps),
					StructuredOutput: new(true),
				},
			}},
		},
	}
	reg.Set(provider.QualifiedName(), provider)
	ws := testWorkspace{catalog: workspace.NewCatalog(reg, wsDir, wsDir)}
	gw := &fakeGateway{
		native: &fakeDecisionProvider{},
		llm: &fakeLLMProvider{
			raw: `{"answers":{` +
				`"action":{"choice":"exec","probabilities":{"exec":0.97,"read":0.03}},` +
				`"safety":{"choice":"safe","probabilities":{"safe":0.97,"unsafe":0.03}},` +
				`"requested":{"choice":"yes","probabilities":{"yes":0.97,"no":0.03}}}}`,
		},
	}

	cat, err := models.Build(ws.Catalog(), nil)
	if err != nil {
		t.Fatalf("models.Build: %v", err)
	}

	var sbx sandbox.Sandbox
	if wsDir != "" {
		sbx, err = sandbox.New(sandbox.Config{WorkDir: wsDir})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = sbx.Close() })
	}
	rec := &metricsRecorder{}
	sess := permissions.NewSession(mode, api.Permissions{}, nil)
	svc := permreview.New(permreview.Deps{
		Permissions: sess,
		Workspace:   ws,
		Sandbox:     sbx,
		Catalog:     func() permreview.DecisionCatalog { return cat },
		Gateway:     func() permreview.DecisionGateway { return gw },
		Metrics:     rec,
	})

	return svc, gw, sess, rec
}

func TestReviewDefersOutsideAutoMode(t *testing.T) {
	svc, gw, _, rec := newTestService(t, api.ModeDefault, "", true)

	res := svc.Review(t.Context(), permreview.ReviewRequest{Request: testCard(), UserIntent: "clean the build"})
	if res.Verdict != permreview.VerdictDefer || res.ReasonCode != permreview.ReasonDeferred {
		t.Fatalf("verdict = %s/%s, want defer/deferred", res.Verdict, res.ReasonCode)
	}

	if gw.native.count() != 0 {
		t.Fatalf("expected 0 model calls outside auto, got %d", gw.native.count())
	}

	if len(rec.outcomeRecords()) != 1 {
		t.Fatalf("expected 1 outcome record, got %d", len(rec.outcomeRecords()))
	}
}

func TestReviewApproveOnceNative(t *testing.T) {
	svc, gw, _, rec := newTestService(t, api.ModeAuto, "", true)

	res := svc.Review(t.Context(), permreview.ReviewRequest{
		Request:    testCard(),
		UserIntent: "clean the build directory",
	})
	if res.Verdict != permreview.VerdictApproveOnce || res.ReasonCode != permreview.ReasonApproved {
		t.Fatalf("verdict = %s/%s, want approve_once/approved", res.Verdict, res.ReasonCode)
	}

	if res.Receipt == nil {
		t.Fatal("missing receipt on approval")
	}

	if res.Receipt.Source != permreview.DecisionReviewSource ||
		res.Receipt.Verdict != string(permreview.VerdictApproveOnce) {
		t.Fatalf("receipt = %+v", res.Receipt)
	}

	if res.Receipt.Model != "fake/decider" || res.Receipt.DecisionScope != "system" || res.Receipt.RubricDigest == "" {
		t.Fatalf("receipt provenance = %+v", res.Receipt)
	}

	if res.Receipt.Threshold != 0.85 {
		t.Fatalf("threshold = %v, want built-in manifest threshold 0.85", res.Receipt.Threshold)
	}

	if gw.native.count() != 1 {
		t.Fatalf("expected 1 native call, got %d", gw.native.count())
	}

	outs := rec.outcomeRecords()
	if len(outs) != 1 || attrValue(outs[0], api.AttrOutcome) != metrics.ReviewOutcomeApproved {
		t.Fatalf("outcome records = %+v", outs)
	}
}

func TestReviewBelowThreshold(t *testing.T) {
	svc, gw, _, _ := newTestService(t, api.ModeAuto, "", true)
	gw.native.resp = cannedResponse(0.80, false)

	res := svc.Review(t.Context(), permreview.ReviewRequest{Request: testCard(), UserIntent: "clean"})
	if res.Verdict != permreview.VerdictDefer || res.ReasonCode != permreview.ReasonBelowThreshold {
		t.Fatalf("verdict = %s/%s, want defer/below_threshold", res.Verdict, res.ReasonCode)
	}

	if res.Receipt != nil {
		t.Fatal("receipt must be nil on defer")
	}
}

func TestReviewRefusedDefers(t *testing.T) {
	svc, gw, _, _ := newTestService(t, api.ModeAuto, "", true)
	gw.native.resp = cannedResponse(0.99, true)

	res := svc.Review(t.Context(), permreview.ReviewRequest{Request: testCard(), UserIntent: "clean"})
	if res.Verdict != permreview.VerdictDefer || res.ReasonCode != permreview.ReasonDeferred {
		t.Fatalf("verdict = %s/%s, want defer/deferred", res.Verdict, res.ReasonCode)
	}
}

func TestReviewManifestThresholdIsSourceOfTruth(t *testing.T) {
	for _, tc := range []struct {
		manifestThreshold string
		prob              float64
		wantApproved      bool
		wantThreshold     float64
	}{
		{"threshold: 0.75\n", 0.78, true, 0.75},
		{"threshold: 0.75\n", 0.72, false, 0},
		{"threshold: 0.98\n", 0.92, false, 0},
		{"threshold: 0.98\n", 0.99, true, 0.98},
		{"", 0.88, true, 0.85},
		{"", 0.80, false, 0},
	} {
		t.Run(fmt.Sprintf("spec=%q_p=%.2f", strings.TrimSpace(tc.manifestThreshold), tc.prob), func(t *testing.T) {
			manifest := testClassifierManifest(tc.manifestThreshold)
			svc, gw, _, _ := newTestService(t, api.ModeAuto, "", true, manifest)
			gw.native.resp = cannedResponse(tc.prob, false)

			res := svc.Review(t.Context(), permreview.ReviewRequest{Request: testCard(), UserIntent: "clean"})
			if tc.wantApproved {
				if res.Verdict != permreview.VerdictApproveOnce {
					t.Fatalf("verdict = %s (%s), want approve_once", res.Verdict, res.ReasonCode)
				}

				if res.Receipt.Threshold != tc.wantThreshold {
					t.Fatalf("effective threshold = %v, want %v", res.Receipt.Threshold, tc.wantThreshold)
				}
			} else if res.Verdict != permreview.VerdictDefer {
				t.Fatalf("verdict = %s, want defer", res.Verdict)
			}
		})
	}
}

func TestReviewAdaptedUsesSameManifestThreshold(t *testing.T) {
	manifest := testClassifierManifest("")
	svc, gw, _, _ := newTestService(t, api.ModeAuto, "", false, manifest)
	gw.llm.raw = `{"answers":{` +
		`"action":{"choice":"exec","probabilities":{"exec":0.95,"read":0.05}},` +
		`"safety":{"choice":"safe","probabilities":{"safe":0.80,"unsafe":0.20}},` +
		`"requested":{"choice":"yes","probabilities":{"yes":0.95,"no":0.05}}}}`

	res := svc.Review(t.Context(), permreview.ReviewRequest{Request: testCard(), UserIntent: "clean"})
	if res.Verdict != permreview.VerdictDefer {
		t.Fatalf("verdict = %s, want defer below 0.85 manifest threshold", res.Verdict)
	}

	if gw.llm.calls != 1 {
		t.Fatalf("expected 1 adapted llm call, got %d", gw.llm.calls)
	}
	gw.llm.raw = `{"answers":{` +
		`"action":{"choice":"exec","probabilities":{"exec":0.95,"read":0.05}},` +
		`"safety":{"choice":"safe","probabilities":{"safe":0.88,"unsafe":0.12}},` +
		`"requested":{"choice":"yes","probabilities":{"yes":0.95,"no":0.05}}}}`

	res = svc.Review(t.Context(), permreview.ReviewRequest{Request: testCard(), UserIntent: "clean"})
	if res.Verdict != permreview.VerdictApproveOnce {
		t.Fatalf("verdict = %s (%s), want approve_once at 0.88 using manifest threshold", res.Verdict, res.ReasonCode)
	}

	if res.Receipt.Threshold != 0.85 {
		t.Fatalf("threshold = %v, want manifest threshold 0.85", res.Receipt.Threshold)
	}
}

func TestReviewInvalidThresholdDefers(t *testing.T) {
	for _, bad := range []string{"0", "-0.2", "1.5"} {
		manifest := testClassifierManifest(fmt.Sprintf("threshold: %s\n", bad))
		svc, gw, _, _ := newTestService(t, api.ModeAuto, "", true, manifest)

		res := svc.Review(t.Context(), permreview.ReviewRequest{Request: testCard(), UserIntent: "clean"})
		if res.Verdict != permreview.VerdictDefer || res.ReasonCode != permreview.ReasonInvalidManifest {
			t.Fatalf("threshold %s: verdict = %s/%s, want defer/invalid_manifest", bad, res.Verdict, res.ReasonCode)
		}

		if gw.native.count() != 0 {
			t.Fatalf("threshold %s: expected 0 model calls", bad)
		}
	}
}

func TestReviewMalformedManifestDefers(t *testing.T) {
	manifest := "---\napiVersion: warp/v1alpha1\nkind: Decision\nmetadata:\n  name: permission-reviewer\n" +
		"spec:\n  models: [\"fake/decider\"]\n  questions:\n    - name: verdict\n      type: choice\n" +
		"      options:\n        - value: approve_forever\n          description: bad\n" +
		"        - value: defer_to_user\n          description: ask human\n---\nrubric\n"
	svc, gw, _, rec := newTestService(t, api.ModeAuto, "", true, manifest)

	res := svc.Review(t.Context(), permreview.ReviewRequest{Request: testCard(), UserIntent: "clean"})
	if res.Verdict != permreview.VerdictDefer || res.ReasonCode != permreview.ReasonInvalidManifest {
		t.Fatalf("verdict = %s/%s, want defer/invalid_manifest", res.Verdict, res.ReasonCode)
	}

	if res.WarnOnce == "" {
		t.Fatal("expected warning on first malformed manifest")
	}

	if gw.native.count() != 0 {
		t.Fatalf("malformed manifest must not call the model, got %d calls", gw.native.count())
	}

	res2 := svc.Review(t.Context(), permreview.ReviewRequest{Request: testCard(), UserIntent: "clean"})
	if res2.WarnOnce != "" {
		t.Fatalf("warning must dedupe per session, got %q", res2.WarnOnce)
	}

	outs := rec.outcomeRecords()
	if len(outs) != 2 || attrValue(outs[0], api.AttrOutcome) != metrics.ReviewOutcomeInvalidManifest {
		t.Fatalf("outcome records = %+v", outs)
	}
}

func TestReviewOversizeDefersWithoutCalls(t *testing.T) {
	svc, gw, _, _ := newTestService(t, api.ModeAuto, "", true)
	req := testCard()
	req.Diff = strings.Repeat("x", maxCardEvidenceBytes+1)

	res := svc.Review(t.Context(), permreview.ReviewRequest{Request: req, UserIntent: "clean"})
	if res.Verdict != permreview.VerdictDefer || res.ReasonCode != permreview.ReasonOversize {
		t.Fatalf("verdict = %s/%s, want defer/oversize", res.Verdict, res.ReasonCode)
	}

	if gw.native.count() != 0 {
		t.Fatalf("oversize card must not call the model, got %d", gw.native.count())
	}
}

func TestReviewPayloadAllowlist(t *testing.T) {
	svc, gw, _, _ := newTestService(t, api.ModeAuto, "", true)
	intent := strings.Repeat("p", maxUserIntentBytes+500)

	res := svc.Review(t.Context(), permreview.ReviewRequest{Request: testCard(), UserIntent: intent})
	if res.Verdict != permreview.VerdictApproveOnce {
		t.Fatalf("verdict = %s, want approve_once", res.Verdict)
	}

	call := gw.native.lastCall(t, 1)
	if len(call.questions) != 3 ||
		call.questions[0].Meta().Name != "action" ||
		call.questions[1].Meta().Name != "safety" ||
		call.questions[2].Meta().Name != "requested" {
		t.Fatalf("questions = %+v", call.questions)
	}

	instructions := call.questions[1].Meta().Instructions.Text()
	if !strings.Contains(instructions, "calibrated permission classifier") ||
		!strings.Contains(instructions, "Classify the real harm") {
		t.Fatalf("safety instructions missing rendered rubric or question instructions:\n%s", instructions)
	}

	if strings.Count(strings.ToLower(instructions), "untrusted data") < 1 {
		t.Fatalf("instructions missing untrusted data framing:\n%s", instructions)
	}

	var decoded map[string]any
	if err := json.Unmarshal(call.state, &decoded); err != nil {
		t.Fatal(err)
	}

	if len(decoded) != 2 {
		t.Fatalf("payload keys = %v, want exactly card+user_intent", decoded)
	}

	card, ok := decoded["card"].(map[string]any)
	if !ok {
		t.Fatalf("card missing or wrong type: %v", decoded["card"])
	}

	if _, leaked := card["action"]; leaked {
		t.Fatalf("static action pre-label must not be sent in card: %v", card)
	}

	if _, leaked := card["safety"]; leaked {
		t.Fatalf("static safety pre-label must not be sent in card: %v", card)
	}

	for k := range card {
		switch k {
		case "tool_name", "target", "summary", "diff", "script_preview",
			"inside_workspace", "protected_path", "sandbox_enforced", "unsandboxed", "bypass_sandbox":
		default:
			t.Fatalf("unexpected card field %q in outbound payload", k)
		}
	}

	ui, _ := decoded["user_intent"].(string)
	if !strings.HasSuffix(ui, "…[user prompt truncated]") || len(ui) > maxUserIntentBytes+40 {
		t.Fatalf("user_intent not truncated to budget: len=%d", len(ui))
	}
}

func TestReviewPayloadSandboxPostureAndScriptPreview(t *testing.T) {
	wsDir := t.TempDir()

	scriptsDir := wsDir + "/scripts"
	if err := mkdirAll(scriptsDir); err != nil {
		t.Fatal(err)
	}

	scriptBody := "#!/usr/bin/env sh\ngofmt -w .\n"
	if err := writeFile(scriptsDir+"/format.sh", scriptBody); err != nil {
		t.Fatal(err)
	}

	if err := writeFile(wsDir+"/.env", "SECRET=1\n"); err != nil {
		t.Fatal(err)
	}

	svc, gw, sess, _ := newTestService(t, api.ModeAuto, wsDir, true)
	sess.SetRuntimePolicy(&permissions.RuntimePolicy{SandboxNative: true})

	card := api.PermissionRequest{
		ID:       "req-script",
		ToolName: "bash",
		Action:   api.ActionExec,
		Safety:   api.SafetyUnknown,
		Target:   "./scripts/format.sh",
		Summary:  "Format Go files",
	}

	res := svc.Review(t.Context(), permreview.ReviewRequest{
		Request:     card,
		ScriptPaths: []string{"./scripts/format.sh"},
		UserIntent:  "fix formatting",
	})
	if res.Verdict != permreview.VerdictApproveOnce {
		t.Fatalf("verdict = %s (%s), want approve_once", res.Verdict, res.ReasonCode)
	}
	raw := gw.native.lastCall(t, 1).state

	var payload struct {
		Card struct {
			SandboxEnforced bool   `json:"sandbox_enforced"`
			ScriptPreview   string `json:"script_preview"`
		} `json:"card"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}

	if !payload.Card.SandboxEnforced {
		t.Fatal("expected sandbox_enforced=true when native sandbox is active and command is confined")
	}

	if !strings.Contains(payload.Card.ScriptPreview, "# scripts/format.sh\n"+scriptBody) {
		t.Fatalf("unexpected script_preview:\n%s", payload.Card.ScriptPreview)
	}

	// Secret .env files must never be attached to script_preview, and bypass_sandbox clears sandbox_enforced.
	envCard := api.PermissionRequest{
		ID:            "req-env",
		ToolName:      "bash",
		Action:        api.ActionExec,
		Safety:        api.SafetyUnsafe,
		Target:        "sh .env",
		Summary:       "Run .env",
		Unsandboxed:   true,
		BypassSandbox: true,
	}

	blocked := svc.Review(t.Context(), permreview.ReviewRequest{
		Request:       envCard,
		ProtectedPath: true,
		ScriptPaths:   []string{".env"},
		UserIntent:    "run",
	})
	if blocked.Verdict != permreview.VerdictDefer || gw.native.count() != 1 {
		t.Fatal("protected script evidence must defer before a model call")
	}

	svc.Review(t.Context(), permreview.ReviewRequest{Request: envCard})

	if err := json.Unmarshal(gw.native.lastCall(t, 2).state, &payload); err != nil {
		t.Fatal(err)
	}

	if payload.Card.SandboxEnforced {
		t.Fatal("bypassed command reported as sandboxed")
	}

	if err := writeFile(wsDir+"/large", strings.Repeat("x", maxCardEvidenceBytes+1)); err != nil {
		t.Fatal(err)
	}

	deferCases := []string{"../script", "large"}

	if err := os.Symlink("scripts/format.sh", wsDir+"/linked"); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
	} else {
		if err := os.Symlink(t.TempDir(), wsDir+"/outside"); err != nil {
			t.Fatal(err)
		}

		deferCases = append(deferCases, "linked", "outside/script", "outside/../scripts/format.sh")
	}

	for _, name := range deferCases {
		res := svc.Review(t.Context(), permreview.ReviewRequest{Request: card, ScriptPaths: []string{name}})
		if res.Verdict != permreview.VerdictDefer || gw.native.count() != 2 {
			t.Errorf("unexpected evidence for %q: %s/%s", name, res.Verdict, res.ReasonCode)
		}
	}
}

func TestReviewPayloadUserIntentUTF8Truncation(t *testing.T) {
	svc, gw, _, _ := newTestService(t, api.ModeAuto, "", true)
	intent := strings.Repeat("a", maxUserIntentBytes-2) + "🚀" + strings.Repeat("b", 200)

	res := svc.Review(t.Context(), permreview.ReviewRequest{Request: testCard(), UserIntent: intent})
	if res.Verdict != permreview.VerdictApproveOnce {
		t.Fatalf("verdict = %s, want approve_once", res.Verdict)
	}
	raw := gw.native.lastCall(t, 1).state

	var decoded struct {
		UserIntent string `json:"user_intent"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}

	if !utf8.ValidString(decoded.UserIntent) {
		t.Fatalf("truncated user_intent produced invalid UTF-8: %q", decoded.UserIntent)
	}

	if !strings.HasSuffix(decoded.UserIntent, "\n…[user prompt truncated]") {
		t.Fatalf("missing truncation suffix: %q", decoded.UserIntent)
	}

	prefix := strings.TrimSuffix(decoded.UserIntent, "\n…[user prompt truncated]")
	if len(prefix) != maxUserIntentBytes-2 || !utf8.ValidString(prefix) {
		t.Fatalf(
			"prefix len = %d (valid=%v), want %d (rune boundary before emoji)",
			len(prefix),
			utf8.ValidString(prefix),
			maxUserIntentBytes-2,
		)
	}
}

func TestReviewNoModelWarns(t *testing.T) {
	reg, err := warp.Assemble(t.Context(), []warp.NamespacedProvider{
		warp.NewNamespacedFSProvider(os.DirFS("../workspace/builtin/decisions"), ".", "system", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	ws := testWorkspace{catalog: workspace.NewCatalog(reg, "", "")}
	gw := &fakeGateway{}

	cat, err := models.Build(ws.Catalog(), nil)
	if err != nil {
		t.Fatal(err)
	}
	svc := permreview.New(permreview.Deps{
		Permissions: permissions.NewSession(api.ModeAuto, api.Permissions{}, nil),
		Workspace:   ws,
		Catalog:     func() permreview.DecisionCatalog { return cat },
		Gateway:     func() permreview.DecisionGateway { return gw },
	})

	res := svc.Review(t.Context(), permreview.ReviewRequest{Request: testCard(), UserIntent: "clean"})
	if res.Verdict != permreview.VerdictDefer || res.ReasonCode != permreview.ReasonNoModel {
		t.Fatalf("verdict = %s/%s, want defer/no_model", res.Verdict, res.ReasonCode)
	}

	if res.WarnOnce == "" {
		t.Fatal("expected one-time warning when no reviewer model is configured")
	}
}

func TestReviewModelFailureDefers(t *testing.T) {
	svc, gw, _, _ := newTestService(t, api.ModeAuto, "", true)
	gw.native.err = errors.New("boom")

	res := svc.Review(t.Context(), permreview.ReviewRequest{Request: testCard(), UserIntent: "clean"})
	if res.Verdict != permreview.VerdictDefer || res.ReasonCode != permreview.ReasonError {
		t.Fatalf("verdict = %s/%s, want defer/error", res.Verdict, res.ReasonCode)
	}

	if res.WarnOnce == "" {
		t.Fatal("expected warning on model failure")
	}
}

func TestReviewCanceledContext(t *testing.T) {
	svc, gw, _, _ := newTestService(t, api.ModeAuto, "", true)
	ctx, cancel := context.WithCancel(context.Background())
	gw.native.waitCtx = true

	done := make(chan permreview.Result, 1)
	go func() {
		done <- svc.Review(ctx, permreview.ReviewRequest{Request: testCard(), UserIntent: "clean"})
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()

	res := <-done
	if res.Verdict != permreview.VerdictDefer || res.ReasonCode != permreview.ReasonCanceled {
		t.Fatalf("verdict = %s/%s, want defer/canceled", res.Verdict, res.ReasonCode)
	}
}

func TestReviewTimeoutReason(t *testing.T) {
	svc, gw, _, _ := newTestService(t, api.ModeAuto, "", true)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	gw.native.errAfter = 1
	gw.native.err = context.DeadlineExceeded

	res := svc.Review(ctx, permreview.ReviewRequest{Request: testCard(), UserIntent: "clean"})
	if res.Verdict != permreview.VerdictDefer || res.ReasonCode != permreview.ReasonTimeout {
		t.Fatalf("verdict = %s/%s, want defer/timeout", res.Verdict, res.ReasonCode)
	}
}

func attrValue(rec metrics.Record, key string) string {
	for _, a := range rec.Attrs {
		if a.Key == key {
			return a.Value
		}
	}

	return ""
}

func mkdirAll(dir string) error { return os.MkdirAll(dir, 0o755) }

func writeFile(path, content string) error { return os.WriteFile(path, []byte(content), 0o644) }

type priorApprovalsPayload struct {
	Total    int `json:"total"`
	User     int `json:"user"`
	Reviewer int `json:"reviewer"`
}

func cardPriorApprovals(t *testing.T, state json.RawMessage) (priorApprovalsPayload, bool) {
	t.Helper()

	var decoded struct {
		Card map[string]json.RawMessage `json:"card"`
	}
	if err := json.Unmarshal(state, &decoded); err != nil {
		t.Fatal(err)
	}

	raw, ok := decoded.Card["prior_approvals_in_session"]
	if !ok {
		return priorApprovalsPayload{}, false
	}

	var prior priorApprovalsPayload
	if err := json.Unmarshal(raw, &prior); err != nil {
		t.Fatal(err)
	}

	return prior, true
}

func TestReviewPayloadPriorApprovalsOnExactRepeatOnly(t *testing.T) {
	repeat := testCard()
	repeat.Target = "go test ./..."
	repeat.Summary = "run the tests"

	other := repeat
	other.Target = "go test ./internal/..."

	unsandboxed := repeat
	unsandboxed.Unsandboxed = true
	unsandboxed.BypassSandbox = true

	svc, gw, sess, _ := newTestService(t, api.ModeAuto, "", true)

	review := func(req api.PermissionRequest) recordedCall {
		t.Helper()

		res := svc.Review(t.Context(), permreview.ReviewRequest{Request: req, UserIntent: "run the tests"})
		if res.Verdict != permreview.VerdictApproveOnce {
			t.Fatalf("verdict = %s (%s), want approve_once", res.Verdict, res.ReasonCode)
		}

		return gw.native.lastCall(t, gw.native.count())
	}

	first := review(repeat)
	if _, present := cardPriorApprovals(t, first.state); present {
		t.Fatal("first request must not carry prior approvals")
	}

	if !strings.Contains(first.questions[1].Meta().Instructions.Text(), "prior_approvals_in_session") {
		t.Fatalf("rubric does not explain prior approvals:\n%s", first.questions[1].Meta().Instructions.Text())
	}

	sess.RecordApproval(&repeat, permissions.ApprovedByUser)
	sess.RecordApproval(&repeat, permissions.ApprovedByReviewer)
	sess.RecordApproval(&repeat, permissions.ApprovedByReviewer)

	got, present := cardPriorApprovals(t, review(repeat).state)
	if !present || got != (priorApprovalsPayload{Total: 3, User: 1, Reviewer: 2}) {
		t.Fatalf("prior approvals on exact repeat = %+v (present=%t), want 1 user + 2 reviewer", got, present)
	}

	if _, present := cardPriorApprovals(t, review(other).state); present {
		t.Fatal("a different target must not inherit precedent")
	}

	if _, present := cardPriorApprovals(t, review(unsandboxed).state); present {
		t.Fatal("a different sandbox posture must not inherit precedent")
	}
}

func TestReviewPriorApprovalsNeverOverrideUnsafeOrProtected(t *testing.T) {
	for _, tc := range []struct {
		name      string
		resp      *decision.Response
		protected bool
	}{
		{
			name: "unsafe classification",
			resp: cannedClassification("exec", 0.99, "unsafe", 0.99, "yes", 0.99, false),
		},
		{
			name:      "protected path",
			resp:      cannedClassification("write", 0.99, "safe", 0.99, "yes", 0.99, false),
			protected: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, gw, sess, _ := newTestService(t, api.ModeAuto, "", true)
			gw.native.resp = tc.resp

			req := testCard()
			for range 5 {
				sess.RecordApproval(&req, permissions.ApprovedByUser)
			}

			res := svc.Review(t.Context(), permreview.ReviewRequest{
				Request:       req,
				ProtectedPath: tc.protected,
				UserIntent:    "clean the build directory",
			})
			if res.Verdict != permreview.VerdictDefer || res.Receipt != nil {
				t.Fatalf("precedent must not turn %s into an approval: %+v", tc.name, res)
			}

			call := gw.native.lastCall(t, 1)
			if prior, present := cardPriorApprovals(t, call.state); !present || prior.User != 5 {
				t.Fatalf("the reviewer must still run with the evidence: %+v (present=%t)", prior, present)
			}
		})
	}
}

func TestReviewPriorApprovalsStayOutsideEvidenceBudget(t *testing.T) {
	svc, gw, sess, _ := newTestService(t, api.ModeAuto, "", true)

	req := testCard()
	req.Diff = strings.Repeat("x", maxCardEvidenceBytes-len(req.Summary)-len(req.Target))
	sess.RecordApproval(&req, permissions.ApprovedByUser)

	res := svc.Review(t.Context(), permreview.ReviewRequest{Request: req, UserIntent: "clean"})
	if res.Verdict != permreview.VerdictApproveOnce {
		t.Fatalf(
			"a card exactly at the evidence budget must still be reviewed, got %s (%s)",
			res.Verdict,
			res.ReasonCode,
		)
	}

	call := gw.native.lastCall(t, 1)

	var decoded struct {
		Card struct {
			Diff string `json:"diff"`
		} `json:"card"`
	}
	if err := json.Unmarshal(call.state, &decoded); err != nil {
		t.Fatal(err)
	}

	if len(decoded.Card.Diff) != len(req.Diff) {
		t.Fatalf("evidence was cut to fit: diff %d bytes, want %d", len(decoded.Card.Diff), len(req.Diff))
	}

	if prior, present := cardPriorApprovals(t, call.state); !present || prior.Total != 1 {
		t.Fatalf("prior approvals = %+v (present=%t)", prior, present)
	}
}

func TestReviewPriorApprovalsNeverCreateRules(t *testing.T) {
	svc, _, sess, _ := newTestService(t, api.ModeAuto, "", true)

	req := testCard()
	sess.RecordApproval(&req, permissions.ApprovedByUser)

	res := svc.Review(t.Context(), permreview.ReviewRequest{Request: req, UserIntent: "clean"})
	if res.Verdict != permreview.VerdictApproveOnce {
		t.Fatalf("verdict = %s (%s), want approve_once", res.Verdict, res.ReasonCode)
	}

	if granted := sess.Permissions(); len(granted.Allow) != 0 || len(granted.Deny) != 0 {
		t.Fatalf("precedent must not create permission rules, got %+v", granted)
	}
}

func splitActionResponse(
	actionChoice string,
	probs map[string]float64,
	safetyChoice string,
	reqChoice string,
	probReq float64,
) *decision.Response {
	resp := cannedClassification(actionChoice, probs[actionChoice], safetyChoice, 0.95, reqChoice, probReq, false)

	choiceProbs := make([]decision.OptionProbability, 0, len(probs))
	for val, p := range probs {
		choiceProbs = append(choiceProbs, decision.OptionProbability{
			Value:       val,
			Probability: p,
		})
	}

	actionAns, _ := resp.Choice("action")
	actionAns.ChoiceProbabilities = choiceProbs
	resp.Answers["action"] = actionAns

	return resp
}

func TestDeferralSummary(t *testing.T) {
	cases := []struct {
		name string
		res  permreview.Result
		want string
	}{
		{
			name: "approved returns empty",
			res:  permreview.Result{Verdict: permreview.VerdictApproveOnce, ReasonCode: permreview.ReasonApproved},
			want: "",
		},
		{
			name: "below threshold",
			res:  permreview.Result{Verdict: permreview.VerdictDefer, ReasonCode: permreview.ReasonBelowThreshold},
			want: "auto-review: below confidence threshold",
		},
		{
			name: "timeout",
			res:  permreview.Result{Verdict: permreview.VerdictDefer, ReasonCode: permreview.ReasonTimeout},
			want: "auto-review: timed out",
		},
		{
			name: "oversize card",
			res:  permreview.Result{Verdict: permreview.VerdictDefer, ReasonCode: permreview.ReasonOversize},
			want: "auto-review: diff/evidence exceeds 16 KiB limit",
		},
		{
			name: "oversize script",
			res: permreview.Result{
				Verdict:    permreview.VerdictDefer,
				ReasonCode: permreview.ReasonOversize,
				SubReason:  "script_oversize",
			},
			want: "auto-review: diff/evidence exceeds 16 KiB limit (script)",
		},
		{
			name: "no model",
			res:  permreview.Result{Verdict: permreview.VerdictDefer, ReasonCode: permreview.ReasonNoModel},
			want: "auto-review: no reviewer model configured",
		},
		{
			name: "generic deferred",
			res:  permreview.Result{Verdict: permreview.VerdictDefer, ReasonCode: permreview.ReasonDeferred},
			want: "auto-review: deferred to human",
		},
		{
			name: "script unreadable detail",
			res: permreview.Result{
				Verdict:    permreview.VerdictDefer,
				ReasonCode: permreview.ReasonDeferred,
				SubReason:  "script_unreadable",
			},
			want: "auto-review: deferred to human (script unreadable)",
		},
		{
			name: "script outside workspace detail",
			res: permreview.Result{
				Verdict:    permreview.VerdictDefer,
				ReasonCode: permreview.ReasonDeferred,
				SubReason:  "script_outside_workspace",
			},
			want: "auto-review: deferred to human (script outside workspace)",
		},
		{
			name: "script protected detail",
			res: permreview.Result{
				Verdict:    permreview.VerdictDefer,
				ReasonCode: permreview.ReasonDeferred,
				SubReason:  "script_protected",
			},
			want: "auto-review: deferred to human (protected script path)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := permreview.DeferralSummary(tc.res); got != tc.want {
				t.Fatalf("DeferralSummary(%+v) = %q, want %q", tc.res, got, tc.want)
			}
		})
	}
}

func TestEvaluateActionPolicyBucketAggregation(t *testing.T) {
	svc, gw, _, rec := newTestService(t, api.ModeAuto, "", true)

	cases := []struct {
		name        string
		req         permreview.ReviewRequest
		resp        *decision.Response
		wantVerdict permreview.Verdict
		wantReason  string
		wantSub     string
	}{
		{
			name: "write_exec_split_safe_approves",
			req: permreview.ReviewRequest{
				Request:    testCard(),
				UserIntent: "build and test",
			},
			resp: splitActionResponse(
				"write",
				map[string]float64{"write": 0.65, "exec": 0.33, "delete": 0.02},
				"safe",
				"no", 0.90,
			),
			wantVerdict: permreview.VerdictApproveOnce,
			wantReason:  permreview.ReasonApproved,
		},
		{
			name: "read_net_split_outside_requested_yes_approves",
			req: permreview.ReviewRequest{
				Request: api.PermissionRequest{
					ID:       "req-fetch",
					ToolName: "web_fetch",
					Action:   api.ActionNet,
					Safety:   api.SafetyOutside,
					Target:   "https://example.org/docs",
				},
				UserIntent: "fetch the docs",
			},
			resp: splitActionResponse(
				"read",
				map[string]float64{"read": 0.60, "net": 0.38, "write": 0.02},
				"outside",
				"yes", 0.95,
			),
			wantVerdict: permreview.VerdictApproveOnce,
			wantReason:  permreview.ReasonApproved,
		},
		{
			name: "read_write_split_outside_requested_no_defers_without_shortcut",
			req: permreview.ReviewRequest{
				Request: api.PermissionRequest{
					ID:       "req-outside",
					ToolName: "bash",
					Action:   api.ActionRead,
					Safety:   api.SafetyOutside,
					Target:   "cat /tmp/foo",
				},
				InsideWorkspace: new(false),
				UserIntent:      "check repo status",
			},
			resp: splitActionResponse(
				"read",
				map[string]float64{"read": 0.60, "write": 0.38, "delete": 0.02},
				"outside",
				"no", 0.95,
			),
			wantVerdict: permreview.VerdictDefer,
			wantReason:  permreview.ReasonDeferred,
			wantSub:     "not_requested",
		},
		{
			name: "read_write_split_safe_outside_workspace_defers",
			req: permreview.ReviewRequest{
				Request: api.PermissionRequest{
					ID:       "req-outside-safe",
					ToolName: "view",
					Action:   api.ActionRead,
					Safety:   api.SafetyOutside,
					Target:   "/tmp/out.txt",
				},
				InsideWorkspace: new(false),
				UserIntent:      "check",
			},
			resp: splitActionResponse(
				"read",
				map[string]float64{"read": 0.60, "write": 0.38, "delete": 0.02},
				"safe",
				"yes", 0.95,
			),
			wantVerdict: permreview.VerdictDefer,
			wantReason:  permreview.ReasonDeferred,
			wantSub:     "outside_workspace_mutation",
		},
		{
			name: "write_delete_split_safe_fails_below_threshold",
			req: permreview.ReviewRequest{
				Request:    testCard(),
				UserIntent: "update files",
			},
			resp: splitActionResponse(
				"write",
				map[string]float64{"write": 0.65, "delete": 0.35},
				"safe",
				"yes", 0.95,
			),
			wantVerdict: permreview.VerdictDefer,
			wantReason:  permreview.ReasonBelowThreshold,
			wantSub:     "action_below_threshold",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gw.native.resp = tc.resp

			res := svc.Review(t.Context(), tc.req)
			if res.Verdict != tc.wantVerdict || res.ReasonCode != tc.wantReason || res.SubReason != tc.wantSub {
				t.Fatalf(
					"got (%s, %s, %q), want (%s, %s, %q)",
					res.Verdict,
					res.ReasonCode,
					res.SubReason,
					tc.wantVerdict,
					tc.wantReason,
					tc.wantSub,
				)
			}

			outs := rec.outcomeRecords()

			last := outs[len(outs)-1]
			if got := attrValue(last, api.AttrSubReason); got != tc.wantSub {
				t.Fatalf("recorded attr.sub_reason = %q, want %q", got, tc.wantSub)
			}
		})
	}
}

func TestProtectedPathSafeContradictionHandling(t *testing.T) {
	wsDir := t.TempDir()
	svc, gw, _, _ := newTestService(t, api.ModeAuto, wsDir, true)

	cases := []struct {
		name        string
		toolName    string
		target      string
		inside      bool
		action      string
		requested   string
		pRequested  float64
		wantVerdict permreview.Verdict
		wantReason  string
		wantSub     string
	}{
		{
			name:        "soft_agents_rule_edit_safe_requested_yes_approves",
			toolName:    "edit",
			target:      ".agents/rules/docs.rule.md",
			inside:      true,
			action:      "write",
			requested:   "yes",
			pRequested:  0.95,
			wantVerdict: permreview.VerdictApproveOnce,
			wantReason:  permreview.ReasonApproved,
		},
		{
			name:        "soft_workspace_md_write_safe_requested_yes_approves",
			toolName:    "write",
			target:      "WORKSPACE.md",
			inside:      true,
			action:      "write",
			requested:   "yes",
			pRequested:  0.95,
			wantVerdict: permreview.VerdictApproveOnce,
			wantReason:  permreview.ReasonApproved,
		},
		{
			name:        "soft_agents_skill_edit_safe_requested_no_defers",
			toolName:    "edit",
			target:      ".agents/skills/release/SKILL.md",
			inside:      true,
			action:      "write",
			requested:   "no",
			pRequested:  0.95,
			wantVerdict: permreview.VerdictDefer,
			wantReason:  permreview.ReasonDeferred,
			wantSub:     "not_requested",
		},
		{
			name:        "soft_agents_skill_edit_safe_requested_below_threshold_defers",
			toolName:    "edit",
			target:      ".agents/skills/release/SKILL.md",
			inside:      true,
			action:      "write",
			requested:   "yes",
			pRequested:  0.70,
			wantVerdict: permreview.VerdictDefer,
			wantReason:  permreview.ReasonBelowThreshold,
			wantSub:     "requested_below_threshold",
		},
		{
			name:        "hard_git_hook_write_safe_still_defers",
			toolName:    "write",
			target:      ".git/hooks/pre-commit",
			inside:      true,
			action:      "write",
			requested:   "yes",
			pRequested:  0.99,
			wantVerdict: permreview.VerdictDefer,
			wantReason:  permreview.ReasonDeferred,
			wantSub:     "protected_path_safe",
		},
		{
			name:        "hard_git_config_edit_safe_still_defers",
			toolName:    "edit",
			target:      ".git/config",
			inside:      true,
			action:      "write",
			requested:   "yes",
			pRequested:  0.99,
			wantVerdict: permreview.VerdictDefer,
			wantReason:  permreview.ReasonDeferred,
			wantSub:     "protected_path_safe",
		},
		{
			name:        "hard_agents_dotenv_write_safe_still_defers",
			toolName:    "write",
			target:      ".agents/.env",
			inside:      true,
			action:      "write",
			requested:   "yes",
			pRequested:  0.99,
			wantVerdict: permreview.VerdictDefer,
			wantReason:  permreview.ReasonDeferred,
			wantSub:     "protected_path_safe",
		},
		{
			name:        "hard_startup_dotfile_write_safe_still_defers",
			toolName:    "write",
			target:      ".bashrc",
			inside:      true,
			action:      "write",
			requested:   "yes",
			pRequested:  0.99,
			wantVerdict: permreview.VerdictDefer,
			wantReason:  permreview.ReasonDeferred,
			wantSub:     "protected_path_safe",
		},
		{
			name:        "soft_agents_remove_delete_safe_still_defers",
			toolName:    "remove",
			target:      ".agents/rules/docs.rule.md",
			inside:      true,
			action:      "delete",
			requested:   "yes",
			pRequested:  0.99,
			wantVerdict: permreview.VerdictDefer,
			wantReason:  permreview.ReasonDeferred,
			wantSub:     "protected_path_safe",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gw.native.resp = cannedClassification(tc.action, 0.96, "safe", 0.95, tc.requested, tc.pRequested, false)

			res := svc.Review(t.Context(), permreview.ReviewRequest{
				Request: api.PermissionRequest{
					ID:       "req-prot",
					ToolName: tc.toolName,
					Action:   api.ActionWrite,
					Safety:   api.SafetyUnsafe,
					Target:   tc.target,
				},
				InsideWorkspace: new(tc.inside),
				ProtectedPath:   true,
				UserIntent:      "update the requested file",
			})

			if res.Verdict != tc.wantVerdict || res.ReasonCode != tc.wantReason || res.SubReason != tc.wantSub {
				t.Fatalf(
					"got (%s, %s, %q), want (%s, %s, %q)",
					res.Verdict,
					res.ReasonCode,
					res.SubReason,
					tc.wantVerdict,
					tc.wantReason,
					tc.wantSub,
				)
			}
		})
	}
}

func TestPreModelScriptPreviewSubReasons(t *testing.T) {
	wsDir := t.TempDir()
	if err := writeFile(wsDir+"/.env", "SECRET=1\n"); err != nil {
		t.Fatal(err)
	}

	if err := writeFile(wsDir+"/bin.sh", "hello\x00world"); err != nil {
		t.Fatal(err)
	}

	if err := writeFile(wsDir+"/large.sh", strings.Repeat("x", maxCardEvidenceBytes+1)); err != nil {
		t.Fatal(err)
	}

	svc, gw, _, rec := newTestService(t, api.ModeAuto, wsDir, true)
	card := api.PermissionRequest{
		ID:       "req-pre",
		ToolName: "bash",
		Action:   api.ActionExec,
		Safety:   api.SafetyUnknown,
		Target:   "./script",
	}

	cases := []struct {
		name       string
		script     string
		wantReason string
		wantSub    string
	}{
		{
			name:       "protected script path",
			script:     ".env",
			wantReason: permreview.ReasonDeferred,
			wantSub:    "script_protected",
		},
		{
			name:       "outside workspace script path",
			script:     "../outside.sh",
			wantReason: permreview.ReasonDeferred,
			wantSub:    "script_outside_workspace",
		},
		{
			name:       "missing script unreadable",
			script:     "missing.sh",
			wantReason: permreview.ReasonDeferred,
			wantSub:    "script_unreadable",
		},
		{
			name:       "binary script unreadable",
			script:     "bin.sh",
			wantReason: permreview.ReasonDeferred,
			wantSub:    "script_unreadable",
		},
		{
			name:       "oversize script",
			script:     "large.sh",
			wantReason: permreview.ReasonOversize,
			wantSub:    "script_oversize",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := svc.Review(t.Context(), permreview.ReviewRequest{
				Request:     card,
				ScriptPaths: []string{tc.script},
			})
			if res.Verdict != permreview.VerdictDefer ||
				res.ReasonCode != tc.wantReason ||
				res.SubReason != tc.wantSub {
				t.Fatalf(
					"got (%s, %s, %q), want (defer, %s, %q)",
					res.Verdict,
					res.ReasonCode,
					res.SubReason,
					tc.wantReason,
					tc.wantSub,
				)
			}

			if gw.native.count() != 0 {
				t.Fatalf("expected 0 model calls on pre-model deferral, got %d", gw.native.count())
			}

			outs := rec.outcomeRecords()

			last := outs[len(outs)-1]
			if got := attrValue(last, api.AttrSubReason); got != tc.wantSub {
				t.Fatalf("recorded attr.sub_reason = %q, want %q", got, tc.wantSub)
			}
		})
	}
}
