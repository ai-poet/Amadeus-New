package appserver

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ai-poet/amadeus-system-new/core/config"
	"github.com/ai-poet/amadeus-system-new/core/transport"
)

// C: the pet widget's chat WebView loads /?pet=1#/pet-chat. That index.html
// carries the pet bridge shim (window.nsgo/__AMADEUS_NATIVE__ with
// petWindow:true) before the page's own scripts; the normal index.html does
// not get the pet shim.
func TestPetChatIndexInjectsBridgeShim(t *testing.T) {
	cfgPath := writeTestConfig(t)
	h, err := NewHandler(Options{
		ConfigProvider: config.LocalConfigProvider{Path: cfgPath},
		WebFS: fstest.MapFS{
			"index.html": {Data: []byte("<!doctype html><html><head><title>Amadeus</title></head><body>app</body></html>")},
		},
		SessionStarter: func(_ context.Context, _ SessionRequest, out transport.ServerTransport) (Session, error) {
			return newFakeSession(out), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	defer ts.Close()

	get := func(path string) string {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return string(raw)
	}
	pet := get("/?pet=1")
	if !strings.Contains(pet, "petWindow:true") || !strings.Contains(pet, "pet.control") {
		t.Fatalf("pet index missing bridge shim: %.300s", pet)
	}
	// The shim comes before the app's own script tag / title.
	if strings.Index(pet, "petWindow:true") > strings.Index(pet, "<title>") {
		t.Fatal("pet shim must be injected before the page's own content")
	}
	// Idempotent.
	if n := strings.Count(pet, "petWindow:true"); n != 1 {
		t.Fatalf("pet shim injected %d times", n)
	}
	normal := get("/")
	if strings.Contains(normal, "petWindow:true") {
		t.Fatal("normal index must not carry the pet shim")
	}
	if !strings.Contains(normal, "CapacitorStorage.token") {
		t.Fatal("normal index should still inject auto-login")
	}
}
