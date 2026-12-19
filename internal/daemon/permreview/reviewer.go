package permreview

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/masterkeysrd/loom/decision"
	"github.com/masterkeysrd/loom/llm"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/guard"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"github.com/masterkeysrd/tasksmith/internal/core/strutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway"
	"github.com/masterkeysrd/tasksmith/internal/daemon/metrics"
	"github.com/masterkeysrd/tasksmith/internal/daemon/models"
	"github.com/masterkeysrd/tasksmith/internal/daemon/permissions"
	"github.com/masterkeysrd/tasksmith/internal/daemon/sandbox"
	"github.com/masterkeysrd/tasksmith/internal/daemon/scope"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
	"github.com/masterkeysrd/warp"
)

// Verdict is the categorical outcome of one permission review.
type Verdict string

const (
	// VerdictApproveOnce authorizes exactly one execution of the reviewed
	// request; it never grants standing permission.
	VerdictApproveOnce Verdict = "approve_once"
	// VerdictDefer hands the request to the existing human permission flow.
	VerdictDefer Verdict = "defer_to_user"
)

// Review reason codes. Every value other than ReasonApproved defers to the
// human flow; they alias [metrics.ReviewOutcome*] directly for telemetry.
const (
	ReasonApproved        = metrics.ReviewOutcomeApproved
	ReasonDeferred        = metrics.ReviewOutcomeDeferred
	ReasonBelowThreshold  = metrics.ReviewOutcomeBelowThreshold
	ReasonNoModel         = metrics.ReviewOutcomeNoModel
	ReasonOversize        = metrics.ReviewOutcomeOversize
	ReasonInvalidManifest = metrics.ReviewOutcomeInvalidManifest
	ReasonTimeout         = metrics.ReviewOutcomeTimeout
	ReasonCanceled        = metrics.ReviewOutcomeCanceled
	ReasonError           = metrics.ReviewOutcomeError
)

// DecisionReviewSource is the receipt source stamp for decision-model reviews.
const DecisionReviewSource = "decision_model"

const (
	actionQuestionName    = "action"
	safetyQuestionName    = "safety"
	requestedQuestionName = "requested"

	// systemDecisionQualifiedName identifies the built-in system Decision used
	// when a higher-tier override omits an explicit threshold.
	systemDecisionQualifiedName = "system/Decision/" + workspace.PermissionReviewerDecisionName
	// maxUserIntentBytes bounds the outbound user prompt text; conversational
	// preamble beyond the budget is truncated with an explicit marker.
	maxUserIntentBytes = 2000
	// maxCardEvidenceBytes bounds summary+diff+target+script_preview. Oversize
	// cards defer locally with zero model calls — approving on truncated
	// evidence is not an option, so evidence is never cut to fit.
	maxCardEvidenceBytes = 16384
	// rubricDigestLen is the hex length of the rubric fingerprint.
	rubricDigestLen = 12
)

type requiredQuestionSpec struct {
	name    string
	options []string
}

var (
	// Overrides with no spec.models also try the fast completion tier.
	defaultModelRefs      = []string{"@permission-reviewer", "@default", "@fast"}
	actionOptionValues    = []string{"read", "write", "delete", "exec", "net"}
	safetyOptionValues    = []string{"safe", "outside", "unsafe"}
	requestedOptionValues = []string{"yes", "no"}
	requiredQuestions     = []requiredQuestionSpec{
		{name: actionQuestionName, options: actionOptionValues},
		{name: safetyQuestionName, options: safetyOptionValues},
		{name: requestedQuestionName, options: requestedOptionValues},
	}
)

// ReviewRequest carries the pending permission card, pre-computed path/script
// posture from tools.Plan, and the plain text of the user's recent prompts.
type ReviewRequest struct {
	Request api.PermissionRequest
	// InsideWorkspace reports whether a file-targeted plan resolves inside the
	// workspace root (nil when not a single file path).
	InsideWorkspace *bool
	// ProtectedPath reports whether the plan targets or references a protected
	// control-plane, secret, XDG policy, or sensitive host path.
	ProtectedPath bool
	// ScriptPaths holds local script paths referenced by a shell plan for
	// bounded workspace preview inspection.
	ScriptPaths []string
	// UserIntent is trimmed plain text from the turn's initiating user
	// message. System reminders, !cmd outputs, assistant messages, and tool
	// results are excluded by the caller.
	UserIntent string
}

// Result is the outcome of one review.
type Result struct {
	Verdict Verdict
	// Receipt is non-nil iff Verdict == VerdictApproveOnce.
	Receipt *api.PermissionReview
	// ReasonCode is one of the Reason* constants.
	ReasonCode string
	// SubReason provides a granular deferral detail (such as
	// "script_unreadable" or "action_below_threshold") for telemetry and
	// user-facing deferral summaries.
	SubReason string
	// WarnOnce is populated when no eligible model is configured, the
	// manifest is invalid, or the reviewer errored. The Service deduplicates
	// warnings per session so it should be surfaced at most once per code.
	WarnOnce string
}

// DeferralSummary maps a deferred review result to a concise user-facing note,
// returning "" when res was approved or has no reason code.
func DeferralSummary(res Result) string {
	if res.Verdict == VerdictApproveOnce || res.ReasonCode == "" || res.ReasonCode == ReasonApproved {
		return ""
	}

	switch res.ReasonCode {
	case ReasonBelowThreshold:
		return "auto-review: below confidence threshold"
	case ReasonTimeout:
		return "auto-review: timed out"
	case ReasonOversize:
		if res.SubReason == "script_oversize" {
			return "auto-review: diff/evidence exceeds 16 KiB limit (script)"
		}

		return "auto-review: diff/evidence exceeds 16 KiB limit"
	case ReasonNoModel:
		return "auto-review: no reviewer model configured"
	case ReasonInvalidManifest:
		return "auto-review: invalid reviewer policy"
	case ReasonCanceled:
		return "auto-review: canceled"
	case ReasonError:
		return "auto-review: reviewer error"
	case ReasonDeferred:
		switch res.SubReason {
		case "script_unreadable":
			return "auto-review: deferred to human (script unreadable)"
		case "script_outside_workspace":
			return "auto-review: deferred to human (script outside workspace)"
		case "script_protected":
			return "auto-review: deferred to human (protected script path)"
		default:
			return "auto-review: deferred to human"
		}
	default:
		return "auto-review: deferred to human"
	}
}

// Reviewer evaluates one-shot permission cards in auto mode. Implementations
// must never block longer than the caller's context allows and must fail
// closed to the human flow.
type Reviewer interface {
	Review(ctx context.Context, req ReviewRequest) Result
}

type DecisionGateway interface {
	Decision(ctx context.Context, model models.Model, cfg llm.ModelConfig) (*decision.Model, error)
}

type DecisionCatalog interface {
	ResolveDecisionCandidates(context.Context, ...string) []models.Model
}

// Deps wires the reviewer to the live session dependencies it queries per
// review, so /workspace reload, /model, .agents/decisions edits, and alias
// changes apply immediately.
type Deps struct {
	// Permissions supplies the live permission mode gate and runtime sandbox posture.
	Permissions permissions.SessionManager
	Workspace   workspace.View
	// Sandbox supplies confined, symlink-safe filesystem access rooted at the
	// session's working directory for bounded script previews.
	Sandbox sandbox.Sandbox
	// Catalog resolves models through workspace role/alias rules.
	Catalog func() DecisionCatalog
	Gateway func() DecisionGateway
	// Metrics receives permission_review outcome records. Nil disables them.
	Metrics metrics.Recorder
	Logger  log.Interface
}

// Service is the daemon-owned [Reviewer]. It is safe for concurrent use.
type Service struct {
	deps Deps

	warnMu sync.Mutex
	warned map[string]bool
}

var _ Reviewer = (*Service)(nil)

// New constructs a [Service]. A nil Logger falls back to the package default
// (silent) logger.
func New(deps Deps) *Service {
	if deps.Logger == nil {
		deps.Logger = log.Default()
	}

	return &Service{deps: deps, warned: make(map[string]bool)}
}

// reviewPayload is the complete outbound inference payload: an allowlisted
// projection of the card plus the user's initiating prompt text. Secrets,
// environment variables, prior tool outputs, and assistant messages are
// excluded by construction.
type reviewPayload struct {
	Card       cardView `json:"card"`
	UserIntent string   `json:"user_intent"`
}

type cardView struct {
	ToolName        string `json:"tool_name"`
	Target          string `json:"target"`
	Summary         string `json:"summary,omitempty"`
	Diff            string `json:"diff,omitempty"`
	ScriptPreview   string `json:"script_preview,omitempty"`
	InsideWorkspace *bool  `json:"inside_workspace,omitempty"`
	ProtectedPath   bool   `json:"protected_path,omitempty"`
	SandboxEnforced bool   `json:"sandbox_enforced"`
	Unsandboxed     bool   `json:"unsandboxed"`
	BypassSandbox   bool   `json:"bypass_sandbox"`

	// PriorApprovals is a fixed-size tally of earlier one-shot approvals of
	// this exact request in the session. It is evidence only and is
	// deliberately outside the maxCardEvidenceBytes budget: it carries no
	// free text and never displaces card evidence.
	PriorApprovals *priorApprovalsView `json:"prior_approvals_in_session,omitempty"`
}

// priorApprovalsView projects [permissions.PriorApprovals] for the rubric.
type priorApprovalsView struct {
	Total    int `json:"total"`
	User     int `json:"user"`
	Reviewer int `json:"reviewer"`
}

func newPriorApprovalsView(prior permissions.PriorApprovals) *priorApprovalsView {
	if prior.Total() == 0 {
		return nil
	}

	return &priorApprovalsView{
		Total:    prior.Total(),
		User:     prior.User,
		Reviewer: prior.Reviewer,
	}
}

// Review evaluates req once. It never denies: every non-approval path returns
// [VerdictDefer] so the caller falls through to the human permission flow.
func (s *Service) Review(ctx context.Context, req ReviewRequest) Result {
	start := time.Now()
	deferred := func(reason, subReason, warn string) Result {
		res := Result{
			Verdict:    VerdictDefer,
			ReasonCode: reason,
			SubReason:  subReason,
		}
		if warn != "" {
			res.WarnOnce = s.warnOnce(warn)
		}
		s.recordWith(ctx, req.Request, res, "", "", "", time.Since(start))

		return res
	}

	if s.deps.Permissions.Mode() != api.ModeAuto {
		return deferred(ReasonDeferred, "non_auto_mode", "")
	}

	dec, scopeName, warn := s.resolveDecision()
	if dec == nil {
		return deferred(ReasonInvalidManifest, "missing_manifest", warn)
	}

	spec, ok := validateClassifierQuestions(dec, s.systemDefaultThresholds())
	if !ok {
		msg := fmt.Sprintf(
			"permission reviewer Decision %q is malformed: must define choice questions "+
				"action, safety, and requested with thresholds in (0, 1]; falling back to human prompts",
			workspace.PermissionReviewerDecisionName,
		)

		return deferred(ReasonInvalidManifest, "invalid_questions", msg)
	}

	payload, reason, subReason := s.buildPayload(ctx, req)
	if reason != "" {
		return deferred(reason, subReason, "")
	}

	cat := s.deps.Workspace.Catalog()

	rendered, err := dec.Render(&warp.DecisionRenderOptions{
		Workspace: cat.WorkspaceSpec(),
		Project:   cat.Project(),
		Globals: workspace.RenderGlobals(
			cat.RuntimeEnv(),
			workspace.RuntimeLimits{},
			workspace.AttributionGlobals(cat.Attribution()),
		),
	})
	if err != nil {
		return deferred(
			ReasonError,
			"rubric_render_error",
			fmt.Sprintf("permission reviewer rubric failed to render: %v", err),
		)
	}

	model, modelID, modelWarn := s.resolveModel(ctx, dec)
	if model == nil {
		return deferred(ReasonNoModel, "no_model", modelWarn)
	}

	rubric := strings.TrimSpace(rendered)
	digest := rubricDigest(rubric, spec)

	questions, err := gateway.DecisionQuestions(dec, rubric, safetyQuestionName)
	if err != nil {
		return deferred(
			ReasonInvalidManifest,
			"invalid_questions",
			fmt.Sprintf("permission reviewer decision questions invalid: %v", err),
		)
	}

	reviewCtx := scope.With(ctx, scope.Scope{Purpose: api.PurposePermissionReview})
	resp, err := model.Evaluate(reviewCtx, decision.State(payload), questions...)

	latency := time.Since(start)

	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return deferred(ReasonCanceled, "canceled", "")
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(reviewCtx.Err(), context.DeadlineExceeded):
		return deferred(ReasonTimeout, "timeout", "")
	case err != nil:
		return deferred(ReasonError, "model_error", fmt.Sprintf("permission reviewer model call failed: %v", err))
	}

	var workDir string
	if s.deps.Sandbox != nil {
		workDir = s.deps.Sandbox.Platform().WorkDir
	}

	decisionOut := evaluateClassification(spec, workDir, payload.Card, resp)
	if !decisionOut.approved {
		res := Result{
			Verdict:    VerdictDefer,
			ReasonCode: decisionOut.reason,
			SubReason:  decisionOut.subReason,
		}
		s.recordWith(ctx, req.Request, res, modelID, scopeName, digest, latency)

		return res
	}

	receipt := &api.PermissionReview{
		RequestID:     req.Request.ID,
		Source:        DecisionReviewSource,
		Verdict:       string(VerdictApproveOnce),
		Model:         modelID,
		DecisionScope: scopeName,
		RubricDigest:  digest,
		Probability:   decisionOut.probability,
		Confidence:    decisionOut.confidence,
		Threshold:     decisionOut.threshold,
		LatencyMs:     latency.Milliseconds(),
	}
	res := Result{
		Verdict:    VerdictApproveOnce,
		Receipt:    receipt,
		ReasonCode: ReasonApproved,
	}
	s.recordWith(ctx, req.Request, res, modelID, scopeName, digest, latency)

	return res
}

type validatedQuestion struct {
	question  warp.DecisionQuestion
	threshold float64
}

type classifierSpec struct {
	action    validatedQuestion
	safety    validatedQuestion
	requested validatedQuestion
}

type classificationOutcome struct {
	approved    bool
	reason      string
	subReason   string
	probability float64
	confidence  float64
	threshold   float64
}

func nonDeleteProb(ans decision.ChoiceAnswer) float64 {
	sum := 0.0

	for _, opt := range []string{
		string(api.ActionRead),
		string(api.ActionWrite),
		string(api.ActionExec),
		string(api.ActionNet),
	} {
		p := ans.Prob(opt)
		if math.IsNaN(p) || math.IsInf(p, 0) || p < 0 {
			return math.NaN()
		}
		sum += p
	}

	return min(sum, 1.0)
}

func isSoftWorkspacePolicyEdit(workDir string, card cardView, actionChoice string) bool {
	if !card.ProtectedPath ||
		card.InsideWorkspace == nil ||
		!*card.InsideWorkspace ||
		actionChoice == string(api.ActionDelete) {
		return false
	}

	if card.ToolName != "edit" && card.ToolName != "write" {
		return false
	}

	target := strings.TrimSpace(card.Target)
	if target == "" {
		return false
	}

	rel := target
	if filepath.IsAbs(target) {
		if workDir == "" {
			return false
		}

		var err error

		rel, err = filepath.Rel(filepath.Clean(workDir), filepath.Clean(target))
		if err != nil {
			return false
		}
	}

	slash := filepath.ToSlash(filepath.Clean(rel))
	if slash == "." || slash == ".." || strings.HasPrefix(slash, "../") {
		return false
	}

	if slash != "WORKSPACE.md" && !strings.HasPrefix(slash, ".agents/") {
		return false
	}

	for seg := range strings.SplitSeq(slash, "/") {
		if seg == ".git" || seg == ".bare" || slices.Contains(guard.DefaultSensitiveHomeDirs, seg) {
			return false
		}
	}

	base := filepath.Base(slash)
	if guard.IsSecretEnvFile(base) || slices.Contains(guard.ProtectedWorkspaceWriteFiles, base) {
		return false
	}

	if workDir != "" {
		homeDir, _ := os.UserHomeDir()

		abs := filepath.Join(filepath.Clean(workDir), filepath.FromSlash(slash))
		if guard.IsSensitivePath(abs, homeDir) {
			return false
		}

		if !guard.IsManagedWorktreeDir(workDir) && guard.IsSensitiveWritePath(abs, homeDir) {
			return false
		}
	}

	return true
}

func evaluateClassification(
	spec classifierSpec,
	workDir string,
	card cardView,
	resp *decision.Response,
) classificationOutcome {
	actionAns, hasAction := resp.Choice(actionQuestionName)

	safetyAns, hasSafety := resp.Choice(safetyQuestionName)
	if !hasAction || !hasSafety || actionAns.Refused || safetyAns.Refused {
		return classificationOutcome{reason: ReasonDeferred, subReason: "classifier_refused"}
	}

	if !slices.Contains(actionOptionValues, actionAns.Choice) ||
		!slices.Contains(safetyOptionValues, safetyAns.Choice) {
		return classificationOutcome{reason: ReasonDeferred, subReason: "invalid_choice"}
	}

	if safetyAns.Choice == string(api.SafetyUnsafe) {
		return classificationOutcome{reason: ReasonDeferred, subReason: "classified_unsafe"}
	}

	probSafety := safetyAns.Prob(safetyAns.Choice)
	if !passesQuestion(safetyAns, probSafety, spec.safety) {
		return classificationOutcome{reason: ReasonBelowThreshold, subReason: "safety_below_threshold"}
	}

	probAction := actionAns.Prob(actionAns.Choice)
	probRead := actionAns.Prob(string(api.ActionRead))
	probNonDelete := nonDeleteProb(actionAns)

	isStrictRead := actionAns.Choice == string(api.ActionRead) &&
		passesQuestion(actionAns, probRead, spec.action)

	effectiveActionProb := probNonDelete
	if actionAns.Choice == string(api.ActionDelete) {
		effectiveActionProb = probAction
	}

	if !passesQuestion(actionAns, effectiveActionProb, spec.action) {
		return classificationOutcome{reason: ReasonBelowThreshold, subReason: "action_below_threshold"}
	}

	approve := func(
		actionProb float64,
		extraAns *decision.ChoiceAnswer,
		extraProb float64,
		extraQ *validatedQuestion,
	) classificationOutcome {
		prob := min(actionProb, probSafety)
		conf := min(actionAns.Confidence, safetyAns.Confidence)
		th := max(spec.action.threshold, spec.safety.threshold)

		if extraAns != nil && extraQ != nil {
			prob = min(prob, extraProb)
			conf = min(conf, extraAns.Confidence)
			th = max(th, extraQ.threshold)
		}

		return classificationOutcome{
			approved:    true,
			reason:      ReasonApproved,
			probability: prob,
			confidence:  conf,
			threshold:   th,
		}
	}

	requireRequested := func(actionProb float64) classificationOutcome {
		reqAns, hasReq := resp.Choice(requestedQuestionName)
		if !hasReq || reqAns.Refused || reqAns.Choice != "yes" {
			return classificationOutcome{reason: ReasonDeferred, subReason: "not_requested"}
		}

		probReq := reqAns.Prob("yes")
		if !passesQuestion(reqAns, probReq, spec.requested) {
			return classificationOutcome{reason: ReasonBelowThreshold, subReason: "requested_below_threshold"}
		}

		return approve(actionProb, &reqAns, probReq, &spec.requested)
	}

	switch safetyAns.Choice {
	case string(api.SafetySafe):
		if card.ProtectedPath {
			if !isSoftWorkspacePolicyEdit(workDir, card, actionAns.Choice) {
				return classificationOutcome{reason: ReasonDeferred, subReason: "protected_path_safe"}
			}

			return requireRequested(effectiveActionProb)
		}

		if !isStrictRead && card.InsideWorkspace != nil && !*card.InsideWorkspace {
			return classificationOutcome{reason: ReasonDeferred, subReason: "outside_workspace_mutation"}
		}

		if actionAns.Choice == string(api.ActionDelete) &&
			!card.SandboxEnforced &&
			(card.InsideWorkspace == nil || !*card.InsideWorkspace) {
			return classificationOutcome{reason: ReasonDeferred, subReason: "unsandboxed_delete"}
		}

		if isStrictRead && card.InsideWorkspace != nil && !*card.InsideWorkspace {
			return approve(probRead, nil, 0, nil)
		}

		return approve(effectiveActionProb, nil, 0, nil)

	case string(api.SafetyOutside):
		if isStrictRead {
			if card.ProtectedPath {
				return classificationOutcome{reason: ReasonDeferred, subReason: "protected_path_outside"}
			}

			return approve(probRead, nil, 0, nil)
		}

		return requireRequested(effectiveActionProb)

	default:
		return classificationOutcome{reason: ReasonDeferred}
	}
}

func passesQuestion(ans decision.ChoiceAnswer, prob float64, vq validatedQuestion) bool {
	if math.IsNaN(prob) || math.IsInf(prob, 0) || prob < vq.threshold {
		return false
	}

	if vq.question.MinConfidence != nil {
		if math.IsNaN(ans.Confidence) || math.IsInf(ans.Confidence, 0) ||
			ans.Confidence < *vq.question.MinConfidence {
			return false
		}
	}

	return true
}

// resolveDecision resolves the permission-reviewer Decision strictly through
// the workspace catalog across the 4-tier WARP hierarchy. Restricted
// workspaces already have repo-scoped Decisions stripped at load time, so an
// untrusted repo can never run a custom rubric here.
func (s *Service) resolveDecision() (*warp.Decision, string, string) {
	snap, ok := s.deps.Workspace.Catalog().GetDecision(workspace.PermissionReviewerDecisionName)
	if !ok || snap.Def == nil {
		return nil, "", fmt.Sprintf(
			"permission reviewer Decision %q is unavailable in workspace catalog",
			workspace.PermissionReviewerDecisionName,
		)
	}

	scopeName := snap.Scope
	if scopeName == "" {
		scopeName = string(workspace.NamespaceSystem)
	}

	return snap.Def, scopeName, ""
}

// systemDefaultThresholds reads the thresholds declared on the built-in system
// permission-reviewer Decision so higher-tier overrides that omit a threshold
// inherit from permission-reviewer.decision.md as the single source of truth.
func (s *Service) systemDefaultThresholds() map[string]float64 {
	snap, ok := s.deps.Workspace.Catalog().GetDecision(systemDecisionQualifiedName)
	if !ok || snap.Def == nil {
		return nil
	}

	defaults := make(map[string]float64, len(snap.Def.Spec.Questions))
	for i := range snap.Def.Spec.Questions {
		q := &snap.Def.Spec.Questions[i]
		if q.Threshold != nil {
			defaults[q.Name] = *q.Threshold
		}
	}

	return defaults
}

// validateClassifierQuestions enforces the 3-question static-evaluator
// emulation contract: action, safety, and requested choice questions with
// exact option sets and valid probability thresholds in (0, 1].
func validateClassifierQuestions(
	dec *warp.Decision,
	fallbackThresholds map[string]float64,
) (classifierSpec, bool) {
	if len(dec.Spec.Questions) != len(requiredQuestions) {
		return classifierSpec{}, false
	}

	byName := make(map[string]warp.DecisionQuestion, len(dec.Spec.Questions))
	for _, q := range dec.Spec.Questions {
		byName[q.Name] = q
	}

	validated := make(map[string]validatedQuestion, len(requiredQuestions))
	for _, reqQ := range requiredQuestions {
		vq, ok := validateSingleChoice(byName, reqQ.name, reqQ.options, fallbackThresholds)
		if !ok {
			return classifierSpec{}, false
		}
		validated[reqQ.name] = vq
	}

	return classifierSpec{
		action:    validated[actionQuestionName],
		safety:    validated[safetyQuestionName],
		requested: validated[requestedQuestionName],
	}, true
}

func validateSingleChoice(
	byName map[string]warp.DecisionQuestion,
	name string,
	expectedOptions []string,
	fallbackThresholds map[string]float64,
) (validatedQuestion, bool) {
	q, ok := byName[name]
	if !ok || q.Type != warp.DecisionQuestionChoice || len(q.Options) != len(expectedOptions) {
		return validatedQuestion{}, false
	}

	seen := make(map[string]bool, len(q.Options))
	for _, opt := range q.Options {
		seen[opt.Value] = true
	}

	for _, want := range expectedOptions {
		if !seen[want] {
			return validatedQuestion{}, false
		}
	}

	threshold := fallbackThresholds[name]
	if q.Threshold != nil {
		threshold = *q.Threshold
	}

	if math.IsNaN(threshold) || math.IsInf(threshold, 0) || threshold <= 0 || threshold > 1 {
		return validatedQuestion{}, false
	}

	if q.MinConfidence != nil {
		mc := *q.MinConfidence
		if math.IsNaN(mc) || math.IsInf(mc, 0) || mc < 0 || mc > 1 {
			return validatedQuestion{}, false
		}
	}

	return validatedQuestion{
		question:  q,
		threshold: threshold,
	}, true
}

func rubricDigest(instructions string, spec classifierSpec) string {
	ordered := []validatedQuestion{spec.action, spec.safety, spec.requested}

	normalized := make([]warp.DecisionQuestion, len(ordered))
	for i, vq := range ordered {
		q := vq.question
		th := vq.threshold
		q.Threshold = &th
		normalized[i] = q
	}

	raw, err := json.Marshal(normalized)
	if err != nil {
		raw = []byte(actionQuestionName + safetyQuestionName + requestedQuestionName)
	}
	sum := sha256.Sum256(append([]byte(instructions), raw...))

	return hex.EncodeToString(sum[:])[:rubricDigestLen]
}

// buildPayload projects the card onto factual allowlisted fields (omitting
// static action/safety pre-labels to avoid anchoring bias), attaches sandbox
// posture, path confinement/protection flags, and any bounded workspace script
// preview, and enforces input byte budgets.
func (s *Service) buildPayload(ctx context.Context, req ReviewRequest) (reviewPayload, string, string) {
	sandboxEnforced := false
	if rt := s.deps.Permissions.RuntimePolicy(); rt != nil && rt.SandboxNative &&
		!req.Request.Unsandboxed && !req.Request.BypassSandbox &&
		(req.Request.Action != api.ActionNet || req.Request.ToolName != "net") {
		sandboxEnforced = true
	}

	budget := maxCardEvidenceBytes - len(req.Request.Summary) - len(req.Request.Diff) - len(req.Request.Target)
	if budget < 0 {
		return reviewPayload{}, ReasonOversize, "card_oversize"
	}

	scriptPreview, reason, subReason := extractWorkspaceScriptPreview(ctx, s.deps.Sandbox, req.ScriptPaths, budget)
	if reason != "" {
		return reviewPayload{}, reason, subReason
	}

	card := cardView{
		ToolName:        req.Request.ToolName,
		Target:          req.Request.Target,
		Summary:         req.Request.Summary,
		Diff:            req.Request.Diff,
		ScriptPreview:   scriptPreview,
		InsideWorkspace: req.InsideWorkspace,
		ProtectedPath:   req.ProtectedPath,
		SandboxEnforced: sandboxEnforced,
		Unsandboxed:     req.Request.Unsandboxed,
		BypassSandbox:   req.Request.BypassSandbox,
		PriorApprovals:  newPriorApprovalsView(s.deps.Permissions.PriorApprovals(&req.Request)),
	}

	intent, _ := strutils.TruncateLine(
		strings.TrimSpace(req.UserIntent),
		maxUserIntentBytes,
		"\n…[user prompt truncated]",
	)

	return reviewPayload{
		Card:       card,
		UserIntent: intent,
	}, "", ""
}

func extractWorkspaceScriptPreview(
	ctx context.Context,
	sbx sandbox.Sandbox,
	scriptPaths []string,
	budget int,
) (string, string, string) {
	if len(scriptPaths) == 0 {
		return "", "", ""
	}

	if sbx == nil {
		return "", ReasonDeferred, "script_unreadable"
	}

	workDir := sbx.Platform().WorkDir
	fsys := sbx.FS()
	var preview strings.Builder

	for _, cand := range scriptPaths {
		rel, relErr := fsys.ResolvePath(cand)
		if relErr != nil {
			if errors.Is(relErr, sandbox.ErrPathEscape) {
				return "", ReasonDeferred, "script_outside_workspace"
			}

			return "", ReasonDeferred, "script_unreadable"
		}

		if guard.IsProtectedTarget(filepath.Join(workDir, filepath.FromSlash(rel)), workDir, "") {
			return "", ReasonDeferred, "script_protected"
		}

		file, err := fsys.OpenNoFollow(ctx, cand)
		if err != nil {
			if errors.Is(err, sandbox.ErrPathEscape) {
				return "", ReasonDeferred, "script_outside_workspace"
			}

			return "", ReasonDeferred, "script_unreadable"
		}

		prefix := "# "
		if preview.Len() != 0 {
			prefix = "\n\n# "
		}

		remaining := budget - preview.Len() - len(prefix) - len(rel) - 1
		if remaining < 0 {
			_ = file.Close()
			return "", ReasonOversize, "script_oversize"
		}

		data, readErr := io.ReadAll(io.LimitReader(file, int64(remaining)+1))
		_ = file.Close()

		if readErr != nil {
			return "", ReasonDeferred, "script_unreadable"
		}

		if len(data) > remaining {
			return "", ReasonOversize, "script_oversize"
		}

		if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
			return "", ReasonDeferred, "script_unreadable"
		}

		preview.WriteString(prefix + rel + "\n")
		preview.Write(data)
	}

	return preview.String(), "", ""
}

// resolveModel picks the first initialized decision model from the resolved
// Decision's spec.models preferences (delegating role/alias resolution to
// models.Catalog). Resolution happens before inference, so trying the next
// candidate never duplicates outbound card data.
func (s *Service) resolveModel(ctx context.Context, dec *warp.Decision) (*decision.Model, string, string) {
	cat := s.deps.Catalog()

	gw := s.deps.Gateway()
	if cat == nil || gw == nil {
		return nil, "", "permission reviewer has no model catalog or gateway configured"
	}

	refs := dec.Spec.Models
	if len(refs) == 0 {
		refs = defaultModelRefs
	}

	var lastErr string

	for _, m := range cat.ResolveDecisionCandidates(ctx, refs...) {
		dm, err := gw.Decision(ctx, m, llm.ModelConfig{})
		if err != nil {
			lastErr = fmt.Sprintf("model %q failed to initialize: %v", m.ID, err)
			continue
		}

		return dm, string(m.ID), ""
	}

	warn := "no eligible model configured for permission review; risky auto-mode requests will keep prompting"
	if lastErr != "" {
		warn = fmt.Sprintf(
			"permission reviewer could not initialize a model (%s); risky auto-mode requests will keep prompting",
			lastErr,
		)
	}

	return nil, "", warn
}

// requestClass buckets a card into the bounded telemetry class.
func requestClass(req api.PermissionRequest) string {
	switch {
	case req.BypassSandbox:
		return "bypass_sandbox"
	case req.Action == api.ActionNet, req.Action == api.ActionDelete:
		return string(req.Action)
	case req.Safety == api.SafetyUnsafe, req.Safety == api.SafetyOutside:
		return string(req.Safety)
	default:
		return "other"
	}
}

func (s *Service) recordWith(
	ctx context.Context,
	req api.PermissionRequest,
	res Result,
	modelID, decisionScope, digest string,
	dur time.Duration,
) {
	outcome := cmp.Or(res.ReasonCode, metrics.ReviewOutcomeError)
	if res.Verdict == VerdictApproveOnce {
		outcome = metrics.ReviewOutcomeApproved
	}

	err := metrics.RecordPermissionReview(ctx, s.deps.Metrics, metrics.PermissionReview{
		Outcome:      outcome,
		SubReason:    res.SubReason,
		RequestClass: requestClass(req),
		Model:        modelID,
		Decision:     decisionScope,
		RubricDigest: digest,
		Duration:     dur,
	})
	if err != nil {
		s.deps.Logger.Warn("failed to record permission review metrics", log.String("error", err.Error()))
	}
}

// warnOnce returns msg the first time this service emits it and "" for every
// repeat, so per-session notices do not spam the transcript.
func (s *Service) warnOnce(msg string) string {
	key := sha256.Sum256([]byte(msg))
	code := hex.EncodeToString(key[:])
	s.warnMu.Lock()
	defer s.warnMu.Unlock()

	if s.warned[code] {
		return ""
	}
	s.warned[code] = true

	return msg
}
