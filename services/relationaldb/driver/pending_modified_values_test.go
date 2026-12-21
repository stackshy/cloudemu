package driver

import "testing"

func TestPendingModifiedValuesIsEmpty(t *testing.T) {
	var empty PendingModifiedValues
	if !empty.IsEmpty() {
		t.Fatal("expected zero PendingModifiedValues to be empty")
	}

	b := true
	ret := 7
	retZero := 0
	nonEmpty := []PendingModifiedValues{
		{InstanceClass: "db.t3.large"},
		{AllocatedStorage: 50},
		{EngineVersion: "8.0.36"},
		{MasterUserPassword: MaskedPassword},
		{BackupRetentionPeriod: &ret},
		{BackupRetentionPeriod: &retZero},
		{MultiAZ: &b},
		{Iops: 3000},
		{StorageType: "gp3"},
	}

	for i := range nonEmpty {
		if nonEmpty[i].IsEmpty() {
			t.Fatalf("case %d: expected non-empty PendingModifiedValues", i)
		}
	}
}

func TestClusterPendingModifiedValuesIsEmpty(t *testing.T) {
	var empty ClusterPendingModifiedValues
	if !empty.IsEmpty() {
		t.Fatal("expected zero ClusterPendingModifiedValues to be empty")
	}

	b := true
	nonEmpty := []ClusterPendingModifiedValues{
		{EngineVersion: "16.1"},
		{MasterUserPassword: MaskedPassword},
		{DBClusterIdentifier: "cl2"},
		{AllocatedStorage: 100},
		{BackupRetentionPeriod: 7},
		{IAMDatabaseAuthenticationEnabled: &b},
		{Iops: 3000},
		{StorageType: "io1"},
	}

	for i := range nonEmpty {
		if nonEmpty[i].IsEmpty() {
			t.Fatalf("case %d: expected non-empty ClusterPendingModifiedValues", i)
		}
	}
}
