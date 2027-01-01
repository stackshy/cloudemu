package elbv2_test

import (
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	elb "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbtypes "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
)

// TestSDKDuplicateListener: a second listener on a port of the load balancer
// is a DuplicateListener, also when an existing one moves there.
func TestSDKDuplicateListener(t *testing.T) {
	client := newSDKClient(t)
	lbARN, tgARN := setupLBAndTG(t, client, "dup-alb", "dup-tg")

	createForwardListener(t, client, lbARN, tgARN, 80)
	other := createForwardListener(t, client, lbARN, tgARN, 8080)

	_, createErr := client.CreateListener(t.Context(), &elb.CreateListenerInput{
		LoadBalancerArn: aws.String(lbARN), Protocol: elbtypes.ProtocolEnumHttp, Port: aws.Int32(80),
		DefaultActions: []elbtypes.Action{{Type: elbtypes.ActionTypeEnumForward, TargetGroupArn: aws.String(tgARN)}},
	})
	_, modifyErr := client.ModifyListener(t.Context(), &elb.ModifyListenerInput{
		ListenerArn: aws.String(other), Port: aws.Int32(80),
	})

	for op, err := range map[string]error{"CreateListener": createErr, "ModifyListener": modifyErr} {
		var dup *elbtypes.DuplicateListenerException
		if !errors.As(err, &dup) {
			t.Errorf("%s on a taken port: %v, want DuplicateListenerException", op, err)
		}
	}
}
