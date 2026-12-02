package httpapi_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/austinarlint/mytunes/server/internal/provider/fake"
)

// providerDescription mirrors the documented shape of GET /api/v1/providers.
// It is spelled out here rather than reusing the server's type so the test
// fails if the wire format changes, which is the thing the client depends on.
type providerDescription struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Healthy     bool   `json:"healthy"`
	Caps        struct {
		Search   bool     `json:"search"`
		Kinds    []string `json:"kinds"`
		Request  bool     `json:"request"`
		Cancel   bool     `json:"cancel"`
		Progress bool     `json:"progress"`
	} `json:"capabilities"`
}

type providersBody struct {
	Providers []providerDescription `json:"providers"`
}

func TestProvidersEndpoint(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	// Authenticated, like the rest of the JSON API.
	e.do("GET", "/api/v1/providers", "", nil).
		expectError(http.StatusUnauthorized, "unauthorized")

	resp := e.do("GET", "/api/v1/providers", s.AccessToken, nil).expect(http.StatusOK)

	// The envelope is always an array, never null: the client's "nothing can
	// search" path has to be reached by reading an empty list.
	if !strings.Contains(string(resp.Body), `"providers":[`) {
		t.Errorf("providers is not a JSON array: %s", truncate(resp.Body))
	}

	var body providersBody
	resp.JSON(&body)
	if len(body.Providers) != 2 {
		t.Fatalf("got %d providers, want 2: %+v", len(body.Providers), body.Providers)
	}

	// Registration order, so the first entry is the active provider.
	if body.Providers[0].Name != fake.Name {
		t.Errorf("providers[0] = %q, want the active provider %q",
			body.Providers[0].Name, fake.Name)
	}

	for _, p := range body.Providers {
		if p.DisplayName == "" {
			t.Errorf("provider %q has no display_name; it is the only provider "+
				"string the client may render", p.Name)
		}
		if !p.Healthy {
			t.Errorf("provider %q is unhealthy in a healthy fixture", p.Name)
		}
	}

	// Capabilities are derived from the implementations: the catalogue
	// provider searches, the no-op one does not.
	catalogue := body.Providers[0]
	if !catalogue.Caps.Search || !catalogue.Caps.Request {
		t.Errorf("%q: capabilities = %+v, want search and request",
			catalogue.Name, catalogue.Caps)
	}
	if len(catalogue.Caps.Kinds) == 0 {
		t.Errorf("%q reported no kinds despite being searchable", catalogue.Name)
	}

	var noop *providerDescription
	for i := range body.Providers {
		if body.Providers[i].Name == "manual" {
			noop = &body.Providers[i]
		}
	}
	if noop == nil {
		t.Fatal("the always-registered no-op provider is missing from /providers")
	}
	if noop.Caps.Search {
		t.Error("a provider that answers ErrUnsupported for search reported search: true")
	}
	if len(noop.Caps.Kinds) != 0 {
		t.Errorf("an unsearchable provider offered kinds %v", noop.Caps.Kinds)
	}
}

// TestProvidersUnhealthyProviderDoesNotBreakAnything is the property the app's
// behaviour rests on: a dead provider is one `healthy: false` and nothing else.
// The endpoint still answers, the capabilities are unchanged, and the library
// is untouched.
func TestProvidersUnhealthyProvider(t *testing.T) {
	e := newEnv(t)
	s := e.admin()
	e.fake.FailHealth(fake.ErrInjected)

	resp := e.do("GET", "/api/v1/providers", s.AccessToken, nil).expect(http.StatusOK)
	var body providersBody
	resp.JSON(&body)

	found := false
	for _, p := range body.Providers {
		if p.Name != fake.Name {
			continue
		}
		found = true
		if p.Healthy {
			t.Error("a failing provider reported healthy: true")
		}
		if !p.Caps.Search {
			t.Error("an outage took away a capability; capabilities are structural")
		}
	}
	if !found {
		t.Fatal("the failing provider vanished from /providers")
	}

	// The library is completely unaffected.
	e.do("GET", "/api/v1/library/albums", s.AccessToken, nil).expect(http.StatusOK)
	e.do("GET", "/api/v1/library/tracks", s.AccessToken, nil).expect(http.StatusOK)
}

// TestSearchProviderParameter covers the other half of a source selector: the
// client passes back a name it was given, and that provider serves the search.
func TestSearchProviderParameter(t *testing.T) {
	e := newEnv(t)
	s := e.admin()

	// Named explicitly, the catalogue provider answers as it does by default.
	resp := e.do("GET", "/api/v1/search?q=radiohead&provider="+fake.Name, s.AccessToken, nil).
		expect(http.StatusOK)
	var body struct {
		Results []searchResult `json:"results"`
	}
	resp.JSON(&body)
	if len(body.Results) == 0 {
		t.Error("naming the active provider returned nothing")
	}

	// A provider that cannot search says so as `provider_unavailable`, which
	// §7 defines precisely so the app can report it without implying the
	// library is broken.
	e.do("GET", "/api/v1/search?q=radiohead&provider=manual", s.AccessToken, nil).
		expectError(http.StatusServiceUnavailable, "provider_unavailable")

	// A name from a stale list is a parameter error, not an outage.
	e.do("GET", "/api/v1/search?q=radiohead&provider=nosuchprovider", s.AccessToken, nil).
		expectError(http.StatusBadRequest, "bad_request")
}
