package compute_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	compute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

func TestSDKGCEInstanceInsertValidation(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects(testProject))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Compute: cloud.GCE, Networking: cloud.VPC, Operations: cloud.Operations}))
	t.Cleanup(ts.Close)

	client, ctx := newSDKInstancesClient(t, ts), t.Context()
	vm := func(name string) *computepb.Instance {
		return &computepb.Instance{Name: ptrStr(name), MachineType: ptrStr(schedMachine)}
	}

	badType := vm("bad-type")
	badType.MachineType = ptrStr("zones/" + testZone + "/machineTypes/nope-99")
	noType := vm("no-type")
	noType.MachineType = nil
	badNet := vm("bad-net")
	badNet.NetworkInterfaces = []*computepb.NetworkInterface{{Network: ptrStr("global/networks/nope-net")}}
	badImage := vm("bad-image")
	badImage.Disks = []*computepb.AttachedDisk{{Boot: ptrBool(true), InitializeParams: &computepb.AttachedDiskInitializeParams{
		SourceImage: ptrStr("global/images/nope"),
	}}}

	cases := map[string]struct {
		zone, want string
		body       *computepb.Instance
	}{
		"zone":         {"mars-1", "404", vm("on-mars")},
		"name":         {testZone, "400", vm("Bad_Name")},
		"machineType":  {testZone, "404", badType},
		"no type":      {testZone, "400", noType},
		"network":      {testZone, "404", badNet},
		"source image": {testZone, "404", badImage},
	}

	for name, tc := range cases {
		_, err := client.Insert(ctx, &computepb.InsertInstanceRequest{Project: testProject, Zone: tc.zone, InstanceResource: tc.body})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err=%v want %s", name, err, tc.want)
		}
	}

	custom := vm("custom-vm")
	custom.MachineType = ptrStr("zones/" + testZone + "/machineTypes/n2-custom-4-8192")
	mustInsert(t, client, testZone, custom)
}

func TestSDKGCEInstanceExtrasAndStoppedVerbs(t *testing.T) {
	client, _, ctx := newInstancesEnv(t)

	mustInsert(t, client, testZone, &computepb.Instance{
		Name: ptrStr("ex-vm"), MachineType: ptrStr(schedMachine), Description: ptrStr("web"),
		Hostname: ptrStr("web.example.internal"), MinCpuPlatform: ptrStr("Intel Skylake"), CanIpForward: ptrBool(true),
		Disks: []*computepb.AttachedDisk{{Boot: ptrBool(true), InitializeParams: &computepb.AttachedDiskInitializeParams{
			SourceImage: ptrStr("projects/windows-cloud/global/images/family/windows-2022"),
		}}},
	})

	got := mustGet(t, client, testZone, "ex-vm")
	if got.GetDescription() != "web" || got.GetHostname() != "web.example.internal" || !got.GetCanIpForward() ||
		got.GetMinCpuPlatform() != "Intel Skylake" || got.GetCpuPlatform() != "Intel Skylake" {
		t.Errorf("extras=%v", got)
	}

	disk := got.GetDisks()[0]
	if disk.InitializeParams != nil || disk.GetInterface() != "SCSI" || disk.GetDiskSizeGb() != 50 {
		t.Errorf("disk=%v", disk)
	}

	setSA := &computepb.SetServiceAccountInstanceRequest{
		Project: testProject, Zone: testZone, Instance: "ex-vm",
		InstancesSetServiceAccountRequestResource: &computepb.InstancesSetServiceAccountRequest{
			Email: ptrStr("sa@p.iam.gserviceaccount.com"), Scopes: []string{"https://www.googleapis.com/auth/cloud-platform"},
		},
	}
	rename := &computepb.SetNameInstanceRequest{
		Project: testProject, Zone: testZone, Instance: "ex-vm",
		InstancesSetNameRequestResource: &computepb.InstancesSetNameRequest{Name: ptrStr("ex-vm2"), CurrentName: ptrStr("ex-vm")},
	}

	if _, err := client.SetServiceAccount(ctx, setSA); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Errorf("setServiceAccount on running VM err=%v", err)
	}

	if _, err := client.SetName(ctx, rename); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Errorf("setName on running VM err=%v", err)
	}

	op, err := client.SimulateMaintenanceEvent(ctx, &computepb.SimulateMaintenanceEventInstanceRequest{
		Project: testProject, Zone: testZone, Instance: "ex-vm",
	})
	if err != nil {
		t.Fatalf("simulateMaintenanceEvent: %v", err)
	}

	mustWait(t, ctx, op)
	stopAndWait(t, client, "ex-vm")

	op, err = client.SetServiceAccount(ctx, setSA)
	if err != nil {
		t.Fatalf("setServiceAccount: %v", err)
	}

	mustWait(t, ctx, op)

	op, err = client.SetMinCpuPlatform(ctx, &computepb.SetMinCpuPlatformInstanceRequest{
		Project: testProject, Zone: testZone, Instance: "ex-vm",
		InstancesSetMinCpuPlatformRequestResource: &computepb.InstancesSetMinCpuPlatformRequest{MinCpuPlatform: ptrStr("AMD Milan")},
	})
	if err != nil {
		t.Fatalf("setMinCpuPlatform: %v", err)
	}

	mustWait(t, ctx, op)

	op, err = client.SetName(ctx, rename)
	if err != nil {
		t.Fatalf("setName: %v", err)
	}

	mustWait(t, ctx, op)

	got = mustGet(t, client, testZone, "ex-vm2")
	if got.GetMinCpuPlatform() != "AMD Milan" || got.GetServiceAccounts()[0].GetEmail() != "sa@p.iam.gserviceaccount.com" ||
		got.GetDescription() != "web" {
		t.Errorf("after verbs=%v", got)
	}
}

func TestSDKGCEInstanceUpdate(t *testing.T) {
	client, _, ctx := newInstancesEnv(t)

	mustInsert(t, client, testZone, &computepb.Instance{
		Name: ptrStr("up-vm"), MachineType: ptrStr(schedMachine), Labels: map[string]string{"a": "1"},
	})

	body := mustGet(t, client, testZone, "up-vm")
	body.Labels = map[string]string{"b": "2"}
	body.Description = ptrStr("updated")

	update := func(res *computepb.Instance, allowed string) error {
		op, err := client.Update(ctx, &computepb.UpdateInstanceRequest{
			Project: testProject, Zone: testZone, Instance: "up-vm", InstanceResource: res,
			MostDisruptiveAllowedAction: ptrStr(allowed),
		})
		if err == nil {
			mustWait(t, ctx, op)
		}

		return err
	}

	if err := update(body, "NO_EFFECT"); err != nil {
		t.Fatalf("live update: %v", err)
	}

	got := mustGet(t, client, testZone, "up-vm")
	if got.GetDescription() != "updated" || got.GetLabels()["b"] != "2" || got.GetLabels()["a"] != "" {
		t.Errorf("after update=%v", got)
	}

	got.MachineType = ptrStr("zones/" + testZone + "/machineTypes/n2-standard-4")
	if err := update(got, "REFRESH"); err == nil || !strings.Contains(err.Error(), "RESTART") {
		t.Fatalf("machine type change err=%v want RESTART", err)
	}

	if err := update(got, "RESTART"); err != nil {
		t.Fatalf("restarting update: %v", err)
	}

	after := mustGet(t, client, testZone, "up-vm")
	if !strings.HasSuffix(after.GetMachineType(), "n2-standard-4") || after.GetStatus() != "RUNNING" {
		t.Errorf("after restart update=%v", after)
	}
}

func TestSDKGCEInstanceUpdateNetworkInterface(t *testing.T) {
	client, _, ctx := newInstancesEnv(t)

	mustInsert(t, client, testZone, &computepb.Instance{
		Name: ptrStr("nic-vm"), MachineType: ptrStr(schedMachine),
		NetworkInterfaces: []*computepb.NetworkInterface{{Network: ptrStr("global/networks/default")}},
	})

	nic := mustGet(t, client, testZone, "nic-vm").GetNetworkInterfaces()[0]
	req := &computepb.UpdateNetworkInterfaceInstanceRequest{
		Project: testProject, Zone: testZone, Instance: "nic-vm", NetworkInterface: "nic0",
		NetworkInterfaceResource: &computepb.NetworkInterface{
			Fingerprint:   ptrStr(nic.GetFingerprint()),
			AliasIpRanges: []*computepb.AliasIpRange{{IpCidrRange: ptrStr("/24")}},
		},
	}

	op, err := client.UpdateNetworkInterface(ctx, req)
	if err != nil {
		t.Fatalf("updateNetworkInterface: %v", err)
	}

	mustWait(t, ctx, op)

	after := mustGet(t, client, testZone, "nic-vm").GetNetworkInterfaces()[0]
	if len(after.GetAliasIpRanges()) != 1 || after.GetFingerprint() == nic.GetFingerprint() {
		t.Errorf("nic after=%v", after)
	}

	if _, err := client.UpdateNetworkInterface(ctx, req); err == nil || !strings.Contains(err.Error(), "412") {
		t.Errorf("stale fingerprint err=%v want 412", err)
	}
}

func TestSDKGCEInstanceSchedulingOmittedFieldsKept(t *testing.T) {
	client, _, ctx := newInstancesEnv(t)

	mustInsert(t, client, testZone, &computepb.Instance{
		Name: ptrStr("spot-vm"), MachineType: ptrStr(schedMachine),
		Scheduling: &computepb.Scheduling{ProvisioningModel: ptrStr("SPOT")},
	})

	_, err := client.SetScheduling(ctx, &computepb.SetSchedulingInstanceRequest{
		Project: testProject, Zone: testZone, Instance: "spot-vm",
		SchedulingResource: &computepb.Scheduling{AutomaticRestart: ptrBool(true)},
	})
	if err == nil || !strings.Contains(err.Error(), "cannot be automatically restarted") {
		t.Errorf("err=%v want the SPOT validation error", err)
	}
}

func stopAndWait(t *testing.T, client *compute.InstancesClient, name string) {
	t.Helper()

	ctx := t.Context()

	op, err := client.Stop(ctx, &computepb.StopInstanceRequest{Project: testProject, Zone: testZone, Instance: name})
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}

	mustWait(t, ctx, op)
}

func TestSDKGCEFingerprintURLSafeEncoding(t *testing.T) {
	client, ts, _ := newInstancesEnv(t)

	// gcloud re-encodes the bytes fingerprint with the URL-safe alphabet.
	urlSafe := strings.NewReplacer("+", "-", "/", "_", "=", "")

	for i := range 8 {
		name := "fp-vm-" + string(rune('a'+i))
		mustInsert(t, client, testZone, &computepb.Instance{Name: ptrStr(name), MachineType: ptrStr(schedMachine)})

		fp := urlSafe.Replace(mustGet(t, client, testZone, name).GetLabelFingerprint())
		path := "/compute/v1/projects/" + testProject + "/zones/" + testZone + "/instances/" + name + "/setLabels"

		if code, out := restCall(t, ts, http.MethodPost, path, `{"labels":{"a":"b"},"labelFingerprint":"`+fp+`"}`); code != http.StatusOK {
			t.Fatalf("setLabels with URL-safe fingerprint %q: %d %v", fp, code, out)
		}
	}
}

func TestGCENullArrayElementsDropped(t *testing.T) {
	_, ts, _ := newInstancesEnv(t)
	sched := `"scheduling":{"nodeAffinities":[null]}`
	base := "/compute/v1/projects/" + testProject

	for path, body := range map[string]string{
		"/zones/" + testZone + "/instances": `{"name":"na-vm","machineType":"e2-small",` + sched + `}`,
		"/global/instanceTemplates":         `{"name":"na-it","properties":{"machineType":"e2-small",` + sched + `}}`,
	} {
		if code, out := restCall(t, ts, http.MethodPost, base+path, body); code != http.StatusOK {
			t.Fatalf("insert: %d %v", code, out)
		}
	}

	for _, path := range []string{"/zones/" + testZone + "/instances/na-vm", "/global/instanceTemplates/na-it"} {
		_, out := restCall(t, ts, http.MethodGet, base+path, "")

		if raw, _ := json.Marshal(out); strings.Contains(string(raw), "null") {
			t.Errorf("%s echoes null: %s", path, raw)
		}
	}
}
