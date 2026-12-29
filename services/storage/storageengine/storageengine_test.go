package storageengine_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/storage/storageengine"
)

// fakeEngine is an in-memory config.StorageEngine for exercising the helper.
type fakeEngine struct {
	objs   map[string][]byte
	failOn string // op name to fail, for the error-wrapping cases
}

func newFake() *fakeEngine { return &fakeEngine{objs: map[string][]byte{}} }

func key(r config.StorageRef) string { return r.Bucket + "/" + r.Key + "/" + r.Version }

func (f *fakeEngine) Put(_ context.Context, obj config.StorageObject) error {
	if f.failOn == "put" {
		return errors.New("boom")
	}

	f.objs[key(config.StorageRef{Bucket: obj.Bucket, Key: obj.Key, Version: obj.Version})] = obj.Data

	return nil
}

func (f *fakeEngine) Get(_ context.Context, ref config.StorageRef) (config.StorageObject, error) {
	if f.failOn == "get" {
		return config.StorageObject{}, errors.New("boom")
	}

	return config.StorageObject{Bucket: ref.Bucket, Key: ref.Key, Version: ref.Version, Data: f.objs[key(ref)]}, nil
}

func (f *fakeEngine) Delete(_ context.Context, ref config.StorageRef) error {
	if f.failOn == "delete" {
		return errors.New("boom")
	}

	delete(f.objs, key(ref))

	return nil
}

func (f *fakeEngine) Copy(ctx context.Context, dst, src config.StorageRef) error {
	if f.failOn == "copy" {
		return errors.New("boom")
	}

	obj, _ := f.Get(ctx, src)

	return f.Put(ctx, config.StorageObject{Bucket: dst.Bucket, Key: dst.Key, Version: dst.Version, Data: obj.Data})
}

func TestNilEngineIsNoOp(t *testing.T) {
	ctx := t.Context()

	body, err := storageengine.Store(ctx, nil, config.StorageObject{Bucket: "b", Key: "k", Data: []byte("x")})
	require.NoError(t, err)

	_, stored := body.Stored()
	assert.False(t, stored)

	body, err = storageengine.Copy(ctx, nil, config.StorageRef{Bucket: "b", Key: "k2"}, body)
	require.NoError(t, err)

	data, err := storageengine.Load(ctx, nil, body)
	require.NoError(t, err)
	assert.Equal(t, []byte("x"), data)

	storageengine.Retire(ctx, nil, body)
}

func TestRoundTripThroughEngine(t *testing.T) {
	ctx := t.Context()
	eng := newFake()

	body, err := storageengine.Store(ctx, eng, config.StorageObject{Bucket: "b", Key: "k", Data: []byte("hello")})
	require.NoError(t, err)
	assert.EqualValues(t, 5, body.Len())

	dst, err := storageengine.Copy(ctx, eng, config.StorageRef{Bucket: "b", Key: "k2"}, body)
	require.NoError(t, err)

	storageengine.Retire(ctx, eng, body)
	assert.Len(t, eng.objs, 1, "only the copy is left")

	data, err := storageengine.Load(ctx, eng, dst)
	require.NoError(t, err)
	assert.Equal(t, []byte("hello"), data)
}

func TestEngineErrorsAreWrapped(t *testing.T) {
	ctx := t.Context()
	eng := newFake()
	obj := config.StorageObject{Bucket: "b", Key: "k", Data: []byte("x")}

	body, err := storageengine.Store(ctx, eng, obj)
	require.NoError(t, err)

	eng.failOn = "put"
	_, err = storageengine.Store(ctx, eng, obj)
	require.ErrorContains(t, err, "put storage engine")

	eng.failOn = "copy"
	_, err = storageengine.Copy(ctx, eng, config.StorageRef{Bucket: "b", Key: "k2"}, body)
	require.ErrorContains(t, err, "copy storage engine")

	eng.failOn = "get"
	_, err = storageengine.Load(ctx, eng, body)
	require.Error(t, err)

	_, err = storageengine.Load(ctx, nil, body)
	require.Error(t, err, "bytes in an engine cannot be read without one")
}

// TestDroppedKeepsWhatIsStillUsed: a body that a version still holds is not
// dropped, and one in memory never is.
func TestDroppedKeepsWhatIsStillUsed(t *testing.T) {
	a := memstore.StoredBody(memstore.StoredRef{Key: "a"}, 1)
	b := memstore.StoredBody(memstore.StoredRef{Key: "b"}, 1)

	got := storageengine.Dropped([]memstore.Body{a, b, memstore.NewBody([]byte("x"))}, []memstore.Body{b})
	assert.Equal(t, []memstore.Body{a}, got)
}
