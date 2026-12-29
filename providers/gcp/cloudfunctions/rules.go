package cloudfunctions

import (
	"context"
	"regexp"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// functionNamePattern is the name rule gcloud enforces: 1 to 63 characters,
// starting with a letter and not ending with a hyphen or underscore.
var functionNamePattern = regexp.MustCompile(`^[A-Za-z]([-_A-Za-z0-9]{0,61}[A-Za-z0-9])?$`)

var gcpRegionPattern = regexp.MustCompile(`^[a-z]+-[a-z]+\d$`)

// ValidateFunctionName rejects a function id outside the naming rule.
func ValidateFunctionName(name string) error {
	if !functionNamePattern.MatchString(name) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"function.name: %q must contain only letters, digits, underscores and hyphens, start with a letter, "+
				"not end with a hyphen or underscore, and be at most 63 characters long.", name)
	}

	return nil
}

const defaultRegion = "us-central1"

// Locations are the regions Cloud Functions is offered in that the emulator
// lists, always including the mock's own.
func (m *Mock) Locations() []string {
	regions := []string{
		"asia-east1", "asia-northeast1", "asia-south1", "asia-southeast1", "australia-southeast1",
		"europe-north1", "europe-west1", "europe-west2", "europe-west3", "northamerica-northeast1",
		"southamerica-east1", defaultRegion, "us-east1", "us-east4", "us-west1",
	}

	if own := m.DefaultLocation(); !slices.Contains(regions, own) {
		regions = append(regions, own)
	}

	return regions
}

// DefaultLocation is the region of a function created without one, such as
// through the Go library.
func (m *Mock) DefaultLocation() string {
	if m.opts.Region == "" || !gcpRegionPattern.MatchString(m.opts.Region) {
		return defaultRegion
	}

	return m.opts.Region
}

// ValidateRuntime rejects a deploy that names no runtime. Real Cloud Functions
// requires one when a function is first deployed (BuildConfig.runtime in v2,
// runtime in v1).
func ValidateRuntime(field, runtime string) error {
	if runtime == "" {
		return cerrors.Newf(cerrors.InvalidArgument, "%s: a runtime is required to deploy a function.", field)
	}

	return nil
}

// ValidateGen1Function implements driver.GCPFunctions.
//
//cloudemu:nointercept a check before the intercepted create; no Cloud Functions operation
func (*Mock) ValidateGen1Function(runtime string, trigger driver.Gen1Trigger) error {
	if err := ValidateRuntime("function.runtime", runtime); err != nil {
		return err
	}

	return ValidateGen1Trigger(trigger)
}

// ValidateGen1Trigger applies the v1 trigger oneof: a function has exactly one
// of httpsTrigger and eventTrigger, and an eventTrigger names its eventType and
// resource.
func ValidateGen1Trigger(t driver.Gen1Trigger) error {
	switch {
	case !t.HTTPS && t.Event == nil:
		return cerrors.New(cerrors.InvalidArgument,
			"function.trigger: one of httpsTrigger or eventTrigger is required.")
	case t.HTTPS && t.Event != nil:
		return cerrors.New(cerrors.InvalidArgument,
			"function.trigger: only one of httpsTrigger or eventTrigger may be set.")
	case t.Event == nil:
		return nil
	case t.Event.EventType == "":
		return cerrors.New(cerrors.InvalidArgument, "function.event_trigger.event_type: field is required.")
	case t.Event.Resource == "":
		return cerrors.New(cerrors.InvalidArgument, "function.event_trigger.resource: field is required.")
	}

	return nil
}

// ValidateGen2EventTrigger requires the eventType of a 2nd gen eventTrigger.
func ValidateGen2EventTrigger(eventType string) error {
	if eventType == "" {
		return cerrors.New(cerrors.InvalidArgument, "function.event_trigger.event_type: field is required.")
	}

	return nil
}

// The memory in MB and the timeout in seconds of a 1st gen function that is
// created without them.
const (
	gen1DefaultMemory  = 256
	gen1DefaultTimeout = 60
)

// NewGen1Function implements driver.GCPFunctions.
func (*Mock) NewGen1Function(_ context.Context, cfg *driver.FunctionConfig, fromSource bool) error {
	if fromSource && cfg.Handler == "" {
		return cerrors.New(cerrors.InvalidArgument, "entryPoint is required")
	}

	if cfg.Memory == 0 {
		cfg.Memory = gen1DefaultMemory
	}

	if cfg.Timeout == 0 {
		cfg.Timeout = gen1DefaultTimeout
	}

	return nil
}

// CheckGen1Name implements driver.GCPFunctions.
func (m *Mock) CheckGen1Name(ctx context.Context, name string) error {
	_, err := m.GetGen2Function(ctx, name)

	switch {
	case cerrors.IsNotFound(err):
		return nil
	case err != nil:
		return err
	}

	return cerrors.Newf(cerrors.NotFound, "function %s not found", name[strings.LastIndex(name, "/")+1:])
}
