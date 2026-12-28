package vpc

import (
	"context"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// Compile-time check that Mock patches GCP subnetworks.
var _ driver.GCPSubnetPatcher = (*Mock)(nil)

// PatchGCPSubnet applies a change to a subnetwork and moves its generation up
// by one, all under the store lock, so a change checked against one
// generation can never land on another.
//
//cloudemu:operation compute
func (m *Mock) PatchGCPSubnet(_ context.Context, id string, p driver.GCPSubnetPatch) error {
	stale := false

	if !m.subnets.Update(id, func(s *subnetData) *subnetData {
		gen, _ := strconv.Atoi(s.Tags[driver.GCPSubnetGenerationTag])
		if p.IfGeneration != nil && *p.IfGeneration != gen {
			stale = true
			return s
		}

		tags := removeTagMapKeys(mergeTagMap(s.Tags, p.SetTags), p.RemoveTags)
		tags[driver.GCPSubnetGenerationTag] = strconv.Itoa(gen + 1)

		next := *s
		next.Tags = tags

		if p.CIDRBlock != "" {
			next.CIDRBlock = p.CIDRBlock
		}

		return &next
	}) {
		return cerrors.Newf(cerrors.NotFound, "subnetwork %q not found", id)
	}

	if stale {
		return cerrors.NewReason(cerrors.FailedPrecondition, driver.GCPReasonConditionNotMet, "Precondition Failed")
	}

	return nil
}
