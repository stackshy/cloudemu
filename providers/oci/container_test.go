package oci

import (
	"reflect"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// TestGuardContainersPerCloudOCI: Identity is the one service that says which
// compartments exist, and every service that keeps resources says what it holds
// in one, or a compartment is deleted under its resources. Operations keeps
// finished work requests, which outlive the compartment.
func TestGuardContainersPerCloudOCI(t *testing.T) {
	p := New()
	containers, holder := reflect.TypeFor[scope.Containers](), reflect.TypeFor[scope.Holder]()

	v := reflect.ValueOf(p).Elem()
	for i := range v.NumField() {
		f, field := v.Field(i), v.Type().Field(i)
		if _, stateful := field.Tag.Lookup("snapshot"); !stateful || field.Name == "Operations" {
			continue
		}

		if owner := f.Type().Implements(containers); owner != (field.Name == "Identity") {
			t.Errorf("Provider.%s holds compartment states: %v; only Identity does", field.Name, owner)
		}

		if !f.Type().Implements(holder) {
			t.Errorf("Provider.%s does not say what it holds in a compartment (scope.Holder)", field.Name)
		}
	}
}

// TestCompartmentWithAVCNStays: Identity asks the services New wires to it.
func TestCompartmentWithAVCNStays(t *testing.T) {
	p, ctx := New(), t.Context()

	c, err := p.Identity.CreateCompartment(ctx, iamdriver.OCICompartmentSpec{ParentID: config.DefaultTenancyOCID, Name: "net",
		Description: "d"})
	if err != nil {
		t.Fatal(err)
	}

	vcn, err := p.VCN.CreateVPC(scope.WithCompartment(ctx, c.ID), netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
	if err != nil {
		t.Fatal(err)
	}

	kept, err := p.Identity.DeleteCompartment(ctx, c.ID)
	if err != nil || kept.DeleteFailure == "" || kept.LifecycleState != string(scope.StateActive) {
		t.Fatalf("delete with a VCN inside = %+v, %v; want a failure and ACTIVE", kept, err)
	}

	if err := p.VCN.DeleteVPC(ctx, vcn.ID); err != nil {
		t.Fatal(err)
	}

	gone, err := p.Identity.DeleteCompartment(ctx, c.ID)
	if err != nil || gone.LifecycleState != string(scope.StateDeleted) {
		t.Errorf("delete after the VCN = %+v, %v; want DELETED", gone, err)
	}
}
