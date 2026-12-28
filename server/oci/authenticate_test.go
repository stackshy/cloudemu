package oci_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/oracle/oci-go-sdk/v65/identity"
	"github.com/oracle/oci-go-sdk/v65/objectstorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	ociidentity "github.com/stackshy/cloudemu/v2/providers/oci/identity"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const ociAdminToken = "oci-admin"

// newEnforcedHost starts an OCI server under EnforceAuth and returns its URL
// and the identity provider.
func newEnforcedHost(t *testing.T) (string, *ociidentity.Mock) {
	t.Helper()

	p := ociprovider.New(config.WithEnforceAuth())
	d := ociserver.DriversFrom(p)
	d.AdminToken = ociAdminToken

	ts := httptest.NewServer(ociserver.New(d))
	t.Cleanup(ts.Close)

	return ts.URL, p.Identity.Mock
}

// newKey returns a new RSA key's private PEM and public PEM.
func newKey(t *testing.T) (privatePEM, publicPEM string) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)

	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// signerFor creates a user holding a new API key and returns the SDK
// configuration that signs as that user.
func signerFor(t *testing.T, idm *ociidentity.Mock) (common.ConfigurationProvider, string) {
	t.Helper()

	user, err := idm.CreateOCIUser(t.Context(), iamdriver.OCIPrincipalSpec{
		CompartmentID: config.DefaultTenancyOCID, Name: "signer", Description: "signs OCI calls",
	})
	require.NoError(t, err)

	private, public := newKey(t)

	key, err := idm.UploadAPIKey(t.Context(), user.ID, public)
	require.NoError(t, err)

	return common.NewRawConfigurationProvider(config.DefaultTenancyOCID, user.ID, "us-ashburn-1", key.Fingerprint, private, nil), user.ID
}

func vcnClient(t *testing.T, cp common.ConfigurationProvider, host string) core.VirtualNetworkClient {
	t.Helper()

	c, err := core.NewVirtualNetworkClientWithConfigurationProvider(cp)
	require.NoError(t, err)

	c.Host = host

	return c
}

func createVCN(ctx context.Context, c core.VirtualNetworkClient) (core.CreateVcnResponse, error) {
	return c.CreateVcn(ctx, core.CreateVcnRequest{
		CreateVcnDetails: core.CreateVcnDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), CidrBlock: common.String("10.0.0.0/16"),
		},
		RequestMetadata: sdkMeta,
	})
}

func TestEnforcedOCITakesSignedRequests(t *testing.T) {
	host, idm := newEnforcedHost(t)
	cp, userID := signerFor(t, idm)
	ctx := t.Context()

	vcn := vcnClient(t, cp, host)

	created, err := createVCN(ctx, vcn)
	require.NoError(t, err, "a POST signed with the user's key, body hash included")

	_, err = vcn.GetVcn(ctx, core.GetVcnRequest{VcnId: created.Id, RequestMetadata: sdkMeta})
	require.NoError(t, err)

	iam, err := identity.NewIdentityClientWithConfigurationProvider(cp)
	require.NoError(t, err)

	iam.Host = host

	_, public := newKey(t)

	second, err := iam.UploadApiKey(ctx, identity.UploadApiKeyRequest{
		UserId:              common.String(userID),
		CreateApiKeyDetails: identity.CreateApiKeyDetails{Key: common.String(public)},
		RequestMetadata:     sdkMeta,
	})
	require.NoError(t, err)
	assert.Equal(t, identity.ApiKeyLifecycleStateActive, second.LifecycleState)
	assert.Equal(t, config.DefaultTenancyOCID+"/"+userID+"/"+*second.Fingerprint, *second.KeyId)
	assertRecent(t, second.TimeCreated)

	keys, err := iam.ListApiKeys(ctx, identity.ListApiKeysRequest{UserId: common.String(userID), RequestMetadata: sdkMeta})
	require.NoError(t, err)
	assert.Len(t, keys.Items, 2)

	_, err = iam.UploadApiKey(ctx, identity.UploadApiKeyRequest{
		UserId: common.String(userID), CreateApiKeyDetails: identity.CreateApiKeyDetails{Key: common.String(public)},
		RequestMetadata: sdkMeta,
	})
	assertServiceError(t, err, http.StatusConflict, "Conflict")

	signing, err := cp.KeyFingerprint()
	require.NoError(t, err)

	_, err = iam.DeleteApiKey(ctx, identity.DeleteApiKeyRequest{
		UserId: common.String(userID), Fingerprint: common.String(signing), RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)

	_, err = vcn.GetVcn(ctx, core.GetVcnRequest{VcnId: created.Id, RequestMetadata: sdkMeta})
	assertServiceError(t, err, http.StatusUnauthorized, "NotAuthenticated")
}

// TestSigningKeyLookupIsNotIntercepted: the interceptors see the call of the
// user, not the key lookup of the auth gate.
func TestSigningKeyLookupIsNotIntercepted(t *testing.T) {
	spy := &drivertest.Spy{}
	p := ociprovider.New(config.WithEnforceAuth(), config.WithInterceptors(spy))

	ts := httptest.NewServer(ociserver.New(ociserver.DriversFrom(p)))
	t.Cleanup(ts.Close)

	cp, _ := signerFor(t, p.Identity.Mock)

	_, err := createVCN(t.Context(), vcnClient(t, cp, ts.URL))
	require.NoError(t, err)

	calls := spy.Take()
	assert.NotEmpty(t, calls)
	assert.NotContains(t, calls, "SigningKey")
}

func TestEnforcedOCIRefusesUnknownSigners(t *testing.T) {
	host, idm := newEnforcedHost(t)
	ctx := t.Context()

	private, _ := newKey(t)
	unknown := common.NewRawConfigurationProvider(config.DefaultTenancyOCID, "ocid1.user.oc1..nobody", "us-ashburn-1",
		"aa:bb", private, nil)

	_, err := createVCN(ctx, vcnClient(t, unknown, host))
	assertServiceError(t, err, http.StatusUnauthorized, "NotAuthenticated")

	// A user's real key, named under another tenancy, is not this tenancy's.
	cp, userID := signerFor(t, idm)
	fp, err := cp.KeyFingerprint()
	require.NoError(t, err)

	keyPEM, err := cp.PrivateRSAKey()
	require.NoError(t, err)

	otherTenancy := common.NewRawConfigurationProvider("ocid1.tenancy.oc1..other", userID, "us-ashburn-1", fp,
		string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(keyPEM)})), nil)

	_, err = createVCN(ctx, vcnClient(t, otherTenancy, host))
	assertServiceError(t, err, http.StatusUnauthorized, "NotAuthenticated")

	for name, auth := range map[string]string{
		"no credentials": "",
		"a wrong bearer": "Bearer not-the-admin-token",
		"a forged signature": `Signature version="1",keyId="` + config.DefaultTenancyOCID + `/` + userID + `/` + fp +
			`",algorithm="rsa-sha256",headers="date (request-target) host",signature="AAAA"`,
	} {
		assert.Equal(t, http.StatusUnauthorized, rawStatus(t, host+"/20160918/vcns?compartmentId="+config.DefaultTenancyOCID, auth), name)
	}
}

// TestEnforcedOCIRefusesUnsignedBody: a POST or PUT whose signature leaves out
// the body headers is refused as real OCI refuses it, so the body cannot be
// changed under the signature. Object Storage PUTs are exempt, as the signing
// spec says.
func TestEnforcedOCIRefusesUnsignedBody(t *testing.T) {
	host, idm := newEnforcedHost(t)
	cp, _ := signerFor(t, idm)
	ctx := t.Context()

	vcn := vcnClient(t, cp, host)
	vcn.Signer = common.RequestSignerExcludeBody(cp)

	_, err := createVCN(ctx, vcn)
	assertServiceError(t, err, http.StatusUnauthorized, "NotAuthenticated")

	osc, err := objectstorage.NewObjectStorageClientWithConfigurationProvider(cp)
	require.NoError(t, err)

	osc.Host = host

	ns, err := osc.GetNamespace(ctx, objectstorage.GetNamespaceRequest{RequestMetadata: sdkMeta})
	require.NoError(t, err)

	_, err = osc.CreateBucket(ctx, objectstorage.CreateBucketRequest{
		NamespaceName: ns.Value,
		CreateBucketDetails: objectstorage.CreateBucketDetails{
			Name: common.String("signed"), CompartmentId: common.String(config.DefaultTenancyOCID),
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err, "a POST signed with its body headers")

	_, err = osc.PutObject(ctx, objectstorage.PutObjectRequest{
		NamespaceName: ns.Value, BucketName: common.String("signed"), ObjectName: common.String("a.txt"),
		PutObjectBody: io.NopCloser(strings.NewReader("hello")), ContentLength: common.Int64(5), RequestMetadata: sdkMeta,
	})
	require.NoError(t, err, "PutObject signs only the generic headers")
}

// anonymousSigner signs nothing: the SDK then sends the request without
// credentials, as a browser or curl reads a public object.
type anonymousSigner struct{}

func (anonymousSigner) Sign(*http.Request) error { return nil }

// TestEnforcedOCIServesPublicBucketsAnonymously: under --enforce-auth an
// object in a public bucket is read without credentials, as on real OCI:
// ObjectRead allows GetObject, HeadObject and ListObjects, ObjectReadWithoutList
// the first two. A private bucket answers BucketNotFound as if it did not
// exist, a missing object ObjectNotFound, and writes, bucket reads and bad
// signatures still need a valid signature.
func TestEnforcedOCIServesPublicBucketsAnonymously(t *testing.T) {
	host, idm := newEnforcedHost(t)
	cp, _ := signerFor(t, idm)
	ctx := t.Context()

	osc, err := objectstorage.NewObjectStorageClientWithConfigurationProvider(cp)
	require.NoError(t, err)

	osc.Host = host

	nsResp, err := osc.GetNamespace(ctx, objectstorage.GetNamespaceRequest{RequestMetadata: sdkMeta})
	require.NoError(t, err)

	ns := nsResp.Value

	for name, access := range map[string]objectstorage.CreateBucketDetailsPublicAccessTypeEnum{
		"pub-read":    objectstorage.CreateBucketDetailsPublicAccessTypeObjectread,
		"pub-nolist":  objectstorage.CreateBucketDetailsPublicAccessTypeObjectreadwithoutlist,
		"pub-private": objectstorage.CreateBucketDetailsPublicAccessTypeNopublicaccess,
	} {
		_, err = osc.CreateBucket(ctx, objectstorage.CreateBucketRequest{
			NamespaceName: ns,
			CreateBucketDetails: objectstorage.CreateBucketDetails{
				Name: common.String(name), CompartmentId: common.String(config.DefaultTenancyOCID), PublicAccessType: access,
			},
			RequestMetadata: sdkMeta,
		})
		require.NoError(t, err)

		_, err = osc.PutObject(ctx, objectstorage.PutObjectRequest{
			NamespaceName: ns, BucketName: common.String(name), ObjectName: common.String("hello.txt"),
			PutObjectBody: io.NopCloser(strings.NewReader("hello")), ContentLength: common.Int64(5), RequestMetadata: sdkMeta,
		})
		require.NoError(t, err)
	}

	anon := osc
	anon.Signer = anonymousSigner{}

	get := func(bucket string) error {
		resp, err := anon.GetObject(ctx, objectstorage.GetObjectRequest{
			NamespaceName: ns, BucketName: common.String(bucket), ObjectName: common.String("hello.txt"), RequestMetadata: sdkMeta,
		})
		if err == nil {
			body, _ := io.ReadAll(resp.Content)
			_ = resp.Content.Close()
			assert.Equal(t, "hello", string(body), bucket)
		}

		return err
	}
	head := func(bucket string) error {
		_, err := anon.HeadObject(ctx, objectstorage.HeadObjectRequest{
			NamespaceName: ns, BucketName: common.String(bucket), ObjectName: common.String("hello.txt"), RequestMetadata: sdkMeta,
		})

		return err
	}
	list := func(bucket string) error {
		resp, err := anon.ListObjects(ctx, objectstorage.ListObjectsRequest{
			NamespaceName: ns, BucketName: common.String(bucket), RequestMetadata: sdkMeta,
		})
		if err == nil {
			require.Len(t, resp.Objects, 1, bucket)
			assert.Equal(t, "hello.txt", *resp.Objects[0].Name, bucket)
		}

		return err
	}

	require.NoError(t, get("pub-read"), "GetObject, ObjectRead")
	require.NoError(t, head("pub-read"), "HeadObject, ObjectRead")
	require.NoError(t, list("pub-read"), "ListObjects, ObjectRead")
	require.NoError(t, get("pub-nolist"), "GetObject, ObjectReadWithoutList")
	require.NoError(t, head("pub-nolist"), "HeadObject, ObjectReadWithoutList")
	assertServiceError(t, list("pub-nolist"), http.StatusNotFound, "BucketNotFound")
	assertServiceError(t, get("pub-private"), http.StatusNotFound, "BucketNotFound")
	assertServiceError(t, list("pub-private"), http.StatusNotFound, "BucketNotFound")
	assertServiceError(t, get("missing"), http.StatusNotFound, "BucketNotFound")
	assertStatus(t, head("pub-private"), http.StatusNotFound)
	assertStatus(t, head("missing"), http.StatusNotFound)

	_, err = anon.GetObject(ctx, objectstorage.GetObjectRequest{
		NamespaceName: ns, BucketName: common.String("pub-read"), ObjectName: common.String("nope.txt"), RequestMetadata: sdkMeta,
	})
	assertServiceError(t, err, http.StatusNotFound, "ObjectNotFound")

	_, err = osc.GetObject(ctx, objectstorage.GetObjectRequest{
		NamespaceName: ns, BucketName: common.String("pub-private"), ObjectName: common.String("nope.txt"), RequestMetadata: sdkMeta,
	})
	assertServiceError(t, err, http.StatusNotFound, "ObjectNotFound")

	_, err = osc.GetBucket(ctx, objectstorage.GetBucketRequest{
		NamespaceName: ns, BucketName: common.String("missing"), RequestMetadata: sdkMeta,
	})
	assertServiceError(t, err, http.StatusNotFound, "BucketNotFound")

	_, err = anon.PutObject(ctx, objectstorage.PutObjectRequest{
		NamespaceName: ns, BucketName: common.String("pub-read"), ObjectName: common.String("w.txt"),
		PutObjectBody: io.NopCloser(strings.NewReader("w")), ContentLength: common.Int64(1), RequestMetadata: sdkMeta,
	})
	assertServiceError(t, err, http.StatusUnauthorized, "NotAuthenticated")

	_, err = anon.GetBucket(ctx, objectstorage.GetBucketRequest{
		NamespaceName: ns, BucketName: common.String("pub-read"), RequestMetadata: sdkMeta,
	})
	assertServiceError(t, err, http.StatusUnauthorized, "NotAuthenticated")

	assert.Equal(t, http.StatusUnauthorized, rawStatus(t, host+"/n/"+*ns+"/b/pub-read/o/hello.txt", "Bearer wrong"),
		"a bad credential is refused even for a public object")
}

// assertStatus checks that an SDK call failed with HTTP status.
func assertStatus(t *testing.T, err error, status int) {
	t.Helper()

	svcErr, ok := common.IsServiceError(err)
	require.True(t, ok, "got %v", err)
	assert.Equal(t, status, svcErr.GetHTTPStatusCode())
}

// TestEnforcedOCITakesPARWithoutSignature redeems a pre-authenticated request
// with no signature, as real OCI does: the URL's token is the credential.
func TestEnforcedOCITakesPARWithoutSignature(t *testing.T) {
	host, idm := newEnforcedHost(t)
	cp, _ := signerFor(t, idm)
	ctx := t.Context()

	osc, err := objectstorage.NewObjectStorageClientWithConfigurationProvider(cp)
	require.NoError(t, err)

	osc.Host = host

	ns, err := osc.GetNamespace(ctx, objectstorage.GetNamespaceRequest{RequestMetadata: sdkMeta})
	require.NoError(t, err)

	_, err = osc.CreateBucket(ctx, objectstorage.CreateBucketRequest{
		NamespaceName: ns.Value,
		CreateBucketDetails: objectstorage.CreateBucketDetails{
			Name: common.String("par"), CompartmentId: common.String(config.DefaultTenancyOCID),
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)

	_, err = osc.PutObject(ctx, objectstorage.PutObjectRequest{
		NamespaceName: ns.Value, BucketName: common.String("par"), ObjectName: common.String("a.txt"),
		PutObjectBody: http.NoBody, ContentLength: common.Int64(0), RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)

	par, err := osc.CreatePreauthenticatedRequest(ctx, objectstorage.CreatePreauthenticatedRequestRequest{
		NamespaceName: ns.Value, BucketName: common.String("par"),
		CreatePreauthenticatedRequestDetails: objectstorage.CreatePreauthenticatedRequestDetails{
			Name: common.String("read"), ObjectName: common.String("a.txt"),
			AccessType:  objectstorage.CreatePreauthenticatedRequestDetailsAccessTypeObjectread,
			TimeExpires: &common.SDKTime{Time: time.Now().Add(time.Hour)},
		},
		RequestMetadata: sdkMeta,
	})
	require.NoError(t, err)

	assert.Equal(t, http.StatusOK, rawStatus(t, host+*par.AccessUri, ""), "a PAR URL needs no signature")
	assert.Equal(t, http.StatusNotFound, rawStatus(t, host+"/n/"+*ns.Value+"/b/par/o/a.txt", ""),
		"the object itself is hidden: its bucket is private")
}

func TestEnforcedOCITakesTheAdminToken(t *testing.T) {
	host, _ := newEnforcedHost(t)

	assert.Equal(t, http.StatusOK, rawStatus(t, host+"/20160918/vcns?compartmentId="+config.DefaultTenancyOCID, "Bearer "+ociAdminToken))
}

// TestEnforcedOCINeedsSigningKeys: under EnforceAuth an identity driver that
// cannot look up API signing keys would refuse every signature, so assembly
// fails instead of serving a cloud nobody can sign in to.
func TestEnforcedOCINeedsSigningKeys(t *testing.T) {
	p := ociprovider.New(config.WithEnforceAuth())

	d := ociserver.DriversFrom(p)
	d.Identity = struct{ iamdriver.IAM }{p.Identity}
	assert.Panics(t, func() { ociserver.New(d) }, "an identity driver without OCIAPIKeys")

	d.Identity = nil
	assert.Panics(t, func() { ociserver.New(d) }, "no identity driver")

	d = ociserver.DriversFrom(p)
	d.Identity = struct{ iamdriver.IAM }{p.Identity}
	d.EnforceAuth = false
	assert.NotPanics(t, func() { ociserver.New(d) }, "auth off needs no signing keys")
}

func TestOCIWithoutEnforceAuthTakesAnything(t *testing.T) {
	host := newSDKHost(t)

	_, err := createVCN(t.Context(), vcnClient(t, sdkConfig(t), host))
	require.NoError(t, err, "with auth off any signature is accepted, as before")
	assert.Equal(t, http.StatusOK, rawStatus(t, host+"/20160918/vcns?compartmentId="+config.DefaultTenancyOCID, ""))
}

// rawStatus sends a GET with Authorization header auth ("" sends none).
func rawStatus(t *testing.T, u, auth string) int {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, u, strings.NewReader(""))
	require.NoError(t, err)

	if auth != "" {
		req.Header.Set("Authorization", auth)
	}

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()

	return resp.StatusCode
}
