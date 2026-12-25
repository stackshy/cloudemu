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

// ociRows are the OCI state round-trip rows (plan 6.1). An OCI-only server
// has no listener the cloudemu verbs use, so they skip cross-process-restore
// (modesWithoutCLI).
func ociRows() []servetest.Case {
	return []servetest.Case{
		{Name: "oci/vcn", Modes: modesWithoutCLI(), Create: ociVCNCreate, Read: ociVCNRead},
		{Name: "oci/compartment", Modes: modesWithoutCLI(), Create: ociCompartmentCreate, Read: ociCompartmentRead},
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
