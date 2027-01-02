package legacy

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHideGlobalInRuleModeRequiresActiveRemoteProfile(t *testing.T) {
	root := t.TempDir()
	managed := filepath.Join(root, "config.yaml")
	meta := filepath.Join(root, "config-meta.json")
	profiles := filepath.Join(root, "profiles.json")
	_ = os.WriteFile(managed, []byte("mode: rule\n"), 0o600)
	_ = os.WriteFile(meta, []byte(`{"source":"profile","sourceId":"p1","active":true}`), 0o600)
	_ = os.WriteFile(profiles, []byte(`{"current":"p1","items":[{"id":"p1","url":"https://sub.example/config"}]}`), 0o600)
	g := newGateway(config{managedConfigFile: managed, configMetaFile: meta, profilesFile: profiles})
	if !g.hideGlobalInRuleMode() {
		t.Fatal("active subscription profile should opt in")
	}

	_ = os.WriteFile(profiles, []byte(`{"current":"p2","items":[{"id":"p1","url":"https://sub.example/config"},{"id":"p2","url":""}]}`), 0o600)
	if g.hideGlobalInRuleMode() {
		t.Fatal("non-subscription current profile must not opt in")
	}
	_ = os.WriteFile(meta, []byte(`{"source":"raw","sourceId":"p1","active":true}`), 0o600)
	if g.hideGlobalInRuleMode() {
		t.Fatal("raw config must not opt in")
	}
}

func TestManualSelectionMarkerIsIndependentFromPersistedSelections(t *testing.T) {
	root := t.TempDir()
	g := newGateway(config{manualSelectionsFile: filepath.Join(root, "manual-selections.json")})
	if _, ok := g.manualSelection("GLOBAL"); ok {
		t.Fatal("unexpected manual selection")
	}
	if err := g.saveManualSelection("GLOBAL", "HK 01"); err != nil {
		t.Fatal(err)
	}
	if value, ok := g.manualSelection("GLOBAL"); !ok || value != "HK 01" {
		t.Fatalf("manual marker = %q, %v", value, ok)
	}
}
