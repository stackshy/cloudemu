package scope

import (
	"context"
	"testing"
)

// TestWithProjectKeepsRegion: every With* setter edits one field of the one
// carrier and keeps the rest, whatever order the server stamps them in.
func TestWithProjectKeepsRegion(t *testing.T) {
	ctx := WithRegion(context.Background(), "eu-west-1")
	ctx = WithProject(ctx, "p-a")
	ctx = WithAccount(ctx, "acct")
	ctx = WithCluster(ctx, "c1")
	ctx = WithCompartment(ctx, "ocid1.compartment.oc1..a")

	want := Request{Account: "acct", Region: "eu-west-1", Project: "p-a", Cluster: "c1"}
	want.Scope.Compartment = "ocid1.compartment.oc1..a"

	if got, ok := FromContext(ctx); !ok || got != want {
		t.Fatalf("FromContext = %+v %v, want %+v", got, ok, want)
	}

	ctx = WithRegion(WithProject(context.Background(), "p-b"), "us-east-2")
	if got := ProjectOr(ctx, "def"); got != "p-b" {
		t.Errorf("ProjectOr after WithRegion = %q, want p-b", got)
	}

	if got := RegionOr(ctx, "us-east-1"); got != "us-east-2" {
		t.Errorf("RegionOr = %q, want us-east-2", got)
	}
}

func TestWithRequestReplacesCarrier(t *testing.T) {
	ctx := WithProject(context.Background(), "p-a")

	req, _ := FromContext(ctx)
	req.Scope = Scope{Compartment: "ocid1.compartment.oc1..x"}
	req.Region = "eu-west-1"
	ctx = WithRequest(ctx, req)

	got, _ := FromContext(ctx)
	if got.Project != "p-a" || got.Region != "eu-west-1" || got.Scope.Compartment != "ocid1.compartment.oc1..x" {
		t.Fatalf("FromContext = %+v", got)
	}

	if _, ok := FromContext(context.Background()); ok {
		t.Fatal("FromContext on a bare context reported a Request")
	}
}

func TestWithProjectIgnoresWildcards(t *testing.T) {
	for _, p := range []string{"", "_", "-"} {
		ctx := WithProject(context.Background(), p)
		if _, ok := FromContext(ctx); ok {
			t.Errorf("WithProject(%q) stored a Request", p)
		}

		if got := ProjectOr(ctx, "def"); got != "def" {
			t.Errorf("ProjectOr after WithProject(%q) = %q, want def", p, got)
		}
	}

	ctx := WithProject(WithProject(context.Background(), "p-b"), "-")
	if got := ProjectOr(ctx, "def"); got != "p-b" {
		t.Errorf("ProjectOr = %q, want p-b", got)
	}
}

func TestEmptyValuesNotStored(t *testing.T) {
	ctx := context.Background()
	for name, stamped := range map[string]context.Context{
		"region":       WithRegion(ctx, ""),
		"account":      WithAccount(ctx, ""),
		"cluster":      WithCluster(ctx, ""),
		"subscription": WithSubscription(ctx, ""),
	} {
		if _, ok := FromContext(stamped); ok {
			t.Errorf("empty %s stored a Request", name)
		}
	}

	if got := RegionOr(ctx, "us-east-1"); got != "us-east-1" {
		t.Errorf("RegionOr = %q, want the fallback", got)
	}
}

func TestAllProjects(t *testing.T) {
	ctx := WithProject(context.Background(), "p-a")
	if IsAllProjects(ctx) {
		t.Fatal("stamped ctx reported AllProjects")
	}

	all := AllProjects(ctx)
	if !IsAllProjects(all) {
		t.Fatal("AllProjects not reported")
	}

	if got := ProjectOr(all, "def"); got != "p-a" {
		t.Errorf("AllProjects dropped the project: ProjectOr = %q", got)
	}

	if !IsAllProjects(WithRegion(all, "eu-west-1")) {
		t.Error("WithRegion dropped AllProjects")
	}
}

// TestCompartmentOr: the compartment on the context wins, and an empty one is
// never stored.
func TestCompartmentOr(t *testing.T) {
	if got := CompartmentOr(context.Background(), "def"); got != "def" {
		t.Errorf("CompartmentOr without a compartment = %q, want def", got)
	}

	ctx := WithCompartment(context.Background(), "mine")
	if got := CompartmentOr(WithCompartment(ctx, ""), "def"); got != "mine" {
		t.Errorf("CompartmentOr after an empty WithCompartment = %q, want mine", got)
	}
}

func TestSubscriptionOr(t *testing.T) {
	ctx := context.Background()
	if got := SubscriptionOr(ctx, "def"); got != "def" {
		t.Errorf("SubscriptionOr = %q, want the fallback", got)
	}

	ctx = WithRegion(WithSubscription(ctx, "sub-1"), "westus")
	if got := SubscriptionOr(ctx, "def"); got != "sub-1" {
		t.Errorf("SubscriptionOr = %q, want sub-1", got)
	}
}
