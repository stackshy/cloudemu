package ecr_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsecr "github.com/aws/aws-sdk-go-v2/service/ecr"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

func registryFor(t *testing.T, cloud *awsprovider.Provider) *registry {
	t.Helper()

	ts := httptest.NewServer(awsserver.New(awsserver.Drivers{ECR: cloud.ECR}))
	t.Cleanup(ts.Close)

	return &registry{url: ts.URL, client: awsecr.NewFromConfig(sdkconfig.AWS(ts.URL, "us-east-1", "test", "test", ""))}
}

// TestLayerBytesSurviveProviderRestore pushes a layer, restores the provider
// into a fresh one the way a --persist restart does, and pulls it there.
func TestLayerBytesSurviveProviderRestore(t *testing.T) {
	ctx := context.Background()
	src := cloudemu.NewAWS()
	r := registryFor(t, src)
	r.createRepo(t, "kept", "")

	layer := bytes.Repeat([]byte("layer"), 5000)
	digest := r.pushMonolithic(t, "kept", layer)

	from, err := src.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persisttest.Save(ctx, from, persist.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	dst := cloudemu.NewAWS()

	to, err := dst.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(ctx, to, snap); err != nil {
		t.Fatalf("restore: %v", err)
	}

	r = registryFor(t, dst)

	got := r.do(t, http.MethodGet, "/v2/kept/blobs/"+digest, nil, nil)
	wantStatus(t, "pull the layer after the restore", got, http.StatusOK)

	if !bytes.Equal(got.body, layer) {
		t.Errorf("%d bytes, want the %d that were pushed", len(got.body), len(layer))
	}

	have, err := r.client.BatchCheckLayerAvailability(ctx, &awsecr.BatchCheckLayerAvailabilityInput{
		RepositoryName: aws.String("kept"), LayerDigests: []string{digest},
	})
	if err != nil {
		t.Fatalf("BatchCheckLayerAvailability: %v", err)
	}

	if len(have.Layers) != 1 || aws.ToInt64(have.Layers[0].LayerSize) != int64(len(layer)) {
		t.Errorf("layers %+v, want one of %d bytes", have.Layers, len(layer))
	}
}
