package driver

import (
	"context"
	"time"
)

// Reasons OpenLayerLocation refuses a link for.
const (
	// ReasonLocationSignature: the link was altered, or this provider did not
	// sign it.
	ReasonLocationSignature = "LayerLocationSignature"
	// ReasonLocationExpired: the link is older than its Expires.
	ReasonLocationExpired = "LayerLocationExpired"
)

// LayerLocation is a signed link to the zip of one layer version. The provider
// signs it and checks it; a handler only writes it as a URL and reads it back.
type LayerLocation struct {
	AccountID string
	Region    string
	Name      string
	Version   int
	SignedAt  time.Time
	Expires   time.Duration
	Signature string
}

// LayerLocations opens the links in LayerVersion.Location. It is an optional
// capability that only AWS Lambda has.
type LayerLocations interface {
	// OpenLayerLocation returns a copy of the zip loc links to. An altered or
	// expired link is a PermissionDenied error with one of the reasons above; a
	// version that is gone, or whose zip was not in the restored snapshot, is a
	// NotFound error.
	OpenLayerLocation(ctx context.Context, loc LayerLocation) ([]byte, error)
}
