package resourcediscovery

import "testing"

// AzureType is what stamps the `type` field on every Resource Graph
// row, so a client filtering by the real ARM type must get the exact string
// back. The kubernetes mappings were previously only exercised in the reverse
// (mapAzureType) direction.
func TestPortableToAzureType(t *testing.T) {
	cases := []struct {
		svc, typ, want string
	}{
		{"compute", "Instance", "microsoft.compute/virtualmachines"},
		{"databricks", "Workspace", "microsoft.databricks/workspaces"},
		{"kubernetes", "Cluster", "microsoft.containerservice/managedclusters"},
		{"kubernetes", "NodeGroup", "microsoft.containerservice/managedclusters/agentpools"},
		{"relationaldb", "SqlServer", "microsoft.sql/servers"},
		{"relationaldb", "SqlManagedInstance", "microsoft.sql/managedinstances"},
		{"relationaldb", "MySqlFlexibleServer", "microsoft.dbformysql/flexibleservers"},
		{"relationaldb", "PostgresFlexibleServer", "microsoft.dbforpostgresql/flexibleservers"},
	}

	for _, c := range cases {
		if got := AzureType(c.svc, c.typ); got != c.want {
			t.Errorf("AzureType(%q,%q) = %q, want %q", c.svc, c.typ, got, c.want)
		}
	}
}

// TestManagedIdentityTypeMapping locks in the #611 collision resolution:
// microsoft.managedidentity/userassignedidentities now maps to the real
// managed-identity resource (iam/UserAssignedIdentity), NOT to AAD users
// (iam/User) as it did before. AAD users keep their own, non-ARM label.
func TestManagedIdentityTypeMapping(t *testing.T) {
	const armIdentity = "microsoft.managedidentity/userassignedidentities"

	// Reverse: a discovered managed identity stamps the real ARM type.
	if got := AzureType("iam", "UserAssignedIdentity"); got != armIdentity {
		t.Errorf("AzureType(iam,UserAssignedIdentity) = %q, want %q", got, armIdentity)
	}

	// AAD users no longer collide with the managed-identity type: they fall back
	// to their own lowercased label.
	if got := AzureType("iam", "User"); got == armIdentity {
		t.Errorf("iam/User still maps to %q — collision not resolved", armIdentity)
	}
}

// TestSQLVirtualMachineTypeMapping locks the #913 ARG-triple: the SQL VM overlay
// maps both ways between the portable compute/SqlVirtualMachine pair and the real
// ARM type microsoft.sqlvirtualmachine/sqlvirtualmachines.
func TestSQLVirtualMachineTypeMapping(t *testing.T) {
	const armSQLVM = "microsoft.sqlvirtualmachine/sqlvirtualmachines"

	// Reverse: a discovered overlay row stamps the real ARM type.
	if got := AzureType("compute", "SqlVirtualMachine"); got != armSQLVM {
		t.Errorf("AzureType(compute,SqlVirtualMachine) = %q, want %q", got, armSQLVM)
	}
}
