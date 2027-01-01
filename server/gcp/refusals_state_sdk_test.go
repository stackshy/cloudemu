package gcp_test

import (
	"context"
	"errors"
	"strings"

	"google.golang.org/api/alloydb/v1"
	"google.golang.org/api/artifactregistry/v1"
	"google.golang.org/api/cloudfunctions/v1"
	"google.golang.org/api/compute/v1"
	"google.golang.org/api/container/v1"
	"google.golang.org/api/iam/v1"
	"google.golang.org/api/managedkafka/v1"
	"google.golang.org/api/option"
	runv1 "google.golang.org/api/run/v1"
	"google.golang.org/api/storage/v1"
)

// errSetup marks a step before the refused call that failed.
var errSetup = errors.New("setup")

// lastPart is the name at the end of a link.
func lastPart(link string) string { return link[strings.LastIndex(link, "/")+1:] }

// badInstanceUpdates sends the instances.update and updateNetworkInterface
// requests the current state of the instance refuses.
func badInstanceUpdates() []refusal {
	const vm = "refused-vm"

	update := func(change func(*compute.Instance)) func(context.Context, option.ClientOption) error {
		return computeCall(func(s *compute.Service) (any, error) {
			in, err := s.Instances.Get(refusedProject, refusedZone, vm).Do()
			if err != nil {
				return nil, errors.Join(errSetup, err)
			}

			change(in)

			return s.Instances.Update(refusedProject, refusedZone, vm, in).Do()
		})
	}
	nic := func(n *compute.NetworkInterface) func(context.Context, option.ClientOption) error {
		return computeCall(func(s *compute.Service) (any, error) {
			return s.Instances.UpdateNetworkInterface(refusedProject, refusedZone, vm, "nic0", n).Do()
		})
	}

	return []refusal{
		{"compute update with another name", update(func(in *compute.Instance) { in.Name = "other" })},
		{"compute update without a fingerprint", update(func(in *compute.Instance) { in.Fingerprint = "" })},
		{"compute update with a stale fingerprint", update(func(in *compute.Instance) { in.Fingerprint = "c3RhbGU=" })},
		{"compute update of the hostname", update(func(in *compute.Instance) { in.Hostname = "a.example.com" })},
		{"compute update of the disks", update(func(in *compute.Instance) { in.Disks = nil })},
		{"compute update of the interfaces", update(func(in *compute.Instance) { in.NetworkInterfaces = nil })},
		{"compute update of the hostname and the disks", update(func(in *compute.Instance) {
			in.Hostname, in.Disks = "a.example.com", nil
		})},
		{"compute update that needs a restart", update(func(in *compute.Instance) {
			in.MachineType = "zones/us-central1-a/machineTypes/e2-small"
		})},
		{"compute interface without a fingerprint", nic(&compute.NetworkInterface{StackType: "IPV4_ONLY"})},
		{"compute interface with a stale fingerprint", nic(&compute.NetworkInterface{Fingerprint: "c3RhbGU="})},
		{"compute disk in use", computeCall(func(s *compute.Service) (any, error) {
			in, err := s.Instances.Get(refusedProject, refusedZone, vm).Do()
			if err != nil {
				return nil, errors.Join(errSetup, err)
			}

			return s.Disks.Delete(refusedProject, refusedZone, lastPart(in.Disks[0].Source)).Do()
		})},
		{"compute address in use", computeCall(func(s *compute.Service) (any, error) {
			_, _ = s.Addresses.Insert(refusedProject, refusedRegion, &compute.Address{Name: "refused-ip", Address: "34.1.2.3"}).Do()

			in := newInstance("refused-ip-vm")
			in.NetworkInterfaces[0].AccessConfigs[0].NatIP = "34.1.2.3"
			_, _ = s.Instances.Insert(refusedProject, refusedZone, in).Do()

			return s.Addresses.Delete(refusedProject, refusedRegion, "refused-ip").Do()
		})},
	}
}

// badCatalogNames asks for entries the read-only catalogs do not have.
func badCatalogNames() []refusal {
	get := func(do func(*compute.Service) (any, error)) func(context.Context, option.ClientOption) error {
		return sdkCall(compute.NewService, do)
	}

	return []refusal{
		{"compute missing machine type", get(func(s *compute.Service) (any, error) {
			return s.MachineTypes.Get(refusedProject, refusedZone, "z9-huge").Do()
		})},
		{"compute missing public image", get(func(s *compute.Service) (any, error) {
			return s.Images.Get("debian-cloud", "debian-1").Do()
		})},
		{"compute missing public image family", get(func(s *compute.Service) (any, error) {
			return s.Images.GetFromFamily("debian-cloud", "debian-1").Do()
		})},
		{"compute disk type of a missing zone", get(func(s *compute.Service) (any, error) {
			return s.DiskTypes.Get(refusedProject, "moon-1a", "pd-ssd").Do()
		})},
		{"compute disk type of a missing region", get(func(s *compute.Service) (any, error) {
			return s.RegionDiskTypes.Get(refusedProject, "moon1", "pd-ssd").Do()
		})},
		{"compute missing zone", get(func(s *compute.Service) (any, error) { return s.Zones.Get(refusedProject, "moon-1a").Do() })},
		{"compute missing region", get(func(s *compute.Service) (any, error) { return s.Regions.Get(refusedProject, "moon1").Do() })},
		{"iam missing predefined role", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			return s.Roles.Get("roles/none").Do()
		})},
	}
}

// badClusterIDs creates clusters under an id another service on the shared
// clusters path uses.
func badClusterIDs() []refusal {
	const parent = refusalLoc

	gke := func(name string) func(context.Context, option.ClientOption) error {
		return sdkCall(container.NewService, func(s *container.Service) (any, error) {
			return s.Projects.Locations.Clusters.Create(parent, &container.CreateClusterRequest{Cluster: &container.Cluster{Name: name}}).Do()
		})
	}
	alloy := func(id string) func(context.Context, option.ClientOption) error {
		return sdkCall(alloydb.NewService, func(s *alloydb.Service) (any, error) {
			return s.Projects.Locations.Clusters.Create(parent, &alloydb.Cluster{
				NetworkConfig: &alloydb.NetworkConfig{Network: "projects/demo/global/networks/default"},
			}).ClusterId(id).Do()
		})
	}
	kafka := func(id string) func(context.Context, option.ClientOption) error {
		return sdkCall(managedkafka.NewService, func(s *managedkafka.Service) (any, error) {
			return s.Projects.Locations.Clusters.Create(parent, &managedkafka.Cluster{
				CapacityConfig: &managedkafka.CapacityConfig{VcpuCount: 3, MemoryBytes: 3 << 30},
				GcpConfig: &managedkafka.GcpConfig{AccessConfig: &managedkafka.AccessConfig{NetworkConfigs: []*managedkafka.NetworkConfig{
					{Subnet: "projects/demo/regions/us-central1/subnetworks/default"},
				}}},
			}).ClusterId(id).Do()
		})
	}
	after := func(first, second func(context.Context, option.ClientOption) error) func(context.Context, option.ClientOption) error {
		return func(ctx context.Context, o option.ClientOption) error {
			_ = first(ctx, o)
			return second(ctx, o)
		}
	}

	return []refusal{
		{"gke cluster named as an alloydb one", after(alloy("refused-a"), gke("refused-a"))},
		{"kafka cluster named as a gke one", after(gke("refused-g"), kafka("refused-g"))},
	}
}

// badOwners asks for things another project, region or revision has, and deploys
// functions whose source is not there.
func badOwners() []refusal {
	function := func(prepare func(context.Context, option.ClientOption, *cloudfunctions.CloudFunction) error,
	) func(context.Context, option.ClientOption) error {
		return func(ctx context.Context, o option.ClientOption) error {
			fn := &cloudfunctions.CloudFunction{
				Name: refusalLoc + "/functions/refused", Runtime: "nodejs22", EntryPoint: "Hello", HttpsTrigger: &cloudfunctions.HttpsTrigger{},
			}
			if err := prepare(ctx, o, fn); err != nil {
				return err
			}

			return sdkCall(cloudfunctions.NewService, func(s *cloudfunctions.Service) (any, error) {
				return s.Projects.Locations.Functions.Create(refusalLoc, fn).Do()
			})(ctx, o)
		}
	}
	knative := func(do func(*runv1.APIService) (any, error)) func(context.Context, option.ClientOption) error {
		return func(ctx context.Context, o option.ClientOption) error {
			_ = sdkCall(runv1.NewService, func(s *runv1.APIService) (any, error) {
				s.BasePath = "https://us-central1-run.googleapis.com/"
				spec := &runv1.RevisionSpec{Containers: []*runv1.Container{{Image: "gcr.io/demo/app"}}}
				_, _ = s.Namespaces.Services.Create("namespaces/demo", &runv1.Service{
					ApiVersion: "serving.knative.dev/v1", Kind: "Service", Metadata: &runv1.ObjectMeta{Name: "refused"},
					Spec: &runv1.ServiceSpec{Template: &runv1.RevisionTemplate{
						Metadata: &runv1.ObjectMeta{Name: "refused-one"}, Spec: spec,
					}},
				}).Do()

				return s.Namespaces.Jobs.Create("namespaces/demo", &runv1.Job{
					ApiVersion: "run.googleapis.com/v1", Kind: "Job", Metadata: &runv1.ObjectMeta{Name: "refused"},
					Spec: &runv1.JobSpec{Template: &runv1.ExecutionTemplateSpec{Spec: &runv1.ExecutionSpec{
						Template: &runv1.TaskTemplateSpec{Spec: &runv1.TaskSpec{Containers: spec.Containers}},
					}}},
				}).Do()
			})(ctx, o)

			return sdkCall(runv1.NewService, func(s *runv1.APIService) (any, error) {
				s.BasePath = "https://europe-west1-run.googleapis.com/"
				return do(s)
			})(ctx, o)
		}
	}

	return []refusal{
		{"run service of another region", knative(func(s *runv1.APIService) (any, error) {
			return s.Namespaces.Services.Get("namespaces/demo/services/refused").Do()
		})},
		{"run revision of another region", knative(func(s *runv1.APIService) (any, error) {
			return s.Namespaces.Revisions.Get("namespaces/demo/revisions/refused-one").Do()
		})},
		{"run job of another region", knative(func(s *runv1.APIService) (any, error) {
			return s.Namespaces.Jobs.Get("namespaces/demo/jobs/refused").Do()
		})},
		{"function source that is empty", function(func(ctx context.Context, o option.ClientOption, fn *cloudfunctions.CloudFunction) error {
			fn.SourceArchiveUrl = "gs://refused-source/empty.zip"

			return sdkCall(storage.NewService, func(s *storage.Service) (any, error) {
				_, _ = s.Buckets.Insert("demo", &storage.Bucket{Name: "refused-source"}).Do()
				return s.Objects.Insert("refused-source", &storage.Object{Name: "empty.zip"}).Media(strings.NewReader("")).Do()
			})(ctx, o)
		})},
		{"function source nobody uploaded", function(func(_ context.Context, _ option.ClientOption, fn *cloudfunctions.CloudFunction) error {
			fn.SourceUploadUrl = "https://storage.googleapis.com/uploads?token=none"
			return nil
		})},
		{"artifact repository without a format", sdkCall(artifactregistry.NewService, func(s *artifactregistry.Service) (any, error) {
			return s.Projects.Locations.Repositories.Create(refusalLoc, &artifactregistry.Repository{}).RepositoryId("refused").Do()
		})},
		{"iam account of another project", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			_, _ = s.Projects.ServiceAccounts.Create("projects/demo", &iam.CreateServiceAccountRequest{AccountId: "refused-owner"}).Do()
			return s.Projects.ServiceAccounts.Get("projects/mock-project/serviceAccounts/refused-owner@demo.iam.gserviceaccount.com").Do()
		})},
		{"iam undelete with a stale etag", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			const name = "projects/demo/roles/refusedUndelete"

			_, _ = s.Projects.Roles.Create("projects/demo", &iam.CreateRoleRequest{
				RoleId: "refusedUndelete", Role: &iam.Role{Title: "t", IncludedPermissions: []string{"storage.objects.get"}},
			}).Do()
			_, _ = s.Projects.Roles.Delete(name).Do()

			return s.Projects.Roles.Undelete(name, &iam.UndeleteRoleRequest{Etag: "c3RhbGU="}).Do()
		})},
	}
}
