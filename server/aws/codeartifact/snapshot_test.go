package codeartifact_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	ca "github.com/aws/aws-sdk-go-v2/service/codeartifact"
	catypes "github.com/aws/aws-sdk-go-v2/service/codeartifact/types"

	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
)

// TestAssetBytesSurviveProviderRestore publishes an asset, restores the
// provider into a fresh one and downloads the asset there.
func TestAssetBytesSurviveProviderRestore(t *testing.T) {
	ctx := context.Background()
	src, dst := newEnv(t), newEnv(t)
	src.seed(t, "repo")

	content := bytes.Repeat([]byte("asset"), 5000)
	src.publish(t, "repo", "pkg", "1", "a.bin", content, false)

	from, err := src.cloud.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	snap, err := persisttest.Save(ctx, from, persist.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	to, err := dst.cloud.SnapshotServices()
	if err != nil {
		t.Fatal(err)
	}

	if err := persisttest.Load(ctx, to, snap); err != nil {
		t.Fatalf("restore: %v", err)
	}

	got, err := dst.c.GetPackageVersionAsset(ctx, &ca.GetPackageVersionAssetInput{
		Domain: aws.String("dom"), Repository: aws.String("repo"), Format: catypes.PackageFormatGeneric,
		Namespace: aws.String("ns"), Package: aws.String("pkg"), PackageVersion: aws.String("1"), Asset: aws.String("a.bin"),
	})
	if err != nil {
		t.Fatalf("GetPackageVersionAsset after the restore: %v", err)
	}

	if b := readAll(t, got.Asset); !bytes.Equal(b, content) {
		t.Errorf("%d bytes, want the %d that were published", len(b), len(content))
	}
}
