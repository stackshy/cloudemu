package eventgrid

import (
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// maxBatchBytes is the largest batch Event Grid accepts, 1 MB.
const maxBatchBytes = 1 << 20

var _ driver.EventGridBatches = (*Mock)(nil)

// CheckBatchSize refuses a batch of size bytes that is over 1 MB.
//
//cloudemu:nointercept a size check that reads no state; the publish itself is wrapped
func (*Mock) CheckBatchSize(size int) error {
	if size <= maxBatchBytes {
		return nil
	}

	return cerrors.NewReason(cerrors.InvalidArgument, "RequestEntityTooLarge",
		"The maximum size ("+strconv.Itoa(maxBatchBytes)+") has been exceeded.")
}
