package memorystore

import (
	"strings"

	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
)

const (
	policyField = "maintenancePolicy"
	// windowDuration is the fixed length of a maintenance window.
	windowDuration = "3600s"
)

// maintenancePolicyJSON mirrors redis/v1 MaintenancePolicy.
type maintenancePolicyJSON struct {
	CreateTime              string                  `json:"createTime,omitempty"`
	UpdateTime              string                  `json:"updateTime,omitempty"`
	Description             string                  `json:"description,omitempty"`
	WeeklyMaintenanceWindow []maintenanceWindowJSON `json:"weeklyMaintenanceWindow,omitempty"`
}

type maintenanceWindowJSON struct {
	Day       string        `json:"day,omitempty"`
	StartTime timeOfDayJSON `json:"startTime"`
	Duration  string        `json:"duration,omitempty"`
}

type timeOfDayJSON struct {
	Hours   int `json:"hours,omitempty"`
	Minutes int `json:"minutes,omitempty"`
	Seconds int `json:"seconds,omitempty"`
	Nanos   int `json:"nanos,omitempty"`
}

// topLevelField folds a mask path inside maintenancePolicy or
// persistenceConfig into the field.
func topLevelField(path string) string {
	for _, f := range []string{policyField, persistenceField} {
		if strings.HasPrefix(path, f+".") {
			return f
		}
	}

	return path
}

// fromPolicyJSON converts a request policy, nil when the body has none.
func fromPolicyJSON(in *maintenancePolicyJSON) *cachedriver.RedisMaintenancePolicy {
	if in == nil {
		return nil
	}

	out := &cachedriver.RedisMaintenancePolicy{Description: in.Description}

	for _, w := range in.WeeklyMaintenanceWindow {
		out.WeeklyWindows = append(out.WeeklyWindows, cachedriver.RedisMaintenanceWindow{
			Day:     w.Day,
			Hours:   w.StartTime.Hours,
			Minutes: w.StartTime.Minutes,
			Seconds: w.StartTime.Seconds,
			Nanos:   w.StartTime.Nanos,
		})
	}

	return out
}

// patchedPolicy resolves the policy change a PATCH asks for. Naming the field
// in the mask without a body value removes the policy.
func patchedPolicy(body *instanceJSON, mask fieldMask) *cachedriver.RedisMaintenancePolicy {
	if !mask.has(policyField) {
		return nil
	}

	if body.MaintenancePolicy == nil && mask.explicit(policyField) {
		return &cachedriver.RedisMaintenancePolicy{}
	}

	return fromPolicyJSON(body.MaintenancePolicy)
}

func toPolicyJSON(in *cachedriver.RedisMaintenancePolicy) *maintenancePolicyJSON {
	if in == nil {
		return nil
	}

	out := &maintenancePolicyJSON{CreateTime: in.CreateTime, UpdateTime: in.UpdateTime, Description: in.Description}

	for _, w := range in.WeeklyWindows {
		out.WeeklyMaintenanceWindow = append(out.WeeklyMaintenanceWindow, maintenanceWindowJSON{
			Day:       w.Day,
			StartTime: timeOfDayJSON{Hours: w.Hours, Minutes: w.Minutes, Seconds: w.Seconds, Nanos: w.Nanos},
			Duration:  windowDuration,
		})
	}

	return out
}
