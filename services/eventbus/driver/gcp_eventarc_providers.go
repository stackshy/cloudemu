package driver

import (
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// FindEventarcProvider returns the provider with the id, or NotFound for name,
// its full resource name.
func FindEventarcProvider(all []EventarcProvider, id, name string) (*EventarcProvider, error) {
	i := slices.IndexFunc(all, func(p EventarcProvider) bool { return p.ID == id })
	if i < 0 {
		return nil, cerrors.New(cerrors.NotFound, "Resource '"+name+"' was not found")
	}

	return &all[i], nil
}
