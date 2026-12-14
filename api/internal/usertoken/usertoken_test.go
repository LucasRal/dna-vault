package usertoken

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const project = "403932236300156931"

var now = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

// provider is a pretend identity provider: a discovery document and a key
// set, served over HTTP like the real one.
type provider struct {
	*httptest.Server
	issuer   string // what the discovery document says; the server's URL by default
	keys     map[string]*rsa.PrivateKey
	keyCalls atomic.Int32
	hosts    []string // the instance-host header of each request
	down     bool
}

func newKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func b64(data []byte) string { return base64.RawURLEncoding.EncodeToString(data) }

func newProvider(t *testing.T) *provider {
	t.Helper()
	p := &provider{keys: map[string]*rsa.PrivateKey{"key-1": newKey(t)}}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.hosts = append(p.hosts, r.Header.Get("x-zitadel-instance-host"))
		if p.down {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			issuer := p.issuer
			if issuer == "" {
				issuer = p.URL
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "jwks_uri": issuer + "/oauth/v2/keys"})
		case "/oauth/v2/keys":
			p.keyCalls.Add(1)
			var keys []map[string]string
			for kid, key := range p.keys {
				keys = append(keys, map[string]string{
					"kty": "RSA", "use": "sig", "alg": "RS256", "kid": kid,
					"n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes()),
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *provider) verifier() *Verifier {
	return New(Settings{Issuer: p.URL, Audience: project, Now: func() time.Time { return now }})
}

// claims are what a good access token says; tests change one thing at a time.
func (p *provider) claims() map[string]any {
	return map[string]any{
		"iss": p.URL, "sub": "user-ada", "aud": []string{"client-1", project},
		"exp": now.Add(time.Hour).Unix(), "iat": now.Add(-time.Minute).Unix(),
	}
}

// sign makes a token: header.payload.signature, each part in base64url.
func sign(t *testing.T, key *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid})
	payload, _ := json.Marshal(claims)
	signed := b64(header) + "." + b64(payload)
	digest := sha256.Sum256([]byte(signed))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return signed + "." + b64(signature)
}

func TestAGoodTokenGivesTheUser(t *testing.T) {
	p := newProvider(t)
	subject, err := p.verifier().Verify(context.Background(), sign(t, p.keys["key-1"], "key-1", p.claims()))
	if err != nil || subject != "user-ada" {
		t.Fatalf("Verify = %q, %v; want user-ada", subject, err)
	}
}

func TestTheAudienceMayBeOneNameOrAList(t *testing.T) {
	p := newProvider(t)
	claims := p.claims()
	claims["aud"] = project
	if _, err := p.verifier().Verify(context.Background(), sign(t, p.keys["key-1"], "key-1", claims)); err != nil {
		t.Fatalf("a token whose audience is our project alone was refused: %v", err)
	}
}

func TestTokensThatMustBeRefused(t *testing.T) {
	p := newProvider(t)
	good, other := p.keys["key-1"], newKey(t)
	with := func(change func(map[string]any)) map[string]any {
		claims := p.claims()
		change(claims)
		return claims
	}
	cases := map[string]string{
		"signed by another key":      sign(t, other, "key-1", p.claims()),
		"expired":                    sign(t, good, "key-1", with(func(c map[string]any) { c["exp"] = now.Add(-time.Second).Unix() })),
		"no expiry":                  sign(t, good, "key-1", with(func(c map[string]any) { delete(c, "exp") })),
		"not valid yet":              sign(t, good, "key-1", with(func(c map[string]any) { c["nbf"] = now.Add(time.Hour).Unix() })),
		"from another issuer":        sign(t, good, "key-1", with(func(c map[string]any) { c["iss"] = "http://elsewhere" })),
		"meant for another audience": sign(t, good, "key-1", with(func(c map[string]any) { c["aud"] = []string{"client-1", "another-project"} })),
		"no audience":                sign(t, good, "key-1", with(func(c map[string]any) { delete(c, "aud") })),
		"no user":                    sign(t, good, "key-1", with(func(c map[string]any) { delete(c, "sub") })),
		"a key nobody published":     sign(t, other, "key-9", p.claims()),
		"not a token":                "hello",
		"empty":                      "",
		"an opaque token":            "V3ry0paque_token-with-no-dots",
		"four parts":                 sign(t, good, "key-1", p.claims()) + ".extra",
	}

	// A payload changed after signing: the signature no longer matches.
	parts := strings.Split(sign(t, good, "key-1", p.claims()), ".")
	forged, _ := json.Marshal(with(func(c map[string]any) { c["sub"] = "user-admin" }))
	cases["payload changed after signing"] = parts[0] + "." + b64(forged) + "." + parts[2]

	// "alg: none": a token that says it needs no signature.
	none, _ := json.Marshal(map[string]string{"alg": "none", "kid": "key-1"})
	payload, _ := json.Marshal(p.claims())
	cases["no signature (alg none)"] = b64(none) + "." + b64(payload) + "."

	// The classic confusion: the token says HS256 (a shared secret) and is
	// signed with our PUBLIC key as that secret. A verifier that believes
	// the header would accept it, since everybody has the public key.
	hs, _ := json.Marshal(map[string]string{"alg": "HS256", "kid": "key-1"})
	signed := b64(hs) + "." + b64(payload)
	mac := hmac.New(sha256.New, x509.MarshalPKCS1PublicKey(&good.PublicKey))
	mac.Write([]byte(signed))
	cases["HS256 signed with the public key"] = signed + "." + b64(mac.Sum(nil))

	v := p.verifier()
	for name, token := range cases {
		t.Run(name, func(t *testing.T) {
			subject, err := v.Verify(context.Background(), token)
			if !errors.Is(err, ErrInvalid) || subject != "" {
				t.Errorf("Verify = %q, %v; want ErrInvalid and no user", subject, err)
			}
		})
	}
}

func TestTheKeysAreFetchedOnceAndKept(t *testing.T) {
	p := newProvider(t)
	v := p.verifier()
	for range 5 {
		if _, err := v.Verify(context.Background(), sign(t, p.keys["key-1"], "key-1", p.claims())); err != nil {
			t.Fatal(err)
		}
	}
	if calls := p.keyCalls.Load(); calls != 1 {
		t.Errorf("the keys were fetched %d times for 5 tokens, want 1", calls)
	}
}

func TestANewKeyAtTheProviderIsPickedUp(t *testing.T) {
	p := newProvider(t)
	clock := now
	v := New(Settings{Issuer: p.URL, Audience: project, Now: func() time.Time { return clock }})
	if _, err := v.Verify(context.Background(), sign(t, p.keys["key-1"], "key-1", p.claims())); err != nil {
		t.Fatal(err)
	}

	// The provider starts signing with a new key (it rotates them).
	p.keys["key-2"] = newKey(t)
	token := sign(t, p.keys["key-2"], "key-2", p.claims())

	// Straight away: the keys were fetched a moment ago, so they are not
	// fetched again. Otherwise anyone could make us call the provider at
	// will, by sending tokens with invented key names.
	if _, err := v.Verify(context.Background(), token); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an unknown key right after a fetch: %v, want ErrInvalid", err)
	}
	if calls := p.keyCalls.Load(); calls != 1 {
		t.Fatalf("the keys were fetched %d times, want 1", calls)
	}

	// A little later, an unknown key name is worth one more look.
	clock = clock.Add(2 * time.Minute)
	if subject, err := v.Verify(context.Background(), token); err != nil || subject != "user-ada" {
		t.Fatalf("after the rotation: %q, %v", subject, err)
	}
	if calls := p.keyCalls.Load(); calls != 2 {
		t.Errorf("the keys were fetched %d times, want 2", calls)
	}
}

func TestAProviderThatDoesNotAnswerIsNotAnInvalidToken(t *testing.T) {
	p := newProvider(t)
	p.down = true
	v := p.verifier()
	token := sign(t, p.keys["key-1"], "key-1", p.claims())

	_, err := v.Verify(context.Background(), token)
	if !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrInvalid) {
		t.Fatalf("with the provider down: %v, want ErrUnavailable", err)
	}

	// The failure is not remembered: when the provider is back, it works.
	p.down = false
	if _, err := v.Verify(context.Background(), token); err != nil {
		t.Fatalf("once the provider is back: %v", err)
	}
}

func TestADiscoveryDocumentFromAnotherIssuerIsRefused(t *testing.T) {
	p := newProvider(t)
	p.issuer = "http://someone-else"
	_, err := p.verifier().Verify(context.Background(), sign(t, p.keys["key-1"], "key-1", p.claims()))
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Verify = %v, want ErrUnavailable: the provider at this address is not the one we were told", err)
	}
}

// Inside Docker the public address (localhost) is the container itself, so
// the API calls the provider at an internal address and names the public
// site in a header. The tokens still say the public issuer.
func TestTheProviderCanBeReachedAtAnInternalAddress(t *testing.T) {
	p := newProvider(t)
	p.issuer = "http://localhost:8081"
	v := New(Settings{Issuer: "http://localhost:8081", InternalURL: p.URL, Audience: project, Now: func() time.Time { return now }})

	claims := p.claims()
	claims["iss"] = "http://localhost:8081"
	subject, err := v.Verify(context.Background(), sign(t, p.keys["key-1"], "key-1", claims))
	if err != nil || subject != "user-ada" {
		t.Fatalf("Verify = %q, %v", subject, err)
	}
	if len(p.hosts) != 2 {
		t.Fatalf("%d requests reached the internal address, want 2 (discovery, keys)", len(p.hosts))
	}
	for _, host := range p.hosts {
		if host != "localhost:8081" {
			t.Errorf("instance-host header = %q, want localhost:8081", host)
		}
	}
}
