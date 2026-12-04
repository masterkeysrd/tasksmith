package providers_test

import (
	"reflect"
	"testing"

	"github.com/masterkeysrd/loom/llm"
	loomcopilot "github.com/masterkeysrd/loom/providers/copilot"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/auth"
	"github.com/masterkeysrd/tasksmith/internal/daemon/gateway/providers"
)

func TestCopilotSessionMiddleware(t *testing.T) {
	inst, err := providers.Open(t.Context(), providers.Spec{
		Name:    providers.GitHubCopilotName,
		Type:    providers.GitHubCopilotName,
		Auth:    &auth.Config{Type: auth.TypeOAuth2},
		Manager: auth.NewManager(auth.ManagerConfig{CredentialsDir: auth.CredentialsDir(t.TempDir())}),
	})
	if err != nil {
		t.Fatal(err)
	}

	if got := captureRequest(t, t.Context(), inst, nil); got != nil {
		t.Fatal("middleware replaced nil request")
	}

	const key = loomcopilot.SessionExtensionID

	original := loomcopilot.Session{WorkingDir: "workspace", ReasoningSummary: "none"}
	for _, tc := range []struct {
		name string
		ext  llm.Extension
		want loomcopilot.Session
	}{
		{name: "absent"},
		{name: "nil pointer", ext: (*loomcopilot.Session)(nil)},
		{
			name: "value",
			ext:  original,
			want: original,
		},
		{
			name: "pointer",
			ext:  &original,
			want: original,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := &llm.Request{}
			if tc.ext != nil {
				req.Extensions = map[string]llm.Extension{key: tc.ext, "other": nil}
			}

			got := captureRequest(t, t.Context(), inst, req)
			want := tc.want
			want.SkipLargeOutputProcessing = true

			if !reflect.DeepEqual(got.Extensions[key], want) {
				t.Fatalf("session = %#v, want %#v", got.Extensions[key], want)
			}

			if _, ok := got.Extensions["other"]; ok != (tc.ext != nil) {
				t.Error("middleware changed unrelated extensions")
			}

			if got == req ||
				!reflect.DeepEqual(req.Extensions[key], tc.ext) ||
				original.SkipLargeOutputProcessing {
				t.Fatal("middleware mutated the caller's request or session")
			}
		})
	}
}
