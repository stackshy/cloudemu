package vpc_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	computev1 "google.golang.org/api/compute/v1"
	"google.golang.org/api/googleapi"
)

func insertAddress(svc *computev1.Service, name, subnet, ip string) error {
	_, err := svc.Addresses.Insert(testProject, testRegion, &computev1.Address{
		Name: name, AddressType: "INTERNAL", Subnetwork: subnetRef(subnet), Address: ip,
	}).Do()

	return err
}

func insertVM(svc *computev1.Service, name, subnet, ip string) error {
	_, err := svc.Instances.Insert(testProject, zoneInRegion, &computev1.Instance{
		Name: name, MachineType: "zones/" + zoneInRegion + "/machineTypes/e2-small",
		NetworkInterfaces: []*computev1.NetworkInterface{{Subnetwork: subnetRef(subnet), NetworkIP: ip}},
	}).Do()

	return err
}

func vmIP(t *testing.T, svc *computev1.Service, name string) string {
	t.Helper()

	vm, err := svc.Instances.Get(testProject, zoneInRegion, name).Do()
	if err != nil {
		t.Fatal(err)
	}

	return vm.NetworkInterfaces[0].NetworkIP
}

// TestSDKInstanceIPByAddressReference creates VMs, and moves one, with
// networkIP naming a reserved address instead of an IP. gcloud compute instances
// create --private-network-ip NAME sends the address URL. The VM gets the IP
// of the address, which reads IN_USE.
func TestSDKInstanceIPByAddressReference(t *testing.T) {
	svc := newRaceEnv(t)
	path := "projects/" + testProject + "/regions/" + testRegion + "/addresses/"

	for i, prefix := range []string{
		"https://www.googleapis.com/compute/v1/" + path, svc.BasePath + path, path, "regions/" + testRegion + "/addresses/",
	} {
		name, ip := fmt.Sprintf("ip%d", i), fmt.Sprintf("10.40.0.%d", 60+i)

		if err := insertAddress(svc, name, "sub-a", ip); err != nil {
			t.Fatal(err)
		}

		if err := insertVM(svc, "vm-"+name, "sub-a", prefix+name); err != nil {
			t.Errorf("networkIP %s: %v", prefix+name, err)
			continue
		}

		if got := vmIP(t, svc, "vm-"+name); got != ip {
			t.Errorf("networkIP %s: VM has %s, want %s", prefix+name, got, ip)
		}

		if a, err := svc.Addresses.Get(testProject, testRegion, name).Do(); err != nil || a.Status != "IN_USE" || len(a.Users) != 1 {
			t.Errorf("address %s: status %s users %v err %v, want IN_USE by the VM", name, a.Status, a.Users, err)
		}
	}

	wantStatus(t, "networkIP of no address", insertVM(svc, "bad", "sub-a", path+"nope"), http.StatusNotFound)

	if err := insertAddress(svc, "moved", "sub-b", "10.41.0.70"); err != nil {
		t.Fatal(err)
	}

	if err := insertVM(svc, "vm-move", "sub-a", ""); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Instances.Stop(testProject, zoneInRegion, "vm-move").Do(); err != nil {
		t.Fatal(err)
	}

	vm, err := svc.Instances.Get(testProject, zoneInRegion, "vm-move").Do()
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Instances.UpdateNetworkInterface(testProject, zoneInRegion, "vm-move", "nic0", &computev1.NetworkInterface{
		Subnetwork: subnetRef("sub-b"), NetworkIP: path + "moved", Fingerprint: vm.NetworkInterfaces[0].Fingerprint,
	}).Do(); err != nil {
		t.Fatalf("move to the IP of a reserved address: %v", err)
	}

	if got := vmIP(t, svc, "vm-move"); got != "10.41.0.70" {
		t.Fatalf("moved VM has %s, want 10.41.0.70", got)
	}
}

// TestSDKFullSubnetIsExhausted fills a /29 and then creates one more VM,
// address and internal rule in it. Each answers 400 IP_SPACE_EXHAUSTED.
func TestSDKFullSubnetIsExhausted(t *testing.T) {
	svc := newRaceEnv(t)

	if _, err := svc.Subnetworks.Insert(testProject, testRegion, &computev1.Subnetwork{
		Name: "tiny", Network: "global/networks/net", IpCidrRange: "10.42.0.0/29",
	}).Do(); err != nil {
		t.Fatal(err)
	}

	for i := range 4 {
		if err := insertAddress(svc, fmt.Sprintf("fill%d", i), "tiny", ""); err != nil {
			t.Fatal(err)
		}
	}

	_, ruleErr := svc.ForwardingRules.Insert(testProject, testRegion, &computev1.ForwardingRule{
		Name: "fr", LoadBalancingScheme: "INTERNAL", IPProtocol: "TCP", Ports: []string{"80"},
		Network: "global/networks/net", Subnetwork: subnetRef("tiny"),
	}).Do()

	want := "IP space of 'projects/" + testProject + "/regions/" + testRegion + "/subnetworks/tiny' is exhausted."

	for what, err := range map[string]error{
		"instance": insertVM(svc, "vm", "tiny", ""), "address": insertAddress(svc, "more", "tiny", ""), "forwarding rule": ruleErr,
	} {
		var gerr *googleapi.Error
		if !errors.As(err, &gerr) || gerr.Code != http.StatusBadRequest || gerr.Message != want ||
			len(gerr.Errors) != 1 || gerr.Errors[0].Reason != "IP_SPACE_EXHAUSTED" {
			t.Errorf("%s in a full subnetwork: %v, want 400 IP_SPACE_EXHAUSTED %q", what, err, want)
		}
	}
}

// TestSDKPromoteInstanceIP reserves the ephemeral IP of a running VM: the
// address is IN_USE by the VM, and keeps the IP after the VM is deleted.
func TestSDKPromoteInstanceIP(t *testing.T) {
	svc := newRaceEnv(t)

	if err := insertVM(svc, "vm", "sub-a", ""); err != nil {
		t.Fatal(err)
	}

	ip := vmIP(t, svc, "vm")

	if err := insertAddress(svc, "keep", "sub-a", ip); err != nil {
		t.Fatalf("reserve the IP of a running VM: %v", err)
	}

	a, err := svc.Addresses.Get(testProject, testRegion, "keep").Do()
	if err != nil {
		t.Fatal(err)
	}

	if a.Status != "IN_USE" || len(a.Users) != 1 || !strings.HasSuffix(a.Users[0], "/zones/"+zoneInRegion+"/instances/vm") {
		t.Fatalf("promoted address: status %s users %v, want IN_USE by the VM", a.Status, a.Users)
	}

	if _, err := svc.Instances.Delete(testProject, zoneInRegion, "vm").Do(); err != nil {
		t.Fatal(err)
	}

	if a, err = svc.Addresses.Get(testProject, testRegion, "keep").Do(); err != nil || a.Status != "RESERVED" || a.Address != ip {
		t.Fatalf("after the VM is gone: status %s address %s err %v, want RESERVED %s", a.Status, a.Address, err, ip)
	}
}
