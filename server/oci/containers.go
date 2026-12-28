package oci

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// containerChecker refuses a call that names a compartment that does not exist
// or is being deleted, before any service looks at it.
type containerChecker struct {
	compartments scope.Containers  // nil accepts every compartment
	lookup       compartmentLookup // nil when Identity has no compartments
}

// compartmentLookup is the Identity call a create or a move makes for its
// compartment.
type compartmentLookup interface {
	GetCompartment(ctx context.Context, id string) (*iamdriver.OCICompartmentInfo, error)
}

func newContainerChecker(d *Drivers) containerChecker {
	compartments, _ := d.Identity.(scope.Containers)

	lookup, _ := d.Identity.(compartmentLookup)

	return containerChecker{compartments: compartments, lookup: lookup}
}

// Check implements server.ContainerChecker.
func (k containerChecker) Check(ctx context.Context, c *server.Call) error {
	id := c.Scope.Scope.Compartment
	if k.compartments == nil || id == "" {
		return nil
	}

	if err := k.lookUp(ctx, id); err != nil {
		return err
	}

	if st, ok := k.compartments.State(ctx, scope.Scope{Compartment: id}); ok && st == scope.StateActive {
		return nil
	}

	return cerrors.Newf(cerrors.NotFound, "%s not found", id)
}

// lookUp returns the error of an Identity call that is throttled or
// unavailable, which a create or a move answers with. State decides whether
// the compartment exists.
func (k containerChecker) lookUp(ctx context.Context, id string) error {
	if k.lookup == nil || ctx.Value(placesResourceKey{}) == nil {
		return nil
	}

	if _, err := k.lookup.GetCompartment(ctx, id); !cerrors.IsNotFound(err) {
		return err
	}

	return nil
}

// maxCompartmentBody is the longest body the compartment is read from. Bodies
// that name one are small.
const maxCompartmentBody = 4 << 20

// compartmentBody is where a create, a move or a launch names a compartment.
type compartmentBody struct {
	CompartmentID   string `json:"compartmentId"`
	ToCompartmentID string `json:"toCompartmentId"` // a NoSQL table move
	LaunchDetails   struct {
		CompartmentID string `json:"compartmentId"`
	} `json:"launchDetails"` // the launch of an instance configuration
}

// bodyCompartment returns the compartment the body of r names, or "". A body
// that is not a JSON object is left to the handler.
func bodyCompartment(r *http.Request) string {
	if (r.Method != http.MethodPost && r.Method != http.MethodPut) || carriesObject(r.URL.Path) {
		return ""
	}

	raw, err := server.PeekBody(r, maxCompartmentBody)
	if err != nil {
		return ""
	}

	var b compartmentBody
	if json.Unmarshal(raw, &b) != nil {
		return ""
	}

	for _, id := range []string{b.ToCompartmentID, b.CompartmentID, b.LaunchDetails.CompartmentID} {
		if id != "" {
			return id
		}
	}

	return ""
}

// carriesObject reports whether the body of a request to path is the content of
// an object: everything below a bucket ("/n/{namespace}/b/{bucket}/...") and a
// pre-authenticated request ("/p/{token}/...").
func carriesObject(path string) bool {
	const bucketDepth = 4 // n, {namespace}, b, {bucket}

	segs := strings.Split(strings.Trim(path, "/"), "/")

	return segs[0] == "p" || (segs[0] == "n" && len(segs) > bucketDepth)
}
