package compute_test

import (
	"strings"
	"testing"

	"cloud.google.com/go/compute/apiv1/computepb"
)

const schedMachine = "zones/" + testZone + "/machineTypes/n1-standard-1"

func TestSDKGCEInstanceSchedulingDefaults(t *testing.T) {
	client, _, _ := newInstancesEnv(t)

	mustInsert(t, client, testZone, &computepb.Instance{Name: ptrStr("sched-def"), MachineType: ptrStr(schedMachine)})

	got := mustGet(t, client, testZone, "sched-def")
	s := got.GetScheduling()

	if !s.GetAutomaticRestart() || s.GetOnHostMaintenance() != "MIGRATE" || s.GetPreemptible() || s.GetProvisioningModel() != "STANDARD" {
		t.Errorf("scheduling defaults=%v", s)
	}

	sc := got.GetShieldedInstanceConfig()
	if sc.GetEnableSecureBoot() || !sc.GetEnableVtpm() || !sc.GetEnableIntegrityMonitoring() {
		t.Errorf("shielded defaults=%v", sc)
	}
}

func TestSDKGCEInstanceSchedulingRoundTrip(t *testing.T) {
	client, _, _ := newInstancesEnv(t)

	mustInsert(t, client, testZone, &computepb.Instance{
		Name: ptrStr("sched-spot"), MachineType: ptrStr(schedMachine),
		Scheduling: &computepb.Scheduling{
			ProvisioningModel:         ptrStr("SPOT"),
			AutomaticRestart:          ptrBool(false),
			OnHostMaintenance:         ptrStr("TERMINATE"),
			InstanceTerminationAction: ptrStr("DELETE"),
		},
		ShieldedInstanceConfig: &computepb.ShieldedInstanceConfig{EnableSecureBoot: ptrBool(true)},
	})

	got := mustGet(t, client, testZone, "sched-spot")
	s := got.GetScheduling()

	if s.GetProvisioningModel() != "SPOT" || s.GetAutomaticRestart() || s.GetOnHostMaintenance() != "TERMINATE" ||
		s.GetInstanceTerminationAction() != "DELETE" {
		t.Errorf("scheduling=%v", s)
	}

	sc := got.GetShieldedInstanceConfig()
	if !sc.GetEnableSecureBoot() || !sc.GetEnableVtpm() || !sc.GetEnableIntegrityMonitoring() {
		t.Errorf("shielded=%v", sc)
	}

	// Preemptible with unset restart/maintenance picks the preemptible defaults.
	mustInsert(t, client, testZone, &computepb.Instance{
		Name: ptrStr("sched-pre"), MachineType: ptrStr(schedMachine),
		Scheduling: &computepb.Scheduling{Preemptible: ptrBool(true)},
	})

	p := mustGet(t, client, testZone, "sched-pre").GetScheduling()
	if !p.GetPreemptible() || p.GetAutomaticRestart() || p.GetOnHostMaintenance() != "TERMINATE" {
		t.Errorf("preemptible scheduling=%v", p)
	}
}

func TestSDKGCEInstanceSchedulingValidation(t *testing.T) {
	client, _, ctx := newInstancesEnv(t)

	cases := map[string]*computepb.Scheduling{
		"preemptible-restart": {Preemptible: ptrBool(true), AutomaticRestart: ptrBool(true)},
		"spot-migrate":        {ProvisioningModel: ptrStr("SPOT"), OnHostMaintenance: ptrStr("MIGRATE")},
		"action-standard":     {InstanceTerminationAction: ptrStr("STOP")},
		"bad-maintenance":     {OnHostMaintenance: ptrStr("REBOOT")},
		"bad-model":           {ProvisioningModel: ptrStr("CHEAP")},
	}

	for name, sched := range cases {
		_, err := client.Insert(ctx, &computepb.InsertInstanceRequest{
			Project: testProject, Zone: testZone,
			InstanceResource: &computepb.Instance{Name: ptrStr("v-" + name), MachineType: ptrStr(schedMachine), Scheduling: sched},
		})
		if err == nil || !strings.Contains(err.Error(), "400") {
			t.Errorf("%s: err=%v want 400", name, err)
		}
	}
}

func TestSDKGCEInstanceSetSchedulingRequiresStopped(t *testing.T) {
	client, _, ctx := newInstancesEnv(t)

	mustInsert(t, client, testZone, &computepb.Instance{Name: ptrStr("ss-vm"), MachineType: ptrStr(schedMachine)})

	req := &computepb.SetSchedulingInstanceRequest{
		Project: testProject, Zone: testZone, Instance: "ss-vm",
		SchedulingResource: &computepb.Scheduling{
			ProvisioningModel: ptrStr("SPOT"), InstanceTerminationAction: ptrStr("STOP"),
		},
	}

	if _, err := client.SetScheduling(ctx, req); err == nil || !strings.Contains(err.Error(), "must be stopped") {
		t.Fatalf("provisioning model change on running instance err=%v want must be stopped", err)
	}

	// Restart/maintenance tweaks that keep the provisioning model apply live.
	live, err := client.SetScheduling(ctx, &computepb.SetSchedulingInstanceRequest{
		Project: testProject, Zone: testZone, Instance: "ss-vm",
		SchedulingResource: &computepb.Scheduling{AutomaticRestart: ptrBool(false), OnHostMaintenance: ptrStr("TERMINATE")},
	})
	if err != nil {
		t.Fatalf("live setScheduling: %v", err)
	}

	mustWait(t, ctx, live)

	if mustGet(t, client, testZone, "ss-vm").GetScheduling().GetAutomaticRestart() {
		t.Error("automaticRestart not updated on running instance")
	}

	stopOp, err := client.Stop(ctx, &computepb.StopInstanceRequest{Project: testProject, Zone: testZone, Instance: "ss-vm"})
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}

	mustWait(t, ctx, stopOp)

	bad := &computepb.SetSchedulingInstanceRequest{
		Project: testProject, Zone: testZone, Instance: "ss-vm",
		SchedulingResource: &computepb.Scheduling{Preemptible: ptrBool(true), AutomaticRestart: ptrBool(true)},
	}
	if _, err := client.SetScheduling(ctx, bad); err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("invalid setScheduling err=%v want 400", err)
	}

	op, err := client.SetScheduling(ctx, req)
	if err != nil {
		t.Fatalf("setScheduling on stopped instance: %v", err)
	}

	mustWait(t, ctx, op)

	s := mustGet(t, client, testZone, "ss-vm").GetScheduling()
	if s.GetProvisioningModel() != "SPOT" || s.GetAutomaticRestart() || s.GetOnHostMaintenance() != "TERMINATE" ||
		s.GetInstanceTerminationAction() != "STOP" {
		t.Errorf("scheduling after set=%v", s)
	}
}

func TestSDKGCEInstanceUpdateShieldedConfig(t *testing.T) {
	client, _, ctx := newInstancesEnv(t)

	mustInsert(t, client, testZone, &computepb.Instance{Name: ptrStr("sh-vm"), MachineType: ptrStr(schedMachine)})

	req := &computepb.UpdateShieldedInstanceConfigInstanceRequest{
		Project: testProject, Zone: testZone, Instance: "sh-vm",
		ShieldedInstanceConfigResource: &computepb.ShieldedInstanceConfig{
			EnableSecureBoot: ptrBool(true), EnableVtpm: ptrBool(false),
		},
	}

	if _, err := client.UpdateShieldedInstanceConfig(ctx, req); err == nil || !strings.Contains(err.Error(), "must be stopped") {
		t.Fatalf("update on running instance err=%v want must be stopped", err)
	}

	stopOp, err := client.Stop(ctx, &computepb.StopInstanceRequest{Project: testProject, Zone: testZone, Instance: "sh-vm"})
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}

	mustWait(t, ctx, stopOp)

	op, err := client.UpdateShieldedInstanceConfig(ctx, req)
	if err != nil {
		t.Fatalf("update on stopped instance: %v", err)
	}

	mustWait(t, ctx, op)

	sc := mustGet(t, client, testZone, "sh-vm").GetShieldedInstanceConfig()
	if !sc.GetEnableSecureBoot() || sc.GetEnableVtpm() || !sc.GetEnableIntegrityMonitoring() {
		t.Errorf("shielded after update=%v", sc)
	}
}
