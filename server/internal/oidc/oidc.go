// Package oidc signs people in through OpenID Connect providers the server
// admin configures — Google, Authentik, Authelia, Keycloak, Pocket ID, anything
// that publishes a discovery document.
//
// myTunes is the relying party, as a *confidential* client: the client secret
// lives on the server and never reaches the app. The app only ever talks to
// myTunes; myTunes talks to the identity provider. See docs/API.md §15 for the
// whole flow and why it is shaped the way it is.
//
// Password sign-in is unaffected and remains the default. OIDC is additive: a
// server with no providers configured behaves exactly as before.
package oidc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/austinarlint/mytunes/server/internal/model"
)

// ProviderConfig is one provider as the admin configured it.
type ProviderConfig struct {
	// Name is the stable id used in URLs and in linked identities. Changing it
	// orphans every identity linked through it, so it is not a display string.
	Name         string
	DisplayName  string
	Issuer       string
	ClientID     string
	ClientSecret string
	Scopes       []string
	// AutoCreate, when set, creates an account with this role for a verified
	// identity that matches no existing account. Empty — the default — means
	// only accounts the admin has created can sign in, which is what a family
	// server wants: being able to sign in to Google is not the same as being
	// invited.
	AutoCreate model.Role
}

// Identity is what a successful sign-in established about the person.
type Identity struct {
	Provider string
	// Subject is the provider's stable id for the person. This, never the
	// email, is what an account is linked by.
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	// PreferredUsername is a hint for naming an auto-created account.
	PreferredUsername string
}

// Provider is a configured identity provider.
//
// Discovery — fetching the issuer's `.well-known/openid-configuration` and its
// signing keys — is done on first use and cached once it succeeds, not at
// boot. The same rule acquisition providers follow: a provider that cannot be
// reached is a provider you cannot sign in with right now, never a server that
// will not start. A failed discovery is retried on the next sign-in attempt.
type Provider struct {
	cfg         ProviderConfig
	redirectURL string

	mu       sync.Mutex
	provider *gooidc.Provider
	verifier *gooidc.IDTokenVerifier
}

// Registry holds the configured providers.
type Registry struct {
	providers map[string]*Provider
	order     []string
}

// ErrUnknownProvider is returned for a provider name that is not configured.
var ErrUnknownProvider = errors.New("oidc: no such provider")

// NewRegistry builds a registry. publicURL is the server's externally reachable
// base URL, from which each provider's callback is derived; it must be the URL
// registered with the identity provider, exactly.
func NewRegistry(publicURL string, configs []ProviderConfig) (*Registry, error) {
	r := &Registry{providers: map[string]*Provider{}}
	if len(configs) == 0 {
		return r, nil
	}
	publicURL = strings.TrimRight(strings.TrimSpace(publicURL), "/")
	if publicURL == "" {
		return nil, errors.New("oidc: MYTUNES_PUBLIC_URL is required when OIDC providers are configured, " +
			"because each provider's redirect URI is built from it")
	}
	for _, c := range configs {
		if c.Name == "" || c.Issuer == "" || c.ClientID == "" {
			return nil, fmt.Errorf("oidc: provider %q needs an issuer and a client id", c.Name)
		}
		if _, dup := r.providers[c.Name]; dup {
			return nil, fmt.Errorf("oidc: provider %q is configured twice", c.Name)
		}
		if c.AutoCreate != "" && c.AutoCreate != model.RoleMember && c.AutoCreate != model.RoleChild {
			// Never admin. An identity provider deciding who administers this
			// server is a privilege escalation waiting for a misconfigured
			// tenant.
			return nil, fmt.Errorf("oidc: provider %q: auto-create may be member or child, not %q",
				c.Name, c.AutoCreate)
		}
		if len(c.Scopes) == 0 {
			c.Scopes = []string{gooidc.ScopeOpenID, "email", "profile"}
		}
		if !contains(c.Scopes, gooidc.ScopeOpenID) {
			c.Scopes = append([]string{gooidc.ScopeOpenID}, c.Scopes...)
		}
		if c.DisplayName == "" {
			c.DisplayName = titleCase(c.Name)
		}
		r.providers[c.Name] = &Provider{
			cfg:         c,
			redirectURL: publicURL + "/api/v1/auth/oidc/" + c.Name + "/callback",
		}
		r.order = append(r.order, c.Name)
	}
	return r, nil
}

// Names lists the configured providers in configuration order.
func (r *Registry) Names() []string {
	if r == nil {
		return nil
	}
	return append([]string(nil), r.order...)
}

// Get returns a provider by name.
func (r *Registry) Get(name string) (*Provider, error) {
	if r == nil {
		return nil, ErrUnknownProvider
	}
	p, ok := r.providers[name]
	if !ok {
		return nil, ErrUnknownProvider
	}
	return p, nil
}

// Public describes the providers for the sign-in screen. Names and display
// names only: nothing here is secret, and the endpoint serving it is public,
// because the sign-in screen has to render before anyone is signed in.
type Public struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
}

// Describe lists the providers for the sign-in screen.
func (r *Registry) Describe() []Public {
	out := []Public{}
	if r == nil {
		return out
	}
	for _, n := range r.order {
		p := r.providers[n]
		out = append(out, Public{Name: p.cfg.Name, DisplayName: p.cfg.DisplayName})
	}
	return out
}

// Config returns the provider's configuration.
func (p *Provider) Config() ProviderConfig { return p.cfg }

// RedirectURL is the callback this server registers with the provider.
func (p *Provider) RedirectURL() string { return p.redirectURL }

func (p *Provider) discover(ctx context.Context) (*gooidc.Provider, *gooidc.IDTokenVerifier, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.provider != nil {
		return p.provider, p.verifier, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	prov, err := gooidc.NewProvider(ctx, p.cfg.Issuer)
	if err != nil {
		return nil, nil, fmt.Errorf("oidc: discovering %s: %w", p.cfg.Issuer, err)
	}
	p.provider = prov
	p.verifier = prov.Verifier(&gooidc.Config{ClientID: p.cfg.ClientID})
	return p.provider, p.verifier, nil
}

func (p *Provider) oauth(prov *gooidc.Provider) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     p.cfg.ClientID,
		ClientSecret: p.cfg.ClientSecret,
		Endpoint:     prov.Endpoint(),
		RedirectURL:  p.redirectURL,
		Scopes:       p.cfg.Scopes,
	}
}

// AuthCodeURL is where to send the browser to start a sign-in.
//
// `verifier` is this server's own PKCE verifier toward the identity provider,
// separate from the one the app uses toward this server. PKCE here protects
// the provider's code on its way back to us; it costs nothing with providers
// that do not require it and is mandatory with the ones that do.
func (p *Provider) AuthCodeURL(ctx context.Context, state, nonce, verifier string) (string, error) {
	prov, _, err := p.discover(ctx)
	if err != nil {
		return "", err
	}
	return p.oauth(prov).AuthCodeURL(state,
		gooidc.Nonce(nonce),
		oauth2.S256ChallengeOption(verifier),
	), nil
}

// Exchange trades the provider's code for tokens and verifies the ID token.
//
// Verification is go-oidc's, deliberately: signature against the provider's
// published keys, issuer, audience, expiry — and the nonce, checked here, which
// is what binds this ID token to the sign-in this server started rather than
// one replayed from somewhere else.
func (p *Provider) Exchange(ctx context.Context, code, verifier, nonce string) (*Identity, error) {
	prov, idVerifier, err := p.discover(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	tok, err := p.oauth(prov).Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, fmt.Errorf("oidc: exchanging the code: %w", err)
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok || raw == "" {
		return nil, errors.New("oidc: the provider returned no id_token")
	}
	idt, err := idVerifier.Verify(ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("oidc: verifying the id_token: %w", err)
	}
	if idt.Nonce != nonce {
		return nil, errors.New("oidc: the id_token nonce does not match this sign-in")
	}

	var claims struct {
		Email             string `json:"email"`
		EmailVerified     any    `json:"email_verified"`
		Name              string `json:"name"`
		PreferredUsername string `json:"preferred_username"`
	}
	if err := idt.Claims(&claims); err != nil {
		return nil, fmt.Errorf("oidc: reading claims: %w", err)
	}

	id := &Identity{
		Provider:          p.cfg.Name,
		Subject:           idt.Subject,
		Email:             strings.TrimSpace(claims.Email),
		EmailVerified:     truthy(claims.EmailVerified),
		Name:              strings.TrimSpace(claims.Name),
		PreferredUsername: strings.TrimSpace(claims.PreferredUsername),
	}

	// Some providers put email only in userinfo, not the ID token. Ask once if
	// it is missing, because email is what lets an admin-created account be
	// matched on first sign-in.
	if id.Email == "" {
		if ui, err := prov.UserInfo(ctx, oauth2.StaticTokenSource(tok)); err == nil {
			var extra struct {
				Email         string `json:"email"`
				EmailVerified any    `json:"email_verified"`
			}
			if ui.Claims(&extra) == nil && ui.Subject == idt.Subject {
				id.Email = strings.TrimSpace(extra.Email)
				id.EmailVerified = truthy(extra.EmailVerified)
			}
		}
	}
	if id.Subject == "" {
		return nil, errors.New("oidc: the id_token has no subject")
	}
	return id, nil
}

// truthy reads `email_verified`, which providers send as a boolean or, in a
// few well-known cases, as the string "true".
func truthy(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return strings.EqualFold(t, "true")
	}
	return false
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func titleCase(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
