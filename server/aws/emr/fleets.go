package emr

import (
	"context"
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

type addInstanceFleetInput struct {
	ClusterID     *string                     `json:"ClusterId"`
	InstanceFleet *driver.InstanceFleetConfig `json:"InstanceFleet"`
}

type addInstanceFleetOutput struct {
	ClusterArn      string `json:"ClusterArn"`
	ClusterID       string `json:"ClusterId"`
	InstanceFleetID string `json:"InstanceFleetId"`
}

type modifyInstanceFleetInput struct {
	ClusterID     *string                           `json:"ClusterId"`
	InstanceFleet *driver.InstanceFleetModifyConfig `json:"InstanceFleet"`
}

type listInstanceFleetsInput struct {
	ClusterID *string `json:"ClusterId"`
	Marker    *string `json:"Marker"`
}

type listInstanceFleetsOutput struct {
	InstanceFleets []instanceFleetWire `json:"InstanceFleets"`
	Marker         string              `json:"Marker,omitempty"`
}

// instanceFleetWire mirrors the SDK InstanceFleet.
type instanceFleetWire struct {
	ID                          string                                          `json:"Id"`
	Name                        string                                          `json:"Name,omitempty"`
	InstanceFleetType           string                                          `json:"InstanceFleetType"`
	Context                     string                                          `json:"Context,omitempty"`
	TargetOnDemandCapacity      int32                                           `json:"TargetOnDemandCapacity"`
	TargetSpotCapacity          int32                                           `json:"TargetSpotCapacity"`
	ProvisionedOnDemandCapacity int32                                           `json:"ProvisionedOnDemandCapacity"`
	ProvisionedSpotCapacity     int32                                           `json:"ProvisionedSpotCapacity"`
	InstanceTypeSpecifications  []instanceTypeSpecificationWire                 `json:"InstanceTypeSpecifications"`
	LaunchSpecifications        *driver.InstanceFleetProvisioningSpecifications `json:"LaunchSpecifications,omitempty"`
	ResizeSpecifications        *driver.InstanceFleetResizingSpecifications     `json:"ResizeSpecifications,omitempty"`
	Status                      statusWire                                      `json:"Status"`
}

// instanceTypeSpecificationWire mirrors the SDK InstanceTypeSpecification.
type instanceTypeSpecificationWire struct {
	InstanceType                        *string         `json:"InstanceType"`
	WeightedCapacity                    *int32          `json:"WeightedCapacity,omitempty"`
	BidPrice                            *string         `json:"BidPrice,omitempty"`
	BidPriceAsPercentageOfOnDemandPrice *float64        `json:"BidPriceAsPercentageOfOnDemandPrice,omitempty"`
	Priority                            *float64        `json:"Priority,omitempty"`
	CustomAmiID                         *string         `json:"CustomAmiId,omitempty"`
	Configurations                      []configuration `json:"Configurations,omitempty"`
	ebsWire
}

// ebsWire is the response form of an EbsConfiguration.
type ebsWire struct {
	EbsOptimized    *bool                `json:"EbsOptimized,omitempty"`
	EbsBlockDevices []ebsBlockDeviceWire `json:"EbsBlockDevices,omitempty"`
}

// ebsBlockDeviceWire mirrors the SDK EbsBlockDevice.
type ebsBlockDeviceWire struct {
	Device              string                      `json:"Device"`
	VolumeSpecification *driver.VolumeSpecification `json:"VolumeSpecification"`
}

// ebsDeviceLetters names the devices of an instance's volumes, /dev/sdb to
// /dev/sdz. Further volumes are not listed.
const ebsDeviceLetters = "bcdefghijklmnopqrstuvwxyz"

// toEbsWire expands an EbsConfiguration into one device per volume.
func toEbsWire(in *driver.EbsConfiguration) ebsWire {
	if in == nil {
		return ebsWire{}
	}

	out := ebsWire{EbsOptimized: in.EbsOptimized}

	for i := range in.EbsBlockDeviceConfigs {
		cfg := &in.EbsBlockDeviceConfigs[i]

		count := 1
		if cfg.VolumesPerInstance != nil {
			count = int(*cfg.VolumesPerInstance)
		}

		for ; count > 0 && len(out.EbsBlockDevices) < len(ebsDeviceLetters); count-- {
			letter := ebsDeviceLetters[len(out.EbsBlockDevices)]
			out.EbsBlockDevices = append(out.EbsBlockDevices, ebsBlockDeviceWire{
				Device:              "/dev/sd" + string(letter),
				VolumeSpecification: cfg.VolumeSpecification,
			})
		}
	}

	return out
}

func toInstanceFleetWire(f *instanceFleet) instanceFleetWire {
	out := instanceFleetWire{
		ID:                          f.ID,
		Name:                        f.Name,
		InstanceFleetType:           f.FleetType,
		Context:                     f.Context,
		TargetOnDemandCapacity:      f.TargetOnDemandCapacity,
		TargetSpotCapacity:          f.TargetSpotCapacity,
		ProvisionedOnDemandCapacity: f.ProvisionedOnDemandCapacity,
		ProvisionedSpotCapacity:     f.ProvisionedSpotCapacity,
		LaunchSpecifications:        f.LaunchSpecifications,
		ResizeSpecifications:        f.ResizeSpecifications,
		Status:                      nodeStatus(f.State, f.Created, f.Ready, f.End),
	}

	for i := range f.InstanceTypeConfigs {
		t := &f.InstanceTypeConfigs[i]
		out.InstanceTypeSpecifications = append(out.InstanceTypeSpecifications, instanceTypeSpecificationWire{
			InstanceType:                        t.InstanceType,
			WeightedCapacity:                    t.WeightedCapacity,
			BidPrice:                            t.BidPrice,
			BidPriceAsPercentageOfOnDemandPrice: t.BidPriceAsPercentageOfOnDemandPrice,
			Priority:                            t.Priority,
			CustomAmiID:                         t.CustomAmiID,
			Configurations:                      t.Configurations,
			ebsWire:                             toEbsWire(t.EbsConfiguration),
		})
	}

	return out
}

// addInstanceFleet handles AddInstanceFleet.
func (h *Handler) addInstanceFleet(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *addInstanceFleetInput) (any, error) {
		c, id, err := h.store.AddInstanceFleet(ctx, deref(in.ClusterID), in.InstanceFleet)
		if err != nil {
			return nil, err
		}

		return addInstanceFleetOutput{ClusterArn: c.ARN, ClusterID: c.ID, InstanceFleetID: id}, nil
	})
}

// modifyInstanceFleet handles ModifyInstanceFleet.
func (h *Handler) modifyInstanceFleet(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *modifyInstanceFleetInput) (any, error) {
		return struct{}{}, h.store.ModifyInstanceFleet(ctx, deref(in.ClusterID), in.InstanceFleet)
	})
}

// listInstanceFleets handles ListInstanceFleets.
func (h *Handler) listInstanceFleets(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *listInstanceFleetsInput) (any, error) {
		fleets, err := h.store.ListInstanceFleets(ctx, deref(in.ClusterID))
		if err != nil {
			return nil, err
		}

		items, marker, err := page(fleets, in.Marker, listOrder, func(f *instanceFleet) string { return f.ID })
		if err != nil {
			return nil, err
		}

		return listInstanceFleetsOutput{InstanceFleets: views(items, toInstanceFleetWire), Marker: marker}, nil
	})
}

// views renders a list with toWire. The result is never nil, so an empty list
// is [] on the wire.
func views[T, W any](in []T, toWire func(T) W) []W {
	out := make([]W, 0, len(in))
	for _, x := range in {
		out = append(out, toWire(x))
	}

	return out
}
