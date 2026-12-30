package legacy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func newDefaultSubscriptionTestGateway(t *testing.T) *gateway {
	t.Helper()
	root := t.TempDir()
	return newGateway(config{
		profilesFile: filepath.Join(root, "profiles.json"),
		profileDir:   filepath.Join(root, "profiles"),
	})
}

func doDefaultSubscriptionRequest(g *gateway, method, path, body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	g.ServeHTTP(recorder, request)
	return recorder
}

func TestDefaultSubscriptionIsCreatedAndCannotBeModifiedOrDeleted(t *testing.T) {
	g := newDefaultSubscriptionTestGateway(t)

	response := doDefaultSubscriptionRequest(g, http.MethodGet, "/api/profiles", "")
	if response.Code != http.StatusOK {
		t.Fatalf("GET profiles status=%d body=%s", response.Code, response.Body.String())
	}
	var payload struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Items) != 1 || payload.Items[0]["id"] != "clash-default-subscription" || payload.Items[0]["managed"] != true || payload.Items[0]["enabled"] != true {
		t.Fatalf("default item = %#v", payload.Items)
	}

	id := "clash-default-subscription"
	if got := doDefaultSubscriptionRequest(g, http.MethodPatch, "/api/profiles/"+id, `{"name":"changed"}`); got.Code != http.StatusForbidden {
		t.Fatalf("rename status=%d body=%s", got.Code, got.Body.String())
	}
	if got := doDefaultSubscriptionRequest(g, http.MethodDelete, "/api/profiles/"+id, ""); got.Code != http.StatusForbidden {
		t.Fatalf("delete status=%d body=%s", got.Code, got.Body.String())
	}
	if got := doDefaultSubscriptionRequest(g, http.MethodPatch, "/api/profiles/"+id, `{"enabled":false}`); got.Code != http.StatusOK {
		t.Fatalf("disable status=%d body=%s", got.Code, got.Body.String())
	}

	response = doDefaultSubscriptionRequest(g, http.MethodGet, "/api/profiles", "")
	payload.Items = nil
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Items) != 1 || payload.Items[0]["enabled"] != false {
		t.Fatalf("disabled item = %#v", payload.Items)
	}
}
