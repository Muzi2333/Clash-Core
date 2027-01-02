package legacy

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestRuntimeModeTransaction(t *testing.T) {
	for _, tc := range []struct {
		name, mode                    string
		reject, mismatch, persistFail bool
		embedded                      bool
	}{
		{name: "rule", mode: "rule"}, {name: "global", mode: "global"}, {name: "direct", mode: "direct"},
		{name: "embedded global", mode: "global", embedded: true}, {name: "embedded direct", mode: "direct", embedded: true},
		{name: "core rejected", mode: "global", reject: true}, {name: "readback mismatch", mode: "global", mismatch: true},
		{name: "persistence failed", mode: "global", persistFail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			live := "rule"
			disk := "rule"
			override := "rule"
			activated := false
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.URL.Path == "/proxies" {
					if r.Method == http.MethodGet {
						writeJSON(w, 200, map[string]any{"proxies": map[string]any{"GLOBAL": map[string]any{"type": "Selector", "now": "DIRECT", "all": []string{"DIRECT", "A", "B"}}, "A": map[string]any{"type": "Shadowsocks"}, "B": map[string]any{"type": "Shadowsocks"}}})
						return
					}
					w.WriteHeader(http.StatusNoContent)
					return
				}
				if r.URL.Path != "/configs" {
					http.NotFound(w, r)
					return
				}
				if r.Method == http.MethodGet {
					writeJSON(w, 200, map[string]string{"mode": live})
					return
				}
				if tc.embedded {
					http.Error(w, "embedded config writes disabled", http.StatusMethodNotAllowed)
					return
				}
				var patch struct {
					Mode string `json:"mode"`
				}
				_ = json.NewDecoder(r.Body).Decode(&patch)
				if !activated && patch.Mode != "rule" {
					t.Error("core patched before persistence")
				}
				if patch.Mode == tc.mode && tc.reject {
					http.Error(w, "rejected", 500)
					return
				}
				if !tc.mismatch {
					live = patch.Mode
				}
				w.WriteHeader(204)
			}))
			defer core.Close()
			socket := startTunHelper(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				switch r.URL.Path {
				case "/config/mode":
					writeJSON(w, 200, map[string]string{"txId": "mode-test"})
				case "/config/activate":
					if tc.persistFail {
						http.Error(w, "disk full", 500)
						return
					}
					activated = true
					disk = tc.mode
					override = tc.mode
					writeJSON(w, 200, map[string]bool{"ok": true})
				case "/config/rollback":
					disk = "rule"
					override = "rule"
					writeJSON(w, 200, map[string]bool{"ok": true})
				case "/config/commit":
					writeJSON(w, 200, map[string]bool{"ok": true})
				default:
					http.NotFound(w, r)
				}
			}))
			root := t.TempDir()
			file := filepath.Join(root, "config.yaml")
			settings := writeGatewaySettings(t, core.URL)
			settingsBody, _ := os.ReadFile(settings)
			var settingsData map[string]any
			_ = json.Unmarshal(settingsBody, &settingsData)
			settingsData["persistSelections"] = true
			settingsBody, _ = json.Marshal(settingsData)
			_ = os.WriteFile(settings, settingsBody, 0600)
			_ = os.WriteFile(file, []byte("mode: rule\n"), 0600)
			g := newGateway(config{
				settingsFile: settings, selectedFile: filepath.Join(root, "selected.json"), manualSelectionsFile: filepath.Join(root, "manual-selections.json"), privilegedSocket: socket, managedConfigFile: file,
				embeddedKernel: tc.embedded,
				setEmbeddedMode: func(mode string) error {
					mu.Lock()
					defer mu.Unlock()
					if !activated {
						t.Error("embedded mode set before persistence")
					}
					if tc.reject && mode == tc.mode {
						return errors.New("rejected")
					}
					if !tc.mismatch {
						live = mode
					}
					return nil
				},
			})
			recorder := httptest.NewRecorder()
			g.ServeHTTP(recorder, httptest.NewRequest(http.MethodPatch, "/api/runtime-config", strings.NewReader(`{"mode":"`+tc.mode+`"}`)))
			mu.Lock()
			defer mu.Unlock()
			failed := tc.reject || tc.mismatch || tc.persistFail
			saved, _ := os.ReadFile(file)
			if failed {
				if recorder.Code == 200 || live != "rule" || disk != "rule" || override != "rule" || string(saved) != "mode: rule\n" {
					t.Fatalf("failed rollback status=%d live=%s disk=%s override=%s saved=%s", recorder.Code, live, disk, override, saved)
				}
			} else if recorder.Code != 200 || live != tc.mode || disk != tc.mode || override != tc.mode || !strings.Contains(string(saved), "mode: "+tc.mode) {
				t.Fatalf("not persisted: %d %s", recorder.Code, recorder.Body.String())
			}
		})
	}
}
