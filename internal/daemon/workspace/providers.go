package workspace

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/env"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/hash"
	"github.com/masterkeysrd/tasksmith/internal/core/netutils"
	"github.com/masterkeysrd/tasksmith/internal/core/xdg"
	"github.com/masterkeysrd/warp"
)

// ErrProviderReadOnly marks a patch attempt against a provider whose manifest
// is not writable on disk (built-in or embedded resources).
var ErrProviderReadOnly = errors.New("workspace: provider manifest is read-only")

// ErrProviderNotFound marks operations naming a provider the workspace does not
// declare in any tier.
var ErrProviderNotFound = errs.E(errs.NotFound, "workspace: provider not found")

// ProviderModelEdit is one model entry written into a provider manifest.
type ProviderModelEdit struct {
	ID      string
	Name    string
	Label   string
	Aliases []string
	Context int
	Output  int
	// Catalog seeds a new model with metadata from its provider.
	Catalog *warp.ProviderModel
}

// ProviderRecord is one provider name as the workspace resolves it across
// tiers: the winning (highest-priority) manifest, whether it is enabled, and
// whether it shadows or is shadowed by another tier.
type ProviderRecord struct {
	Name             string
	Def              *warp.ModelProvider // winning manifest definition
	Namespace        string              // winning manifest namespace
	Path             string              // winning manifest file path ("" for embedded)
	Enabled          bool                // spec.enabled on the winner (true when omitted)
	Shadowed         bool                // winner overrides a lower-tier same-name manifest
	InheritedEnabled bool                // spec.enabled on the shadowed lower-tier winner
	InheritedPath    string              // file path of the shadowed lower-tier winner ("" when unknown)
	Writable         bool                // winner manifest may be patched in place
	Overridable      bool                // winner lives in the user tier (a workspace shadow can mute it)
	Inherited        []string            // namespaces of lower-priority same-name manifests
}

// providerManifestDir returns the workspace-tier providers directory, where
// shadow overrides and workspace-scoped creations land.
func providerManifestDir(rootDir string) string {
	return filepath.Join(rootDir, warp.DefaultAgentsDir, "providers")
}

func validManifestName(name string) bool {
	return name != "" && name != "." && !strings.Contains(name, "..") && !strings.ContainsAny(name, "/\\\x00")
}

func writableProviderNamespace(ns string) bool {
	switch strings.ToLower(strings.TrimSpace(ns)) {
	case warp.NamespaceUser, warp.NamespaceWorkspace, warp.NamespaceLocal:
		return true
	default:
		return false
	}
}

// providerTierPriority ranks one manifest tier for the current project scope.
// The active project slug outranks every standard namespace (WARP's scoped
// resolution gives it 200), then workspace > user > system.
func providerTierPriority(cat *Catalog, ns string) int {
	if proj := cat.Project(); proj != nil && ns == proj.Name {
		return 200
	}

	return warp.NamespacePriority(ns)
}

// providerRecords groups every ModelProvider resource visible in the current
// project scope — including disabled and shadowed tiers — by metadata name and
// resolves the winning manifest for each name by scoped namespace priority.
// WARP's own effective listing filters disabled manifests *after*
// deduplication, so the browser needs the raw tiers to tell "disabled" apart
// from "shadowed".
func (w *Workspace) providerRecords() []ProviderRecord {
	cat := w.Catalog()

	resolver := cat.Resolver()
	if resolver == nil {
		return nil
	}

	byName := make(map[string][]*warp.ModelProvider)

	for _, res := range resolver.ListResources(warp.QueryOptions{
		Kinds:           []warp.Kind{warp.KindModelProvider},
		IncludeDisabled: true,
	}) {
		mp, ok := res.(*warp.ModelProvider)
		if !ok {
			continue
		}

		name := strings.TrimSpace(mp.Metadata.Name)
		if validManifestName(name) {
			byName[name] = append(byName[name], mp)
		}
	}

	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	slices.Sort(names)

	userDirs := xdg.UserResourceDirs()

	records := make([]ProviderRecord, 0, len(names))
	for _, name := range names {
		tiers := byName[name]
		slices.SortFunc(tiers, func(a, b *warp.ModelProvider) int {
			return cmp.Compare(providerTierPriority(cat, b.Namespace), providerTierPriority(cat, a.Namespace))
		})
		winner := tiers[0]
		path := strings.TrimSpace(winner.GetPath())
		ns := cat.ScopeNamespace(winner.BaseResource)

		var inherited []string
		inheritedEnabled := false
		inheritedPath := ""

		if len(tiers) > 1 {
			for _, t := range tiers[1:] {
				inherited = append(inherited, cat.ScopeNamespace(t.BaseResource))
			}
			inheritedEnabled = tiers[1].Spec.IsEnabled()
			inheritedPath = strings.TrimSpace(tiers[1].GetPath())
		}

		writable := writableProviderNamespace(ns) && path != ""
		if ns == warp.NamespaceUser {
			writable = false

			for _, dir := range userDirs {
				if fsutils.IsConfinedInsideDir(path, dir) {
					writable = true
					break
				}
			}
		} else if writable {
			writable = fsutils.IsConfinedInsideDir(path, w.RootDir())
		}

		if writable {
			if info, err := os.Stat(path); err != nil || info.IsDir() {
				writable = false
			}
		}

		records = append(records, ProviderRecord{
			Name:             name,
			Def:              winner,
			Namespace:        ns,
			Path:             path,
			Enabled:          winner.Spec.IsEnabled(),
			Shadowed:         len(inherited) > 0 && writableProviderNamespace(ns),
			InheritedEnabled: inheritedEnabled,
			InheritedPath:    inheritedPath,
			Writable:         writable,
			Overridable:      strings.EqualFold(strings.TrimSpace(ns), warp.NamespaceUser),
			Inherited:        inherited,
		})
	}

	return records
}

// ProviderRecords returns every configured provider grouped across tiers,
// including disabled and shadowed ones the effective listing hides.
func (w *Workspace) ProviderRecords() []ProviderRecord {
	return w.providerRecords()
}

// ProviderRecord resolves one provider name across tiers.
func (w *Workspace) ProviderRecord(name string) (ProviderRecord, bool) {
	name = strings.TrimSpace(name)
	for _, rec := range w.providerRecords() {
		if rec.Name == name {
			return rec, true
		}
	}

	return ProviderRecord{}, false
}

// loadProviderManifest re-reads the manifest file backing rec so patches apply
// to the on-disk truth rather than a possibly stale registry copy.
func loadProviderManifest(rec ProviderRecord) (*warp.ModelProvider, error) {
	data, err := os.ReadFile(rec.Path)
	if err != nil {
		return nil, fmt.Errorf("workspace: read provider manifest %s: %w", rec.Path, err)
	}

	res, err := warp.Parse(rec.Path, string(data))
	if err != nil {
		return nil, fmt.Errorf("workspace: parse provider manifest %s: %w", rec.Path, err)
	}

	mp, ok := res.Resource.(*warp.ModelProvider)
	if !ok {
		return nil, fmt.Errorf("workspace: %s is not a ModelProvider manifest", rec.Path)
	}

	return mp, nil
}

// writeProviderManifest serializes mp through warp.Format and writes it
// atomically, preserving the file's existing mode. The edited document is
// re-parsed before writing so a caller never reports a patch that leaves an
// unparseable manifest behind.
func writeProviderManifest(path string, mp *warp.ModelProvider) error {
	data, err := formatProviderManifest(path, mp)
	if err != nil {
		return err
	}

	mode := os.FileMode(0o644)
	if info, statErr := os.Stat(path); statErr == nil {
		mode = info.Mode().Perm()
	}

	if err := fsutils.WriteFileAtomic(path, data, mode); err != nil {
		return fmt.Errorf("workspace: write provider manifest %s: %w", path, err)
	}

	return nil
}

func formatProviderManifest(path string, mp *warp.ModelProvider) ([]byte, error) {
	data, err := warp.Format(mp)
	if err != nil {
		return nil, fmt.Errorf("workspace: format provider manifest: %w", err)
	}

	if _, err := warp.Parse(path, string(data)); err != nil {
		return nil, fmt.Errorf("workspace: edited provider manifest %s no longer parses: %w", path, err)
	}

	if err := validateProviderSpec(mp); err != nil {
		return nil, err
	}

	return data, nil
}

// validateProviderSpec mirrors WARP's per-provider alias rules (empty,
// reserved, duplicate, or colliding aliases) so /providers never writes a
// manifest that would surface a validation warning on the next load.
func validateProviderSpec(mp *warp.ModelProvider) error {
	seenAliases := make(map[string]string)
	idsAndNames := make(map[string]string)

	for _, m := range mp.Spec.Models {
		if m.ID != "" {
			idsAndNames[m.ID] = m.ID
			if m.Name != "" {
				idsAndNames[m.Name] = m.ID
			}
		}
	}

	for _, m := range mp.Spec.Models {
		if strings.TrimSpace(m.ID) == "" {
			return fmt.Errorf("workspace: provider %s declares a model without an id", mp.Metadata.Name)
		}

		for _, a := range m.Aliases {
			norm := strings.TrimSpace(strings.TrimPrefix(a, "@"))
			if norm == "" {
				return fmt.Errorf("workspace: provider %s model %q declares an empty alias", mp.Metadata.Name, m.ID)
			}

			if strings.EqualFold(norm, "inherit") {
				return fmt.Errorf(
					"workspace: provider %s model %q declares reserved alias %q",
					mp.Metadata.Name,
					m.ID,
					a,
				)
			}

			if existing, dup := seenAliases[norm]; dup {
				return fmt.Errorf(
					"workspace: provider %s declares duplicate alias %q on models %q and %q",
					mp.Metadata.Name,
					a,
					existing,
					m.ID,
				)
			}

			seenAliases[norm] = m.ID
			if colliding, clash := idsAndNames[norm]; clash && colliding != m.ID {
				return fmt.Errorf(
					"workspace: provider %s alias %q on model %q collides with model %q",
					mp.Metadata.Name,
					a,
					m.ID,
					colliding,
				)
			}
		}
	}

	return nil
}

// isMuteOnlyShadow reports whether mp carries nothing but the enable flag (plus
// the kind/name/type needed to parse): the exact shape writeProviderShadow
// authors to mute an inherited provider locally. A full workspace override —
// custom endpoint, auth, headers, config, defaults, or models — is user content
// and must never be deleted to re-enable a provider.
func isMuteOnlyShadow(mp *warp.ModelProvider) bool {
	if mp == nil {
		return false
	}
	spec := mp.Spec

	return strings.TrimSpace(spec.Endpoint) == "" && spec.Auth == nil &&
		len(spec.Headers) == 0 && len(spec.Config) == 0 &&
		spec.DefaultModels == nil && len(spec.Models) == 0
}

// SetProviderEnabled patches spec.enabled for the named provider.
//
// Disabling a provider that lives outside the workspace tier (typically the
// user tier) writes a workspace-tier shadow manifest carrying only the disable
// flag, so the inherited endpoint, auth, aliases, and models stay intact and
// the mute is scoped to this repository. Re-enabling drops that mute-only
// shadow when the inherited manifest is already enabled (clean restore), and
// promotes the inherited definition into a full workspace override when the
// inherited manifest is itself disabled. A full workspace override is only ever
// edited in place — never deleted.
func (w *Workspace) SetProviderEnabled(name string, enabled bool) error {
	rec, ok := w.ProviderRecord(name)
	if !ok {
		return fmt.Errorf("%w: %s", ErrProviderNotFound, name)
	}

	if rec.Enabled == enabled {
		return nil
	}

	if enabled && rec.Shadowed && rec.Writable {
		shadow, err := loadProviderManifest(rec)
		if err != nil {
			return err
		}

		if !isMuteOnlyShadow(shadow) {
			// A real workspace override: clear the flag where it stands.
			shadow.Spec.Enabled = nil
			return writeProviderManifest(rec.Path, shadow)
		}

		if rec.InheritedEnabled {
			if err := os.Remove(rec.Path); err != nil {
				return fmt.Errorf("workspace: remove provider shadow %s: %w", rec.Path, err)
			}

			return nil
		}
		// The inherited manifest is itself disabled, and a shadow can only
		// mute, never un-mute it: promote the inherited definition into a full
		// workspace override that carries an explicit enable.
		return w.promoteInheritedProvider(rec)
	}

	if rec.Writable && !rec.Overridable {
		mp, err := loadProviderManifest(rec)
		if err != nil {
			return err
		}
		mp.Spec.Enabled = enabledPtr(enabled)

		return writeProviderManifest(rec.Path, mp)
	}

	if enabled {
		// A global provider disabled in its own manifest is re-enabled there
		// directly: a workspace shadow could only mute, never un-mute globally.
		if rec.Writable {
			mp, err := loadProviderManifest(rec)
			if err != nil {
				return err
			}
			mp.Spec.Enabled = nil

			return writeProviderManifest(rec.Path, mp)
		}

		return fmt.Errorf("%w: provider %s has no manifest file to enable", ErrProviderReadOnly, name)
	}

	if rec.Def == nil {
		return fmt.Errorf("%w: provider %s has no definition to disable", ErrProviderNotFound, name)
	}

	if !writableProviderNamespace(rec.Namespace) {
		return fmt.Errorf(
			"%w: provider %s is built-in and cannot be disabled from the workspace",
			ErrProviderReadOnly,
			name,
		)
	}
	// Muting a global provider locally: author the workspace shadow rather than
	// editing the user manifest, which every other repository inherits.
	return w.writeProviderShadow(rec.Name, false)
}

func enabledPtr(enabled bool) *bool {
	if enabled {
		return nil
	}
	off := false

	return &off
}

// writeProviderShadow creates (or patches) the workspace-tier shadow manifest
// for an inherited provider, carrying only the enable flag.
func (w *Workspace) writeProviderShadow(name string, enabled bool) error {
	if !validManifestName(name) {
		return fmt.Errorf("workspace: invalid provider name %q", name)
	}

	dir := providerManifestDir(w.RootDir())
	if !fsutils.IsConfinedInsideDir(dir, w.RootDir()) {
		return errors.New("workspace: providers directory escapes workspace")
	}

	path := filepath.Join(dir, name+".provider.yaml")
	if !fsutils.IsConfinedInsideDir(path, w.RootDir()) {
		return errors.New("workspace: provider shadow escapes workspace")
	}

	var mp *warp.ModelProvider

	if data, err := os.ReadFile(path); err == nil {
		res, parseErr := warp.Parse(path, string(data))
		if parseErr != nil {
			return fmt.Errorf("workspace: parse provider shadow %s: %w", path, parseErr)
		}

		var ok bool
		if mp, ok = res.Resource.(*warp.ModelProvider); !ok {
			return fmt.Errorf("workspace: %s is not a ModelProvider manifest", path)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("workspace: read provider shadow %s: %w", path, err)
	}

	if mp == nil {
		rec, found := w.ProviderRecord(name)
		if !found || rec.Def == nil {
			return fmt.Errorf("%w: %s", ErrProviderNotFound, name)
		}
		mp = &warp.ModelProvider{
			APIVersion: warp.APIVersion,
			Kind:       warp.KindModelProvider,
			Metadata:   warp.Metadata{Name: name},
			Spec:       warp.ModelProviderSpec{Type: rec.Def.Spec.Type},
		}
	}
	mp.Spec.Enabled = enabledPtr(enabled)

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("workspace: create providers directory: %w", err)
	}

	return writeProviderManifest(path, mp)
}

// promoteInheritedProvider replaces a mute-only workspace shadow with a full
// copy of the inherited manifest that carries an explicit enable, so
// re-enabling a provider whose global manifest is disabled yields a working
// workspace-scoped provider instead of an empty stub.
func (w *Workspace) promoteInheritedProvider(rec ProviderRecord) error {
	if rec.InheritedPath == "" {
		return fmt.Errorf("%w: provider %s has no writable inherited manifest to enable", ErrProviderReadOnly, rec.Name)
	}

	data, err := os.ReadFile(rec.InheritedPath)
	if err != nil {
		return fmt.Errorf("workspace: read inherited provider manifest %s: %w", rec.InheritedPath, err)
	}

	res, err := warp.Parse(rec.InheritedPath, string(data))
	if err != nil {
		return fmt.Errorf("workspace: parse inherited provider manifest %s: %w", rec.InheritedPath, err)
	}

	inherited, ok := res.Resource.(*warp.ModelProvider)
	if !ok {
		return fmt.Errorf("workspace: %s is not a ModelProvider manifest", rec.InheritedPath)
	}
	promoted := inherited.DeepCopy()
	promoted.APIVersion = warp.APIVersion
	promoted.Kind = warp.KindModelProvider
	promoted.Metadata.Name = rec.Name
	promoted.Namespace = ""
	promoted.Path = ""
	promoted.Directory = ""
	promoted.Spec.Enabled = nil

	dir := providerManifestDir(w.RootDir())
	if !fsutils.IsConfinedInsideDir(dir, w.RootDir()) {
		return errors.New("workspace: providers directory escapes workspace")
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("workspace: create providers directory: %w", err)
	}

	return writeProviderManifest(filepath.Join(dir, rec.Name+".provider.yaml"), promoted)
}

// UpdateProviderModels replaces spec.models (and optionally the completion
// default) on the manifest owning the named provider. Edits to a model that is
// already declared are applied onto a deep copy of its existing entry, so
// capabilities, cost tiers, and dimension limits the editor does not surface
// survive a model add/remove or default change. Only the completion default is
// touched by defaultSet, and a completion pointing at a removed model is
// cleared instead of left dangling.
func (w *Workspace) UpdateProviderModels(
	name string,
	models []ProviderModelEdit,
	defaultModel string,
	defaultSet bool,
) error {
	rec, ok := w.ProviderRecord(name)
	if !ok {
		return fmt.Errorf("%w: %s", ErrProviderNotFound, name)
	}

	if !rec.Writable {
		return fmt.Errorf("%w: provider %s manifest is not writable", ErrProviderReadOnly, name)
	}

	mp, err := loadProviderManifest(rec)
	if err != nil {
		return err
	}

	// Resolve the default roles against the pre-edit model list so removals
	// can be detected precisely.
	prevCompletion, prevCompletionFound := "", false
	prevDecision, prevDecisionFound := "", false
	prevEmbedding, prevEmbeddingFound := "", false

	if dm := mp.Spec.DefaultModels; dm != nil {
		if ref := dm.ForRole(warp.ModelRoleCompletion); ref != "" {
			prevCompletion, prevCompletionFound = resolveProviderModelRef(mp, ref)
		}

		if ref := dm.ForRole(warp.ModelRoleDecision); ref != "" {
			prevDecision, prevDecisionFound = resolveProviderModelRef(mp, ref)
		}

		if ref := dm.ForRole(warp.ModelRoleEmbedding); ref != "" {
			prevEmbedding, prevEmbeddingFound = resolveProviderModelRef(mp, ref)
		}
	}

	existing := make(map[string]*warp.ProviderModel, len(mp.Spec.Models))
	for i := range mp.Spec.Models {
		if id := strings.TrimSpace(mp.Spec.Models[i].ID); id != "" {
			existing[id] = &mp.Spec.Models[i]
		}
	}

	seen := make(map[string]bool, len(models))

	edited := make([]warp.ProviderModel, 0, len(models))
	for _, m := range models {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			return errors.New("workspace: model id must not be empty")
		}

		if seen[id] {
			return fmt.Errorf("workspace: duplicate model id %q for provider %s", id, name)
		}
		seen[id] = true

		pm := warp.ProviderModel{}
		if cur, declared := existing[id]; declared {
			pm = *cur.DeepCopy()
		} else if m.Catalog != nil {
			pm = *m.Catalog.DeepCopy()
		}
		pm.ID = id

		pm.Name = cmp.Or(strings.TrimSpace(m.Name), id)
		if m.Catalog != nil && existing[id] == nil {
			if pm.Name == id {
				pm.Name = cmp.Or(m.Catalog.Name, id)
			}
			pm.Label = cmp.Or(strings.TrimSpace(m.Label), pm.Label)
		} else {
			pm.Label = strings.TrimSpace(m.Label)
		}

		pm.Aliases = normalizeAliasList(m.Aliases)
		if m.Context > 0 || m.Output > 0 {
			if m.Context > 0 {
				pm.Limits.Context = m.Context
			}

			if m.Output > 0 {
				pm.Limits.Output = m.Output
			}
		}
		edited = append(edited, pm)
	}
	mp.Spec.Models = edited

	if defaultSet {
		if strings.TrimSpace(defaultModel) == "" {
			clearCompletionDefault(mp)
		} else {
			if mp.Spec.DefaultModels == nil {
				mp.Spec.DefaultModels = &warp.ModelDefaults{}
			}
			mp.Spec.DefaultModels.Completion = strings.TrimSpace(defaultModel)
		}
	} else if prevCompletionFound && !seen[prevCompletion] {
		// A staged removal of the current default must not leave a dangling
		// completion reference behind even when defaultSet was not sent.
		clearCompletionDefault(mp)
	}
	// Staged removals of the other default roles must not leave dangling
	// references either.
	if mp.Spec.DefaultModels != nil {
		if prevDecisionFound && !seen[prevDecision] {
			mp.Spec.DefaultModels.Decision = ""
		}

		if prevEmbeddingFound && !seen[prevEmbedding] {
			mp.Spec.DefaultModels.Embedding = ""
		}

		if *mp.Spec.DefaultModels == (warp.ModelDefaults{}) {
			mp.Spec.DefaultModels = nil
		}
	}

	return writeProviderManifest(rec.Path, mp)
}

// clearCompletionDefault drops spec.defaultModels.completion, removing the
// whole defaults block once no role references a model anymore.
func clearCompletionDefault(mp *warp.ModelProvider) {
	if mp.Spec.DefaultModels == nil {
		return
	}

	mp.Spec.DefaultModels.Completion = ""
	if *mp.Spec.DefaultModels == (warp.ModelDefaults{}) {
		mp.Spec.DefaultModels = nil
	}
}

// AssignModelAliases saves the exact alias set the target model should own.
// Every alias in the set is first stripped from any other model across all
// writable provider manifests (the atomic move that keeps bare aliases 1-to-1),
// then written onto the target model. "default" is owned by the manifest's
// spec.defaultModels.completion rather than the aliases list, so defaultHere
// routes it there. All touched manifests are validated before any file is
// written, so a rejected save leaves no partial edit behind.
func (w *Workspace) AssignModelAliases(providerName, modelID string, aliases []string, defaultHere bool) error {
	return w.assignModelAliases(providerName, modelID, aliases, defaultHere, fsutils.WriteFileAtomic)
}

type manifestWriter func(string, []byte, os.FileMode) error

func (w *Workspace) assignModelAliases(
	providerName, modelID string,
	aliases []string,
	defaultHere bool,
	write manifestWriter,
) error {
	providerName = strings.TrimSpace(providerName)
	modelID = strings.TrimSpace(modelID)

	rec, ok := w.ProviderRecord(providerName)
	if !ok {
		return fmt.Errorf("%w: %s", ErrProviderNotFound, providerName)
	}

	if !rec.Writable {
		return fmt.Errorf("%w: provider %s manifest is not writable", ErrProviderReadOnly, providerName)
	}

	wanted := normalizeAliasList(aliases)
	for _, a := range wanted {
		if strings.EqualFold(a, "inherit") {
			return errors.New("workspace: @inherit is reserved and cannot be assigned")
		}
	}

	target, err := loadProviderManifest(rec)
	if err != nil {
		return err
	}
	targetIdx := -1

	for i := range target.Spec.Models {
		if target.Spec.Models[i].ID == modelID {
			targetIdx = i
			break
		}
	}

	if targetIdx < 0 {
		return fmt.Errorf("workspace: provider %s has no model %q", providerName, modelID)
	}

	var writes []manifestReplacement

	for _, other := range w.providerRecords() {
		if !other.Writable || other.Name == providerName {
			continue
		}

		otherMP, loadErr := loadProviderManifest(other)
		if loadErr != nil {
			return loadErr
		}
		changed := false

		for i := range otherMP.Spec.Models {
			before := len(otherMP.Spec.Models[i].Aliases)
			otherMP.Spec.Models[i].Aliases = removeAliases(otherMP.Spec.Models[i].Aliases, wanted)
			changed = changed || len(otherMP.Spec.Models[i].Aliases) != before
		}

		if changed {
			writes = append(writes, manifestReplacement{path: other.Path, mp: otherMP})
		}
	}

	for i := range target.Spec.Models {
		if i == targetIdx {
			continue
		}
		target.Spec.Models[i].Aliases = removeAliases(target.Spec.Models[i].Aliases, wanted)
	}
	target.Spec.Models[targetIdx].Aliases = slices.Clone(wanted)

	if defaultHere {
		if target.Spec.DefaultModels == nil {
			target.Spec.DefaultModels = &warp.ModelDefaults{}
		}
		target.Spec.DefaultModels.Completion = modelID
	} else if target.Spec.DefaultModels != nil && target.Spec.DefaultModels.Completion == modelID {
		clearCompletionDefault(target)
	}

	writes = append(writes, manifestReplacement{path: rec.Path, mp: target})

	return commitManifestReplacements(writes, write)
}

type manifestReplacement struct {
	path           string
	mp             *warp.ModelProvider
	data, original []byte
	mode           os.FileMode
	existed        bool
}

func commitManifestReplacements(writes []manifestReplacement, write manifestWriter) error {
	for i := range writes {
		w := &writes[i]
		var err error

		w.data, err = formatProviderManifest(w.path, w.mp)
		if err != nil {
			return err
		}

		info, err := os.Stat(w.path)
		if errors.Is(err, os.ErrNotExist) {
			w.mode = 0o644
			continue
		}

		if err != nil {
			return err
		}
		w.mode = info.Mode().Perm()
		w.existed = true

		w.original, err = os.ReadFile(w.path)
		if err != nil {
			return err
		}
	}

	for i, w := range writes {
		if err := write(w.path, w.data, w.mode); err != nil {
			failure := fmt.Errorf("workspace: write provider manifest %s: %w", w.path, err)

			for _, prev := range slices.Backward(writes[:i]) {
				var restoreErr error
				if prev.existed {
					restoreErr = write(prev.path, prev.original, prev.mode)
				} else {
					restoreErr = os.Remove(prev.path)
				}

				if restoreErr != nil {
					failure = errors.Join(
						failure,
						fmt.Errorf("restore provider manifest %s: %w", prev.path, restoreErr),
					)
				}
			}

			return failure
		}
	}

	return nil
}

// AliasOwner is one "provider/model" pair declaring an alias.
type AliasOwner struct {
	Provider string
	Model    string
}

// AliasAssignment is one alias with its current owners across enabled
// providers. More than one owner means manual YAML edits collided.
type AliasAssignment struct {
	Alias      string
	Owners     []AliasOwner
	Workspace  bool // workspace.spec.modelAliases shadows the bare alias
	Duplicates []AliasOwner
}

// AliasAssignments reports every bare alias declared across the workspace's
// effective providers, mirroring WARP's cross-provider duplicate detection and
// WORKSPACE.md overrides (spec.defaultProvider ordering, spec.defaultModels
// completion, and spec.modelAliases) so the alias editor can show live
// assignment state.
func (w *Workspace) AliasAssignments() []AliasAssignment {
	cat := w.Catalog()

	resolver := cat.Resolver()
	if resolver == nil {
		return nil
	}

	wsAliases := map[string]string{}
	var defaultProv, wsCompletion string

	if spec := cat.WorkspaceSpec(); spec != nil && spec.Def != nil {
		for name, target := range spec.Def.Spec.ModelAliases {
			key := strings.TrimPrefix(strings.TrimSpace(name), "@")
			if key == "" {
				continue
			}

			if target = strings.TrimSpace(target); target != "" {
				wsAliases[key] = target
			} else {
				wsAliases[key] = ""
			}
		}
		defaultProv = strings.TrimSpace(spec.Def.Spec.DefaultProvider)
		wsCompletion = strings.TrimSpace(spec.Def.Spec.DefaultModels.ForRole(warp.ModelRoleCompletion))
	}

	owners := make(map[string][]AliasOwner)
	seen := make(map[string]map[string]bool)
	providers := make([]*warp.ModelProvider, 0)

	for _, res := range resolver.ListResources(warp.QueryOptions{
		Kinds:     []warp.Kind{warp.KindModelProvider},
		Effective: true,
	}) {
		mp, ok := res.(*warp.ModelProvider)
		if !ok || !mp.Spec.IsEnabled() {
			continue
		}
		providers = append(providers, mp)
	}
	// Resolution order is tier priority (project slug first, then workspace >
	// user > system), not the registry's alphabetical listing order, and a
	// WORKSPACE.md spec.defaultProvider outranks everything (warp's
	// effectiveProviders promotes it first).
	slices.SortStableFunc(providers, func(a, b *warp.ModelProvider) int {
		if d := cmp.Compare(providerTierPriority(cat, cat.ScopeNamespace(b.BaseResource)),
			providerTierPriority(cat, cat.ScopeNamespace(a.BaseResource))); d != 0 {
			return d
		}

		return strings.Compare(a.Metadata.Name, b.Metadata.Name)
	})

	if defaultProv != "" {
		slices.SortStableFunc(providers, func(a, b *warp.ModelProvider) int {
			return cmp.Compare(providerDefaultRank(a, defaultProv), providerDefaultRank(b, defaultProv))
		})
	}

	for _, mp := range providers {
		prov := strings.TrimSpace(mp.Metadata.Name)
		if seen[prov] == nil {
			seen[prov] = map[string]bool{}
		}

		for _, m := range mp.Spec.Models {
			for _, a := range m.Aliases {
				norm := strings.TrimSpace(strings.TrimPrefix(a, "@"))
				if norm == "" || norm == "default" || strings.EqualFold(norm, "inherit") || seen[prov][norm] {
					continue
				}
				seen[prov][norm] = true
				owners[norm] = append(owners[norm], AliasOwner{Provider: prov, Model: m.ID})
			}
		}
	}

	// The bare @default alias resolves through WORKSPACE.md first: a
	// modelAliases["default"] entry, then spec.defaultModels.completion, and
	// only then the first effective provider declaring defaultModels.completion
	// in resolution order.
	if ref, ok := wsAliasRef(wsAliases, "default"); ok {
		if owner, found := qualifyModelRef(providers, owners, ref); found {
			owners["default"] = []AliasOwner{owner}
		}
	} else if wsCompletion != "" {
		if owner, found := qualifyModelRef(providers, owners, wsCompletion); found {
			owners["default"] = []AliasOwner{owner}
		}
	}

	if owners["default"] == nil {
		for _, mp := range providers {
			dm := mp.Spec.DefaultModels.ForRole(warp.ModelRoleCompletion)
			if dm == "" {
				continue
			}

			if ref, ok := wsAliasRef(wsAliases, strings.TrimPrefix(dm, "@")); ok {
				dm = ref
			}

			if modelID, found := resolveProviderModelRef(mp, dm); found {
				owners["default"] = []AliasOwner{{Provider: strings.TrimSpace(mp.Metadata.Name), Model: modelID}}
				break
			}

			if owner, found := qualifyModelRef(providers, owners, dm); found {
				owners["default"] = []AliasOwner{owner}
				break
			}
		}
	}

	// WORKSPACE.md modelAliases shadow bare aliases outright: resolve every
	// declared target (against the manifest owners first, so aliases pointing
	// at another alias work) and let the workspace target own the alias even
	// when a manifest also declares it.
	wsResolved := make(map[string]AliasOwner, len(wsAliases))
	for name, target := range wsAliases {
		if name == "default" || target == "" {
			continue
		}

		if owner, found := qualifyModelRef(providers, owners, target); found {
			wsResolved[name] = owner
		}
	}

	for name, owner := range wsResolved {
		owners[name] = []AliasOwner{owner}
	}

	names := make([]string, 0, len(owners))
	for name := range owners {
		names = append(names, name)
	}
	slices.Sort(names)

	out := make([]AliasAssignment, 0, len(names))
	for _, name := range names {
		all := owners[name]
		_, wsOverridden := wsAliases[name]
		// A WORKSPACE.md completion default outranks every manifest default,
		// so @default is workspace-owned in that case too: saving a manifest
		// cannot move it.
		if name == "default" && wsCompletion != "" {
			wsOverridden = true
		}

		aa := AliasAssignment{Alias: name, Owners: all, Workspace: wsOverridden}
		if len(all) > 1 {
			aa.Duplicates = all[1:]
		}
		out = append(out, aa)
	}

	return out
}

// providerDefaultRank orders WORKSPACE.md spec.defaultProvider first, matching
// warp's effectiveProviders promotion.
func providerDefaultRank(mp *warp.ModelProvider, defaultProv string) int {
	if mp.Metadata.Name == defaultProv || mp.QualifiedName() == defaultProv {
		return 0
	}

	return 1
}

// wsAliasRef looks up a WORKSPACE.md modelAliases entry by bare name, honouring
// both the plain and "@"-prefixed key forms.
func wsAliasRef(wsAliases map[string]string, name string) (string, bool) {
	if target, ok := wsAliases[name]; ok && target != "" {
		return target, true
	}

	if target, ok := wsAliases["@"+name]; ok && target != "" {
		return target, true
	}

	return "", false
}

// qualifyModelRef maps a WORKSPACE.md model reference ("provider/model", a bare
// model id/name, or another "@alias") to a concrete provider/model owner.
func qualifyModelRef(providers []*warp.ModelProvider, owners map[string][]AliasOwner, ref string) (AliasOwner, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return AliasOwner{}, false
	}

	if alias, isAlias := strings.CutPrefix(ref, "@"); isAlias {
		if list := owners[strings.TrimSpace(alias)]; len(list) > 0 {
			return list[0], true
		}

		return AliasOwner{}, false
	}

	if provName, modelID, ok := strings.Cut(ref, "/"); ok {
		for _, mp := range providers {
			if mp.Metadata.Name == provName || mp.QualifiedName() == provName {
				return AliasOwner{Provider: strings.TrimSpace(mp.Metadata.Name), Model: modelID}, true
			}
		}

		return AliasOwner{}, false
	}

	for _, mp := range providers {
		if modelID, found := resolveProviderModelRef(mp, ref); found {
			return AliasOwner{Provider: strings.TrimSpace(mp.Metadata.Name), Model: modelID}, true
		}
	}

	return AliasOwner{}, false
}

// resolveProviderModelRef maps a defaultModels reference (a raw model id or a
// bare "@alias") to the declaring model's id.
func resolveProviderModelRef(mp *warp.ModelProvider, ref string) (string, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", false
	}

	if alias, ok := strings.CutPrefix(ref, "@"); ok {
		for _, m := range mp.Spec.Models {
			for _, a := range m.Aliases {
				if strings.EqualFold(strings.TrimPrefix(a, "@"), alias) {
					return m.ID, m.ID != ""
				}
			}
		}

		return "", false
	}

	for _, m := range mp.Spec.Models {
		if m.ID == ref || m.Name == ref {
			return m.ID, m.ID != ""
		}
	}

	return "", false
}

func normalizeAliasList(aliases []string) []string {
	out := make([]string, 0, len(aliases))

	seen := make(map[string]bool, len(aliases))
	for _, a := range aliases {
		norm := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(a), "@"))
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}

	return out
}

func removeAliases(aliases, drop []string) []string {
	if len(aliases) == 0 || len(drop) == 0 {
		return aliases
	}

	dropSet := make(map[string]bool, len(drop))
	for _, d := range drop {
		dropSet[d] = true
	}

	out := make([]string, 0, len(aliases))
	for _, a := range aliases {
		norm := strings.TrimSpace(strings.TrimPrefix(a, "@"))
		if dropSet[norm] {
			continue
		}
		out = append(out, a)
	}

	return out
}

// providerEnvPath resolves the .env file a scope's secrets land in: the user
// config file for the user scope, the workspace root .env otherwise.
func providerEnvPath(scope, rootDir string) (string, error) {
	if strings.EqualFold(strings.TrimSpace(scope), "user") {
		return xdg.SubConfigDir(".env")
	}

	return filepath.Join(rootDir, ".env"), nil
}

type PlannedProviderManifest struct {
	Manifest             *warp.ModelProvider
	SkippedPresetAliases []api.SkippedPresetAlias
	scope                string
	root                 string
	path                 string
	data                 []byte
	envPath              string
	envKey               string
	envValue             string
}

func (ws *Workspace) PrepareProviderManifest(req api.CreateProviderRequest) (*PlannedProviderManifest, error) {
	name := strings.TrimSpace(req.Name)
	provType := strings.TrimSpace(req.Type)

	scope := strings.ToLower(strings.TrimSpace(req.Scope))
	if scope == "" {
		scope = "workspace"
	}

	if scope != "user" && scope != "workspace" {
		return nil, errs.E(errs.Invalid, api.ErrCodeBadRequest, `scope must be "user" or "workspace"`)
	}

	if name == "" {
		return nil, errs.E(errs.Invalid, api.ErrCodeBadRequest, "provider name is required")
	}

	if !isValidProviderName(name) {
		return nil, errs.E(
			errs.Invalid, api.ErrCodeBadRequest,
			fmt.Sprintf("provider name %q must be a lowercase slug (letters, digits, '-' or '_')", name),
		)
	}

	preset := FindProviderPreset(name)
	if provType == "" && preset != nil {
		provType = preset.Spec.Type
	}

	if provType == "" {
		return nil, errs.E(errs.Invalid, api.ErrCodeBadRequest, "provider type is required")
	}
	endpoint := strings.TrimSpace(req.Endpoint)
	authEnv := strings.TrimSpace(req.AuthEnv)
	apiKey := strings.TrimSpace(req.APIKey)
	authType := strings.ToLower(strings.TrimSpace(req.AuthType))

	if _, exists := ws.ProviderRecord(name); exists {
		return nil, errs.E(
			errs.Conflict, api.ErrCodeAlreadyExists,
			fmt.Sprintf("provider %q is already configured for this workspace", name),
		)
	}

	spec := warp.ModelProviderSpec{Type: provType, Endpoint: endpoint}
	if preset == nil {
		preset = FindProviderPreset(provType)
	}
	// Only a preset-backed creation (name matches the preset) inherits the
	// preset manifest. A custom provider borrows just the endpoint, so it can
	// never silently adopt the preset's auth (which would leak an existing
	// secret toward a custom endpoint), config, defaults, or model list.
	isPreset := preset != nil && preset.Metadata.Name == name
	if isPreset {
		spec = *preset.Spec.DeepCopy()

		spec.Enabled = nil
		if endpoint != "" {
			if !netutils.SameOrigin(spec.Endpoint, endpoint) {
				if authType == warp.AuthTypeOAuth2 {
					return nil, errs.E(
						errs.Invalid, api.ErrCodeBadRequest,
						"oauth2 authentication cannot be used with a different endpoint origin",
					)
				}

				hasCredentialedAuth := spec.Auth != nil && spec.Auth.Type != "" && spec.Auth.Type != warp.AuthTypeNone
				if hasCredentialedAuth {
					if spec.Auth.Type == warp.AuthTypeOAuth2 {
						spec.Auth = nil
					}

					switch {
					case apiKey != "" && authEnv == "":
						prefix := strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
						authEnv = prefix + "_ENDPOINT_" + hash.SHA256String(endpoint)[:32] + "_API_KEY"
					case apiKey == "" && authEnv == "" && authType != warp.AuthTypeNone:
						return nil, errs.E(
							errs.Invalid, api.ErrCodeBadRequest,
							"a new endpoint origin requires an explicit credential or auth type none",
						)
					}
				}
			}
			spec.Endpoint = endpoint
		}
	} else if preset != nil && spec.Endpoint == "" {
		spec.Endpoint = strings.TrimSpace(preset.Spec.Endpoint)
	}

	if len(req.Models) > 0 {
		spec.Models = nil
		for _, m := range req.Models {
			pm := warp.ProviderModel{
				ID:      strings.TrimSpace(m.ID),
				Name:    cmp.Or(strings.TrimSpace(m.Name), strings.TrimSpace(m.ID)),
				Label:   strings.TrimSpace(m.Label),
				Aliases: slices.Clone(m.Aliases),
			}
			if m.Context > 0 || m.Output > 0 {
				pm.Limits = warp.ProviderModelLimits{Context: m.Context, Output: m.Output}
			}
			spec.Models = append(spec.Models, pm)
		}
	}

	if dm := strings.TrimSpace(req.DefaultModel); dm != "" {
		if spec.DefaultModels == nil {
			spec.DefaultModels = &warp.ModelDefaults{}
		}
		spec.DefaultModels.Completion = dm
	}
	// Replacing the preset's model list invalidates any preset default that no
	// longer resolves, so the manifest never ships a dangling reference.
	if len(req.Models) > 0 && spec.DefaultModels != nil {
		for _, role := range []warp.ModelRole{
			warp.ModelRoleCompletion,
			warp.ModelRoleDecision,
			warp.ModelRoleEmbedding,
		} {
			ref := spec.DefaultModels.ForRole(role)
			if ref == "" || modelRefDeclared(spec.Models, ref) {
				continue
			}

			switch role {
			case warp.ModelRoleCompletion:
				spec.DefaultModels.Completion = ""
			case warp.ModelRoleDecision:
				spec.DefaultModels.Decision = ""
			case warp.ModelRoleEmbedding:
				spec.DefaultModels.Embedding = ""
			}
		}

		if *spec.DefaultModels == (warp.ModelDefaults{}) {
			spec.DefaultModels = nil
		}
	}

	var skipped []api.SkippedPresetAlias
	if isPreset && len(req.Models) == 0 {
		skipped = ws.FilterPresetAliases(name, scope, &spec, nil)
	}

	if authType == warp.AuthTypeNone && apiKey == "" && authEnv == "" {
		spec.Auth = &warp.ProviderAuth{Type: warp.AuthTypeNone}
	} else if apiKey != "" || authEnv != "" {
		if authEnv == "" {
			// A preset-backed provider keeps its preset secret variable (e.g.
			// GOOGLE_API_KEY); a custom one derives <NAME>_API_KEY.
			if isPreset {
				authEnv = ProviderAuthPrimaryEnv(spec.Auth)
			}

			if authEnv == "" {
				authEnv = strings.ToUpper(strings.ReplaceAll(name, "-", "_")) + "_API_KEY"
			}
		}

		if authType == "" {
			authType = warp.AuthTypeBearer
			if spec.Auth != nil && spec.Auth.Type != "" {
				authType = spec.Auth.Type
			}
		}
		auth := &warp.ProviderAuth{Type: authType, Token: fmt.Sprintf("${env:%s}", authEnv)}
		// The preset's header (e.g. X-Api-Key) only pairs with its own scheme.
		if spec.Auth != nil && spec.Auth.Header != "" && spec.Auth.Type == authType {
			auth.Header = spec.Auth.Header
		}
		spec.Auth = auth
	}

	dir := providerManifestDir(ws.RootDir())
	if scope == "user" {
		userDir, dirErr := xdg.SubConfigDir("agents", "providers")
		if dirErr != nil {
			return nil, fmt.Errorf("workspace: resolve user providers dir: %w", dirErr)
		}
		dir = userDir
	} else if !fsutils.IsConfinedInsideDir(dir, ws.RootDir()) {
		return nil, fmt.Errorf("workspace: providers directory escapes workspace")
	}

	manifest := &warp.ModelProvider{
		APIVersion: warp.APIVersion,
		Kind:       warp.KindModelProvider,
		Metadata:   warp.Metadata{Name: name},
		Spec:       spec,
	}

	data, err := warp.Format(manifest)
	if err != nil {
		return nil, fmt.Errorf("workspace: format provider manifest: %w", err)
	}

	if _, err := warp.Parse(name+".provider.yaml", string(data)); err != nil {
		return nil, fmt.Errorf("workspace: new provider manifest is invalid: %w", err)
	}

	path := filepath.Join(dir, name+".provider.yaml")
	if _, err := os.Lstat(path); err == nil {
		return nil, errs.E(
			errs.Conflict, api.ErrCodeAlreadyExists,
			"provider manifest already exists: "+fsutils.PortablePath(path, ws.RootDir(), os.Getenv("HOME")),
		)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("workspace: inspect manifest destination: %w", err)
	}

	var envPath string
	if apiKey != "" {
		envPath, err = providerEnvPath(scope, ws.RootDir())
		if err != nil {
			return nil, err
		}
	}

	return &PlannedProviderManifest{
		Manifest:             manifest,
		SkippedPresetAliases: skipped,
		scope:                scope,
		root:                 ws.RootDir(),
		path:                 path,
		data:                 data,
		envPath:              envPath,
		envKey:               authEnv,
		envValue:             apiKey,
	}, nil
}

func (p *PlannedProviderManifest) Scope() string { return p.scope }

func (p *PlannedProviderManifest) Publish() error {
	if p.scope == "workspace" && !fsutils.IsConfinedInsideDir(filepath.Dir(p.path), p.root) {
		return errors.New("workspace: providers directory escapes workspace")
	}

	if err := os.MkdirAll(filepath.Dir(p.path), 0o755); err != nil {
		return fmt.Errorf("workspace: create providers directory: %w", err)
	}

	publish := func() error { return fsutils.WriteFileAtomic(p.path, p.data, 0o644) }

	var err error
	if p.envValue == "" {
		err = publish()
	} else {
		if p.scope == "workspace" {
			if err := EnsureGitignoreEntry(p.root, ".env"); err != nil {
				return fmt.Errorf("workspace: keep .env out of git: %w", err)
			}
		}
		err = publishWithSecret(p.envPath, p.envKey, p.envValue, publish)
	}

	if err != nil {
		return fmt.Errorf("workspace: publish provider: %w", err)
	}

	return nil
}

func publishWithSecret(path, key, value string, publish func() error) error {
	info, err := os.Lstat(path)
	missing := errors.Is(err, os.ErrNotExist)
	var prior []byte

	if !missing {
		if err != nil {
			return err
		}

		if !info.Mode().IsRegular() {
			return fmt.Errorf("workspace: not a regular env file: %s", path)
		}

		prior, err = os.ReadFile(path)
		if err != nil {
			return err
		}
	}

	if err := env.SetInFile(path, key, value); err != nil {
		return err
	}

	if err := publish(); err != nil {
		if missing {
			return errors.Join(err, os.Remove(path))
		}

		return errors.Join(err, fsutils.WriteFileAtomic(path, prior, info.Mode().Perm()))
	}

	return nil
}

// modelRefDeclared reports whether a defaultModels reference (raw id, model
// name, or "@alias") resolves against the given manifest model list.
func modelRefDeclared(models []warp.ProviderModel, ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return false
	}

	if alias, isAlias := strings.CutPrefix(ref, "@"); isAlias {
		alias = strings.TrimSpace(alias)

		for _, m := range models {
			for _, a := range m.Aliases {
				if strings.EqualFold(strings.TrimPrefix(a, "@"), alias) {
					return true
				}
			}
		}

		return false
	}

	for _, m := range models {
		if m.ID == ref || (m.Name != "" && m.Name == ref) {
			return true
		}
	}

	return false
}

func isValidProviderName(name string) bool {
	if name == "" || name != strings.ToLower(name) {
		return false
	}

	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}

	return true
}
