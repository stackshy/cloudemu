// Package awsregions is the catalog of AWS Region codes the emulator accepts
// where a request names a Region (for example a Secrets Manager replica).
// Real AWS rejects a well-formed code that is not a Region, so the list is strict.
// It covers the aws, aws-cn, aws-us-gov, aws-iso, aws-iso-b, aws-iso-f and
// aws-eusc (European Sovereign Cloud) partitions.
package awsregions

import "strings"

// AsOf is the date the list below was last checked against
// https://docs.aws.amazon.com/general/latest/gr/rande.html. To update it, add
// the new Region codes in sorted order and bump AsOf; the package test pins
// both so a stale date or an unsorted list fails.
const AsOf = "2026-12-13"

//nolint:gochecknoglobals // fixed catalog of Region codes.
var regions = []string{
	"af-south-1",
	"ap-east-1", "ap-east-2",
	"ap-northeast-1", "ap-northeast-2", "ap-northeast-3",
	"ap-south-1", "ap-south-2",
	"ap-southeast-1", "ap-southeast-2", "ap-southeast-3", "ap-southeast-4", "ap-southeast-5",
	"ap-southeast-6", "ap-southeast-7",
	"ca-central-1", "ca-west-1",
	"cn-north-1", "cn-northwest-1",
	"eu-central-1", "eu-central-2",
	"eu-north-1",
	"eu-south-1", "eu-south-2",
	"eu-west-1", "eu-west-2", "eu-west-3",
	"eusc-de-east-1",
	"il-central-1",
	"me-central-1", "me-south-1",
	"mx-central-1",
	"sa-east-1",
	"us-east-1", "us-east-2",
	"us-gov-east-1", "us-gov-west-1",
	"us-iso-east-1", "us-iso-west-1", "us-isob-east-1", "us-isof-east-1", "us-isof-south-1",
	"us-west-1", "us-west-2",
}

// Known reports whether region is a real AWS Region code.
func Known(region string) bool {
	for _, r := range regions {
		if r == region {
			return true
		}
	}

	return false
}

// Commercial returns the Region codes of the standard aws partition, sorted:
// the catalog without the aws-cn, aws-us-gov, aws-iso* and aws-eusc partitions.
func Commercial() []string {
	out := make([]string, 0, len(regions))

	for _, r := range regions {
		if !strings.HasPrefix(r, "cn-") && !strings.HasPrefix(r, "us-gov-") &&
			!strings.HasPrefix(r, "us-iso") && !strings.HasPrefix(r, "eusc-") {
			out = append(out, r)
		}
	}

	return out
}

// EventBridgeLegacySizeLimit reports whether the emulator retains the 256 KiB
// PutEvents limit for region instead of the 1 MiB limit. This service-specific
// policy is independent of Known; unknown regions retain the default 1 MiB limit.
// See https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-putevents.html.
func EventBridgeLegacySizeLimit(region string) bool {
	switch region {
	case "ap-southeast-5", "ap-southeast-6", "ap-southeast-7", "ap-east-2", "mx-central-1":
		return true
	default:
		return false
	}
}
