package ocirest_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
)

const sigKeyID = "ocid1.tenancy.oc1..t/ocid1.user.oc1..u/aa:bb"

// newSigner returns an RSA key and the oci-go-sdk signer that signs with it.
func newSigner(t *testing.T) (*rsa.PrivateKey, common.HTTPRequestSigner) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	return key, common.DefaultRequestSigner(sdkKeyProvider(key))
}

// bodylessSigner is the oci-go-sdk signer that leaves the body headers out,
// the way the SDK signs PutObject and UploadPart.
func bodylessSigner(key *rsa.PrivateKey) common.HTTPRequestSigner {
	return common.RequestSignerExcludeBody(sdkKeyProvider(key))
}

func sdkKeyProvider(key *rsa.PrivateKey) common.ConfigurationProvider {
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})

	return common.NewRawConfigurationProvider("ocid1.tenancy.oc1..t", "ocid1.user.oc1..u", "us-ashburn-1", "aa:bb", string(keyPEM), nil)
}

// signed builds a request the way the server sees it, with the headers the
// SDK client sets, and signs it with the SDK signer.
func signed(t *testing.T, signer common.HTTPRequestSigner, method, target, body string) *http.Request {
	t.Helper()

	r := httptest.NewRequest(method, "http://iaas.us-ashburn-1.oci.local"+target, strings.NewReader(body))
	r.Header.Set("Date", time.Now().UTC().Format(http.TimeFormat))

	if body != "" {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Content-Length", strconv.Itoa(len(body)))
	}

	require.NoError(t, signer.Sign(r))

	return r
}

func verify(t *testing.T, r *http.Request, body string, pub *rsa.PublicKey, now time.Time) error {
	t.Helper()

	sig, err := ocirest.ParseSignature(r)
	if err != nil {
		return err
	}

	return sig.Verify(r, []byte(body), pub, now)
}

func TestSDKSignatureVerifies(t *testing.T) {
	key, signer := newSigner(t)
	now := time.Now()

	get := signed(t, signer, http.MethodGet, "/20160918/vcns?compartmentId=ocid1.tenancy.oc1..t&limit=10", "")
	require.NoError(t, verify(t, get, "", &key.PublicKey, now))

	sig, err := ocirest.ParseSignature(get)
	require.NoError(t, err)
	assert.Equal(t, sigKeyID, sig.KeyID)
	assert.Equal(t, "rsa-sha256", sig.Algorithm)
	assert.Equal(t, []string{"date", "(request-target)", "host"}, sig.Headers)

	body := `{"compartmentId":"ocid1.tenancy.oc1..t","cidrBlock":"10.0.0.0/16"}`
	post := signed(t, signer, http.MethodPost, "/20160918/vcns", body)
	require.NoError(t, verify(t, post, body, &key.PublicKey, now), "a signed body")

	patch := signed(t, signer, http.MethodPatch, "/20160918/vcns/ocid1.vcn.oc1..v", body)
	require.NoError(t, verify(t, patch, body, &key.PublicKey, now), "a signed PATCH body")
}

func TestSignatureRejects(t *testing.T) {
	key, signer := newSigner(t)
	other, _ := newSigner(t)
	now := time.Now()
	body := `{"cidrBlock":"10.0.0.0/16"}`

	cases := map[string]struct {
		req  func() *http.Request
		body string
		pub  *rsa.PublicKey
		now  time.Time
		want error
	}{
		"no Authorization": {
			req: func() *http.Request { return httptest.NewRequest(http.MethodGet, "/20160918/vcns", http.NoBody) },
			pub: &key.PublicKey, now: now, want: ocirest.ErrNoSignature,
		},
		"a bearer token": {
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/20160918/vcns", http.NoBody)
				r.Header.Set("Authorization", "Bearer abc")

				return r
			},
			pub: &key.PublicKey, now: now, want: ocirest.ErrNoSignature,
		},
		"a garbage signature": {
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/20160918/vcns", http.NoBody)
				r.Header.Set("Authorization", `Signature keyId="k",signature="!!"`)

				return r
			},
			pub: &key.PublicKey, now: now, want: ocirest.ErrBadSignature,
		},
		"another key": {
			req: func() *http.Request { return signed(t, signer, http.MethodGet, "/20160918/vcns", "") },
			pub: &other.PublicKey, now: now, want: ocirest.ErrSignature,
		},
		"another path": {
			req: func() *http.Request {
				r := signed(t, signer, http.MethodGet, "/20160918/vcns", "")
				r.RequestURI = "/20160918/subnets"

				return r
			},
			pub: &key.PublicKey, now: now, want: ocirest.ErrSignature,
		},
		"another body": {
			req:  func() *http.Request { return signed(t, signer, http.MethodPost, "/20160918/vcns", body) },
			body: `{"cidrBlock":"10.9.0.0/16"}`, pub: &key.PublicKey, now: now, want: ocirest.ErrSignature,
		},
		"a date six minutes old": {
			req: func() *http.Request { return signed(t, signer, http.MethodGet, "/20160918/vcns", "") },
			pub: &key.PublicKey, now: now.Add(6 * time.Minute), want: ocirest.ErrSignature,
		},
		"a date six minutes ahead": {
			req: func() *http.Request { return signed(t, signer, http.MethodGet, "/20160918/vcns", "") },
			pub: &key.PublicKey, now: now.Add(-6 * time.Minute), want: ocirest.ErrSignature,
		},
		"a POST without the body headers": {
			req: func() *http.Request {
				return signed(t, bodylessSigner(key), http.MethodPost, "/20160918/vcns", body)
			},
			body: body, pub: &key.PublicKey, now: now, want: ocirest.ErrSignature,
		},
		"a PUT without the body headers": {
			req: func() *http.Request {
				return signed(t, bodylessSigner(key), http.MethodPut, "/20160918/vcns/ocid1.vcn.oc1..v", body)
			},
			body: body, pub: &key.PublicKey, now: now, want: ocirest.ErrSignature,
		},
		"a PATCH without the body headers": {
			req: func() *http.Request {
				return signed(t, bodylessSigner(key), http.MethodPatch, "/20160918/vcns/ocid1.vcn.oc1..v", body)
			},
			body: body, pub: &key.PublicKey, now: now, want: ocirest.ErrSignature,
		},
		"an Object Storage lifecycle PUT without the body headers": {
			req: func() *http.Request {
				return signed(t, bodylessSigner(key), http.MethodPut, "/n/ns/b/bkt/l", body)
			},
			body: body, pub: &key.PublicKey, now: now, want: ocirest.ErrSignature,
		},
		"an Object Storage namespace PUT without the body headers": {
			req: func() *http.Request {
				return signed(t, bodylessSigner(key), http.MethodPut, "/n/ns", body)
			},
			body: body, pub: &key.PublicKey, now: now, want: ocirest.ErrSignature,
		},
		"an Object Storage PUT on the object collection without the body headers": {
			req: func() *http.Request {
				return signed(t, bodylessSigner(key), http.MethodPut, "/n/ns/b/bkt/o", body)
			},
			body: body, pub: &key.PublicKey, now: now, want: ocirest.ErrSignature,
		},
		"no request target signed": {
			req: func() *http.Request {
				r := signed(t, signer, http.MethodGet, "/20160918/vcns", "")
				r.Header.Set("Authorization", strings.Replace(r.Header.Get("Authorization"), `headers="date (request-target) host"`,
					`headers="date host"`, 1))

				return r
			},
			pub: &key.PublicKey, now: now, want: ocirest.ErrSignature,
		},
	}

	for name, c := range cases {
		err := verify(t, c.req(), c.body, c.pub, c.now)
		assert.ErrorIs(t, err, c.want, name)
	}
}

// TestObjectStoragePutSignsOnlyGenericHeaders: OCI's signing spec lets
// PutObject and UploadPart leave the body headers out, and the SDKs do. Every
// other Object Storage PUT signs them (TestSignatureRejects).
func TestObjectStoragePutSignsOnlyGenericHeaders(t *testing.T) {
	key, _ := newSigner(t)
	body := "object bytes"

	put := signed(t, bodylessSigner(key), http.MethodPut, "/n/ns/b/bkt/o/a.txt", body)
	require.NoError(t, verify(t, put, body, &key.PublicKey, time.Now()), "PutObject")

	part := signed(t, bodylessSigner(key), http.MethodPut, "/n/ns/b/bkt/u/a.txt?uploadId=u1&uploadPartNum=1", body)
	require.NoError(t, verify(t, part, body, &key.PublicKey, time.Now()), "UploadPart")

	nested := signed(t, bodylessSigner(key), http.MethodPut, "/n/ns/b/bkt/o/dir%2Fa.txt", body)
	require.NoError(t, verify(t, nested, body, &key.PublicKey, time.Now()), "PutObject with a slash in the name")
}
