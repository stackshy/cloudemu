package ec2_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/aws/ec2"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// TestImportedCopiesAreIndependent changes what the imports return. The stored
// snapshot and image must stay as they are.
func TestImportedCopiesAreIndependent(t *testing.T) {
	ctx := context.Background()
	m := ec2.New(config.NewOptions())

	snap := m.ImportSnapshot(ctx, &driver.SnapshotInfo{Size: 8}, "d", map[string]string{"a": "1"})
	snap.Tags["a"] = "changed"

	snaps, err := m.DescribeSnapshots(ctx, []string{snap.ID})
	if err != nil || snaps[0].Tags["a"] != "1" {
		t.Fatalf("stored snapshot = %+v, %v: it is aliased", snaps, err)
	}

	launched, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "ami-1", InstanceType: "t3.micro"}, 1)
	if err != nil {
		t.Fatal(err)
	}

	src, err := m.CreateImage(ctx, driver.ImageConfig{InstanceID: launched[0].ID, Name: "src"})
	if err != nil {
		t.Fatal(err)
	}

	img, err := m.ImportImageFrom(ctx, m, src.ID, "copy", map[string]string{"a": "1"})
	if err != nil {
		t.Fatal(err)
	}

	img.Tags["a"], img.BlockDeviceMappings[0].DeviceName = "changed", "changed"

	images, err := m.DescribeImages(ctx, []string{img.ID})
	if err != nil || images[0].Tags["a"] != "1" || images[0].BlockDeviceMappings[0].DeviceName == "changed" {
		t.Fatalf("stored image = %+v, %v: it is aliased", images, err)
	}
}
