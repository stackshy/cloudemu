package globalaccelerator_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awsga "github.com/aws/aws-sdk-go-v2/service/globalaccelerator"
	gatypes "github.com/aws/aws-sdk-go-v2/service/globalaccelerator/types"
)

func assertRefused[T error](t *testing.T, op string, err error) {
	t.Helper()

	var want T
	if !errors.As(err, &want) {
		t.Errorf("%s: error = %v, want %T", op, err, want)

		return
	}

	var resp *awshttp.ResponseError
	if !errors.As(err, &resp) || resp.HTTPStatusCode() != http.StatusBadRequest {
		t.Errorf("%s: error = %v, want HTTP 400", op, err)
	}
}

func portRange(from, to int32) []gatypes.PortRange {
	return []gatypes.PortRange{{FromPort: aws.Int32(from), ToPort: aws.Int32(to)}}
}

func TestSDKListenerAndEndpointGroupParameterValidation(t *testing.T) {
	ctx := context.Background()
	c := newClient(t)

	acc, err := c.CreateAccelerator(ctx, &awsga.CreateAcceleratorInput{Name: aws.String("web")})
	if err != nil {
		t.Fatalf("CreateAccelerator: %v", err)
	}

	accArn := acc.Accelerator.AcceleratorArn

	createListener := func(p gatypes.Protocol, r []gatypes.PortRange) (*awsga.CreateListenerOutput, error) {
		return c.CreateListener(ctx, &awsga.CreateListenerInput{AcceleratorArn: accArn, Protocol: p, PortRanges: r})
	}

	_, err = createListener("FOO", portRange(80, 80))
	assertRefused[*gatypes.InvalidArgumentException](t, "CreateListener FOO", err)

	_, err = createListener("TCP", portRange(443, 80))
	assertRefused[*gatypes.InvalidPortRangeException](t, "CreateListener 443-80", err)

	_, err = createListener("TCP", portRange(80, 70000))
	assertRefused[*gatypes.InvalidPortRangeException](t, "CreateListener 80-70000", err)

	ls, err := c.ListListeners(ctx, &awsga.ListListenersInput{AcceleratorArn: accArn})
	if err != nil {
		t.Fatalf("ListListeners: %v", err)
	}

	if len(ls.Listeners) != 0 {
		t.Errorf("refused requests left %d listeners", len(ls.Listeners))
	}

	lis, err := createListener("UDP", portRange(1, 65535))
	if err != nil {
		t.Fatalf("CreateListener: %v", err)
	}

	lisArn := lis.Listener.ListenerArn

	_, err = c.UpdateListener(ctx, &awsga.UpdateListenerInput{ListenerArn: lisArn, Protocol: "FOO"})
	assertRefused[*gatypes.InvalidArgumentException](t, "UpdateListener FOO", err)

	_, err = c.UpdateListener(ctx, &awsga.UpdateListenerInput{ListenerArn: lisArn, PortRanges: portRange(443, 80)})
	assertRefused[*gatypes.InvalidPortRangeException](t, "UpdateListener 443-80", err)

	createGroup := func(interval, threshold int32) (*awsga.CreateEndpointGroupOutput, error) {
		return c.CreateEndpointGroup(ctx, &awsga.CreateEndpointGroupInput{
			ListenerArn: lisArn, EndpointGroupRegion: aws.String("us-east-1"),
			HealthCheckIntervalSeconds: aws.Int32(interval), ThresholdCount: aws.Int32(threshold),
		})
	}

	_, err = createGroup(15, 3)
	assertRefused[*gatypes.InvalidArgumentException](t, "CreateEndpointGroup interval 15", err)

	_, err = createGroup(30, 99)
	assertRefused[*gatypes.InvalidArgumentException](t, "CreateEndpointGroup threshold 99", err)

	group, err := createGroup(10, 10)
	if err != nil {
		t.Fatalf("CreateEndpointGroup: %v", err)
	}

	groupArn := group.EndpointGroup.EndpointGroupArn

	_, err = c.UpdateEndpointGroup(ctx, &awsga.UpdateEndpointGroupInput{
		EndpointGroupArn: groupArn, HealthCheckIntervalSeconds: aws.Int32(15),
	})
	assertRefused[*gatypes.InvalidArgumentException](t, "UpdateEndpointGroup interval 15", err)

	_, err = c.UpdateEndpointGroup(ctx, &awsga.UpdateEndpointGroupInput{
		EndpointGroupArn: groupArn, ThresholdCount: aws.Int32(99),
	})
	assertRefused[*gatypes.InvalidArgumentException](t, "UpdateEndpointGroup threshold 99", err)
}
