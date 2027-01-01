package bedrock

import (
	"reflect"
	"testing"
)

func TestRegionRoutingPreserved(t *testing.T) {
	for _, tc := range []struct {
		region, prefix, label string
		destinations          []string
	}{
		{"af-south-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"ap-east-1", "apac", "APAC", []string{"ap-northeast-1", "ap-southeast-1", "ap-southeast-2"}},
		{"ap-east-2", "apac", "APAC", []string{"ap-northeast-1", "ap-southeast-1", "ap-southeast-2"}},
		{"ap-northeast-1", "apac", "APAC", []string{"ap-northeast-1", "ap-southeast-1", "ap-southeast-2"}},
		{"ap-northeast-2", "apac", "APAC", []string{"ap-northeast-1", "ap-southeast-1", "ap-southeast-2"}},
		{"ap-northeast-3", "apac", "APAC", []string{"ap-northeast-1", "ap-southeast-1", "ap-southeast-2"}},
		{"ap-south-1", "apac", "APAC", []string{"ap-northeast-1", "ap-southeast-1", "ap-southeast-2"}},
		{"ap-south-2", "apac", "APAC", []string{"ap-northeast-1", "ap-southeast-1", "ap-southeast-2"}},
		{"ap-southeast-1", "apac", "APAC", []string{"ap-northeast-1", "ap-southeast-1", "ap-southeast-2"}},
		{"ap-southeast-2", "apac", "APAC", []string{"ap-northeast-1", "ap-southeast-1", "ap-southeast-2"}},
		{"ap-southeast-3", "apac", "APAC", []string{"ap-northeast-1", "ap-southeast-1", "ap-southeast-2"}},
		{"ap-southeast-4", "apac", "APAC", []string{"ap-northeast-1", "ap-southeast-1", "ap-southeast-2"}},
		{"ap-southeast-5", "apac", "APAC", []string{"ap-northeast-1", "ap-southeast-1", "ap-southeast-2"}},
		{"ap-southeast-6", "apac", "APAC", []string{"ap-northeast-1", "ap-southeast-1", "ap-southeast-2"}},
		{"ap-southeast-7", "apac", "APAC", []string{"ap-northeast-1", "ap-southeast-1", "ap-southeast-2"}},
		{"ca-central-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"ca-west-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"cn-north-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"cn-northwest-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"eu-central-1", "eu", "EU", []string{"eu-central-1", "eu-west-1", "eu-west-3"}},
		{"eu-central-2", "eu", "EU", []string{"eu-central-1", "eu-west-1", "eu-west-3"}},
		{"eu-north-1", "eu", "EU", []string{"eu-central-1", "eu-west-1", "eu-west-3"}},
		{"eu-south-1", "eu", "EU", []string{"eu-central-1", "eu-west-1", "eu-west-3"}},
		{"eu-south-2", "eu", "EU", []string{"eu-central-1", "eu-west-1", "eu-west-3"}},
		{"eu-west-1", "eu", "EU", []string{"eu-central-1", "eu-west-1", "eu-west-3"}},
		{"eu-west-2", "eu", "EU", []string{"eu-central-1", "eu-west-1", "eu-west-3"}},
		{"eu-west-3", "eu", "EU", []string{"eu-central-1", "eu-west-1", "eu-west-3"}},
		{"eusc-de-east-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"il-central-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"me-central-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"me-south-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"mx-central-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"sa-east-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"us-east-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"us-east-2", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"us-gov-east-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"us-gov-west-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"us-iso-east-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"us-iso-west-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"us-isob-east-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"us-isof-east-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"us-isof-south-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"us-west-1", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"us-west-2", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"unknown", "us", "US", []string{"us-east-1", "us-east-2", "us-west-2"}},
		{"eu-unknown-1", "eu", "EU", []string{"eu-central-1", "eu-west-1", "eu-west-3"}},
		{"ap-unknown-1", "apac", "APAC", []string{"ap-northeast-1", "ap-southeast-1", "ap-southeast-2"}},
	} {
		t.Run(tc.region, func(t *testing.T) {
			got := geoFor(tc.region)
			if got.prefix != tc.prefix || got.label != tc.label || !reflect.DeepEqual(got.regions, tc.destinations) {
				t.Fatalf("geoFor(%q) = %#v", tc.region, got)
			}
		})
	}
	if got := globalGroup(); !reflect.DeepEqual(got, geoGroup{"global", "Global", []string{"us-east-1", "us-east-2", "us-west-2", "eu-west-1", "ap-northeast-1"}}) {
		t.Fatalf("globalGroup = %#v", got)
	}
}
