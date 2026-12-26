package compute

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/ipalloc"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// gcpNameTag is the tag key we use to round-trip the GCP instance name
// through the driver, since the driver indexes by its own ID.
const gcpNameTag = "cloudemu:gcpName"

// statusTerminated is GCP Compute's status for stopped/terminated instances.
const statusTerminated = "TERMINATED"

// statusRunning is GCP Compute's status for a running instance.
const statusRunning = "RUNNING"

// defaultDiskSizeGb is the boot-disk size GCP reports when the caller did not
// request one.
const defaultDiskSizeGb = "10"

// insertInstance handles POST .../instances. Maps the GCP body to an
// InstanceConfig, runs RunInstances(count=1), returns a DONE Operation
// pointing at the newly-created resource.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) insertInstance(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if rp.Scope != gcprest.ScopeZones {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "instances must be created in a zone")
		return
	}

	if !h.checkZone(w, rp.Project, rp.ScopeName) {
		return
	}

	var req instanceRequest

	if !h.decodeInsert(w, r, rp, &req) {
		return
	}

	if !h.prepareInsert(w, r, rp, &req) {
		return
	}

	subnet := firstSubnet(req.NetworkInterfaces)
	if subnet == "" {
		subnet = h.autoSubnetFor(r.Context(), firstNetwork(req.NetworkInterfaces), rp.ScopeName)
	}

	// Hold the subnet's allocation lock from picking the IP until the instance
	// is stored, so concurrent launches and address reservations in the subnet
	// never share an IP.
	unlock := func() {}

	if subnet != "" {
		region, name := parseSubnetRef(subnet, rp.ScopeName)
		unlock = ipalloc.LockSubnet(subnetProject(subnet, rp.Project), region, name)
	}

	cfg := computedriver.InstanceConfig{
		ImageID:      bootImage(req.Disks),
		InstanceType: machineTypeShort(req.MachineType),
		SubnetID:     subnet,
		Tags:         insertTags(&req, rp.ScopeName),
		UserData:     startupScript(req.Metadata),
		PrivateIP:    h.privateIPFor(r.Context(), &req, subnet, rp.ScopeName),
	}

	instances, err := h.compute.RunInstances(r.Context(), cfg, 1)

	unlock()

	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if len(instances) == 0 {
		gcprest.WriteError(w, http.StatusInternalServerError, "internalError", "driver returned zero instances")
		return
	}

	// Materialize the boot disk (and any additional disks in the request) as real
	// Disk resources attached to the instance, so disks.get/list return them and
	// instances.delete can honor each disk's autoDelete flag.
	if err := h.materializeInsertDisks(r.Context(), instances[0].ID, &req, rp, hostFromRequest(r)); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	op := h.ops.RecordDoneTarget(hostFromRequest(r), rp.Project, rp.Scope, rp.ScopeName,
		"instances", req.Name, numericID(instances[0].ID), "insert")

	gcprest.WriteJSON(w, http.StatusOK, op)
}

// prepareInsert runs every check of an insert body before anything is created,
// filling the scheduling and shielded defaults. It writes the error and returns
// false when the request is refused.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) prepareInsert(
	w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, req *instanceRequest,
) bool {
	if req.Name == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "instance name required")
		return false
	}

	// Real GCP rejects a duplicate name in the same zone with 409 alreadyExists.
	if existing, err := findInZone(r.Context(), h.compute, req.Name, rp.ScopeName); err == nil && existing != nil {
		gcprest.WriteError(w, http.StatusConflict, "alreadyExists",
			"The resource 'projects/"+rp.Project+"/zones/"+rp.ScopeName+"/instances/"+req.Name+"' already exists")

		return false
	}

	// Pre-flight the disks that reference an existing disk by source, BEFORE any
	// instance/disk is created: real GCP creates NO instance when a referenced
	// disk source is missing or already attached, so a retry with the same name
	// still succeeds. Validating up front (rather than rolling back after) keeps
	// the store free of orphaned instances or half-materialized disks.
	if err := h.validateDiskSources(r.Context(), req.Disks, rp.ScopeName); err != nil {
		gcprest.WriteCErr(w, err)
		return false
	}

	if err := h.validateInsert(r.Context(), req, rp.Project, rp.ScopeName); err != nil {
		gcprest.WriteCErr(w, err)
		return false
	}

	sched, err := normalizeScheduling(req.Scheduling)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return false
	}

	req.Scheduling = sched
	req.ShieldedInstanceConfig = normalizeShielded(nil, req.ShieldedInstanceConfig)

	return true
}

// instanceDiskAttacher is a GCP-local capability the GCE Mock implements: it
// attaches an existing disk (by driver volume ID) to an instance, flipping the
// driver volume to in-use and recording the attachment-scoped auto-delete flag
// (autoDelete ⟷ VolumeInfo.DeleteOnTermination). The same path backs both
// instances.insert boot/data disks and instances.attachDisk, so the disk store
// and the instance's disks[] view stay consistent.
type instanceDiskAttacher interface {
	AttachDiskGCP(instanceID, volumeID, device string, autoDelete bool) error
}

// driverVolumeInUse is the driver VolumeInfo.State value for an attached disk.
const driverVolumeInUse = "in-use"

// validateDiskSources pre-flights the source-referenced disks[] entries before
// the instance is created: a source that names a missing disk fails with 404,
// and one that names an already-attached disk fails with a precondition error;
// in both cases leaving no instance or disk behind, matching real GCP. Entries
// with initializeParams create a fresh disk during materialization and need no
// pre-flight. Skipped when the driver is not a GCE mock (materialization is a
// no-op there anyway).
func (h *Handler) validateDiskSources(ctx context.Context, disks []attachedDisk, zone string) error {
	if _, ok := h.compute.(instanceDiskAttacher); !ok {
		return nil
	}

	for i := range disks {
		if disks[i].InitializeParams != nil || disks[i].Source == "" {
			continue
		}

		if err := checkDiskSourceZone("resource.disks["+strconv.Itoa(i)+"].source", disks[i].Source, zone); err != nil {
			return err
		}

		vol, err := findDiskByName(ctx, h.compute, lastSegment(disks[i].Source), zone)
		if err != nil {
			return err
		}

		if vol.State == driverVolumeInUse {
			return cerrors.Newf(cerrors.FailedPrecondition,
				"disk %q is already attached to another instance", lastSegment(disks[i].Source))
		}
	}

	return nil
}

// materializeInsertDisks turns each entry in the instance's disks[] into a real
// Disk resource attached to the just-created instance. A disk with
// initializeParams is created fresh; a disk with only a source references an
// existing disk. Each is attached carrying its autoDelete flag, and the disks[]
// tag is rewritten with resolved deviceName/source so a read and disks.get agree.
// When the driver does not expose the GCP disk capabilities (a non-GCE Compute),
// materialization is skipped and the raw disks[] round-trips as before.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) materializeInsertDisks(
	ctx context.Context, instanceID string, req *instanceRequest, rp gcprest.ResourcePath, host string,
) error {
	if len(req.Disks) == 0 {
		return nil
	}

	attacher, ok := h.compute.(instanceDiskAttacher)
	mutator, mok := h.compute.(instanceMutator)

	if !ok || !mok {
		return nil
	}

	for i := range req.Disks {
		if err := h.resolveAndAttachDisk(ctx, instanceID, req.Name, i, &req.Disks[i], rp, host, attacher); err != nil {
			return err
		}
	}

	return mutator.MutateInstanceGCP(instanceID, map[string]string{keyDisks: encodeJSON(req.Disks)}, nil, "")
}

// resolveAndAttachDisk materializes/looks-up the Disk resource backing a single
// disks[] entry and attaches it to the instance, then fills the entry's resolved
// deviceName/source so the instance response and disks.get line up. It is shared
// by instances.insert and instances.attachDisk.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) resolveAndAttachDisk(
	ctx context.Context, instanceID, instanceName string, index int, d *attachedDisk,
	rp gcprest.ResourcePath, host string, attacher instanceDiskAttacher,
) error {
	if d.DeviceName == "" {
		d.DeviceName = deviceNameFor(d.Boot, instanceName, index)
	}

	diskName := insertDiskName(d, instanceName, index)

	volID, err := h.diskVolumeID(ctx, diskName, d, rp)
	if err != nil {
		return err
	}

	if err := attacher.AttachDiskGCP(instanceID, volID, d.DeviceName, d.AutoDelete); err != nil {
		return err
	}

	d.Source = gcprest.SelfLink(host, rp.Project, gcprest.ScopeZones, rp.ScopeName, "disks", diskName)

	return nil
}

// diskVolumeID resolves the driver volume ID for a disks[] entry: an existing
// disk named by source is looked up, otherwise a fresh disk is created from the
// entry's initializeParams (size/type/sourceImage).
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) diskVolumeID(
	ctx context.Context, diskName string, d *attachedDisk, rp gcprest.ResourcePath,
) (string, error) {
	if d.InitializeParams == nil && d.Source != "" {
		if err := checkDiskSourceZone("resource.source", d.Source, rp.ScopeName); err != nil {
			return "", err
		}

		vol, err := findDiskByName(ctx, h.compute, lastSegment(d.Source), rp.ScopeName)
		if err != nil {
			return "", err
		}

		return vol.ID, nil
	}

	size, err := h.initializeDiskSize(ctx, d, rp.Project)
	if err != nil {
		return "", err
	}

	sourceImage := initializeSourceImage(d)
	tags := mergeDiskTags(nil, diskName, sourceImage)
	putIfSet(tags, gcpDiskSourceImageIDTag, h.sourceImageID(ctx, rp.Project, sourceImage))

	cfg := computedriver.VolumeConfig{
		Size:             size,
		VolumeType:       initializeDiskType(d),
		AvailabilityZone: rp.ScopeName,
		Tags:             tags,
	}

	vol, err := h.compute.CreateVolume(ctx, cfg)
	if err != nil {
		return "", err
	}

	return vol.ID, nil
}

// checkDiskSourceZone rejects a zonal disk source URL whose zone does not match
// the instance's zone. Bare disk names and URLs without a zone segment are left
// to the zone-scoped lookup.
func checkDiskSourceZone(field, source, instanceZone string) error {
	sourceZone := zoneFromDiskURL(source)
	if sourceZone == "" || sourceZone == instanceZone {
		return nil
	}

	return invalidField(field, source, "The disk must be in the same zone as the instance.")
}

// insertDiskName resolves the Disk resource name for a disks[] entry: an
// explicit initializeParams.diskName, else the source disk's name, else the
// instance name for the boot disk (GCP's default), else an indexed data-disk
// name.
func insertDiskName(d *attachedDisk, instanceName string, index int) string {
	if d.InitializeParams != nil && d.InitializeParams.DiskName != "" {
		return d.InitializeParams.DiskName
	}

	if d.Source != "" {
		return lastSegment(d.Source)
	}

	if d.Boot {
		return instanceName
	}

	return instanceName + "-disk-" + strconv.Itoa(index)
}

// initializeDiskSize is the size of a disk created with an instance: the
// requested one, else the source image's, else the disk type's default.
func (h *Handler) initializeDiskSize(ctx context.Context, d *attachedDisk, project string) (int, error) {
	requested := atoiOrZero(d.DiskSizeGb)
	if d.InitializeParams != nil && atoiOrZero(d.InitializeParams.DiskSizeGb) > 0 {
		requested = atoiOrZero(d.InitializeParams.DiskSizeGb)
	}

	source := initializeSourceImage(d)

	imageGb, err := h.sourceImageSizeGb(ctx, project, source)
	if err != nil {
		return 0, err
	}

	return diskSizeFromSource(requested, imageGb, source != "", initializeDiskType(d))
}

// initializeDiskType resolves the disk type (e.g. "pd-ssd") from initializeParams.
func initializeDiskType(d *attachedDisk) string {
	if d.InitializeParams != nil && d.InitializeParams.DiskType != "" {
		return lastSegment(d.InitializeParams.DiskType)
	}

	return lastSegment(d.Type)
}

// initializeSourceImage resolves the source image a fresh disk is created from.
func initializeSourceImage(d *attachedDisk) string {
	if d.InitializeParams != nil {
		return d.InitializeParams.SourceImage
	}

	return ""
}

// getInstance handles GET .../instances/{name}.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getInstance(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	inst, err := findInZone(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.toInstanceResponse(r.Context(), inst, rp.Project, hostFromRequest(r)))
}

// listInstances handles GET .../instances. Scopes to the requested zone and
// applies the filter / maxResults / pageToken query parameters.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listInstances(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if !h.checkZone(w, rp.Project, rp.ScopeName) {
		return
	}

	instances, err := h.compute.DescribeInstances(r.Context(), nil, nil)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostFromRequest(r)
	out := make([]instanceResponse, 0, len(instances))

	for i := range instances {
		if instanceInZone(&instances[i], rp.ScopeName) {
			out = append(out, h.toInstanceResponse(r.Context(), &instances[i], rp.Project, host))
		}
	}

	items, next, ok := gcplist.FilterPage(w, r, out, func(i instanceResponse) string { return i.Name })
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, instanceListResponse{
		Kind:          "compute#instanceList",
		ID:            "projects/" + rp.Project + "/zones/" + rp.ScopeName + "/instances",
		Items:         items,
		NextPageToken: next,
		SelfLink:      gcprest.SelfLink(host, rp.Project, rp.Scope, rp.ScopeName, "instances", ""),
	})
}

// aggregatedListInstances handles GET .../aggregated/instances: every instance
// grouped by its "zones/{zone}" scope, the shape gcloud uses when no zone is
// given.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) aggregatedListInstances(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	instances, err := h.compute.DescribeInstances(r.Context(), nil, nil)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostFromRequest(r)
	all := make([]gcplist.Scoped[instanceResponse], 0, len(instances))

	for i := range instances {
		all = append(all, gcplist.Scoped[instanceResponse]{Scope: "zones/" + tagOr(instances[i].Tags, keyZone, "unknown"),
			Item: h.toInstanceResponse(r.Context(), &instances[i], rp.Project, host),
		})
	}

	grouped, next, ok := gcplist.AggregatedPage(w, r, all, func(i instanceResponse) string { return i.Name })
	if !ok {
		return
	}

	items := make(map[string]instancesScopedList, len(grouped))
	for scope, list := range grouped {
		items[scope] = instancesScopedList{Instances: list}
	}

	gcprest.WriteJSON(w, http.StatusOK, aggregatedListResponse{
		Kind:          "compute#instanceAggregatedList",
		ID:            "projects/" + rp.Project + "/aggregated/instances",
		Items:         items,
		NextPageToken: next,
		SelfLink:      host + "/compute/v1/projects/" + rp.Project + "/aggregated/instances",
	})
}

// deleteInstance handles DELETE .../instances/{name}.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) deleteInstance(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	inst, err := findInZone(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	// Real GCP refuses to delete an instance with deletionProtection set,
	// returning 400 until the caller clears it (setDeletionProtection or a
	// fresh instances.update).
	if deletionProtection(inst.Tags) {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"The instance '"+rp.ResourceName+"' has deletionProtection field set to true,"+
				" please set it to false before performing this operation.")

		return
	}

	// GCP instances.delete removes the resource (a subsequent GET is 404),
	// unlike EC2 terminate which leaves a TERMINATED tombstone. Hard-remove
	// when the driver supports it; fall back to terminate otherwise.
	if remover, ok := h.compute.(instanceRemover); ok {
		if err := remover.RemoveInstance(r.Context(), inst.ID); err != nil {
			gcprest.WriteCErr(w, err)
			return
		}
	} else if err := h.compute.TerminateInstances(r.Context(), []string{inst.ID}); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.dropPolicy(rp)

	gcprest.WriteJSON(w, http.StatusOK, h.instanceOp(r, rp, inst.ID, "delete"))
}

// startInstance handles POST .../instances/{name}/start.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) startInstance(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	h.action(w, r, rp, "start", h.compute.StartInstances)
}

// stopInstance handles POST .../instances/{name}/stop.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) stopInstance(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	h.action(w, r, rp, "stop", h.compute.StopInstances)
}

// resetInstance handles POST .../instances/{name}/reset.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) resetInstance(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	h.action(w, r, rp, "reset", h.compute.RebootInstances)
}

// action is the shared body for start/stop/reset.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) action(
	w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath, opType string,
	op func(ctx context.Context, ids []string) error,
) {
	inst, err := findInZone(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err := op(r.Context(), []string{inst.ID}); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.instanceOp(r, rp, inst.ID, opType))
}

const (
	minSerialPort = 1
	maxSerialPort = 4
)

func parseSerialPort(raw string) error {
	if raw == "" {
		return nil
	}

	port, err := strconv.Atoi(raw)
	if err != nil || port < minSerialPort || port > maxSerialPort {
		return invalidField("port", raw, "Valid serial port numbers are 1 through 4.")
	}

	return nil
}

// getSerialPortOutput handles GET .../instances/{name}/serialPort.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getSerialPortOutput(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if err := parseSerialPort(r.URL.Query().Get("port")); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	inst, err := findInZone(r.Context(), h.compute, rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	reader, ok := h.compute.(computedriver.ConsoleReader)
	if !ok {
		gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented", "serial port output is not supported")
		return
	}

	out, err := reader.GetConsoleOutput(r.Context(), inst.ID)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostFromRequest(r)
	gcprest.WriteJSON(w, http.StatusOK, serialPortOutput{
		Kind:     "compute#serialPortOutput",
		Contents: string(out),
		Start:    "0",
		Next:     strconv.Itoa(len(out)),
		SelfLink: gcprest.SelfLink(host, rp.Project, rp.Scope, rp.ScopeName, "instances", rp.ResourceName) + "/serialPort",
	})
}

// instanceRemover is the GCP-local hard-delete capability (removes the
// instance rather than tombstoning it). The GCE provider Mock implements it.
type instanceRemover interface {
	RemoveInstance(ctx context.Context, instanceID string) error
}

// instanceMutator is a GCP-local capability the GCE Mock implements: it mutates
// an already-running instance (setLabels/setMetadata/setTags/setMachineType/
// attachDisk/detachDisk all apply to running VMs, unlike ModifyInstance which
// requires a stopped instance). set entries are merged into the tag map,
// remove keys are deleted, and machineType is set when non-empty.
type instanceMutator interface {
	MutateInstanceGCP(instanceID string, set map[string]string, remove []string, machineType string) error
}

// startupScript extracts the GCE boot script from instance metadata.
func startupScript(md metadataBlock) string {
	for _, item := range md.Items {
		if item.Key == "startup-script" {
			return item.Value
		}
	}

	return ""
}

// insertTags builds the driver tag map from the GCP insert body: the user
// labels, plus the internal keys that round-trip GCP-specific state (name,
// disks, network tags, metadata, network self-link, launch zone).
func insertTags(req *instanceRequest, zone string) map[string]string {
	out := make(map[string]string, internalTagCap)

	for k, v := range req.Labels {
		out[k] = v
	}

	out[gcpNameTag] = req.Name
	out[keyZone] = zone

	if net := firstNetwork(req.NetworkInterfaces); net != "" {
		out[keyNetwork] = net
	}

	if req.DeletionProtection {
		out[keyDeletionProtection] = tagValueTrue
	}

	putInsertBlocks(out, req)

	return out
}

// putInsertBlocks stores the JSON blocks of an insert body that are present.
func putInsertBlocks(out map[string]string, req *instanceRequest) {
	acs := accessConfigsFor(req.NetworkInterfaces, req.Name)
	blocks := []struct {
		key     string
		present bool
		value   any
	}{
		{keyDisks, len(req.Disks) > 0, req.Disks},
		{keyNetTags, len(req.Tags.Items) > 0, req.Tags.Items},
		{keyMetadata, len(req.Metadata.Items) > 0, req.Metadata.Items},
		{keyAccessConfigs, len(acs) > 0, acs},
		{keyExtras, req.instanceExtras != (instanceExtras{}), req.instanceExtras},
		{keyServiceAccts, len(req.ServiceAccounts) > 0, req.ServiceAccounts},
		{keyScheduling, req.Scheduling != nil, req.Scheduling},
		{keyShielded, req.ShieldedInstanceConfig != nil, req.ShieldedInstanceConfig},
	}

	for _, b := range blocks {
		if b.present {
			out[b.key] = encodeJSON(b.value)
		}
	}
}

// deletionProtection reports whether the instance was created (or later set,
// via setDeletionProtection) with deletionProtection enabled.
func deletionProtection(tags map[string]string) bool {
	return tags[keyDeletionProtection] == tagValueTrue
}

// accessConfig field defaults GCP stamps on an external-IP mapping.
const (
	accessConfigOneToOneNAT = "ONE_TO_ONE_NAT"
	accessConfigDefaultName = "External NAT"
	accessConfigNetworkTier = "PREMIUM"
)

// accessConfigsFor extracts the external-IP accessConfigs off the instance's
// network interfaces (CloudEmu models a single nic0, so the first NIC that
// carries them), filling GCP's server-side defaults. An accessConfig with no
// natIP is given a synthesized ephemeral external IP (mirroring GCP assigning
// one); an explicit natIP (a reserved google_compute_address) is preserved so
// that address reads back IN_USE while this instance holds it.
func accessConfigsFor(nics []networkInterface, instanceName string) []accessConfig {
	for i := range nics {
		if len(nics[i].AccessConfigs) == 0 {
			continue
		}

		out := make([]accessConfig, 0, len(nics[i].AccessConfigs))

		for j := range nics[i].AccessConfigs {
			out = append(out, fillAccessConfigDefaults(&nics[i].AccessConfigs[j], instanceName, j))
		}

		return out
	}

	return nil
}

// fillAccessConfigDefaults stamps GCP's server-side defaults onto an
// accessConfig the caller may have left partially filled: type, name, and
// network tier default to GCP's standard external-IP values, and a missing
// natIP is synthesized as an ephemeral external IP (mirroring GCP auto-
// assigning one) seeded on instanceName+index so repeated reads are stable.
// An explicit natIP (a reserved google_compute_address) is preserved so that
// address reads back IN_USE while this instance holds it. Shared by
// instances.insert (accessConfigsFor) and instances.addAccessConfig. Takes ac
// by pointer only to avoid copying the (small but not tiny) struct; it never
// mutates through the caller's copy, since the filled-in value is returned.
func fillAccessConfigDefaults(ac *accessConfig, instanceName string, index int) accessConfig {
	filled := *ac

	if filled.Type == "" {
		filled.Type = accessConfigOneToOneNAT
	}

	if filled.Name == "" {
		filled.Name = accessConfigDefaultName
	}

	if filled.NetworkTier == "" {
		filled.NetworkTier = accessConfigNetworkTier
	}

	if filled.NatIP == "" {
		filled.NatIP = ephemeralExternalIP(instanceName, index)
	}

	return filled
}

// findInZone looks up an instance by GCP name, scoped to zone. An instance with
// no recorded zone (created directly through the driver) matches any zone so
// non-wire callers stay visible.
func findInZone(
	ctx context.Context, c computedriver.Compute, name, zone string,
) (*computedriver.Instance, error) {
	instances, err := c.DescribeInstances(ctx, nil, nil)
	if err != nil {
		return nil, err
	}

	for i := range instances {
		if tagOr(instances[i].Tags, gcpNameTag, "") != name {
			continue
		}

		if instanceInZone(&instances[i], zone) {
			return &instances[i], nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "instance %s not found", name)
}

// instanceInZone reports whether inst belongs to zone. An instance with no
// recorded zone matches any zone (defensive for driver-created instances).
func instanceInZone(inst *computedriver.Instance, zone string) bool {
	stored := tagOr(inst.Tags, keyZone, "")
	return zone == "" || stored == "" || stored == zone
}

// Helpers that map between GCP REST shapes and the driver model.

func bootImage(disks []attachedDisk) string {
	for i := range disks {
		if disks[i].Boot && disks[i].InitializeParams != nil {
			return disks[i].InitializeParams.SourceImage
		}
	}

	if len(disks) > 0 && disks[0].InitializeParams != nil {
		return disks[0].InitializeParams.SourceImage
	}

	return ""
}

// machineTypeShort trims the URL prefix off a machineType so we store
// "n1-standard-1" rather than the full self-link.
func machineTypeShort(s string) string {
	if i := strings.LastIndex(s, "/"); i >= 0 {
		return s[i+1:]
	}

	return s
}

func firstSubnet(nics []networkInterface) string {
	for _, n := range nics {
		if n.Subnetwork != "" {
			return n.Subnetwork
		}
	}

	return ""
}

func firstNetwork(nics []networkInterface) string {
	for _, n := range nics {
		if n.Network != "" {
			return n.Network
		}
	}

	return ""
}

func tagOr(m map[string]string, key, fallback string) string {
	if v, ok := m[key]; ok {
		return v
	}

	return fallback
}

// numericID returns a stable numeric string derived from a driver resource
// ID. GCP IDs in the wire protocol are uint64, but real ids fit int64 and the
// Terraform provider parses them as int64.
func numericID(driverID string) string {
	return idgen.GCPNumericID(driverID)
}

// gcpStatusFor maps driver states to GCP Compute Engine instance status.
func gcpStatusFor(state string) string {
	switch state {
	case "running":
		return statusRunning
	case "pending":
		return "PROVISIONING"
	case "resuming":
		// GCE has no RESUMING status; a resuming VM reports STAGING.
		return "STAGING"
	case "stopping":
		return "STOPPING"
	case "stopped", "terminated":
		return statusTerminated
	default:
		return strings.ToUpper(state)
	}
}
