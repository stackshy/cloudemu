package ecs_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsecs "github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
)

const pagedItems = 5

// TestSDK_ListServicesByNamespacePaginator pages the services of a Service
// Connect namespace two at a time. The change adds a service whose ARN sorts
// before the first page.
func TestSDK_ListServicesByNamespacePaginator(t *testing.T) {
	client := newECSClient(t)
	ctx := context.Background()
	netCfg := fargateSetup(t, client)

	create := func(name string) {
		if _, err := client.CreateService(ctx, &awsecs.CreateServiceInput{
			Cluster: aws.String("prod"), ServiceName: aws.String(name), TaskDefinition: aws.String("fg"),
			LaunchType: ecstypes.LaunchTypeFargate, NetworkConfiguration: netCfg,
			ServiceConnectConfiguration: &ecstypes.ServiceConnectConfiguration{Enabled: true, Namespace: aws.String("mesh")},
		}); err != nil {
			t.Fatalf("CreateService %s: %v", name, err)
		}
	}

	for i := range pagedItems {
		create(fmt.Sprintf("svc-%d", i))
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		p := awsecs.NewListServicesByNamespacePaginator(client, &awsecs.ListServicesByNamespaceInput{
			Namespace: aws.String("mesh"), MaxResults: aws.Int32(2),
		})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *awsecs.ListServicesByNamespaceOutput) []string {
			return o.ServiceArns
		})
	}, func([]string) { create("a-first") })
}

// TestSDK_ListServiceDeploymentsPaginator pages a service's deployments two at
// a time, newest first; the SDK has no paginator for it. The change starts a
// new deployment, which sorts before the first page.
func TestSDK_ListServiceDeploymentsPaginator(t *testing.T) {
	client := newECSClient(t)
	ctx := context.Background()
	netCfg := fargateSetup(t, client)

	if _, err := client.CreateService(ctx, &awsecs.CreateServiceInput{
		Cluster: aws.String("prod"), ServiceName: aws.String("web"), TaskDefinition: aws.String("fg"),
		LaunchType: ecstypes.LaunchTypeFargate, NetworkConfiguration: netCfg,
	}); err != nil {
		t.Fatalf("CreateService: %v", err)
	}

	deploy := func() {
		if _, err := client.UpdateService(ctx, &awsecs.UpdateServiceInput{
			Cluster: aws.String("prod"), Service: aws.String("web"), ForceNewDeployment: true,
		}); err != nil {
			t.Fatalf("UpdateService: %v", err)
		}
	}

	for range pagedItems {
		deploy()
	}

	drivertest.CheckKeyedPages(t, func() drivertest.Pager {
		return drivertest.TokenPager(func(token *string) ([]string, *string, error) {
			out, err := client.ListServiceDeployments(ctx, &awsecs.ListServiceDeploymentsInput{
				Cluster: aws.String("prod"), Service: aws.String("web"), MaxResults: aws.Int32(2), NextToken: token,
			})
			if err != nil {
				return nil, nil, err
			}

			ids := make([]string, 0, len(out.ServiceDeployments))
			for _, d := range out.ServiceDeployments {
				ids = append(ids, aws.ToString(d.ServiceDeploymentArn))
			}

			return ids, out.NextToken, nil
		})
	}, func([]string) { deploy() })

	if _, err := client.ListServiceDeployments(ctx, &awsecs.ListServiceDeploymentsInput{
		Cluster: aws.String("prod"), Service: aws.String("web"), NextToken: aws.String("not-a-token"),
	}); err == nil {
		t.Fatal("ListServiceDeployments accepted a bad NextToken")
	}
}
