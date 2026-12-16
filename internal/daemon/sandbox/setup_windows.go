//go:build windows

package sandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"github.com/masterkeysrd/tasksmith/internal/core/fsutils"
	"golang.org/x/sys/windows"
)

const (
	winTraverseCapabilityName = "TaskSmith.Sandbox.Traverse"
	winFileTraverse           = 0x00000020
	winNulDevicePath          = `\\.\NUL`

	// Non-inheritable traverse + directory metadata mask applied via
	// SetKernelObjectSecurity (O(1), no subtree propagation) so Windows
	// PowerShell and Git can normalize ancestor path segments leading to
	// WorkDir without granting read/write access to any child files.
	winFileTraverseCapMask = windows.SYNCHRONIZE |
		windows.FILE_READ_DATA |
		winFileTraverse |
		windows.FILE_READ_ATTRIBUTES

	// Read/write mask required on \\.\NUL (\Device\Null) so Git (/dev/null),
	// Python (os.devnull), and shells (> NUL) work inside AppContainer on
	// Windows 10 and Windows Server 2022 where ALL APPLICATION PACKAGES lacks
	// an ACE on \Device\Null by default.
	winNulDeviceRWMask = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE

	winHostSetupRemediation = "Run 'tasksmith sandbox setup' as Administrator to enable it, or use --sandbox=local."
)

var (
	kernelbaseDLL                    = windows.NewLazySystemDLL("kernelbase.dll")
	procDeriveCapabilitySidsFromName = kernelbaseDLL.NewProc("DeriveCapabilitySidsFromName")
)

func deriveTraverseCapabilitySID() (*windows.SID, error) {
	if err := procDeriveCapabilitySidsFromName.Find(); err != nil {
		return nil, fmt.Errorf("kernelbase.dll missing DeriveCapabilitySidsFromName: %w", err)
	}

	name16, err := windows.UTF16PtrFromString(winTraverseCapabilityName)
	if err != nil {
		return nil, err
	}

	var (
		groupSids     **windows.SID
		groupSidCount uint32
		capSids       **windows.SID
		capSidCount   uint32
	)

	r1, _, callErr := procDeriveCapabilitySidsFromName.Call(
		uintptr(unsafe.Pointer(name16)),
		uintptr(unsafe.Pointer(&groupSids)),
		uintptr(unsafe.Pointer(&groupSidCount)),
		uintptr(unsafe.Pointer(&capSids)),
		uintptr(unsafe.Pointer(&capSidCount)),
	)
	if r1 == 0 {
		return nil, fmt.Errorf("DeriveCapabilitySidsFromName(%q): %w", winTraverseCapabilityName, callErr)
	}

	defer func() {
		freeSIDArray(groupSids, groupSidCount)
		freeSIDArray(capSids, capSidCount)
	}()

	if capSidCount == 0 || capSids == nil {
		return nil, fmt.Errorf(
			"DeriveCapabilitySidsFromName(%q) returned no capability SIDs",
			winTraverseCapabilityName,
		)
	}

	firstPtr := *capSids
	if firstPtr == nil || !firstPtr.IsValid() {
		return nil, fmt.Errorf("DeriveCapabilitySidsFromName(%q) returned invalid SID", winTraverseCapabilityName)
	}

	return firstPtr.Copy()
}

func freeSIDArray(arr **windows.SID, count uint32) {
	if arr == nil {
		return
	}

	ptrs := unsafe.Slice(arr, int(count))
	for _, s := range ptrs {
		if s != nil {
			_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(s)))
		}
	}

	_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(arr)))
}

func windowsHostSetupPaths() []string {
	sysDrive := strings.TrimSpace(os.Getenv("SystemDrive"))
	if sysDrive == "" {
		sysDrive = "C:"
	}

	if !strings.HasSuffix(sysDrive, `\`) {
		sysDrive += `\`
	}

	raw := []string{
		sysDrive,
		filepath.Join(sysDrive, "Users"),
	}

	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))

	for _, p := range raw {
		norm := fsutils.NormalizePath(p)
		if norm == "" {
			continue
		}

		key := strings.ToLower(norm)
		if _, dup := seen[key]; dup {
			continue
		}

		if info, err := os.Stat(norm); err != nil || !info.IsDir() {
			continue
		}

		seen[key] = struct{}{}
		out = append(out, norm)
	}

	return out
}

func pathHasSID(path string, sid *windows.SID) (bool, error) {
	if sid == nil {
		return false, nil
	}

	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}

	if sd == nil {
		return false, nil
	}

	dacl, _, daclErr := sd.DACL()
	if daclErr != nil {
		if errors.Is(daclErr, windows.ERROR_OBJECT_NOT_FOUND) {
			return false, nil
		}

		return false, daclErr
	}

	if dacl == nil {
		return false, nil
	}

	defer runtime.KeepAlive(sd)

	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return false, err
		}

		if ace == nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}

		aceSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if aceSID.Equals(sid) {
			return true, nil
		}
	}

	return false, nil
}

func daclAllowsSIDMask(dacl *windows.ACL, sid *windows.SID, wantMask uint32) (bool, error) {
	if dacl == nil || sid == nil {
		return false, nil
	}

	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return false, err
		}

		if ace == nil || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}

		aceSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !aceSID.Equals(sid) {
			continue
		}

		mask := uint32(ace.Mask)
		if mask&wantMask == wantMask || mask&windows.GENERIC_ALL != 0 {
			return true, nil
		}
	}

	return false, nil
}

func nulDeviceAllowsAppContainer(capSID *windows.SID) (ready bool, hasCapSID bool, err error) {
	p16, err := windows.UTF16PtrFromString(winNulDevicePath)
	if err != nil {
		return false, false, err
	}

	h, err := windows.CreateFile(
		p16,
		windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.OPEN_EXISTING,
		0,
		0,
	)
	if err != nil {
		return false, false, err
	}

	defer func() {
		_ = windows.CloseHandle(h)
	}()

	sd, err := windows.GetSecurityInfo(h, windows.SE_KERNEL_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false, false, err
	}

	if sd == nil {
		return false, false, nil
	}

	defer runtime.KeepAlive(sd)

	dacl, _, daclErr := sd.DACL()
	if daclErr != nil {
		if errors.Is(daclErr, windows.ERROR_OBJECT_NOT_FOUND) {
			return false, false, nil
		}

		return false, false, daclErr
	}

	hasCap, err := daclAllowsSIDMask(dacl, capSID, winNulDeviceRWMask)
	if err != nil {
		return false, false, err
	}

	if hasCap {
		return true, true, nil
	}

	allAppSID, sidErr := windows.StringToSid(winAllAppPackagesSIDString)
	if sidErr != nil {
		return false, false, sidErr
	}

	hasAllApp, err := daclAllowsSIDMask(dacl, allAppSID, winNulDeviceRWMask)
	if err != nil {
		return false, false, err
	}

	return hasAllApp, false, nil
}

// setNonInheritingACEOnObject updates a single directory's DACL directly via
// SetKernelObjectSecurity (NtSetSecurityObject) so Windows never recursively
// walks or re-propagates inherited ACEs across large trees like C:\ or
// %USERPROFILE%. When allowMask is 0, any explicit ACE for sid is revoked.
func setNonInheritingACEOnObject(path string, sid *windows.SID, allowMask uint32) error {
	return setNonInheritingACEOnKernelObject(
		path,
		sid,
		allowMask,
		windows.SE_FILE_OBJECT,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
	)
}

func setNonInheritingACEOnDevice(path string, sid *windows.SID, allowMask uint32) error {
	return setNonInheritingACEOnKernelObject(
		path,
		sid,
		allowMask,
		windows.SE_KERNEL_OBJECT,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		0,
	)
}

func setNonInheritingACEOnKernelObject(
	path string,
	sid *windows.SID,
	allowMask uint32,
	objType windows.SE_OBJECT_TYPE,
	shareMode uint32,
	createFlags uint32,
) error {
	p16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}

	h, err := windows.CreateFile(
		p16,
		windows.READ_CONTROL|windows.WRITE_DAC,
		shareMode,
		nil,
		windows.OPEN_EXISTING,
		createFlags,
		0,
	)
	if err != nil {
		return err
	}

	defer func() {
		_ = windows.CloseHandle(h)
	}()

	sd, err := windows.GetSecurityInfo(h, objType, windows.DACL_SECURITY_INFORMATION)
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

	newACL, err := windows.ACLFromEntries(revoke, oldDACL)
	if err != nil {
		return err
	}

	if allowMask != 0 {
		grant := []windows.EXPLICIT_ACCESS{{
			AccessPermissions: windows.ACCESS_MASK(allowMask),
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.NO_INHERITANCE,
			Trustee:           trustee,
		}}

		newACL, err = windows.ACLFromEntries(grant, newACL)
		if err != nil {
			return err
		}
	}

	newSD, err := windows.NewSecurityDescriptor()
	if err != nil {
		return err
	}

	if err := newSD.SetDACL(newACL, true, false); err != nil {
		return err
	}

	setErr := windows.SetKernelObjectSecurity(h, windows.DACL_SECURITY_INFORMATION, newSD)
	runtime.KeepAlive(sd)
	runtime.KeepAlive(newACL)

	return setErr
}

func checkHostSetup() (HostSetupStatus, error) {
	capSID, err := deriveTraverseCapabilitySID()
	if err != nil {
		return HostSetupStatus{
			Backend:     nativeBackendName(),
			Required:    true,
			Ready:       false,
			Remediation: winHostSetupRemediation,
		}, err
	}

	paths := windowsHostSetupPaths()
	var missing []string

	for _, p := range paths {
		ok, checkErr := pathHasSID(p, capSID)
		if checkErr != nil || !ok {
			missing = append(missing, p)
		}
	}

	paths = append(paths, winNulDevicePath)

	nulReady, _, nulErr := nulDeviceAllowsAppContainer(capSID)
	if nulErr != nil || !nulReady {
		missing = append(missing, winNulDevicePath)
	}

	status := HostSetupStatus{
		Backend:       nativeBackendName(),
		Required:      true,
		Ready:         len(missing) == 0,
		CapabilitySID: capSID.String(),
		Paths:         paths,
		MissingPaths:  missing,
	}
	if !status.Ready {
		status.Remediation = winHostSetupRemediation
	}

	return status, nil
}

func setupHost() (HostSetupStatus, error) {
	capSID, err := deriveTraverseCapabilitySID()
	if err != nil {
		return HostSetupStatus{
			Backend:     nativeBackendName(),
			Required:    true,
			Ready:       false,
			Remediation: winHostSetupRemediation,
		}, err
	}

	paths := windowsHostSetupPaths()
	for _, p := range paths {
		if err := setNonInheritingACEOnObject(p, capSID, winFileTraverseCapMask); err != nil {
			if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				status, _ := checkHostSetup()

				return status, fmt.Errorf(
					"%w: cannot grant traverse capability ACE on %q: %v",
					ErrElevationRequired,
					p,
					err,
				)
			}

			status, _ := checkHostSetup()

			return status, fmt.Errorf("sandbox: configure traverse capability ACE on %q: %w", p, err)
		}
	}

	nulReady, _, nulErr := nulDeviceAllowsAppContainer(capSID)
	if nulErr != nil || !nulReady {
		if err := setNonInheritingACEOnDevice(winNulDevicePath, capSID, winNulDeviceRWMask); err != nil {
			if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				status, _ := checkHostSetup()

				return status, fmt.Errorf(
					"%w: cannot grant AppContainer access on %q: %v",
					ErrElevationRequired,
					winNulDevicePath,
					err,
				)
			}

			status, _ := checkHostSetup()

			return status, fmt.Errorf("sandbox: configure AppContainer access on %q: %w", winNulDevicePath, err)
		}
	}

	return checkHostSetup()
}

func teardownHost() (HostSetupStatus, error) {
	capSID, err := deriveTraverseCapabilitySID()
	if err != nil {
		return HostSetupStatus{
			Backend:  nativeBackendName(),
			Required: true,
			Ready:    false,
		}, err
	}

	paths := windowsHostSetupPaths()
	for _, p := range paths {
		ok, checkErr := pathHasSID(p, capSID)
		if checkErr == nil && !ok {
			continue
		}

		if err := setNonInheritingACEOnObject(p, capSID, 0); err != nil {
			if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				status, _ := checkHostSetup()

				return status, fmt.Errorf(
					"%w: cannot revoke traverse capability ACE from %q: %v",
					ErrElevationRequired,
					p,
					err,
				)
			}

			status, _ := checkHostSetup()

			return status, fmt.Errorf("sandbox: revoke traverse capability ACE from %q: %w", p, err)
		}
	}

	_, nulHasCap, nulErr := nulDeviceAllowsAppContainer(capSID)
	if nulErr == nil && nulHasCap {
		if err := setNonInheritingACEOnDevice(winNulDevicePath, capSID, 0); err != nil {
			if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				status, _ := checkHostSetup()

				return status, fmt.Errorf(
					"%w: cannot revoke capability ACE from %q: %v",
					ErrElevationRequired,
					winNulDevicePath,
					err,
				)
			}

			status, _ := checkHostSetup()

			return status, fmt.Errorf("sandbox: revoke capability ACE from %q: %w", winNulDevicePath, err)
		}
	}

	return checkHostSetup()
}
