package scope

import "testing"

func TestMatches(t *testing.T) {
	rgA := Scope{Subscription: "sub1", ResourceGroup: "rg-a"}
	rgB := Scope{Subscription: "sub1", ResourceGroup: "rg-b"}

	if !rgA.Matches(Scope{}) {
		t.Error("zero filter must match everything")
	}
	if !rgA.Matches(Scope{Subscription: "sub1"}) {
		t.Error("subscription filter must span its resource groups")
	}
	if rgA.Matches(rgB) {
		t.Error("different resource groups must not match")
	}
	if !(Scope{}).Matches(rgA) {
		t.Error("unscoped resources stay visible under scoped filters")
	}
	if rgA.Matches(Scope{Subscription: "other"}) {
		t.Error("different subscriptions must not match")
	}
}

func TestInResourceGroup(t *testing.T) {
	tests := []struct {
		name    string
		s       Scope
		sub, rg string
		want    bool
	}{
		{"exact", Scope{Subscription: "sub1", ResourceGroup: "rg1"}, "sub1", "rg1", true},
		{"rg case-insensitive", Scope{Subscription: "sub1", ResourceGroup: "Cas1"}, "sub1", "cas1", true},
		{"sub case-insensitive", Scope{Subscription: "SUB1", ResourceGroup: "rg1"}, "sub1", "rg1", true},
		{"rg prefix is not a match", Scope{Subscription: "sub1", ResourceGroup: "rg10"}, "sub1", "rg1", false},
		{"other rg", Scope{Subscription: "sub1", ResourceGroup: "rg2"}, "sub1", "rg1", false},
		{"other sub", Scope{Subscription: "sub2", ResourceGroup: "rg1"}, "sub1", "rg1", false},
		{"zero scope never matches", Scope{}, "sub1", "rg1", false},
		{"zero scope with empty rg", Scope{}, "", "", false},
		{"unrecorded sub matches", Scope{ResourceGroup: "rg1"}, "sub1", "rg1", true},
		{"empty caller sub matches", Scope{Subscription: "sub1", ResourceGroup: "rg1"}, "", "rg1", true},
		{"project scope", Scope{Project: "p1"}, "sub1", "rg1", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.s.InResourceGroup(tc.sub, tc.rg); got != tc.want {
				t.Errorf("InResourceGroup(%q, %q) = %v, want %v", tc.sub, tc.rg, got, tc.want)
			}
		})
	}
}

func TestIDInResourceGroup(t *testing.T) {
	tests := []struct {
		name, id string
		want     bool
	}{
		{"the group itself", "/subscriptions/s1/resourceGroups/rg1", true},
		{"no leading slash", "subscriptions/s1/resourceGroups/rg1", true},
		{"trailing slash", "/subscriptions/s1/resourceGroups/rg1/", true},
		{"resource under it", "/subscriptions/s1/resourceGroups/rg1/providers/X/y/z", true},
		{"case-insensitive", "/SUBSCRIPTIONS/S1/RESOURCEGROUPS/RG1/providers/x", true},
		{"rg10 is not rg1", "/subscriptions/s1/resourceGroups/rg10/providers/X/y/z", false},
		{"other subscription", "/subscriptions/s2/resourceGroups/rg1", false},
		{"subscription scope", "/subscriptions/s1", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IDInResourceGroup(tc.id, "s1", "rg1"); got != tc.want {
				t.Errorf("IDInResourceGroup(%q) = %v, want %v", tc.id, got, tc.want)
			}
		})
	}

	if IDInResourceGroup("/subscriptions/s1/resourceGroups/rg1", "", "rg1") {
		t.Error("an empty subscription must not match")
	}
}

func TestMovedID(t *testing.T) {
	const (
		oldRoot = "/subscriptions/s/resourceGroups/rg1/providers/P/t/n"
		newRoot = "/subscriptions/s2/resourceGroups/rg2/providers/P/t/n"
	)

	cases := []struct {
		id, want string
		ok       bool
	}{
		{oldRoot, newRoot, true},
		{"/SUBSCRIPTIONS/s/resourcegroups/RG1/providers/p/T/n", newRoot, true},
		{oldRoot + "/child/c1", newRoot + "/child/c1", true},
		{"subscriptions/s/resourceGroups/rg1/providers/P/t/n/x", "subscriptions/s2/resourceGroups/rg2/providers/P/t/n/x", true},
		{oldRoot + "2", "", false},
		{"/subscriptions/s/resourceGroups/rg1", "", false},
		{"", "", false},
	}

	for _, tc := range cases {
		got, ok := MovedID(tc.id, oldRoot, newRoot)
		if got != tc.want || ok != tc.ok {
			t.Errorf("MovedID(%q) = %q, %v; want %q, %v", tc.id, got, ok, tc.want, tc.ok)
		}
	}

	if _, ok := MovedID(oldRoot, "", newRoot); ok {
		t.Error("MovedID with an empty root matched")
	}
}

func TestIDAtOrBelow(t *testing.T) {
	const group = "/subscriptions/s/resourceGroups/rg1"

	tests := []struct {
		id, ancestor string
		want         bool
	}{
		{group, group, true},
		{"subscriptions/S/resourcegroups/RG1/", group + "/", true},
		{group + "/providers/P/t/n", group, true},
		{group + "0", group, false},
		{"/subscriptions/s", group, false},
		{group, "/", true},
		{"/", "", true},
		{"/", group, false},
	}

	for _, tc := range tests {
		if got := IDAtOrBelow(tc.id, tc.ancestor); got != tc.want {
			t.Errorf("IDAtOrBelow(%q, %q) = %v, want %v", tc.id, tc.ancestor, got, tc.want)
		}
	}
}

func TestMoveApplyChangesOnlyTheRoot(t *testing.T) {
	mv := Move{
		ResourceID: "/subscriptions/s/resourceGroups/rg1/providers/microsoft.x/things/CASEY",
		OldRoot:    "/subscriptions/s/resourceGroups/rg1",
		NewRoot:    "/subscriptions/s/resourceGroups/Dst",
	}

	cases := []struct {
		id, want string
		ok       bool
	}{
		{"/subscriptions/s/resourceGroups/rg1/providers/Microsoft.X/things/casey",
			"/subscriptions/s/resourceGroups/Dst/providers/Microsoft.X/things/casey", true},
		{"subscriptions/s/resourcegroups/RG1/providers/Microsoft.X/things/casey/providers/Ext/e/n",
			"subscriptions/s/resourceGroups/Dst/providers/Microsoft.X/things/casey/providers/Ext/e/n", true},
		{"/subscriptions/s/resourceGroups/rg1/providers/Microsoft.X/things/caseyb", "", false},
		{"/subscriptions/s/resourceGroups/rg1", "", false},
	}

	for _, tc := range cases {
		got, ok := mv.Apply(tc.id)
		if got != tc.want || ok != tc.ok {
			t.Errorf("Apply(%q) = %q, %v; want %q, %v", tc.id, got, ok, tc.want, tc.ok)
		}
	}
}
