package sandbox

// HostSetupStatus describes whether one-time host preparation is required for
// the native kernel sandbox backend on this platform and whether it is ready.
type HostSetupStatus struct {
	Backend       string
	Required      bool
	Ready         bool
	CapabilitySID string
	Paths         []string
	MissingPaths  []string
	Remediation   string
}

// CheckHostSetup inspects the host without making changes and reports whether
// one-time native sandbox host setup is complete.
func CheckHostSetup() (HostSetupStatus, error) {
	return checkHostSetup()
}

// SetupHost performs any one-time host preparation required for native kernel
// sandboxing on this platform (idempotent). On Windows, this grants the fixed
// TaskSmith traverse capability SID non-inheritable traverse metadata access on
// system root ancestors (such as C:\ and C:\Users) and returns
// [ErrElevationRequired] when invoked without Administrator privileges.
func SetupHost() (HostSetupStatus, error) {
	return setupHost()
}

// TeardownHost removes machine-level host preparation installed by [SetupHost]
// (idempotent). On Windows, it revokes the fixed TaskSmith traverse capability
// SID from system root ancestors and returns [ErrElevationRequired] when
// invoked without Administrator privileges.
func TeardownHost() (HostSetupStatus, error) {
	return teardownHost()
}
