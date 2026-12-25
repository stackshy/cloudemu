//go:build unix

package main

import (
	"context"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/oracle/oci-go-sdk/v65/identity"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// ociRows are the OCI state round-trip rows (plan 6.1). They leave out
// cross-process-restore: on a server that runs only OCI, `cloudemu snapshot
// save` exits "no plain-HTTP endpoint available (start the aws or gcp
// provider)", because the verbs pick their admin endpoint from
// endpointOrder (cmd/cloudemu/lifecycle.go:45), which has no oci. The issue
// test for that fix adds the mode back.
func ociRows() []servetest.Case {
	return []servetest.Case{
		{Name: "oci/vcn", Modes: ociModes(), Create: ociVCNCreate, Read: ociVCNRead},
		{Name: "oci/compartment", Modes: ociModes(), Create: ociCompartmentCreate, Read: ociCompartmentRead},
	}
}

func ociModes() []servetest.Mode {
	return []servetest.Mode{
		servetest.ModeAdminRestore, servetest.ModeRewind, servetest.ModeGraceful, servetest.ModeCrash, servetest.ModeVolume,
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
