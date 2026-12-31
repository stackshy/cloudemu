package driver

import "context"

// OCIImages are images as OCI has them: in a compartment, and named by their
// operating system.
type OCIImages interface {
	GetImage(ctx context.Context, id string) (*OCIImage, error)
	ListImages(ctx context.Context, compartmentID, operatingSystem, osVersion string) ([]OCIImage, error)
	UpdateImage(ctx context.Context, id string, upd OCIUpdate) (*OCIImage, error)
}
