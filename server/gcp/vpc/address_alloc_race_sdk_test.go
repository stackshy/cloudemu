package vpc_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	computev1 "google.golang.org/api/compute/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// leaseRaceRounds is how often each race runs. Without the fix every one of them
// fails within the first dozen rounds or so.
const leaseRaceRounds = 100

// newRaceEnv serves networking, compute and load balancing, with a custom mode
// network net and subnetworks sub-a (10.40.0.0/20) and sub-b (10.41.0.0/20).
func newRaceEnv(t *testing.T) *computev1.Service {
	t.Helper()

	ctx := context.Background()
	p := cloudemu.NewGCP(config.WithGCPProjects(testProject))

	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Networking: p.VPC, Compute: p.GCE, LB: p.LB, Operations: p.Operations}))
	t.Cleanup(ts.Close)

	svc, err := computev1.NewService(ctx,
		option.WithEndpoint(ts.URL+"/compute/v1/"), option.WithoutAuthentication(), option.WithHTTPClient(ts.Client()))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Networks.Insert(testProject, &computev1.Network{
		Name: "net", ForceSendFields: []string{"AutoCreateSubnetworks"},
	}).Context(ctx).Do(); err != nil {
		t.Fatal(err)
	}

	for name, cidr := range map[string]string{"sub-a": "10.40.0.0/20", "sub-b": "10.41.0.0/20"} {
		if _, err := svc.Subnetworks.Insert(testProject, testRegion, &computev1.Subnetwork{
			Name: name, Network: "global/networks/net", IpCidrRange: cidr,
		}).Context(ctx).Do(); err != nil {
			t.Fatal(err)
		}
	}

	return svc
}

func subnetRef(name string) string { return "regions/" + testRegion + "/subnetworks/" + name }

// twice runs call from two goroutines at once and returns their errors.
func twice(call func() error) [2]error {
	var (
		errs  [2]error
		wg    sync.WaitGroup
		start = make(chan struct{})
	)

	for i := range errs {
		wg.Add(1)

		go func() {
			defer wg.Done()

			<-start

			errs[i] = call()
		}()
	}

	close(start)
	wg.Wait()

	return errs
}

func wantOneConflict(t *testing.T, what string, errs [2]error) {
	t.Helper()

	var gerr *googleapi.Error
	if err := errors.Join(errs[0], errs[1]); (errs[0] == nil) == (errs[1] == nil) || !errors.As(err, &gerr) || gerr.Code != http.StatusConflict {
		t.Fatalf("%s: %v and %v, want one success and one 409", what, errs[0], errs[1])
	}
}

func deleteSubnets(t *testing.T, svc *computev1.Service, names ...string) {
	t.Helper()

	for _, name := range names {
		if _, err := svc.Subnetworks.Delete(testProject, testRegion, name).Do(); err != nil {
			t.Errorf("delete %s with nothing left in it: %v", name, err)
		}
	}
}

// TestSDKSameRuleInsertedTwice races two inserts of one internal forwarding
// rule. One answers 409, and after the rule is deleted nothing holds the
// subnetwork.
func TestSDKSameRuleInsertedTwice(t *testing.T) {
	svc := newRaceEnv(t)

	for i := range leaseRaceRounds {
		name := fmt.Sprintf("fr%d", i)

		wantOneConflict(t, "two inserts of rule "+name, twice(func() error {
			_, err := svc.ForwardingRules.Insert(testProject, testRegion, &computev1.ForwardingRule{
				Name: name, LoadBalancingScheme: "INTERNAL", IPProtocol: "TCP", Ports: []string{"80"},
				Network: "global/networks/net", Subnetwork: subnetRef("sub-a"),
			}).Do()

			return err
		}))

		if _, err := svc.ForwardingRules.Delete(testProject, testRegion, name).Do(); err != nil {
			t.Fatal(err)
		}
	}

	deleteSubnets(t, svc, "sub-a")
}

// TestSDKSameAddressInsertedTwice races two inserts of one internal address.
// One answers 409, and no other address gets the IP of the one that exists.
func TestSDKSameAddressInsertedTwice(t *testing.T) {
	svc := newRaceEnv(t)

	for i := range leaseRaceRounds {
		insert := func(name string) error {
			_, err := svc.Addresses.Insert(testProject, testRegion, &computev1.Address{
				Name: name, AddressType: "INTERNAL", Subnetwork: subnetRef("sub-a"), Address: fmt.Sprintf("10.40.1.%d", i+1),
			}).Do()

			return err
		}

		name := fmt.Sprintf("a%d", i)

		wantOneConflict(t, "two inserts of address "+name, twice(func() error { return insert(name) }))
		wantStatus(t, "another address on the IP of "+name, insert("other"), http.StatusBadRequest)
	}
}

// TestSDKNICMovedTwice races two moves of one stopped VM's interface. Once the
// VM is deleted nothing holds either subnetwork.
func TestSDKNICMovedTwice(t *testing.T) {
	svc := newRaceEnv(t)

	for i := range leaseRaceRounds {
		name := fmt.Sprintf("vm%d", i)

		if _, err := svc.Instances.Insert(testProject, zoneInRegion, &computev1.Instance{
			Name: name, MachineType: "zones/" + zoneInRegion + "/machineTypes/e2-small",
			NetworkInterfaces: []*computev1.NetworkInterface{{Subnetwork: subnetRef("sub-a")}},
		}).Do(); err != nil {
			t.Fatal(err)
		}

		if _, err := svc.Instances.Stop(testProject, zoneInRegion, name).Do(); err != nil {
			t.Fatal(err)
		}

		vm, err := svc.Instances.Get(testProject, zoneInRegion, name).Do()
		if err != nil {
			t.Fatal(err)
		}

		errs := twice(func() error {
			_, err := svc.Instances.UpdateNetworkInterface(testProject, zoneInRegion, name, "nic0", &computev1.NetworkInterface{
				Subnetwork: subnetRef("sub-b"), Fingerprint: vm.NetworkInterfaces[0].Fingerprint,
			}).Do()

			return err
		})
		if errs[0] != nil && errs[1] != nil {
			t.Fatalf("both moves failed: %v, %v", errs[0], errs[1])
		}

		if _, err := svc.Instances.Delete(testProject, zoneInRegion, name).Do(); err != nil {
			t.Fatal(err)
		}
	}

	deleteSubnets(t, svc, "sub-a", "sub-b")
}

// TestSDKRefusedNetworkDeleteKeepsSubnets deletes an auto mode network while an
// internal forwarding rule uses one of its subnetworks. The delete answers 400
// naming the rule and removes nothing. Once the rule is gone the network goes
// with all of its subnetworks.
func TestSDKRefusedNetworkDeleteKeepsSubnets(t *testing.T) {
	svc := newRaceEnv(t)

	const region = "us-west1"

	if _, err := svc.Networks.Insert(testProject, &computev1.Network{Name: "auto", AutoCreateSubnetworks: true}).Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.ForwardingRules.Insert(testProject, region, &computev1.ForwardingRule{
		Name: "fr", LoadBalancingScheme: "INTERNAL", IPProtocol: "TCP", Ports: []string{"80"}, Network: "global/networks/auto",
	}).Do(); err != nil {
		t.Fatal(err)
	}

	before, err := svc.Networks.Get(testProject, "auto").Do()
	if err != nil {
		t.Fatal(err)
	}

	_, err = svc.Networks.Delete(testProject, "auto").Do()
	wantStatus(t, "delete a network whose subnetwork is in use", err, http.StatusBadRequest)

	if want := "/regions/" + region + "/forwardingRules/fr'"; !strings.Contains(err.Error(), want) {
		t.Errorf("error %q does not name %s", err, want)
	}

	after, err := svc.Networks.Get(testProject, "auto").Do()
	if err != nil {
		t.Fatal(err)
	}

	if len(after.Subnetworks) != len(before.Subnetworks) {
		t.Fatalf("a refused delete left %d of %d subnetworks", len(after.Subnetworks), len(before.Subnetworks))
	}

	if _, err := svc.ForwardingRules.Delete(testProject, region, "fr").Do(); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Networks.Delete(testProject, "auto").Do(); err != nil {
		t.Fatal(err)
	}

	_, err = svc.Subnetworks.Get(testProject, region, "auto").Do()
	wantStatus(t, "subnetwork of a deleted network", err, http.StatusNotFound)
}
