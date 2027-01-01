package azurestorage_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/data/aztables"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azqueue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
)

const (
	vectorAccount = "vectoracct"
	vectorKey     = "dmVjdG9yLWtleS12ZWN0b3Ita2V5"
	otherKey      = "b3RoZXIta2V5LW90aGVyLWtleQ=="
)

var errCaptured = errors.New("captured")

// capture keeps the request an SDK signed instead of sending it.
type capture struct{ req *http.Request }

func (c *capture) Do(r *http.Request) (*http.Response, error) {
	c.req = r.Clone(context.Background())
	c.req.Host = r.URL.Host

	// The server sees the length as a field and no header, as net/http does.
	if c.req.ContentLength >= 0 {
		c.req.Header.Del("Content-Length")
	}

	return nil, errCaptured
}

func (c *capture) options() azcore.ClientOptions {
	return azcore.ClientOptions{Transport: c, Retry: policy.RetryOptions{MaxRetries: -1}}
}

// TestSharedKeyVectors checks the string to sign against requests the SDKs
// signed.
func TestSharedKeyVectors(t *testing.T) {
	ctx := context.Background()
	c := &capture{}

	blobCred, err := azblob.NewSharedKeyCredential(vectorAccount, vectorKey)
	require.NoError(t, err)
	blobs, err := azblob.NewClientWithSharedKeyCredential("https://vectoracct.blob.core.windows.net/", blobCred,
		&azblob.ClientOptions{ClientOptions: c.options()})
	require.NoError(t, err)

	queueCred, err := azqueue.NewSharedKeyCredential(vectorAccount, vectorKey)
	require.NoError(t, err)
	queues, err := azqueue.NewServiceClientWithSharedKeyCredential("https://127.0.0.1/vectoracct/", queueCred,
		&azqueue.ClientOptions{ClientOptions: c.options()})
	require.NoError(t, err)

	tableCred, err := aztables.NewSharedKeyCredential(vectorAccount, vectorKey)
	require.NoError(t, err)
	tables, err := aztables.NewServiceClientWithSharedKey("https://vectoracct.table.core.windows.net/", tableCred,
		&aztables.ClientOptions{ClientOptions: c.options()})
	require.NoError(t, err)

	value := "a  b"
	prefix := "dir/a b+c&d=e"

	tests := []struct {
		name string
		svc  azurestorage.Service
		call func() error
	}{
		{"container without a body", azurestorage.BlobService, func() error {
			_, err := blobs.CreateContainer(ctx, "ctr", nil)
			return err
		}},
		{"blob with metadata and an escaped name", azurestorage.BlobService, func() error {
			_, err := blobs.UploadBuffer(ctx, "ctr", "dir/a b+ü.txt", []byte("data"),
				&azblob.UploadBufferOptions{Metadata: map[string]*string{"Zeta": &value, "alpha": &value}})
			return err
		}},
		{"list with encoded query values", azurestorage.BlobService, func() error {
			_, err := blobs.NewListBlobsFlatPager("ctr", &azblob.ListBlobsFlatOptions{
				Prefix: &prefix, Include: container.ListBlobsInclude{Metadata: true, Tags: true},
			}).NextPage(ctx)
			return err
		}},
		{"path-style queue message", azurestorage.QueueService, func() error {
			_, err := queues.NewQueueClient("q").EnqueueMessage(ctx, "hello", nil)
			return err
		}},
		{"table entity", azurestorage.TableService, func() error {
			_, err := tables.NewClient("t").GetEntity(ctx, "p", "r 1", nil)
			return err
		}},
		{"table creation", azurestorage.TableService, func() error {
			_, err := tables.CreateTable(ctx, "t", nil)
			return err
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c.req = nil

			require.Error(t, tc.call())
			require.NotNil(t, c.req, "the SDK sent nothing")

			k, ok := azurestorage.ParseSharedKey(c.req)
			require.True(t, ok)
			assert.Equal(t, vectorAccount, k.Account)
			assert.True(t, k.Signs(c.req, tc.svc, vectorKey), "%s %s", c.req.Method, c.req.URL)
			assert.False(t, k.Signs(c.req, tc.svc, otherKey), "another key signs too")

			c.req.URL.Path += "x"
			c.req.URL.RawPath = ""
			assert.False(t, k.Signs(c.req, tc.svc, vectorKey), "another path has the same signature")
		})
	}
}

func TestSharedKeyLite(t *testing.T) {
	r, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://vectoracct.table.core.windows.net/t()", http.NoBody)
	require.NoError(t, err)

	date := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Format(http.TimeFormat)
	r.Header.Set("X-Ms-Date", date)
	r.Header.Set("Authorization", "SharedKeyLite vectoracct:"+azurestorage.Sign(vectorKey, date+"\n/vectoracct/t()"))

	k, ok := azurestorage.ParseSharedKey(r)
	require.True(t, ok)
	assert.True(t, k.Lite)
	assert.True(t, k.Signs(r, azurestorage.TableService, vectorKey))
}

func TestParseSharedKeyRefusesOtherSchemes(t *testing.T) {
	for _, header := range []string{"", "Bearer x", "SharedKey", "SharedKey acct", "SharedKey :sig", "SharedKey acct:"} {
		r, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://a.blob.core.windows.net/", http.NoBody)
		require.NoError(t, err)
		r.Header.Set("Authorization", header)

		_, ok := azurestorage.ParseSharedKey(r)
		assert.False(t, ok, "%q", header)
	}
}
