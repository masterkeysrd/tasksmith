package daemon_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/masterkeysrd/tasksmith/test/integration/driver"
)

func TestDaemonPprofExposure(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("enabled=%t", enabled), func(t *testing.T) {
			d := driver.New(t, testEnv, driver.WithPprof(enabled))
			for _, path := range []string{"/debug/pprof/", "/debug/pprof/goroutineleak?debug=1"} {
				resp, err := d.Daemon().GetRaw(t, path)
				if err != nil {
					t.Fatal(err)
				}
				defer checkClose(t, resp.Body)

				want := http.StatusNotFound
				if enabled {
					want = http.StatusOK
				}

				if resp.StatusCode != want {
					t.Fatalf("GET %s: got %d, want %d", path, resp.StatusCode, want)
				}

				if enabled && path != "/debug/pprof/" {
					var total int

					_, err := fmt.Fscanf(resp.Body, "goroutineleak profile: total %d", &total)
					if err != nil || total < 0 {
						t.Fatalf("goroutineleak total = %d, error = %v", total, err)
					}
				}
			}
		})
	}
}
