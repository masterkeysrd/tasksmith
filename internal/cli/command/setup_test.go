package command

import (
	"testing"
)

func TestSetupCommandRegistration(t *testing.T) {
	st := testStore(t)

	reg := NewRegistry(st)

	cmd, ok := reg.Lookup("setup")
	if !ok {
		t.Fatal("expected /setup command to be registered")
	}

	if cmd.Name != "setup" {
		t.Fatalf("expected command name setup, got %s", cmd.Name)
	}

	// Without client, reports error to store without panicking
	err := reg.Execute("/setup")
	if err != nil {
		t.Fatalf("unexpected error from Execute: %v", err)
	}

	items := st.GetTranscript().Items
	if items == nil || len(*items) == 0 {
		t.Fatal("expected transcript entry when client unavailable")
	}
}
