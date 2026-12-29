package ec2

import (
	"encoding/xml"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ec2filter"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// Default volume type AWS uses when the caller omits VolumeType.
const defaultVolumeType = "gp3"

// Storage describe filter names shared across volume/snapshot/image handlers.
// filterTagKey and filterState are defined in networking_common.go (shared).
const (
	filterAvailabilityZone   = "availability-zone"
	filterSize               = "size"
	filterEncrypted          = "encrypted"
	filterArchitecture       = "architecture"
	filterHypervisor         = "hypervisor"
	filterVolumeID           = "volume-id"
	filterStatus             = "status"
	filterVolumeType         = "volume-type"
	filterSnapshotID         = "snapshot-id"
	filterOwnerID            = "owner-id"
	filterDescription        = "description"
	filterImageID            = "image-id"
	filterImageType          = "image-type"
	filterName               = "name"
	filterRootDeviceType     = "root-device-type"
	filterVirtualizationType = "virtualization-type"
	filterAttachmentDevice   = "attachment.device"
	filterAttachmentInstance = "attachment.instance-id"
	filterAttachmentStatus   = "attachment.status"
	filterAttachmentDOT      = "attachment.delete-on-termination"
)

type volumeAttachmentXML struct {
	VolumeID            string `xml:"volumeId"`
	InstanceID          string `xml:"instanceId"`
	Device              string `xml:"device"`
	Status              string `xml:"status"`
	AttachTime          string `xml:"attachTime,omitempty"`
	DeleteOnTermination bool   `xml:"deleteOnTermination"`
}

type volumeXML struct {
	VolumeID         string                `xml:"volumeId"`
	Size             int                   `xml:"size"`
	SnapshotID       string                `xml:"snapshotId"`
	Status           string                `xml:"status"`
	VolumeType       string                `xml:"volumeType"`
	AvailabilityZone string                `xml:"availabilityZone"`
	CreateTime       string                `xml:"createTime,omitempty"`
	Iops             int                   `xml:"iops,omitempty"`
	Throughput       int                   `xml:"throughput,omitempty"`
	Encrypted        bool                  `xml:"encrypted"`
	KmsKeyID         string                `xml:"kmsKeyId,omitempty"`
	Attachments      []volumeAttachmentXML `xml:"attachmentSet>item,omitempty"`
	Tags             []tagItem             `xml:"tagSet>item,omitempty"`
}

// createVolumeResponseXML inlines volume fields directly under the response
// root (AWS CreateVolume has no <volume> wrapper, unlike CreateVpc).
type createVolumeResponseXML struct {
	XMLName   xml.Name `xml:"CreateVolumeResponse"`
	Xmlns     string   `xml:"xmlns,attr"`
	RequestID string   `xml:"requestId"`
	volumeXML
}

type describeVolumesResponseXML struct {
	XMLName   xml.Name    `xml:"DescribeVolumesResponse"`
	Xmlns     string      `xml:"xmlns,attr"`
	RequestID string      `xml:"requestId"`
	VolumeSet []volumeXML `xml:"volumeSet>item"`
	NextToken string      `xml:"nextToken,omitempty"`
}

type deleteVolumeResponseXML struct {
	XMLName   xml.Name `xml:"DeleteVolumeResponse"`
	Xmlns     string   `xml:"xmlns,attr"`
	RequestID string   `xml:"requestId"`
	Return    bool     `xml:"return"`
}

type attachVolumeResponseXML struct {
	XMLName    xml.Name `xml:"AttachVolumeResponse"`
	Xmlns      string   `xml:"xmlns,attr"`
	RequestID  string   `xml:"requestId"`
	VolumeID   string   `xml:"volumeId"`
	InstanceID string   `xml:"instanceId"`
	Device     string   `xml:"device"`
	Status     string   `xml:"status"`
	AttachTime string   `xml:"attachTime,omitempty"`
}

type detachVolumeResponseXML struct {
	XMLName    xml.Name `xml:"DetachVolumeResponse"`
	Xmlns      string   `xml:"xmlns,attr"`
	RequestID  string   `xml:"requestId"`
	VolumeID   string   `xml:"volumeId"`
	InstanceID string   `xml:"instanceId,omitempty"`
	Device     string   `xml:"device,omitempty"`
	Status     string   `xml:"status"`
}

func (h *Handler) createVolume(w http.ResponseWriter, r *http.Request) {
	size, _ := strconv.Atoi(r.Form.Get("Size"))
	vt := r.Form.Get("VolumeType")

	if vt == "" {
		vt = defaultVolumeType
	}

	iops, _ := strconv.Atoi(r.Form.Get("Iops"))
	throughput, _ := strconv.Atoi(r.Form.Get("Throughput"))

	cfg := computedriver.VolumeConfig{
		Size:             size,
		VolumeType:       vt,
		AvailabilityZone: r.Form.Get("AvailabilityZone"),
		Tags:             mergeTagSpecs(awsquery.TagSpecs(r.Form), resourceVolume),
		IOPS:             iops,
		Throughput:       throughput,
		Encrypted:        r.Form.Get("Encrypted") == formTrue,
		SnapshotID:       r.Form.Get("SnapshotId"),
		KmsKeyID:         r.Form.Get("KmsKeyId"),
	}

	info, err := h.compute.CreateVolume(r.Context(), cfg)
	if err != nil {
		writeVolumeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, createVolumeResponseXML{
		Xmlns:     awsquery.Namespace,
		RequestID: awsquery.RequestID,
		volumeXML: toVolumeXML(info),
	})
}

func (h *Handler) deleteVolume(w http.ResponseWriter, r *http.Request) {
	if err := h.compute.DeleteVolume(r.Context(), r.Form.Get("VolumeId")); err != nil {
		// An attached volume cannot be deleted; real EC2 answers VolumeInUse
		// rather than the generic IncorrectState.
		if cerrors.IsFailedPrecondition(err) {
			writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "VolumeInUse", cerrors.Message(err)))
			return
		}

		writeVolumeErr(w, err)

		return
	}

	awsquery.WriteXMLResponse(w, deleteVolumeResponseXML{
		Xmlns:     awsquery.Namespace,
		RequestID: awsquery.RequestID,
		Return:    true,
	})
}

//nolint:dupl // per-resource describe+filter pattern; siblings in snapshot/image
func (h *Handler) describeVolumes(w http.ResponseWriter, r *http.Request) {
	ids := awsquery.ListStrings(r.Form, "VolumeId")
	filters := awsquery.Filters(r.Form)

	if err := validateVolumeFilters(filters); err != nil {
		writeVolumeErr(w, err)
		return
	}

	vols, err := h.compute.DescribeVolumes(r.Context(), ids)
	if err != nil {
		writeVolumeErr(w, err)
		return
	}

	out := make([]volumeXML, 0, len(vols))

	for i := range vols {
		if volumeMatchesFilters(&vols[i], filters) {
			out = append(out, toVolumeXML(&vols[i]))
		}
	}

	page, next := pageNetworkingXML(out, r, func(v volumeXML) string { return v.VolumeID })

	awsquery.WriteXMLResponse(w, describeVolumesResponseXML{
		Xmlns:     awsquery.Namespace,
		RequestID: awsquery.RequestID,
		VolumeSet: page,
		NextToken: next,
	})
}

func validateVolumeFilters(filters []awsquery.Filter) error {
	for _, f := range filters {
		if isStorageTagFilter(f.Name) {
			continue
		}

		switch f.Name {
		case filterVolumeID, filterStatus, filterAvailabilityZone, filterVolumeType,
			filterEncrypted, filterSnapshotID, filterSize,
			filterAttachmentDevice, filterAttachmentInstance, filterAttachmentStatus, filterAttachmentDOT:
		default:
			return newInvalidParameterErr("The filter '" + f.Name + "' is invalid")
		}
	}

	return nil
}

func volumeMatchesFilters(v *computedriver.VolumeInfo, filters []awsquery.Filter) bool {
	for _, f := range filters {
		if !volumeMatchesFilter(v, f) {
			return false
		}
	}

	return true
}

func volumeMatchesFilter(v *computedriver.VolumeInfo, f awsquery.Filter) bool {
	if matched, isTag := matchStorageTagFilter(v.Tags, f); isTag {
		return matched
	}

	switch f.Name {
	case filterVolumeID:
		return ec2filter.Match(f.Values, v.ID)
	case filterStatus:
		return ec2filter.Match(f.Values, nonEmpty(v.State, stateAvailable))
	case filterAvailabilityZone:
		return ec2filter.Match(f.Values, v.AvailabilityZone)
	case filterVolumeType:
		return ec2filter.Match(f.Values, v.VolumeType)
	case filterEncrypted:
		return ec2filter.Match(f.Values, boolFilterValue(v.Encrypted))
	case filterSnapshotID:
		return ec2filter.Match(f.Values, v.SnapshotID)
	case filterSize:
		return ec2filter.Match(f.Values, strconv.Itoa(v.Size))
	case filterAttachmentDevice, filterAttachmentInstance, filterAttachmentStatus, filterAttachmentDOT:
		return volumeMatchesAttachmentFilter(v, f)
	default:
		return false
	}
}

// volumeMatchesAttachmentFilter matches the attachment.* filters, which all
// share the precondition that the volume must be attached, so an
// unattached volume matches none of them.
func volumeMatchesAttachmentFilter(v *computedriver.VolumeInfo, f awsquery.Filter) bool {
	if v.AttachedTo == "" {
		return false
	}

	switch f.Name {
	case filterAttachmentDevice:
		return ec2filter.Match(f.Values, v.Device)
	case filterAttachmentInstance:
		return ec2filter.Match(f.Values, v.AttachedTo)
	case filterAttachmentStatus:
		return ec2filter.Match(f.Values, "attached")
	case filterAttachmentDOT:
		return ec2filter.Match(f.Values, boolFilterValue(v.DeleteOnTermination))
	default:
		return false
	}
}

func (h *Handler) attachVolume(w http.ResponseWriter, r *http.Request) {
	volID := r.Form.Get("VolumeId")
	instID := r.Form.Get("InstanceId")
	device := r.Form.Get("Device")

	if err := h.compute.AttachVolume(r.Context(), volID, instID, device); err != nil {
		// The target instance not existing is InvalidInstanceID.NotFound, not
		// InvalidVolume.NotFound. The driver's shared NotFound code doesn't say
		// which resource is missing, so disambiguate on its clean message text
		// (no internal code prefix): AttachVolume's instance-lookup miss always
		// starts with "instance ", distinct from a volume-lookup miss.
		if cerrors.IsNotFound(err) && strings.HasPrefix(cerrors.Message(err), "instance ") {
			writeErr(w, cerrors.NewReason(cerrors.NotFound, codeInvalidInstanceID, cerrors.Message(err)))
			return
		}

		// A volume and the instance it attaches to must share an Availability
		// Zone; real EC2 answers InvalidVolume.ZoneMismatch for a cross-AZ attach.
		// Matched on the driver's clean message text (no internal code prefix):
		// "is in availability zone" appears only in this case.
		if cerrors.IsFailedPrecondition(err) && strings.Contains(err.Error(), "is in availability zone") {
			writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "InvalidVolume.ZoneMismatch", cerrors.Message(err)))
			return
		}

		// A volume already attached to an instance cannot be re-attached; real
		// EC2 answers VolumeInUse rather than the generic IncorrectState.
		if cerrors.IsFailedPrecondition(err) && strings.Contains(err.Error(), "is already attached to instance") {
			writeErr(w, cerrors.NewReason(cerrors.FailedPrecondition, "VolumeInUse", cerrors.Message(err)))
			return
		}

		// A volume can only attach to a running/stopped instance; attaching to a
		// terminated or pending instance is IncorrectInstanceState.
		if cerrors.IsFailedPrecondition(err) && strings.Contains(err.Error(), "can only attach to a running or stopped instance") {
			writeErr(w, cerrors.New(cerrors.FailedPrecondition, cerrors.Message(err)))
			return
		}

		writeVolumeErr(w, err)

		return
	}

	awsquery.WriteXMLResponse(w, attachVolumeResponseXML{
		Xmlns:      awsquery.Namespace,
		RequestID:  awsquery.RequestID,
		VolumeID:   volID,
		InstanceID: instID,
		Device:     device,
		Status:     "attaching",
	})
}

func (h *Handler) detachVolume(w http.ResponseWriter, r *http.Request) {
	volID := r.Form.Get("VolumeId")
	instID := r.Form.Get("InstanceId")
	device := r.Form.Get("Device")

	// Capture the real attachment before detaching so the response echoes the
	// actual instance/device the volume was detached from, not the caller's
	// (possibly empty or wrong) request values.
	respInst, respDev := instID, device

	if vols, derr := h.compute.DescribeVolumes(r.Context(), []string{volID}); derr == nil && len(vols) == 1 {
		respInst = vols[0].AttachedTo
		respDev = vols[0].Device
	}

	if err := h.compute.DetachVolume(r.Context(), volID, instID, device); err != nil {
		// The named instance/device did not match the volume's actual
		// attachment; real EC2 answers InvalidAttachment.NotFound. Matched on
		// the driver's clean message text: "is not attached to instance"
		// appears only in this case (distinct from the plain "is not
		// attached" DetachVolume uses when the volume isn't attached at all).
		if cerrors.IsNotFound(err) && strings.Contains(err.Error(), "is not attached to instance") {
			writeErr(w, cerrors.NewReason(cerrors.NotFound, "InvalidAttachment.NotFound", cerrors.Message(err)))
			return
		}

		writeVolumeErr(w, err)

		return
	}

	awsquery.WriteXMLResponse(w, detachVolumeResponseXML{
		Xmlns:      awsquery.Namespace,
		RequestID:  awsquery.RequestID,
		VolumeID:   volID,
		InstanceID: respInst,
		Device:     respDev,
		Status:     "detaching",
	})
}

// volumeModificationXML mirrors the AWS EC2 VolumeModification structure
// returned by ModifyVolume.
type volumeModificationXML struct {
	VolumeID           string `xml:"volumeId"`
	ModificationState  string `xml:"modificationState"`
	StartTime          string `xml:"startTime,omitempty"`
	Progress           int    `xml:"progress"`
	OriginalSize       int    `xml:"originalSize"`
	OriginalIops       int    `xml:"originalIops,omitempty"`
	OriginalThroughput int    `xml:"originalThroughput,omitempty"`
	OriginalVolumeType string `xml:"originalVolumeType"`
	TargetSize         int    `xml:"targetSize"`
	TargetIops         int    `xml:"targetIops,omitempty"`
	TargetThroughput   int    `xml:"targetThroughput,omitempty"`
	TargetVolumeType   string `xml:"targetVolumeType"`
}

type modifyVolumeResponseXML struct {
	XMLName            xml.Name              `xml:"ModifyVolumeResponse"`
	Xmlns              string                `xml:"xmlns,attr"`
	RequestID          string                `xml:"requestId"`
	VolumeModification volumeModificationXML `xml:"volumeModification"`
}

// modifyVolume handles Action=ModifyVolume. It is served by the AWS-only
// VolumeModifier capability; a compute driver that does not implement it
// reports Unimplemented.
func (h *Handler) modifyVolume(w http.ResponseWriter, r *http.Request) {
	modifier, ok := h.compute.(computedriver.VolumeModifier)
	if !ok {
		writeVolumeErr(w, cerrors.New(cerrors.Unimplemented, "ModifyVolume is not supported"))
		return
	}

	size, _ := strconv.Atoi(r.Form.Get("Size"))
	iops, _ := strconv.Atoi(r.Form.Get("Iops"))
	throughput, _ := strconv.Atoi(r.Form.Get("Throughput"))

	mod, err := modifier.ModifyVolume(r.Context(), computedriver.ModifyVolumeInput{
		VolumeID:   r.Form.Get("VolumeId"),
		Size:       size,
		IOPS:       iops,
		Throughput: throughput,
		VolumeType: r.Form.Get("VolumeType"),
	})
	if err != nil {
		writeVolumeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, modifyVolumeResponseXML{
		Xmlns:     awsquery.Namespace,
		RequestID: awsquery.RequestID,
		VolumeModification: volumeModificationXML{
			VolumeID:           mod.VolumeID,
			ModificationState:  mod.ModificationState,
			StartTime:          mod.StartTime,
			Progress:           mod.Progress,
			OriginalSize:       mod.OriginalSize,
			OriginalIops:       mod.OriginalIOPS,
			OriginalThroughput: mod.OriginalThroughput,
			OriginalVolumeType: mod.OriginalVolumeType,
			TargetSize:         mod.TargetSize,
			TargetIops:         mod.TargetIOPS,
			TargetThroughput:   mod.TargetThroughput,
			TargetVolumeType:   mod.TargetVolumeType,
		},
	})
}

func toVolumeXML(v *computedriver.VolumeInfo) volumeXML {
	state := v.State
	if state == "" {
		state = stateAvailable
	}

	x := volumeXML{
		VolumeID:         v.ID,
		Size:             v.Size,
		SnapshotID:       v.SnapshotID,
		Status:           state,
		VolumeType:       v.VolumeType,
		AvailabilityZone: v.AvailabilityZone,
		CreateTime:       v.CreatedAt,
		Iops:             v.IOPS,
		Throughput:       v.Throughput,
		Encrypted:        v.Encrypted,
		KmsKeyID:         v.KmsKeyID,
		Tags:             toTagItems(v.Tags),
	}

	if v.AttachedTo != "" {
		x.Attachments = []volumeAttachmentXML{{
			VolumeID:            v.ID,
			InstanceID:          v.AttachedTo,
			Device:              v.Device,
			Status:              "attached",
			AttachTime:          v.CreatedAt,
			DeleteOnTermination: v.DeleteOnTermination,
		}}
	}

	return x
}

func writeVolumeErr(w http.ResponseWriter, err error) {
	writeErrWithNotFound(w, err, "InvalidVolume.NotFound", "IncorrectState")
}

// isStorageTagFilter reports whether name is a tag-based filter (tag:<key> or
// tag-key) shared by volume/snapshot/image describes.
func isStorageTagFilter(name string) bool {
	return name == filterTagKey || strings.HasPrefix(name, "tag:")
}

// matchStorageTagFilter evaluates a tag:<key> or tag-key filter against a
// resource's tags. The second return reports whether the filter was a tag
// filter at all, so callers can fall through to resource-specific fields.
func matchStorageTagFilter(tags map[string]string, f awsquery.Filter) (matched, isTag bool) {
	switch {
	case strings.HasPrefix(f.Name, "tag:"):
		key := strings.TrimPrefix(f.Name, "tag:")
		v, ok := tags[key]

		return ok && ec2filter.MatchTag(f.Values, v), true
	case f.Name == filterTagKey:
		for k := range tags {
			if ec2filter.MatchTag(f.Values, k) {
				return true, true
			}
		}

		return false, true
	default:
		return false, false
	}
}

type volumeStatusItemXML struct {
	VolumeID         string `xml:"volumeId"`
	AvailabilityZone string `xml:"availabilityZone"`
	Status           string `xml:"volumeStatus>status"`
}

type describeVolumeStatusResponseXML struct {
	XMLName         xml.Name              `xml:"DescribeVolumeStatusResponse"`
	Xmlns           string                `xml:"xmlns,attr"`
	RequestID       string                `xml:"requestId"`
	VolumeStatusSet []volumeStatusItemXML `xml:"volumeStatusSet>item"`
}

// describeVolumeStatus reports per-volume health. The emulator has no failure
// modes, so every existing volume reports "ok".
func (h *Handler) describeVolumeStatus(w http.ResponseWriter, r *http.Request) {
	ids := awsquery.ListStrings(r.Form, "VolumeId")

	vols, err := h.compute.DescribeVolumes(r.Context(), ids)
	if err != nil {
		writeVolumeErr(w, err)
		return
	}

	out := make([]volumeStatusItemXML, 0, len(vols))
	for i := range vols {
		out = append(out, volumeStatusItemXML{
			VolumeID:         vols[i].ID,
			AvailabilityZone: vols[i].AvailabilityZone,
			Status:           "ok",
		})
	}

	awsquery.WriteXMLResponse(w, describeVolumeStatusResponseXML{
		Xmlns:           awsquery.Namespace,
		RequestID:       awsquery.RequestID,
		VolumeStatusSet: out,
	})
}
