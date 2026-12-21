package workspace_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/testutils"
	"github.com/masterkeysrd/tasksmith/internal/daemon/workspace"
)

func TestSettingsAttributionDefaultAndDualScopeMerge(t *testing.T) {
	testutils.SetupXDG(t, "settings-attribution")
	rootDir := t.TempDir()

	// 1. Default without any settings.json is disabled on both surfaces.
	got, err := workspace.LoadEffectiveAttribution(rootDir)
	if err != nil {
		t.Fatalf("LoadEffectiveAttribution (empty): %v", err)
	}

	if got.Commit != "" || got.PR != "" {
		t.Fatalf("expected disabled default attribution, got %+v", got)
	}

	// 2. Updating global settings persists to $XDG_CONFIG_HOME/tasksmith/settings.json.
	if err := workspace.UpdateGlobalAttribution(api.DefaultAttributionSettings()); err != nil {
		t.Fatalf("UpdateGlobalAttribution: %v", err)
	}

	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	info, err := os.Stat(globalPath)
	if err != nil {
		t.Fatalf("stat global settings.json: %v", err)
	}

	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
		t.Errorf("global settings.json mode = %o, want 0600", perm)
	}

	raw, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatalf("read raw global settings.json: %v", err)
	}

	if !strings.Contains(string(raw), api.DefaultCommitAttribution) || strings.Contains(string(raw), `\u003c`) {
		t.Fatalf("expected unescaped angle brackets in settings.json, got:\n%s", raw)
	}

	globalCfg, err := workspace.LoadGlobalSettings()
	if err != nil {
		t.Fatalf("LoadGlobalSettings: %v", err)
	}

	if globalCfg.Attribution == nil || !globalCfg.Attribution.IsEnabled() {
		t.Fatalf("expected enabled global attribution, got %+v", globalCfg.Attribution)
	}

	got, err = workspace.LoadEffectiveAttribution(rootDir)
	if err != nil {
		t.Fatalf("LoadEffectiveAttribution (global): %v", err)
	}

	if got.Commit != api.DefaultCommitAttribution || got.PR != api.DefaultPRAttribution {
		t.Fatalf("global effective attribution = %+v, want defaults", got)
	}

	// 3. Project override can disable commit while inheriting global PR.
	projectPath, err := workspace.ProjectSettingsPath(rootDir)
	if err != nil {
		t.Fatalf("ProjectSettingsPath: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(projectPath), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(projectPath, []byte(`{"attribution":{"commit":""}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err = workspace.LoadEffectiveAttribution(rootDir)
	if err != nil {
		t.Fatalf("LoadEffectiveAttribution (project disable commit): %v", err)
	}

	if got.Commit != "" || got.PR != api.DefaultPRAttribution {
		t.Fatalf("project override (disable commit) = %+v, want empty commit and global PR", got)
	}

	// 4. Project override can customize commit and disable PR independently.
	customProject := `{"attribution":{"commit":"Assisted-by: TaskSmith","pr":""}}`
	if err := os.WriteFile(projectPath, []byte(customProject), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err = workspace.LoadEffectiveAttribution(rootDir)
	if err != nil {
		t.Fatalf("LoadEffectiveAttribution (project custom): %v", err)
	}

	if got.Commit != "Assisted-by: TaskSmith" || got.PR != "" {
		t.Fatalf("project override (custom) = %+v, want Assisted-by commit and empty PR", got)
	}

	// 5. Global disable writes explicit empty strings.
	if err := workspace.UpdateGlobalAttribution(api.DisabledAttributionSettings()); err != nil {
		t.Fatalf("UpdateGlobalAttribution (disabled): %v", err)
	}

	globalCfg, err = workspace.LoadGlobalSettings()
	if err != nil {
		t.Fatalf("LoadGlobalSettings (disabled): %v", err)
	}

	if globalCfg.Attribution == nil || globalCfg.Attribution.IsEnabled() {
		t.Fatalf("expected explicitly disabled global attribution, got %+v", globalCfg.Attribution)
	}

	if globalCfg.Attribution.Commit == nil || *globalCfg.Attribution.Commit != "" ||
		globalCfg.Attribution.PR == nil || *globalCfg.Attribution.PR != "" {
		t.Fatalf("expected non-nil empty strings for disabled attribution, got %+v", globalCfg.Attribution)
	}
}

func TestWorkspaceLoadsAttributionAndDegradesOnMalformedSettings(t *testing.T) {
	testutils.SetupXDG(t, "workspace-attribution")
	dir := t.TempDir()

	if err := workspace.UpdateGlobalAttribution(&api.AttributionSettings{
		Commit: new("  Co-Authored-By: Custom Bot <bot@example.com>  "),
		PR:     new("  Custom PR Footer  "),
	}); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
	}

	catAttr := ws.Catalog().Attribution()
	if catAttr.Commit != "Co-Authored-By: Custom Bot <bot@example.com>" || catAttr.PR != "Custom PR Footer" {
		t.Fatalf("Catalog.Attribution() = %+v", catAttr)
	}

	resolved, err := ws.Catalog().ResolveAgent(workspace.AgentNameMain)
	if err != nil {
		t.Fatalf("ResolveAgent: %v", err)
	}

	globals := ws.Catalog().AgentRenderGlobals(resolved)

	attrVal, ok := globals["Attribution"].(workspace.Attribution)
	if !ok || attrVal != catAttr {
		t.Fatalf("AgentRenderGlobals Attribution = %#v, want %+v", globals["Attribution"], catAttr)
	}

	// Live edits to settings.json are reflected immediately by ws.Attribution().
	if err := workspace.UpdateGlobalAttribution(api.DisabledAttributionSettings()); err != nil {
		t.Fatal(err)
	}

	liveAttr := ws.Attribution()
	if liveAttr.Commit != "" || liveAttr.PR != "" {
		t.Fatalf("ws.Attribution() after live update = %+v, want empty", liveAttr)
	}

	// Malformed settings.json must not prevent workspace.Open from succeeding.
	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(globalPath, []byte("{bad-json"), 0o600); err != nil {
		t.Fatal(err)
	}

	wsMalformed, err := workspace.Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("workspace.Open failed on malformed settings.json: %v", err)
	}

	if attr := wsMalformed.Catalog().Attribution(); attr.Commit != "" || attr.PR != "" {
		t.Fatalf("expected disabled fallback on malformed settings.json, got %+v", attr)
	}
}

func TestUpdateGlobalAttributionPreservesCLISettings(t *testing.T) {
	testutils.SetupXDG(t, "settings-preserve-cli")

	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatal(err)
	}

	seed := "{\n  \"cli\": {\n    \"tips\": false\n  },\n  \"extra\": \"keep-me\"\n}\n"
	if err := os.WriteFile(globalPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := workspace.UpdateGlobalAttribution(api.DefaultAttributionSettings()); err != nil {
		t.Fatalf("UpdateGlobalAttribution: %v", err)
	}

	loaded, err := workspace.LoadGlobalSettings()
	if err != nil {
		t.Fatalf("LoadGlobalSettings: %v", err)
	}

	if loaded.CLI == nil || loaded.CLI.TipsEnabled() {
		t.Fatalf("expected cli.tips=false preserved, got %+v", loaded.CLI)
	}

	if loaded.Attribution == nil || !loaded.Attribution.IsEnabled() {
		t.Fatalf("expected enabled attribution, got %+v", loaded.Attribution)
	}

	raw, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}

	content := string(raw)
	if !strings.Contains(content, `"extra": "keep-me"`) {
		t.Fatalf("expected unknown top-level key preserved, got:\n%s", content)
	}

	if !strings.Contains(content, api.DefaultCommitAttribution) || strings.Contains(content, `\u003c`) {
		t.Fatalf("expected unescaped angle brackets in settings.json, got:\n%s", content)
	}
}

func TestSettingsPromptsDefaultDualScopeMergeAndRender(t *testing.T) {
	testutils.SetupXDG(t, "settings-prompts")
	rootDir := t.TempDir()

	// 1. Default without any settings.json enables both mermaid and math.
	got, err := workspace.LoadEffectivePrompts(rootDir)
	if err != nil {
		t.Fatalf("LoadEffectivePrompts (empty): %v", err)
	}

	if !got.FeatureEnabled("mermaid") || !got.FeatureEnabled("math") {
		t.Fatalf("expected mermaid and math enabled by default, got %+v", got.Features)
	}

	if len(got.Append) != 0 {
		t.Fatalf("expected empty append by default, got %+v", got.Append)
	}

	caps := got.RenderCapabilitiesBlock()
	if !strings.HasPrefix(caps, "<output_capabilities>\n- ") ||
		!strings.HasSuffix(caps, "\n</output_capabilities>") ||
		!strings.Contains(caps, "mermaid") ||
		!strings.Contains(caps, "LaTeX math") {
		t.Fatalf("unexpected default capabilities block:\n%s", caps)
	}

	if got.RenderCapabilitiesBlock() != caps {
		t.Fatal("expected deterministic capabilities block rendering")
	}

	if got.RenderAppendBlock() != "" {
		t.Fatalf("expected empty append block by default, got %q", got.RenderAppendBlock())
	}

	// 2. Global disables mermaid while keeping math enabled and adds append + unknown feature.
	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatal(err)
	}

	globalJSON := "{\n" +
		"  \"prompts\": {\n" +
		"    \"features\": {\n" +
		"      \"mermaid\": false,\n" +
		"      \"unknown_future_flag\": true\n" +
		"    },\n" +
		"    \"append\": [\n" +
		"      \"  Prefer concise explanations.  \",\n" +
		"      \"   \",\n" +
		"      \"Use metric units.\"\n" +
		"    ]\n" +
		"  }\n" +
		"}\n"
	if err := os.WriteFile(globalPath, []byte(globalJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err = workspace.LoadEffectivePrompts(rootDir)
	if err != nil {
		t.Fatalf("LoadEffectivePrompts (global): %v", err)
	}

	if got.FeatureEnabled("mermaid") || !got.FeatureEnabled("math") {
		t.Fatalf("expected mermaid=false, math=true, got %+v", got.Features)
	}

	caps = got.RenderCapabilitiesBlock()
	if strings.Contains(caps, "mermaid") || !strings.Contains(caps, "LaTeX math") {
		t.Fatalf("unexpected capabilities block after global disable:\n%s", caps)
	}

	if strings.Contains(caps, "unknown_future_flag") {
		t.Fatalf("unknown feature key leaked into capabilities block:\n%s", caps)
	}

	// 3. Project override re-enables mermaid, disables math, and appends after global.
	projectPath, err := workspace.ProjectSettingsPath(rootDir)
	if err != nil {
		t.Fatalf("ProjectSettingsPath: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(projectPath), 0o755); err != nil {
		t.Fatal(err)
	}

	projectJSON := "{\n" +
		"  \"prompts\": {\n" +
		"    \"features\": {\n" +
		"      \"mermaid\": true,\n" +
		"      \"math\": false\n" +
		"    },\n" +
		"    \"append\": [\n" +
		"      \"\",\n" +
		"      \"Focus on Go 1.27 idioms.\"\n" +
		"    ]\n" +
		"  }\n" +
		"}\n"
	if err := os.WriteFile(projectPath, []byte(projectJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err = workspace.LoadEffectivePrompts(rootDir)
	if err != nil {
		t.Fatalf("LoadEffectivePrompts (project): %v", err)
	}

	if !got.FeatureEnabled("mermaid") || got.FeatureEnabled("math") {
		t.Fatalf("expected mermaid=true, math=false, got %+v", got.Features)
	}

	caps = got.RenderCapabilitiesBlock()
	if !strings.Contains(caps, "mermaid") || strings.Contains(caps, "LaTeX math") {
		t.Fatalf("unexpected capabilities block after project override:\n%s", caps)
	}

	wantAppend := "<user_instructions>\n" +
		"- Prefer concise explanations.\n" +
		"- Use metric units.\n" +
		"- Focus on Go 1.27 idioms.\n" +
		"</user_instructions>"
	if gotAppend := got.RenderAppendBlock(); gotAppend != wantAppend {
		t.Fatalf("RenderAppendBlock() =\n%s\nwant:\n%s", gotAppend, wantAppend)
	}

	// 4. Disabling all features produces an empty capabilities block.
	disableAll := "{\n" +
		"  \"prompts\": {\n" +
		"    \"features\": {\n" +
		"      \"mermaid\": false,\n" +
		"      \"math\": false\n" +
		"    }\n" +
		"  }\n" +
		"}\n"
	if err := os.WriteFile(projectPath, []byte(disableAll), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err = workspace.LoadEffectivePrompts(rootDir)
	if err != nil {
		t.Fatalf("LoadEffectivePrompts (disable all): %v", err)
	}

	if got.RenderCapabilitiesBlock() != "" {
		t.Fatalf("expected empty capabilities block when all disabled, got %q", got.RenderCapabilitiesBlock())
	}
}

func TestUpdateGlobalAttributionPreservesPromptsAndMalformedFallsBack(t *testing.T) {
	testutils.SetupXDG(t, "settings-preserve-prompts")
	dir := t.TempDir()

	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatal(err)
	}

	seed := "{\n" +
		"  \"prompts\": {\n" +
		"    \"features\": {\n" +
		"      \"mermaid\": false\n" +
		"    },\n" +
		"    \"append\": [\n" +
		"      \"Always explain tradeoffs.\"\n" +
		"    ]\n" +
		"  }\n" +
		"}\n"
	if err := os.WriteFile(globalPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := workspace.UpdateGlobalAttribution(api.DefaultAttributionSettings()); err != nil {
		t.Fatalf("UpdateGlobalAttribution: %v", err)
	}

	loaded, err := workspace.LoadGlobalSettings()
	if err != nil {
		t.Fatalf("LoadGlobalSettings: %v", err)
	}

	if loaded.Prompts == nil ||
		loaded.Prompts.Features["mermaid"] ||
		len(loaded.Prompts.Append) != 1 ||
		loaded.Prompts.Append[0] != "Always explain tradeoffs." {
		t.Fatalf("expected prompts preserved across UpdateGlobalAttribution, got %+v", loaded.Prompts)
	}

	cloned := loaded.Prompts.Clone()
	cloned.Features["mermaid"] = true
	cloned.Append[0] = "mutated"

	if loaded.Prompts.Features["mermaid"] || loaded.Prompts.Append[0] != "Always explain tradeoffs." {
		t.Fatal("PromptSettings.Clone did not deep copy fields")
	}

	ws, err := workspace.Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
	}

	if ws.Catalog().Prompts().FeatureEnabled("mermaid") || !ws.Prompts().FeatureEnabled("math") {
		t.Fatalf("expected ws prompts mermaid=false, math=true, got %+v", ws.Prompts())
	}

	// Malformed settings.json must fall back cleanly to DefaultPrompts().
	if err := os.WriteFile(globalPath, []byte("{bad-json"), 0o600); err != nil {
		t.Fatal(err)
	}

	wsMalformed, err := workspace.Open(t.Context(), dir)
	if err != nil {
		t.Fatalf("workspace.Open failed on malformed settings.json: %v", err)
	}

	defPrompts := wsMalformed.Catalog().Prompts()
	if !defPrompts.FeatureEnabled("mermaid") || !defPrompts.FeatureEnabled("math") {
		t.Fatalf("expected DefaultPrompts() fallback on malformed settings.json, got %+v", defPrompts)
	}
}

func TestGetAndUpdateSettingsAtomicPatchAndValidation(t *testing.T) {
	testutils.SetupXDG(t, "settings-api")
	rootDir := t.TempDir()

	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatal(err)
	}

	seed := "{\n" +
		"  \"unknownTop\": {\"nested\": true},\n" +
		"  \"attribution\": {\"extraAttr\": \"keep\"},\n" +
		"  \"cli\": {\"extraCLI\": 42}\n" +
		"}\n"
	if err := os.WriteFile(globalPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Initial GET returns defaults and preserved empty scopes.
	resp, err := workspace.GetSettings(rootDir, nil)
	if err != nil {
		t.Fatalf("GetSettings initial: %v", err)
	}

	if !resp.Effective.CLI.TipsEnabled() || !resp.Defaults.TipsDefault {
		t.Fatalf("expected cli.tips default true, got %+v", resp.Effective.CLI)
	}

	if len(resp.Defaults.PromptFeatures) < 2 {
		t.Fatalf("expected built-in prompt features metadata, got %+v", resp.Defaults.PromptFeatures)
	}

	if !resp.Effective.Prompts.Features["mermaid"] || !resp.Effective.Prompts.Features["math"] {
		t.Fatalf("expected mermaid & math enabled by default, got %+v", resp.Effective.Prompts.Features)
	}

	// 2. Patch global attribution, prompts, and cli.tips.
	falseVal := false
	if err := workspace.UpdateSettings(rootDir, api.UpdateSettingsRequest{
		Scope: api.ScopeGlobal,
		Attribution: &api.AttributionPatch{
			Commit: api.PatchSet("  Co-Authored-By: Bot <bot@example.com>  "),
			PR:     api.PatchSet(api.DefaultPRAttribution),
		},
		Prompts: &api.PromptsPatch{
			Features: map[string]*bool{"mermaid": &falseVal},
			Append:   api.PatchSet([]string{"  Keep functions short.  "}),
		},
		CLI: &api.CLIPatch{
			Tips: api.PatchSet(false),
		},
	}); err != nil {
		t.Fatalf("UpdateSettings global: %v", err)
	}

	rawGlobal, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}

	rawStr := string(rawGlobal)
	if strings.Contains(rawStr, `\u003c`) || !strings.Contains(rawStr, "<bot@example.com>") {
		t.Fatalf("expected unescaped angle brackets in settings.json:\n%s", rawStr)
	}

	if !strings.Contains(rawStr, `"unknownTop"`) ||
		!strings.Contains(rawStr, `"extraAttr"`) ||
		!strings.Contains(rawStr, `"extraCLI"`) {
		t.Fatalf("expected unknown top-level and nested keys preserved:\n%s", rawStr)
	}

	// 3. Patch project scope to disable commit attribution, re-enable mermaid, and add project append.
	trueVal := true
	if err := workspace.UpdateSettings(rootDir, api.UpdateSettingsRequest{
		Scope: api.ScopeProject,
		Attribution: &api.AttributionPatch{
			Commit: api.PatchSet(""),
		},
		Prompts: &api.PromptsPatch{
			Features: map[string]*bool{"mermaid": &trueVal},
			Append:   api.PatchSet([]string{"Use Go 1.27."}),
		},
	}); err != nil {
		t.Fatalf("UpdateSettings project: %v", err)
	}

	resp, err = workspace.GetSettings(rootDir, nil)
	if err != nil {
		t.Fatalf("GetSettings after project patch: %v", err)
	}

	if resp.Effective.Attribution.Commit == nil || *resp.Effective.Attribution.Commit != "" {
		t.Fatalf("expected project explicit disable on commit, got %+v", resp.Effective.Attribution.Commit)
	}

	if resp.Effective.Attribution.PR == nil || *resp.Effective.Attribution.PR != api.DefaultPRAttribution {
		t.Fatalf("expected inherited global PR attribution, got %+v", resp.Effective.Attribution.PR)
	}

	if !resp.Effective.Prompts.Features["mermaid"] || !resp.Effective.Prompts.Features["math"] {
		t.Fatalf("expected mermaid=true, math=true, got %+v", resp.Effective.Prompts.Features)
	}

	wantAppend := []string{"Keep functions short.", "Use Go 1.27."}
	if !slices.Equal(resp.Effective.Prompts.Append, wantAppend) {
		t.Fatalf("effective append = %v, want %v", resp.Effective.Prompts.Append, wantAppend)
	}

	if resp.Effective.CLI.TipsEnabled() {
		t.Fatal("expected effective cli.tips = false")
	}

	// 4. Reset project overrides and verify project settings.json removes empty sections cleanly.
	if err := workspace.UpdateSettings(rootDir, api.UpdateSettingsRequest{
		Scope: api.ScopeProject,
		Attribution: &api.AttributionPatch{
			Commit: api.PatchReset[string](),
		},
		Prompts: &api.PromptsPatch{
			Features: map[string]*bool{"mermaid": nil},
			Append:   api.PatchReset[[]string](),
		},
	}); err != nil {
		t.Fatalf("UpdateSettings project reset: %v", err)
	}

	projectPath, err := workspace.ProjectSettingsPath(rootDir)
	if err != nil {
		t.Fatal(err)
	}

	rawProj, err := os.ReadFile(projectPath)
	if err != nil {
		t.Fatal(err)
	}

	if strings.TrimSpace(string(rawProj)) != "{}" {
		t.Fatalf("expected empty project settings object after resetting all keys, got:\n%s", rawProj)
	}

	resp, err = workspace.GetSettings(rootDir, nil)
	if err != nil {
		t.Fatalf("GetSettings after reset: %v", err)
	}

	if resp.Effective.Attribution.Commit == nil ||
		*resp.Effective.Attribution.Commit != "Co-Authored-By: Bot <bot@example.com>" {
		t.Fatalf("expected commit inherited from global after reset, got %+v", resp.Effective.Attribution.Commit)
	}

	if resp.Effective.Prompts.Features["mermaid"] {
		t.Fatalf(
			"expected mermaid inherited false from global after project reset, got %+v",
			resp.Effective.Prompts.Features,
		)
	}

	// 5. Validation errors map to errs.Invalid.
	badRequests := []struct {
		name string
		req  api.UpdateSettingsRequest
	}{
		{
			name: "unknown scope",
			req:  api.UpdateSettingsRequest{Scope: api.ScopeSession},
		},
		{
			name: "empty scope",
			req:  api.UpdateSettingsRequest{},
		},
		{
			name: "cli on project scope",
			req: api.UpdateSettingsRequest{
				Scope: api.ScopeProject,
				CLI:   &api.CLIPatch{Tips: api.PatchSet(false)},
			},
		},
		{
			name: "unknown prompt feature",
			req: api.UpdateSettingsRequest{
				Scope:   api.ScopeGlobal,
				Prompts: &api.PromptsPatch{Features: map[string]*bool{"bogus": &trueVal}},
			},
		},
		{
			name: "blank append entry",
			req: api.UpdateSettingsRequest{
				Scope:   api.ScopeGlobal,
				Prompts: &api.PromptsPatch{Append: api.PatchSet([]string{"valid", "   "})},
			},
		},
	}

	for _, tc := range badRequests {
		t.Run(tc.name, func(t *testing.T) {
			err := workspace.UpdateSettings(rootDir, tc.req)
			if err == nil || !errs.IsKind(err, errs.Invalid) {
				t.Fatalf("UpdateSettings(%s) err = %v, want errs.Invalid", tc.name, err)
			}
		})
	}
}

func TestUpdateSettingsPatchWireJSONRoundTrip(t *testing.T) {
	raw := `{"scope":"project","attribution":{"commit":null},"prompts":{"features":{"mermaid":null}}}`

	var req api.UpdateSettingsRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	if !req.Attribution.Commit.Set || req.Attribution.Commit.Value != nil {
		t.Fatalf("expected Commit Set=true, Value=nil; got %+v", req.Attribution.Commit)
	}

	if req.Attribution.PR.Set {
		t.Fatalf("expected omitted PR Set=false, got %+v", req.Attribution.PR)
	}

	if v, ok := req.Prompts.Features["mermaid"]; !ok || v != nil {
		t.Fatalf("expected mermaid key present with nil value, got %+v", req.Prompts.Features)
	}

	encoded, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	if strings.Contains(string(encoded), `"pr"`) {
		t.Fatalf("omitted field leaked into JSON: %s", encoded)
	}

	if !strings.Contains(string(encoded), `"commit":null`) {
		t.Fatalf("expected explicit commit:null in JSON: %s", encoded)
	}
}

func TestSettingsShellPrecedenceValidationResetAndRefresh(t *testing.T) {
	testutils.SetupXDG(t, "settings-shell")
	rootDir := t.TempDir()

	// 1. Default without settings.json is "auto".
	resp, err := workspace.GetSettings(rootDir, nil)
	if err != nil {
		t.Fatalf("GetSettings initial: %v", err)
	}

	if resp.Defaults.ShellDefault != api.DefaultShell {
		t.Fatalf("Defaults.ShellDefault = %q, want %q", resp.Defaults.ShellDefault, api.DefaultShell)
	}

	if resp.Effective.Shell == nil ||
		resp.Effective.Shell.Program == nil ||
		*resp.Effective.Shell.Program != api.DefaultShell {
		t.Fatalf("Effective.Shell = %+v, want %q", resp.Effective.Shell, api.DefaultShell)
	}

	// Seed unknown key inside global "shell" object to verify preservation.
	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(globalPath, []byte("{\"shell\":{\"extraShell\":true}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Patch global shell.program and open workspace.
	if err := workspace.UpdateSettings(rootDir, api.UpdateSettingsRequest{
		Scope: api.ScopeGlobal,
		Shell: &api.ShellPatch{Program: api.PatchSet("  PwSh  ")},
	}); err != nil {
		t.Fatalf("UpdateSettings global shell: %v", err)
	}

	rawGlobal, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(rawGlobal), `"extraShell": true`) ||
		!strings.Contains(string(rawGlobal), `"program": "pwsh"`) {
		t.Fatalf("expected nested shell.program and unknown key preserved, got:\n%s", rawGlobal)
	}

	ws, err := workspace.Open(t.Context(), rootDir)
	if err != nil {
		t.Fatalf("workspace.Open: %v", err)
	}

	if got := ws.ShellPreference(); got != "pwsh" {
		t.Fatalf("ws.ShellPreference() = %q, want pwsh", got)
	}

	// 3. Project overrides global, and RefreshSettings propagates to RuntimeEnv & Catalog.
	if err := workspace.UpdateSettings(ws.RootDir(), api.UpdateSettingsRequest{
		Scope: api.ScopeProject,
		Shell: &api.ShellPatch{Program: api.PatchSet("sh")},
	}); err != nil {
		t.Fatalf("UpdateSettings project shell: %v", err)
	}

	ws.RefreshSettings()

	if got := ws.ShellPreference(); got != "sh" {
		t.Fatalf("ws.ShellPreference() after project patch = %q, want sh", got)
	}

	if got := ws.Catalog().RuntimeEnv().ShellFlavor; got != "posix" {
		t.Fatalf("Catalog().RuntimeEnv().ShellFlavor = %q, want posix", got)
	}

	// 4. PatchReset removes project override, prunes empty "shell" object, and inherits global "pwsh".
	if err := workspace.UpdateSettings(ws.RootDir(), api.UpdateSettingsRequest{
		Scope: api.ScopeProject,
		Shell: &api.ShellPatch{Program: api.PatchReset[string]()},
	}); err != nil {
		t.Fatalf("UpdateSettings project shell reset: %v", err)
	}

	projectPath, err := workspace.ProjectSettingsPath(ws.RootDir())
	if err != nil {
		t.Fatal(err)
	}

	rawProj, err := os.ReadFile(projectPath)
	if err != nil {
		t.Fatal(err)
	}

	if strings.TrimSpace(string(rawProj)) != "{}" {
		t.Fatalf("expected empty project settings after resetting shell.program, got:\n%s", rawProj)
	}

	ws.RefreshSettings()

	if got := ws.ShellPreference(); got != "pwsh" {
		t.Fatalf("ws.ShellPreference() after project reset = %q, want pwsh", got)
	}

	// 5. Validation rejects whitespace-only and control chars.
	for _, bad := range []string{"", "   ", "bash\n", "sh\x00"} {
		err := workspace.UpdateSettings(rootDir, api.UpdateSettingsRequest{
			Scope: api.ScopeGlobal,
			Shell: &api.ShellPatch{Program: api.PatchSet(bad)},
		})
		if err == nil || !errs.IsKind(err, errs.Invalid) {
			t.Fatalf("UpdateSettings(shell=%q) err = %v, want errs.Invalid", bad, err)
		}
	}
}

func TestSettingsCLIIconsPersistenceValidationAndPruning(t *testing.T) {
	testutils.SetupXDG(t, "settings-cli-icons")
	rootDir := t.TempDir()

	resp, err := workspace.GetSettings(rootDir, nil)
	if err != nil {
		t.Fatalf("GetSettings initial: %v", err)
	}

	if resp.Defaults.IconsDefault != api.DefaultIconsMode {
		t.Fatalf("Defaults.IconsDefault = %q, want %q", resp.Defaults.IconsDefault, api.DefaultIconsMode)
	}

	if resp.Effective.CLI.IconsMode() != api.DefaultIconsMode {
		t.Fatalf("Effective.CLI.IconsMode() = %q, want %q", resp.Effective.CLI.IconsMode(), api.DefaultIconsMode)
	}

	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatal(err)
	}

	seed := "{\n  \"cli\": {\n    \"tips\": false,\n    \"extraCLI\": \"keep\"\n  }\n}\n"
	if err := os.WriteFile(globalPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := workspace.UpdateSettings(rootDir, api.UpdateSettingsRequest{
		Scope: api.ScopeGlobal,
		CLI:   &api.CLIPatch{Icons: api.PatchSet("  UNICODE  ")},
	}); err != nil {
		t.Fatalf("UpdateSettings cli.icons: %v", err)
	}

	resp, err = workspace.GetSettings(rootDir, nil)
	if err != nil {
		t.Fatalf("GetSettings after patch: %v", err)
	}

	if resp.Effective.CLI.IconsMode() != string(api.IconModeUnicode) {
		t.Fatalf("Effective.CLI.IconsMode() = %q, want unicode", resp.Effective.CLI.IconsMode())
	}

	if resp.Effective.CLI.TipsEnabled() {
		t.Fatal("expected sibling cli.tips=false preserved")
	}

	raw, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}

	content := string(raw)
	if !strings.Contains(content, `"icons": "unicode"`) ||
		!strings.Contains(content, `"tips": false`) ||
		!strings.Contains(content, `"extraCLI": "keep"`) {
		t.Fatalf("unexpected settings.json after cli.icons patch:\n%s", content)
	}

	// Reset cli.icons removes only "icons" while keeping sibling "tips" and "extraCLI".
	if err := workspace.UpdateSettings(rootDir, api.UpdateSettingsRequest{
		Scope: api.ScopeGlobal,
		CLI:   &api.CLIPatch{Icons: api.PatchReset[string]()},
	}); err != nil {
		t.Fatalf("UpdateSettings cli.icons reset: %v", err)
	}

	raw, err = os.ReadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}

	content = string(raw)
	if strings.Contains(content, `"icons"`) || !strings.Contains(content, `"tips": false`) {
		t.Fatalf("expected cli.icons pruned and sibling preserved:\n%s", content)
	}

	// Invalid values and project-scope patches are rejected with errs.Invalid.
	for _, bad := range []string{"", "bogus", "emoji"} {
		err := workspace.UpdateSettings(rootDir, api.UpdateSettingsRequest{
			Scope: api.ScopeGlobal,
			CLI:   &api.CLIPatch{Icons: api.PatchSet(bad)},
		})
		if err == nil || !errs.IsKind(err, errs.Invalid) {
			t.Fatalf("UpdateSettings(cli.icons=%q) err = %v, want errs.Invalid", bad, err)
		}
	}

	err = workspace.UpdateSettings(rootDir, api.UpdateSettingsRequest{
		Scope: api.ScopeProject,
		CLI:   &api.CLIPatch{Icons: api.PatchSet("ascii")},
	})
	if err == nil || !errs.IsKind(err, errs.Invalid) {
		t.Fatalf("UpdateSettings(project cli.icons) err = %v, want errs.Invalid", err)
	}
}

func TestSettingsCLIBellPersistenceValidationAndPruning(t *testing.T) {
	testutils.SetupXDG(t, "settings-cli-bell")

	rootDir := t.TempDir()

	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatal(err)
	}

	seed := `{"cli":{"tips":false,"extraCLI":1}}` + "\n"
	if err := os.WriteFile(globalPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := workspace.UpdateSettings(rootDir, api.UpdateSettingsRequest{
		Scope: api.ScopeGlobal,
		CLI:   &api.CLIPatch{Bell: api.PatchSet("ALWAYS")},
	}); err != nil {
		t.Fatalf("UpdateSettings cli.bell: %v", err)
	}

	resp, err := workspace.GetSettings(rootDir, nil)
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}

	if resp.Effective.CLI.BellMode() != string(api.BellModeAlways) {
		t.Fatalf("effective cli.bell = %q, want always", resp.Effective.CLI.BellMode())
	}

	if resp.Defaults.BellDefault != api.DefaultBellMode {
		t.Fatalf("defaults.bell_default = %q, want %q", resp.Defaults.BellDefault, api.DefaultBellMode)
	}

	raw, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}

	content := string(raw)
	if !strings.Contains(content, `"bell": "always"`) ||
		!strings.Contains(content, `"tips": false`) ||
		!strings.Contains(content, `"extraCLI": 1`) {
		t.Fatalf("unexpected settings.json after cli.bell patch:\n%s", content)
	}

	// Reset cli.bell removes only "bell" while preserving sibling keys.
	if err := workspace.UpdateSettings(rootDir, api.UpdateSettingsRequest{
		Scope: api.ScopeGlobal,
		CLI:   &api.CLIPatch{Bell: api.PatchReset[string]()},
	}); err != nil {
		t.Fatalf("UpdateSettings cli.bell reset: %v", err)
	}

	raw, err = os.ReadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}

	content = string(raw)
	if strings.Contains(content, `"bell"`) || !strings.Contains(content, `"tips": false`) {
		t.Fatalf("expected cli.bell pruned and sibling preserved:\n%s", content)
	}

	// Invalid values and project-scope patches are rejected.
	for _, bad := range []string{"", "bogus", "loud"} {
		err := workspace.UpdateSettings(rootDir, api.UpdateSettingsRequest{
			Scope: api.ScopeGlobal,
			CLI:   &api.CLIPatch{Bell: api.PatchSet(bad)},
		})
		if err == nil || !errs.IsKind(err, errs.Invalid) {
			t.Fatalf("UpdateSettings(cli.bell=%q) err = %v, want errs.Invalid", bad, err)
		}
	}

	err = workspace.UpdateSettings(rootDir, api.UpdateSettingsRequest{
		Scope: api.ScopeProject,
		CLI:   &api.CLIPatch{Bell: api.PatchSet("off")},
	})
	if err == nil || !errs.IsKind(err, errs.Invalid) {
		t.Fatalf("UpdateSettings(project cli.bell) err = %v, want errs.Invalid", err)
	}
}

func TestSettingsCLICopyOnSelectPatchAndReset(t *testing.T) {
	testutils.SetupXDG(t, "settings-cli-copy-on-select")
	rootDir := t.TempDir()

	resp, err := workspace.GetSettings(rootDir, nil)
	if err != nil {
		t.Fatalf("GetSettings default: %v", err)
	}

	if !resp.Defaults.CopyOnSelectDefault {
		t.Fatal("expected defaults.copy_on_select_default to be true")
	}

	if !resp.Effective.CLI.CopyOnSelectEnabled() {
		t.Fatal("expected effective cli.copy_on_select default to be true")
	}

	globalPath, err := workspace.GlobalSettingsPath()
	if err != nil {
		t.Fatalf("GlobalSettingsPath: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(globalPath, []byte(`{"cli":{"tips":false,"extraCLI":1}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := workspace.UpdateSettings(rootDir, api.UpdateSettingsRequest{
		Scope: api.ScopeGlobal,
		CLI:   &api.CLIPatch{CopyOnSelect: api.PatchSet(false)},
	}); err != nil {
		t.Fatalf("UpdateSettings cli.copy_on_select=false: %v", err)
	}

	resp, err = workspace.GetSettings(rootDir, nil)
	if err != nil {
		t.Fatalf("GetSettings after patch: %v", err)
	}

	if resp.Effective.CLI.CopyOnSelectEnabled() {
		t.Fatal("expected effective cli.copy_on_select to be false after patch")
	}

	raw, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}

	content := string(raw)
	if !strings.Contains(content, `"copy_on_select": false`) ||
		!strings.Contains(content, `"tips": false`) ||
		!strings.Contains(content, `"extraCLI": 1`) {
		t.Fatalf("unexpected settings.json after cli.copy_on_select patch:\n%s", content)
	}

	if err := workspace.UpdateSettings(rootDir, api.UpdateSettingsRequest{
		Scope: api.ScopeGlobal,
		CLI:   &api.CLIPatch{CopyOnSelect: api.PatchReset[bool]()},
	}); err != nil {
		t.Fatalf("UpdateSettings cli.copy_on_select reset: %v", err)
	}

	raw, err = os.ReadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}

	content = string(raw)
	if strings.Contains(content, `"copy_on_select"`) || !strings.Contains(content, `"tips": false`) {
		t.Fatalf("expected cli.copy_on_select pruned and sibling preserved:\n%s", content)
	}

	err = workspace.UpdateSettings(rootDir, api.UpdateSettingsRequest{
		Scope: api.ScopeProject,
		CLI:   &api.CLIPatch{CopyOnSelect: api.PatchSet(false)},
	})
	if err == nil || !errs.IsKind(err, errs.Invalid) {
		t.Fatalf("UpdateSettings(project cli.copy_on_select) err = %v, want errs.Invalid", err)
	}
}
