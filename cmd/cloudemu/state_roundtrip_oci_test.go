//go:build unix

package main

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/oracle/oci-go-sdk/v65/identity"
	ocimon "github.com/oracle/oci-go-sdk/v65/monitoring"
	"github.com/oracle/oci-go-sdk/v65/objectstorage"
	"github.com/oracle/oci-go-sdk/v65/workrequests"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// ociRows are the OCI state round-trip rows. Every mode runs,
// whether the rows share the other leg's server with the Kubernetes rows or
// run alone on an OCI-only server, where the cloudemu snapshot verbs reach the
// control plane over the OCI listener.
func ociRows() []servetest.Case {
	return []servetest.Case{
		{Name: "oci/vcn", Create: ociVCNCreate, Read: ociVCNRead, Want: ociVCNWant()},
		{Name: "oci/compartment", Create: ociCompartmentCreate, Read: ociCompartmentRead, Want: ociCompartmentWant()},
		{Name: "oci/identity/api-key", Create: ociAPIKeyCreate, Read: ociAPIKeyRead, Want: ociAPIKeyWant()},
		{
			Name: "oci/identity/compartment-deleting", Create: ociCompartmentDeleteCreate, Read: ociCompartmentDeleteRead,
			Want: ociCompartmentDeleteWant(),
		},
		{Name: "oci/work-request", Create: ociWorkRequestCreate, Read: ociWorkRequestRead, Want: ociWorkRequestWant()},
		{Name: "oci/objectstorage/bucket+object", Create: ociObjectStorageCreate, Read: ociObjectStorageRead, Want: ociObjectStorageWant()},
		{
			Name: "oci/objectstorage/multipart", Create: ociUploadCreate, Read: ociUploadRead, Check: ociUploadCheck,
			Want: ociUploadWant(),
		},
		{
			Name: "oci/compute/iscsi-attachment", Create: iscsiCreate, Read: iscsiRead, Check: iscsiCheck, Want: iscsiWant(),
		},
		{Name: "oci/monitoring/metrics", Create: ociMetricsCreate, Read: ociMetricsRead, Check: ociMetricsCheck, Want: ociMetricsWant()},
	}
}

func ociVCNCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c, err := ociNetwork(e.Inst)
	if err != nil {
		return nil, err
	}

	out, err := c.CreateVcn(ctx, core.CreateVcnRequest{
		CreateVcnDetails: core.CreateVcnDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), CidrBlock: common.String("10.90.0.0/16"),
			DisplayName: common.String("rt-vcn"), DnsLabel: common.String("rtvcn"),
			FreeformTags: map[string]string{"env": "prod"},
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"vcn": *out.Id}, nil
}

// ociVCNWant is what ociVCNCreate wrote, as ociVCNRead reports it.
func ociVCNWant() servetest.Observed {
	return servetest.Observed{
		"cidr":        "10.90.0.0/16",
		"compartment": "ocid1.tenancy.oc1..aaaaaaaacloudemulocaltenancy",
		"displayName": "rt-vcn",
		"dnsLabel":    "rtvcn",
		"tag.env":     "prod",
	}
}

func ociVCNRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, err := ociNetwork(e.Inst)
	if err != nil {
		return nil, err
	}

	out, err := c.GetVcn(ctx, core.GetVcnRequest{VcnId: common.String(r["vcn"]), RequestMetadata: ociNoRetry()})
	if err != nil {
		return nil, notFound(err)
	}

	v := out.Vcn
	obs := servetest.Observed{
		"id": deref(v.Id), "compartment": deref(v.CompartmentId), "cidr": deref(v.CidrBlock),
		"displayName": deref(v.DisplayName), "dnsLabel": deref(v.DnsLabel), "domain": deref(v.VcnDomainName),
		"state": string(v.LifecycleState), "created": v.TimeCreated.UTC().Format(time.RFC3339Nano),
		"defaultRouteTable": deref(v.DefaultRouteTableId), "defaultSecurityList": deref(v.DefaultSecurityListId),
		"defaultDhcpOptions": deref(v.DefaultDhcpOptionsId),
	}

	for k, val := range v.FreeformTags {
		obs["tag."+k] = val
	}

	return obs, nil
}

func ociCompartmentCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c, err := ociIdentity(e.Inst)
	if err != nil {
		return nil, err
	}

	out, err := c.CreateCompartment(ctx, identity.CreateCompartmentRequest{
		CreateCompartmentDetails: identity.CreateCompartmentDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), Name: common.String("rt-compartment"),
			Description: common.String("round trip compartment"), FreeformTags: map[string]string{"env": "prod"},
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"compartment": *out.Id}, nil
}

// ociCompartmentWant is what ociCompartmentCreate wrote, as ociCompartmentRead reports it.
func ociCompartmentWant() servetest.Observed {
	return servetest.Observed{
		"description": "round trip compartment",
		"name":        "rt-compartment",
		"parent":      "ocid1.tenancy.oc1..aaaaaaaacloudemulocaltenancy",
		"tag.env":     "prod",
	}
}

func ociCompartmentRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, err := ociIdentity(e.Inst)
	if err != nil {
		return nil, err
	}

	out, err := c.GetCompartment(ctx, identity.GetCompartmentRequest{
		CompartmentId: common.String(r["compartment"]), RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, notFound(err)
	}

	cp := out.Compartment
	obs := servetest.Observed{
		"id": deref(cp.Id), "parent": deref(cp.CompartmentId), "name": deref(cp.Name),
		"description": deref(cp.Description), "state": string(cp.LifecycleState),
		"created": cp.TimeCreated.UTC().Format(time.RFC3339Nano),
	}

	for k, val := range cp.FreeformTags {
		obs["tag."+k] = val
	}

	return obs, nil
}

const (
	osRowBucket = "rt-os-bucket"
	osRowObject = "kept/object.txt"
	osRowBody   = "object bytes kept across the round trip"
)

func ociObjectStorage(inst *servetest.Instance) (objectstorage.ObjectStorageClient, error) {
	cfg, err := ociProvider()
	if err != nil {
		return objectstorage.ObjectStorageClient{}, err
	}

	c, err := objectstorage.NewObjectStorageClientWithConfigurationProvider(cfg)
	c.Host = inst.URL[servetest.OCI]

	return c, err
}

// ociAPIKeyCreate uploads an API key for a new user.
func ociAPIKeyCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	userID, fp, _, err := ociUserWithAPIKey(ctx, e.Inst, "rt-api-key")

	return servetest.Ref{"user": userID, "fingerprint": fp}, err
}

func ociAPIKeyWant() servetest.Observed {
	return servetest.Observed{"keys": "1", "state": "ACTIVE", "sameKey": "true"}
}

func ociAPIKeyRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, err := ociIdentity(e.Inst)
	if err != nil {
		return nil, err
	}

	out, err := c.ListApiKeys(ctx, identity.ListApiKeysRequest{UserId: common.String(r["user"]), RequestMetadata: ociNoRetry()})
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{"keys": strconv.Itoa(len(out.Items))}

	for _, k := range out.Items {
		obs["state"], obs["value"] = string(k.LifecycleState), deref(k.KeyValue)
		obs["sameKey"] = strconv.FormatBool(deref(k.Fingerprint) == r["fingerprint"])
	}

	return obs, nil
}

// ociCompartmentDeleteCreate deletes an empty compartment, and one that holds a
// VCN, which stays.
func ociCompartmentDeleteCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c, err := ociIdentity(e.Inst)
	if err != nil {
		return nil, err
	}

	kept, _, err := ociCompartmentWithVCN(ctx, e.Inst, "rt-not-empty")
	if err != nil {
		return nil, err
	}

	empty, err := c.CreateCompartment(ctx, identity.CreateCompartmentRequest{
		CreateCompartmentDetails: identity.CreateCompartmentDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), Name: common.String("rt-empty"), Description: common.String("empty"),
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, err
	}

	for _, id := range []string{kept, *empty.Id} {
		req := identity.DeleteCompartmentRequest{CompartmentId: common.String(id), RequestMetadata: ociNoRetry()}
		if _, err := c.DeleteCompartment(ctx, req); err != nil {
			return nil, err
		}
	}

	return servetest.Ref{"kept": kept, "gone": *empty.Id}, nil
}

func ociCompartmentDeleteWant() servetest.Observed {
	return servetest.Observed{"kept.state": "ACTIVE", "kept.name": "rt-not-empty", "gone.state": "DELETED"}
}

func ociCompartmentDeleteRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, err := ociIdentity(e.Inst)
	if err != nil {
		return nil, err
	}

	obs := servetest.Observed{}

	for _, name := range []string{"kept", "gone"} {
		out, err := c.GetCompartment(ctx, identity.GetCompartmentRequest{
			CompartmentId: common.String(r[name]), RequestMetadata: ociNoRetry(),
		})
		if err != nil {
			return nil, notFound(err)
		}

		obs[name+".state"], obs[name+".name"] = string(out.LifecycleState), deref(out.Name)
	}

	return obs, nil
}

// ociWorkRequestCreate deletes a compartment, which OCI runs as a work request.
func ociWorkRequestCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c, err := ociIdentity(e.Inst)
	if err != nil {
		return nil, err
	}

	made, err := c.CreateCompartment(ctx, identity.CreateCompartmentRequest{
		CreateCompartmentDetails: identity.CreateCompartmentDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), Name: common.String("rt-work-request"),
			Description: common.String("deleted before the round trip"),
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, err
	}

	gone, err := c.DeleteCompartment(ctx, identity.DeleteCompartmentRequest{
		CompartmentId: made.Id, RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"workRequest": deref(gone.OpcWorkRequestId), "compartment": *made.Id}, nil
}

// ociWorkRequestWant is the finished delete, as ociWorkRequestRead reports it.
func ociWorkRequestWant() servetest.Observed {
	return servetest.Observed{
		"operation":  "DELETE_COMPARTMENT",
		"status":     "SUCCEEDED",
		"percent":    "100",
		"action":     "DELETED",
		"sameTarget": "true",
	}
}

func ociWorkRequestRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	cfg, err := sdkconfig.OCI()
	if err != nil {
		return nil, err
	}

	c, err := workrequests.NewWorkRequestClientWithConfigurationProvider(cfg)
	if err != nil {
		return nil, err
	}

	c.Host = e.Inst.URL[servetest.OCI]

	out, err := c.GetWorkRequest(ctx, workrequests.GetWorkRequestRequest{
		WorkRequestId: common.String(r["workRequest"]), RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, notFound(fmt.Errorf("work request %s: %w", r["workRequest"], err))
	}

	obs := servetest.Observed{
		"operation": deref(out.OperationType), "status": string(out.Status), "compartment": deref(out.CompartmentId),
		"percent":  strconv.FormatFloat(float64(*out.PercentComplete), 'f', -1, 32),
		"accepted": out.TimeAccepted.UTC().Format(time.RFC3339Nano),
	}

	if len(out.Resources) == 1 {
		obs["action"] = string(out.Resources[0].ActionType)
		obs["sameTarget"] = strconv.FormatBool(deref(out.Resources[0].Identifier) == r["compartment"])
	}

	return obs, nil
}

func ociObjectStorageCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c, err := ociObjectStorage(e.Inst)
	if err != nil {
		return nil, err
	}

	ns, err := c.GetNamespace(ctx, objectstorage.GetNamespaceRequest{RequestMetadata: ociNoRetry()})
	if err != nil {
		return nil, err
	}

	if _, err := c.CreateBucket(ctx, objectstorage.CreateBucketRequest{
		NamespaceName: ns.Value,
		CreateBucketDetails: objectstorage.CreateBucketDetails{
			Name: common.String(osRowBucket), CompartmentId: common.String(config.DefaultTenancyOCID),
			StorageTier: objectstorage.CreateBucketDetailsStorageTierStandard, Versioning: objectstorage.CreateBucketDetailsVersioningEnabled,
			FreeformTags: map[string]string{"env": "prod"},
		},
		RequestMetadata: ociNoRetry(),
	}); err != nil {
		return nil, err
	}

	if _, err := c.PutObject(ctx, objectstorage.PutObjectRequest{
		NamespaceName: ns.Value, BucketName: common.String(osRowBucket), ObjectName: common.String(osRowObject),
		PutObjectBody: io.NopCloser(strings.NewReader(osRowBody)), ContentLength: common.Int64(int64(len(osRowBody))),
		ContentType: common.String("text/plain"), OpcMeta: map[string]string{"owner": "rt"}, RequestMetadata: ociNoRetry(),
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"namespace": deref(ns.Value), "bucket": osRowBucket, "object": osRowObject}, nil
}

// ociObjectStorageWant is what ociObjectStorageCreate wrote, as
// ociObjectStorageRead reports it.
func ociObjectStorageWant() servetest.Observed {
	return servetest.Observed{
		"bucket.compartment": config.DefaultTenancyOCID,
		"bucket.name":        osRowBucket,
		"bucket.storageTier": "Standard",
		"bucket.tag.env":     "prod",
		"bucket.versioning":  "Enabled",
		"object.body":        osRowBody,
		"object.contentType": "text/plain",
		"object.meta.owner":  "rt",
		"object.size":        strconv.Itoa(len(osRowBody)),
	}
}

func ociObjectStorageRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, err := ociObjectStorage(e.Inst)
	if err != nil {
		return nil, err
	}

	b, err := c.GetBucket(ctx, objectstorage.GetBucketRequest{
		NamespaceName: common.String(r["namespace"]), BucketName: common.String(r["bucket"]), RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{
		"bucket.name": deref(b.Name), "bucket.compartment": deref(b.CompartmentId), "bucket.storageTier": string(b.StorageTier),
		"bucket.versioning": string(b.Versioning), "bucket.etag": deref(b.Etag),
		"bucket.created": b.TimeCreated.UTC().Format(time.RFC3339Nano),
	}

	for k, val := range b.FreeformTags {
		obs["bucket.tag."+k] = val
	}

	o, err := c.GetObject(ctx, objectstorage.GetObjectRequest{
		NamespaceName: common.String(r["namespace"]), BucketName: common.String(r["bucket"]),
		ObjectName: common.String(r["object"]), RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, notFound(err)
	}

	defer o.Content.Close()

	body, err := io.ReadAll(o.Content)
	if err != nil {
		return nil, err
	}

	obs["object.body"], obs["object.contentType"] = string(body), deref(o.ContentType)
	obs["object.size"], obs["object.etag"] = strconv.FormatInt(deref64(o.ContentLength), 10), deref(o.ETag)
	obs["object.md5"], obs["object.versionId"] = deref(o.ContentMd5), deref(o.VersionId)

	for k, val := range o.OpcMeta {
		obs["object.meta."+k] = val
	}

	return obs, nil
}

const (
	iscsiRowAD    = "cloudemu:US-ASHBURN-1-AD-1"
	iscsiRowShape = "VM.Standard.E4.Flex"
)

// ociCompute returns the compute and block volume clients of inst.
func ociCompute(inst *servetest.Instance) (c core.ComputeClient, v core.BlockstorageClient, err error) {
	cfg, err := sdkconfig.OCI()
	if err != nil {
		return c, v, err
	}

	if c, err = core.NewComputeClientWithConfigurationProvider(cfg); err != nil {
		return c, v, err
	}

	v, err = core.NewBlockstorageClientWithConfigurationProvider(cfg)
	c.Host, v.Host = inst.URL[servetest.OCI], inst.URL[servetest.OCI]

	return c, v, err
}

// iscsiCreate launches an instance and attaches a volume to it over iSCSI.
func iscsiCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	n, err := ociNetwork(e.Inst)
	if err != nil {
		return nil, err
	}

	tenancy := common.String(config.DefaultTenancyOCID)

	vcn, err := n.CreateVcn(ctx, core.CreateVcnRequest{
		CreateVcnDetails: core.CreateVcnDetails{CompartmentId: tenancy, CidrBlock: common.String("10.94.0.0/16")},
		RequestMetadata:  ociNoRetry(),
	})
	if err != nil {
		return nil, err
	}

	subnet, err := n.CreateSubnet(ctx, core.CreateSubnetRequest{
		CreateSubnetDetails: core.CreateSubnetDetails{CompartmentId: tenancy, VcnId: vcn.Id, CidrBlock: common.String("10.94.1.0/24")},
		RequestMetadata:     ociNoRetry(),
	})
	if err != nil {
		return nil, err
	}

	c, _, err := ociCompute(e.Inst)
	if err != nil {
		return nil, err
	}

	images, err := c.ListImages(ctx, core.ListImagesRequest{CompartmentId: tenancy, RequestMetadata: ociNoRetry()})
	if err != nil {
		return nil, err
	}

	vm, err := c.LaunchInstance(ctx, core.LaunchInstanceRequest{
		LaunchInstanceDetails: core.LaunchInstanceDetails{
			CompartmentId: tenancy, AvailabilityDomain: common.String(iscsiRowAD), DisplayName: common.String("rt-iscsi-vm"),
			Shape:             common.String(iscsiRowShape),
			ShapeConfig:       &core.LaunchInstanceShapeConfigDetails{Ocpus: common.Float32(1), MemoryInGBs: common.Float32(16)},
			SourceDetails:     core.InstanceSourceViaImageDetails{ImageId: images.Items[0].Id},
			CreateVnicDetails: &core.CreateVnicDetails{SubnetId: subnet.Id},
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, err
	}

	att, err := iscsiAttach(ctx, e.Inst, *vm.Id, "rt-iscsi-1")
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"vm": *vm.Id, "attachment": deref(att.Id)}, nil
}

// iscsiAttach creates a volume and attaches it to instance vm over iSCSI.
func iscsiAttach(ctx context.Context, inst *servetest.Instance, vm, name string) (*core.IScsiVolumeAttachment, error) {
	c, v, err := ociCompute(inst)
	if err != nil {
		return nil, err
	}

	vol, err := v.CreateVolume(ctx, core.CreateVolumeRequest{
		CreateVolumeDetails: core.CreateVolumeDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), AvailabilityDomain: common.String(iscsiRowAD),
			DisplayName: common.String(name), SizeInGBs: common.Int64(50),
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, err
	}

	out, err := c.AttachVolume(ctx, core.AttachVolumeRequest{
		AttachVolumeDetails: core.AttachIScsiVolumeDetails{
			InstanceId: common.String(vm), VolumeId: vol.Id, DisplayName: common.String(name),
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, err
	}

	att, ok := out.VolumeAttachment.(core.IScsiVolumeAttachment)
	if !ok {
		return nil, fmt.Errorf("%w: attachment is a %T, want an iSCSI one", errMismatch, out.VolumeAttachment)
	}

	return &att, nil
}

// iscsiWant is what iscsiCreate wrote, as iscsiRead reports it.
func iscsiWant() servetest.Observed {
	return servetest.Observed{
		"displayName": "rt-iscsi-1", "port": "3260", "state": "ATTACHED", "vm.name": "rt-iscsi-vm", "vm.shape": iscsiRowShape,
	}
}

func iscsiRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, _, err := ociCompute(e.Inst)
	if err != nil {
		return nil, err
	}

	vm, err := c.GetInstance(ctx, core.GetInstanceRequest{InstanceId: common.String(r["vm"]), RequestMetadata: ociNoRetry()})
	if err != nil {
		return nil, notFound(err)
	}

	out, err := c.GetVolumeAttachment(ctx, core.GetVolumeAttachmentRequest{
		VolumeAttachmentId: common.String(r["attachment"]), RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, notFound(err)
	}

	att, ok := out.VolumeAttachment.(core.IScsiVolumeAttachment)
	if !ok {
		return nil, fmt.Errorf("%w: attachment is a %T, want an iSCSI one", errMismatch, out.VolumeAttachment)
	}

	return servetest.Observed{
		"vm.name": deref(vm.DisplayName), "vm.shape": deref(vm.Shape), "vm.state": string(vm.LifecycleState),
		"displayName": deref(att.DisplayName), "state": string(att.LifecycleState), "volume": deref(att.VolumeId),
		"portal": deref(att.Ipv4), "iqn": deref(att.Iqn), "port": strconv.Itoa(*att.Port),
	}, nil
}

// iscsiCheck attaches another volume after the round trip: the guest logs in
// to a portal of its own.
func iscsiCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	first, err := iscsiRead(ctx, e, r)
	if err != nil {
		return err
	}

	next, err := iscsiAttach(ctx, e.Inst, r["vm"], "rt-iscsi-2")
	if err != nil {
		return err
	}

	if deref(next.Ipv4) == first["portal"] {
		return fmt.Errorf("%w: both attachments have the same portal %s", errMismatch, first["portal"])
	}

	return nil
}

const (
	ociUploadBucket = "rt-multipart"
	ociUploadObject = "big/object.bin"
	ociUploadPart   = "the one part sent before the round trip"
)

// ociUploadCreate starts a multipart upload and sends one part.
func ociUploadCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c, err := ociObjectStorage(e.Inst)
	if err != nil {
		return nil, err
	}

	ns, err := c.GetNamespace(ctx, objectstorage.GetNamespaceRequest{RequestMetadata: ociNoRetry()})
	if err != nil {
		return nil, err
	}

	if _, err := c.CreateBucket(ctx, objectstorage.CreateBucketRequest{
		NamespaceName: ns.Value,
		CreateBucketDetails: objectstorage.CreateBucketDetails{
			Name: common.String(ociUploadBucket), CompartmentId: common.String(config.DefaultTenancyOCID),
		},
		RequestMetadata: ociNoRetry(),
	}); err != nil {
		return nil, err
	}

	up, err := c.CreateMultipartUpload(ctx, objectstorage.CreateMultipartUploadRequest{
		NamespaceName: ns.Value, BucketName: common.String(ociUploadBucket),
		CreateMultipartUploadDetails: objectstorage.CreateMultipartUploadDetails{
			Object: common.String(ociUploadObject), ContentType: common.String("text/plain"), Metadata: map[string]string{"opc-meta-owner": "rt"},
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, err
	}

	part, err := c.UploadPart(ctx, objectstorage.UploadPartRequest{
		NamespaceName: ns.Value, BucketName: common.String(ociUploadBucket), ObjectName: common.String(ociUploadObject),
		UploadId: up.UploadId, UploadPartNum: common.Int(1), ContentLength: common.Int64(int64(len(ociUploadPart))),
		UploadPartBody: io.NopCloser(strings.NewReader(ociUploadPart)), RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"namespace": deref(ns.Value), "upload": deref(up.UploadId), "etag": deref(part.ETag)}, nil
}

// ociUploadWant is what ociUploadCreate wrote, as ociUploadRead reports it.
func ociUploadWant() servetest.Observed {
	return servetest.Observed{"part.1.size": strconv.Itoa(len(ociUploadPart))}
}

func ociUploadRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, err := ociObjectStorage(e.Inst)
	if err != nil {
		return nil, err
	}

	parts, err := c.ListMultipartUploadParts(ctx, objectstorage.ListMultipartUploadPartsRequest{
		NamespaceName: common.String(r["namespace"]), BucketName: common.String(ociUploadBucket),
		ObjectName: common.String(ociUploadObject), UploadId: common.String(r["upload"]), RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	for _, p := range parts.Items {
		pre := fmt.Sprintf("part.%d.", *p.PartNumber)
		obs[pre+"etag"], obs[pre+"size"] = deref(p.Etag), strconv.FormatInt(*p.Size, 10)
	}

	return obs, nil
}

// ociUploadCheck commits the upload and reads the object, which has the
// content type given when the upload started.
func ociUploadCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	c, err := ociObjectStorage(e.Inst)
	if err != nil {
		return err
	}

	ns, b, o := common.String(r["namespace"]), common.String(ociUploadBucket), common.String(ociUploadObject)

	if _, err := c.CommitMultipartUpload(ctx, objectstorage.CommitMultipartUploadRequest{
		NamespaceName: ns, BucketName: b, ObjectName: o, UploadId: common.String(r["upload"]),
		CommitMultipartUploadDetails: objectstorage.CommitMultipartUploadDetails{
			PartsToCommit: []objectstorage.CommitMultipartUploadPartDetails{{PartNum: common.Int(1), Etag: common.String(r["etag"])}},
		},
		RequestMetadata: ociNoRetry(),
	}); err != nil {
		return err
	}

	out, err := c.GetObject(ctx, objectstorage.GetObjectRequest{NamespaceName: ns, BucketName: b, ObjectName: o, RequestMetadata: ociNoRetry()})
	if err != nil {
		return err
	}
	defer out.Content.Close()

	body, err := io.ReadAll(out.Content)
	if err != nil {
		return err
	}

	if string(body) != ociUploadPart || deref(out.ContentType) != "text/plain" {
		return fmt.Errorf("%w: object %q type %q, want %q text/plain", errMismatch, body, deref(out.ContentType), ociUploadPart)
	}

	return nil
}

// ociMetricsAlarm is the alarm of the metrics row.
const ociMetricsAlarm = "rt-latency"

// ociMetricsCreate posts three datapoints that breach an alarm.
func ociMetricsCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c, err := ociMonitoring(e.Inst)
	if err != nil {
		return nil, err
	}

	if err := ociCreateAlarm(ctx, &c, ociMetricsAlarm, ""); err != nil {
		return nil, err
	}

	return servetest.Ref{"alarm": ociMetricsAlarm}, ociPostMetric(ctx, e.Inst, 90, 100, 110)
}

// ociMetricsWant is what ociMetricsCreate wrote, as ociMetricsRead reports it.
func ociMetricsWant() servetest.Observed {
	return servetest.Observed{
		"alarm": string(ocimon.AlarmStatusSummaryStatusFiring), "count": "3", "sum": "300", "host": "web-1", "resourceGroup": ociMetricGroup,
	}
}

func ociMetricsRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, err := ociMonitoring(e.Inst)
	if err != nil {
		return nil, err
	}

	obs := servetest.Observed{}

	for _, fn := range []string{"count", "sum"} {
		if err := ociMetricTotal(ctx, &c, fn, obs); err != nil {
			return nil, err
		}
	}

	status, err := ociAlarmStatus(ctx, &c, r["alarm"])
	if err != nil {
		return nil, err
	}

	obs["alarm"] = string(status)

	return obs, nil
}

// ociMetricTotal reduces the last day of the rows' metric to one value with fn.
func ociMetricTotal(ctx context.Context, c *ocimon.MonitoringClient, fn string, obs servetest.Observed) error {
	now := time.Now().UTC()

	out, err := c.SummarizeMetricsData(ctx, ocimon.SummarizeMetricsDataRequest{
		CompartmentId: common.String(config.DefaultTenancyOCID),
		SummarizeMetricsDataDetails: ocimon.SummarizeMetricsDataDetails{
			Namespace: common.String(ociMetricNamespace), ResourceGroup: common.String(ociMetricGroup),
			Query:     common.String(ociMetricName + "[24h]." + fn + "()"),
			StartTime: &common.SDKTime{Time: now.Add(-23 * time.Hour)}, EndTime: &common.SDKTime{Time: now.Add(time.Minute)},
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return notFound(err)
	}

	if len(out.Items) == 0 {
		return fmt.Errorf("metric %s: %w", ociMetricName, servetest.ErrNotFound)
	}

	series := &out.Items[0]
	if len(out.Items) != 1 || len(series.AggregatedDatapoints) != 1 {
		return fmt.Errorf("%w: %d series with %d datapoints, want one of each", errMismatch, len(out.Items), len(series.AggregatedDatapoints))
	}

	obs[fn] = strconv.FormatFloat(*series.AggregatedDatapoints[0].Value, 'g', -1, 64)
	obs["host"] = series.Dimensions["host"]
	obs["resourceGroup"] = deref(series.ResourceGroup)

	return nil
}

// ociMetricsCheck posts once more: the restored series goes on.
func ociMetricsCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	before, err := ociMetricsRead(ctx, e, r)
	if err != nil {
		return err
	}

	if err := ociPostMetric(ctx, e.Inst, 120); err != nil {
		return err
	}

	after, err := ociMetricsRead(ctx, e, r)
	if err != nil {
		return err
	}

	if before["sum"] != "300" || after["sum"] != "420" {
		return fmt.Errorf("%w: the sum is %q before one more datapoint and %q after it", errMismatch, before["sum"], after["sum"])
	}

	return nil
}
