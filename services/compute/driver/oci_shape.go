package driver

import "context"

// OCIShapes lists the shapes an image runs on, or all of them without an image.
type OCIShapes interface {
	ListShapes(ctx context.Context, imageID string) ([]OCIShape, error)
}
