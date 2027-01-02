// Package persist takes snapshots of provider state and restores them, so
// emulated resources survive a stop and start of the standalone server.
//
// Freeze takes the state of every service that implements
// internal/snapshot.Snapshottable (each provider's SnapshotServices) at one
// moment. A Frozen is then written as a bundle, one JSON document that is
// streamed, or kept in memory as a Capture. RestoreBundle and Apply load one
// into freshly built providers. Resource ids and references are kept as they
// are, so a round trip does not show to clients. One bundle spans AWS, Azure,
// GCP, OCI and the Kubernetes data plane.
package persist

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// Format names a snapshot document; FormatVersion is the one layout this build
// reads and writes. A file with any other version is refused, never converted:
// there is one reader, for the current layout. Change the layout and bump the
// version (TestGuardFormatBump).
const (
	Format        = "cloudemu-snapshot"
	FormatVersion = 8
)

var (
	errUnknownService = errors.New("unknown service")
	errNoTarget       = errors.New("provider is not running")
)

// Services maps a stable service name to the mock that snapshots itself. It is
// what a provider factory's SnapshotServices() returns.
type Services = map[string]snapshot.Snapshottable

// Options says what Freeze captures. Without IncludeBodies a snapshot holds no
// object bodies (e.g. S3 object bytes): its objects restore empty, with size 0.
type Options = snapshot.Options

// Meta describes a snapshot, so tools can list one without restoring it. The
// state file of serve has none.
type Meta struct {
	Name            string   `json:"name,omitempty"`
	CreatedAt       string   `json:"createdAt,omitempty"`
	CloudemuVersion string   `json:"cloudemuVersion,omitempty"`
	Providers       []string `json:"providers,omitempty"`
}

// Ensure returns the services of a provider key that has no target yet, or
// false when there is no such provider. A restore uses it to create the AWS
// region of an "aws@<region>" key.
type Ensure func(providerKey string) (Services, bool, error)

// RestoreError lists everything that failed in a restore.
type RestoreError struct{ Failures []error }

func (e *RestoreError) Error() string {
	msgs := make([]string, len(e.Failures))
	for i, f := range e.Failures {
		msgs[i] = f.Error()
	}

	return strings.Join(msgs, "; ")
}

// Unwrap returns the failures, for errors.Is and errors.As.
func (e *RestoreError) Unwrap() []error { return e.Failures }

// Failures returns the parts of a restore that failed when err holds a
// *RestoreError, else nil.
func Failures(err error) []error {
	var failed *RestoreError
	if errors.As(err, &failed) {
		return failed.Failures
	}

	return nil
}

// restoreError returns nil when nothing failed.
func restoreError(failures []error) error {
	if len(failures) == 0 {
		return nil
	}

	return &RestoreError{Failures: failures}
}

// Apply restores every provider of c into its target, which must be freshly
// built (empty). ensure, when not nil, creates a missing target. Apply goes on
// after a failure and returns all of them in one *RestoreError: a service that
// does not load, a service key the target does not have, and a provider without
// a target. The targets of a failed Apply hold a part of c and must be thrown
// away. Providers are restored in the order of their names, because GKE adds
// its nodes to the data plane once that is back.
func Apply(ctx context.Context, c *Capture, targets map[string]Services, ensure Ensure) error {
	// Move the shared id counter past every restored id before restoring any.
	idgen.AdvanceTo(c.IDCounter)

	var failures []error

	for _, name := range sortedKeys(c.Providers) {
		svcs, err := targetFor(name, targets, ensure)
		if err != nil {
			failures = append(failures, err)

			continue
		}

		for _, err := range restoreServices(ctx, svcs, c.Providers[name], c.Bodies) {
			failures = append(failures, fmt.Errorf("%s/%w", name, err))
		}
	}

	return restoreError(failures)
}

// targetFor returns the services provider name is restored into.
func targetFor(name string, targets map[string]Services, ensure Ensure) (Services, error) {
	if svcs, ok := targets[name]; ok {
		return svcs, nil
	}

	if ensure != nil {
		svcs, ok, err := ensure(name)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}

		if ok {
			return svcs, nil
		}
	}

	return nil, fmt.Errorf("%s: %w", name, errNoTarget)
}

// restoreServices restores the states of one provider into services. It returns
// one error per service that failed, in the order of their names.
func restoreServices(ctx context.Context, services Services, states Segments, bodies snapshot.BodyTable) []error {
	var failures []error

	names := sortedKeys(states)
	for _, name := range names {
		s, ok := services[name]
		if !ok || s == nil {
			failures = append(failures, fmt.Errorf("%s: %w", name, errUnknownService))

			continue
		}

		if err := s.Restore(ctx, snapshot.Segment{State: states[name], Bodies: bodies}); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", name, err))
		}
	}

	if len(failures) != 0 {
		return failures
	}

	return rebuildReferences(ctx, services, names)
}

func rebuildReferences(ctx context.Context, services Services, names []string) []error {
	var failures []error

	for _, name := range names {
		if r, ok := services[name].(snapshot.ReferenceRebuilder); ok {
			if err := r.RebuildReferences(ctx); err != nil {
				failures = append(failures, fmt.Errorf("%s: %w", name, err))
			}
		}
	}

	return failures
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
