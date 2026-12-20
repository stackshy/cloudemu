package eventbridge

import "testing"

func TestRegionSizeLimitPreserved(t *testing.T) {
	for _, tc := range []struct {
		region string
		want   int
	}{
		{"af-south-1", putEventsSizeLimit},
		{"ap-east-1", putEventsSizeLimit},
		{"ap-east-2", legacyPutEventsSizeLimit},
		{"ap-northeast-1", putEventsSizeLimit},
		{"ap-northeast-2", putEventsSizeLimit},
		{"ap-northeast-3", putEventsSizeLimit},
		{"ap-south-1", putEventsSizeLimit},
		{"ap-south-2", putEventsSizeLimit},
		{"ap-southeast-1", putEventsSizeLimit},
		{"ap-southeast-2", putEventsSizeLimit},
		{"ap-southeast-3", putEventsSizeLimit},
		{"ap-southeast-4", putEventsSizeLimit},
		{"ap-southeast-5", legacyPutEventsSizeLimit},
		{"ap-southeast-6", legacyPutEventsSizeLimit},
		{"ap-southeast-7", legacyPutEventsSizeLimit},
		{"ca-central-1", putEventsSizeLimit},
		{"ca-west-1", putEventsSizeLimit},
		{"cn-north-1", putEventsSizeLimit},
		{"cn-northwest-1", putEventsSizeLimit},
		{"eu-central-1", putEventsSizeLimit},
		{"eu-central-2", putEventsSizeLimit},
		{"eu-north-1", putEventsSizeLimit},
		{"eu-south-1", putEventsSizeLimit},
		{"eu-south-2", putEventsSizeLimit},
		{"eu-west-1", putEventsSizeLimit},
		{"eu-west-2", putEventsSizeLimit},
		{"eu-west-3", putEventsSizeLimit},
		{"eusc-de-east-1", putEventsSizeLimit},
		{"il-central-1", putEventsSizeLimit},
		{"me-central-1", putEventsSizeLimit},
		{"me-south-1", putEventsSizeLimit},
		{"mx-central-1", legacyPutEventsSizeLimit},
		{"sa-east-1", putEventsSizeLimit},
		{"us-east-1", putEventsSizeLimit},
		{"us-east-2", putEventsSizeLimit},
		{"us-gov-east-1", putEventsSizeLimit},
		{"us-gov-west-1", putEventsSizeLimit},
		{"us-iso-east-1", putEventsSizeLimit},
		{"us-iso-west-1", putEventsSizeLimit},
		{"us-isob-east-1", putEventsSizeLimit},
		{"us-isof-east-1", putEventsSizeLimit},
		{"us-isof-south-1", putEventsSizeLimit},
		{"us-west-1", putEventsSizeLimit},
		{"us-west-2", putEventsSizeLimit},
		{"", putEventsSizeLimit},
		{"unknown", putEventsSizeLimit},
		{"eu-unknown-1", putEventsSizeLimit},
		{"ap-unknown-1", putEventsSizeLimit},
	} {
		t.Run(tc.region, func(t *testing.T) {
			if got := sizeLimitFor(tc.region); got != tc.want {
				t.Fatalf("sizeLimitFor(%q) = %d, want %d", tc.region, got, tc.want)
			}
		})
	}
}
