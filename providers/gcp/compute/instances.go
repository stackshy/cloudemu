package compute

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"hash/fnv"
	"net"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// tagTrue is a set flag in the tags of an instance.
const tagTrue = "true"

// Defaults of an access config.
const (
	defaultAccessConfigType = "ONE_TO_ONE_NAT"
	defaultAccessConfigName = "External NAT"
)

// ephemeralIPPrefix is the first octet of 34.0.0.0/8, a public range of Google
// Cloud that made-up external IPs come from.
const ephemeralIPPrefix = 34

func encodeTag(v any) string {
	raw, _ := json.Marshal(v) //nolint:errchkjson // these structs always marshal: their raw JSON comes from a decoder
	return string(raw)
}

// NewInstanceGCP checks a new instance and returns what RunInstances takes: the
// tags hold its name, zone, disks and settings with their defaults.
func (m *Mock) NewInstanceGCP(ctx context.Context, i *driver.GCPNewInstance) (*driver.InstanceConfig, error) {
	if err := m.checkZone(ctx, i.Zone); err != nil {
		return nil, err
	}

	if err := m.checkInstanceName(ctx, i.Name, i.Zone); err != nil {
		return nil, err
	}

	if err := m.checkInstanceDisks(ctx, i.Disks, i.Zone); err != nil {
		return nil, err
	}

	if err := m.checkInstanceFields(ctx, i); err != nil {
		return nil, err
	}

	sched, err := normalizeScheduling(i.Scheduling)
	if err != nil {
		return nil, err
	}

	cfg := i.InstanceConfig
	cfg.InstanceType = lastSegment(cfg.InstanceType)
	cfg.Tags = withLabels(cfg.Tags)

	for k, v := range i.Labels {
		cfg.Tags[k] = v
	}

	cfg.Tags[driver.GCPNameTag] = i.Name
	cfg.Tags[driver.GCPZoneTag] = i.Zone
	cfg.Tags[driver.GCPSchedulingTag] = encodeTag(sched)
	cfg.Tags[driver.GCPShieldedTag] = encodeTag(i.Shielded.WithDefaults())

	if i.DeletionProtection {
		cfg.Tags[driver.GCPDeletionProtectionTag] = tagTrue
	}

	putDevices(cfg.Tags, i)

	return &cfg, nil
}

// putDevices stores the disks and the external IPs of i in tags.
func putDevices(tags map[string]string, i *driver.GCPNewInstance) {
	if len(i.Disks) > 0 {
		tags[driver.GCPDisksTag] = encodeTag(i.Disks)
	}

	if len(i.AccessConfigs) == 0 {
		return
	}

	filled := make([]driver.GCPAccessConfig, 0, len(i.AccessConfigs))
	for j := range i.AccessConfigs {
		filled = append(filled, withAccessConfigDefaults(&i.AccessConfigs[j], i.Name, j))
	}

	tags[driver.GCPAccessConfigsTag] = encodeTag(filled)
}

const portableNameTag = "Name"

func (m *Mock) defaultLaunchZone() string {
	if region, ok := driver.FindGCPRegion(m.opts.Region); ok {
		return region.ZoneNames()[0]
	}

	return "us-central1-a"
}

func (m *Mock) reserveLaunchNames(ctx context.Context, tags map[string]string, count int, batchBase string) (func(), error) {
	if batchBase == "" && count != 1 {
		return nil, cerrors.New(cerrors.InvalidArgument, "an explicit instance name requires count 1")
	}

	m.nameMu.Lock()
	defer m.nameMu.Unlock()

	held := make([]func(), 0, count)
	release := func() {
		for _, unlock := range held {
			unlock()
		}
	}

	for i := range count {
		name := tags[driver.GCPNameTag]
		if batchBase != "" {
			name = batchName(batchBase, i)
		}

		unlock, err := m.reserveInstanceName(ctx, name, tags[driver.GCPZoneTag])
		if err != nil {
			release()

			return nil, err
		}

		held = append(held, unlock)
	}

	return release, nil
}

func (m *Mock) reserveInstanceName(ctx context.Context, name, zone string) (func(), error) {
	unlock := m.tryInstanceName(ctx, name, zone)
	if unlock == nil {
		return nil, m.instanceNameConflict(ctx, name, zone)
	}

	if err := m.instanceNameIsFree(ctx, name, zone); err != nil {
		unlock()

		return nil, err
	}

	return unlock, nil
}

func (m *Mock) tryInstanceName(ctx context.Context, name, zone string) func() {
	keys := &m.instanceNames
	if scope.IsAllProjects(ctx) {
		return keys.TryHoldKey(name)
	}

	releaseGlobal := keys.TryShareKey(name)
	if releaseGlobal == nil {
		return nil
	}

	local := scope.Key(m.project(ctx), name)
	lock := keys.TryShareKey

	if zone == "" {
		lock = keys.TryHoldKey
	}

	releaseProject := lock(local)
	if releaseProject == nil {
		releaseGlobal()

		return nil
	}

	if zone == "" {
		return func() {
			releaseProject()
			releaseGlobal()
		}
	}

	releaseZone := keys.TryHoldKey(scope.Key(local, zone))
	if releaseZone == nil {
		releaseProject()
		releaseGlobal()

		return nil
	}

	return func() {
		releaseZone()
		releaseProject()
		releaseGlobal()
	}
}

func launchTags(src map[string]string, project, batchBase string, index int) map[string]string {
	tags := withLabels(src)
	tags[ProjectTag] = project

	if batchBase != "" {
		tags[driver.GCPNameTag] = batchName(batchBase, index)
	}

	return tags
}

func batchName(name string, index int) string {
	if index == 0 {
		return name
	}

	const maxNameLength = 63

	suffix := "-" + strconv.Itoa(index+1)
	candidate := name[:min(len(name), maxNameLength-len(suffix))] + suffix

	if candidate == name {
		return name[:maxNameLength-2] + "-1"
	}

	return candidate
}

func (m *Mock) checkInstanceName(ctx context.Context, name, zone string) error {
	if name == "" {
		return cerrors.New(cerrors.InvalidArgument, "instance name required")
	}

	return m.instanceNameIsFree(ctx, name, zone)
}

func (m *Mock) instanceNameIsFree(ctx context.Context, name, zone string) error {
	if _, err := m.FindInstanceGCP(ctx, name, zone); err == nil {
		return m.instanceNameConflict(ctx, name, zone)
	}

	return nil
}

func (m *Mock) instanceNameConflict(ctx context.Context, name, zone string) error {
	return cerrors.Newf(cerrors.AlreadyExists, "The resource 'projects/%s/zones/%s/instances/%s' already exists",
		m.project(ctx), zone, name)
}

func (m *Mock) checkInstanceFields(ctx context.Context, i *driver.GCPNewInstance) error {
	if err := driver.ValidateGCPResourceName(i.Name); err != nil {
		return err
	}

	if err := m.CheckMachineTypeGCP(ctx, i.Zone, i.InstanceType); err != nil {
		return err
	}

	if err := checkLabels(fieldResourceLabels, i.Labels); err != nil {
		return err
	}

	if err := checkOneAccessConfig(len(i.AccessConfigs), "resource.networkInterfaces[0].accessConfigs",
		strconv.Itoa(len(i.AccessConfigs))); err != nil {
		return err
	}

	if err := driver.ValidateGCPHostname(i.Hostname); err != nil {
		return err
	}

	if err := driver.ValidateGCPMinCPUPlatform(i.MinCPUPlatform); err != nil {
		return err
	}

	for j := range i.Disks {
		if err := m.checkInitializeParams(ctx, i.Zone, &i.Disks[j]); err != nil {
			return err
		}
	}

	return nil
}

// CheckMachineTypeGCP refuses a machine type Compute Engine does not have.
func (m *Mock) CheckMachineTypeGCP(ctx context.Context, zone, machineType string) error {
	const field = "resource.machineType"

	if machineType == "" {
		return cerrors.New(cerrors.InvalidArgument, "Required field '"+field+"' not specified")
	}

	name := lastSegment(machineType)
	if KnownMachineType(name) {
		return nil
	}

	if problem := CustomMachineTypeProblem(name); problem != "" {
		return invalidField(field, name, problem)
	}

	return notFoundAt("projects/" + m.project(ctx) + "/zones/" + zone + "/machineTypes/" + name)
}

func (m *Mock) checkInitializeParams(ctx context.Context, zone string, d *driver.GCPAttachedDisk) error {
	p := d.InitializeParams
	if p == nil {
		return nil
	}

	if p.DiskName != "" {
		if err := driver.ValidateGCPResourceName(p.DiskName); err != nil {
			return err
		}
	}

	if err := m.checkDiskType(ctx, zone, p.DiskType); err != nil {
		return err
	}

	diskType := lastSegment(cmp.Or(p.DiskType, d.Type))
	if err := checkInitialDiskSize(diskType, cmp.Or(p.DiskSizeGb, d.DiskSizeGb)); err != nil {
		return err
	}

	_, err := m.imageSizeGb(ctx, p.SourceImage)

	return err
}

// checkInstanceDisks checks the existing disks a new instance names: a missing
// one or one in use refuses the whole request.
func (m *Mock) checkInstanceDisks(ctx context.Context, disks []driver.GCPAttachedDisk, zone string) error {
	for i := range disks {
		if disks[i].InitializeParams != nil || disks[i].Source == "" {
			continue
		}

		name := lastSegment(disks[i].Source)

		vol, err := m.FindSourceDiskGCP(ctx, "resource.disks["+strconv.Itoa(i)+"].source", disks[i].Source, zone)
		if err != nil {
			return err
		}

		if vol.State == stateInUse {
			return cerrors.NewReasonf(cerrors.FailedPrecondition, netdriver.GCPReasonResourceInUse,
				"disk %q is already attached to another instance", name)
		}
	}

	return nil
}

// FindSourceDiskGCP implements driver.GCPResources.
func (m *Mock) FindSourceDiskGCP(ctx context.Context, field, source, zone string) (*driver.VolumeInfo, error) {
	if at := zoneInPath(source); at != "" && at != zone {
		return nil, invalidField(field, source, "The disk must be in the same zone as the instance.")
	}

	return m.FindDiskGCP(ctx, lastSegment(source), zone)
}

// NewInstanceDiskGCP describes the disk made with an instance: its size is the
// requested one, else that of the source image or the default of its type.
func (m *Mock) NewInstanceDiskGCP(ctx context.Context, name, zone string, d *driver.GCPAttachedDisk) (*driver.VolumeConfig, error) {
	p := driver.GCPDiskInitializeParams{}
	if d.InitializeParams != nil {
		p = *d.InitializeParams
	}

	diskType := lastSegment(cmp.Or(p.DiskType, d.Type))

	imageGb, err := m.imageSizeGb(ctx, p.SourceImage)
	if err != nil {
		return nil, err
	}

	requested := cmp.Or(atoiOrZero(p.DiskSizeGb), atoiOrZero(d.DiskSizeGb))

	size, err := diskSizeGb(requested, imageGb, p.SourceImage != "", diskType)
	if err != nil {
		return nil, err
	}

	tags := map[string]string{driver.GCPDiskNameTag: name}
	putIfSet(tags, driver.GCPDiskSourceImageTag, canonicalSourceImage(p.SourceImage))

	return &driver.VolumeConfig{Size: size, VolumeType: diskType, AvailabilityZone: zone, Tags: tags}, nil
}

// withAccessConfigDefaults fills what a client may leave out. Without a natIP
// the config gets an external IP that depends only on the instance and index,
// so every read shows the same one.
func withAccessConfigDefaults(ac *driver.GCPAccessConfig, instance string, index int) driver.GCPAccessConfig {
	out := *ac
	out.Type = cmp.Or(out.Type, defaultAccessConfigType)
	out.Name = cmp.Or(out.Name, defaultAccessConfigName)
	out.NetworkTier = cmp.Or(out.NetworkTier, driver.GCPNetworkTierPremium)
	out.NatIP = cmp.Or(out.NatIP, ephemeralExternalIP(instance, index))

	return out
}

func ephemeralExternalIP(instance string, index int) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(instance + strconv.Itoa(index)))

	var ip [net.IPv4len]byte

	binary.BigEndian.PutUint32(ip[:], h.Sum32())
	ip[0] = ephemeralIPPrefix

	return net.IP(ip[:]).String()
}

// Compute Engine names its resources itself; the store keys them by an id of
// its own and keeps the name in a tag.

func notFoundAt(path string) error {
	return cerrors.Newf(cerrors.NotFound, "The resource '%s' was not found", path)
}

func lastSegment(ref string) string {
	return ref[strings.LastIndex(ref, "/")+1:]
}

// inZone reports whether a zone was asked for and stored is another one. A
// resource made through the portable driver can have no zone.
func inZone(stored, zone string) bool {
	return zone == "" || stored == "" || stored == zone
}

// FindInstanceGCP returns the instance called name in zone.
func (m *Mock) FindInstanceGCP(ctx context.Context, name, zone string) (*driver.Instance, error) {
	for _, inst := range m.instances.All() {
		if inst.Tags[driver.GCPNameTag] == name && name != "" && inZone(inst.Tags[driver.GCPZoneTag], zone) && m.visible(ctx, inst.Tags) {
			out := toInstance(inst)
			return &out, nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "instance %s not found", name)
}
