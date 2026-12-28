package librarytest

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

func TestComputeLifecycle(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	// Create VM
	instances, err := p.EC2.RunInstances(ctx, computedriver.InstanceConfig{
		ImageID: "ami-123", InstanceType: "t2.micro",
		Tags: map[string]string{"env": "test"},
	}, 1)
	if err != nil {
		t.Fatalf("RunInstances: %v", err)
	}
	if len(instances) != 1 {
		t.Fatalf("expected 1 instance, got %d", len(instances))
	}
	id := instances[0].ID
	if instances[0].State != computedriver.StateRunning {
		t.Errorf("expected running, got %s", instances[0].State)
	}

	// Stop VM
	if err := p.EC2.StopInstances(ctx, []string{id}); err != nil {
		t.Fatalf("StopInstances: %v", err)
	}

	// Verify stopped
	descs, _ := p.EC2.DescribeInstances(ctx, []string{id}, nil)
	if descs[0].State != computedriver.StateStopped {
		t.Errorf("expected stopped, got %s", descs[0].State)
	}

	// Start VM
	if err := p.EC2.StartInstances(ctx, []string{id}); err != nil {
		t.Fatalf("StartInstances: %v", err)
	}

	// Terminate
	if err := p.EC2.TerminateInstances(ctx, []string{id}); err != nil {
		t.Fatalf("TerminateInstances: %v", err)
	}

	// Verify can't stop terminated
	err = p.EC2.StopInstances(ctx, []string{id})
	if err == nil {
		t.Error("expected error stopping terminated instance")
	}
}

// Compute Enhancement Tests
func TestAutoScalingGroup(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    computedriver.Compute
	}{
		{"AWS", awsP.EC2},
		{"Azure", azureP.VirtualMachines},
		{"GCP", gcpP.GCE},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			asg, err := p.d.CreateAutoScalingGroup(ctx, computedriver.AutoScalingGroupConfig{
				Name:            "test-asg",
				MinSize:         1,
				MaxSize:         5,
				DesiredCapacity: 2,
				InstanceConfig: computedriver.InstanceConfig{
					ImageID:      "ami-test",
					InstanceType: "t2.micro",
				},
				Tags: map[string]string{"env": "test"},
			})
			if err != nil {
				t.Fatalf("CreateAutoScalingGroup: %v", err)
			}
			if asg.Name != "test-asg" {
				t.Errorf("expected ASG name test-asg, got %s", asg.Name)
			}
			if asg.DesiredCapacity != 2 {
				t.Errorf("expected desired capacity 2, got %d", asg.DesiredCapacity)
			}

			// Verify instances launched
			got, err := p.d.GetAutoScalingGroup(ctx, "test-asg")
			if err != nil {
				t.Fatalf("GetAutoScalingGroup: %v", err)
			}
			if len(got.InstanceIDs) != 2 {
				t.Errorf("expected 2 instances, got %d", len(got.InstanceIDs))
			}

			// Scale up
			err = p.d.SetDesiredCapacity(ctx, "test-asg", 4)
			if err != nil {
				t.Fatalf("SetDesiredCapacity up: %v", err)
			}
			got, err = p.d.GetAutoScalingGroup(ctx, "test-asg")
			if err != nil {
				t.Fatalf("GetAutoScalingGroup after scale up: %v", err)
			}
			if len(got.InstanceIDs) != 4 {
				t.Errorf("expected 4 instances after scale up, got %d", len(got.InstanceIDs))
			}

			// Scale down
			err = p.d.SetDesiredCapacity(ctx, "test-asg", 1)
			if err != nil {
				t.Fatalf("SetDesiredCapacity down: %v", err)
			}
			got, err = p.d.GetAutoScalingGroup(ctx, "test-asg")
			if err != nil {
				t.Fatalf("GetAutoScalingGroup after scale down: %v", err)
			}
			if len(got.InstanceIDs) != 1 {
				t.Errorf("expected 1 instance after scale down, got %d", len(got.InstanceIDs))
			}

			// List
			asgs, err := p.d.ListAutoScalingGroups(ctx)
			if err != nil {
				t.Fatalf("ListAutoScalingGroups: %v", err)
			}
			if len(asgs) != 1 {
				t.Errorf("expected 1 ASG, got %d", len(asgs))
			}

			// Delete
			err = p.d.DeleteAutoScalingGroup(ctx, "test-asg", true)
			if err != nil {
				t.Fatalf("DeleteAutoScalingGroup: %v", err)
			}
			_, err = p.d.GetAutoScalingGroup(ctx, "test-asg")
			if err == nil {
				t.Errorf("expected error after deleting ASG, got nil")
			}
		})
	}
}

func TestScalingPolicy(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    computedriver.Compute
	}{
		{"AWS", awsP.EC2},
		{"Azure", azureP.VirtualMachines},
		{"GCP", gcpP.GCE},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			_, err := p.d.CreateAutoScalingGroup(ctx, computedriver.AutoScalingGroupConfig{
				Name:            "policy-asg",
				MinSize:         1,
				MaxSize:         10,
				DesiredCapacity: 2,
				InstanceConfig: computedriver.InstanceConfig{
					ImageID:      "ami-test",
					InstanceType: "t2.micro",
				},
			})
			if err != nil {
				t.Fatalf("CreateAutoScalingGroup: %v", err)
			}

			err = p.d.PutScalingPolicy(ctx, computedriver.ScalingPolicy{
				Name:              "scale-out",
				AutoScalingGroup:  "policy-asg",
				PolicyType:        "SimpleScaling",
				AdjustmentType:    "ChangeInCapacity",
				ScalingAdjustment: 2,
				Cooldown:          60,
			})
			if err != nil {
				t.Fatalf("PutScalingPolicy: %v", err)
			}

			// Execute policy
			err = p.d.ExecuteScalingPolicy(ctx, "policy-asg", "scale-out")
			if err != nil {
				t.Fatalf("ExecuteScalingPolicy: %v", err)
			}

			asg, err := p.d.GetAutoScalingGroup(ctx, "policy-asg")
			if err != nil {
				t.Fatalf("GetAutoScalingGroup after execute: %v", err)
			}
			if asg.DesiredCapacity != 4 {
				t.Errorf("expected desired capacity 4, got %d", asg.DesiredCapacity)
			}

			// Delete policy
			err = p.d.DeleteScalingPolicy(ctx, "policy-asg", "scale-out")
			if err != nil {
				t.Fatalf("DeleteScalingPolicy: %v", err)
			}
		})
	}
}

func TestSpotInstances(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    computedriver.Compute
	}{
		{"AWS", awsP.EC2},
		{"Azure", azureP.VirtualMachines},
		{"GCP", gcpP.GCE},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			reqs, err := p.d.RequestSpotInstances(ctx, computedriver.SpotRequestConfig{
				InstanceConfig: computedriver.InstanceConfig{
					ImageID:      "ami-spot",
					InstanceType: "m4.large",
				},
				MaxPrice: 0.5,
				Count:    2,
				Type:     "one-time",
			})
			if err != nil {
				t.Fatalf("RequestSpotInstances: %v", err)
			}
			if len(reqs) != 2 {
				t.Fatalf("expected 2 spot requests, got %d", len(reqs))
			}

			// Describe spot requests
			ids := make([]string, len(reqs))
			for i, r := range reqs {
				ids[i] = r.ID
			}
			described, err := p.d.DescribeSpotRequests(ctx, ids)
			if err != nil {
				t.Fatalf("DescribeSpotRequests: %v", err)
			}
			if len(described) != 2 {
				t.Errorf("expected 2 described requests, got %d", len(described))
			}

			// Cancel
			err = p.d.CancelSpotRequests(ctx, ids)
			if err != nil {
				t.Fatalf("CancelSpotRequests: %v", err)
			}

			described, err = p.d.DescribeSpotRequests(ctx, ids)
			if err != nil {
				t.Fatalf("DescribeSpotRequests after cancel: %v", err)
			}
			for _, d := range described {
				if d.Status != "canceled" && d.Status != "cancelled" {
					t.Errorf("expected canceled status, got %s", d.Status)
				}
			}
		})
	}
}

func TestLaunchTemplates(t *testing.T) {
	ctx := context.Background()
	awsP := cloudemu.NewAWS()
	azureP := cloudemu.NewAzure()
	gcpP := cloudemu.NewGCP()

	providers := []struct {
		name string
		d    computedriver.Compute
	}{
		{"AWS", awsP.EC2},
		{"Azure", azureP.VirtualMachines},
		{"GCP", gcpP.GCE},
	}

	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) {
			lt, err := p.d.CreateLaunchTemplate(ctx, computedriver.LaunchTemplateConfig{
				Name: "test-template",
				InstanceConfig: computedriver.InstanceConfig{
					ImageID:      "ami-template",
					InstanceType: "t2.micro",
				},
			})
			if err != nil {
				t.Fatalf("CreateLaunchTemplate: %v", err)
			}
			if lt.Name != "test-template" {
				t.Errorf("expected name test-template, got %s", lt.Name)
			}
			if lt.Version != 1 {
				t.Errorf("expected version 1, got %d", lt.Version)
			}

			// Get
			got, err := p.d.GetLaunchTemplate(ctx, "test-template")
			if err != nil {
				t.Fatalf("GetLaunchTemplate: %v", err)
			}
			if got.Name != "test-template" {
				t.Errorf("expected test-template, got %s", got.Name)
			}

			// List
			templates, err := p.d.ListLaunchTemplates(ctx)
			if err != nil {
				t.Fatalf("ListLaunchTemplates: %v", err)
			}
			if len(templates) != 1 {
				t.Errorf("expected 1 template, got %d", len(templates))
			}

			// Delete
			err = p.d.DeleteLaunchTemplate(ctx, "test-template")
			if err != nil {
				t.Fatalf("DeleteLaunchTemplate: %v", err)
			}
			_, err = p.d.GetLaunchTemplate(ctx, "test-template")
			if err == nil {
				t.Errorf("expected error after deleting template, got nil")
			}
		})
	}
}

func TestVolumeLifecycleAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	vol, err := p.EC2.CreateVolume(ctx, computedriver.VolumeConfig{Size: 100, VolumeType: "gp3"})
	if err != nil {
		t.Fatal(err)
	}

	if vol.State != "available" {
		t.Errorf("expected state 'available', got %q", vol.State)
	}

	instances, err := p.EC2.RunInstances(ctx, computedriver.InstanceConfig{
		ImageID: "ami-test", InstanceType: "t3.micro",
	}, 1)
	if err != nil {
		t.Fatal(err)
	}

	if err := p.EC2.AttachVolume(ctx, vol.ID, instances[0].ID, "/dev/sdf"); err != nil {
		t.Fatal(err)
	}

	vols, err := p.EC2.DescribeVolumes(ctx, []string{vol.ID})
	if err != nil {
		t.Fatal(err)
	}

	if vols[0].State != "in-use" {
		t.Errorf("expected state 'in-use', got %q", vols[0].State)
	}

	if err := p.EC2.DetachVolume(ctx, vol.ID, "", ""); err != nil {
		t.Fatal(err)
	}

	if err := p.EC2.DeleteVolume(ctx, vol.ID); err != nil {
		t.Fatal(err)
	}

	// Describing the deleted volume by ID now yields NotFound (issue #319,
	// theme C: InvalidVolume.NotFound), not an empty success.
	if _, err = p.EC2.DescribeVolumes(ctx, []string{vol.ID}); err == nil {
		t.Error("expected NotFound describing a deleted volume, got nil")
	}
}

func TestVolumeLifecycleAzure(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()

	vol, err := p.VirtualMachines.CreateVolume(ctx, computedriver.VolumeConfig{Size: 50})
	if err != nil {
		t.Fatal(err)
	}

	if vol.State != "available" {
		t.Errorf("expected 'available', got %q", vol.State)
	}

	if err := p.VirtualMachines.DeleteVolume(ctx, vol.ID); err != nil {
		t.Fatal(err)
	}
}

func TestVolumeLifecycleGCP(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()

	vol, err := p.GCE.CreateVolume(ctx, computedriver.VolumeConfig{Size: 50})
	if err != nil {
		t.Fatal(err)
	}

	if vol.State != "available" {
		t.Errorf("expected 'available', got %q", vol.State)
	}

	if err := p.GCE.DeleteVolume(ctx, vol.ID); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	vol, err := p.EC2.CreateVolume(ctx, computedriver.VolumeConfig{Size: 100})
	if err != nil {
		t.Fatal(err)
	}

	snap, err := p.EC2.CreateSnapshot(ctx, computedriver.SnapshotConfig{
		VolumeID: vol.ID, Description: "test snapshot",
	})
	if err != nil {
		t.Fatal(err)
	}

	if snap.VolumeID != vol.ID {
		t.Errorf("expected VolumeID %q, got %q", vol.ID, snap.VolumeID)
	}

	if snap.Size != 100 {
		t.Errorf("expected size 100, got %d", snap.Size)
	}

	snaps, err := p.EC2.DescribeSnapshots(ctx, []string{snap.ID})
	if err != nil {
		t.Fatal(err)
	}

	if len(snaps) != 1 {
		t.Fatalf("expected 1 snapshot, got %d", len(snaps))
	}

	if err := p.EC2.DeleteSnapshot(ctx, snap.ID); err != nil {
		t.Fatal(err)
	}
}

func TestImageAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()

	instances, err := p.EC2.RunInstances(ctx, computedriver.InstanceConfig{
		ImageID: "ami-test", InstanceType: "t3.micro",
	}, 1)
	if err != nil {
		t.Fatal(err)
	}

	img, err := p.EC2.CreateImage(ctx, computedriver.ImageConfig{
		InstanceID: instances[0].ID, Name: "my-image", Description: "test image",
	})
	if err != nil {
		t.Fatal(err)
	}

	if img.Name != "my-image" {
		t.Errorf("expected name 'my-image', got %q", img.Name)
	}

	if img.State != "available" {
		t.Errorf("expected state 'available', got %q", img.State)
	}

	imgs, err := p.EC2.DescribeImages(ctx, []string{img.ID})
	if err != nil {
		t.Fatal(err)
	}

	if len(imgs) != 1 {
		t.Fatalf("expected 1 image, got %d", len(imgs))
	}

	if err := p.EC2.DeregisterImage(ctx, img.ID); err != nil {
		t.Fatal(err)
	}
}

// testKeyPairOperations is a shared helper that tests key pair CRUD operations.
func testKeyPairOperations(t *testing.T, ctx context.Context, c computedriver.Compute, deleteMissingIsIdempotent bool) {
	t.Helper()

	// Create a key pair
	kp, err := c.CreateKeyPair(ctx, computedriver.KeyPairConfig{
		Name:    "test-key",
		KeyType: "ed25519",
		Tags:    map[string]string{"env": "test"},
	})
	if err != nil {
		t.Fatalf("CreateKeyPair: %v", err)
	}

	if kp.Name != "test-key" {
		t.Errorf("expected name 'test-key', got %q", kp.Name)
	}

	if kp.KeyType != "ed25519" {
		t.Errorf("expected key type 'ed25519', got %q", kp.KeyType)
	}

	if kp.ID == "" {
		t.Error("expected non-empty ID")
	}

	// Fingerprint format is provider-specific; AWS emits a real colon-hex digest
	// (see server/aws/ec2 key_pair_test.go for the exact-shape assertion).
	if kp.Fingerprint == "" {
		t.Error("expected non-empty fingerprint")
	}

	if kp.PrivateKey == "" {
		t.Error("expected PrivateKey to be populated on create")
	}

	if kp.PublicKey == "" {
		t.Error("expected PublicKey to be populated")
	}

	if kp.CreatedAt == "" {
		t.Error("expected non-empty CreatedAt")
	}

	if kp.Tags["env"] != "test" {
		t.Errorf("expected tag env=test, got %q", kp.Tags["env"])
	}

	// Create another with default key type
	kp2, err := c.CreateKeyPair(ctx, computedriver.KeyPairConfig{Name: "default-key"})
	if err != nil {
		t.Fatalf("CreateKeyPair default: %v", err)
	}

	if kp2.KeyType != "rsa" {
		t.Errorf("expected default key type 'rsa', got %q", kp2.KeyType)
	}

	// Duplicate should fail
	_, err = c.CreateKeyPair(ctx, computedriver.KeyPairConfig{Name: "test-key"})
	if err == nil {
		t.Error("expected error for duplicate key pair")
	}

	// Empty name should fail
	_, err = c.CreateKeyPair(ctx, computedriver.KeyPairConfig{Name: ""})
	if err == nil {
		t.Error("expected error for empty key pair name")
	}

	// Describe all
	all, err := c.DescribeKeyPairs(ctx, nil)
	if err != nil {
		t.Fatalf("DescribeKeyPairs all: %v", err)
	}

	if len(all) != 2 {
		t.Fatalf("expected 2 key pairs, got %d", len(all))
	}

	for _, kpi := range all {
		if kpi.PrivateKey != "" {
			t.Errorf("DescribeKeyPairs should not return PrivateKey, got %q", kpi.PrivateKey)
		}
	}

	// Describe by name
	filtered, err := c.DescribeKeyPairs(ctx, []string{"test-key"})
	if err != nil {
		t.Fatalf("DescribeKeyPairs filtered: %v", err)
	}

	if len(filtered) != 1 {
		t.Fatalf("expected 1 key pair, got %d", len(filtered))
	}

	if filtered[0].Name != "test-key" {
		t.Errorf("expected name 'test-key', got %q", filtered[0].Name)
	}

	// Delete
	if err := c.DeleteKeyPair(ctx, "test-key"); err != nil {
		t.Fatalf("DeleteKeyPair: %v", err)
	}

	// Delete again: AWS DeleteKeyPair is idempotent (returns success for a
	// missing key), matching real EC2; other providers still error.
	err = c.DeleteKeyPair(ctx, "test-key")
	if deleteMissingIsIdempotent {
		if err != nil {
			t.Errorf("DeleteKeyPair of a missing key should be idempotent, got %v", err)
		}
	} else if err == nil {
		t.Error("expected error deleting non-existent key pair")
	}

	// Verify only one remains
	remaining, err := c.DescribeKeyPairs(ctx, nil)
	if err != nil {
		t.Fatalf("DescribeKeyPairs after delete: %v", err)
	}

	if len(remaining) != 1 {
		t.Errorf("expected 1 key pair after delete, got %d", len(remaining))
	}
}

func TestKeyPairAWS(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAWS()
	testKeyPairOperations(t, ctx, p.EC2, true)
}

func TestKeyPairAzure(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewAzure()
	testKeyPairOperations(t, ctx, p.VirtualMachines, false)
}

func TestKeyPairGCP(t *testing.T) {
	ctx := context.Background()
	p := cloudemu.NewGCP()
	testKeyPairOperations(t, ctx, p.GCE, false)
}
