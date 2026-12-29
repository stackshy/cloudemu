package gcp_test

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"google.golang.org/api/accesscontextmanager/v1"
	"google.golang.org/api/alloydb/v1"
	"google.golang.org/api/apigateway/v1"
	"google.golang.org/api/backupdr/v1"
	"google.golang.org/api/binaryauthorization/v1"
	"google.golang.org/api/certificatemanager/v1"
	"google.golang.org/api/cloudasset/v1"
	"google.golang.org/api/clouddeploy/v1"
	"google.golang.org/api/cloudkms/v1"
	crmv1 "google.golang.org/api/cloudresourcemanager/v1"
	"google.golang.org/api/cloudresourcemanager/v3"
	"google.golang.org/api/cloudscheduler/v1"
	"google.golang.org/api/cloudtasks/v2"
	"google.golang.org/api/composer/v1"
	"google.golang.org/api/compute/v1"
	"google.golang.org/api/datafusion/v1"
	"google.golang.org/api/dataplex/v1"
	"google.golang.org/api/dataproc/v1"
	"google.golang.org/api/datastream/v1"
	"google.golang.org/api/dns/v1"
	"google.golang.org/api/file/v1"
	"google.golang.org/api/gkebackup/v1"
	"google.golang.org/api/gkehub/v1"
	"google.golang.org/api/iam/v1"
	"google.golang.org/api/ids/v1"
	"google.golang.org/api/metastore/v1"
	"google.golang.org/api/networkconnectivity/v1"
	"google.golang.org/api/option"
	"google.golang.org/api/privateca/v1"
	"google.golang.org/api/secretmanager/v1"
	"google.golang.org/api/securesourcemanager/v1"
	"google.golang.org/api/spanner/v1"
	"google.golang.org/api/sqladmin/v1"
	"google.golang.org/api/storage/v1"
	"google.golang.org/api/vpcaccess/v1"
	"google.golang.org/api/workflows/v1"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

var updateRefusals = flag.Bool("update-refusals", false, "rewrite testdata/refusals.golden from today's answers")

const (
	refusalLoc    = "projects/demo/locations/us-central1"
	refusalGlobal = "projects/demo/locations/global"
)

// answerLog answers SDK calls from h, under the host the SDK asked for, and
// keeps the last answer.
type answerLog struct {
	h    http.Handler
	last *httptest.ResponseRecorder
}

func (a *answerLog) RoundTrip(r *http.Request) (*http.Response, error) {
	in := r.Clone(r.Context())
	in.Host, in.URL.Host, in.URL.Scheme = r.URL.Host, "", ""
	in.RequestURI = in.URL.RequestURI()

	if in.Body == nil {
		in.Body = http.NoBody
	}

	a.last = httptest.NewRecorder()
	a.h.ServeHTTP(a.last, in)

	return a.last.Result(), nil
}

// refusal is one SDK call the API refuses.
type refusal struct {
	name string
	call func(ctx context.Context, o option.ClientOption) error
}

// sdkCall binds a call to the client newService builds.
func sdkCall[S, R any](
	newService func(context.Context, ...option.ClientOption) (*S, error), do func(*S) (R, error),
) func(context.Context, option.ClientOption) error {
	return func(ctx context.Context, o option.ClientOption) error {
		s, err := newService(ctx, o)
		if err != nil {
			return err
		}

		_, err = do(s)

		return err
	}
}

// TestRefusalsGolden pins, byte for byte, what the Google SDKs get for requests
// a service refuses. The rules live in the providers, the answer stays the same.
func TestRefusalsGolden(t *testing.T) {
	log := &answerLog{h: gcpserver.New(gcpserver.DriversFrom(cloudemu.NewGCP(config.WithGCPProjects("demo"))))}
	client := option.WithHTTPClient(&http.Client{Transport: log})

	var got bytes.Buffer

	for _, rows := range [][]refusal{
		missingIDs(), badFields(), badChanges(), badProjects(), badIdentities(), badBackendBuckets(), notFound(),
		badQueries(), badDocuments(), badStorage(), badDisks(), badInstances(), badInstanceChanges(), badGroups(),
		badNetworks(), badSubnetworks(), badAddresses(), badRoutes(),
		badBackendServices(), badForwardingRules(), badBalancerParts(), badTriggers(), badCredentials(), badZones(), badMasks(),
		badLookups(), badInstanceUpdates(), badCatalogNames(), badClusterIDs(), badOwners(),
	} {
		for _, row := range rows {
			log.last = nil

			if err := row.call(t.Context(), client); err == nil || log.last == nil {
				t.Errorf("%s: err = %v, want a refusal of the server", row.name, err)
				continue
			}

			fmt.Fprintf(&got, "== %s\n%d %s\n%s\n", row.name, log.last.Code, log.last.Header().Get("Content-Type"),
				bytes.TrimSpace(log.last.Body.Bytes()))
		}
	}

	const golden = "testdata/refusals.golden"

	if *updateRefusals {
		if err := os.WriteFile(golden, got.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(got.Bytes(), want) {
		t.Error(changedAnswers(got.String(), string(want)))
	}
}

// changedAnswers lists the rows of got that want lacks and the other way round.
func changedAnswers(got, want string) string {
	const row = "== "

	var out strings.Builder

	for _, side := range []struct{ label, has, lacks string }{{"got", got, want}, {"want", want, got}} {
		for _, r := range strings.Split(side.has, row) {
			if !strings.Contains(side.lacks, r) {
				out.WriteString(side.label + " " + r)
			}
		}
	}

	return "the answers changed:\n" + out.String()
}

// missingIDs creates resources without the id the API requires.
func missingIDs() []refusal {
	return []refusal{
		{"accesscontextmanager level", sdkCall(accesscontextmanager.NewService, func(s *accesscontextmanager.Service) (any, error) {
			return s.AccessPolicies.AccessLevels.Create("accessPolicies/1", &accesscontextmanager.AccessLevel{}).Do()
		})},
		{"accesscontextmanager perimeter", sdkCall(accesscontextmanager.NewService, func(s *accesscontextmanager.Service) (any, error) {
			return s.AccessPolicies.ServicePerimeters.Create("accessPolicies/1", &accesscontextmanager.ServicePerimeter{}).Do()
		})},
		{"apigateway api", sdkCall(apigateway.NewService, func(s *apigateway.Service) (any, error) {
			return s.Projects.Locations.Apis.Create(refusalGlobal, &apigateway.ApigatewayApi{}).Do()
		})},
		{"apigateway config", sdkCall(apigateway.NewService, func(s *apigateway.Service) (any, error) {
			return s.Projects.Locations.Apis.Configs.Create(refusalGlobal+"/apis/none", &apigateway.ApigatewayApiConfig{}).Do()
		})},
		{"apigateway gateway", sdkCall(apigateway.NewService, func(s *apigateway.Service) (any, error) {
			return s.Projects.Locations.Gateways.Create(refusalLoc, &apigateway.ApigatewayGateway{}).Do()
		})},
		{"binaryauthorization attestor", sdkCall(binaryauthorization.NewService, func(s *binaryauthorization.Service) (any, error) {
			return s.Projects.Attestors.Create("projects/demo", &binaryauthorization.Attestor{}).Do()
		})},
		{"certificatemanager certificate", sdkCall(certificatemanager.NewService, func(s *certificatemanager.Service) (any, error) {
			return s.Projects.Locations.Certificates.Create(refusalGlobal, &certificatemanager.Certificate{}).Do()
		})},
		{"certificatemanager map", sdkCall(certificatemanager.NewService, func(s *certificatemanager.Service) (any, error) {
			return s.Projects.Locations.CertificateMaps.Create(refusalGlobal, &certificatemanager.CertificateMap{}).Do()
		})},
		{"certificatemanager map entry", sdkCall(certificatemanager.NewService, func(s *certificatemanager.Service) (any, error) {
			return s.Projects.Locations.CertificateMaps.CertificateMapEntries.Create(refusalGlobal+"/certificateMaps/none",
				&certificatemanager.CertificateMapEntry{}).Do()
		})},
		{"certificatemanager dns authorization", sdkCall(certificatemanager.NewService, func(s *certificatemanager.Service) (any, error) {
			return s.Projects.Locations.DnsAuthorizations.Create(refusalGlobal, &certificatemanager.DnsAuthorization{}).Do()
		})},
		{"clouddeploy pipeline", sdkCall(clouddeploy.NewService, func(s *clouddeploy.Service) (any, error) {
			return s.Projects.Locations.DeliveryPipelines.Create(refusalLoc, &clouddeploy.DeliveryPipeline{}).Do()
		})},
		{"clouddeploy target", sdkCall(clouddeploy.NewService, func(s *clouddeploy.Service) (any, error) {
			return s.Projects.Locations.Targets.Create(refusalLoc, &clouddeploy.Target{}).Do()
		})},
		{"cloudids endpoint", sdkCall(ids.NewService, func(s *ids.Service) (any, error) {
			return s.Projects.Locations.Endpoints.Create(refusalLoc, &ids.Endpoint{Severity: "BAD"}).Do()
		})},
		{"cloudtasks queue", sdkCall(cloudtasks.NewService, func(s *cloudtasks.Service) (any, error) {
			return s.Projects.Locations.Queues.Create(refusalLoc, &cloudtasks.Queue{}).Do()
		})},
		{"composer environment", sdkCall(composer.NewService, func(s *composer.Service) (any, error) {
			return s.Projects.Locations.Environments.Create(refusalLoc, &composer.Environment{}).Do()
		})},
		{"datafusion instance", sdkCall(datafusion.NewService, func(s *datafusion.Service) (any, error) {
			return s.Projects.Locations.Instances.Create(refusalLoc, &datafusion.Instance{}).Do()
		})},
		{"dataplex lake", sdkCall(dataplex.NewService, func(s *dataplex.Service) (any, error) {
			return s.Projects.Locations.Lakes.Create(refusalLoc, &dataplex.GoogleCloudDataplexV1Lake{}).Do()
		})},
		{"dataplex zone", sdkCall(dataplex.NewService, func(s *dataplex.Service) (any, error) {
			return s.Projects.Locations.Lakes.Zones.Create(refusalLoc+"/lakes/none",
				&dataplex.GoogleCloudDataplexV1Zone{Type: "BAD"}).Do()
		})},
		{"dataplex asset", sdkCall(dataplex.NewService, func(s *dataplex.Service) (any, error) {
			return s.Projects.Locations.Lakes.Zones.Assets.Create(refusalLoc+"/lakes/none/zones/none",
				&dataplex.GoogleCloudDataplexV1Asset{}).Do()
		})},
		{"dataproc cluster", sdkCall(dataproc.NewService, func(s *dataproc.Service) (any, error) {
			return s.Projects.Regions.Clusters.Create("demo", "us-central1", &dataproc.Cluster{}).Do()
		})},
		{"datastream profile", sdkCall(datastream.NewService, func(s *datastream.Service) (any, error) {
			return s.Projects.Locations.ConnectionProfiles.Create(refusalLoc, &datastream.ConnectionProfile{}).Do()
		})},
		{"datastream stream", sdkCall(datastream.NewService, func(s *datastream.Service) (any, error) {
			return s.Projects.Locations.Streams.Create(refusalLoc, &datastream.Stream{}).Do()
		})},
		{"filestore instance", sdkCall(file.NewService, func(s *file.Service) (any, error) {
			return s.Projects.Locations.Instances.Create(refusalLoc, &file.Instance{}).Do()
		})},
		{"gkebackup backup plan", sdkCall(gkebackup.NewService, func(s *gkebackup.Service) (any, error) {
			return s.Projects.Locations.BackupPlans.Create(refusalLoc, &gkebackup.BackupPlan{}).Do()
		})},
		{"gkebackup restore plan", sdkCall(gkebackup.NewService, func(s *gkebackup.Service) (any, error) {
			return s.Projects.Locations.RestorePlans.Create(refusalLoc, &gkebackup.RestorePlan{}).Do()
		})},
		{"gkehub membership", sdkCall(gkehub.NewService, func(s *gkehub.Service) (any, error) {
			return s.Projects.Locations.Memberships.Create(refusalGlobal, &gkehub.Membership{}).Do()
		})},
		{"gkehub feature", sdkCall(gkehub.NewService, func(s *gkehub.Service) (any, error) {
			return s.Projects.Locations.Features.Create(refusalGlobal, &gkehub.Feature{}).Do()
		})},
		{"metastore service", sdkCall(metastore.NewService, func(s *metastore.APIService) (any, error) {
			return s.Projects.Locations.Services.Create(refusalLoc, &metastore.Service{}).Do()
		})},
		{"networkconnectivity hub", sdkCall(networkconnectivity.NewService, func(s *networkconnectivity.Service) (any, error) {
			return s.Projects.Locations.Global.Hubs.Create(refusalGlobal, &networkconnectivity.Hub{}).Do()
		})},
		{"networkconnectivity spoke", sdkCall(networkconnectivity.NewService, func(s *networkconnectivity.Service) (any, error) {
			return s.Projects.Locations.Spokes.Create(refusalLoc, &networkconnectivity.Spoke{}).Do()
		})},
		{"privateca pool", sdkCall(privateca.NewService, func(s *privateca.Service) (any, error) {
			return s.Projects.Locations.CaPools.Create(refusalLoc, &privateca.CaPool{}).Do()
		})},
		{"privateca authority", sdkCall(privateca.NewService, func(s *privateca.Service) (any, error) {
			return s.Projects.Locations.CaPools.CertificateAuthorities.Create(refusalLoc+"/caPools/none", &privateca.CertificateAuthority{}).Do()
		})},
		{"privateca template", sdkCall(privateca.NewService, func(s *privateca.Service) (any, error) {
			return s.Projects.Locations.CertificateTemplates.Create(refusalLoc, &privateca.CertificateTemplate{}).Do()
		})},
		{"privateca certificate", sdkCall(privateca.NewService, func(s *privateca.Service) (any, error) {
			return s.Projects.Locations.CaPools.Certificates.Create(refusalLoc+"/caPools/none", &privateca.Certificate{}).Do()
		})},
		{"securesourcemanager instance", sdkCall(securesourcemanager.NewService, func(s *securesourcemanager.Service) (any, error) {
			return s.Projects.Locations.Instances.Create(refusalLoc, &securesourcemanager.Instance{}).Do()
		})},
		{"securesourcemanager repository", sdkCall(securesourcemanager.NewService, func(s *securesourcemanager.Service) (any, error) {
			return s.Projects.Locations.Repositories.Create(refusalLoc, &securesourcemanager.Repository{}).Do()
		})},
		{"securesourcemanager branch rule", sdkCall(securesourcemanager.NewService, func(s *securesourcemanager.Service) (any, error) {
			return s.Projects.Locations.Repositories.BranchRules.Create(refusalLoc+"/repositories/none", &securesourcemanager.BranchRule{}).Do()
		})},
		{"spanner instance", sdkCall(spanner.NewService, func(s *spanner.Service) (any, error) {
			return s.Projects.Instances.Create("projects/demo", &spanner.CreateInstanceRequest{Instance: &spanner.Instance{Config: "c"}}).Do()
		})},
		{"vpcaccess connector", sdkCall(vpcaccess.NewService, func(s *vpcaccess.Service) (any, error) {
			return s.Projects.Locations.Connectors.Create(refusalLoc, &vpcaccess.Connector{Network: "none", IpCidrRange: "10.8.0.0/28"}).Do()
		})},
		{"workflows workflow", sdkCall(workflows.NewService, func(s *workflows.Service) (any, error) {
			return s.Projects.Locations.Workflows.Create(refusalLoc, &workflows.Workflow{}).Do()
		})},
		{"backupdr vault", sdkCall(backupdr.NewService, func(s *backupdr.Service) (any, error) {
			return s.Projects.Locations.BackupVaults.Create("projects/demo/locations/-", &backupdr.BackupVault{}).Do()
		})},
		{"cloudasset feed", sdkCall(cloudasset.NewService, func(s *cloudasset.Service) (any, error) {
			return s.Feeds.Create("projects/demo", &cloudasset.CreateFeedRequest{Feed: &cloudasset.Feed{}}).Do()
		})},
		{"scheduler job", sdkCall(cloudscheduler.NewService, func(s *cloudscheduler.Service) (any, error) {
			return s.Projects.Locations.Jobs.Create(refusalLoc, &cloudscheduler.Job{
				HttpTarget: &cloudscheduler.HttpTarget{Uri: "https://example.com"},
			}).Do()
		})},
		{"kms ring", sdkCall(cloudkms.NewService, func(s *cloudkms.Service) (any, error) {
			return s.Projects.Locations.KeyRings.Create(refusalLoc, &cloudkms.KeyRing{}).Do()
		})},
		{"kms key", sdkCall(cloudkms.NewService, func(s *cloudkms.Service) (any, error) {
			return s.Projects.Locations.KeyRings.CryptoKeys.Create(refusalLoc+"/keyRings/r", &cloudkms.CryptoKey{}).Do()
		})},
	}
}

// badFields sends an id with a body the API refuses.
func badFields() []refusal {
	return []refusal{
		{"certificatemanager no type", sdkCall(certificatemanager.NewService, func(s *certificatemanager.Service) (any, error) {
			return s.Projects.Locations.Certificates.Create(refusalGlobal, &certificatemanager.Certificate{}).CertificateId("c1").Do()
		})},
		{"certificatemanager both types", sdkCall(certificatemanager.NewService, func(s *certificatemanager.Service) (any, error) {
			return s.Projects.Locations.Certificates.Create(refusalGlobal, &certificatemanager.Certificate{
				Managed:     &certificatemanager.ManagedCertificate{Domains: []string{"a.example.com"}},
				SelfManaged: &certificatemanager.SelfManagedCertificate{PemCertificate: "x"},
			}).CertificateId("c1").Do()
		})},
		{"clouddeploy target without a runtime", sdkCall(clouddeploy.NewService, func(s *clouddeploy.Service) (any, error) {
			return s.Projects.Locations.Targets.Create(refusalLoc, &clouddeploy.Target{}).TargetId("t1").Do()
		})},
		{"clouddeploy target with two runtimes", sdkCall(clouddeploy.NewService, func(s *clouddeploy.Service) (any, error) {
			return s.Projects.Locations.Targets.Create(refusalLoc, &clouddeploy.Target{
				Gke: &clouddeploy.GkeCluster{Cluster: "c"}, Run: &clouddeploy.CloudRunLocation{Location: "l"},
			}).TargetId("t1").Do()
		})},
		{"cloudids severity", sdkCall(ids.NewService, func(s *ids.Service) (any, error) {
			return s.Projects.Locations.Endpoints.Create(refusalLoc, &ids.Endpoint{Severity: "BAD", Network: "n"}).EndpointId("e1").Do()
		})},
		{"cloudids no severity", sdkCall(ids.NewService, func(s *ids.Service) (any, error) {
			return s.Projects.Locations.Endpoints.Create(refusalLoc, &ids.Endpoint{Network: "n"}).EndpointId("e1").Do()
		})},
		{"cloudtasks queue of another parent", sdkCall(cloudtasks.NewService, func(s *cloudtasks.Service) (any, error) {
			return s.Projects.Locations.Queues.Create(refusalLoc, &cloudtasks.Queue{Name: refusalGlobal + "/queues/q1"}).Do()
		})},
		{"dataplex zone type", sdkCall(dataplex.NewService, func(s *dataplex.Service) (any, error) {
			return s.Projects.Locations.Lakes.Zones.Create(refusalLoc+"/lakes/none",
				&dataplex.GoogleCloudDataplexV1Zone{Type: "BAD"}).ZoneId("z1").Do()
		})},
		{"dataplex zone location type", sdkCall(dataplex.NewService, func(s *dataplex.Service) (any, error) {
			return s.Projects.Locations.Lakes.Zones.Create(refusalLoc+"/lakes/none", &dataplex.GoogleCloudDataplexV1Zone{
				Type: "RAW", ResourceSpec: &dataplex.GoogleCloudDataplexV1ZoneResourceSpec{LocationType: "BAD"},
			}).ZoneId("z1").Do()
		})},
		{"dataplex asset type", sdkCall(dataplex.NewService, func(s *dataplex.Service) (any, error) {
			return s.Projects.Locations.Lakes.Zones.Assets.Create(refusalLoc+"/lakes/none/zones/none", &dataplex.GoogleCloudDataplexV1Asset{
				ResourceSpec: &dataplex.GoogleCloudDataplexV1AssetResourceSpec{Type: "BAD"},
			}).AssetId("a1").Do()
		})},
		{"dataplex zone type patch", sdkCall(dataplex.NewService, func(s *dataplex.Service) (any, error) {
			return s.Projects.Locations.Lakes.Zones.Patch(refusalLoc+"/lakes/none/zones/none",
				&dataplex.GoogleCloudDataplexV1Zone{Type: "BAD"}).UpdateMask("type").Do()
		})},
		{"networkconnectivity spoke without a link", sdkCall(networkconnectivity.NewService, func(s *networkconnectivity.Service) (any, error) {
			return s.Projects.Locations.Spokes.Create(refusalLoc, &networkconnectivity.Spoke{Hub: "h"}).SpokeId("s1").Do()
		})},
		{"networkconnectivity patch without a link", sdkCall(networkconnectivity.NewService, func(s *networkconnectivity.Service) (any, error) {
			return s.Projects.Locations.Spokes.Patch(refusalLoc+"/spokes/none", &networkconnectivity.Spoke{Hub: "h"}).Do()
		})},
		{"securesourcemanager no instance", sdkCall(securesourcemanager.NewService, func(s *securesourcemanager.Service) (any, error) {
			return s.Projects.Locations.Repositories.Create(refusalLoc, &securesourcemanager.Repository{}).RepositoryId("r1").Do()
		})},
		{"spanner database statement", sdkCall(spanner.NewService, func(s *spanner.Service) (any, error) {
			return s.Projects.Instances.Databases.Create("projects/demo/instances/none", &spanner.CreateDatabaseRequest{CreateStatement: "x"}).Do()
		})},
		{"spanner restore without an id", sdkCall(spanner.NewService, func(s *spanner.Service) (any, error) {
			return s.Projects.Instances.Databases.Restore("projects/demo/instances/none", &spanner.RestoreDatabaseRequest{Backup: "b"}).Do()
		})},
		{"spanner backup mask", sdkCall(spanner.NewService, func(s *spanner.Service) (any, error) {
			return s.Projects.Instances.Backups.Patch("projects/demo/instances/none/backups/none", &spanner.Backup{}).UpdateMask("database").Do()
		})},
		{"filestore access mode", sdkCall(file.NewService, func(s *file.Service) (any, error) {
			return s.Projects.Locations.Instances.Create(refusalLoc, &file.Instance{
				FileShares: []*file.FileShareConfig{{NfsExportOptions: []*file.NfsExportOptions{{AccessMode: "BAD"}}}},
			}).InstanceId("i1").Do()
		})},
		{"filestore squash mode", sdkCall(file.NewService, func(s *file.Service) (any, error) {
			return s.Projects.Locations.Instances.Create(refusalLoc, &file.Instance{
				FileShares: []*file.FileShareConfig{{NfsExportOptions: []*file.NfsExportOptions{{SquashMode: "BAD"}}}},
			}).InstanceId("i1").Do()
		})},
		{"filestore network mode", sdkCall(file.NewService, func(s *file.Service) (any, error) {
			return s.Projects.Locations.Instances.Create(refusalLoc, &file.Instance{
				Networks: []*file.NetworkConfig{{Modes: []string{"BAD"}}},
			}).InstanceId("i1").Do()
		})},
		{"filestore connect mode", sdkCall(file.NewService, func(s *file.Service) (any, error) {
			return s.Projects.Locations.Instances.Create(refusalLoc, &file.Instance{
				Networks: []*file.NetworkConfig{{ConnectMode: "BAD"}},
			}).InstanceId("i1").Do()
		})},
		{"filestore tier", sdkCall(file.NewService, func(s *file.Service) (any, error) {
			return s.Projects.Locations.Instances.Create(refusalLoc, &file.Instance{
				Tier: "BAD",
			}).InstanceId("i1").Do()
		})},
		{"filestore access mode in a patch", sdkCall(file.NewService, func(s *file.Service) (any, error) {
			return s.Projects.Locations.Instances.Patch(refusalLoc+"/instances/none", &file.Instance{
				FileShares: []*file.FileShareConfig{{NfsExportOptions: []*file.NfsExportOptions{{AccessMode: "BAD"}}}},
			}).UpdateMask("file_shares").Do()
		})},
		{"scheduler no target", sdkCall(cloudscheduler.NewService, func(s *cloudscheduler.Service) (any, error) {
			return s.Projects.Locations.Jobs.Create(refusalLoc, &cloudscheduler.Job{
				Name: refusalLoc + "/jobs/j",
			}).Do()
		})},
		{"scheduler method", sdkCall(cloudscheduler.NewService, func(s *cloudscheduler.Service) (any, error) {
			return s.Projects.Locations.Jobs.Create(refusalLoc, &cloudscheduler.Job{
				HttpTarget: &cloudscheduler.HttpTarget{HttpMethod: "BAD"},
			}).Do()
		})},
		{"scheduler App Engine method", sdkCall(cloudscheduler.NewService, func(s *cloudscheduler.Service) (any, error) {
			return s.Projects.Locations.Jobs.Create(refusalLoc, &cloudscheduler.Job{
				AppEngineHttpTarget: &cloudscheduler.AppEngineHttpTarget{HttpMethod: "BAD"},
			}).Do()
		})},
		{"scheduler method in a patch", sdkCall(cloudscheduler.NewService, func(s *cloudscheduler.Service) (any, error) {
			return s.Projects.Locations.Jobs.Patch(refusalLoc+"/jobs/j", &cloudscheduler.Job{
				HttpTarget: &cloudscheduler.HttpTarget{HttpMethod: "BAD"},
			}).Do()
		})},
		{"secretmanager no replication", sdkCall(secretmanager.NewService, func(s *secretmanager.Service) (any, error) {
			return s.Projects.Secrets.Create("projects/demo", &secretmanager.Secret{}).SecretId("s").Do()
		})},
		{"secretmanager empty replication", sdkCall(secretmanager.NewService, func(s *secretmanager.Service) (any, error) {
			return s.Projects.Secrets.Create("projects/demo", &secretmanager.Secret{
				Replication: &secretmanager.Replication{},
			}).SecretId("s").Do()
		})},
		{"secretmanager no replicas", sdkCall(secretmanager.NewService, func(s *secretmanager.Service) (any, error) {
			return s.Projects.Secrets.Create("projects/demo", &secretmanager.Secret{
				Replication: &secretmanager.Replication{UserManaged: &secretmanager.UserManaged{}},
			}).SecretId("s").Do()
		})},
		{"kms ring id", sdkCall(cloudkms.NewService, func(s *cloudkms.Service) (any, error) {
			return s.Projects.Locations.KeyRings.Create(refusalLoc, &cloudkms.KeyRing{}).KeyRingId("a b").Do()
		})},
		{"kms key id", sdkCall(cloudkms.NewService, func(s *cloudkms.Service) (any, error) {
			return s.Projects.Locations.KeyRings.CryptoKeys.Create(refusalLoc+"/keyRings/r", &cloudkms.CryptoKey{}).CryptoKeyId("a b").Do()
		})},
		{"kms no purpose", sdkCall(cloudkms.NewService, func(s *cloudkms.Service) (any, error) {
			return s.Projects.Locations.KeyRings.CryptoKeys.Create(refusalLoc+"/keyRings/r", &cloudkms.CryptoKey{
				Labels: map[string]string{"a": "b"},
			}).CryptoKeyId("k").Do()
		})},
		{"kms purpose", sdkCall(cloudkms.NewService, func(s *cloudkms.Service) (any, error) {
			return s.Projects.Locations.KeyRings.CryptoKeys.Create(refusalLoc+"/keyRings/r", &cloudkms.CryptoKey{
				Purpose: "BAD",
			}).CryptoKeyId("k").Do()
		})},
		{"kms protection level", sdkCall(cloudkms.NewService, func(s *cloudkms.Service) (any, error) {
			return s.Projects.Locations.KeyRings.CryptoKeys.Create(refusalLoc+"/keyRings/r", &cloudkms.CryptoKey{
				Purpose: "MAC", VersionTemplate: &cloudkms.CryptoKeyVersionTemplate{ProtectionLevel: "BAD"},
			}).CryptoKeyId("k").Do()
		})},
		{"kms no algorithm", sdkCall(cloudkms.NewService, func(s *cloudkms.Service) (any, error) {
			return s.Projects.Locations.KeyRings.CryptoKeys.Create(refusalLoc+"/keyRings/r", &cloudkms.CryptoKey{
				Purpose: "MAC",
			}).CryptoKeyId("k").Do()
		})},
		{"kms algorithm", sdkCall(cloudkms.NewService, func(s *cloudkms.Service) (any, error) {
			return s.Projects.Locations.KeyRings.CryptoKeys.Create(refusalLoc+"/keyRings/r", &cloudkms.CryptoKey{
				Purpose: "ENCRYPT_DECRYPT", VersionTemplate: &cloudkms.CryptoKeyVersionTemplate{Algorithm: "BAD"},
			}).CryptoKeyId("k").Do()
		})},
		{"kms destroy duration", sdkCall(cloudkms.NewService, func(s *cloudkms.Service) (any, error) {
			return s.Projects.Locations.KeyRings.CryptoKeys.Create(refusalLoc+"/keyRings/r", &cloudkms.CryptoKey{
				Purpose: "ENCRYPT_DECRYPT", DestroyScheduledDuration: "BAD",
			}).CryptoKeyId("k").Do()
		})},
		{"kms rotation period", sdkCall(cloudkms.NewService, func(s *cloudkms.Service) (any, error) {
			return s.Projects.Locations.KeyRings.CryptoKeys.Create(refusalLoc+"/keyRings/r", &cloudkms.CryptoKey{
				Purpose: "ENCRYPT_DECRYPT", RotationPeriod: "BAD",
			}).CryptoKeyId("k").Do()
		})},
		{"kms patched algorithm", sdkCall(cloudkms.NewService, func(s *cloudkms.Service) (any, error) {
			return s.Projects.Locations.KeyRings.CryptoKeys.Patch(refusalLoc+"/keyRings/r/cryptoKeys/k", &cloudkms.CryptoKey{
				VersionTemplate: &cloudkms.CryptoKeyVersionTemplate{Algorithm: "BAD"},
			}).UpdateMask("versionTemplate").Do()
		})},
		{"kms patched protection level", sdkCall(cloudkms.NewService, func(s *cloudkms.Service) (any, error) {
			return s.Projects.Locations.KeyRings.CryptoKeys.Patch(refusalLoc+"/keyRings/r/cryptoKeys/k", &cloudkms.CryptoKey{
				VersionTemplate: &cloudkms.CryptoKeyVersionTemplate{ProtectionLevel: "BAD"},
			}).UpdateMask("versionTemplate").Do()
		})},
		{"kms new version state", sdkCall(cloudkms.NewService, func(s *cloudkms.Service) (any, error) {
			versions := s.Projects.Locations.KeyRings.CryptoKeys.CryptoKeyVersions

			return versions.Create(refusalLoc+"/keyRings/r/cryptoKeys/k", &cloudkms.CryptoKeyVersion{
				State: "DESTROYED",
			}).Do()
		})},
		{"kms version state", sdkCall(cloudkms.NewService, func(s *cloudkms.Service) (any, error) {
			versions := s.Projects.Locations.KeyRings.CryptoKeys.CryptoKeyVersions

			return versions.Patch(refusalLoc+"/keyRings/r/cryptoKeys/k/cryptoKeyVersions/1", &cloudkms.CryptoKeyVersion{
				State: "BAD",
			}).UpdateMask("state").Do()
		})},
		{"kms plaintext", sdkCall(cloudkms.NewService, func(s *cloudkms.Service) (any, error) {
			return s.Projects.Locations.KeyRings.CryptoKeys.Encrypt(refusalLoc+"/keyRings/r/cryptoKeys/k", &cloudkms.EncryptRequest{
				Plaintext: strings.Repeat("AAAA", 1<<15),
			}).Do()
		})},
	}
}

// badChanges sends Cloud DNS changes and zones whose content is refused.
func badChanges() []refusal {
	www := &dns.ResourceRecordSet{Name: "www.example.com.", Type: "A", Ttl: 60, Rrdatas: []string{"192.0.2.1"}}
	change := func(c *dns.Change) func(context.Context, option.ClientOption) error {
		return sdkCall(dns.NewService, func(s *dns.Service) (any, error) {
			zone := &dns.ManagedZone{Name: "refusals", DnsName: "example.com.", Description: "d"}
			if _, err := s.ManagedZones.Create("demo", zone).Do(); err != nil && !strings.Contains(err.Error(), "already exists") {
				return nil, err
			}

			return s.Changes.Create("demo", "refusals", c).Do()
		})
	}
	private := func(z *dns.ManagedZone) func(context.Context, option.ClientOption) error {
		z.Name, z.DnsName, z.Description = "fwd", "fwd.example.", "d"

		return sdkCall(dns.NewService, func(s *dns.Service) (any, error) { return s.ManagedZones.Create("demo", z).Do() })
	}
	forward := func(ip string) *dns.ManagedZoneForwardingConfig {
		return &dns.ManagedZoneForwardingConfig{TargetNameServers: []*dns.ManagedZoneForwardingConfigNameServerTarget{{Ipv4Address: ip}}}
	}

	return []refusal{
		{"clouddns deletion twice", change(&dns.Change{Deletions: []*dns.ResourceRecordSet{www, www}})},
		{"clouddns addition twice", change(&dns.Change{Additions: []*dns.ResourceRecordSet{www, www}})},
		{"clouddns apex deletion", change(&dns.Change{Deletions: []*dns.ResourceRecordSet{{Name: "example.com.", Type: "NS"}}})},
		{"clouddns no data", change(&dns.Change{Additions: []*dns.ResourceRecordSet{{Name: "a.example.com.", Type: "A"}}})},
		{"clouddns outside the zone", change(&dns.Change{
			Additions: []*dns.ResourceRecordSet{{Name: "a.example.org.", Type: "A", Rrdatas: www.Rrdatas}},
		})},
		{"clouddns public forwarding", private(&dns.ManagedZone{ForwardingConfig: forward("192.0.2.1")})},
		{"clouddns forwarding target", private(&dns.ManagedZone{Visibility: "private", ForwardingConfig: forward("bad")})},
	}
}

// badProjects sends projects that Resource Manager refuses.
func badProjects() []refusal {
	labels := map[string]string{}
	for i := range 65 {
		labels[fmt.Sprintf("l%d", i)] = "v"
	}

	return []refusal{
		{"resourcemanager id", sdkCall(crmv1.NewService, func(s *crmv1.Service) (any, error) {
			return s.Projects.Create(&crmv1.Project{ProjectId: "Bad"}).Do()
		})},
		{"resourcemanager name", sdkCall(crmv1.NewService, func(s *crmv1.Service) (any, error) {
			return s.Projects.Create(&crmv1.Project{ProjectId: "refused", Name: "abc"}).Do()
		})},
		{"resourcemanager parent", sdkCall(crmv1.NewService, func(s *crmv1.Service) (any, error) {
			return s.Projects.Create(&crmv1.Project{ProjectId: "refused", Parent: &crmv1.ResourceId{Type: "team", Id: "1"}}).Do()
		})},
		{"resourcemanager labels", sdkCall(crmv1.NewService, func(s *crmv1.Service) (any, error) {
			return s.Projects.Create(&crmv1.Project{ProjectId: "refused", Labels: labels}).Do()
		})},
		{"resourcemanager changed id", sdkCall(crmv1.NewService, func(s *crmv1.Service) (any, error) {
			return s.Projects.Update("demo", &crmv1.Project{ProjectId: "other-project"}).Do()
		})},
		{"resourcemanager updated name", sdkCall(crmv1.NewService, func(s *crmv1.Service) (any, error) {
			return s.Projects.Update("demo", &crmv1.Project{Name: "abc"}).Do()
		})},
		{"resourcemanager v3 id", sdkCall(cloudresourcemanager.NewService, func(s *cloudresourcemanager.Service) (any, error) {
			return s.Projects.Create(&cloudresourcemanager.Project{ProjectId: "Bad"}).Do()
		})},
		{"resourcemanager v3 name", sdkCall(cloudresourcemanager.NewService, func(s *cloudresourcemanager.Service) (any, error) {
			return s.Projects.Create(&cloudresourcemanager.Project{ProjectId: "refused", DisplayName: "abc"}).Do()
		})},
		{"resourcemanager v3 patched name", sdkCall(cloudresourcemanager.NewService, func(s *cloudresourcemanager.Service) (any, error) {
			return s.Projects.Patch("projects/demo", &cloudresourcemanager.Project{DisplayName: "abc"}).UpdateMask("displayName").Do()
		})},
		{"resourcemanager v3 name outside the mask", sdkCall(cloudresourcemanager.NewService, func(s *cloudresourcemanager.Service) (any, error) {
			return s.Projects.Patch("projects/demo", &cloudresourcemanager.Project{DisplayName: "abc"}).UpdateMask("labels").Do()
		})},
		{"resourcemanager v3 move without a parent", sdkCall(cloudresourcemanager.NewService, func(s *cloudresourcemanager.Service) (any, error) {
			return s.Projects.Move("projects/demo", &cloudresourcemanager.MoveProjectRequest{}).Do()
		})},
	}
}

// badIdentities sends service accounts and custom roles that IAM refuses. The
// deleted role is made here, so the rows run in order.
func badIdentities() []refusal {
	const role = "projects/demo/roles/refusedRole"

	long := strings.Repeat("a", 301)
	many := make([]string, 3001)

	for i := range many {
		many[i] = "storage.buckets.get"
	}

	return []refusal{
		{"iam no account id", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			return s.Projects.ServiceAccounts.Create("projects/demo", &iam.CreateServiceAccountRequest{}).Do()
		})},
		{"iam account id", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			return s.Projects.ServiceAccounts.Create("projects/demo", &iam.CreateServiceAccountRequest{AccountId: "Bad"}).Do()
		})},
		{"iam display name", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			return s.Projects.ServiceAccounts.Create("projects/demo", &iam.CreateServiceAccountRequest{
				AccountId: "refused", ServiceAccount: &iam.ServiceAccount{DisplayName: long},
			}).Do()
		})},
		{"iam description", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			return s.Projects.ServiceAccounts.Create("projects/demo", &iam.CreateServiceAccountRequest{
				AccountId: "refused", ServiceAccount: &iam.ServiceAccount{Description: long},
			}).Do()
		})},
		{"iam patched display name", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			return s.Projects.ServiceAccounts.Patch("projects/demo/serviceAccounts/none@demo.iam.gserviceaccount.com", &iam.PatchServiceAccountRequest{
				ServiceAccount: &iam.ServiceAccount{DisplayName: long}, UpdateMask: "displayName",
			}).Do()
		})},
		{"iam role id", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			return s.Projects.Roles.Create("projects/demo", &iam.CreateRoleRequest{RoleId: "a-b", Role: &iam.Role{}}).Do()
		})},
		{"iam role permission", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			return s.Projects.Roles.Create("projects/demo", &iam.CreateRoleRequest{
				RoleId: "refused", Role: &iam.Role{IncludedPermissions: []string{"bad"}},
			}).Do()
		})},
		{"iam role stage", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			return s.Projects.Roles.Create("projects/demo", &iam.CreateRoleRequest{
				RoleId: "refused", Role: &iam.Role{Stage: "BAD"},
			}).Do()
		})},
		{"iam role permissions", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			return s.Projects.Roles.Create("projects/demo", &iam.CreateRoleRequest{
				RoleId: "refused", Role: &iam.Role{IncludedPermissions: many},
			}).Do()
		})},
		{"iam role title", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			return s.Projects.Roles.Create("projects/demo", &iam.CreateRoleRequest{
				RoleId: "refused", Role: &iam.Role{Title: long},
			}).Do()
		})},
		{"iam role description", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			return s.Projects.Roles.Create("projects/demo", &iam.CreateRoleRequest{
				RoleId: "refused", Role: &iam.Role{Description: long},
			}).Do()
		})},
		{"iam patched role stage", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			if _, err := s.Projects.Roles.Create("projects/demo", &iam.CreateRoleRequest{RoleId: "refusedRole", Role: &iam.Role{}}).Do(); err != nil {
				return nil, err
			}

			return s.Projects.Roles.Patch(role, &iam.Role{Stage: "BAD"}).UpdateMask("stage").Do()
		})},
		{"iam patched role permission", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			return s.Projects.Roles.Patch(role, &iam.Role{IncludedPermissions: []string{"bad"}}).UpdateMask("includedPermissions").Do()
		})},
		{"iam deleted role", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			if _, err := s.Projects.Roles.Delete(role).Do(); err != nil {
				return nil, err
			}

			return s.Projects.Roles.Delete(role).Do()
		})},
		{"iam patched deleted role", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			return s.Projects.Roles.Patch(role, &iam.Role{Title: "t"}).UpdateMask("title").Do()
		})},
		{"iam Google-managed key", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			accounts := s.Projects.ServiceAccounts

			account, err := accounts.Create("projects/demo", &iam.CreateServiceAccountRequest{AccountId: "refused"}).Do()
			if err != nil {
				return nil, err
			}

			if _, err = accounts.SignBlob(account.Name, &iam.SignBlobRequest{BytesToSign: "aGk="}).Do(); err != nil {
				return nil, err
			}

			keys, err := accounts.Keys.List(account.Name).KeyTypes("SYSTEM_MANAGED").Do()
			if err != nil || len(keys.Keys) != 1 {
				return nil, fmt.Errorf("list keys: %v, %w", keys, err)
			}

			return accounts.Keys.Delete(keys.Keys[0].Name).Do()
		})},
		{"iam key of a missing account", sdkCall(iam.NewService, func(s *iam.Service) (any, error) {
			return s.Projects.ServiceAccounts.Keys.Delete("projects/demo/serviceAccounts/none@demo.iam.gserviceaccount.com/keys/k").Do()
		})},
	}
}

// badBackendBuckets sends backend buckets that Compute refuses. Each row
// makes the Cloud Storage bucket they name; after the first it is there already.
func badBackendBuckets() []refusal {
	const assets = "refusal-assets"

	policy := func(p *compute.BackendBucketCdnPolicy) *compute.BackendBucket {
		return &compute.BackendBucket{BucketName: assets, CdnPolicy: p}
	}

	insert := func(b *compute.BackendBucket) func(context.Context, option.ClientOption) error {
		b.Name = "refused"

		refused := sdkCall(compute.NewService, func(s *compute.Service) (any, error) {
			return s.BackendBuckets.Insert("demo", b).Do()
		})

		return func(ctx context.Context, o option.ClientOption) error {
			_ = sdkCall(storage.NewService, func(s *storage.Service) (any, error) {
				return s.Buckets.Insert("demo", &storage.Bucket{Name: assets}).Do()
			})(ctx, o)

			return refused(ctx, o)
		}
	}

	return []refusal{
		{"compute backend bucket no bucket", insert(&compute.BackendBucket{})},
		{"compute backend bucket compression mode", insert(&compute.BackendBucket{BucketName: assets, CompressionMode: "BAD"})},
		{"compute backend bucket cache mode", insert(policy(&compute.BackendBucketCdnPolicy{CacheMode: "BAD"}))},
		{"compute backend bucket stale time", insert(policy(&compute.BackendBucketCdnPolicy{ServeWhileStale: 604801}))},
		{"compute backend bucket TTL of the mode", insert(policy(&compute.BackendBucketCdnPolicy{CacheMode: "USE_ORIGIN_HEADERS", ClientTtl: 5}))},
		{"compute backend bucket TTL above the maximum", insert(policy(&compute.BackendBucketCdnPolicy{DefaultTtl: 20, MaxTtl: 10}))},
		{"compute backend bucket bypass headers", insert(policy(&compute.BackendBucketCdnPolicy{
			BypassCacheOnRequestHeaders: make([]*compute.BackendBucketCdnPolicyBypassCacheOnRequestHeader, 6),
		}))},
		{"compute backend bucket negative caching", insert(policy(&compute.BackendBucketCdnPolicy{
			NegativeCachingPolicy: []*compute.BackendBucketCdnPolicyNegativeCachingPolicy{{Code: 404, Ttl: 5}},
		}))},
	}
}

// notFound reads resources that do not exist.
func notFound() []refusal {
	return []refusal{
		{"alloydb cluster", sdkCall(alloydb.NewService, func(s *alloydb.Service) (any, error) {
			return s.Projects.Locations.Clusters.Get(refusalLoc + "/clusters/none").Do()
		})},
		{"alloydb instance", sdkCall(alloydb.NewService, func(s *alloydb.Service) (any, error) {
			return s.Projects.Locations.Clusters.Instances.Get(refusalLoc + "/clusters/none/instances/none").Do()
		})},
		{"alloydb backup", sdkCall(alloydb.NewService, func(s *alloydb.Service) (any, error) {
			return s.Projects.Locations.Backups.Get(refusalLoc + "/backups/none").Do()
		})},
		{"cloudsql instance", sdkCall(sqladmin.NewService, func(s *sqladmin.Service) (any, error) {
			return s.Instances.Get("demo", "none").Do()
		})},
		{"cloudsql connect settings", sdkCall(sqladmin.NewService, func(s *sqladmin.Service) (any, error) {
			return s.Connect.Get("demo", "none").Do()
		})},
		{"cloudsql backup run", sdkCall(sqladmin.NewService, func(s *sqladmin.Service) (any, error) {
			return s.BackupRuns.Get("demo", "none", 1).Do()
		})},
	}
}
