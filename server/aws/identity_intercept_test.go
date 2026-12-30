package aws_test

import (
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/drivertest"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// TestAuthLookupsAreNotIntercepted: with auth on, the interceptors of a
// library server see the signed call, not the lookups of the auth gate.
func TestAuthLookupsAreNotIntercepted(t *testing.T) {
	ctx := t.Context()
	spy := &drivertest.Spy{}
	cloud := cloudemu.NewAWS(config.WithEnforceAuth(), config.WithInterceptors(spy))

	_, err := cloud.IAM.Mock.CreateUser(ctx, iamdriver.UserConfig{Name: "caller"})
	require.NoError(t, err)

	key, err := cloud.IAM.Mock.CreateAccessKey(ctx, iamdriver.AccessKeyConfig{UserName: "caller"})
	require.NoError(t, err)

	pol, err := cloud.IAM.Mock.CreatePolicy(ctx, iamdriver.PolicyConfig{
		Name: "all", PolicyDocument: `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"*","Resource":"*"}]}`,
	})
	require.NoError(t, err)
	require.NoError(t, cloud.IAM.Mock.AttachUserPolicy(ctx, "caller", pol.ARN))

	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	c := sqs.NewFromConfig(sdkconfig.AWS(ts.URL, "us-east-1", key.AccessKeyID, key.SecretAccessKey, ""))

	_, err = c.ListQueues(ctx, &sqs.ListQueuesInput{})
	require.NoError(t, err)
	assert.Equal(t, []string{"ListQueues"}, spy.Take())
}
