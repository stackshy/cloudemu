package azure

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/data/aztables"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
	azcontainer "github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azqueue"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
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

	p := azureprovider.New(config.WithClock(clock), config.WithAzureSubscriptions(strings.TrimPrefix(goldenSub, "/subscriptions/")))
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

	if host := header["Host"]; host != "" {
		req.Host, req.URL.Path = host, strings.TrimPrefix(req.URL.Path, "/"+storageTestAccount)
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

	batch := e.batch
	multipart := map[string]string{"Content-Type": "multipart/mixed; boundary=b"}

	const permission, failure = "AuthorizationPermissionMismatch", "AuthorizationFailure"

	quoted := quotedDelete(batch(http.MethodDelete, "mine"))
	block := map[string]string{"X-Ms-Blob-Type": "BlockBlob"}

	if _, err := c.UploadBuffer(ctx, "ctr", "old", []byte("data"), nil); err != nil {
		t.Fatal(err)
	}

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
		{"an encoded batch that deletes", http.MethodPost, "$batch?" + grant("tn", "mine", "sp", "au"), quoted,
			multipart, http.StatusForbidden, permission},
		{"a batch that cannot be read", http.MethodPost, "$batch?" + grant("tn", "mine", "sp", "au"), "--b--",
			multipart, http.StatusBadRequest, "InvalidInput"},
		// Without --enforce-auth these limits of a SAS do not hold.
		{"a batch outside the key range", http.MethodPost, "$batch?" + grant("tn", "mine", "sp", "au", "spk", "q"),
			batch(http.MethodPut, "mine"), multipart, http.StatusAccepted, ""},
		{"an account SAS reads a container ACL", http.MethodGet, "ctr?restype=container&comp=acl&" + grant("ss", "b", "srt", "c", "sp", "r"),
			"", nil, http.StatusOK, ""},
		{"blob tags with the read permission", http.MethodGet, "ctr/old?comp=tags&" + grant("sr", "b", "sp", "r"), "", nil, http.StatusOK, ""},
		{"create overwrites", http.MethodPut, "ctr/old?" + grant("sr", "b", "sp", "c"), "new", block, http.StatusCreated, ""},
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

// batch is a table batch with one operation on the entity p, r of table.
func (e *storageAuthEnv) batch(method, table string) string {
	return strings.ReplaceAll("--b\nContent-Type: multipart/mixed; boundary=c\n\n--c\nContent-Type: application/http\n"+
		"Content-Transfer-Encoding: binary\n\n"+method+" "+e.url()+table+"(PartitionKey='p',RowKey='r') HTTP/1.1\n"+
		"Content-Type: application/json\nContent-Length: 33\n\n{\"PartitionKey\":\"p\",\"RowKey\":\"r\"}\n--c--\n\n--b--\n", "\n", "\r\n")
}

// quotedDelete encodes a batch that deletes so that its request line is split.
func quotedDelete(batch string) string {
	batch = strings.Replace(batch, "Encoding: binary", "Encoding: quoted-printable", 1)
	batch = strings.Replace(batch, "DELETE ", "DELETE=\r\n ", 1)

	return strings.ReplaceAll(batch, "='", "=3D'")
}

// signedQuery signs a SAS that reads ctr, or its blob, with the parameters kv.
// With ss it is an account SAS, with tn one for that table.
func (e *storageAuthEnv) signedQuery(kv ...string) string {
	q := url.Values{"sv": {"2022-11-02"}, "sr": {"c"}, "sp": {"r"}, "se": {time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}}
	for i := 0; i < len(kv); i += 2 {
		q.Set(kv[i], kv[i+1])
	}

	path := "/blob/" + storageTestAccount + "/ctr"
	if q.Get("sr") != "c" {
		path += "/blob"
	}

	toSign := []string{
		q.Get("sp"), q.Get("st"), q.Get("se"), path, "", q.Get("sip"), "", q.Get("sv"), q.Get("sr"),
		q.Get("snapshot") + q.Get("versionid"), "", "", "", "", "", "",
	}

	switch {
	case q.Get("ss") != "":
		q.Del("sr")
		toSign = []string{storageTestAccount, q.Get("sp"), q.Get("ss"), q.Get("srt"), q.Get("st"), q.Get("se"), q.Get("sip"), "", q.Get("sv"), "", ""}
	case q.Get("tn") != "":
		q.Del("sr")
		toSign = []string{
			q.Get("sp"), q.Get("st"), q.Get("se"), "/table/" + storageTestAccount + "/" + q.Get("tn"), "", q.Get("sip"), "", q.Get("sv"),
			q.Get("spk"), q.Get("srk"), q.Get("epk"), q.Get("erk"),
		}
	}

	q.Set("sig", azurestorage.Sign(e.key, strings.Join(toSign, "\n")))

	return q.Encode()
}

// TestSignedSASGrants: under --enforce-auth a signed SAS opens no access policy,
// no entity outside its key range, no tags without t, and replaces no blob
// with c alone.
func TestSignedSASGrants(t *testing.T) {
	ctx := context.Background()
	e := newStorageAuthEnv(t, true, config.RealClock{})
	c := e.withBlob(t)

	mine := storagedriver.AzureContainerKey(storageTestAccount, "mine")
	if err := e.cloud.TableStorage.CreateTable(ctx, mine); err != nil {
		t.Fatal(err)
	}

	const permission, failure = "AuthorizationPermissionMismatch", "AuthorizationFailure"

	multipart := map[string]string{"Content-Type": "multipart/mixed; boundary=b"}
	tableHost := map[string]string{"Host": storageTestAccount + ".table.core.windows.net"}
	block := map[string]string{"X-Ms-Blob-Type": "BlockBlob"}
	account := e.signedQuery("ss", "bt", "srt", "sco", "sp", "rwdlacu")
	table := e.signedQuery("tn", "mine", "sp", "raud")

	tests := []struct {
		name, method, target, body string
		header                     map[string]string
		status                     int
		code                       string
	}{
		{"a batch in the key range", http.MethodPost, "$batch?" + e.signedQuery("tn", "mine", "sp", "au", "spk", "p", "epk", "p"),
			e.batch(http.MethodPut, "mine"), multipart, http.StatusAccepted, ""},
		{"a batch outside the key range", http.MethodPost, "$batch?" + e.signedQuery("tn", "mine", "sp", "au", "spk", "q"),
			e.batch(http.MethodPut, "mine"), multipart, http.StatusForbidden, failure},
		{"an encoded batch that deletes", http.MethodPost, "$batch?" + e.signedQuery("tn", "mine", "sp", "r"),
			quotedDelete(e.batch(http.MethodDelete, "mine")), multipart, http.StatusForbidden, permission},
		{"an account SAS reads no container ACL", http.MethodGet, "ctr?restype=container&comp=acl&" + account, "", nil,
			http.StatusForbidden, failure},
		{"an account SAS sets no container ACL", http.MethodPut, "ctr?restype=container&comp=acl&" + account, "",
			map[string]string{"X-Ms-Blob-Public-Access": "container"}, http.StatusForbidden, failure},
		{"a table SAS reads no table ACL", http.MethodGet, "mine?comp=acl&" + table, "", tableHost, http.StatusForbidden, failure},
		{"a table SAS sets no table ACL", http.MethodPut, "mine?comp=acl&" + table, "<SignedIdentifiers/>", tableHost,
			http.StatusForbidden, failure},
		{"blob tags need the tag permission", http.MethodGet, "ctr/blob?comp=tags&" + e.signedQuery("sp", "rw"), "", nil,
			http.StatusForbidden, permission},
		{"blob tags with the tag permission", http.MethodGet, "ctr/blob?comp=tags&" + e.signedQuery("sp", "t"), "", nil, http.StatusOK, ""},
		{"create does not overwrite", http.MethodPut, "ctr/blob?" + e.signedQuery("sp", "c"), "new", block,
			http.StatusForbidden, "UnauthorizedBlobOverwrite"},
		{"create makes a new blob", http.MethodPut, "ctr/new?" + e.signedQuery("sp", "c"), "new", block, http.StatusCreated, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status, code := e.call(t, tc.method, tc.target, tc.body, tc.header)
			if status != tc.status || code != tc.code {
				t.Errorf("%d %q, want %d %q", status, code, tc.status, tc.code)
			}
		})
	}

	if _, err := c.ServiceClient().NewContainerClient("ctr").GetAccessPolicy(ctx, nil); err != nil {
		t.Errorf("the account key reads the ACL: %v", err)
	}
}

// TestAnonymousQueueAndTable: only blobs can be public, so a queue or table
// client without credentials is refused, also for an account that does not
// exist.
func TestAnonymousQueueAndTable(t *testing.T) {
	ctx := context.Background()
	e := newStorageAuthEnv(t, true, config.RealClock{})
	opts := sdkconfig.AzureClientOptions(e.srv.URL, e.srv.Client()).ClientOptions

	for _, account := range []string{storageTestAccount, "nosuchacct"} {
		base := e.srv.URL + "/" + account + "/"

		q, err := azqueue.NewQueueClientWithNoCredential(base+"que", &azqueue.ClientOptions{ClientOptions: opts})
		if err != nil {
			t.Fatal(err)
		}

		if _, err := q.PeekMessages(ctx, nil); !refusedStatus(err) {
			t.Errorf("an anonymous queue read of %s: err = %v, want 401 or 403", account, err)
		}

		tbl, err := aztables.NewClientWithNoCredential(base+"tbl", &aztables.ClientOptions{ClientOptions: opts})
		if err != nil {
			t.Fatal(err)
		}

		if _, err := tbl.NewListEntitiesPager(nil).NextPage(ctx); !refusedStatus(err) {
			t.Errorf("an anonymous table query of %s: err = %v, want 401 or 403", account, err)
		}
	}
}

func refusedStatus(err error) bool {
	var respErr *azcore.ResponseError

	return errors.As(err, &respErr) && (respErr.StatusCode == http.StatusUnauthorized || respErr.StatusCode == http.StatusForbidden)
}

func (e *storageAuthEnv) withBlob(t *testing.T) *azblob.Client {
	t.Helper()

	c := e.blobs(t, e.key)
	for _, name := range []string{"ctr", "private"} {
		if _, err := c.CreateContainer(context.Background(), name, nil); err != nil {
			t.Fatal(err)
		}

		if _, err := c.UploadBuffer(context.Background(), name, "blob", []byte("data"), nil); err != nil {
			t.Fatal(err)
		}
	}

	return c
}

// TestSignedSASWindowAndAddress: a signed SAS needs an expiry that can be read,
// and may be for one address only.
func TestSignedSASWindowAndAddress(t *testing.T) {
	e := newStorageAuthEnv(t, true, config.RealClock{})
	c := e.withBlob(t)

	if err := e.cloud.BlobStorage.SetBlobServiceProperties(context.Background(), storageTestAccount,
		storagedriver.BlobServiceProperties{IsVersioningEnabled: true}); err != nil {
		t.Fatal(err)
	}

	up, err := c.UploadBuffer(context.Background(), "ctr", "blob", []byte("data"), nil)
	if err != nil || up.VersionID == nil {
		t.Fatalf("upload of a version: %v, err = %v", up.VersionID, err)
	}

	tests := []struct {
		name   string
		params []string
		status int
		code   string
	}{
		{"good", nil, http.StatusOK, ""},
		{"no expiry", []string{"se", ""}, http.StatusForbidden, "AuthenticationFailed"},
		{"an expiry in another form", []string{"se", "2020-01-01 00:00"}, http.StatusForbidden, "AuthenticationFailed"},
		{"a start in another form", []string{"st", "yesterday"}, http.StatusForbidden, "AuthenticationFailed"},
		{"the address of the caller", []string{"sip", "127.0.0.0-127.0.0.9"}, http.StatusOK, ""},
		{"another address", []string{"sip", "203.0.113.9"}, http.StatusForbidden, "AuthorizationSourceIPMismatch"},
		{"a version", []string{"sr", "bv", "versionid", *up.VersionID}, http.StatusOK, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if status, code := e.call(t, http.MethodGet, "ctr/blob?"+e.signedQuery(tc.params...), "", nil); status != tc.status || code != tc.code {
				t.Errorf("%d %q, want %d %q", status, code, tc.status, tc.code)
			}
		})
	}
}

// TestSnapshotAndVersionSAS: a container SAS of the SDK opens snapshots, and a
// SAS for one snapshot or version opens nothing else.
func TestSnapshotAndVersionSAS(t *testing.T) {
	ctx := context.Background()
	e := newStorageAuthEnv(t, true, config.RealClock{})

	if err := e.cloud.BlobStorage.SetBlobServiceProperties(ctx, storageTestAccount,
		storagedriver.BlobServiceProperties{IsVersioningEnabled: true}); err != nil {
		t.Fatal(err)
	}

	c := e.withBlob(t)

	snap, err := c.ServiceClient().NewContainerClient("ctr").NewBlobClient("blob").CreateSnapshot(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}

	up, err := c.UploadBuffer(ctx, "ctr", "blob", []byte("live"), nil)
	if err != nil || up.VersionID == nil {
		t.Fatalf("upload of a version: %v, err = %v", up.VersionID, err)
	}

	taken, err := time.Parse("2006-01-02T15:04:05.0000000Z07:00", *snap.Snapshot)
	if err != nil {
		t.Fatal(err)
	}

	cred, err := azblob.NewSharedKeyCredential(storageTestAccount, e.key)
	if err != nil {
		t.Fatal(err)
	}

	read := func(v sas.BlobSignatureValues, snapshot string) error {
		v.ExpiryTime, v.Permissions, v.ContainerName = time.Now().UTC().Add(time.Hour), "r", "ctr"

		q, err := v.SignWithSharedKey(cred)
		if err != nil {
			t.Fatal(err)
		}

		target := e.url() + "ctr/blob?" + q.Encode()
		if snapshot != "" {
			target += "&snapshot=" + url.QueryEscape(snapshot)
		}

		b, err := blob.NewClientWithNoCredential(target,
			&blob.ClientOptions{ClientOptions: sdkconfig.AzureClientOptions(e.srv.URL, e.srv.Client()).ClientOptions})
		if err != nil {
			t.Fatal(err)
		}

		_, err = b.DownloadStream(ctx, nil)

		return err
	}

	for _, tc := range []struct {
		name     string
		values   sas.BlobSignatureValues
		snapshot string
	}{
		{"a container SAS reads the blob", sas.BlobSignatureValues{}, ""},
		{"a container SAS reads a snapshot", sas.BlobSignatureValues{}, *snap.Snapshot},
		{"a blob SAS reads the blob", sas.BlobSignatureValues{BlobName: "blob"}, ""},
		{"a snapshot SAS reads the snapshot", sas.BlobSignatureValues{BlobName: "blob", SnapshotTime: taken}, *snap.Snapshot},
	} {
		if err := read(tc.values, tc.snapshot); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}

	snapshot := func(sp string) string { return e.signedQuery("sr", "bs", "sp", sp, "snapshot", *snap.Snapshot) }
	version := func(sp string) string { return e.signedQuery("sr", "bv", "sp", sp, "versionid", *up.VersionID) }
	other := "&versionid=" + url.QueryEscape(*up.VersionID)
	block := map[string]string{"X-Ms-Blob-Type": "BlockBlob"}

	const failed, failure = "AuthenticationFailed", "AuthorizationFailure"

	for _, tc := range []struct {
		name, method, query string
		header              map[string]string
		status              int
		code                string
	}{
		{"a version SAS reads the version", http.MethodGet, version("r"), nil, http.StatusOK, ""},
		{"a version SAS without its version", http.MethodGet, e.signedQuery("sr", "bv"), nil, http.StatusForbidden, failure},
		{"a snapshot SAS without its snapshot", http.MethodGet, e.signedQuery("sr", "bs"), nil, http.StatusForbidden, failure},
		{"a snapshot SAS on a version", http.MethodGet, snapshot("r") + other, nil, http.StatusForbidden, failure},
		{"a version SAS on a snapshot", http.MethodGet, version("r") + "&snapshot=" + url.QueryEscape(*snap.Snapshot), nil,
			http.StatusForbidden, failure},
		{"a snapshot SAS writes no blob", http.MethodPut, snapshot("w"), block, http.StatusForbidden, failure},
		{"a version SAS writes no metadata", http.MethodPut, "comp=metadata&" + version("w"), nil, http.StatusForbidden, failure},
		{"a container SAS with another key", http.MethodGet, strings.Replace(e.signedQuery(), "sig=", "sig=A", 1), nil,
			http.StatusForbidden, failed},
	} {
		if status, code := e.call(t, tc.method, "ctr/blob?"+tc.query, "new", tc.header); status != tc.status || code != tc.code {
			t.Errorf("%s: %d %q, want %d %q", tc.name, status, code, tc.status, tc.code)
		}
	}
}

// TestBlobSASPermissions: under --enforce-auth the permission follows what the
// handler does. comp is not signed, so it buys nothing where it is ignored.
func TestBlobSASPermissions(t *testing.T) {
	ctx := context.Background()
	e := newStorageAuthEnv(t, true, config.RealClock{})

	if err := e.cloud.BlobStorage.SetBlobServiceProperties(ctx, storageTestAccount,
		storagedriver.BlobServiceProperties{IsVersioningEnabled: true}); err != nil {
		t.Fatal(err)
	}

	c := e.withBlob(t)

	up, err := c.UploadBuffer(ctx, "ctr", "versioned", []byte("data"), nil)
	if err != nil || up.VersionID == nil {
		t.Fatalf("upload of a version: %v, err = %v", up.VersionID, err)
	}

	const mismatch = "AuthorizationPermissionMismatch"

	block := map[string]string{"X-Ms-Blob-Type": "BlockBlob"}
	tier := map[string]string{"X-Ms-Access-Tier": "Cool"}
	acquire := map[string]string{"X-Ms-Lease-Action": "acquire", "X-Ms-Lease-Duration": "-1"}
	breaking := map[string]string{"X-Ms-Lease-Action": "break"}
	account := func(sp string) string { return "&" + e.signedQuery("ss", "b", "srt", "sco", "sp", sp) }
	service := func(sp string) string { return "&" + e.signedQuery("sp", sp) }
	version := "versionid=" + url.QueryEscape(*up.VersionID)

	for _, tc := range []struct {
		name, method, target, query, body string
		header                            map[string]string
		status                            int
	}{
		{"list reads no blob", http.MethodGet, "ctr/blob?comp=list", service("l"), "", nil, http.StatusForbidden},
		{"list heads no blob", http.MethodHead, "ctr/blob?comp=list", service("l"), "", nil, http.StatusForbidden},
		{"tags head no blob", http.MethodHead, "ctr/blob?comp=tags", service("t"), "", nil, http.StatusForbidden},
		{"filter reads no blob", http.MethodGet, "ctr/blob?comp=blobs", service("f"), "", nil, http.StatusForbidden},
		{"read with an ignored comp", http.MethodGet, "ctr/blob?comp=list", service("r"), "", nil, http.StatusOK},
		{"read the block list", http.MethodGet, "ctr/blob?comp=blocklist", service("r"), "", nil, http.StatusOK},
		{"write lists no containers", http.MethodPut, "?comp=list", account("w"), "", nil, http.StatusForbidden},
		{"write finds no blobs", http.MethodPut, "?comp=blobs", account("w"), "", nil, http.StatusForbidden},
		{"list lists containers", http.MethodGet, "?comp=list", account("l"), "", nil, http.StatusOK},

		{"create sets no metadata", http.MethodPut, "ctr/blob?comp=metadata", service("c"), "", nil, http.StatusForbidden},
		{"create sets no properties", http.MethodPut, "ctr/blob?comp=properties", service("c"), "", nil, http.StatusForbidden},
		{"create sets no tier", http.MethodPut, "ctr/blob?comp=tier", service("c"), "", tier, http.StatusForbidden},
		{"create takes no lease", http.MethodPut, "ctr/blob?comp=lease", service("c"), "", acquire, http.StatusForbidden},
		{"create undeletes nothing", http.MethodPut, "ctr/blob?comp=undelete", service("c"), "", nil, http.StatusForbidden},
		{"create writes no page", http.MethodPut, "ctr/blob?comp=page", service("c"), "", nil, http.StatusForbidden},
		{"create sets no container metadata", http.MethodPut, "ctr?restype=container&comp=metadata", account("c"), "", nil, http.StatusForbidden},
		{"create leases no container", http.MethodPut, "ctr?restype=container&comp=lease", account("c"), "", acquire, http.StatusForbidden},
		{"create sets no service properties", http.MethodPut, "?restype=service&comp=properties", account("c"),
			"<StorageServiceProperties/>", nil, http.StatusForbidden},
		{"create makes a container", http.MethodPut, "fresh?restype=container", account("c"), "", nil, http.StatusCreated},
		{"create stages a block", http.MethodPut, "ctr/blocks?comp=block&blockid=YQ%3D%3D", service("c"), "a", nil, http.StatusCreated},
		{"create commits the blocks", http.MethodPut, "ctr/blocks?comp=blocklist", service("c"),
			"<BlockList><Latest>YQ==</Latest></BlockList>", nil, http.StatusCreated},
		{"create takes a snapshot", http.MethodPut, "ctr/blob?comp=snapshot", service("c"), "", nil, http.StatusCreated},
		{"create puts a new blob", http.MethodPut, "ctr/new?x=1", service("c"), "new", block, http.StatusCreated},
		{"write sets metadata", http.MethodPut, "ctr/blob?comp=metadata", service("w"), "", nil, http.StatusOK},

		{"write takes a lease", http.MethodPut, "ctr/blob?comp=lease", service("w"), "", acquire, http.StatusCreated},
		{"delete takes no lease", http.MethodPut, "ctr/blob?comp=lease", service("d"), "", acquire, http.StatusForbidden},
		{"delete breaks a lease", http.MethodPut, "ctr/blob?comp=lease", service("d"), "", breaking, http.StatusAccepted},
		{"write sets no legal hold", http.MethodPut, "ctr/blob?comp=legalhold", service("w"), "", nil, http.StatusForbidden},
		{"the policy permission sets a legal hold", http.MethodPut, "ctr/blob?comp=legalhold", service("i"), "",
			map[string]string{"X-Ms-Legal-Hold": "false"}, http.StatusOK},
		{"delete removes no immutability policy", http.MethodDelete, "ctr/blob?comp=immutabilityPolicies", service("d"), "", nil,
			http.StatusForbidden},
		{"delete removes no version", http.MethodDelete, "ctr/versioned?" + version, service("d"), "", nil, http.StatusForbidden},
		{"delete version removes a version", http.MethodDelete, "ctr/versioned?" + version, service("x"), "", nil, http.StatusAccepted},
	} {
		want := ""
		if tc.status == http.StatusForbidden {
			want = mismatch
		}

		if status, code := e.call(t, tc.method, tc.target+tc.query, tc.body, tc.header); status != tc.status || code != want {
			t.Errorf("%s: %d %q, want %d %q", tc.name, status, code, tc.status, want)
		}
	}
}

// TestPublicContainerTags: a public container shows its blobs to everybody, but
// not their tags. The REST reference asks for authorization there.
func TestPublicContainerTags(t *testing.T) {
	e := newStorageAuthEnv(t, true, config.RealClock{})
	e.withBlob(t)

	if err := e.cloud.BlobStorage.SetContainerAccessPolicy(context.Background(), storagedriver.AzureContainerKey(storageTestAccount, "ctr"),
		publicContainer, nil); err != nil {
		t.Fatal(err)
	}

	for target, want := range map[string]int{
		"ctr/blob":                         http.StatusOK,
		"ctr?restype=container&comp=list":  http.StatusOK,
		"ctr/blob?comp=tags":               http.StatusUnauthorized,
		"ctr?restype=container&comp=blobs": http.StatusUnauthorized,
	} {
		status, _ := e.call(t, http.MethodGet, target, "", map[string]string{"X-Ms-Version": "2022-11-02"})
		if status != want {
			t.Errorf("anonymous GET %s: %d, want %d", target, status, want)
		}
	}
}

// TestCopySourceAuth: the caller of a copy must be able to read its source.
func TestCopySourceAuth(t *testing.T) {
	ctx := context.Background()
	e := newStorageAuthEnv(t, true, config.RealClock{})
	c := e.withBlob(t)

	if _, err := e.cloud.BlobStorage.CreateStorageAccount(ctx, storagedriver.StorageAccountRef{Name: "victimacct"}); err != nil {
		t.Fatal(err)
	}

	secret := storagedriver.AzureContainerKey("victimacct", "ctr")
	if err := e.cloud.BlobStorage.CreateBucket(ctx, secret); err != nil {
		t.Fatal(err)
	}

	if err := e.cloud.BlobStorage.PutObject(ctx, secret, "blob", []byte("top"), "text/plain", nil); err != nil {
		t.Fatal(err)
	}

	target := c.ServiceClient().NewContainerClient("ctr").NewBlobClient("copy")
	if _, err := target.StartCopyFromURL(ctx, e.url()+"private/blob", nil); err != nil {
		t.Errorf("the key of the account of both blobs: %v", err)
	}

	victim := e.srv.URL + "/victimacct/ctr/blob"
	if _, err := target.StartCopyFromURL(ctx, victim, nil); !bloberror.HasCode(err, "CannotVerifyCopySource") {
		t.Errorf("the key of another account: err = %v, want CannotVerifyCopySource", err)
	}

	put := "ctr/copy?" + e.signedQuery("sp", "rw")
	for _, tc := range []struct {
		name, source string
		status       int
		code         string
	}{
		{"a SAS for the target only", e.url() + "private/blob", http.StatusNotFound, "CannotVerifyCopySource"},
		{"a source SAS for another container", e.url() + "private/blob?" + e.signedQuery(), http.StatusForbidden, "AuthenticationFailed"},
		{"a source SAS that does not read", e.url() + "ctr/blob?" + e.signedQuery("sp", "l"), http.StatusForbidden, "AuthorizationPermissionMismatch"},
		{"a list SAS with a comp", e.url() + "ctr/blob?comp=list&" + e.signedQuery("sp", "l"), http.StatusForbidden,
			"AuthorizationPermissionMismatch"},
		{"a tag SAS with a comp", e.url() + "ctr/blob?comp=tags&" + e.signedQuery("sp", "t"), http.StatusForbidden,
			"AuthorizationPermissionMismatch"},
		{"a source SAS", e.url() + "ctr/blob?" + e.signedQuery(), http.StatusAccepted, ""},
	} {
		if status, code := e.call(t, http.MethodPut, put, "", map[string]string{"X-Ms-Copy-Source": tc.source}); status != tc.status || code != tc.code {
			t.Errorf("%s: %d %q, want %d %q", tc.name, status, code, tc.status, tc.code)
		}
	}

	if err := e.cloud.BlobStorage.SetContainerAccessPolicy(ctx, secret, "blob", nil); err != nil {
		t.Fatal(err)
	}

	if _, err := target.StartCopyFromURL(ctx, victim, nil); err != nil {
		t.Errorf("a public source: %v", err)
	}
}

// TestTableSASKeyRange: a table SAS with a key range opens the entities in it
// and no other, for the SDK too.
func TestTableSASKeyRange(t *testing.T) {
	ctx := context.Background()
	e := newStorageAuthEnv(t, true, config.RealClock{})
	opts := &aztables.ClientOptions{ClientOptions: sdkconfig.AzureClientOptions(e.srv.URL, e.srv.Client()).ClientOptions}

	cred, err := aztables.NewSharedKeyCredential(storageTestAccount, e.key)
	if err != nil {
		t.Fatal(err)
	}

	owner, err := aztables.NewClientWithSharedKey(e.url()+"people", cred, opts)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := owner.CreateTable(ctx, nil); err != nil {
		t.Fatal(err)
	}

	entity := func(pk string) []byte { return []byte(`{"PartitionKey":"` + pk + `","RowKey":"r"}`) }

	for _, pk := range []string{"a", "m", "z"} {
		if _, err := owner.AddEntity(ctx, entity(pk), nil); err != nil {
			t.Fatal(err)
		}
	}

	q, err := aztables.SASSignatureValues{
		TableName: "people", ExpiryTime: time.Now().Add(time.Hour), Permissions: (aztables.SASPermissions{Read: true, Add: true}).String(),
		StartPartitionKey: "m", StartRowKey: "a", EndPartitionKey: "m", EndRowKey: "z",
	}.Sign(cred)
	if err != nil {
		t.Fatal(err)
	}

	// aztables signs the range but leaves it out of the token it returns.
	q += "&spk=m&srk=a&epk=m&erk=z"

	c, err := aztables.NewClientWithNoCredential(e.url()+"people?"+q, opts)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.GetEntity(ctx, "m", "r", nil); err != nil {
		t.Errorf("read in the range: %v", err)
	}

	if _, err := c.GetEntity(ctx, "a", "r", nil); !bloberror.HasCode(err, "AuthorizationFailure") {
		t.Errorf("read outside the range: err = %v, want AuthorizationFailure", err)
	}

	if _, err := c.AddEntity(ctx, entity("b"), nil); !bloberror.HasCode(err, "AuthorizationFailure") {
		t.Errorf("insert outside the range: err = %v, want AuthorizationFailure", err)
	}

	top := int32(1)
	total := 0

	for pager := c.NewListEntitiesPager(&aztables.ListEntitiesOptions{Top: &top}); pager.More(); {
		page, err := pager.NextPage(ctx)
		if err != nil {
			t.Fatal(err)
		}

		total += len(page.Entities)

		if page.NextPartitionKey != nil && *page.NextPartitionKey != "m" {
			t.Errorf("the next page starts at %q, outside the range", *page.NextPartitionKey)
		}
	}

	if total != 1 {
		t.Errorf("a query returned %d entities, want the one in the range", total)
	}
}

// TestAccountAccessSettings: an account can refuse its keys and public access.
func TestAccountAccessSettings(t *testing.T) {
	ctx := context.Background()
	e := newStorageAuthEnv(t, true, config.RealClock{})
	c := e.withBlob(t)

	public := azblob.PublicAccessTypeBlob
	if _, err := c.CreateContainer(ctx, "open", &azblob.CreateContainerOptions{Access: &public}); err != nil {
		t.Fatal(err)
	}

	if _, err := c.UploadBuffer(ctx, "open", "blob", []byte("data"), nil); err != nil {
		t.Fatal(err)
	}

	if status, code := e.call(t, http.MethodGet, "open/blob", "", nil); status != http.StatusOK {
		t.Fatalf("anonymous read: %d %s", status, code)
	}

	if status, _ := e.call(t, http.MethodGet, "open?restype=container&comp=acl", "", nil); status != http.StatusNotFound {
		t.Errorf("anonymous read of the ACL: %d, want 404", status)
	}

	off := false
	e.cloud.BlobStorage.SetBucketAttributes(storageTestAccount, storagedriver.AccountAttributes{AllowBlobPublicAccess: &off})

	if status, code := e.call(t, http.MethodGet, "open/blob", "", nil); status != http.StatusConflict || code != "PublicAccessNotPermitted" {
		t.Errorf("anonymous read of an account without public access: %d %s, want 409 PublicAccessNotPermitted", status, code)
	}

	for target, want := range map[string]int{"ctr/blob": http.StatusNotFound, "open/blob": http.StatusConflict} {
		if status, _ := e.call(t, http.MethodGet, target, "", map[string]string{"X-Ms-Version": "2019-07-07"}); status != want {
			t.Errorf("anonymous read of %s with an old version: %d, want %d", target, status, want)
		}

		if status, code := e.call(t, http.MethodGet, target, "", map[string]string{"X-Ms-Version": "2019-12-12"}); status != http.StatusUnauthorized {
			t.Errorf("anonymous read of %s: %d %s, want 401", target, status, code)
		}
	}

	if _, err := c.CreateContainer(ctx, "more", &azblob.CreateContainerOptions{Access: &public}); !bloberror.HasCode(err, "PublicAccessNotPermitted") {
		t.Errorf("a public container: err = %v, want PublicAccessNotPermitted", err)
	}

	if _, err := c.CreateContainer(ctx, "more", nil); err != nil {
		t.Errorf("the refused container was left behind: %v", err)
	}

	policy := &azcontainer.SetAccessPolicyOptions{Access: &public}
	if _, err := c.ServiceClient().NewContainerClient("ctr").SetAccessPolicy(ctx, policy); !bloberror.HasCode(err, "PublicAccessNotPermitted") {
		t.Errorf("a container made public: err = %v, want PublicAccessNotPermitted", err)
	}

	e.cloud.BlobStorage.SetBucketAttributes(storageTestAccount, storagedriver.AccountAttributes{AllowSharedKeyAccess: &off})

	const refused = "KeyBasedAuthenticationNotPermitted"
	if _, err := c.CreateContainer(ctx, "other", nil); !bloberror.HasCode(err, refused) {
		t.Errorf("the account key: err = %v, want %s", err, refused)
	}

	if status, code := e.call(t, http.MethodGet, "ctr/blob?"+e.signedQuery(), "", nil); status != http.StatusForbidden || code != refused {
		t.Errorf("a SAS: %d %s, want 403 %s", status, code, refused)
	}
}

// TestPublicContainerThroughARM: Resource Manager makes no public container in
// an account without public access. Without --enforce-auth it does.
func TestPublicContainerThroughARM(t *testing.T) {
	const (
		group   = goldenSub + "/resourceGroups/rg1"
		account = group + "/providers/Microsoft.Storage/storageAccounts/closedacct"
		ctr     = account + "/blobServices/default/containers/ctr"
		public  = `{"properties":{"publicAccess":"Blob"}}`
	)

	for _, enforce := range []bool{true, false} {
		t.Run(fmt.Sprintf("enforce=%t", enforce), func(t *testing.T) {
			e := newStorageAuthEnv(t, enforce, config.RealClock{})
			srv := e.srv.Config.Handler
			token := emulatorToken(t, srv, "127.0.0.1:4568")

			created, updated := http.StatusCreated, http.StatusOK
			if enforce {
				created, updated = http.StatusConflict, http.StatusConflict
			}

			for _, tc := range []struct {
				method, path, body string
				want               int
			}{
				{http.MethodPut, group + "?api-version=2021-04-01", `{"location":"eastus"}`, http.StatusCreated},
				{http.MethodPut, account + "?api-version=2023-01-01", `{"location":"eastus","sku":{"name":"Standard_LRS"},` +
					`"kind":"StorageV2","properties":{"allowBlobPublicAccess":false}}`, http.StatusOK},
				{http.MethodPut, ctr + "1?api-version=2023-01-01", public, created},
				{http.MethodPut, ctr + "2?api-version=2023-01-01", "{}", http.StatusCreated},
				{http.MethodPatch, ctr + "2?api-version=2023-01-01", public, updated},
			} {
				req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
				req.Host = "127.0.0.1:4568"
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("Content-Type", "application/json")

				rec := httptest.NewRecorder()
				srv.ServeHTTP(rec, req)

				if rec.Code != tc.want {
					t.Errorf("%s %s: %d %s, want %d", tc.method, tc.path, rec.Code, rec.Body, tc.want)
				}
			}
		})
	}
}
