package controller_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/masterkeysrd/kite/extras/kites"
	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/client"
	"github.com/masterkeysrd/tasksmith/internal/cli/controller"
	uistate "github.com/masterkeysrd/tasksmith/internal/cli/state"
)

func TestSetModelTriggersCapabilityMismatchSlotAndForceRetries(t *testing.T) {
	st := testStore(t)

	var calls []api.UpdateSessionRequest

	c, err := client.New("/tmp/nonexistent.sock",
		client.WithCWD("/workspace"),
		client.WithHTTPClient(&http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/v1/events" {
					<-r.Context().Done()

					return nil, r.Context().Err()
				}

				if r.Method == http.MethodPatch && r.URL.Path == "/v1/sessions/s1" {
					var req api.UpdateSessionRequest
					_ = json.NewDecoder(r.Body).Decode(&req)

					calls = append(calls, req)
					if !req.Force {
						errBody, _ := json.Marshal(api.Error{
							Code:    api.ErrCodeCapabilityMismatch,
							Message: `model "local/text" does not support image, pdf used in this session`,
							Details: map[string]any{
								"model":              "local/text",
								"missing_modalities": []string{"image", "pdf"},
							},
						})

						return &http.Response{
							StatusCode: http.StatusConflict,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(bytes.NewReader(errBody)),
						}, nil
					}
					sessBody, _ := json.Marshal(api.Session{
						ID:     "s1",
						Config: api.SessionConfig{Model: "local/text"},
					})

					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(bytes.NewReader(sessBody)),
					}, nil
				}

				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader("{}")),
				}, nil
			}),
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	st.InitSession(t.Context(), c, controller.InitSessionOptions{})
	st.SetSession(&api.Session{ID: "s1", Config: api.SessionConfig{Model: "anthropic/claude"}})

	st.SetModel("local/text")

	slotCtx, cancelSlot := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancelSlot()

	slot, err := kites.WaitFor(slotCtx, st.Slot, func(s uistate.SlotState) bool {
		return s.Active != nil && s.Active.Kind == uistate.SlotKindModelSwitch
	})
	if err != nil {
		t.Fatalf("wait for model switch slot: %v", err)
	}

	active := slot.Active

	req, ok := active.Data.(uistate.ModelSwitchRequest)
	if !ok || req.Model != "local/text" || len(req.MissingModalities) != 2 {
		t.Fatalf("unexpected ModelSwitchRequest: %+v", active.Data)
	}

	st.Slot.Reset()
	st.ForceSetModel("local/text")

	sessionCtx, cancelSession := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancelSession()

	_, err = kites.WaitFor(sessionCtx, st.Session, func(s uistate.SessionState) bool {
		return s.Config.Model == "local/text"
	})
	if err != nil {
		t.Fatalf("wait for forced model update: %v", err)
	}

	if len(calls) != 2 || calls[0].Force || !calls[1].Force {
		t.Fatalf("expected [Force:false, Force:true], got %+v", calls)
	}
}
