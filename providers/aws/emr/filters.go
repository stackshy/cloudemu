package emr

import "github.com/stackshy/cloudemu/v2/services/emr/driver"

// matches reports whether driver.Cluster c passes the filter.
func matchesCluster(f driver.ClusterFilter, c *driver.Cluster) bool {
	if len(f.States) > 0 && !f.States[c.State] {
		return false
	}

	if f.CreatedAfter != nil && c.Creation.Before(*f.CreatedAfter) {
		return false
	}

	if f.CreatedBefore != nil && !c.Creation.Before(*f.CreatedBefore) {
		return false
	}

	return true
}

// matches reports whether driver.Step st passes the filter.
func matchesStep(f driver.StepFilter, st *driver.Step) bool {
	if len(f.States) > 0 && !f.States[st.State] {
		return false
	}

	if len(f.IDs) > 0 && !f.IDs[st.ID] {
		return false
	}

	return true
}

// matchesGroup reports whether group g passes the group-scoped filter.
func matchesGroup(f driver.InstanceFilter, g *driver.InstanceGroup) bool {
	if f.HasFleet() {
		return false
	}

	if f.GroupID != "" && g.ID != f.GroupID {
		return false
	}

	if len(f.GroupTypes) > 0 && !f.GroupTypes[g.GroupType] {
		return false
	}

	return true
}

// matchesFleet reports whether fleet fl passes the fleet-scoped filter.
func matchesFleet(f driver.InstanceFilter, fl *driver.InstanceFleet) bool {
	if f.HasGroup() {
		return false
	}

	return (f.FleetID == "" || fl.ID == f.FleetID) && (f.FleetType == "" || fl.FleetType == f.FleetType)
}

// matchesInstance reports whether driver.Instance inst passes the state filter.
func matchesInstance(f driver.InstanceFilter, inst *driver.Instance) bool {
	return len(f.States) == 0 || f.States[inst.State]
}
