package permissions

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"sync"

	"github.com/masterkeysrd/tasksmith/api"
)

// maxTrackedApprovals bounds the number of distinct requests remembered per
// session so a long-running agent cannot grow the ledger without limit.
// Requests beyond the bound are simply not tracked.
const maxTrackedApprovals = 4096

// ApprovalSource identifies who authorized a one-shot approval.
type ApprovalSource string

const (
	// ApprovedByUser marks an allow-once decision made by a human.
	ApprovedByUser ApprovalSource = "user"
	// ApprovedByReviewer marks an approve-once verdict from the auto-mode
	// permission reviewer.
	ApprovedByReviewer ApprovalSource = "reviewer"
)

// PriorApprovals tallies earlier one-shot approvals of one exact request in a
// session, split by who approved them.
type PriorApprovals struct {
	User     int
	Reviewer int
}

// Total returns the number of earlier approvals regardless of approver.
func (p PriorApprovals) Total() int {
	return p.User + p.Reviewer
}

type approvalKey [sha256.Size]byte

// approvalLedger remembers, for the lifetime of one session, how often each
// exact request was approved once. It is evidence only: it never creates,
// widens, or consults permission rules, and it is never persisted.
type approvalLedger struct {
	mu     sync.Mutex
	counts map[approvalKey]PriorApprovals
}

// ledgerKey normalizes req to the identity of an exact repeat: tool, action,
// sandbox posture, and trimmed target. Requests without a target have no
// meaningful identity and are not tracked.
func ledgerKey(req *api.PermissionRequest) (approvalKey, bool) {
	target := strings.TrimSpace(req.Target)
	if req.ToolName == "" || target == "" {
		return approvalKey{}, false
	}

	posture := fmt.Sprintf("unsandboxed=%t bypass=%t", req.Unsandboxed, req.BypassSandbox)

	return sha256.Sum256([]byte(strings.Join(
		[]string{req.ToolName, string(req.Action), posture, target},
		"\x00",
	))), true
}

func (l *approvalLedger) record(req *api.PermissionRequest, source ApprovalSource) {
	key, ok := ledgerKey(req)
	if !ok {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.counts == nil {
		l.counts = make(map[approvalKey]PriorApprovals)
	}

	tally, tracked := l.counts[key]
	if !tracked && len(l.counts) >= maxTrackedApprovals {
		return
	}

	switch source {
	case ApprovedByUser:
		tally.User++
	case ApprovedByReviewer:
		tally.Reviewer++
	default:
		return
	}

	l.counts[key] = tally
}

func (l *approvalLedger) lookup(req *api.PermissionRequest) PriorApprovals {
	key, ok := ledgerKey(req)
	if !ok {
		return PriorApprovals{}
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	return l.counts[key]
}

// RecordApproval notes one allow-once approval of req by source. It is shared
// with subagents of the same session and discarded with it. Recording never
// touches permission rules.
func (s *sessionManager) RecordApproval(req *api.PermissionRequest, source ApprovalSource) {
	s.approvals.record(req, source)
}

// PriorApprovals reports how often an exact repeat of req (same tool, action,
// sandbox posture, and target) was approved once earlier in this session.
func (s *sessionManager) PriorApprovals(req *api.PermissionRequest) PriorApprovals {
	return s.approvals.lookup(req)
}
