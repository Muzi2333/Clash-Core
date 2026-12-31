package legacy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProfileWebsiteFieldCreatePatchAndClear(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	defer upstream.Close()

	g := newDefaultSubscriptionTestGateway(t)

	created := doDefaultSubscriptionRequest(g, http.MethodPost, "/api/profiles", `{"name":"测试订阅","url":"`+upstream.URL+`/sub","website":"https://Example.com/recharge?from=app"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", created.Code, created.Body.String())
	}
	var createdPayload map[string]any
	if err := json.Unmarshal(created.Body.Bytes(), &createdPayload); err != nil {
		t.Fatal(err)
	}
	if createdPayload["website"] != "https://Example.com/recharge?from=app" {
		t.Fatalf("created website = %#v", createdPayload["website"])
	}
	id, _ := createdPayload["id"].(string)
	if id == "" {
		t.Fatalf("missing id: %s", created.Body.String())
	}

	// Domain without scheme is normalized to https://.
	normalized := doDefaultSubscriptionRequest(g, http.MethodPost, "/api/profiles", `{"name":"域名官网","url":"`+upstream.URL+`/sub2","website":"sub.example.com"}`)
	if normalized.Code != http.StatusCreated || !strings.Contains(normalized.Body.String(), `"website":"https://sub.example.com"`) {
		t.Fatalf("normalize website status=%d body=%s", normalized.Code, normalized.Body.String())
	}

	// Empty website is allowed.
	empty := doDefaultSubscriptionRequest(g, http.MethodPost, "/api/profiles", `{"name":"无官网","url":"`+upstream.URL+`/sub3","website":""}`)
	if empty.Code != http.StatusCreated || !strings.Contains(empty.Body.String(), `"website":""`) {
		t.Fatalf("empty website status=%d body=%s", empty.Code, empty.Body.String())
	}

	// Invalid scheme is rejected.
	invalid := doDefaultSubscriptionRequest(g, http.MethodPost, "/api/profiles", `{"name":"非法官网","url":"`+upstream.URL+`/sub4","website":"ftp://example.com"}`)
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("invalid website status=%d body=%s", invalid.Code, invalid.Body.String())
	}

	// Patch can modify and clear the optional field.
	patched := doDefaultSubscriptionRequest(g, http.MethodPatch, "/api/profiles/"+id, `{"website":"https://new.example.com"}`)
	if patched.Code != http.StatusOK || !strings.Contains(patched.Body.String(), `"website":"https://new.example.com"`) {
		t.Fatalf("patch website status=%d body=%s", patched.Code, patched.Body.String())
	}
	cleared := doDefaultSubscriptionRequest(g, http.MethodPatch, "/api/profiles/"+id, `{"website":""}`)
	if cleared.Code != http.StatusOK || !strings.Contains(cleared.Body.String(), `"website":""`) {
		t.Fatalf("clear website status=%d body=%s", cleared.Code, cleared.Body.String())
	}
	badType := doDefaultSubscriptionRequest(g, http.MethodPatch, "/api/profiles/"+id, `{"website":123}`)
	if badType.Code != http.StatusBadRequest {
		t.Fatalf("bad website type status=%d body=%s", badType.Code, badType.Body.String())
	}
}
