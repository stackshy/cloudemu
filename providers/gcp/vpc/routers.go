package vpc

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// CheckNewRouterGCP implements driver.GCPNetworkChecks.
func (m *Mock) CheckNewRouterGCP(ctx context.Context, key driver.GCPNetKey, body json.RawMessage) error {
	if err := checkNewName(key.Name); err != nil {
		return err
	}

	if err := m.CheckRouterGCP(ctx, body); err != nil {
		return err
	}

	return m.checkNetNameFree(key, "router")
}

// CheckRouterGCP implements driver.GCPNetworkChecks.
func (m *Mock) CheckRouterGCP(ctx context.Context, body json.RawMessage) error {
	var b struct {
		Network string `json:"network"`
	}

	_ = json.Unmarshal(body, &b)

	return m.checkNetworkField(ctx, b.Network)
}

// fillNATTimeouts sets the idle timeouts that a NAT of a router leaves out.
func fillNATTimeouts(router map[string]any) {
	for _, n := range list(router, "nats") {
		nat, ok := n.(map[string]any)
		if !ok {
			continue
		}

		for field, seconds := range map[string]int{
			"udpIdleTimeoutSec": 30, "tcpEstablishedIdleTimeoutSec": 1200, "tcpTransitoryIdleTimeoutSec": 30, "icmpIdleTimeoutSec": 30,
		} {
			if v, set := nat[field]; !set || v == nil || v == float64(0) {
				nat[field] = seconds
			}
		}
	}
}
