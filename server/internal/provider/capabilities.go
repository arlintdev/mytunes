package provider

import (
	"context"
	"errors"
	"strings"
	"unicode"
)

// Capabilities is what a provider can actually do. It is the body of the
// `capabilities` object in GET /api/v1/providers (docs/PLUGINS.md).
//
// The client is required to contain no knowledge of any provider, which only
// works if this is honest. So it is never a table of provider names kept
// somewhere in the server: it is derived from the implementation itself, by
// asking it. A provider that answers ErrUnsupported for search reports
// `search: false` whatever its name is, and a provider nobody here has heard
// of is described exactly as accurately as a built-in one.
type Capabilities struct {
	// Search is true when the provider has a catalogue to search.
	Search bool `json:"search"`
	// Kinds are the kinds the provider can both find and fetch. A kind it can
	// return but not acquire is left out: a result that cannot be requested is
	// a dead end in a UI.
	Kinds []Kind `json:"kinds"`
	// Request is true when the provider accepts requests for anything at all.
	Request bool `json:"request"`
	// Cancel is true when an in-flight request can be abandoned.
	Cancel bool `json:"cancel"`
	// Progress is true when the provider reports the state of a request it is
	// working on, so a client may draw progress for it.
	Progress bool `json:"progress"`
}

// Description is one provider as GET /api/v1/providers reports it.
//
// DisplayName is the only provider string a client ever renders, so it is
// always populated — see Registry.DisplayNameFor.
type Description struct {
	Name         string       `json:"name"`
	DisplayName  string       `json:"display_name"`
	Healthy      bool         `json:"healthy"`
	Capabilities Capabilities `json:"capabilities"`
}

// DisplayNamer is implemented by a provider that has a presentable name of its
// own. One that does not gets DefaultDisplayName, so every provider has
// something a client can put on screen.
type DisplayNamer interface {
	DisplayName() string
}

// probeKinds are the concrete kinds a provider may deal in. KindAll is not one
// of them: it is a search filter, not a kind of thing.
var probeKinds = []Kind{KindArtist, KindAlbum, KindVideo}

// probeID is the opaque id a capability probe builds its throwaway refs from.
// It is deliberately not a plausible id in any catalogue.
const probeID = "capability-probe"

// Probe derives p's capabilities by calling every operation and looking only
// at whether the answer was ErrUnsupported.
//
// Each call is made with an already-cancelled context and arguments that mean
// nothing — an empty query, an empty handle, a ref carrying probeID. Nothing
// happens as a result: implementations must respect ctx and must not block
// (see the package comment), so a provider that *can* perform an operation
// fails on the dead context before it does any work, while a provider that
// structurally cannot returns ErrUnsupported regardless of the context, because
// ErrUnsupported is a permanent structural condition rather than a transient
// one. That difference is the entire signal, and it is the implementation's own
// code answering rather than a list maintained here.
//
// Capabilities are structural, so a caller may probe once and keep the answer.
func Probe(p Provider) Capabilities {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	c := Capabilities{Kinds: []Kind{}}

	_, searchErr := p.Search(ctx, "", KindAll, 1)
	c.Search = !unsupported(searchErr)

	_, statusErr := p.Status(ctx, "")
	c.Progress = !unsupported(statusErr)

	c.Cancel = !unsupported(p.Cancel(ctx, ""))

	for _, kind := range probeKinds {
		_, kindSearchErr := p.Search(ctx, "", kind, 1)
		_, kindRequestErr := p.Request(ctx, MakeRef(p.Name(), kind, probeID))
		if unsupported(kindRequestErr) {
			continue
		}
		c.Request = true
		if c.Search && !unsupported(kindSearchErr) {
			c.Kinds = append(c.Kinds, kind)
		}
	}

	return c
}

func unsupported(err error) bool { return errors.Is(err, ErrUnsupported) }

// DefaultDisplayName turns a registry key into something presentable, for a
// provider that offers no display name of its own and no configured override:
// "my-provider" becomes "My Provider".
//
// It exists so the contract's promise — that display_name is always something a
// client can render — holds for a provider this repository has never heard of.
func DefaultDisplayName(name string) string {
	words := strings.FieldsFunc(name, func(r rune) bool {
		return r == '-' || r == '_' || r == '.' || unicode.IsSpace(r)
	})
	out := make([]string, 0, len(words))
	for _, w := range words {
		runes := []rune(w)
		runes[0] = unicode.ToUpper(runes[0])
		out = append(out, string(runes))
	}
	if len(out) == 0 {
		return name
	}
	return strings.Join(out, " ")
}
