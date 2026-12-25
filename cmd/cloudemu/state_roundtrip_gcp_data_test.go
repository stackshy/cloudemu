//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// gcpLocation is the parent of every regional resource of the GCP rows.
const gcpLocation = "projects/" + gcpProject + "/locations/" + gcpRegion

var errPartlyGone = errors.New("some of the row's resources are gone and some are not")

// gcpClient builds a REST client on inst, for example with
// alloydb.NewService. suffix is the API's path prefix.
func gcpClient[T any](ctx context.Context, inst *servetest.Instance, suffix string,
	newService func(context.Context, ...option.ClientOption) (*T, error),
) (*T, error) {
	return newService(ctx, gcpOpts(inst, suffix)...)
}

// gcpSetup makes sure the project exists and returns a client to create in it.
func gcpSetup[T any](ctx context.Context, e *servetest.Env, suffix string,
	newService func(context.Context, ...option.ClientOption) (*T, error),
) (*T, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	return gcpClient(ctx, e.Inst, suffix, newService)
}

// gcpDo runs a write whose answer the row does not need. do is the Do method
// of a google.golang.org/api call.
func gcpDo[T any](do func(...googleapi.CallOption) (*T, error)) error {
	_, err := do()

	return err
}

// gcpReads collects the reads of one row.
type gcpReads struct {
	obs         servetest.Observed
	found, gone []string
	err         error
}

func newGCPReads() *gcpReads { return &gcpReads{obs: servetest.Observed{}} }

// gcpGet reads one resource of the row and observes it under name.
func gcpGet[T any](r *gcpReads, name string, do func(...googleapi.CallOption) (*T, error)) {
	if r.err != nil {
		return
	}

	v, err := do()

	switch err = notFound(err); {
	case errors.Is(err, servetest.ErrNotFound):
		r.gone = append(r.gone, name)
	case err != nil:
		r.err = fmt.Errorf("%s: %w", name, err)
	default:
		r.found = append(r.found, name)
		r.err = observe(r.obs, name, v)
	}
}

// gcpGetSet is gcpGet for a resource that answers 200 even when nobody wrote
// it, such as a list or a policy: it is gone once written reports false.
func gcpGetSet[T any](r *gcpReads, name string, do func(...googleapi.CallOption) (*T, error), written func(*T) bool) {
	gcpGet(r, name, func(opts ...googleapi.CallOption) (*T, error) {
		v, err := do(opts...)
		if err == nil && !written(v) {
			return nil, fmt.Errorf("%w: %s holds nothing the row wrote", servetest.ErrNotFound, name)
		}

		return v, err
	})
}

// result is the row's read. The row is not found once all its resources are;
// a mix is an error of its own, so neither a reset that keeps a child nor a
// restore that loses one passes.
func (r *gcpReads) result() (servetest.Observed, error) {
	switch {
	case r.err != nil:
		return nil, r.err
	case len(r.gone) == 0:
		return r.obs, nil
	case len(r.found) == 0:
		return nil, fmt.Errorf("%w: %s", servetest.ErrNotFound, strings.Join(r.gone, ", "))
	default:
		return nil, fmt.Errorf("%w: gone: %s; found: %s", errPartlyGone, strings.Join(r.gone, ", "), strings.Join(r.found, ", "))
	}
}

// responseName is the name of the resource in a finished operation's response.
func responseName(resp googleapi.RawMessage) (string, error) {
	obs, err := flatJSON(resp)
	if err != nil {
		return "", err
	}

	var name string
	err = unquote(obs["name"], &name)

	return name, err
}
