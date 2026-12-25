package vpc

import (
	"context"
	"sort"

	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// autoModeRanges is GCP's published auto mode IPv4 plan: one /20 per region
// carved from 10.128.0.0/9 (cloud.google.com/vpc/docs/subnets#ip-ranges).
var autoModeRanges = map[string]string{ //nolint:gochecknoglobals // static lookup table
	"us-central1":             "10.128.0.0/20",
	"europe-west1":            "10.132.0.0/20",
	"us-west1":                "10.138.0.0/20",
	"asia-east1":              "10.140.0.0/20",
	"us-east1":                "10.142.0.0/20",
	"asia-northeast1":         "10.146.0.0/20",
	"asia-southeast1":         "10.148.0.0/20",
	"us-east4":                "10.150.0.0/20",
	"australia-southeast1":    "10.152.0.0/20",
	"europe-west2":            "10.154.0.0/20",
	"europe-west3":            "10.156.0.0/20",
	"southamerica-east1":      "10.158.0.0/20",
	"asia-south1":             "10.160.0.0/20",
	"northamerica-northeast1": "10.162.0.0/20",
	"europe-west4":            "10.164.0.0/20",
	"europe-north1":           "10.166.0.0/20",
	"us-west2":                "10.168.0.0/20",
	"asia-east2":              "10.170.0.0/20",
	"europe-west6":            "10.172.0.0/20",
	"asia-northeast2":         "10.174.0.0/20",
	"asia-northeast3":         "10.178.0.0/20",
	"us-west3":                "10.180.0.0/20",
	"us-west4":                "10.182.0.0/20",
	"asia-southeast2":         "10.184.0.0/20",
	"europe-central2":         "10.186.0.0/20",
	"northamerica-northeast2": "10.188.0.0/20",
	"asia-south2":             "10.190.0.0/20",
	"australia-southeast2":    "10.192.0.0/20",
	"southamerica-west1":      "10.194.0.0/20",
	"europe-west8":            "10.198.0.0/20",
	"europe-west9":            "10.200.0.0/20",
	"us-east5":                "10.202.0.0/20",
	"europe-southwest1":       "10.204.0.0/20",
	"us-south1":               "10.206.0.0/20",
	"me-west1":                "10.208.0.0/20",
	"europe-west12":           "10.210.0.0/20",
	"me-central1":             "10.212.0.0/20",
	"europe-west10":           "10.214.0.0/20",
	"me-central2":             "10.216.0.0/20",
	"africa-south1":           "10.218.0.0/20",
	"northamerica-south1":     "10.224.0.0/20",
	"europe-north2":           "10.226.0.0/20",
	"asia-southeast3":         "10.232.0.0/20",
}

// createAutoSubnets creates the per-region subnetworks of an auto mode network,
// each named after the network, as real GCP does when autoCreateSubnetworks is
// true.
func (h *Handler) createAutoSubnets(ctx context.Context, vpcID, netName string) error {
	regions := make([]string, 0, len(autoModeRanges))
	for region := range autoModeRanges {
		regions = append(regions, region)
	}

	sort.Strings(regions)

	for _, region := range regions {
		cfg := netdriver.SubnetConfig{
			VPCID:            vpcID,
			CIDRBlock:        autoModeRanges[region],
			AvailabilityZone: region,
			Tags: map[string]string{
				subnetNameTag:              netName,
				subnetNetworkTag:           netName,
				netdriver.GCPAutoSubnetTag: trueValue,
			},
		}

		if _, err := h.net.CreateSubnet(ctx, cfg); err != nil {
			// The delete takes the subnetworks created so far with it, so a
			// failed insert leaves nothing behind.
			_ = h.net.DeleteVPC(ctx, vpcID)

			return err
		}
	}

	return nil
}
