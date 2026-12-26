package pricing_test

import (
	"math"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/pricing"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

func approx(a, b float64) bool { return math.Abs(a-b) < 0.01 }

func TestMonthlyPerSKU(t *testing.T) {
	// A known SKU is priced at its hourly rate × 730 in the base region.
	// t3.micro = 0.0104/hr → ~7.59/mo.
	if got := pricing.Monthly("aws", "compute", "Instance", "t3.micro", "us-east-1", nil); !approx(got, 0.0104*pricing.HoursPerMonth) {
		t.Fatalf("t3.micro us-east-1 = %.4f, want ~%.4f", got, 0.0104*pricing.HoursPerMonth)
	}

	// A larger SKU costs more than a smaller one.
	if pricing.Monthly("aws", "compute", "Instance", "m5.4xlarge", "us-east-1", nil) <=
		pricing.Monthly("aws", "compute", "Instance", "t3.micro", "us-east-1", nil) {
		t.Fatal("m5.4xlarge should cost more than t3.micro")
	}

	// Azure and GCP SKUs are priced too.
	if pricing.Monthly("azure", "compute", "Instance", "Standard_D4s_v5", "eastus", nil) <= 0 {
		t.Fatal("Azure D4s_v5 should be priced")
	}
	if pricing.Monthly("gcp", "compute", "Instance", "n2-standard-4", "us-central1", nil) <= 0 {
		t.Fatal("GCP n2-standard-4 should be priced")
	}
}

func TestMonthlyPerRegion(t *testing.T) {
	base := pricing.Monthly("aws", "compute", "Instance", "m5.large", "us-east-1", nil)
	saoPaulo := pricing.Monthly("aws", "compute", "Instance", "m5.large", "sa-east-1", nil)

	// sa-east-1 has a >1 multiplier, so it must cost more than us-east-1.
	if saoPaulo <= base {
		t.Fatalf("sa-east-1 (%.2f) should exceed us-east-1 (%.2f)", saoPaulo, base)
	}
}

func TestMonthlyUnknownSKUFallsBackNotZero(t *testing.T) {
	if got := pricing.Monthly("aws", "compute", "Instance", "made-up.mega", "us-east-1", nil); got <= 0 {
		t.Fatalf("unknown SKU should use the default rate, got %.4f", got)
	}
}

func TestMonthlyDBAndFlat(t *testing.T) {
	if pricing.Monthly("aws", "relationaldb", "DBInstance", "db.m5.large", "us-east-1", nil) <= 0 {
		t.Fatal("RDS db.m5.large should be priced")
	}
	if pricing.Monthly("aws", "kubernetes", "Cluster", "", "us-east-1", nil) <= 0 {
		t.Fatal("EKS control plane should be priced")
	}
	if pricing.Monthly("aws", "networking", "ElasticIP", "", "us-east-1", nil) <= 0 {
		t.Fatal("idle EIP should be priced")
	}
}

func TestMonthlyVolumeBySize(t *testing.T) {
	// Uses the exact props key the volume walker emits ("diskSizeGB"), so the
	// wired discovery→pricing path is exercised, not a synthetic key.
	// A 100 GB gp3 volume ≈ 0.08 × 100 = $8/mo.
	got := pricing.Monthly("aws", "compute", "Volume", "gp3", "us-east-1", map[string]any{"diskSizeGB": float64(100)})
	if !approx(got, 0.08*100) {
		t.Fatalf("100GB gp3 = %.2f, want ~8.00", got)
	}

	// No size → not estimated.
	if got := pricing.Monthly("aws", "compute", "Volume", "gp3", "us-east-1", nil); got != 0 {
		t.Fatalf("volume without size = %.2f, want 0", got)
	}
}

// Azure managed disks and GCE PDs must price too: the walker's VolumeType maps
// to the provider's disk rate, not a hardcoded AWS prefix.
func TestMonthlyVolumeAzureGCP(t *testing.T) {
	// Azure Premium_LRS 100 GB ≈ 0.135 × 100 = $13.50/mo.
	got := pricing.Monthly("azure", "compute", "Volume", "Premium_LRS", "eastus",
		map[string]any{"diskSizeGB": float64(100)})
	if !approx(got, 0.135*100) {
		t.Fatalf("100GB Premium_LRS = %.2f, want ~13.50", got)
	}

	// GCP pd-ssd 50 GB ≈ 0.17 × 50 = $8.50/mo.
	got = pricing.Monthly("gcp", "compute", "Volume", "pd-ssd", "us-central1",
		map[string]any{"diskSizeGB": float64(50)})
	if !approx(got, 0.17*50) {
		t.Fatalf("50GB pd-ssd = %.2f, want ~8.50", got)
	}
}

// Load balancers and NAT gateways are priced by their flat provisioned rate,
// per provider.
func TestMonthlyLoadBalancerAndNAT(t *testing.T) {
	if got := pricing.Monthly("aws", "loadbalancer", "LoadBalancer", "", "us-east-1", nil); got <= 0 {
		t.Fatal("AWS load balancer should be priced")
	}

	if got := pricing.Monthly("gcp", "networking", "NatGateway", "", "us-central1", nil); got <= 0 {
		t.Fatal("GCP NAT gateway should be priced")
	}
}

func TestMonthlyUsageBasedIsZero(t *testing.T) {
	for _, tc := range [][2]string{{"storage", "Bucket"}, {"database", "Table"}, {"networking", "VPC"}} {
		if got := pricing.Monthly("aws", tc[0], tc[1], "", "us-east-1", nil); got != 0 {
			t.Fatalf("%s/%s = %.4f, want 0 (usage-based)", tc[0], tc[1], got)
		}
	}
}

// Object storage costs the stored gigabytes at the rate of their class.
func TestMonthlyObjectStorage(t *testing.T) {
	const gb = int64(1 << 30)

	cases := []struct {
		provider, sku, region, class string
		perGB                        float64
	}{
		{"aws", "", "us-east-1", "STANDARD", 0.023},
		{"aws", "", "us-east-1", "STANDARD_IA", 0.0125},
		{"aws", "", "us-east-1", "DEEP_ARCHIVE", 0.00099},
		{"aws", "", "us-east-1", "SNOW", 0.023}, // an unlisted class costs the default one
		{"azure", "Standard_LRS", "eastus", "Hot", 0.0208},
		{"azure", "Standard_RAGRS", "eastus", "Cool", 0.0425},
		{"azure", "Premium_LRS", "eastus", "Premium", 0.15},
		{"azure", "", "eastus", "Archive", 0.00099},
		{"gcp", "", "us-central1", "STANDARD", 0.02},
		{"gcp", "", "US", "NEARLINE", 0.015},
		{"gcp", "", "us-central1", "ARCHIVE", 0.0012},
		{"oci", "", "us-ashburn-1", "Standard", 0.0255},
		{"oci", "", "us-ashburn-1", "InfrequentAccess", 0.01},
		{"oci", "", "us-ashburn-1", "Archive", 0.0026},
	}

	for _, tc := range cases {
		t.Run(tc.provider+"/"+tc.class+tc.sku, func(t *testing.T) {
			bucket := func(size int64) float64 {
				return pricing.Monthly(tc.provider, "storage", "Bucket", tc.sku, tc.region,
					map[string]any{"sizeBytes": size, "storageClass": tc.class})
			}

			if got := bucket(100 * gb); math.Abs(got-100*tc.perGB) > 1e-9 {
				t.Errorf("100 GB = %v, want %v", got, 100*tc.perGB)
			}

			if got := bucket(0); got != 0 {
				t.Errorf("an empty bucket = %v, want 0", got)
			}
		})
	}
}

// A discovered bucket adds up its classes, and any other resource costs what
// Monthly says.
func TestMonthlyResource(t *testing.T) {
	bucket := &resourcediscovery.Resource{
		Provider: "aws", Service: "storage", Type: "Bucket", Region: "us-east-1",
		StoredBytes: map[string]int64{"STANDARD": 1 << 30, "GLACIER": 2 << 30},
	}
	if got, want := pricing.MonthlyResource(bucket), 0.023+2*0.0036; math.Abs(got-want) > 1e-9 {
		t.Fatalf("bucket = %v, want %v", got, want)
	}

	bucket.StoredBytes = nil
	if got := pricing.MonthlyResource(bucket); got != 0 {
		t.Fatalf("empty bucket = %v, want 0", got)
	}

	vm := &resourcediscovery.Resource{Provider: "aws", Service: "compute", Type: "Instance", SKU: "t3.micro", Region: "us-east-1"}
	if got, want := pricing.MonthlyResource(vm), 0.0104*pricing.HoursPerMonth; math.Abs(got-want) > 1e-9 {
		t.Fatalf("instance = %v, want %v", got, want)
	}
}

func TestMonthlyOCI(t *testing.T) {
	const hours = pricing.HoursPerMonth

	size := func(ocpus, gb float64) map[string]any { return map[string]any{"ocpus": ocpus, "memoryInGBs": gb} }

	cases := []struct {
		name, service, typ, sku string
		props                   map[string]any
		want                    float64
	}{
		{"flexible", "compute", "Instance", "VM.Standard.E4.Flex", size(2, 32), (2*0.025 + 32*0.0015) * hours},
		{"bare metal", "compute", "Instance", "BM.Standard.E4.128", size(128, 2048), (128*0.025 + 2048*0.0015) * hours},
		{"memory included", "compute", "Instance", "VM.Standard2.4", size(4, 60), 4 * 0.0638 * hours},
		{"numbered series", "compute", "Instance", "VM.Standard3.Flex", size(1, 16), (0.04 + 16*0.0015) * hours},
		{"unknown shape", "compute", "Instance", "VM.New.Flex", size(1, 1), 0.10 * hours},
		{"unknown size", "compute", "Instance", "VM.Standard.E4.Flex", nil, 0.10 * hours},
		{"block volume", "compute", "Volume", "", map[string]any{"diskSizeGB": 100, "diskIOPSReadWrite": 10}, 100 * (0.0255 + 10*0.0017)},
		{"load balancer", "loadbalancer", "LoadBalancer", "", nil, 0.0113 * hours},
		{"database", "relationaldb", "DBInstance", "MySQL.8", nil, 8 * 0.0366 * hours},
		{"public ip", "networking", "ElasticIP", "", nil, 0},
		{"nat gateway", "networking", "NatGateway", "", nil, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := pricing.Monthly("oci", tc.service, tc.typ, tc.sku, "us-ashburn-1", tc.props)
			if math.Abs(got-tc.want) > 1e-6 {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
