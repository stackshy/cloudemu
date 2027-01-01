package cloudrun

import (
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/cloudrun/driver"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

type functionInvokerFunc func(ctx context.Context, in sdrv.InvokeInput) (*sdrv.InvokeOutput, error)

func (f functionInvokerFunc) Invoke(ctx context.Context, in sdrv.InvokeInput) (*sdrv.InvokeOutput, error) {
	return f(ctx, in)
}

func TestInvokeFunctionBackedService(t *testing.T) {
	m := newMock(t, nil)
	ctx := context.Background()

	cfg := svcCfg()
	cfg.Annotations = map[string]string{driver.AnnotationFunctionID: "my_fn"}

	if _, err := m.CreateService(ctx, cfg); err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	var failure string

	m.SetFunctionInvoker(functionInvokerFunc(func(_ context.Context, in sdrv.InvokeInput) (*sdrv.InvokeOutput, error) {
		if in.FunctionName != "my_fn" {
			t.Fatalf("function = %q", in.FunctionName)
		}

		return &sdrv.InvokeOutput{StatusCode: 200, Payload: []byte("from function"), Error: failure}, nil
	}))

	resp, err := m.Invoke(ctx, cfg.Name, driver.InvokeRequest{})
	if err != nil || resp.StatusCode != 200 || string(resp.Body) != "from function" {
		t.Fatalf("Invoke = %+v, %v", resp, err)
	}

	failure = "boom"

	resp, err = m.Invoke(ctx, cfg.Name, driver.InvokeRequest{})
	if err != nil || resp.StatusCode != 500 || string(resp.Body) != "boom" {
		t.Fatalf("Invoke of a failing function = %+v, %v", resp, err)
	}
}
