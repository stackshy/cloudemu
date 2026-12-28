package azure

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/data/aztables"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azqueue"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const storageTestAccount = "keyedacct"

// storageAuthEnv is a server under EnforceAuth with one storage account.
type storageAuthEnv struct {
	srv   *httptest.Server
	cloud *azureprovider.Provider
	key   string
}

func newStorageAuthEnv(t *testing.T, enforce bool, clock config.Clock) *storageAuthEnv {
	t.Helper()

	p := azureprovider.New(config.WithClock(clock))
	ctx := context.Background()

	if _, err := p.BlobStorage.CreateStorageAccount(ctx, storagedriver.StorageAccountRef{Name: storageTestAccount}); err != nil {
		t.Fatalf("CreateStorageAccount: %v", err)
	}

	keys, err := p.BlobStorage.ListStorageAccountKeys(ctx, storageTestAccount)
	if err != nil {
		t.Fatalf("ListStorageAccountKeys: %v", err)
	}

	d := DriversFrom(p)
	d.EnforceAuth = enforce

	srv := httptest.NewTLSServer(New(d))
	t.Cleanup(srv.Close)

	return &storageAuthEnv{srv: srv, cloud: p, key: keys[0].Value}
}

func (e *storageAuthEnv) url() string { return e.srv.URL + "/" + storageTestAccount + "/" }

func (e *storageAuthEnv) blobs(t *testing.T, key string) *azblob.Client {
	t.Helper()

	cred, err := azblob.NewSharedKeyCredential(storageTestAccount, key)
	if err != nil {
		t.Fatal(err)
	}

	c, err := azblob.NewClientWithSharedKeyCredential(e.url(), cred,
		&azblob.ClientOptions{ClientOptions: sdkconfig.AzureClientOptions(e.srv.URL, e.srv.Client()).ClientOptions})
	if err != nil {
		t.Fatal(err)
	}

	return c
}

// call sends a request without an Authorization header and returns the status
// and the storage error code.
func (e *storageAuthEnv) call(t *testing.T, method, target, body string, header map[string]string) (status int, code string) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, e.url()+target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	for name, value := range header {
		req.Header.Set(name, value)
	}

	resp, err := e.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	defer resp.Body.Close()

	_, _ = io.Copy(io.Discard, resp.Body)

	return resp.StatusCode, resp.Header.Get("X-Ms-Error-Code")
}

// TestSharedKeyAuth: the three storage SDKs sign in with the account key, and a
// wrong or old key, or an old date, is refused.
func TestSharedKeyAuth(t *testing.T) {
	ctx := context.Background()
	e := newStorageAuthEnv(t, true, config.RealClock{})
	opts := sdkconfig.AzureClientOptions(e.srv.URL, e.srv.Client()).ClientOptions

	if _, err := e.blobs(t, e.key).CreateContainer(ctx, "ctr", nil); err != nil {
		t.Fatalf("azblob: %v", err)
	}

	qc, err := azqueue.NewSharedKeyCredential(storageTestAccount, e.key)
	if err != nil {
		t.Fatal(err)
	}

	queues, err := azqueue.NewServiceClientWithSharedKeyCredential(e.url(), qc, &azqueue.ClientOptions{ClientOptions: opts})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := queues.CreateQueue(ctx, "keyed", nil); err != nil {
		t.Fatalf("azqueue: %v", err)
	}

	tc, err := aztables.NewSharedKeyCredential(storageTestAccount, e.key)
	if err != nil {
		t.Fatal(err)
	}

	tables, err := aztables.NewServiceClientWithSharedKey(e.url(), tc, &aztables.ClientOptions{ClientOptions: opts})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := tables.CreateTable(ctx, "keyed", nil); err != nil {
		t.Fatalf("aztables: %v", err)
	}

	if _, err := e.blobs(t, "d3Jvbmc=").CreateContainer(ctx, "other", nil); !bloberror.HasCode(err, bloberror.AuthenticationFailed) {
		t.Errorf("a wrong key: err = %v, want AuthenticationFailed", err)
	}

	if _, err := e.cloud.BlobStorage.RegenerateStorageAccountKey(ctx, storageTestAccount, "key1"); err != nil {
		t.Fatal(err)
	}

	if _, err := e.blobs(t, e.key).CreateContainer(ctx, "other", nil); !bloberror.HasCode(err, bloberror.AuthenticationFailed) {
		t.Errorf("a rotated key: err = %v, want AuthenticationFailed", err)
	}
}

func TestSharedKeyClockSkew(t *testing.T) {
	e := newStorageAuthEnv(t, true, config.NewFakeClock(time.Now().Add(maxClockSkew+time.Minute)))

	_, err := e.blobs(t, e.key).CreateContainer(context.Background(), "ctr", nil)
	if !bloberror.HasCode(err, bloberror.AuthenticationFailed) {
		t.Fatalf("a request 16 minutes old: err = %v, want AuthenticationFailed", err)
	}
}

// TestStoredAccessPolicyLimits: a SAS that names a stored access policy has the
// permissions and the window of the policy.
func TestStoredAccessPolicyLimits(t *testing.T) {
	ctx := context.Background()
	e := newStorageAuthEnv(t, true, config.RealClock{})
	c := e.blobs(t, e.key)

	if _, err := c.CreateContainer(ctx, "ctr", nil); err != nil {
		t.Fatal(err)
	}

	if _, err := c.UploadBuffer(ctx, "ctr", "blob", []byte("data"), nil); err != nil {
		t.Fatal(err)
	}

	cred, err := azblob.NewSharedKeyCredential(storageTestAccount, e.key)
	if err != nil {
		t.Fatal(err)
	}

	q, err := sas.BlobSignatureValues{ContainerName: "ctr", Identifier: "readers"}.SignWithSharedKey(cred)
	if err != nil {
		t.Fatal(err)
	}

	target := "ctr/blob?" + q.Encode()

	if status, code := e.call(t, http.MethodGet, target, "", nil); status != http.StatusForbidden || code != "AuthenticationFailed" {
		t.Errorf("before the policy exists: %d %s, want 403 AuthenticationFailed", status, code)
	}

	err = e.cloud.BlobStorage.SetContainerAccessPolicy(ctx, storagedriver.AzureContainerKey(storageTestAccount, "ctr"), "",
		[]storagedriver.SignedIdentifier{{ID: "readers", Permission: "r", Expiry: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}})
	if err != nil {
		t.Fatal(err)
	}

	if status, code := e.call(t, http.MethodGet, target, "", nil); status != http.StatusOK {
		t.Errorf("read with the policy: %d %s, want 200", status, code)
	}

	if status, code := e.call(t, http.MethodDelete, target, "", nil); status != http.StatusForbidden || code != "AuthorizationPermissionMismatch" {
		t.Errorf("delete with a read policy: %d %s, want 403 AuthorizationPermissionMismatch", status, code)
	}
}

// TestSASGrants: the limits of a SAS hold with authentication off.
func TestSASGrants(t *testing.T) {
	ctx := context.Background()
	e := newStorageAuthEnv(t, false, config.RealClock{})
	c := e.blobs(t, e.key)

	if _, err := c.CreateContainer(ctx, "ctr", nil); err != nil {
		t.Fatal(err)
	}

	for _, table := range []string{"mine", "theirs"} {
		if status, code := e.call(t, http.MethodPost, "Tables", `{"TableName":"`+table+`"}`,
			map[string]string{"Content-Type": "application/json"}); status != http.StatusCreated {
			t.Fatalf("create table: %d %s", status, code)
		}
	}

	grant := func(kv ...string) string {
		q := url.Values{"sv": {"2022-11-02"}, "sig": {"unchecked"}, "se": {time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}}
		for i := 0; i < len(kv); i += 2 {
			q.Set(kv[i], kv[i+1])
		}

		return q.Encode()
	}

	batch := func(method, table string) string {
		return strings.ReplaceAll("--b\nContent-Type: multipart/mixed; boundary=c\n\n--c\nContent-Type: application/http\n"+
			"Content-Transfer-Encoding: binary\n\n"+method+" "+e.url()+table+"(PartitionKey='p',RowKey='r') HTTP/1.1\n"+
			"Content-Type: application/json\nContent-Length: 33\n\n{\"PartitionKey\":\"p\",\"RowKey\":\"r\"}\n--c--\n\n--b--\n", "\n", "\r\n")
	}
	multipart := map[string]string{"Content-Type": "multipart/mixed; boundary=b"}

	const permission, failure = "AuthorizationPermissionMismatch", "AuthorizationFailure"

	tests := []struct {
		name, method, target, body string
		header                     map[string]string
		status                     int
		code                       string
	}{
		{"a container SAS lists", http.MethodGet, "ctr?restype=container&comp=list&" + grant("sr", "c", "sp", "l"), "", nil, http.StatusOK, ""},
		{"a container SAS deletes no container", http.MethodDelete, "ctr?restype=container&" + grant("sr", "c", "sp", "rwdl"), "", nil,
			http.StatusForbidden, failure},
		{"an account SAS for another service", http.MethodGet, "ctr?restype=container&comp=list&" + grant("ss", "q", "srt", "c", "sp", "l"), "", nil,
			http.StatusForbidden, "AuthorizationServiceMismatch"},
		{"an account SAS for another resource type", http.MethodGet, "ctr?restype=container&comp=list&" + grant("ss", "b", "srt", "o", "sp", "l"),
			"", nil, http.StatusForbidden, "AuthorizationResourceTypeMismatch"},
		{"a batch on the table of the SAS", http.MethodPost, "$batch?" + grant("tn", "mine", "sp", "au"), batch(http.MethodPut, "mine"),
			multipart, http.StatusAccepted, ""},
		{"a batch on another table", http.MethodPost, "$batch?" + grant("tn", "mine", "sp", "au"), batch(http.MethodPut, "theirs"),
			multipart, http.StatusForbidden, failure},
		{"a batch that deletes", http.MethodPost, "$batch?" + grant("tn", "mine", "sp", "au"), batch(http.MethodDelete, "mine"),
			multipart, http.StatusForbidden, permission},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status, code := e.call(t, tc.method, tc.target, tc.body, tc.header)
			if status != tc.status || code != tc.code {
				t.Errorf("%s %s: %d %q, want %d %q", tc.method, tc.target, status, code, tc.status, tc.code)
			}
		})
	}
}
