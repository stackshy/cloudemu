package cloudrun

import (
	"fmt"
	"maps"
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
	minPort            = 1
	maxPort            = 65535
	defaultPort        = 8080 // where Cloud Run sends requests when a port names only its protocol
	defaultPageSize    = 100
	portNameHTTP1      = "http1"
	portNameH2C        = "h2c"
	limitCPU           = "cpu"
	limitMemory        = "memory"
	limitGPU           = "nvidia.com/gpu"
	defaultMemory      = "512Mi"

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
	maxCPU        = eightCPU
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
func (m *Mock) checkNewRevision(svc *driver.Service, rev *driver.Revision) error {
	// A name generated for the long service of a function may pass the limit.
	if svc.Revision != "" && (!strings.HasPrefix(rev.Name, rev.Service+"-") || len(rev.Name) > maxRevisionNameLen ||
		!resourceIDPattern.MatchString(rev.Name)) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"template.revision: %q must be prefixed with the service name %q, use lowercase letters, digits "+
				"and dashes, and be at most %d characters.", rev.Name, rev.Service+"-", maxRevisionNameLen)
	}

	if m.revisions.Has(revisionKey(rev)) {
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

	key := resourceRef{svc.Project, svc.Location, t.Revision}.key()
	if rev, ok := m.revisions.Get(key); ok && rev.Service == svc.Name {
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

	if err := validateServiceSettings(svc); err != nil {
		return err
	}

	return validateRuntime("template.containers", svc.Containers, svc.ExecutionEnvironment, serviceReservedEnv())
}

func validateServiceSettings(svc *driver.Service) error {
	if err := validateBinaryAuthorization(svc.Settings.BinaryAuthorization); err != nil {
		return err
	}

	if err := validateShutdownDuration(svc.Template.EncryptionKeyShutdownDuration); err != nil {
		return err
	}

	return validateTaskSettings("template", &svc.Template.TaskSettings, svc.Containers)
}

func validateScaling(svc *driver.Service) error {
	if svc.MinInstances < 0 {
		return cerrors.New(cerrors.InvalidArgument, "scaling.minInstanceCount: must not be negative.")
	}

	if svc.MaxInstances < 0 {
		return cerrors.New(cerrors.InvalidArgument, "scaling.maxInstanceCount: must not be negative.")
	}

	if n := svc.ManualInstances; n != nil && *n < 0 {
		return cerrors.New(cerrors.InvalidArgument, "scaling.manualInstanceCount: must not be negative.")
	}

	s := svc.Scaling
	if s == nil {
		return nil
	}

	if s.MinInstanceCount < 0 || s.MaxInstanceCount < 0 {
		return cerrors.New(cerrors.InvalidArgument, "template.scaling: instance counts must not be negative.")
	}

	maxCount := s.MaxInstanceCount
	if maxCount == 0 {
		maxCount = defaultMaxInstanceCount
	}

	if s.MinInstanceCount > maxCount {
		return cerrors.New(cerrors.InvalidArgument,
			"template.scaling.minInstanceCount: must not be greater than maxInstanceCount.")
	}

	return validateUtilization(s)
}

// durationPattern is the JSON form of a google.protobuf.Duration: seconds with
// up to nine fractional digits, ending with "s".
var durationPattern = regexp.MustCompile(`^\d+(\.\d{1,9})?s$`)

func validateTimeout(field, v string, limit time.Duration) error {
	if v == "" {
		return nil
	}

	d, err := time.ParseDuration(v)
	if err != nil || !durationPattern.MatchString(v) || d <= 0 || d > limit {
		return cerrors.Newf(cerrors.InvalidArgument,
			"%s: %q must be a duration in seconds ending with 's', greater than 0 and at most %ds.", field, v, int(limit.Seconds()))
	}

	return nil
}

// serviceReservedEnv and jobReservedEnv are the variables the container
// contract sets itself. See https://cloud.google.com/run/docs/container-contract.
func serviceReservedEnv() []string {
	return []string{"PORT", "K_SERVICE", "K_REVISION", "K_CONFIGURATION"}
}

func jobReservedEnv() []string {
	return []string{envJob, envExecution, envTaskIndex, envTaskAttempt, envTaskCount}
}

// validateRuntime checks each container's env names, ports and resource limits.
func validateRuntime(path string, cs []driver.Container, execEnv string, reserved []string) error {
	for i := range cs {
		at := path + "[" + strconv.Itoa(i) + "]"

		if err := validateEnv(at, cs[i].Env, reserved); err != nil {
			return err
		}

		if err := validatePorts(at+".ports", cs[i].Ports); err != nil {
			return err
		}

		if r := cs[i].Resources; r != nil {
			if err := validateLimits(at+".resources.limits", r.Limits, execEnv); err != nil {
				return err
			}
		}
	}

	return nil
}

// validatePorts allows a container one port, named for the protocol it speaks.
func validatePorts(at string, ports []driver.ContainerPort) error {
	if len(ports) == 0 {
		return nil
	}

	if len(ports) > 1 {
		return cerrors.Newf(cerrors.InvalidArgument, "%s: only a single port can be specified, got %d.", at, len(ports))
	}

	p := ports[0]
	if p.ContainerPort < minPort || p.ContainerPort > maxPort {
		return cerrors.Newf(cerrors.InvalidArgument,
			"%s[0].containerPort: %d is not a valid port number; it must be between %d and %d.",
			at, p.ContainerPort, minPort, maxPort)
	}

	if p.Name != "" && p.Name != portNameHTTP1 && p.Name != portNameH2C {
		return cerrors.Newf(cerrors.InvalidArgument,
			"%s[0].name: %q is not supported; allowed values are %q and %q.", at, p.Name, portNameHTTP1, portNameH2C)
	}

	return nil
}

func validateEnv(at string, env []driver.EnvVar, reserved []string) error {
	seen := make(map[string]bool, len(env))

	for i, e := range env {
		if e.Name == "" {
			return cerrors.Newf(cerrors.InvalidArgument, "%s.env[%d].name: is required.", at, i)
		}

		if e.Value != "" && e.Secret != "" {
			return cerrors.Newf(cerrors.InvalidArgument,
				"%s.env[%d]: %q must set only one of value and valueSource.", at, i, e.Name)
		}

		if slices.Contains(reserved, e.Name) {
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

// validateLimits enforces the supported limit keys, Cloud Run's CPU values and
// the CPU/memory combinations.
// See https://cloud.google.com/run/docs/configuring/services/memory-limits.
func validateLimits(at string, limits map[string]string, execEnv string) error {
	for _, key := range slices.Sorted(maps.Keys(limits)) {
		if key != limitCPU && key != limitMemory && key != limitGPU {
			return cerrors.Newf(cerrors.InvalidArgument,
				"%s: %q is not supported; only %q, %q and %q are.", at, key, limitCPU, limitMemory, limitGPU)
		}
	}

	cpu := millisPerCPU

	if v, ok := limits[limitCPU]; ok {
		if cpu, ok = parseCPUMilli(v); !ok || !supportedCPU(cpu) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"%s.cpu: Invalid value %q; CPU must be between 0.08 and 1, or 1, 2, 4, 6 or 8.", at, v)
		}
	}

	v, ok := limits[limitMemory]
	if !ok {
		return validateDefaultMemory(at, cpu)
	}

	return validateMemory(at, v, cpu, execEnv)
}

func supportedCPU(milli int) bool {
	if milli >= minCPUMilli && milli < millisPerCPU {
		return true
	}

	return milli%millisPerCPU == 0 && slices.Contains([]int{1, twoCPU, fourCPU, sixCPU, eightCPU}, milli/millisPerCPU)
}

// validateDefaultMemory rejects a CPU limit that needs more memory than a
// container without a memory limit gets.
func validateDefaultMemory(at string, cpu int) error {
	if lo, _ := memoryRange(cpu); lo > mem512Mi {
		return cerrors.Newf(cerrors.InvalidArgument,
			"%s.memory: the default of %s is not supported with %dm CPU; set at least %dMi.", at, defaultMemory, cpu, lo/mib)
	}

	return nil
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

// totalCPUMilli sums the CPU of every container; one without a valid limit
// counts as the 1 vCPU default (validateLimits rejects the invalid ones).
func totalCPUMilli(cs []driver.Container) int {
	total := 0

	for i := range cs {
		cpu := defaultContainerCPUMilli

		if r := cs[i].Resources; r != nil {
			if n, ok := parseCPUMilli(r.Limits[limitCPU]); ok {
				cpu = n
			}
		}

		total += cpu
	}

	return total
}

// validateFractionalCPU enforces what a service with less than 1 vCPU in total
// requires: concurrency 1 and request-based billing (cpuIdle).
// See https://cloud.google.com/run/docs/configuring/services/cpu.
func validateFractionalCPU(svc *driver.Service) error {
	if len(svc.Containers) == 0 || totalCPUMilli(svc.Containers) >= millisPerCPU {
		return nil
	}

	if svc.MaxInstanceRequestConcurrency > 1 {
		return cerrors.New(cerrors.InvalidArgument,
			"template.containers.resources.limits.cpu: Total cpu < 1 is not supported with concurrency > 1.")
	}

	for i := range svc.Containers {
		if r := svc.Containers[i].Resources; r != nil && r.CPUIdle != nil && !*r.CPUIdle {
			return cerrors.New(cerrors.InvalidArgument,
				"template.containers.resources.cpuIdle: Total cpu < 1 requires request-based billing (cpuIdle true).")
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
