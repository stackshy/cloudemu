package azurestorage_test

import (
	"net/url"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/data/aztables"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azqueue"
	queuesas "github.com/Azure/azure-sdk-for-go/sdk/storage/azqueue/sas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
)

// TestSASVectors checks the string to sign against tokens the SDKs signed.
func TestSASVectors(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	expiry := start.Add(time.Hour)

	blobCred, err := azblob.NewSharedKeyCredential(vectorAccount, vectorKey)
	require.NoError(t, err)
	queueCred, err := azqueue.NewSharedKeyCredential(vectorAccount, vectorKey)
	require.NoError(t, err)
	tableCred, err := aztables.NewSharedKeyCredential(vectorAccount, vectorKey)
	require.NoError(t, err)

	encode := func(q interface{ Encode() string }, err error) string {
		require.NoError(t, err)
		return q.Encode()
	}
	blobToken := func(v sas.BlobSignatureValues) string {
		q, err := v.SignWithSharedKey(blobCred)
		return encode(&q, err)
	}

	account, err := sas.AccountSignatureValues{
		StartTime: start, ExpiryTime: expiry, Permissions: "rwl", ResourceTypes: "sco",
	}.SignWithSharedKey(blobCred)
	accountToken := encode(&account, err)

	queue, err := queuesas.QueueSignatureValues{
		QueueName: "q", StartTime: start, ExpiryTime: expiry, Permissions: "ap",
	}.SignWithSharedKey(queueCred)
	queueToken := encode(&queue, err)

	tableToken, err := aztables.SASSignatureValues{
		TableName: "People", StartTime: start, ExpiryTime: expiry, Permissions: "ra",
	}.Sign(tableCred)
	require.NoError(t, err)

	tests := []struct {
		name, token, path string
		svc               azurestorage.Service
		account           bool
	}{
		{name: "account", token: accountToken, svc: azurestorage.BlobService, account: true},
		{name: "blob with response headers", svc: azurestorage.BlobService, path: "ctr/dir/a b", token: blobToken(sas.BlobSignatureValues{
			ContainerName: "ctr", BlobName: "dir/a b", StartTime: start, ExpiryTime: expiry, Permissions: "rw",
			ContentDisposition: "attachment", ContentType: "text/plain", CacheControl: "no-cache", ContentEncoding: "gzip", ContentLanguage: "en",
		})},
		{name: "container", svc: azurestorage.BlobService, path: "ctr", token: blobToken(sas.BlobSignatureValues{
			ContainerName: "ctr", ExpiryTime: expiry, Permissions: "rl", Protocol: sas.ProtocolHTTPS,
		})},
		{name: "container SAS on a snapshot", svc: azurestorage.BlobService, path: "ctr", token: blobToken(sas.BlobSignatureValues{
			ContainerName: "ctr", ExpiryTime: expiry, Permissions: "r",
		}) + "&snapshot=2026-01-02T03%3A04%3A05.0000000Z&versionid=v"},
		{name: "snapshot", svc: azurestorage.BlobService, path: "ctr/b", token: blobToken(sas.BlobSignatureValues{
			ContainerName: "ctr", BlobName: "b", SnapshotTime: start, ExpiryTime: expiry, Permissions: "r",
		}) + "&snapshot=2026-01-02T03%3A04%3A05.0000000Z"},
		{name: "stored access policy", svc: azurestorage.BlobService, path: "ctr", token: blobToken(sas.BlobSignatureValues{
			ContainerName: "ctr", Identifier: "policy",
		})},
		{name: "queue", svc: azurestorage.QueueService, path: "q", token: queueToken},
		{name: "table", svc: azurestorage.TableService, path: "people", token: tableToken},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			q, err := url.ParseQuery(tc.token)
			require.NoError(t, err)

			signedWith := func(q url.Values, path, key string) bool {
				s, ok := azurestorage.ParseSAS(q)
				require.True(t, ok)
				assert.Equal(t, tc.account, s.Account())
				s.Resource = azurestorage.CanonicalizedResource(tc.svc, vectorAccount, path)

				return s.SignedWith(tc.svc, vectorAccount, key)
			}

			assert.True(t, signedWith(q, tc.path, vectorKey), tc.token)
			assert.False(t, signedWith(q, tc.path, otherKey), "another key signs too")

			if !tc.account {
				assert.False(t, signedWith(q, tc.path+"x", vectorKey), "another resource has the same signature")
			}

			q.Set("sp", q.Get("sp")+"d")
			assert.False(t, signedWith(q, tc.path, vectorKey), "added permissions have the same signature")
		})
	}
}

func TestParseSASNeedsASignature(t *testing.T) {
	_, ok := azurestorage.ParseSAS(url.Values{"sp": {"r"}})
	assert.False(t, ok)
}
