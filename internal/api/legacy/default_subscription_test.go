package legacy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetchDefaultSubscriptionValidatesAndCopiesManifest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("missing Accept header")
		}
		_, _ = w.Write([]byte(`{"name":"Default","url":"https://example.com/sub","whitelist":["A"],"blacklist":["B"]}`))
	}))
	defer server.Close()
	value, err := fetchDefaultSubscription(context.Background(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if value.Name != "Default" || value.URL != "https://example.com/sub" || len(value.Whitelist) != 1 || value.Whitelist[0] != "A" {
		t.Fatalf("unexpected manifest: %#v", value)
	}
	value.Whitelist[0] = "changed"
	if builtInDefaultSubscription.Whitelist != nil && len(builtInDefaultSubscription.Whitelist) > 0 && builtInDefaultSubscription.Whitelist[0] == "changed" {
		t.Fatal("manifest leaked mutable whitelist")
	}
}

func TestFetchDefaultSubscriptionRejectsInvalidManifest(t *testing.T) {
	for _, body := range []string{`{"name":"","url":"https://example.com"}`, `{"name":"bad","url":"file:///tmp/sub"}`, `{"name":"bad","url":"https://example.com","blacklist":[""]}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
		_, err := fetchDefaultSubscription(context.Background(), server.URL)
		server.Close()
		if err == nil {
			t.Fatalf("accepted invalid manifest %s", body)
		}
	}
}
