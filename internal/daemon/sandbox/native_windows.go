//go:build windows

package sandbox

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"github.com/masterkeysrd/tasksmith/internal/core/log"
	"golang.org/x/sys/windows"
)

const (
	hresultAlreadyExists = 0x800700B7
	hresultFileNotFound  = 0x80070002

	winPipeNamePrefix = `\\.\pipe\tasksmith-sbx-`
)

var (
	userenvDLL = windows.NewLazySystemDLL("userenv.dll")
	advapiDLL  = windows.NewLazySystemDLL("advapi32.dll")

	procCreateAppContainerProfile            = userenvDLL.NewProc("CreateAppContainerProfile")
	procDeriveAppContainerSidFromName        = userenvDLL.NewProc("DeriveAppContainerSidFromAppContainerName")
	procDeleteAppContainerProfile            = userenvDLL.NewProc("DeleteAppContainerProfile")
	procSetNamedSecurityInfoWForAvailability = advapiDLL.NewProc("SetNamedSecurityInfoW")
	winPipeSequence                          atomic.Uint64
	defaultVolumeFlagsFn                     = queryVolumeFlags
	winAllAppPackagesSIDString               = "S-1-15-2-1"
)

// nativeBackendName identifies the Windows kernel sandbox backend.
func nativeBackendName() string { return "appcontainer" }

// nativeAvailabilityRemediation returns actionable guidance when Windows
// AppContainer sandboxing or NTFS ACL enforcement cannot run.
func nativeAvailabilityRemediation(err error) string {
	if err == nil {
		return ""
	}

	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "file_persistent_acls") ||
		strings.Contains(msg, "ntfs") ||
		strings.Contains(msg, "acl") ||
		strings.Contains(msg, "setnamedsecurityinfo") ||
		strings.Contains(msg, "write_dac") ||
		strings.Contains(msg, "access is denied") {
		return "AppContainer sandboxing requires a local NTFS volume with persistent ACL support " +
			"and permission to update DACLs (WRITE_DAC). Move the workspace to a local NTFS drive " +
			"or run with --sandbox=local."
	}

	return "Windows 10 or later with AppContainer support (userenv.dll and advapi32.dll) is " +
		"required for native sandboxing, or run with --sandbox=local."
}

// checkNativeAvailable verifies that userenv.dll AppContainer APIs and
// advapi32.dll SetNamedSecurityInfoW are present and that a trivial
// AppContainer profile can be created, derived, and deleted on this host.
func checkNativeAvailable() error {
	for _, proc := range []*windows.LazyProc{
		procCreateAppContainerProfile,
		procDeriveAppContainerSidFromName,
		procDeleteAppContainerProfile,
	} {
		if err := proc.Find(); err != nil {
			return fmt.Errorf("%w: userenv.dll missing %s: %v", ErrNativeUnavailable, proc.Name, err)
		}
	}

	if err := procSetNamedSecurityInfoWForAvailability.Find(); err != nil {
		return fmt.Errorf("%w: advapi32.dll missing SetNamedSecurityInfoW: %v", ErrNativeUnavailable, err)
	}

	probeName := fmt.Sprintf("TaskSmith.Probe.%d", os.Getpid())

	ac, err := newWinAppContainer(probeName)
	if err != nil {
		return fmt.Errorf("%w: appcontainer probe failed: %v", ErrNativeUnavailable, err)
	}

	defer func() {
		_ = ac.close()
	}()

	derived, err := deriveAppContainerSID(probeName)
	if err != nil {
		return fmt.Errorf("%w: appcontainer derive probe failed: %v", ErrNativeUnavailable, err)
	}

	if !derived.IsValid() {
		return fmt.Errorf("%w: appcontainer probe returned invalid SID", ErrNativeUnavailable)
	}

	return nil
}

type winAppContainer struct {
	profileName string
	sid         *windows.SID
}

func appContainerProfileName(id, workDir string) string {
	sum := sha256.Sum256([]byte(id + "\x00" + strings.ToLower(workDir)))
	return "TaskSmith.Sbx." + hex.EncodeToString(sum[:8])
}

func newWinAppContainer(profileName string) (*winAppContainer, error) {
	sid, err := createOrDeriveAppContainer(profileName)
	if err != nil {
		return nil, err
	}

	return &winAppContainer{
		profileName: profileName,
		sid:         sid,
	}, nil
}

func (ac *winAppContainer) close() error {
	if ac == nil || ac.profileName == "" {
		return nil
	}

	name16, err := windows.UTF16PtrFromString(ac.profileName)
	if err != nil {
		return err
	}

	r0, _, _ := procDeleteAppContainerProfile.Call(uintptr(unsafe.Pointer(name16)))
	if r0 != 0 && uint32(r0) != hresultFileNotFound {
		return fmt.Errorf("delete appcontainer profile %q: %w", ac.profileName, hresultError(r0))
	}

	return nil
}

func createOrDeriveAppContainer(profileName string) (*windows.SID, error) {
	name16, err := windows.UTF16PtrFromString(profileName)
	if err != nil {
		return nil, err
	}

	display16, err := windows.UTF16PtrFromString("TaskSmith Sandbox")
	if err != nil {
		return nil, err
	}

	desc16, err := windows.UTF16PtrFromString("TaskSmith isolated execution AppContainer")
	if err != nil {
		return nil, err
	}

	var osSID *windows.SID

	r0, _, _ := procCreateAppContainerProfile.Call(
		uintptr(unsafe.Pointer(name16)),
		uintptr(unsafe.Pointer(display16)),
		uintptr(unsafe.Pointer(desc16)),
		0,
		0,
		uintptr(unsafe.Pointer(&osSID)),
	)
	if r0 == 0 {
		defer func() {
			_ = windows.FreeSid(osSID)
		}()

		return osSID.Copy()
	}

	if uint32(r0) == hresultAlreadyExists {
		return deriveAppContainerSID(profileName)
	}

	return nil, fmt.Errorf("create appcontainer profile %q: %w", profileName, hresultError(r0))
}

func deriveAppContainerSID(profileName string) (*windows.SID, error) {
	name16, err := windows.UTF16PtrFromString(profileName)
	if err != nil {
		return nil, err
	}

	var osSID *windows.SID

	r0, _, _ := procDeriveAppContainerSidFromName.Call(
		uintptr(unsafe.Pointer(name16)),
		uintptr(unsafe.Pointer(&osSID)),
	)
	if r0 != 0 {
		return nil, fmt.Errorf("derive appcontainer SID %q: %w", profileName, hresultError(r0))
	}

	defer func() {
		_ = windows.FreeSid(osSID)
	}()

	return osSID.Copy()
}

func hresultError(r0 uintptr) error {
	hr := uint32(r0)
	if hr&0xFFFF0000 == 0x80070000 {
		return syscall.Errno(hr & 0xFFFF)
	}

	return fmt.Errorf("HRESULT 0x%08x", hr)
}

type winNativeState struct {
	ac       *winAppContainer
	acl      *winACLManager
	pipeName string
	pipeSDDL string
}

func initNativeWindows(s *session) (*winNativeState, error) {
	return initNativeWindowsWithVolumeCheck(s, defaultVolumeFlagsFn)
}

func initNativeWindowsWithVolumeCheck(
	s *session,
	volumeFlagsFn func(string) (uint32, string, error),
) (*winNativeState, error) {
	if volumeFlagsFn == nil {
		volumeFlagsFn = queryVolumeFlags
	}

	acl := newWinACLManager(nil, volumeFlagsFn)
	if err := acl.validateInitVolumes(s.workDir, s.realWorkDir, s.Filesystem()); err != nil {
		return nil, err
	}

	profileName := appContainerProfileName(s.id, s.realWorkDir)

	ac, err := newWinAppContainer(profileName)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNativeUnavailable, err)
	}

	acl.sid = ac.sid

	userSID, err := currentWindowsUserSID()
	if err != nil {
		_ = ac.close()
		return nil, fmt.Errorf("%w: %v", ErrNativeUnavailable, err)
	}

	seq := winPipeSequence.Add(1)
	pipeName := fmt.Sprintf("%s%s-%d-%d", winPipeNamePrefix, sanitizePipeSuffix(s.id), os.Getpid(), seq)
	pipeSDDL := fmt.Sprintf("D:P(A;;GA;;;%s)(A;;GA;;;%s)", userSID, ac.sid.String())

	return &winNativeState{
		ac:       ac,
		acl:      acl,
		pipeName: pipeName,
		pipeSDDL: pipeSDDL,
	}, nil
}

func (w *winNativeState) close() error {
	if w == nil {
		return nil
	}

	var errs []error

	if w.acl != nil {
		if err := w.acl.revokeAll(); err != nil {
			errs = append(errs, err)
		}
	}

	if w.ac != nil {
		if err := w.ac.close(); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

func (w *winNativeState) prepareCommand(
	s *session,
	resolvedBin string,
	args []string,
	cmdReadOnly bool,
) (launchBin string, launchArgs []string, sid *windows.SID, err error) {
	p := s.fsPolicy.Load()

	policy := FilesystemPolicy{}
	if p != nil {
		policy = *p
	}

	network, proxyPort := s.networkPostureLocked()
	allowlist := network.Allowlist && !network.Disabled

	if allowlist && proxyPort == 0 {
		return "", nil, nil, fmt.Errorf(
			"%w: network allowlist is active but the sandbox network proxy is not running",
			ErrProxyUnavailable,
		)
	}

	needsRelay := allowlist && (len(network.AllowedHosts) > 0 || s.onUnlistedHost != nil)
	launchBin = resolvedBin
	launchArgs = append([]string(nil), args...)

	var relayBinDir string

	if needsRelay {
		self, exeErr := os.Executable()
		if exeErr != nil {
			return "", nil, nil, fmt.Errorf("sandbox: locate TaskSmith binary for network relay: %w", exeErr)
		}

		relayBinDir = filepath.Dir(self)
		launchBin = self
		launchArgs = append([]string{
			SandboxRelayArg,
			"--pipe", w.pipeName,
			"--port", "0",
			"--", resolvedBin,
		}, args...)
	}

	aclErr := w.acl.applyForCommand(winACLInput{
		WorkDir:        s.workDir,
		RealWorkDir:    s.realWorkDir,
		TempDir:        s.tempDir,
		RealTempDir:    s.realTempDir,
		ReadOnly:       s.readOnly.Load() || cmdReadOnly,
		Filesystem:     policy,
		ResolvedBinDir: filepath.Dir(resolvedBin),
		RelayBinDir:    relayBinDir,
	})
	if aclErr != nil {
		return "", nil, nil, aclErr
	}

	return launchBin, launchArgs, w.ac.sid, nil
}

func sanitizePipeSuffix(id string) string {
	var b strings.Builder

	for i := 0; i < len(id); i++ {
		c := id[i]

		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if ok {
			b.WriteByte(c)
		}
	}

	if b.Len() == 0 {
		return "default"
	}

	return b.String()
}

func currentWindowsUserSID() (string, error) {
	tok := windows.GetCurrentProcessToken()

	tu, err := tok.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("query current user SID: %w", err)
	}

	return tu.User.Sid.String(), nil
}

type winACLInput struct {
	WorkDir        string
	RealWorkDir    string
	TempDir        string
	RealTempDir    string
	ReadOnly       bool
	Filesystem     FilesystemPolicy
	ResolvedBinDir string
	RelayBinDir    string
}

type winACESpec struct {
	denyMask  uint32
	allowMask uint32
	isDir     bool
	bestEffRX bool
}

type winACLManager struct {
	sid           *windows.SID
	volumeFlagsFn func(string) (uint32, string, error)
	applied       map[string]winACESpec
}

func newWinACLManager(
	sid *windows.SID,
	volumeFlagsFn func(string) (uint32, string, error),
) *winACLManager {
	if volumeFlagsFn == nil {
		volumeFlagsFn = queryVolumeFlags
	}

	return &winACLManager{
		sid:           sid,
		volumeFlagsFn: volumeFlagsFn,
		applied:       make(map[string]winACESpec),
	}
}

func queryVolumeFlags(path string) (uint32, string, error) {
	clean := fsutils.NormalizePath(path)

	p16, err := windows.UTF16PtrFromString(clean)
	if err != nil {
		return 0, "", err
	}

	volBuf := make([]uint16, windows.MAX_LONG_PATH)
	if err := windows.GetVolumePathName(p16, &volBuf[0], uint32(len(volBuf))); err != nil {
		volName := filepath.VolumeName(clean)
		if volName == "" {
			return 0, "", err
		}

		volRoot := volName + `\`

		vol16, vErr := windows.UTF16FromString(volRoot)
		if vErr != nil {
			return 0, "", err
		}

		copy(volBuf, vol16)
	}

	var fsFlags uint32
	fsNameBuf := make([]uint16, 256)

	err = windows.GetVolumeInformation(
		&volBuf[0],
		nil,
		0,
		nil,
		nil,
		&fsFlags,
		&fsNameBuf[0],
		uint32(len(fsNameBuf)),
	)
	if err != nil {
		return 0, "", err
	}

	return fsFlags, windows.UTF16ToString(fsNameBuf), nil
}

func (m *winACLManager) validateNTFS(path string) error {
	flags, fsName, err := m.volumeFlagsFn(path)
	if err != nil {
		return fmt.Errorf("%w: query volume ACL support for %q: %v", ErrNativeUnavailable, path, err)
	}

	if flags&windows.FILE_PERSISTENT_ACLS == 0 {
		return fmt.Errorf(
			"%w: volume for %q (%s) does not support persistent NTFS ACLs (FILE_PERSISTENT_ACLS)",
			ErrNativeUnavailable,
			path,
			fsName,
		)
	}

	return nil
}

func (m *winACLManager) validateInitVolumes(workDir, realWorkDir string, policy FilesystemPolicy) error {
	checked := make(map[string]struct{})
	checkRequired := func(p string) error {
		norm := strings.ToLower(fsutils.NormalizePath(p))
		if norm == "" {
			return nil
		}

		if _, ok := checked[norm]; ok {
			return nil
		}

		checked[norm] = struct{}{}

		return m.validateNTFS(p)
	}

	if err := checkRequired(workDir); err != nil {
		return err
	}

	if realWorkDir != "" && !fsutils.PathsEqual(realWorkDir, workDir) {
		if err := checkRequired(realWorkDir); err != nil {
			return err
		}
	}

	for _, group := range [][]string{policy.ExtraWritePaths, policy.ReopenWriteUnder} {
		for _, p := range group {
			clean := strings.TrimSpace(p)
			if clean == "" {
				continue
			}

			if _, err := os.Stat(clean); err != nil {
				continue
			}

			if err := checkRequired(clean); err != nil {
				return err
			}
		}
	}

	return nil
}

func (m *winACLManager) applyForCommand(input winACLInput) error {
	if m.sid == nil {
		return fmt.Errorf("%w: appcontainer SID is uninitialized", ErrNativeUnavailable)
	}

	if err := m.validateInitVolumes(input.WorkDir, input.RealWorkDir, input.Filesystem); err != nil {
		return err
	}

	if input.TempDir != "" {
		if err := m.validateNTFS(input.TempDir); err != nil {
			return err
		}
	}

	desired := m.buildDesiredSpecs(input)

	// Revoke paths no longer needed before applying updated rules.
	var toRevoke []string

	for p := range m.applied {
		if _, keep := desired[p]; !keep {
			toRevoke = append(toRevoke, p)
		}
	}

	sortPathsDeepestFirst(toRevoke)

	for _, p := range toRevoke {
		if err := revokeSIDFromPath(p, m.sid); err != nil && !isWindowsNotExist(err) {
			log.Warn("sandbox: revoke stale AppContainer ACE failed", log.String("path", p), log.Err(err))
		}

		delete(m.applied, p)
	}

	paths := make([]string, 0, len(desired))
	for p := range desired {
		paths = append(paths, p)
	}

	// Apply broadest paths first so parent grants propagate before narrower
	// child deny rules are layered on top.
	sortPathsShallowestFirst(paths)

	for _, p := range paths {
		spec := desired[p]
		if prev, ok := m.applied[p]; ok && prev == spec {
			continue
		}

		err := applySpecToPath(p, m.sid, spec)
		if err != nil {
			if spec.bestEffRX && errors.Is(err, windows.ERROR_ACCESS_DENIED) && pathHasAllAppPackagesRX(p) {
				continue
			}

			return fmt.Errorf("%w: apply NTFS ACL on %q: %v", ErrNativeUnavailable, p, err)
		}

		m.applied[p] = spec
	}

	return nil
}

func (m *winACLManager) buildDesiredSpecs(input winACLInput) map[string]winACESpec {
	desired := make(map[string]winACESpec)

	setGrant := func(p string, mask uint32, isDir, bestEffRX bool) {
		norm := fsutils.NormalizePath(p)
		if norm == "" {
			return
		}

		spec, exists := desired[norm]
		spec.allowMask |= mask
		spec.isDir = spec.isDir || isDir

		if !exists {
			spec.bestEffRX = bestEffRX
		} else {
			spec.bestEffRX = spec.bestEffRX && bestEffRX
		}

		desired[norm] = spec
	}

	if input.TempDir != "" {
		setGrant(input.TempDir, windows.GENERIC_ALL, true, false)
	}

	if input.RealTempDir != "" && !fsutils.PathsEqual(input.RealTempDir, input.TempDir) {
		setGrant(input.RealTempDir, windows.GENERIC_ALL, true, false)
	}

	workMask := uint32(windows.GENERIC_READ | windows.GENERIC_EXECUTE)
	if !input.ReadOnly && canReopenWorkDirWrite(input.WorkDir, input.RealWorkDir, input.Filesystem) {
		workMask |= windows.GENERIC_WRITE | windows.DELETE
	}

	setGrant(input.WorkDir, workMask, true, false)

	if input.RealWorkDir != "" && !fsutils.PathsEqual(input.RealWorkDir, input.WorkDir) {
		setGrant(input.RealWorkDir, workMask, true, false)
	}

	deniedWriteVariants := withCanonicalVariants(input.Filesystem.DeniedWritePaths)

	if !input.ReadOnly {
		for _, p := range withCanonicalVariants(input.Filesystem.ExtraWritePaths) {
			if isInsideAnyDir(p, deniedWriteVariants) {
				continue
			}

			info, err := os.Stat(p)
			if err != nil {
				continue
			}

			writeMask := uint32(windows.GENERIC_READ | windows.GENERIC_WRITE | windows.GENERIC_EXECUTE | windows.DELETE)
			setGrant(p, writeMask, info.IsDir(), false)
		}
	}

	for _, p := range withCanonicalVariants(input.Filesystem.AllowReadPaths) {
		info, err := os.Stat(p)
		if err != nil {
			continue
		}

		setGrant(p, windows.GENERIC_READ|windows.GENERIC_EXECUTE, info.IsDir(), false)
	}

	deniedReadVariants := withCanonicalVariants(input.Filesystem.DeniedReadPaths)

	for _, binDir := range []string{input.ResolvedBinDir, input.RelayBinDir} {
		cleanDir := fsutils.NormalizePath(binDir)
		if cleanDir == "" || cleanDir == "." {
			continue
		}

		if isWindowsSystemOwnedDir(cleanDir) || isInsideAnyDir(cleanDir, deniedReadVariants) {
			continue
		}

		if info, err := os.Stat(cleanDir); err == nil && info.IsDir() {
			setGrant(cleanDir, windows.GENERIC_READ|windows.GENERIC_EXECUTE, true, true)
		}
	}

	grantedRoots := make([]string, 0, len(desired))
	for p := range desired {
		grantedRoots = append(grantedRoots, p)
	}

	applyDeny := func(paths []string, mask uint32) {
		for _, p := range withCanonicalVariants(paths) {
			norm := fsutils.NormalizePath(p)
			if norm == "" {
				continue
			}

			// Skip paths outside granted trees (AppContainer is already deny-by-default)
			// and strict ancestors of granted roots (e.g., "~" or dataDir above a
			// managed worktree) so inheriting DENY ACEs never break granted subtrees.
			if !isInsideAnyDir(norm, grantedRoots) {
				continue
			}

			info, err := os.Lstat(norm)
			if err != nil {
				continue
			}

			spec := desired[norm]
			spec.denyMask |= mask
			spec.isDir = info.IsDir()
			desired[norm] = spec
		}
	}

	applyDeny(input.Filesystem.DeniedReadPaths, windows.GENERIC_READ)
	applyDeny(input.Filesystem.DeniedWritePaths, windows.GENERIC_WRITE|windows.DELETE)

	return desired
}

func (m *winACLManager) revokeAll() error {
	if m.sid == nil || len(m.applied) == 0 {
		return nil
	}

	paths := make([]string, 0, len(m.applied))
	for p := range m.applied {
		paths = append(paths, p)
	}

	sortPathsDeepestFirst(paths)

	var errs []error

	for _, p := range paths {
		if err := revokeSIDFromPath(p, m.sid); err != nil && !isWindowsNotExist(err) {
			log.Warn("sandbox: revoke AppContainer NTFS ACE failed", log.String("path", p), log.Err(err))
			errs = append(errs, fmt.Errorf("revoke ACE on %q: %w", p, err))
		}

		delete(m.applied, p)
	}

	return errors.Join(errs...)
}

func applySpecToPath(path string, sid *windows.SID, spec winACESpec) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}

	var oldDACL *windows.ACL

	if sd != nil {
		dacl, _, daclErr := sd.DACL()
		if daclErr != nil && !errors.Is(daclErr, windows.ERROR_OBJECT_NOT_FOUND) {
			return daclErr
		}

		oldDACL = dacl
	}

	var pinner runtime.Pinner
	defer pinner.Unpin()
	pinner.Pin(sid)

	trustee := windows.TRUSTEE{
		TrusteeForm:  windows.TRUSTEE_IS_SID,
		TrusteeType:  windows.TRUSTEE_IS_USER,
		TrusteeValue: windows.TrusteeValueFromSID(sid),
	}

	revoke := []windows.EXPLICIT_ACCESS{{
		AccessMode: windows.REVOKE_ACCESS,
		Trustee:    trustee,
	}}

	cleanACL, err := windows.ACLFromEntries(revoke, oldDACL)
	if err != nil {
		return err
	}

	inheritance := uint32(windows.NO_INHERITANCE)
	if spec.isDir {
		inheritance = windows.CONTAINER_INHERIT_ACE | windows.OBJECT_INHERIT_ACE
	}

	var entries []windows.EXPLICIT_ACCESS
	if spec.denyMask != 0 {
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.ACCESS_MASK(spec.denyMask),
			AccessMode:        windows.DENY_ACCESS,
			Inheritance:       inheritance,
			Trustee:           trustee,
		})
	}

	if spec.allowMask != 0 {
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.ACCESS_MASK(spec.allowMask),
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       inheritance,
			Trustee:           trustee,
		})
	}

	newACL := cleanACL
	if len(entries) > 0 {
		newACL, err = windows.ACLFromEntries(entries, cleanACL)
		if err != nil {
			return err
		}
	}

	return windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
		nil,
		nil,
		newACL,
		nil,
	)
}

func revokeSIDFromPath(path string, sid *windows.SID) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}

	var oldDACL *windows.ACL

	if sd != nil {
		dacl, _, daclErr := sd.DACL()
		if daclErr != nil && !errors.Is(daclErr, windows.ERROR_OBJECT_NOT_FOUND) {
			return daclErr
		}

		oldDACL = dacl
	}

	var pinner runtime.Pinner
	defer pinner.Unpin()
	pinner.Pin(sid)

	entries := []windows.EXPLICIT_ACCESS{{
		AccessMode: windows.REVOKE_ACCESS,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}}

	revokedACL, err := windows.ACLFromEntries(entries, oldDACL)
	if err != nil {
		return err
	}

	return windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION,
		nil,
		nil,
		revokedACL,
		nil,
	)
}

func isWindowsSystemOwnedDir(dir string) bool {
	for _, envName := range []string{"SystemRoot", "ProgramFiles", "ProgramFiles(x86)"} {
		val := strings.TrimSpace(os.Getenv(envName))
		if val == "" {
			continue
		}

		if fsutils.IsInsideDir(dir, val) {
			return true
		}
	}

	return false
}

func pathHasAllAppPackagesRX(path string) bool {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil || sd == nil {
		return false
	}

	sddl := sd.String()

	return strings.Contains(sddl, winAllAppPackagesSIDString) || strings.Contains(sddl, ";AC)")
}

func isWindowsNotExist(err error) bool {
	return errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, windows.ERROR_FILE_NOT_FOUND) ||
		errors.Is(err, windows.ERROR_PATH_NOT_FOUND)
}

func sortPathsShallowestFirst(paths []string) {
	slices.SortFunc(paths, func(a, b string) int {
		if d := pathBreadth(a) - pathBreadth(b); d != 0 {
			return d
		}

		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
}

func sortPathsDeepestFirst(paths []string) {
	slices.SortFunc(paths, func(a, b string) int {
		if d := pathBreadth(b) - pathBreadth(a); d != 0 {
			return d
		}

		return strings.Compare(strings.ToLower(b), strings.ToLower(a))
	})
}
