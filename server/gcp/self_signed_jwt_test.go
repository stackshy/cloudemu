package gcp_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"testing"
	"time"

	"golang.org/x/oauth2/google"
)

// signClaims signs a JWT with the key file, after edit changed its claims.
func signClaims(t *testing.T, keyJSON []byte, edit func(map[string]any)) string {
	t.Helper()

	cfg, err := google.JWTConfigFromJSON(keyJSON)
	if err != nil {
		t.Fatal(err)
	}

	block, _ := pem.Decode(cfg.PrivateKey)

	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().Unix()
	claims := map[string]any{"iss": cfg.Email, "sub": cfg.Email, "aud": "https://iam.googleapis.com/", "iat": now, "exp": now + 3600}
	edit(claims)

	segment := func(v any) string {
		raw, marshalErr := json.Marshal(v)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}

		return base64.RawURLEncoding.EncodeToString(raw)
	}

	signing := segment(map[string]string{"alg": "RS256", "typ": "JWT", "kid": cfg.PrivateKeyID}) + "." + segment(claims)
	sum := sha256.Sum256([]byte(signing))

	sig, err := rsa.SignPKCS1v15(rand.Reader, key.(*rsa.PrivateKey), crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}

	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

// A self-signed JWT names the API endpoint as its audience, or a scope instead
// of one, and lives for at most an hour from its issue time.
func TestSelfSignedJWTClaimRules(t *testing.T) {
	env := newAuthEnv(t, true)
	keyJSON, _ := env.createKeyFile()
	now := time.Now().Unix()

	set := func(kv ...any) func(map[string]any) {
		return func(c map[string]any) {
			for i := 0; i < len(kv); i += 2 {
				c[kv[i].(string)] = kv[i+1]
			}
		}
	}

	for _, tc := range []struct {
		name string
		edit func(map[string]any)
		want int
	}{
		{"service endpoint", set(), http.StatusOK},
		{"no trailing slash", set("aud", "https://iam.googleapis.com"), http.StatusOK},
		{"regional endpoint", set("aud", "https://us-central1-aiplatform.googleapis.com/"), http.StatusOK},
		{"gRPC service", set("aud", "https://pubsub.googleapis.com/google.pubsub.v1.Publisher"), http.StatusOK},
		{"emulator address", set("aud", env.ts.URL+"/"), http.StatusOK},
		{"scope without aud", func(c map[string]any) { delete(c, "aud"); c["scope"] = cloudScope }, http.StatusOK},
		{"short lifetime", set("exp", now+600), http.StatusOK},
		{"clock slightly ahead", set("iat", now+60, "exp", now+3660), http.StatusOK},
		{"foreign aud", set("aud", "https://example.com/"), http.StatusUnauthorized},
		{"look-alike aud", set("aud", "https://evilgoogleapis.com/"), http.StatusUnauthorized},
		{"aud with foreign host suffix", set("aud", "https://iam.googleapis.com.example.com/"), http.StatusUnauthorized},
		{"plain http googleapis", set("aud", "http://iam.googleapis.com/"), http.StatusUnauthorized},
		{"token endpoint aud", set("aud", "https://oauth2.googleapis.com/token"), http.StatusUnauthorized},
		{"no aud", func(c map[string]any) { delete(c, "aud") }, http.StatusUnauthorized},
		{"24 hour lifetime", set("exp", now+86400), http.StatusUnauthorized},
		{"future iat", set("iat", now+36000, "exp", now+39600), http.StatusUnauthorized},
		{"no iat", func(c map[string]any) { delete(c, "iat") }, http.StatusUnauthorized},
		{"exp before iat", set("iat", now+120, "exp", now+60), http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if code, body := env.getStatus(saBase, signClaims(t, keyJSON, tc.edit)); code != tc.want {
				t.Fatalf("GET = %d %s, want %d", code, body, tc.want)
			}
		})
	}
}
