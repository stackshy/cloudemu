package apigatewayv2_test

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle/lifecycletest"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

type reentrantLambda struct{ lifecycletest.Reentrant }

func (l *reentrantLambda) InvokeSync(ctx context.Context, _ string, _ []byte) (output []byte, functionError string, err error) {
	l.Called(ctx)

	return []byte(`{"statusCode":200}`), "", nil
}

func TestUnlockEffects(t *testing.T) {
	e := newDP(t, "2.0", "GET /x")
	e.stage("$default", nil)

	back := func(ctx context.Context) {
		name := "renamed"
		_, _ = e.m.UpdateAPI(ctx, e.api.APIID, &driver.UpdateAPIInput{Name: &name})
	}

	fn, mon := &reentrantLambda{}, &lifecycletest.Monitoring{}
	fn.Back, mon.Back = back, back
	e.m.SetLambdaInvoker(fn)
	e.m.SetMonitoring(mon)

	invoke := func(ctx context.Context) error {
		_, err := e.m.InvokeAPI(ctx, &driver.InvokeInput{APIID: e.api.APIID, Method: "GET", Path: "/x"})
		return err
	}

	lifecycletest.Returns(t, &fn.Reentrant, invoke)
	lifecycletest.Returns(t, &mon.Reentrant, invoke)
}
