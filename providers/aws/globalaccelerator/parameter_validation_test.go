package globalaccelerator_test

import (
	"context"
	"reflect"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/providers/aws/globalaccelerator"
	driver "github.com/stackshy/cloudemu/v2/services/globalaccelerator/driver"
)

const exInvalidPortRange = "InvalidPortRangeException"

func ports(bounds ...int32) []driver.PortRange {
	out := make([]driver.PortRange, 0, len(bounds)/2)
	for i := 0; i < len(bounds); i += 2 {
		out = append(out, driver.PortRange{FromPort: bounds[i], ToPort: bounds[i+1]})
	}

	return out
}

func singlePorts(n int32) []driver.PortRange {
	var out []driver.PortRange
	for p := int32(1); p <= n; p++ {
		out = append(out, driver.PortRange{FromPort: p, ToPort: p})
	}

	return out
}

func createTCPListener(t *testing.T, m *globalaccelerator.Mock, acceleratorArn string) *driver.Listener {
	t.Helper()

	l, err := m.CreateListener(context.Background(), &driver.CreateListenerInput{
		AcceleratorArn: acceleratorArn, Protocol: "TCP", PortRanges: ports(80, 80),
	})
	requireNoError(t, err, "CreateListener")

	return l
}

func TestListenerParameterValidation(t *testing.T) {
	tests := []struct {
		name     string
		protocol string
		ports    []driver.PortRange
		want     string
	}{
		{"tcp", "TCP", ports(443, 443), ""},
		{"udp", "UDP", ports(443, 443), ""},
		{"unknown protocol", "FOO", ports(443, 443), driver.ExInvalidArgument},
		{"lower-case protocol", "tcp", ports(443, 443), driver.ExInvalidArgument},
		{"empty protocol", "", ports(443, 443), driver.ExInvalidArgument},
		{"full port range", "TCP", ports(1, 65535), ""},
		{"port 0", "TCP", ports(0, 80), exInvalidPortRange},
		{"port 65536", "TCP", ports(80, 65536), exInvalidPortRange},
		{"negative port", "TCP", ports(-1, 80), exInvalidPortRange},
		{"inverted", "TCP", ports(81, 80), exInvalidPortRange},
		{"second range inverted", "TCP", ports(80, 80, 443, 442), exInvalidPortRange},
		{"ten ranges", "TCP", singlePorts(10), ""},
		{"eleven ranges", "TCP", singlePorts(11), driver.ExInvalidArgument},
		{"empty ranges", "TCP", []driver.PortRange{}, driver.ExInvalidArgument},
	}

	for _, tc := range tests {
		t.Run("create "+tc.name, func(t *testing.T) {
			ctx := context.Background()
			m := newMock()
			a := createAccelerator(t, m, "web")

			_, err := m.CreateListener(ctx, &driver.CreateListenerInput{
				AcceleratorArn: a.AcceleratorArn, Protocol: tc.protocol, PortRanges: tc.ports,
			})

			ls, _, listErr := m.ListListeners(ctx, a.AcceleratorArn, driver.Page{})
			requireNoError(t, listErr, "ListListeners")

			if tc.want == "" {
				requireNoError(t, err, "CreateListener")

				return
			}

			assertException(t, err, tc.want)

			if len(ls) != 0 {
				t.Fatalf("refused request left %d listeners", len(ls))
			}
		})

		t.Run("update "+tc.name, func(t *testing.T) {
			ctx := context.Background()
			m := newMock()
			before := createTCPListener(t, m, createAccelerator(t, m, "web").AcceleratorArn)

			_, err := m.UpdateListener(ctx, &driver.UpdateListenerInput{
				ListenerArn: before.ListenerArn, Protocol: &tc.protocol, PortRanges: tc.ports,
			})

			got, descErr := m.DescribeListener(ctx, before.ListenerArn)
			requireNoError(t, descErr, "DescribeListener")

			if tc.want == "" {
				requireNoError(t, err, "UpdateListener")

				if got.Protocol != tc.protocol || !reflect.DeepEqual(got.PortRanges, tc.ports) {
					t.Fatalf("listener = %+v, want the updated values", got)
				}

				return
			}

			assertException(t, err, tc.want)

			if !reflect.DeepEqual(got, before) {
				t.Fatalf("refused update changed the listener: %+v, want %+v", got, before)
			}
		})
	}
}

func TestEndpointGroupHealthCheckValidation(t *testing.T) {
	i32 := func(v int32) *int32 { return &v }

	tests := []struct {
		name      string
		interval  *int32
		threshold *int32
		valid     bool
	}{
		{"interval 10", i32(10), nil, true},
		{"interval 30", i32(30), nil, true},
		{"interval 0", i32(0), nil, false},
		{"interval 9", i32(9), nil, false},
		{"interval 11", i32(11), nil, false},
		{"interval 15", i32(15), nil, false},
		{"interval 29", i32(29), nil, false},
		{"interval 31", i32(31), nil, false},
		{"threshold 1", nil, i32(1), true},
		{"threshold 10", nil, i32(10), true},
		{"threshold 0", nil, i32(0), false},
		{"threshold 11", nil, i32(11), false},
		{"threshold 99", nil, i32(99), false},
		{"valid interval with bad threshold", i32(10), i32(99), false},
	}

	for _, tc := range tests {
		t.Run("create "+tc.name, func(t *testing.T) {
			ctx := context.Background()
			m := newMock()
			l := createTCPListener(t, m, createAccelerator(t, m, "web").AcceleratorArn)

			_, err := m.CreateEndpointGroup(ctx, &driver.CreateEndpointGroupInput{
				ListenerArn: l.ListenerArn, EndpointGroupRegion: "us-east-1",
				HealthCheckIntervalSeconds: tc.interval, ThresholdCount: tc.threshold,
			})

			if tc.valid {
				requireNoError(t, err, "CreateEndpointGroup")

				return
			}

			assertException(t, err, driver.ExInvalidArgument)

			gs, _, err := m.ListEndpointGroups(ctx, l.ListenerArn, driver.Page{})
			requireNoError(t, err, "ListEndpointGroups")

			if len(gs) != 0 {
				t.Fatalf("refused request left %d endpoint groups", len(gs))
			}
		})

		t.Run("update "+tc.name, func(t *testing.T) {
			ctx := context.Background()
			m := newMock()
			l := createTCPListener(t, m, createAccelerator(t, m, "web").AcceleratorArn)

			before, err := m.CreateEndpointGroup(ctx, &driver.CreateEndpointGroupInput{
				ListenerArn: l.ListenerArn, EndpointGroupRegion: "us-east-1",
			})
			requireNoError(t, err, "CreateEndpointGroup")

			_, err = m.UpdateEndpointGroup(ctx, &driver.UpdateEndpointGroupInput{
				EndpointGroupArn:           before.EndpointGroupArn,
				HealthCheckIntervalSeconds: tc.interval, ThresholdCount: tc.threshold,
			})

			if tc.valid {
				requireNoError(t, err, "UpdateEndpointGroup")

				want := *before
				if tc.interval != nil {
					want.HealthCheckIntervalSeconds = tc.interval
				}

				if tc.threshold != nil {
					want.ThresholdCount = tc.threshold
				}

				got, err := m.DescribeEndpointGroup(ctx, before.EndpointGroupArn)
				requireNoError(t, err, "DescribeEndpointGroup")

				if !reflect.DeepEqual(got, &want) {
					t.Fatalf("endpoint group = %+v, want %+v", got, &want)
				}

				return
			}

			assertException(t, err, driver.ExInvalidArgument)

			got, err := m.DescribeEndpointGroup(ctx, before.EndpointGroupArn)
			requireNoError(t, err, "DescribeEndpointGroup")

			if !reflect.DeepEqual(got, before) {
				t.Fatalf("refused update changed the endpoint group: %+v, want %+v", got, before)
			}
		})
	}
}

// State saved before these checks existed must stay updatable.
func TestUpdateIgnoresStoredInvalidValues(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	requireNoError(t, m.Restore(ctx, snapshot.Segment{State: []byte(`{
		"listeners": {"l1": {"ListenerArn": "l1", "Protocol": "FOO", "PortRanges": [{"FromPort": 443, "ToPort": 80}]}},
		"endpointGroups": {"g1": {"EndpointGroupArn": "g1", "HealthCheckIntervalSeconds": 15, "ThresholdCount": 99}}
	}`)}), "Restore")

	affinity := "SOURCE_IP"
	_, err := m.UpdateListener(ctx, &driver.UpdateListenerInput{ListenerArn: "l1", ClientAffinity: &affinity})
	requireNoError(t, err, "UpdateListener")

	dial := float64(50)
	_, err = m.UpdateEndpointGroup(ctx, &driver.UpdateEndpointGroupInput{EndpointGroupArn: "g1", TrafficDialPercentage: &dial})
	requireNoError(t, err, "UpdateEndpointGroup")
}
