package cloudfront_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

func TestOriginAccessControlSnapshotRestore(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	oac, err := m.CreateOriginAccessControl(ctx, &driver.OriginAccessControlConfig{
		Name: "snap", SigningProtocol: driver.SigningProtocolSigV4,
		SigningBehavior: driver.SigningBehaviorAlways, OriginType: driver.OriginTypeS3,
	})
	if err != nil {
		t.Fatalf("CreateOriginAccessControl: %v", err)
	}

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	restored := newMock()
	if err = restored.Restore(ctx, data); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	got, err := restored.GetOriginAccessControl(ctx, oac.ID)
	if err != nil {
		t.Fatalf("GetOriginAccessControl after restore: %v", err)
	}

	if got.ETag != oac.ETag || got.ARN != oac.ARN || got.Config.Name != "snap" {
		t.Errorf("restored %+v, want %+v", got, oac)
	}
}

func TestOriginAccessControlInUseByDistribution(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	oac, err := m.CreateOriginAccessControl(ctx, &driver.OriginAccessControlConfig{
		Name: "used", SigningProtocol: driver.SigningProtocolSigV4,
		SigningBehavior: driver.SigningBehaviorNever, OriginType: driver.OriginTypeS3,
	})
	if err != nil {
		t.Fatalf("CreateOriginAccessControl: %v", err)
	}

	cfg := strings.Replace(sampleConfig, "</S3OriginConfig>",
		"</S3OriginConfig><OriginAccessControlId>"+oac.ID+"</OriginAccessControlId>", 1)

	dist, err := m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "ref-1", ConfigXML: []byte(cfg)})
	if err != nil {
		t.Fatalf("CreateDistribution: %v", err)
	}

	if err = m.DeleteOriginAccessControl(ctx, oac.ID, oac.ETag); !errors.Is(err, driver.ErrOriginAccessControlInUse) {
		t.Fatalf("delete while in use = %v, want ErrOriginAccessControlInUse", err)
	}

	if err = m.DeleteDistribution(ctx, dist.ID, dist.ETag); err != nil {
		t.Fatalf("DeleteDistribution: %v", err)
	}

	if err = m.DeleteOriginAccessControl(ctx, oac.ID, oac.ETag); err != nil {
		t.Fatalf("delete after release: %v", err)
	}
}
