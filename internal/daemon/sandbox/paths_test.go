package sandbox

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPathBreadthRootIsNarrowerTiedWithTopLevelDirs(t *testing.T) {
	if pathBreadth("/") != 0 {
		t.Fatalf("root must have breadth 0, got %d", pathBreadth("/"))
	}

	if pathBreadth("/tmp") != 1 {
		t.Fatalf("/tmp must have breadth 1, got %d", pathBreadth("/tmp"))
	}

	if pathBreadth("/") >= pathBreadth("/tmp") {
		t.Fatalf("root must be strictly broader than a top-level directory")
	}
}

func TestMergeReadRulesRootDenyDoesNotDefeatTmpAllow(t *testing.T) {
	rules := mergeReadRules([]string{"/"}, []string{"/tmp"}, nil)
	if len(rules) < 2 {
		t.Fatalf("expected at least 2 rules, got %+v", rules)
	}

	if rules[0].Op != "deny" || rules[0].Path != filepath.Clean("/") {
		t.Fatalf("root deny must sort first, got %+v", rules[0])
	}

	for _, r := range rules[1:] {
		if r.Op != "allow" {
			t.Fatalf("no deny may follow the root deny here, got %+v", r)
		}
	}

	if rules[1].Path != filepath.Clean("/tmp") {
		t.Fatalf("narrower /tmp allow must sort immediately after the root deny, got %+v", rules[1])
	}
}

func writePlannerTree(t *testing.T, paths ...string) {
	t.Helper()

	for _, p := range paths {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func stepIndex(steps []mountStep, kind mountKind, path string) int {
	for i, s := range steps {
		if s.Kind == kind && s.Path == filepath.Clean(path) {
			return i
		}
	}

	return -1
}

func TestPlanMountStepsReopensWritableRootUnderBroadDeny(t *testing.T) {
	home := t.TempDir()
	work := filepath.Join(home, "project")
	protected := filepath.Join(work, ".git", "hooks")
	leaky := filepath.Join(home, "other", "nested")
	writePlannerTree(t, work, protected, filepath.Join(home, "other", "nested"))

	steps, _ := planMountSteps(mountPlanInput{
		WorkDir: work, RealWorkDir: work,
		TempDir: filepath.Join(home, "tmp"), RealTempDir: filepath.Join(home, "tmp"),
		Filesystem: FilesystemPolicy{
			DeniedReadPaths:  []string{home},
			DeniedWritePaths: []string{protected, leaky},
		},
	})

	maskIdx := stepIndex(steps, mountDenyRead, home)
	workIdx := stepIndex(steps, mountWritable, work)

	protectedIdx := stepIndex(steps, mountDenyWrite, protected)
	if maskIdx < 0 || workIdx < 0 || protectedIdx < 0 {
		t.Fatalf("expected mask, writable work re-open, and protected overlay, got %+v", steps)
	}

	if workIdx <= maskIdx {
		t.Fatalf("work dir must be re-bound after the tmpfs mask covering it: %+v", steps)
	}

	if protectedIdx <= workIdx {
		t.Fatalf("protected overlay must land after the writable work bind: %+v", steps)
	}

	if leakIdx := stepIndex(steps, mountDenyWrite, leaky); leakIdx >= 0 {
		t.Fatalf("overlay inside a masked subtree with no re-opened root must be dropped: %+v", steps)
	}
}

func TestPlanMountStepsReadOnlyReopensWorkRead(t *testing.T) {
	home := t.TempDir()
	work := filepath.Join(home, "project")
	temp := filepath.Join(home, "tmp")
	writePlannerTree(t, work, temp)

	steps, _ := planMountSteps(mountPlanInput{
		WorkDir: work, RealWorkDir: work,
		TempDir: temp, RealTempDir: temp,
		ReadOnly:   true,
		Filesystem: FilesystemPolicy{DeniedReadPaths: []string{home}},
	})

	maskIdx := stepIndex(steps, mountDenyRead, home)
	readIdx := stepIndex(steps, mountAllowRead, work)

	tempIdx := stepIndex(steps, mountWritable, temp)
	if maskIdx < 0 || readIdx < 0 || tempIdx < 0 {
		t.Fatalf("expected mask, read-only work re-open, and writable temp bind, got %+v", steps)
	}

	if readIdx <= maskIdx || tempIdx <= maskIdx {
		t.Fatalf("read-only session must re-open work and temp after the mask: %+v", steps)
	}

	if writableIdx := stepIndex(steps, mountWritable, work); writableIdx >= 0 {
		t.Fatalf("read-only session must not bind the work dir writable: %+v", steps)
	}
}

func TestPlanMountStepsAbsentRules(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(base, "work")
	mask := filepath.Join(work, "masked")
	ro := filepath.Join(work, "readonly")
	writePlannerTree(t, mask, ro)

	link := filepath.Join(work, "dangling")
	if err := os.Symlink("missing", link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unsupported: %v", err)
		}

		t.Fatal(err)
	}
	leaf := filepath.Join(work, "absent")
	secret := filepath.Join(base, "credential")
	_, rules := planMountSteps(mountPlanInput{WorkDir: work, Filesystem: FilesystemPolicy{
		DeniedReadPaths:  []string{mask, filepath.Join(mask, "secret"), secret},
		DeniedWritePaths: []string{leaf, link, ro, filepath.Join(ro, "child"), filepath.Join(base, "outside")},
	}})

	want := map[string]string{leaf: "denyWrite", link: "denyWrite", secret: "denyRead"}
	for _, rule := range rules {
		if want[rule.Path] != rule.Kind || rule.Reason == "" {
			t.Errorf("unexpected rule: %+v", rule)
		}
		delete(want, rule.Path)
	}

	if len(want) != 0 {
		t.Errorf("missing warnings: %v", want)
	}
}

func TestPlanMountStepsExplicitRootDenyWins(t *testing.T) {
	home := t.TempDir()
	work := filepath.Join(home, "project")
	writePlannerTree(t, work)

	steps, _ := planMountSteps(mountPlanInput{
		WorkDir: work, RealWorkDir: work,
		TempDir: filepath.Join(home, "tmp"), RealTempDir: filepath.Join(home, "tmp"),
		Filesystem: FilesystemPolicy{DeniedReadPaths: []string{work}},
	})

	if workIdx := stepIndex(steps, mountWritable, work); workIdx >= 0 {
		t.Fatalf("explicit denyRead at exactly the work dir must suppress the implicit writable bind: %+v", steps)
	}

	if maskIdx := stepIndex(steps, mountDenyRead, work); maskIdx < 0 {
		t.Fatalf("explicit work dir deny must remain in the plan: %+v", steps)
	}
}

func TestMergeWriteRulesManagedWorktreeAndEqualTie(t *testing.T) {
	dataDir := filepath.Clean("/tmp/xdg/tasksmith")
	workDir := filepath.Join(dataDir, "workspaces", "h1", "trees", "t1")
	agents := filepath.Join(workDir, ".agents")
	hooks := filepath.Join(workDir, ".git", "hooks")

	rules := mergeWriteRules(
		[]string{dataDir, agents, hooks},
		[]string{workDir, "/tmp/sbx-tmp"},
	)

	indexOf := func(op, p string) int {
		for i, r := range rules {
			if r.Op == op && r.Path == p {
				return i
			}
		}

		return -1
	}

	dataIdx := indexOf("deny", dataDir)
	workIdx := indexOf("allow", workDir)
	agentsIdx := indexOf("deny", agents)
	hooksIdx := indexOf("deny", hooks)

	if dataIdx < 0 || workIdx < 0 || agentsIdx < 0 || hooksIdx < 0 {
		t.Fatalf("missing expected write rules: %+v", rules)
	}

	if dataIdx >= workIdx || workIdx >= agentsIdx || agentsIdx >= hooksIdx {
		t.Fatalf("write rules must sort dataDir(deny) < workDir(allow) < .agents(deny) < hooks(deny): %+v", rules)
	}

	tieRules := mergeWriteRules([]string{workDir}, []string{workDir})
	if indexOfOp := func(op string) int {
		for i, r := range tieRules {
			if r.Op == op && r.Path == workDir {
				return i
			}
		}

		return -1
	}; indexOfOp("deny") <= indexOfOp("allow") {
		t.Fatalf("equal-breadth deny must land after allow: %+v", tieRules)
	}
}

func TestPlanMountStepsManagedWorktreeAndCoveredExtraWrite(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	dataDir := filepath.Join(base, "xdg", "tasksmith")
	wsDataDir := filepath.Join(dataDir, "workspaces", "h1")
	workDir := filepath.Join(wsDataDir, "trees", "t1")
	agents := filepath.Join(workDir, ".agents")
	hooks := filepath.Join(workDir, ".git", "hooks")
	permFile := filepath.Join(wsDataDir, "permissions.json")
	tempDir := filepath.Join(base, "tmp")

	writePlannerTree(t, agents, hooks, tempDir)

	if err := os.WriteFile(permFile, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	steps, _ := planMountSteps(mountPlanInput{
		WorkDir:     workDir,
		RealWorkDir: workDir,
		TempDir:     tempDir,
		RealTempDir: tempDir,
		Filesystem: FilesystemPolicy{
			ExtraWritePaths:  []string{permFile},
			DeniedWritePaths: []string{dataDir, agents, hooks},
			ReopenWriteUnder: []string{dataDir},
		},
	})

	dataIdx := stepIndex(steps, mountDenyWrite, dataDir)
	workIdx := stepIndex(steps, mountWritable, workDir)
	agentsIdx := stepIndex(steps, mountDenyWrite, agents)
	hooksIdx := stepIndex(steps, mountDenyWrite, hooks)

	if dataIdx < 0 || workIdx < 0 || agentsIdx < 0 || hooksIdx < 0 {
		t.Fatalf("missing expected mount steps: %+v", steps)
	}

	if dataIdx >= workIdx || workIdx >= agentsIdx || agentsIdx >= hooksIdx {
		t.Fatalf("mount steps must order dataDir(ro) < workDir(rw) < .agents(ro) < hooks(ro): %+v", steps)
	}

	if permIdx := stepIndex(steps, mountWritable, permFile); permIdx >= 0 {
		t.Fatalf("ExtraWritePaths covered by DeniedWritePaths must never mount writable: %+v", steps)
	}
}

func TestPlanMountStepsReopenWriteUnderRestrictions(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	dataDir := filepath.Join(base, "xdg", "tasksmith")
	wsDataDir := filepath.Join(dataDir, "workspaces", "h1")
	treesDir := filepath.Join(wsDataDir, "trees")
	worktree := filepath.Join(treesDir, "child1")
	worktreeAgents := filepath.Join(worktree, ".agents")
	tempDir := filepath.Join(base, "tmp")

	writePlannerTree(t, worktreeAgents, tempDir)

	t.Run("non-worktree XDG workDir stays read-only", func(t *testing.T) {
		steps, _ := planMountSteps(mountPlanInput{
			WorkDir:     wsDataDir,
			RealWorkDir: wsDataDir,
			TempDir:     tempDir,
			RealTempDir: tempDir,
			Filesystem: FilesystemPolicy{
				DeniedWritePaths: []string{dataDir},
			},
		})

		if idx := stepIndex(steps, mountWritable, wsDataDir); idx >= 0 {
			t.Fatalf("non-worktree XDG WorkDir must not mount writable: %+v", steps)
		}

		if idx := stepIndex(steps, mountAllowRead, wsDataDir); idx < 0 {
			t.Fatalf("non-worktree XDG WorkDir must mount read-only: %+v", steps)
		}
	})

	t.Run("user denyWrite ancestor keeps WorkDir read-only even under broad denyRead", func(t *testing.T) {
		home := filepath.Join(base, "home")
		archiveDir := filepath.Join(home, "archive")
		repoDir := filepath.Join(archiveDir, "repo")
		writePlannerTree(t, repoDir)

		steps, _ := planMountSteps(mountPlanInput{
			WorkDir:     repoDir,
			RealWorkDir: repoDir,
			TempDir:     tempDir,
			RealTempDir: tempDir,
			Filesystem: FilesystemPolicy{
				DeniedReadPaths:  []string{home},
				DeniedWritePaths: []string{archiveDir},
			},
		})

		maskIdx := stepIndex(steps, mountDenyRead, home)
		readIdx := stepIndex(steps, mountAllowRead, repoDir)

		if maskIdx < 0 || readIdx < 0 || readIdx <= maskIdx {
			t.Fatalf("expected repoDir read-only reopen after broad denyRead mask: %+v", steps)
		}

		if idx := stepIndex(steps, mountWritable, repoDir); idx >= 0 {
			t.Fatalf("user denyWrite ancestor must keep repoDir from mounting writable: %+v", steps)
		}
	})

	t.Run("unauthorized extra deny ancestor blocks ReopenWriteUnder", func(t *testing.T) {
		steps, _ := planMountSteps(mountPlanInput{
			WorkDir:     worktree,
			RealWorkDir: worktree,
			TempDir:     tempDir,
			RealTempDir: tempDir,
			Filesystem: FilesystemPolicy{
				DeniedWritePaths: []string{dataDir, treesDir, worktreeAgents},
				ReopenWriteUnder: []string{dataDir},
			},
		})

		if idx := stepIndex(steps, mountWritable, worktree); idx >= 0 {
			t.Fatalf("unauthorized treesDir deny must prevent worktree writable mount: %+v", steps)
		}

		if idx := stepIndex(steps, mountAllowRead, worktree); idx < 0 {
			t.Fatalf("worktree must mount read-only when blocked by unauthorized deny: %+v", steps)
		}
	})

	t.Run("authorized managed worktree mounts writable while .agents mounts read-only", func(t *testing.T) {
		steps, _ := planMountSteps(mountPlanInput{
			WorkDir:     worktree,
			RealWorkDir: worktree,
			TempDir:     tempDir,
			RealTempDir: tempDir,
			Filesystem: FilesystemPolicy{
				DeniedWritePaths: []string{dataDir, worktreeAgents},
				ReopenWriteUnder: []string{dataDir},
			},
		})

		dataIdx := stepIndex(steps, mountDenyWrite, dataDir)
		workIdx := stepIndex(steps, mountWritable, worktree)
		agentsIdx := stepIndex(steps, mountDenyWrite, worktreeAgents)

		if dataIdx < 0 || workIdx < 0 || agentsIdx < 0 {
			t.Fatalf("missing expected mount steps: %+v", steps)
		}

		if dataIdx >= workIdx || workIdx >= agentsIdx {
			t.Fatalf("expected dataDir(ro) < worktree(rw) < .agents(ro): %+v", steps)
		}
	})
}
