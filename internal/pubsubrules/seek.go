package pubsubrules

import (
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// ResolveSeekTime refuses a seek that sets both members of the target union,
// even as empty strings, or none. The target is nil for a seek to a snapshot.
func (Rules) ResolveSeekTime(seek *driver.GCPSeek) (*driver.GCPSeekTarget, error) {
	if seek.Time != nil && seek.Snapshot != nil {
		return nil, cerrors.New(cerrors.InvalidArgument,
			"oneof field 'target' is already set: only one of time and snapshot may be specified")
	}

	if seek.Cursor == nil {
		return nil, cerrors.Newf(cerrors.NotFound, "subscription %s not found", seek.Subscription)
	}

	switch {
	case seek.Snapshot != nil && *seek.Snapshot != "":
		return nil, nil
	case seek.Time != nil && *seek.Time != "":
		t, err := time.Parse(time.RFC3339Nano, *seek.Time)
		if err != nil {
			return nil, cerrors.New(cerrors.InvalidArgument, "invalid time: "+err.Error())
		}

		return &driver.GCPSeekTarget{Time: t}, nil
	}

	return nil, cerrors.New(cerrors.InvalidArgument, "seek requires time or snapshot")
}
