package iam_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2/jwt"
	iamv1 "google.golang.org/api/iam/v1"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const uploadScope = "https://www.googleapis.com/auth/cloud-platform"

// selfSigned returns a PEM certificate for key, valid from from until until.
func selfSigned(t *testing.T, pub, key any, from, until time.Time) []byte {
	t.Helper()

	tmpl := x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "unused"}, NotBefore: from, NotAfter: until}

	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, pub, key)
	if err != nil {
		t.Fatal(err)
	}

	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func rsaKey(t *testing.T, bits int) *rsa.PrivateKey {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatal(err)
	}

	return key
}

func uploadKey(svc *iamv1.Service, account string, data []byte) (*iamv1.ServiceAccountKey, error) {
	return svc.Projects.ServiceAccounts.Keys.Upload(account, &iamv1.UploadServiceAccountKeyRequest{
		PublicKeyData: base64.StdEncoding.EncodeToString(data),
	}).Do()
}

// signIn exchanges a JWT signed with key at the token endpoint. The endpoint
// reads the server clock, so only a server on the real clock can take it.
func signIn(ts *httptest.Server, email, keyID string, key *rsa.PrivateKey) error {
	cfg := jwt.Config{
		Email: email, PrivateKeyID: keyID, Scopes: []string{uploadScope}, TokenURL: ts.URL + "/token",
		PrivateKey: pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}),
	}

	_, err := cfg.TokenSource(context.Background()).Token()

	return err
}

func keyIDOf(k *iamv1.ServiceAccountKey) string { return k.Name[strings.LastIndex(k.Name, "/")+1:] }

func TestUploadServiceAccountKey(t *testing.T) {
	env := newSignEnv(t)
	sa := newSA(t, env.iam, "upload-sa")
	keys := env.iam.Projects.ServiceAccounts.Keys
	from := env.clock.Now().Add(-time.Hour)
	until := from.AddDate(1, 0, 0)

	for _, tc := range []struct {
		bits      int
		algorithm string
	}{{1024, "KEY_ALG_RSA_1024"}, {2048, "KEY_ALG_RSA_2048"}} {
		priv := rsaKey(t, tc.bits)
		cert := selfSigned(t, &priv.PublicKey, priv, from, until)

		up, err := uploadKey(env.iam, sa.Name, cert)
		if err != nil {
			t.Fatal(err)
		}

		if !strings.HasPrefix(up.Name, sa.Name+"/keys/") {
			t.Fatalf("name %q", up.Name)
		}

		got, err := keys.Get(up.Name).PublicKeyType("TYPE_X509_PEM_FILE").Do()
		if err != nil {
			t.Fatal(err)
		}

		if data, _ := base64.StdEncoding.DecodeString(got.PublicKeyData); string(data) != string(cert) {
			t.Fatalf("publicKeyData = %s, want the uploaded certificate", data)
		}

		list, err := keys.List(sa.Name).KeyTypes("USER_MANAGED").Do()
		if err != nil {
			t.Fatal(err)
		}

		var listed *iamv1.ServiceAccountKey

		for _, k := range list.Keys {
			if k.Name == up.Name {
				listed = k
			}
		}

		if listed == nil {
			t.Fatalf("the uploaded key is not listed: %+v", list.Keys)
		}

		for op, k := range map[string]*iamv1.ServiceAccountKey{"upload": up, "get": got, "list": listed} {
			if k.KeyOrigin != "USER_PROVIDED" || k.KeyType != "USER_MANAGED" || k.KeyAlgorithm != tc.algorithm ||
				k.PrivateKeyData != "" || k.PrivateKeyType != "" ||
				k.ValidAfterTime != from.Format(time.RFC3339) || k.ValidBeforeTime != until.Format(time.RFC3339) {
				t.Errorf("%s: %+v, want an uploaded %s key valid %s to %s", op, k, tc.algorithm, from, until)
			}
		}

		if pub := env.x509Keys(sa.Email)[keyIDOf(up)]; pub == nil || !pub.Equal(&priv.PublicKey) {
			t.Fatalf("published key = %v, want the uploaded one", pub)
		}
	}

	// The certificate has run out: the key is no longer valid nor published.
	env.clock.Advance(2 * 366 * 24 * time.Hour)

	for id := range env.x509Keys(sa.Email) {
		if list, err := keys.List(sa.Name).KeyTypes("USER_MANAGED").Do(); err != nil || strings.HasSuffix(list.Keys[0].Name, id) ||
			strings.HasSuffix(list.Keys[1].Name, id) {
			t.Fatalf("an expired key is still published (list error %v)", err)
		}
	}
}

func TestUploadServiceAccountKeyRejections(t *testing.T) {
	env := newSignEnv(t)
	sa := newSA(t, env.iam, "upload-bad")
	keys := env.iam.Projects.ServiceAccounts.Keys
	now := env.clock.Now()
	priv := rsaKey(t, 2048)
	cert := selfSigned(t, &priv.PublicKey, priv, now, now.AddDate(1, 0, 0))

	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	pubDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}

	for name, data := range map[string][]byte{
		"empty":           nil,
		"not PEM":         []byte("nope"),
		"bare public key": pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}),
		"broken cert":     pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("junk")}),
		"EC key":          selfSigned(t, &ec.PublicKey, ec, now, now.AddDate(1, 0, 0)),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := uploadKey(env.iam, sa.Name, data)
			requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")
		})
	}

	_, err = keys.Upload(sa.Name, &iamv1.UploadServiceAccountKeyRequest{PublicKeyData: "%%%"}).Do()
	requireAPIError(t, err, http.StatusBadRequest, "INVALID_ARGUMENT")

	_, err = uploadKey(env.iam, "projects/"+testProject+"/serviceAccounts/ghost@"+testProject+".iam.gserviceaccount.com", cert)
	requireAPIError(t, err, http.StatusNotFound, "NOT_FOUND")

	if list, err := keys.List(sa.Name).Do(); err != nil || len(list.Keys) != 0 {
		t.Fatalf("a refused upload left keys behind: %+v %v", list, err)
	}

	// An unknown custom method on the collection is no key create.
	resp, err := env.ts.Client().Post(env.ts.URL+"/v1/"+sa.Name+"/keys:nope", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("keys:nope = %d, want 404", resp.StatusCode)
	}

	// Uploaded keys count toward the ten keys an account may hold.
	for range 10 {
		if _, err := uploadKey(env.iam, sa.Name, cert); err != nil {
			t.Fatal(err)
		}
	}

	_, err = uploadKey(env.iam, sa.Name, cert)
	requireAPIError(t, err, http.StatusBadRequest, "FAILED_PRECONDITION")
}

// The private half of an uploaded key signs the account in, until the key is
// disabled or expired. It works the same with interceptors on the calls.
func TestUploadedKeySignsIn(t *testing.T) {
	engine := chaos.New(config.RealClock{})
	t.Cleanup(engine.Stop)

	cloud := cloudemu.NewGCP(config.WithGCPProjects(testProject), config.WithInterceptors(engine))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{IAM: cloud.IAM, OAuth: cloud.OAuth}))
	t.Cleanup(ts.Close)

	svc, err := iamv1.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	sa := newSA(t, svc, "upload-signer")
	priv := rsaKey(t, 2048)
	now := time.Now()

	up, err := uploadKey(svc, sa.Name, selfSigned(t, &priv.PublicKey, priv, now.Add(-time.Hour), now.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}

	if err := signIn(ts, sa.Email, keyIDOf(up), priv); err != nil {
		t.Fatalf("sign in with the uploaded key: %v", err)
	}

	if err := signIn(ts, sa.Email, keyIDOf(up), rsaKey(t, 2048)); err == nil {
		t.Fatal("another private key signed in")
	}

	expired, err := uploadKey(svc, sa.Name, selfSigned(t, &priv.PublicKey, priv, now.Add(-2*time.Hour), now.Add(-time.Hour)))
	if err != nil {
		t.Fatal(err)
	}

	if err := signIn(ts, sa.Email, keyIDOf(expired), priv); err == nil {
		t.Fatal("an expired key signed in")
	}

	if _, err := svc.Projects.ServiceAccounts.Keys.Disable(up.Name, &iamv1.DisableServiceAccountKeyRequest{}).Do(); err != nil {
		t.Fatal(err)
	}

	if err := signIn(ts, sa.Email, keyIDOf(up), priv); err == nil {
		t.Fatal("a disabled key signed in")
	}
}
