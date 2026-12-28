//go:build unix

package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	compute "google.golang.org/api/compute/v1"
	storagev1 "google.golang.org/api/storage/v1"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// Load row timings.
const (
	loadWorkers  = 8
	loadDuration = 10 * time.Second
	loadExport   = 200 * time.Millisecond
)

// TestServeLoad holds the load rows: serve stays up and consistent under
// concurrent writes while its state is exported. The per-cloud race rows
// exist only when CLOUDEMU_SERVE_RACE=1 builds serve with -race, where the
// log scan fails on a data race.
func TestServeLoad(t *testing.T) {
	rows := []serveRow{
		{
			Name: "serve/concurrent-mutation", Leg: servetest.LegOther,
			Opts: []servetest.Option{servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.GCP)},
			Run:  serveConcurrentMutation,
		},
		{Name: "serve/load-with-snapshots", Leg: servetest.LegAWS, Run: serveLoadWithSnapshots},
	}

	if os.Getenv("CLOUDEMU_SERVE_RACE") == "1" {
		rows = append(rows, raceLoadRows()...)
	}

	runServeRows(t, rows)
}

// raceLoadRows are L01a-c: L01's load for one cloud's writes against a
// race-built serve.
func raceLoadRows() []serveRow {
	return []serveRow{
		{
			Name: "serve/concurrent-mutation-race-aws", Leg: servetest.LegAWSState,
			Opts: []servetest.Option{servetest.WithProviders(servetest.AWS)},
			Run:  serveRaceMutation(s3TagMutation),
		},
		{
			Name: "serve/concurrent-mutation-race-azure", Leg: servetest.LegAzure,
			Opts: []servetest.Option{servetest.WithProviders(servetest.Azure)},
			Run:  serveRaceMutation(azureVMTagMutation),
		},
		{
			Name: "serve/concurrent-mutation-race-gcp", Leg: servetest.LegGCP,
			Opts: []servetest.Option{servetest.WithProviders(servetest.GCP)},
			Run:  serveRaceMutation(gcpLabelMutation, gcsLabelMutation),
		},
	}
}

// mutation is one kind of write the load workers repeat on one resource.
type mutation struct {
	name string
	do   func(ctx context.Context, n int) error
	ok   atomic.Int64
}

// serveConcurrentMutation is L01: 8 workers rewrite S3 bucket tags, Azure VM
// tags and GCP instance labels for 10 s while the state is exported every
// 200 ms. Serve never dies with a fatal error, every kind of write keeps
// succeeding and every export works. It also runs on the race-built serve of
// the Race job on pull requests and of the nightly race step, which keeps a
// row in the other leg; L01a-c run one cloud's writes each there.
func serveConcurrentMutation(t *testing.T, inst *servetest.Instance) error {
	muts, err := loadMutations(t.Context(), inst)
	if err != nil {
		return err
	}

	return mutationLoad(t.Context(), inst, muts)
}

// serveRaceMutation is L01a-c: L01 for one cloud's writes against a
// race-built serve (CLOUDEMU_SERVE_RACE=1), which must report no data race.
func serveRaceMutation(
	writes ...func(context.Context, *servetest.Instance) (*mutation, error),
) func(*testing.T, *servetest.Instance) error {
	return func(t *testing.T, inst *servetest.Instance) error {
		var (
			muts  []*mutation
			names []string
		)

		for _, write := range writes {
			m, err := write(t.Context(), inst)
			if err != nil {
				return err
			}

			muts, names = append(muts, m), append(names, m.name)
		}

		if err := mutationLoad(t.Context(), inst, muts); err != nil {
			return err
		}

		if log := inst.Log(); strings.Contains(log, "WARNING: DATA RACE") {
			return fmt.Errorf("%w: serve reported a DATA RACE under %s", errUnexpected, strings.Join(names, " and "))
		}

		return nil
	}
}

// mutationLoad runs the workers over muts for 10 s while the state is
// exported every 200 ms, then checks the verdict.
func mutationLoad(ctx context.Context, inst *servetest.Instance, muts []*mutation) error {
	deadline := time.Now().Add(loadDuration)

	var (
		wg      sync.WaitGroup
		exports atomic.Int64
		failed  atomic.Value
	)

	for w := range loadWorkers {
		wg.Go(func() {
			for n := 0; time.Now().Before(deadline); n++ {
				m := muts[(w+n)%len(muts)]
				if m.do(ctx, w*1_000_000+n) == nil {
					m.ok.Add(1)
				}
			}
		})
	}

	wg.Go(func() {
		for time.Now().Before(deadline) {
			if _, err := inst.Admin().Export(ctx); err != nil {
				failed.CompareAndSwap(nil, fmt.Errorf("export: %w", err))
				return
			}

			exports.Add(1)
			time.Sleep(loadExport)
		}
	})

	wg.Wait()

	if err, _ := failed.Load().(error); err != nil {
		return err
	}

	return loadVerdict(ctx, inst, muts, exports.Load())
}

// loadVerdict checks serve is alive with no fatal error in its log and that
// every kind of write succeeded at least once.
func loadVerdict(ctx context.Context, inst *servetest.Instance, muts []*mutation, exports int64) error {
	if log := inst.Log(); strings.Contains(log, "fatal error") || strings.Contains(log, "panic:") {
		return fmt.Errorf("%w: serve log has a fatal error:\n%s", errUnexpected, log)
	}

	if status, _, err := inst.Admin().Health(ctx); err != nil || status != http.StatusOK {
		return fmt.Errorf("%w: health after the load: %d, %v", errUnexpected, status, err)
	}

	for _, m := range muts {
		if m.ok.Load() == 0 {
			return fmt.Errorf("%w: no %s write succeeded", errUnexpected, m.name)
		}
	}

	if exports == 0 {
		return fmt.Errorf("%w: no export ran", errUnexpected)
	}

	return nil
}

// loadMutations creates one resource per cloud and returns its write.
func loadMutations(ctx context.Context, inst *servetest.Instance) ([]*mutation, error) {
	s3Tags, err := s3TagMutation(ctx, inst)
	if err != nil {
		return nil, err
	}

	vmTags, err := azureVMTagMutation(ctx, inst)
	if err != nil {
		return nil, err
	}

	labels, err := gcpLabelMutation(ctx, inst)
	if err != nil {
		return nil, err
	}

	return []*mutation{s3Tags, vmTags, labels}, nil
}

func s3TagMutation(ctx context.Context, inst *servetest.Instance) (*mutation, error) {
	s3c := awsS3(inst)
	if _, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("l01-bucket")}); err != nil {
		return nil, fmt.Errorf("CreateBucket: %w", err)
	}

	return &mutation{name: "S3 bucket tagging", do: func(ctx context.Context, n int) error {
		_, err := s3c.PutBucketTagging(ctx, &s3.PutBucketTaggingInput{
			Bucket:  aws.String("l01-bucket"),
			Tagging: &s3types.Tagging{TagSet: []s3types.Tag{{Key: aws.String("n"), Value: aws.String(fmt.Sprint(n))}}},
		})

		return err
	}}, nil
}

func azureVMTagMutation(ctx context.Context, inst *servetest.Instance) (*mutation, error) {
	vms, err := createAzureVM(ctx, inst, "rg-l01", "l01-vm")
	if err != nil {
		return nil, err
	}

	return &mutation{name: "Azure VM tags", do: func(ctx context.Context, n int) error {
		poller, err := vms.BeginUpdate(ctx, "rg-l01", "l01-vm", armcompute.VirtualMachineUpdate{
			Tags: map[string]*string{"n": to.Ptr(fmt.Sprint(n))},
		}, nil)
		if err != nil {
			return err
		}

		_, err = poller.PollUntilDone(ctx, nil)

		return err
	}}, nil
}

// createAzureVM creates a VM with its VNet, subnet and NIC and returns the VM
// client.
func createAzureVM(ctx context.Context, inst *servetest.Instance, rg, name string) (*armcompute.VirtualMachinesClient, error) {
	c, err := newAzureClients(ctx, inst)
	if err != nil {
		return nil, err
	}

	if err := c.group(ctx, rg); err != nil {
		return nil, err
	}

	cred, opts := sdkconfig.AzureCredential(), azureOpts(inst)

	subnets, err := armnetwork.NewSubnetsClient(azureSub, cred, opts)
	if err != nil {
		return nil, err
	}

	vms, err := armcompute.NewVirtualMachinesClient(azureSub, cred, opts)
	if err != nil {
		return nil, err
	}

	if err := c.vnet(ctx, rg, name+"-vnet"); err != nil {
		return nil, fmt.Errorf("vnet: %w", err)
	}

	sp, err := subnets.BeginCreateOrUpdate(ctx, rg, name+"-vnet", "default", armnetwork.Subnet{
		Properties: &armnetwork.SubnetPropertiesFormat{AddressPrefix: to.Ptr("10.40.1.0/24")},
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("subnet: %w", err)
	}

	subnet, err := sp.PollUntilDone(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("subnet: %w", err)
	}

	if _, err := azureVMInSubnet(ctx, inst, rg, name, subnet.ID, nil); err != nil {
		return nil, err
	}

	return vms, nil
}

// azureVMInSubnet creates a VM with one network interface in a subnet, with a
// network security group on the interface when nsgID is set, and returns its ARM
// id.
func azureVMInSubnet(ctx context.Context, inst *servetest.Instance, rg, name string, subnetID, nsgID *string) (string, error) {
	cred, opts := sdkconfig.AzureCredential(), azureOpts(inst)

	nics, err := armnetwork.NewInterfacesClient(azureSub, cred, opts)
	if err != nil {
		return "", err
	}

	vms, err := armcompute.NewVirtualMachinesClient(azureSub, cred, opts)
	if err != nil {
		return "", err
	}

	var nsg *armnetwork.SecurityGroup
	if nsgID != nil {
		nsg = &armnetwork.SecurityGroup{ID: nsgID}
	}

	np, err := nics.BeginCreateOrUpdate(ctx, rg, name+"-nic", armnetwork.Interface{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.InterfacePropertiesFormat{IPConfigurations: []*armnetwork.InterfaceIPConfiguration{{
			Name:       to.Ptr("ipconfig1"),
			Properties: &armnetwork.InterfaceIPConfigurationPropertiesFormat{Subnet: &armnetwork.Subnet{ID: subnetID}},
		}}, NetworkSecurityGroup: nsg},
	}, nil)
	if err != nil {
		return "", fmt.Errorf("nic: %w", err)
	}

	nic, err := np.PollUntilDone(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("nic: %w", err)
	}

	vp, err := vms.BeginCreateOrUpdate(ctx, rg, name, armcompute.VirtualMachine{
		Location: to.Ptr("eastus"),
		Properties: &armcompute.VirtualMachineProperties{
			HardwareProfile: &armcompute.HardwareProfile{VMSize: to.Ptr(armcompute.VirtualMachineSizeTypesStandardB1S)},
			OSProfile:       &armcompute.OSProfile{ComputerName: to.Ptr(name), AdminUsername: to.Ptr("azureuser")},
			NetworkProfile:  &armcompute.NetworkProfile{NetworkInterfaces: []*armcompute.NetworkInterfaceReference{{ID: nic.ID}}},
			StorageProfile: &armcompute.StorageProfile{
				ImageReference: &armcompute.ImageReference{
					Publisher: to.Ptr("Canonical"), Offer: to.Ptr("0001-com-ubuntu-server-jammy"),
					SKU: to.Ptr("22_04-lts"), Version: to.Ptr("latest"),
				},
				OSDisk: &armcompute.OSDisk{CreateOption: to.Ptr(armcompute.DiskCreateOptionTypesFromImage)},
			},
		},
	}, nil)
	if err != nil {
		return "", fmt.Errorf("vm: %w", err)
	}

	vm, err := vp.PollUntilDone(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("vm: %w", err)
	}

	return deref(vm.ID), nil
}

func gcpLabelMutation(ctx context.Context, inst *servetest.Instance) (*mutation, error) {
	svc, err := compute.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP]+"/compute/v1/", nil, "")...)
	if err != nil {
		return nil, err
	}

	if err := gcpInsertNetwork(ctx, svc, defaultProject, "l01-net", true); err != nil {
		return nil, err
	}

	if err := gcpInsertInstance(ctx, svc, defaultProject, "l01-vm", "l01-net"); err != nil {
		return nil, err
	}

	return &mutation{name: "GCP instance labels", do: func(ctx context.Context, n int) error {
		cur, err := svc.Instances.Get(defaultProject, gcpZone, "l01-vm").Context(ctx).Do()
		if err != nil {
			return err
		}

		_, err = svc.Instances.SetLabels(defaultProject, gcpZone, "l01-vm", &compute.InstancesSetLabelsRequest{
			Labels: map[string]string{"n": fmt.Sprint(n)}, LabelFingerprint: cur.LabelFingerprint,
		}).Context(ctx).Do()

		return err
	}}, nil
}

// gcsLabelMutation creates a bucket and returns the write of its labels.
func gcsLabelMutation(ctx context.Context, inst *servetest.Instance) (*mutation, error) {
	svc, err := storagev1.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP]+"/storage/v1/", nil, "")...)
	if err != nil {
		return nil, err
	}

	if _, err := svc.Buckets.Insert(defaultProject, &storagev1.Bucket{Name: "l01-bucket"}).Context(ctx).Do(); err != nil {
		return nil, fmt.Errorf("insert bucket: %w", err)
	}

	return &mutation{name: "GCS bucket labels", do: func(ctx context.Context, n int) error {
		_, err := svc.Buckets.Patch("l01-bucket", &storagev1.Bucket{Labels: map[string]string{"n": fmt.Sprint(n)}}).Context(ctx).Do()

		return err
	}}, nil
}

// gcpInsertInstance creates an instance in gcpZone on network and waits for
// its zone operation.
func gcpInsertInstance(ctx context.Context, svc *compute.Service, project, name, network string) error {
	return gcpInsertVM(ctx, svc, project, &compute.Instance{
		Name: name, NetworkInterfaces: []*compute.NetworkInterface{{Network: "global/networks/" + network}},
	})
}

// gcpInsertVM creates vm, with a machine type and boot disk, in gcpZone and
// waits for its zone operation.
func gcpInsertVM(ctx context.Context, svc *compute.Service, project string, vm *compute.Instance) error {
	vm.MachineType = "zones/" + gcpZone + "/machineTypes/e2-micro"
	vm.Disks = []*compute.AttachedDisk{{
		Boot: true, AutoDelete: true,
		InitializeParams: &compute.AttachedDiskInitializeParams{SourceImage: "projects/debian-cloud/global/images/family/debian-12"},
	}}

	op, err := svc.Instances.Insert(project, gcpZone, vm).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("insert instance %s: %w", vm.Name, err)
	}

	for op.Status != "DONE" {
		if op, err = svc.ZoneOperations.Wait(project, gcpZone, op.Name).Context(ctx).Do(); err != nil {
			return fmt.Errorf("wait for %s: %w", vm.Name, err)
		}
	}

	if op.Error != nil && len(op.Error.Errors) > 0 {
		return fmt.Errorf("%w: insert instance %s: %s", errUnexpected, vm.Name, op.Error.Errors[0].Message)
	}

	return nil
}

// serveLoadWithSnapshots is L02: while workers create buckets and objects,
// a snapshot of the instance is taken every 200 ms and each one restores
// into a second instance; after the load the second instance holds what the
// first one holds.
func serveLoadWithSnapshots(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	second := servetest.Start(t, servetest.WithLeg(servetest.LegAWS))
	s3c := awsS3(inst)
	deadline := time.Now().Add(3 * time.Second)

	var (
		wg       sync.WaitGroup
		restores atomic.Int64
		failed   atomic.Value
	)

	for w := range loadWorkers {
		wg.Go(func() {
			for n := 0; time.Now().Before(deadline); n++ {
				bucket := fmt.Sprintf("l02-w%d-%d", w, n)
				if _, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
					failed.CompareAndSwap(nil, fmt.Errorf("CreateBucket %s: %w", bucket, err))
					return
				}

				_, _ = s3c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("k"), Body: strings.NewReader("v")})
			}
		})
	}

	wg.Go(func() {
		for time.Now().Before(deadline) {
			if err := copySnapshot(ctx, inst, second); err != nil {
				failed.CompareAndSwap(nil, err)
				return
			}

			restores.Add(1)
			time.Sleep(loadExport)
		}
	})

	wg.Wait()

	if err, _ := failed.Load().(error); err != nil {
		return err
	}

	if restores.Load() == 0 {
		return fmt.Errorf("%w: no snapshot was restored", errUnexpected)
	}

	if err := copySnapshot(ctx, inst, second); err != nil {
		return err
	}

	return sameBuckets(ctx, inst, second)
}

// copySnapshot exports from and restores the snapshot into to.
func copySnapshot(ctx context.Context, from, to *servetest.Instance) error {
	snap, err := from.Admin().Export(ctx)
	if err != nil {
		return fmt.Errorf("export: %w", err)
	}

	status, body, err := to.Admin().Restore(ctx, snap)
	if err != nil {
		return fmt.Errorf("restore: %w", err)
	}

	if status != http.StatusOK && status != http.StatusNoContent {
		return fmt.Errorf("%w: restore answered %d: %s", errUnexpected, status, body)
	}

	return nil
}

// sameBuckets compares the bucket names two instances list.
func sameBuckets(ctx context.Context, a, b *servetest.Instance) error {
	names := func(inst *servetest.Instance) ([]string, error) {
		out, err := awsS3(inst).ListBuckets(ctx, &s3.ListBucketsInput{})
		if err != nil {
			return nil, err
		}

		var n []string
		for _, b := range out.Buckets {
			n = append(n, aws.ToString(b.Name))
		}

		slices.Sort(n)

		return n, nil
	}

	na, err := names(a)
	if err != nil {
		return err
	}

	nb, err := names(b)
	if err != nil {
		return err
	}

	if !slices.Equal(na, nb) {
		return fmt.Errorf("%w: restored instance lists %d buckets, the source %d", errUnexpected, len(nb), len(na))
	}

	return nil
}
