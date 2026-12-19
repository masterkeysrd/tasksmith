package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
)

// pathBreadth returns the number of path components in p, used to order rules
// from broadest (fewest components) to narrowest so that kernel profile
// resolution — last-match wins on Seatbelt, later-mount-overlays on
// Bubblewrap — lets a narrower rule override a broader one. The filesystem root
// is breadth 0 so it never ties with a top-level directory like /tmp.
func pathBreadth(p string) int {
	p = filepath.ToSlash(filepath.Clean(p))
	if p == "/" {
		return 0
	}

	return strings.Count(p, "/")
}

// pathRule is a single ordered file-permission rule emitted by platform
// profile builders.
type pathRule struct {
	Op   string // "allow" or "deny"
	Path string
}

type (
	readRule  = pathRule
	writeRule = pathRule
)

// operationalPolicyRoots returns the sandbox's own operational roots — the
// work directory, the temp directory, and the extra write paths, each with its
// symlink-resolved variant — that a broader DeniedReadPaths mask must never
// blanket: a session that cannot read its own working directory or temp
// directory cannot run at all.
func operationalPolicyRoots(workDir, realWorkDir, tempDir, realTempDir string, extraWrite []string) []string {
	roots := []string{workDir, realWorkDir, tempDir, realTempDir}
	roots = append(roots, extraWrite...)
	out := make([]string, 0, len(roots))

	seen := make(map[string]struct{}, len(roots))
	for _, r := range roots {
		r = filepath.Clean(strings.TrimSpace(r))
		if r == "" || r == "." {
			continue
		}

		if _, dup := seen[r]; dup {
			continue
		}
		seen[r] = struct{}{}
		out = append(out, r)
	}

	return out
}

func mergePathRules(denied, allowed []string) []pathRule {
	rules := make([]pathRule, 0, len(denied)+len(allowed))
	for _, p := range withCanonicalVariants(denied) {
		rules = append(rules, pathRule{Op: "deny", Path: p})
	}

	for _, p := range withCanonicalVariants(allowed) {
		rules = append(rules, pathRule{Op: "allow", Path: p})
	}
	slices.SortStableFunc(rules, func(a, b pathRule) int {
		if d := pathBreadth(a.Path) - pathBreadth(b.Path); d != 0 {
			return d
		}

		if a.Op != b.Op {
			if a.Op == "deny" {
				return 1
			}

			return -1
		}

		return strings.Compare(a.Path, b.Path)
	})

	return rules
}

// mergeReadRules merges denied and allowed read paths with implicit writable-
// root re-opens into a single list ordered from broadest to narrowest path so
// profile builders can emit rules in an order where the narrowest matching
// rule wins (Seatbelt last-match, later bwrap overlays). On equal path breadth,
// denies are emitted after allows so deny wins an exact-tie prefix.
func mergeReadRules(denied, allowed, reopens []string) []readRule {
	return mergePathRules(denied, append(slices.Clone(allowed), reopens...))
}

// mergeWriteRules merges denied write paths with daemon-owned operational
// write roots (authorized WorkDir/RealWorkDir when writable, TempDir/RealTempDir)
// into a single list ordered from broadest to narrowest path. A narrower
// operational root beneath a broader DeniedWritePaths ancestor (such as a
// managed worktree under $XDG_DATA_HOME/tasksmith when authorized by
// ReopenWriteUnder) re-opens writes only for itself, while narrower denies
// inside it land afterwards and equal-breadth denies win.
func mergeWriteRules(denied, reopens []string) []writeRule {
	return mergePathRules(denied, reopens)
}

// canReopenWorkDirWrite reports whether WorkDir (and RealWorkDir) is allowed
// to re-open writes at WorkDir's breadth above covering DeniedWritePaths
// entries.
//
// Any DeniedWritePaths entry covering WorkDir or RealWorkDir (checking both
// logical and canonical variants) blocks write re-opening unless it is a strict
// ancestor of WorkDir/RealWorkDir AND matches an entry in
// policy.ReopenWriteUnder (logical or canonical). Exact ties always deny.
func canReopenWorkDirWrite(workDir, realWorkDir string, policy FilesystemPolicy) bool {
	workVariants := withCanonicalVariants([]string{workDir, realWorkDir})
	if len(workVariants) == 0 || len(policy.DeniedWritePaths) == 0 {
		return true
	}

	reopenVariants := make(map[string]struct{}, len(policy.ReopenWriteUnder)*2)
	for _, r := range withCanonicalVariants(policy.ReopenWriteUnder) {
		reopenVariants[r] = struct{}{}
	}

	for _, d := range policy.DeniedWritePaths {
		dVariants := withCanonicalVariants([]string{d})
		if len(dVariants) == 0 {
			continue
		}

		dAuthorized := false

		for _, dv := range dVariants {
			if _, ok := reopenVariants[dv]; ok {
				dAuthorized = true
				break
			}
		}

		for _, dv := range dVariants {
			for _, wv := range workVariants {
				if !fsutils.IsInsideDir(wv, dv) {
					continue
				}

				if wv == dv || !dAuthorized {
					return false
				}
			}
		}
	}

	return true
}

func isInsideAnyDir(p string, dirs []string) bool {
	for _, d := range dirs {
		if fsutils.IsInsideDir(p, d) {
			return true
		}
	}

	return false
}

// mountKind orders the operations emitted at one path in a Bubblewrap mount
// plan. Lower kinds are emitted first so a later operation overrides an
// earlier one at the same path: a read-only re-allow is overridden by a
// writable bind, a writable bind by an explicit read deny (tmpfs), and any of
// those by a protected-path read-only overlay.
type mountKind int

const (
	mountAllowRead mountKind = iota
	mountWritable
	mountDenyRead
	mountDenyWrite
)

// mountStep is one ordered Bubblewrap mount operation at a canonical path.
type mountStep struct {
	Kind mountKind
	Path string
}

// mountPlanInput carries the platform-neutral confinement inputs for
// [planMountSteps].
type mountPlanInput struct {
	WorkDir     string
	RealWorkDir string
	TempDir     string
	RealTempDir string
	ReadOnly    bool
	Filesystem  FilesystemPolicy
	// SessionWriteDirs and SessionReadDirs are the session-private directories
	// outside WorkDir: writable binds when ReadOnly is false (read-only binds
	// when ReadOnly is true) and read-only re-opens in every posture.
	SessionWriteDirs []string
	SessionReadDirs  []string
}

// planMountSteps assembles the full ordered Bubblewrap mount plan: a single
// breadth-sorted pass (broadest first) over read masks, read re-opens,
// implicit writable-root re-opens, writable binds, and protected-path
// read-only overlays, so the narrowest matching operation always lands last
// (bwrap overlays later mounts at the same or nested path) while writable
// roots (work dir, temp dir, extra write paths) are re-bound writable after
// any broader tmpfs mask and protected DeniedWritePaths overlays land after
// every writable bind that covers them. An explicit read deny at exactly a
// writable root wins over the implicit re-open.
func planMountSteps(params mountPlanInput) ([]mountStep, []UnenforceableRule) {
	type op struct {
		kind mountKind
		path string
	}
	var ops []op

	add := func(kind mountKind, paths ...string) {
		for _, p := range paths {
			p = filepath.Clean(strings.TrimSpace(p))
			if p == "" || p == "." {
				continue
			}
			ops = append(ops, op{kind: kind, path: p})
		}
	}

	add(mountDenyRead, params.Filesystem.DeniedReadPaths...)
	add(mountDenyWrite, params.Filesystem.DeniedWritePaths...)
	add(mountAllowRead, params.Filesystem.AllowReadPaths...)
	add(mountAllowRead, params.SessionReadDirs...)

	deniedWriteVariants := withCanonicalVariants(params.Filesystem.DeniedWritePaths)

	var allowedExtraWrite []string

	for _, p := range params.Filesystem.ExtraWritePaths {
		clean := filepath.Clean(strings.TrimSpace(p))
		if clean == "" || clean == "." {
			continue
		}

		canon := filepath.Clean(fsutils.ResolveDeepestExisting(clean))
		if isInsideAnyDir(clean, deniedWriteVariants) ||
			(canon != "" && isInsideAnyDir(canon, deniedWriteVariants)) {
			continue
		}

		allowedExtraWrite = append(allowedExtraWrite, clean)
	}

	roots := operationalPolicyRoots(
		params.WorkDir,
		params.RealWorkDir,
		params.TempDir,
		params.RealTempDir,
		allowedExtraWrite,
	)

	reopenWorkDir := !params.ReadOnly && canReopenWorkDirWrite(params.WorkDir, params.RealWorkDir, params.Filesystem)
	if reopenWorkDir {
		// Writable binds re-expose their contents for reading too, so they
		// double as the implicit read re-open for the sandbox's own roots.
		add(mountWritable, params.WorkDir, params.RealWorkDir, params.TempDir, params.RealTempDir)
		add(mountWritable, allowedExtraWrite...)
	} else {
		// Either the session/command is read-only or WorkDir is covered by an
		// unauthorized DeniedWritePaths entry. Re-open WorkDir read-only so
		// reads still work under a broad denyRead mask like "~", while TempDir
		// stays writable in both modes.
		add(mountWritable, params.TempDir, params.RealTempDir)
		add(mountAllowRead, params.WorkDir, params.RealWorkDir)

		if !params.ReadOnly {
			add(mountWritable, allowedExtraWrite...)
		} else {
			add(mountAllowRead, params.Filesystem.ExtraWritePaths...)
		}
	}

	// Session-private write directories follow the ReadOnly posture: writable
	// binds normally (even when WorkDir itself stays write-denied), read-only
	// re-opens when the session or the command is read-only.
	if !params.ReadOnly {
		add(mountWritable, params.SessionWriteDirs...)
	} else {
		add(mountAllowRead, params.SessionWriteDirs...)
	}

	// Canonicalize every entry to both its logical and resolved variant so a
	// symlinked root or protected entry is overlaid at both paths.
	expanded := make([]op, 0, len(ops))

	seen := make(map[string]struct{}, len(ops)*2)
	for _, o := range ops {
		for _, variant := range []string{o.path, filepath.Clean(fsutils.ResolveDeepestExisting(o.path))} {
			if variant == "" {
				continue
			}

			key := fmt.Sprintf("%d\x00%s", o.kind, variant)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			expanded = append(expanded, op{kind: o.kind, path: variant})
		}
	}

	// bwrap can only mount over existing targets; the sandbox's own roots are
	// created by the caller and always bound even if a stat transiently fails.
	forced := map[string]struct{}{
		filepath.Clean(strings.TrimSpace(params.WorkDir)):     {},
		filepath.Clean(strings.TrimSpace(params.RealWorkDir)): {},
		filepath.Clean(strings.TrimSpace(params.TempDir)):     {},
		filepath.Clean(strings.TrimSpace(params.RealTempDir)): {},
	}
	var missing []UnenforceableRule

	candidates := make([]op, 0, len(expanded))
	for _, o := range expanded {
		if _, ok := forced[o.path]; ok {
			candidates = append(candidates, o)
			continue
		}

		if _, err := os.Stat(o.path); err != nil {
			if o.kind == mountDenyRead || o.kind == mountDenyWrite {
				kind := "denyRead"
				if o.kind == mountDenyWrite {
					kind = "denyWrite"
				}
				missing = append(missing, UnenforceableRule{Kind: kind, Path: o.path, Reason: err.Error()})
			}

			continue
		}
		candidates = append(candidates, o)
	}

	slices.SortStableFunc(candidates, func(a, b op) int {
		if d := pathBreadth(a.path) - pathBreadth(b.path); d != 0 {
			return d
		}

		return int(a.kind) - int(b.kind)
	})

	// A mount re-exposes real host contents under any tmpfs mask, so writable
	// binds and protected read-only overlays must not land strictly inside a
	// read mask unless an operational root strictly between the mask and the
	// step re-opened that subtree. An explicit deny exactly at one of the
	// sandbox's own roots suppresses that root's implicit bind too — the user
	// denied that root outright.
	var masks []string

	for _, o := range candidates {
		if o.kind == mountDenyRead {
			masks = append(masks, o.path)
		}
	}

	steps := make([]mountStep, 0, len(candidates))
	for _, o := range candidates {
		if (o.kind == mountWritable || o.kind == mountDenyWrite) && insideAnyMask(o.path, masks, roots) {
			continue
		}
		steps = append(steps, mountStep{Kind: o.kind, Path: o.path})
	}

	return steps, slices.DeleteFunc(missing, func(rule UnenforceableRule) bool {
		effective := mountAllowRead

		for _, step := range steps {
			if fsutils.IsInsideDir(rule.Path, step.Path) {
				effective = step.Kind
			}
		}

		return effective == mountDenyRead || (rule.Kind == "denyWrite" && effective != mountWritable)
	})
}

// insideAnyMask reports whether p is strictly inside an active read mask that
// no operational root re-opened.
func insideAnyMask(p string, masks, roots []string) bool {
	clean := filepath.Clean(p)
	for _, m := range masks {
		mClean := filepath.Clean(m)
		if !fsutils.IsInsideDir(clean, mClean) {
			continue
		}

		if isInsideOperationalRoot(clean, mClean, roots) {
			continue
		}

		return true
	}

	return false
}

// isInsideOperationalRoot reports whether some path strictly between the mask
// and p was re-opened because it belongs to an operational root: the bind of
// that root already exposes the subtree, so a mount below it leaks nothing new
// (e.g. workdir re-bound under a "~" mask keeps workdir/.git/hooks overlays
// meaningful). A mask exactly at a root is an explicit user deny of that root
// itself and grants no exemption.
func isInsideOperationalRoot(clean, mask string, roots []string) bool {
	for _, r := range roots {
		rClean := filepath.Clean(r)
		if rClean == mask {
			continue
		}

		if fsutils.IsInsideDir(rClean, mask) && fsutils.IsInsideDir(clean, rClean) {
			return true
		}
	}

	return false
}

// withCanonicalVariants returns every path plus its deepest-existing-symlink
// resolved variant when different, so kernel rules anchor on both the logical
// path (e.g. /tmp/work/.git/hooks, which protects the symlink entry itself from
// being unlinked) and the canonical vnode path (e.g. the symlink target the
// kernel actually resolves on open).
func withCanonicalVariants(paths []string) []string {
	out := make([]string, 0, len(paths))

	seen := make(map[string]struct{}, len(paths)*2)
	for _, p := range paths {
		p = filepath.Clean(p)
		if p == "." || p == "" {
			continue
		}

		for _, variant := range []string{p, filepath.Clean(fsutils.ResolveDeepestExisting(p))} {
			if variant == "" {
				continue
			}

			if _, dup := seen[variant]; dup {
				continue
			}
			seen[variant] = struct{}{}
			out = append(out, variant)
		}
	}

	return out
}
