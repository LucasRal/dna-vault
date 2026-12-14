// Package usertoken checks the access token of a signed-in user.
//
// The token is a JWT: three parts separated by dots, each in base64url.
//
//	header     {"alg":"RS256","kid":"..."}   how it is signed, with which key
//	payload    {"iss":..,"sub":..,"aud":..}  the claims: who, for whom, until when
//	signature  the provider's signature over "header.payload"
//
// The API never asks the provider "is this token good?" for each request.
// The provider signs with a PRIVATE key that never leaves it, and publishes
// the matching PUBLIC keys. Anyone can check a signature with a public key;
// nobody can make one. So the API fetches the public keys once, keeps them,
// and checks every token by itself.
//
// A token is accepted when all of this holds:
//
//  1. it is signed with RS256 by a key the provider publishes;
//  2. "iss" is our provider;
//  3. "aud" contains our project: the token was issued FOR this API;
//  4. "exp" is in the future (and "nbf", when present, in the past);
//  5. "sub", the user's id, is there.
//
// Only the standard library is used: a JWT check is small enough to read in
// one sitting, and reading it is the point of this lesson.
package usertoken

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

var (
	// ErrInvalid: the token is not acceptable. The caller answers 401.
	ErrInvalid = errors.New("the token is not valid")
	// ErrUnavailable: the token could not be checked, because the provider's
	// keys could not be fetched. The token may be fine: the caller answers
	// 503, and the user is not signed out for our own outage.
	ErrUnavailable = errors.New("the identity provider cannot be reached")
)

// Settings say which provider to trust and which tokens are for us.
type Settings struct {
	Issuer      string // the provider's public address, exactly as in "iss"
	InternalURL string // where this process reaches the provider, if different
	Audience    string // our project's id: tokens must be meant for it
	Client      *http.Client
	Now         func() time.Time
}

// Verifier checks tokens. One is made at start-up and shared by every
// request: its methods are safe to call at the same time.
type Verifier struct {
	settings Settings

	// GO (mutex): requests run at the same time, and they all read the key
	// set. A mutex lets one of them at a time touch what it protects.
	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey // by key id ("kid")
	fetched time.Time                 // when the keys were last fetched
}

// refetchAfter is how long the keys are trusted before an unknown key id is
// worth another fetch. See keyFor.
const refetchAfter = time.Minute

// leeway forgives a small difference between our clock and the provider's,
// for a token that says "not before".
const leeway = 30 * time.Second

func New(settings Settings) *Verifier {
	if settings.Client == nil {
		settings.Client = &http.Client{Timeout: 5 * time.Second}
	}
	if settings.Now == nil {
		settings.Now = time.Now
	}
	return &Verifier{settings: settings}
}

// Verify returns the user's id ("sub") if the token is acceptable.
func (v *Verifier) Verify(ctx context.Context, raw string) (string, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		// Not a JWT. The provider issues opaque access tokens unless the
		// application asks for the JWT type.
		return "", invalid("it is not in three parts")
	}

	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := decodePart(parts[0], &header); err != nil {
		return "", invalid("its header cannot be read")
	}
	// The algorithm is OURS to choose, not the token's. A verifier that
	// obeys the header accepts "none" (no signature at all), or "HS256"
	// signed with our public key used as a shared secret. Both are classic
	// attacks; both stop here.
	if header.Alg != "RS256" {
		return "", invalid("it is signed with %q, only RS256 is accepted", header.Alg)
	}

	key, err := v.keyFor(ctx, header.Kid)
	if err != nil {
		return "", err
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", invalid("its signature cannot be read")
	}
	// What was signed is the text "header.payload" exactly as received.
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature); err != nil {
		return "", invalid("its signature does not match")
	}

	// Only now is the payload worth reading: before the signature is
	// checked, anybody could have written it.
	var claims struct {
		Issuer   string   `json:"iss"`
		Subject  string   `json:"sub"`
		Audience audience `json:"aud"`
		Expires  *float64 `json:"exp"`
		NotUntil *float64 `json:"nbf"`
	}
	if err := decodePart(parts[1], &claims); err != nil {
		return "", invalid("its payload cannot be read")
	}
	now := v.settings.Now()
	switch {
	case claims.Issuer != v.settings.Issuer:
		return "", invalid("it comes from %q", claims.Issuer)
	case !claims.Audience.contains(v.settings.Audience):
		// A real token of our provider, issued for another application,
		// must not open this one.
		return "", invalid("it is not meant for this API")
	case claims.Expires == nil:
		return "", invalid("it has no expiry")
	case !now.Before(unix(*claims.Expires)):
		// No leeway here: the portal renews a token 30 seconds early.
		return "", invalid("it has expired")
	case claims.NotUntil != nil && now.Add(leeway).Before(unix(*claims.NotUntil)):
		return "", invalid("it is not valid yet")
	case claims.Subject == "":
		return "", invalid("it names no user")
	}
	return claims.Subject, nil
}

// keyFor returns the provider's public key with this id.
//
// Keys are fetched at the first token and kept. The provider replaces its
// keys from time to time, so an id we do not know may be a new key: that is
// worth one more fetch, but only if the last one is not too recent.
// Otherwise anyone could make this API call the provider at will, by sending
// tokens with invented key ids.
func (v *Verifier) keyFor(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if key, ok := v.keys[kid]; ok {
		return key, nil
	}
	if v.keys != nil && v.settings.Now().Sub(v.fetched) < refetchAfter {
		return nil, invalid("it is signed by a key the provider does not publish")
	}
	keys, err := v.fetchKeys(ctx)
	if err != nil {
		// Nothing is remembered: the next request tries again.
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	v.keys, v.fetched = keys, v.settings.Now()
	if key, ok := v.keys[kid]; ok {
		return key, nil
	}
	return nil, invalid("it is signed by a key the provider does not publish")
}

// fetchKeys reads the provider's discovery document, then its key set.
func (v *Verifier) fetchKeys(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	var discovery struct {
		Issuer  string `json:"issuer"`
		KeysURL string `json:"jwks_uri"`
	}
	if err := v.getJSON(ctx, v.settings.Issuer+"/.well-known/openid-configuration", &discovery); err != nil {
		return nil, err
	}
	// The provider at this address must be the one we were told to trust.
	if discovery.Issuer != v.settings.Issuer {
		return nil, fmt.Errorf("the provider says it is %q, the setting says %q", discovery.Issuer, v.settings.Issuer)
	}
	// The keys must come from the provider itself: a key set hosted
	// anywhere else would let that place sign tokens for us.
	if !strings.HasPrefix(discovery.KeysURL, v.settings.Issuer+"/") {
		return nil, fmt.Errorf("the key set is not at the provider's address: %q", discovery.KeysURL)
	}

	var set struct {
		Keys []struct {
			Kty string `json:"kty"`
			Use string `json:"use"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := v.getJSON(ctx, discovery.KeysURL, &set); err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" || (k.Use != "" && k.Use != "sig") {
			continue
		}
		// An RSA public key is two numbers: the modulus n and the exponent e.
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		if errN != nil || errE != nil || len(n) < 256 || len(e) == 0 || len(e) > 4 {
			continue // unreadable, or shorter than 2048 bits
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	if len(keys) == 0 {
		return nil, errors.New("the provider publishes no usable key")
	}
	return keys, nil
}

// getJSON fetches one of the provider's documents.
//
// The address is always written with the PUBLIC issuer. When this process
// reaches the provider somewhere else (inside Docker, "localhost" is the
// container itself), the request goes to that internal address and a header
// names the public site, which is how the provider knows who is asked for.
func (v *Verifier) getJSON(ctx context.Context, address string, into any) error {
	target := address
	if v.settings.InternalURL != "" {
		target = v.settings.InternalURL + strings.TrimPrefix(address, v.settings.Issuer)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	if v.settings.InternalURL != "" {
		if public, err := url.Parse(v.settings.Issuer); err == nil {
			request.Header.Set("x-zitadel-instance-host", public.Host)
		}
	}
	response, err := v.settings.Client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", target, response.StatusCode)
	}
	// One megabyte is far more than these documents need.
	return json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(into)
}

// audience reads "aud", which the standard allows as one name or a list.
type audience []string

func (a *audience) UnmarshalJSON(data []byte) error {
	var one string
	if err := json.Unmarshal(data, &one); err == nil {
		*a = audience{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(data, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

func (a audience) contains(name string) bool {
	for _, each := range a {
		if each == name {
			return true
		}
	}
	return false
}

func decodePart(part string, into any) error {
	data, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, into)
}

func unix(seconds float64) time.Time { return time.Unix(int64(seconds), 0) }

// invalid wraps ErrInvalid with the reason. The reason is for our log: the
// caller of the API is told only that the token was refused.
func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, args...)...)
}
