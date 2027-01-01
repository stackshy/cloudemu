package compute

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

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
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "instances must be created in a zone"))
		return
	}

	var req instanceRequest

	if !h.decodeInsert(w, r, rp, &req) {
		return
	}

	emails, scopes := accountFields(req.ServiceAccounts)

	cfg, err := h.gce.NewInstanceGCP(r.Context(), &computedriver.GCPNewInstance{
		InstanceConfig: computedriver.InstanceConfig{
			ImageID:      bootImage(req.Disks),
			InstanceType: req.MachineType,
			NetworkID:    firstNetwork(req.NetworkInterfaces),
			SubnetworkID: firstSubnet(req.NetworkInterfaces),
			Tags:         insertTags(&req),
			UserData:     startupScript(req.Metadata),
			PrivateIP:    firstNetworkIP(req.NetworkInterfaces),
			NetworkTags:  req.Tags.Items,

			ServiceAccounts:      emails,
			ServiceAccountScopes: scopes,
		},
		Name: req.Name, Zone: rp.ScopeName, Labels: req.Labels, Hostname: req.Hostname, MinCPUPlatform: req.MinCPUPlatform,
		DeletionProtection: req.DeletionProtection, Disks: req.Disks, AccessConfigs: firstAccessConfigs(req.NetworkInterfaces),
		Scheduling: withoutNullAffinities(req.Scheduling), Shielded: req.ShieldedInstanceConfig,
	})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	instances, err := h.compute.RunInstances(r.Context(), *cfg, 1)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if len(instances) == 0 {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Internal, "driver returned zero instances"))
		return
	}

	// Materialize the boot disk (and any additional disks in the request) as real
	// Disk resources attached to the instance, so disks.get/list return them and
	// instances.delete can honor each disk's autoDelete flag.
	if err := h.materializeInsertDisks(r.Context(), instances[0].ID, &req, rp, hostFromRequest(r)); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostFromRequest(r))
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

	attacher, ok := h.compute.(computedriver.GCPDisks)
	mutator, mok := h.compute.(computedriver.GCPInstances)

	if !ok || !mok {
		return nil
	}

	for i := range req.Disks {
		if err := h.resolveAndAttachDisk(ctx, instanceID, req.Name, i, &req.Disks[i], rp, host, attacher); err != nil {
			return err
		}
	}

	return mutator.MutateInstanceGCP(ctx, instanceID, map[string]string{keyDisks: encodeJSON(req.Disks)}, nil, "")
}

// resolveAndAttachDisk materializes/looks-up the Disk resource backing a single
// disks[] entry and attaches it to the instance, then fills the entry's resolved
// deviceName/source so the instance response and disks.get line up. It is shared
// by instances.insert and instances.attachDisk.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) resolveAndAttachDisk(
	ctx context.Context, instanceID, instanceName string, index int, d *attachedDisk,
	rp gcprest.ResourcePath, host string, attacher computedriver.GCPDisks,
) error {
	if d.DeviceName == "" {
		d.DeviceName = computedriver.GCPDeviceName(d.Boot, instanceName, index)
	}

	diskName := insertDiskName(d, instanceName, index)

	volID, err := h.diskVolumeID(ctx, diskName, d, rp)
	if err != nil {
		return err
	}

	if err := attacher.AttachDiskGCP(ctx, instanceID, volID, d.DeviceName, d.AutoDelete); err != nil {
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
		vol, err := h.gce.FindSourceDiskGCP(ctx, "resource.source", d.Source, rp.ScopeName)
		if err != nil {
			return "", err
		}

		return vol.ID, nil
	}

	cfg, err := h.gce.NewInstanceDiskGCP(ctx, diskName, rp.ScopeName, d)
	if err != nil {
		return "", err
	}

	vol, err := h.compute.CreateVolume(ctx, *cfg)
	if err != nil {
		return "", err
	}

	return vol.ID, nil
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

// getInstance handles GET .../instances/{name}.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getInstance(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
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
	if !h.checkZone(w, r, rp.ScopeName) {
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
	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	// GCP instances.delete removes the resource (a subsequent GET is 404),
	// unlike EC2 terminate which leaves a TERMINATED tombstone. Hard-remove
	// when the driver supports it; fall back to terminate otherwise.
	if remover, ok := h.compute.(computedriver.GCPInstances); ok {
		if err := remover.RemoveInstance(r.Context(), inst.ID); err != nil {
			gcprest.WriteCErr(w, err)
			return
		}
	} else if err := h.compute.TerminateInstances(r.Context(), []string{inst.ID}); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.dropPolicy(r.Context(), rp)

	gcprest.WriteComputeOperation(w, r, hostFromRequest(r))
}

// startInstance handles POST .../instances/{name}/start.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) startInstance(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	h.action(w, r, rp, h.compute.StartInstances)
}

// stopInstance handles POST .../instances/{name}/stop.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) stopInstance(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	h.action(w, r, rp, h.compute.StopInstances)
}

// resetInstance handles POST .../instances/{name}/reset.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) resetInstance(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	h.action(w, r, rp, h.compute.RebootInstances)
}

// action is the shared body for start/stop/reset.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) action(
	w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath,
	op func(ctx context.Context, ids []string) error,
) {
	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if err := op(r.Context(), []string{inst.ID}); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteComputeOperation(w, r, hostFromRequest(r))
}

// getSerialPortOutput handles GET .../instances/{name}/serialPort.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) getSerialPortOutput(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	if err := h.gce.CheckSerialPortGCP(r.Context(), r.URL.Query().Get("port")); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	inst, err := h.gce.FindInstanceGCP(r.Context(), rp.ResourceName, rp.ScopeName)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	reader, ok := h.compute.(computedriver.ConsoleReader)
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "serial port output is not supported"))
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

// startupScript extracts the GCE boot script from instance metadata.
func startupScript(md metadataBlock) string {
	for _, item := range md.Items {
		if item.Key == "startup-script" {
			return item.Value
		}
	}

	return ""
}

// insertTags holds the parts of an insert body the driver has no place for.
func insertTags(req *instanceRequest) map[string]string {
	out := make(map[string]string, internalTagCap)

	blocks := []struct {
		key     string
		present bool
		value   any
	}{
		{keyMetadata, len(req.Metadata.Items) > 0, req.Metadata.Items},
		{keyExtras, req.instanceExtras != (instanceExtras{}), req.instanceExtras},
	}

	for _, b := range blocks {
		if b.present {
			out[b.key] = encodeJSON(b.value)
		}
	}

	return out
}

// deletionProtection reports whether the instance was created (or later set,
// via setDeletionProtection) with deletionProtection enabled.
func deletionProtection(tags map[string]string) bool {
	return tags[keyDeletionProtection] == tagValueTrue
}

// firstAccessConfigs returns the external IPs of the first interface that has
// any; an instance here has one interface.
func firstAccessConfigs(nics []networkInterface) []accessConfig {
	for i := range nics {
		if len(nics[i].AccessConfigs) > 0 {
			return nics[i].AccessConfigs
		}
	}

	return nil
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
