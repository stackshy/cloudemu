package insightscomponents

import (
	"context"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/insightscomponents/driver"
)

const (
	// Documented defaults for a component's billing features: the Basic plan
	// with a 100 GB daily cap, a warning at 90% and cap notifications on
	// (azurerm daily_data_cap_in_gb defaults to 100 and
	// daily_data_cap_notifications_enabled to true).
	defaultDailyCapGB       = 100
	defaultWarningThreshold = 90

	billingFeatures  = "CurrentBillingFeatures"
	billingVolumeCap = "DataVolumeCap"
	billingResetTime = "ResetTime"
)

// GetBillingFeatures returns the component's billing features: the documented
// default until the first write.
func (m *Mock) GetBillingFeatures(_ context.Context, ref driver.ComponentRef) (map[string]any, error) {
	c, ok := m.store.Get(key(ref))
	if !ok {
		return nil, notFound(ref)
	}

	if c.Billing == nil {
		return defaultBillingFeatures(), nil
	}

	return c.Clone().Billing, nil
}

// UpdateBillingFeatures replaces the component's billing features. A field in
// leaves out goes back to its default.
func (m *Mock) UpdateBillingFeatures(
	_ context.Context, ref driver.ComponentRef, in *driver.BillingFeaturesInput,
) (map[string]any, error) {
	c, err := m.mutate(ref, func(c *driver.Component) error {
		c.Billing = mergeBilling(in)

		return nil
	})
	if err != nil {
		return nil, err
	}

	return c.Billing, nil
}

// mergeBilling lays the writable fields of in over the defaults.
func mergeBilling(in *driver.BillingFeaturesInput) map[string]any {
	out := defaultBillingFeatures()

	if in.CurrentBillingFeatures != nil {
		out[billingFeatures] = append([]string(nil), in.CurrentBillingFeatures...)
	}

	volumeCap, _ := out[billingVolumeCap].(map[string]any)

	for k, v := range in.DataVolumeCap {
		// Azure computes these two, so a write never changes them.
		if k == billingResetTime || k == "MaxHistoryCap" {
			continue
		}

		volumeCap[k] = memstore.CloneTree(v)
	}

	return out
}

func defaultBillingFeatures() map[string]any {
	return map[string]any{
		billingFeatures: []string{"Basic"},
		billingVolumeCap: map[string]any{
			"Cap":                                  defaultDailyCapGB,
			billingResetTime:                       0,
			"WarningThreshold":                     defaultWarningThreshold,
			"StopSendNotificationWhenHitCap":       false,
			"StopSendNotificationWhenHitThreshold": false,
		},
	}
}
