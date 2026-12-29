package elbv2

import (
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// TestListenerPortIsUnique: a port of a load balancer has one listener, also
// when several are created or moved to it at once.
func TestListenerPortIsUnique(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()
	lb, tg := createTestLB(m), createTestTG(m)

	create := func(port int) (*driver.ListenerInfo, error) {
		return m.CreateListener(ctx, driver.ListenerConfig{
			LBARN: lb.ARN, Protocol: "HTTP", Port: port,
			DefaultActions: []driver.RuleAction{{Type: "forward", TargetGroupARN: tg.ARN}},
		})
	}

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		created int
	)

	for range 8 {
		wg.Go(func() {
			_, err := create(80)

			mu.Lock()
			defer mu.Unlock()

			if err == nil {
				created++
			} else if got := errors.ReasonOf(err); got != "DuplicateListener" {
				t.Errorf("second listener on port 80: %v", err)
			}
		})
	}

	wg.Wait()
	assertEqual(t, 1, created)

	other, err := create(8080)
	requireNoError(t, err)

	err = m.ModifyListener(ctx, driver.ModifyListenerInput{ListenerARN: other.ARN, Port: 80})
	assertEqual(t, "DuplicateListener", errors.ReasonOf(err))
	requireNoError(t, m.ModifyListener(ctx, driver.ModifyListenerInput{ListenerARN: other.ARN, Port: 8080}))
}
