package cloudrun

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
)

const (
	maxRevisionNameLen = 63
	maxTagPlusService  = 46
	maxServiceTimeout  = time.Hour
	maxJobTimeout      = 168 * time.Hour
	defaultJobTimeout  = "600s"
	defaultMaxRetries  = 3
	maxMaxRetries      = 10
	maxPort            = 65535

	mib           = 1 << 20
	gib           = 1 << 30
	minMemory     = 128 * mib
	minMemoryGen2 = 512 * mib
	maxMemory     = 32 * gib
	mem512Mi      = 512 * mib
	mem1Gi        = gib
	mem2Gi        = 2 * gib
	mem4Gi        = 4 * gib
	mem8Gi        = 8 * gib
	mem16Gi       = 16 * gib
	mem24Gi       = 24 * gib
	halfCPUMilli  = millisPerCPU / 2
	minCPUMilli   = 80
	twoCPU        = 2
	fourCPU       = 4
	sixCPU        = 6
	eightCPU      = 8
	gen2          = "EXECUTION_ENVIRONMENT_GEN2"
)

// checkEtag enforces the optional etag precondition of an update or delete.
func checkEtag(want, have string) error {
	if want == "" || strings.Trim(want, `"`) == strings.Trim(have, `"`) {
		return nil
	}

	return fmt.Errorf("%w: %w", driver.ErrAborted, cerrors.New(cerrors.FailedPrecondition,
		"etag does not match the current resource; re-read it and retry"))
}

func notFound(kind, name string) error {
	return cerrors.Newf(cerrors.NotFound, "%s %q not found", kind, name)
}

// checkNewRevision validates an explicit template.revision name: it must be
// prefixed by the service name and not already exist.
func (m *Mock) checkNewRevision(rev *driver.Revision) error {
	if !strings.HasPrefix(rev.Name, rev.Service+"-") || len(rev.Name) > maxRevisionNameLen ||
		!resourceIDPattern.MatchString(rev.Name) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"template.revision: %q must be prefixed with the service name %q, use lowercase letters, digits "+
				"and dashes, and be at most %d characters.", rev.Name, rev.Service+"-", maxRevisionNameLen)
	}

	if m.revisions.Has(rev.Name) {
		return cerrors.Newf(cerrors.AlreadyExists,
			"Revision with different configuration already exists: %q.", rev.Name)
	}

	return nil
}

var tagPattern = regexp.MustCompile(`^[a-z]([-a-z0-9]*[a-z0-9])?$`)

// validateTraffic checks a service's requested traffic split: percentages sum
// to 100, pinned revisions exist (newRevision is the one about to be created)
// and tags are unique and well formed.
func (m *Mock) validateTraffic(svc *driver.Service, newRevision string) error {
	if len(svc.Traffic) == 0 {
		return nil
	}

	total := 0
	tags := make(map[string]bool, len(svc.Traffic))

	for i := range svc.Traffic {
		t := &svc.Traffic[i]
		if t.Percent < 0 || t.Percent > fullPercent {
			return cerrors.Newf(cerrors.InvalidArgument, "traffic[%d].percent: must be between 0 and 100.", i)
		}

		total += t.Percent

		if err := m.validateTarget(svc, t, i, newRevision); err != nil {
			return err
		}

		if err := checkTag(svc.Name, t.Tag, i, tags); err != nil {
			return err
		}
	}

	if total != fullPercent {
		return cerrors.Newf(cerrors.InvalidArgument, "traffic: percentages must add up to 100, got %d.", total)
	}

	return nil
}

func (m *Mock) validateTarget(svc *driver.Service, t *driver.TrafficTarget, i int, newRevision string) error {
	if t.Type == trafficTypeLatest {
		if t.Revision != "" {
			return cerrors.Newf(cerrors.InvalidArgument,
				"traffic[%d].revision: must be empty when the target is the latest revision.", i)
		}

		return nil
	}

	if t.Revision == "" {
		if t.Type == trafficTypeRevision {
			return cerrors.Newf(cerrors.InvalidArgument, "traffic[%d].revision: is required.", i)
		}

		return nil
	}

	if t.Revision == newRevision {
		return nil
	}

	if rev, ok := m.revisions.Get(t.Revision); ok && rev.Service == svc.Name {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"traffic[%d].revision: Revision %q does not exist on service %q.", i, t.Revision, svc.Name)
}

func checkTag(service, tag string, i int, seen map[string]bool) error {
	if tag == "" {
		return nil
	}

	if !tagPattern.MatchString(tag) || len(tag)+len(service) > maxTagPlusService {
		return cerrors.Newf(cerrors.InvalidArgument,
			"traffic[%d].tag: %q must be lowercase letters, digits and dashes, and tag plus service name "+
				"at most %d characters.", i, tag, maxTagPlusService)
	}

	if seen[tag] {
		return cerrors.Newf(cerrors.InvalidArgument, "traffic[%d].tag: duplicate tag %q.", i, tag)
	}

	seen[tag] = true

	return nil
}

func validateServiceTemplate(svc *driver.Service) error {
	if err := validateScaling(svc); err != nil {
		return err
	}

	if err := validateTimeout("template.timeout", svc.Timeout, maxServiceTimeout); err != nil {
		return err
	}

	return validateRuntime("template.containers", svc.Containers, svc.ExecutionEnvironment)
}

func validateScaling(svc *driver.Service) error {
	if svc.MinInstances < 0 {
		return cerrors.New(cerrors.InvalidArgument, "scaling.minInstanceCount: must not be negative.")
	}

	s := svc.Scaling
	if s == nil {
		return nil
	}

	if s.MinInstanceCount < 0 || s.MaxInstanceCount < 0 {
		return cerrors.New(cerrors.InvalidArgument, "template.scaling: instance counts must not be negative.")
	}

	if s.MaxInstanceCount > 0 && s.MinInstanceCount > s.MaxInstanceCount {
		return cerrors.New(cerrors.InvalidArgument,
			"template.scaling.minInstanceCount: must not be greater than maxInstanceCount.")
	}

	return nil
}

func validateTimeout(field, v string, limit time.Duration) error {
	if v == "" {
		return nil
	}

	d, err := time.ParseDuration(v)
	if err != nil || !strings.HasSuffix(v, "s") || d <= 0 || d > limit {
		return cerrors.Newf(cerrors.InvalidArgument,
			"%s: %q must be a duration in seconds greater than 0 and at most %ds.", field, v, int(limit.Seconds()))
	}

	return nil
}

func reservedEnv(name string) bool {
	return slices.Contains([]string{"PORT", "K_SERVICE", "K_REVISION", "K_CONFIGURATION"}, name)
}

// validateRuntime checks each container's env names, ports and resource limits.
func validateRuntime(path string, cs []driver.Container, execEnv string) error {
	for i := range cs {
		at := path + "[" + strconv.Itoa(i) + "]"

		if err := validateEnv(at, cs[i].Env); err != nil {
			return err
		}

		for _, p := range cs[i].Ports {
			if p.ContainerPort < 0 || p.ContainerPort > maxPort {
				return cerrors.Newf(cerrors.InvalidArgument, "%s.ports: container port must be between 1 and %d.", at, maxPort)
			}
		}

		if r := cs[i].Resources; r != nil {
			if err := validateLimits(at+".resources.limits", r.Limits, execEnv); err != nil {
				return err
			}
		}
	}

	return nil
}

func validateEnv(at string, env []driver.EnvVar) error {
	seen := make(map[string]bool, len(env))

	for _, e := range env {
		if reservedEnv(e.Name) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"%s.env: The following reserved env names were provided: %s. These values are "+
					"automatically set by the system.", at, e.Name)
		}

		if seen[e.Name] {
			return cerrors.Newf(cerrors.InvalidArgument, "%s.env: duplicate env name %q.", at, e.Name)
		}

		seen[e.Name] = true
	}

	return nil
}

// validateLimits enforces Cloud Run's CPU values and CPU/memory combinations.
// See https://cloud.google.com/run/docs/configuring/services/memory-limits.
func validateLimits(at string, limits map[string]string, execEnv string) error {
	cpu := millisPerCPU

	if v, ok := limits["cpu"]; ok {
		cpu = parseCPUMilli(v)
		whole := cpu / millisPerCPU
		fractional := cpu >= minCPUMilli && cpu < millisPerCPU
		allowed := cpu%millisPerCPU == 0 && slices.Contains([]int{1, twoCPU, fourCPU, sixCPU, eightCPU}, whole)

		if !fractional && !allowed {
			return cerrors.Newf(cerrors.InvalidArgument,
				"%s.cpu: Invalid value %q; CPU must be between 0.08 and 1, or 1, 2, 4, 6 or 8.", at, v)
		}
	}

	v, ok := limits["memory"]
	if !ok {
		return nil
	}

	return validateMemory(at, v, cpu, execEnv)
}

func validateMemory(at, v string, cpu int, execEnv string) error {
	mem, ok := parseMemory(v)

	floor := int64(minMemory)
	if execEnv == gen2 {
		floor = minMemoryGen2
	}

	if !ok || mem < floor || mem > maxMemory {
		return cerrors.Newf(cerrors.InvalidArgument,
			"%s.memory: Invalid value %q; memory must be between %dMi and 32Gi.", at, v, floor/mib)
	}

	lo, hi := memoryRange(cpu)
	if mem < lo || mem > hi {
		return cerrors.Newf(cerrors.InvalidArgument,
			"%s.memory: %q is not supported with %dm CPU; use between %dMi and %dMi.",
			at, v, cpu, max(lo, floor)/mib, hi/mib)
	}

	return nil
}

type cpuMemoryRange struct {
	belowMilli int
	lo, hi     int64
}

// memoryRange returns the memory bounds allowed for a CPU allocation.
func memoryRange(cpuMilli int) (lo, hi int64) {
	for _, r := range []cpuMemoryRange{
		{halfCPUMilli, 0, mem512Mi},
		{millisPerCPU, 0, mem1Gi},
		{twoCPU * millisPerCPU, 0, mem4Gi},
		{fourCPU * millisPerCPU, 0, mem8Gi},
		{sixCPU * millisPerCPU, mem2Gi, mem16Gi},
		{eightCPU * millisPerCPU, mem4Gi, mem24Gi},
	} {
		if cpuMilli < r.belowMilli {
			return r.lo, r.hi
		}
	}

	return mem4Gi, maxMemory
}

func memoryUnits() map[string]int64 {
	return map[string]int64{
		"Ki": 1 << 10, "Mi": mib, "Gi": gib, "Ti": 1 << 40,
		"k": 1e3, "M": 1e6, "G": 1e9, "T": 1e12, "": 1,
	}
}

// parseMemory parses a Kubernetes memory quantity into bytes.
func parseMemory(v string) (int64, bool) {
	cut := strings.IndexFunc(v, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	if cut < 0 {
		cut = len(v)
	}

	unit, ok := memoryUnits()[v[cut:]]
	n, err := strconv.ParseFloat(v[:cut], 64)

	if !ok || err != nil {
		return 0, false
	}

	return int64(n * float64(unit)), true
}

// validateFractionalCPU rejects less than 1 vCPU with concurrency above 1.
func validateFractionalCPU(svc *driver.Service) error {
	for i := range svc.Containers {
		r := svc.Containers[i].Resources
		if r == nil || r.Limits["cpu"] == "" {
			continue
		}

		if parseCPUMilli(r.Limits["cpu"]) < millisPerCPU && svc.MaxInstanceRequestConcurrency > 1 {
			return cerrors.New(cerrors.InvalidArgument,
				"template.containers.resources.limits.cpu: Total cpu < 1 is not supported with concurrency > 1.")
		}
	}

	return nil
}

// applyJobDefaults fills the task defaults Cloud Run reports on read: 3
// retries and a 600s task timeout.
func applyJobDefaults(cfg *driver.JobConfig) {
	if !cfg.MaxRetriesSet && cfg.MaxRetries == 0 {
		cfg.MaxRetries = defaultMaxRetries
	}

	if cfg.Timeout == "" {
		cfg.Timeout = defaultJobTimeout
	}
}
