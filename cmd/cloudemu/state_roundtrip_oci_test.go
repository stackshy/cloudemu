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

// ociRows are the OCI state round-trip rows (plan 6.1). They share the other
// leg's server with the Kubernetes rows, which also runs AWS, so the cloudemu
// snapshot verbs reach it and every mode runs. An OCI-only server still has
// no endpoint for them (H3); the Azure rows track that gap.
func ociRows() []servetest.Case {
	return []servetest.Case{
		{Name: "oci/vcn", Create: ociVCNCreate, Read: ociVCNRead, Want: ociVCNWant()},
		{Name: "oci/compartment", Create: ociCompartmentCreate, Read: ociCompartmentRead, Want: ociCompartmentWant()},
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
