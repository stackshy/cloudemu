package gcs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestObjectETagEncodesGenerationAndMetageneration(t *testing.T) {
	assert.Equal(t, "CAEQAQ==", objectETag(1, 1))

	raw, err := base64.StdEncoding.DecodeString(objectETag(1766000000000000, 3))
	require.NoError(t, err)
	assert.Equal(t, byte(etagGenerationTag), raw[0])
	assert.Equal(t, byte(3), raw[len(raw)-1])
	assert.NotEqual(t, objectETag(1766000000000000, 3), objectETag(1766000000000000, 4))
}

func TestObjectETagChangesOnMetadataUpdateAndRewrite(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bkt"))
	require.NoError(t, m.PutObject(ctx, "bkt", "o", []byte("data"), "text/plain", nil))

	first, err := m.HeadObject(ctx, "bkt", "o")
	require.NoError(t, err)

	mt := "v"
	upd, err := m.UpdateObjectGCS(ctx, "bkt", "o", driver.GCSObjectUpdate{Metadata: map[string]*string{"k": &mt}}, driver.GCSPrecondition{})
	require.NoError(t, err)
	assert.NotEqual(t, first.ETag, upd.ETag, "metadata-only update changes the etag")

	require.NoError(t, m.PutObject(ctx, "bkt", "o", []byte("data"), "text/plain", nil))

	again, err := m.HeadObject(ctx, "bkt", "o")
	require.NoError(t, err)
	assert.NotEqual(t, first.ETag, again.ETag, "a new generation changes the etag even for identical bytes")
}

func TestUpdateObjectReplaceClearsOmittedProperties(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bkt"))
	require.NoError(t, m.PutObject(ctx, "bkt", "o", []byte("d"), "text/plain", nil))

	cc, a, b := "no-cache", "1", "2"
	_, err := m.UpdateObjectGCS(ctx, "bkt", "o", driver.GCSObjectUpdate{
		CacheControl: &cc, Metadata: map[string]*string{"a": &a, "b": &b},
	}, driver.GCSPrecondition{})
	require.NoError(t, err)

	patched, err := m.UpdateObjectGCS(ctx, "bkt", "o", driver.GCSObjectUpdate{Metadata: map[string]*string{"c": &a}}, driver.GCSPrecondition{})
	require.NoError(t, err)
	assert.Equal(t, "no-cache", patched.CacheControl)
	assert.Equal(t, map[string]string{"a": "1", "b": "2", "c": "1"}, patched.Metadata)

	replaced, err := m.UpdateObjectGCS(ctx, "bkt", "o", driver.GCSObjectUpdate{
		Replace: true, Metadata: map[string]*string{"c": &a},
	}, driver.GCSPrecondition{})
	require.NoError(t, err)
	assert.Empty(t, replaced.CacheControl)
	assert.Equal(t, map[string]string{"c": "1"}, replaced.Metadata)
	assert.Equal(t, "text/plain", replaced.ContentType, "content type is kept when omitted")
}

func TestDefaultBucketIAMPolicyHasLegacyBindings(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bkt"))

	raw, err := m.BucketIAMPolicy(ctx, "bkt")
	require.NoError(t, err)

	var policy struct {
		Etag     string `json:"etag"`
		Bindings []struct {
			Role    string   `json:"role"`
			Members []string `json:"members"`
		} `json:"bindings"`
	}

	require.NoError(t, json.Unmarshal(raw, &policy))
	assert.Equal(t, "CAE=", policy.Etag)
	require.Len(t, policy.Bindings, 4)
	assert.Equal(t, "roles/storage.legacyBucketOwner", policy.Bindings[0].Role)
	assert.Len(t, policy.Bindings[0].Members, 2)

	_, err = m.BucketIAMPolicy(ctx, "missing")
	requireCode(t, err, cerrors.NotFound)

	// Setting the policy against the default etag still succeeds and bumps it.
	out, err := m.CompareAndSetBucketIAMPolicy(ctx, "bkt", "CAE=", []byte(`{"bindings":[]}`))
	require.NoError(t, err)
	assert.Contains(t, string(out), "CAI=")
}

func TestComposedObjectHasCRC32COnly(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bkt"))
	require.NoError(t, m.PutObject(ctx, "bkt", "a", []byte("he"), "text/plain", nil))
	require.NoError(t, m.PutObject(ctx, "bkt", "b", []byte("llo"), "text/plain", nil))

	out, err := m.ComposeObjectGCS(ctx, "bkt", "c",
		[]driver.GCSComposeSource{{Key: "a"}, {Key: "b"}}, "", nil, driver.GCSPrecondition{})
	require.NoError(t, err)
	assert.Empty(t, out.MD5, "a composite object has no md5Hash")
	assert.NotEmpty(t, out.CRC32C)

	head, err := m.HeadObject(ctx, "bkt", "c")
	require.NoError(t, err)
	assert.Empty(t, head.MD5)
}

func TestBucketIAMPolicyVersion(t *testing.T) {
	const condition = `"condition":{"title":"t","expression":"true"}`

	bindings := func(extra string) string {
		return `"bindings":[{"role":"roles/storage.objectViewer","members":["user:a@example.com"]` + extra + `}]`
	}

	ctx := context.Background()
	m := newTestMock()

	require.NoError(t, m.CreateBucket(ctx, "bkt"))

	// Conditions need version 3; a missing version is version 1.
	for doc, version := range map[string]string{
		`{` + bindings(","+condition) + `}`:             "1",
		`{"version":2,` + bindings(","+condition) + `}`: "2",
	} {
		_, err := m.CompareAndSetBucketIAMPolicy(ctx, "bkt", "", []byte(doc))
		requireCode(t, err, cerrors.InvalidArgument)
		assert.Equal(t, "The policy version is "+version+", but bindings with a condition need version 3 or greater.",
			cerrors.Message(err))
	}

	out, err := m.CompareAndSetBucketIAMPolicy(ctx, "bkt", "", []byte(`{`+bindings("")+`}`))
	require.NoError(t, err)
	assert.Contains(t, string(out), `"version":1`)

	one, three := int64(1), int64(3)

	_, err = m.BucketIAMPolicyAtVersionGCS(ctx, "bkt", nil)
	require.NoError(t, err)

	uniform := true
	require.NoError(t, m.SetBucketIAMConfigGCS(ctx, "bkt", &uniform, ""))

	out, err = m.CompareAndSetBucketIAMPolicy(ctx, "bkt", "", []byte(`{"version":3,`+bindings(","+condition)+`}`))
	require.NoError(t, err)
	assert.Contains(t, string(out), `"version":3`)

	for _, requested := range []*int64{nil, &one} {
		_, err = m.BucketIAMPolicyAtVersionGCS(ctx, "bkt", requested)
		requireCode(t, err, cerrors.InvalidArgument)

		var paramErr *driver.GCSInvalidParameterError
		require.ErrorAs(t, err, &paramErr)
		assert.Equal(t, "optionsRequestedPolicyVersion is 1, but the policy of bucket bkt has IAM Conditions, "+
			"which need version 3 or greater.", cerrors.Message(err))
	}

	got, err := m.BucketIAMPolicyAtVersionGCS(ctx, "bkt", &three)
	require.NoError(t, err)
	assert.JSONEq(t, string(out), string(got))

	_, err = m.BucketIAMPolicyAtVersionGCS(ctx, "missing", &three)
	requireCode(t, err, cerrors.NotFound)
}

func TestPrepareBucketIAMPolicyGCS(t *testing.T) {
	const binding = `{"role":"roles/storage.objectViewer","members":["user:a@example.com"],` +
		`"condition":{"title":"t","expression":"true"}}`

	out, err := prepareBucketIAMPolicy([]byte(`{"etag":"CAE=","bindings":[]}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"etag":"CAE=","version":1,"bindings":[]}`, string(out))

	out, err = prepareBucketIAMPolicy([]byte(`{"version":3,"bindings":[` + binding + `]}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"version":3,"bindings":[`+binding+`]}`, string(out))

	for _, bad := range []string{
		`{"bindings":[` + binding + `]}`,
		`{"bindings":[{"role":"roles/storage.objectViewer","members":["nobody"]}]}`,
		`not json`,
	} {
		_, err = prepareBucketIAMPolicy([]byte(bad))
		requireCode(t, err, cerrors.InvalidArgument)
	}
}

func TestBucketIAMNullPolicy(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()
	require.NoError(t, m.CreateBucket(ctx, "iam-null"))
	before, err := m.BucketIAMPolicy(ctx, "iam-null")
	require.NoError(t, err)
	_, err = m.CompareAndSetBucketIAMPolicy(ctx, "iam-null", "", []byte(" null "))
	requireCode(t, err, cerrors.InvalidArgument)
	after, err := m.BucketIAMPolicy(ctx, "iam-null")
	require.NoError(t, err)
	assert.JSONEq(t, string(before), string(after))
}
