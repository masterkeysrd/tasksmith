//go:build !windows

package sandbox

func checkHostSetup() (HostSetupStatus, error) {
	avail := Availability()

	return HostSetupStatus{
		Backend:     avail.Backend,
		Required:    false,
		Ready:       avail.Available,
		Remediation: avail.Remediation,
	}, nil
}

func setupHost() (HostSetupStatus, error) {
	return checkHostSetup()
}

func teardownHost() (HostSetupStatus, error) {
	return checkHostSetup()
}
