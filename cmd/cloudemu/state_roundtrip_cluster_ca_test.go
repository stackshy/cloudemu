//go:build unix

package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/containerservice/armcontainerservice/v6"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/redhatopenshift/armredhatopenshift"
	"github.com/aws/aws-sdk-go-v2/aws"
	awseks "github.com/aws/aws-sdk-go-v2/service/eks"
	"google.golang.org/api/container/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// Rows S96a-d: the CA a cluster advertised before the round trip still
// verifies the chain the data plane serves after it, and a fresh read
// advertises the same CA. One row per managed Kubernetes flavour.

const (
	caCluster  = "rt-ca"
	caAKSGroup = "rt-rg-ca-aks"
	caAROGroup = "rt-rg-ca-aro"
	caGKEName  = gcpLocation + "/clusters/" + caCluster
)

var errNoCredentials = errors.New("the cluster lists no admin credentials")

func clusterCARows() []servetest.Case {
	return []servetest.Case{
		clusterCARow("eks", servetest.AWS, caEKSCreate, caEKSAccess),
		clusterCARow("aks", servetest.Azure, caAKSCreate, caAKSAccess),
		clusterCARow("aro", servetest.Azure, caAROCreate, caAROAccess),
		clusterCARow("gke", servetest.GCP, caGKECreate, caGKEAccess),
	}
}

func clusterCARow(
	flavour string, cloud servetest.Cloud, create func(context.Context, *servetest.Instance) error,
	access func(context.Context, *servetest.Instance) (*rest.Config, error),
) servetest.Case {
	return servetest.Case{
		Name: "k8s/cluster-ca/" + flavour, Clouds: []servetest.Cloud{cloud, servetest.K8s},
		Create: func(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
			if err := create(ctx, e.Inst); err != nil {
				return nil, err
			}

			a, err := access(ctx, e.Inst)
			if err != nil {
				return nil, err
			}

			return servetest.Ref{"ca": base64.StdEncoding.EncodeToString(a.CAData)}, nil
		},
		Read: func(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
			a, err := access(ctx, e.Inst)
			if err != nil {
				return nil, notFound(err, "ResourceNotFoundException")
			}

			before, err := base64.StdEncoding.DecodeString(r["ca"])
			if err != nil {
				return nil, err
			}

			if err := verifyDataPlane(a.Host, before); err != nil {
				return nil, fmt.Errorf("with the CA advertised at create: %w", err)
			}

			return servetest.Observed{"advertised": string(a.CAData), "reached": "true"}, nil
		},
		Want: servetest.Observed{"reached": "true"},
	}
}

// verifyDataPlane reads the server version with client-go, which trusts only caPEM.
func verifyDataPlane(endpoint string, caPEM []byte) error {
	cs, err := kubernetes.NewForConfig(sdkconfig.K8s(endpoint, caPEM, ""))
	if err != nil {
		return err
	}

	_, err = cs.Discovery().ServerVersion()

	return err
}

func caEKSCreate(ctx context.Context, inst *servetest.Instance) error {
	_, err := eksCluster(ctx, inst, caCluster)

	return err
}

func caEKSAccess(ctx context.Context, inst *servetest.Instance) (*rest.Config, error) {
	out, err := awsEKS(inst).DescribeCluster(ctx, &awseks.DescribeClusterInput{Name: aws.String(caCluster)})
	if err != nil {
		return nil, err
	}

	return eksConfig(out.Cluster)
}

func caAKSCreate(ctx context.Context, inst *servetest.Instance) error {
	if err := azGroup(ctx, inst, caAKSGroup, nil); err != nil {
		return err
	}

	c, err := armcontainerservice.NewManagedClustersClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return err
	}

	p, err := c.BeginCreateOrUpdate(ctx, caAKSGroup, caCluster, armcontainerservice.ManagedCluster{
		Location: to.Ptr(azLocation),
		Identity: &armcontainerservice.ManagedClusterIdentity{Type: to.Ptr(armcontainerservice.ResourceIdentityTypeSystemAssigned)},
		Properties: &armcontainerservice.ManagedClusterProperties{
			DNSPrefix: to.Ptr("rtca"),
			AgentPoolProfiles: []*armcontainerservice.ManagedClusterAgentPoolProfile{{
				Name: to.Ptr("system"), Count: to.Ptr[int32](1), VMSize: to.Ptr("Standard_D2s_v5"),
				Mode: to.Ptr(armcontainerservice.AgentPoolModeSystem),
			}},
		},
	}, nil)

	return azWait(ctx, p, err)
}

func caAKSAccess(ctx context.Context, inst *servetest.Instance) (*rest.Config, error) {
	c, err := armcontainerservice.NewManagedClustersClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return nil, err
	}

	out, err := c.ListClusterAdminCredentials(ctx, caAKSGroup, caCluster, nil)
	if err != nil {
		return nil, err
	}

	if len(out.Kubeconfigs) == 0 {
		return nil, errNoCredentials
	}

	return clientcmd.RESTConfigFromKubeConfig(out.Kubeconfigs[0].Value)
}

func caAROCreate(ctx context.Context, inst *servetest.Instance) error {
	if err := azGroup(ctx, inst, caAROGroup, nil); err != nil {
		return err
	}

	c, err := armredhatopenshift.NewOpenShiftClustersClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return err
	}

	p, err := c.BeginCreateOrUpdate(ctx, caAROGroup, caCluster, armredhatopenshift.OpenShiftCluster{
		Location: to.Ptr(azLocation),
		Properties: &armredhatopenshift.OpenShiftClusterProperties{
			ClusterProfile: &armredhatopenshift.ClusterProfile{Domain: to.Ptr("rtca"), Version: to.Ptr("4.16.0")},
		},
	}, nil)

	return azWait(ctx, p, err)
}

func caAROAccess(ctx context.Context, inst *servetest.Instance) (*rest.Config, error) {
	c, err := armredhatopenshift.NewOpenShiftClustersClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return nil, err
	}

	out, err := c.ListAdminCredentials(ctx, caAROGroup, caCluster, nil)
	if err != nil {
		return nil, err
	}

	kubeconfig, err := base64.StdEncoding.DecodeString(deref(out.Kubeconfig))
	if err != nil {
		return nil, err
	}

	return clientcmd.RESTConfigFromKubeConfig(kubeconfig)
}

func caGKECreate(ctx context.Context, inst *servetest.Instance) error {
	if err := gcpEnsureProject(ctx, inst, gcpProject); err != nil {
		return err
	}

	svc, err := container.NewService(ctx, gcpOpts(inst, "/")...)
	if err != nil {
		return err
	}

	_, err = svc.Projects.Locations.Clusters.Create(gcpLocation, &container.CreateClusterRequest{
		Cluster: &container.Cluster{Name: caCluster, InitialNodeCount: 1},
	}).Context(ctx).Do()

	return err
}

func caGKEAccess(ctx context.Context, inst *servetest.Instance) (*rest.Config, error) {
	svc, err := container.NewService(ctx, gcpOpts(inst, "/")...)
	if err != nil {
		return nil, err
	}

	cl, err := svc.Projects.Locations.Clusters.Get(caGKEName).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	ca, err := base64.StdEncoding.DecodeString(cl.MasterAuth.ClusterCaCertificate)
	if err != nil {
		return nil, err
	}

	return sdkconfig.K8s("https://"+cl.Endpoint, ca, ""), nil
}
