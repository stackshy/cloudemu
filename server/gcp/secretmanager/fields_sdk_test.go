package secretmanager_test

import (
	"context"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sm "cloud.google.com/go/secretmanager/apiv1"
	smpb "cloud.google.com/go/secretmanager/apiv1/secretmanagerpb"
	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
	locationpb "google.golang.org/genproto/googleapis/cloud/location"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

const parent = "projects/demo"

func newParityClient(t *testing.T) (context.Context, *sm.Client) {
	t.Helper()

	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloudemu.NewGCP(config.WithGCPProjects("demo", "p", "p-a", "p-b")))))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	c, err := sm.NewRESTClient(ctx, option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })

	return ctx, c
}

func createSecret(t *testing.T, ctx context.Context, c *sm.Client, id string, s *smpb.Secret) (*smpb.Secret, error) {
	t.Helper()

	if s.Replication == nil {
		s.Replication = &smpb.Replication{Replication: &smpb.Replication_Automatic_{Automatic: &smpb.Replication_Automatic{}}}
	}

	return c.CreateSecret(ctx, &smpb.CreateSecretRequest{Parent: parent, SecretId: id, Secret: s})
}

// requireStaleEtag checks for Secret Manager's 400 FAILED_PRECONDITION. A REST
// client derives the gRPC code from the HTTP status, so the body is checked.
func requireStaleEtag(t *testing.T, err error) {
	t.Helper()

	var gerr *googleapi.Error

	require.ErrorAs(t, err, &gerr)
	assert.Equal(t, http.StatusBadRequest, gerr.Code)
	assert.Contains(t, gerr.Body, "FAILED_PRECONDITION")
}

func TestSDKValidationAndErrors(t *testing.T) {
	ctx, c := newParityClient(t)

	_, err := createSecret(t, ctx, c, "bad", &smpb.Secret{Labels: map[string]string{"BAD": "x"}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)

	sec, err := createSecret(t, ctx, c, "s", &smpb.Secret{})
	require.NoError(t, err)

	_, err = c.AddSecretVersion(ctx, &smpb.AddSecretVersionRequest{
		Parent: sec.Name, Payload: &smpb.SecretPayload{Data: make([]byte, 64*1024+1)},
	})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)

	data := []byte("hello")
	sum := int64(crc32.Checksum(data, crc32.MakeTable(crc32.Castagnoli)))
	ver, err := c.AddSecretVersion(ctx, &smpb.AddSecretVersionRequest{
		Parent: sec.Name, Payload: &smpb.SecretPayload{Data: data, DataCrc32C: &sum},
	})
	require.NoError(t, err)
	assert.True(t, ver.ClientSpecifiedPayloadChecksum)

	_, err = c.DisableSecretVersion(ctx, &smpb.DisableSecretVersionRequest{Name: ver.Name, Etag: "stale"})
	requireStaleEtag(t, err)

	err = c.DeleteSecret(ctx, &smpb.DeleteSecretRequest{Name: sec.Name, Etag: "stale"})
	requireStaleEtag(t, err)

	_, err = c.DisableSecretVersion(ctx, &smpb.DisableSecretVersionRequest{Name: ver.Name})
	require.NoError(t, err)

	_, err = c.AccessSecretVersion(ctx, &smpb.AccessSecretVersionRequest{Name: sec.Name + "/versions/latest"})
	// REST clients see HTTP 400; the body carries FAILED_PRECONDITION.
	require.ErrorContains(t, err, "DISABLED state")

	got, err := c.GetSecretVersion(ctx, &smpb.GetSecretVersionRequest{Name: sec.Name + "/versions/latest"})
	require.NoError(t, err)
	assert.Equal(t, smpb.SecretVersion_DISABLED, got.State)

	require.NoError(t, c.DeleteSecret(ctx, &smpb.DeleteSecretRequest{Name: sec.Name}))
}

func TestSDKListFilterAndOrder(t *testing.T) {
	ctx, c := newParityClient(t)

	for _, s := range []struct{ id, env string }{{"alpha", "prod"}, {"beta", "dev"}, {"gamma", "prod"}} {
		_, err := createSecret(t, ctx, c, s.id, &smpb.Secret{Labels: map[string]string{"env": s.env}})
		require.NoError(t, err)
		time.Sleep(time.Millisecond)
	}

	list := func(filter string) ([]string, error) {
		it := c.ListSecrets(ctx, &smpb.ListSecretsRequest{Parent: parent, Filter: filter, PageSize: 2})

		var names []string

		for {
			s, err := it.Next()
			if err == iterator.Done {
				return names, nil
			}

			if err != nil {
				return nil, err
			}

			names = append(names, s.Name[len(parent+"/secrets/"):])
		}
	}

	for filter, want := range map[string][]string{
		"":                                    {"gamma", "beta", "alpha"},
		"labels.env=prod":                     {"gamma", "alpha"},
		"name:ALPH":                           {"alpha"},
		"NOT labels.env=prod":                 {"beta"},
		"name:alpha OR name:beta":             {"beta", "alpha"},
		"labels.env:(dev OR prod) name:gamma": {"gamma"},
		"create_time>2000-01-01 labels.env:*": {"gamma", "beta", "alpha"},
	} {
		got, err := list(filter)
		require.NoError(t, err, filter)
		assert.Equal(t, want, got, filter)
	}

	_, err := list("((")
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
}

func TestSDKDelayedDestroyAndVersionFilter(t *testing.T) {
	ctx, c := newParityClient(t)

	sec, err := createSecret(t, ctx, c, "s", &smpb.Secret{VersionDestroyTtl: durationpb.New(48 * time.Hour)})
	require.NoError(t, err)
	assert.Equal(t, 48*time.Hour, sec.VersionDestroyTtl.AsDuration())

	for range 2 {
		_, err = c.AddSecretVersion(ctx, &smpb.AddSecretVersionRequest{
			Parent: sec.Name, Payload: &smpb.SecretPayload{Data: []byte("x")},
		})
		require.NoError(t, err)
	}

	v, err := c.DestroySecretVersion(ctx, &smpb.DestroySecretVersionRequest{Name: sec.Name + "/versions/1"})
	require.NoError(t, err)
	assert.Equal(t, smpb.SecretVersion_DISABLED, v.State)
	assert.NotNil(t, v.ScheduledDestroyTime)

	it := c.ListSecretVersions(ctx, &smpb.ListSecretVersionsRequest{Parent: sec.Name, Filter: "state:(ENABLED)"})
	first, err := it.Next()
	require.NoError(t, err)
	assert.Equal(t, sec.Name+"/versions/2", first.Name)

	_, err = it.Next()
	assert.Equal(t, iterator.Done, err)

	upd, err := c.UpdateSecret(ctx, &smpb.UpdateSecretRequest{
		Secret:     &smpb.Secret{Name: sec.Name},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"version_destroy_ttl"}},
	})
	require.NoError(t, err)
	assert.Nil(t, upd.VersionDestroyTtl)
}

func TestSDKLocations(t *testing.T) {
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloudemu.NewGCP(config.WithGCPProjects("demo", "p", "p-a", "p-b")))))
	t.Cleanup(ts.Close)

	// Locations are served only when the request names this API.
	ctx := context.Background()
	c, err := sm.NewRESTClient(ctx, option.WithEndpoint(ts.URL+"/secretmanager.googleapis.com"),
		option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })

	it := c.ListLocations(ctx, &locationpb.ListLocationsRequest{Name: parent, PageSize: 5})

	seen := 0

	for {
		l, err := it.Next()
		if err == iterator.Done {
			break
		}

		require.NoError(t, err)
		assert.Equal(t, parent+"/locations/"+l.LocationId, l.Name)
		seen++
	}

	assert.Greater(t, seen, 5)

	l, err := c.GetLocation(ctx, &locationpb.GetLocationRequest{Name: parent + "/locations/us-central1"})
	require.NoError(t, err)
	assert.Equal(t, "us-central1", l.LocationId)

	_, err = c.GetLocation(ctx, &locationpb.GetLocationRequest{Name: parent + "/locations/moon-1"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
}

// TestSDKLocationsFilter: locations.list narrows by filter before paging (GCP-225).
func TestSDKLocationsFilter(t *testing.T) {
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloudemu.NewGCP(config.WithGCPProjects("demo")))))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	c, err := sm.NewRESTClient(ctx, option.WithEndpoint(ts.URL+"/secretmanager.googleapis.com"),
		option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })

	list := func(filter string) ([]string, error) {
		it := c.ListLocations(ctx, &locationpb.ListLocationsRequest{Name: parent, Filter: filter, PageSize: 1})

		var ids []string

		for {
			l, err := it.Next()
			if err == iterator.Done {
				return ids, nil
			}

			if err != nil {
				return nil, err
			}

			ids = append(ids, l.LocationId)
		}
	}

	for filter, want := range map[string][]string{
		"locationId=us-central1":                       {"us-central1"},
		"displayName=tokyo":                            {"asia-northeast1"},
		"locationId:us-east*":                          {"us-east1", "us-east4"},
		`name="projects/demo/locations/europe-west1"`:  {"europe-west1"},
		"locationId=moon-1":                            nil,
		"displayName=Iowa OR location_id=europe-west1": {"europe-west1", "us-central1"},
	} {
		got, err := list(filter)
		require.NoError(t, err, filter)
		assert.Equal(t, want, got, filter)
	}

	_, err = list("((")
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
}

// TestLocationsFilterNoMatchBody: a filter that matches nothing leaves the
// locations out of the body instead of sending null, which the SDK hides (GCP-225).
func TestLocationsFilterNoMatchBody(t *testing.T) {
	ts := httptest.NewServer(gcpserver.New(gcpserver.DriversFrom(cloudemu.NewGCP(config.WithGCPProjects("demo")))))
	t.Cleanup(ts.Close)

	resp, err := http.Get(ts.URL + "/secretmanager.googleapis.com/v1/" + parent + "/locations?filter=locationId%3Dmoon-1")
	require.NoError(t, err)

	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "{}", strings.TrimSpace(string(body)))
}
