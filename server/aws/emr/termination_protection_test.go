package emr_test

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/emr"
	emrtypes "github.com/aws/aws-sdk-go-v2/service/emr/types"
)

func runProtectedCluster(t *testing.T, c *emr.Client, protected bool) string {
	t.Helper()

	out, err := c.RunJobFlow(context.Background(), &emr.RunJobFlowInput{
		Name:         aws.String("protected"),
		ReleaseLabel: aws.String("emr-6.15.0"),
		Instances: &emrtypes.JobFlowInstancesConfig{
			InstanceCount:               aws.Int32(1),
			MasterInstanceType:          aws.String("m5.xlarge"),
			KeepJobFlowAliveWhenNoSteps: aws.Bool(true),
			TerminationProtected:        aws.Bool(protected),
		},
	})
	if err != nil {
		t.Fatalf("RunJobFlow: %v", err)
	}

	return aws.ToString(out.JobFlowId)
}

func describe(t *testing.T, c *emr.Client, id string) *emrtypes.Cluster {
	t.Helper()

	d, err := c.DescribeCluster(context.Background(), &emr.DescribeClusterInput{ClusterId: aws.String(id)})
	if err != nil {
		t.Fatalf("DescribeCluster: %v", err)
	}

	return d.Cluster
}

func TestSDKTerminationProtectionBlocksTerminate(t *testing.T) {
	c := newEMRClient(t)
	ctx := context.Background()
	id := runProtectedCluster(t, c, true)

	if !aws.ToBool(describe(t, c, id).TerminationProtected) {
		t.Fatal("RunJobFlow TerminationProtected not stored")
	}

	_, err := c.TerminateJobFlows(ctx, &emr.TerminateJobFlowsInput{JobFlowIds: []string{id}})
	if err == nil || !strings.Contains(err.Error(), "ValidationException") ||
		!strings.Contains(err.Error(), "termination protected") {
		t.Fatalf("TerminateJobFlows on protected cluster = %v, want ValidationException", err)
	}

	if st := describe(t, c, id).Status.State; st != emrtypes.ClusterStateWaiting {
		t.Fatalf("state = %s, want WAITING", st)
	}

	if _, err = c.SetTerminationProtection(ctx, &emr.SetTerminationProtectionInput{
		JobFlowIds: []string{id}, TerminationProtected: aws.Bool(false),
	}); err != nil {
		t.Fatalf("SetTerminationProtection: %v", err)
	}

	if aws.ToBool(describe(t, c, id).TerminationProtected) {
		t.Fatal("protection still set")
	}

	if _, err = c.TerminateJobFlows(ctx, &emr.TerminateJobFlowsInput{JobFlowIds: []string{id}}); err != nil {
		t.Fatalf("TerminateJobFlows: %v", err)
	}

	if st := describe(t, c, id).Status.State; st != emrtypes.ClusterStateTerminated {
		t.Fatalf("state = %s, want TERMINATED", st)
	}
}

func TestSDKTerminateProtectedIsAtomic(t *testing.T) {
	c := newEMRClient(t)
	free := runProtectedCluster(t, c, false)
	prot := runProtectedCluster(t, c, false)

	if _, err := c.SetTerminationProtection(context.Background(), &emr.SetTerminationProtectionInput{
		JobFlowIds: []string{prot}, TerminationProtected: aws.Bool(true),
	}); err != nil {
		t.Fatalf("SetTerminationProtection: %v", err)
	}

	_, err := c.TerminateJobFlows(context.Background(), &emr.TerminateJobFlowsInput{JobFlowIds: []string{free, prot}})
	if err == nil {
		t.Fatal("expected error")
	}

	if st := describe(t, c, free).Status.State; st != emrtypes.ClusterStateWaiting {
		t.Fatalf("unprotected cluster state = %s, want WAITING (call is all-or-nothing)", st)
	}
}

func TestSDKSetClusterFlags(t *testing.T) {
	c := newEMRClient(t)
	ctx := context.Background()
	id := runProtectedCluster(t, c, false)
	ids := []string{id}

	if _, err := c.SetVisibleToAllUsers(ctx, &emr.SetVisibleToAllUsersInput{
		JobFlowIds: ids, VisibleToAllUsers: aws.Bool(false),
	}); err != nil {
		t.Fatalf("SetVisibleToAllUsers: %v", err)
	}

	if _, err := c.SetUnhealthyNodeReplacement(ctx, &emr.SetUnhealthyNodeReplacementInput{
		JobFlowIds: ids, UnhealthyNodeReplacement: aws.Bool(true),
	}); err != nil {
		t.Fatalf("SetUnhealthyNodeReplacement: %v", err)
	}

	if _, err := c.SetKeepJobFlowAliveWhenNoSteps(ctx, &emr.SetKeepJobFlowAliveWhenNoStepsInput{
		JobFlowIds: ids, KeepJobFlowAliveWhenNoSteps: aws.Bool(false),
	}); err != nil {
		t.Fatalf("SetKeepJobFlowAliveWhenNoSteps: %v", err)
	}

	cl := describe(t, c, id)
	if aws.ToBool(cl.VisibleToAllUsers) || !aws.ToBool(cl.UnhealthyNodeReplacement) || !aws.ToBool(cl.AutoTerminate) {
		t.Fatalf("flags not applied: visible=%v unhealthy=%v autoTerminate=%v",
			cl.VisibleToAllUsers, cl.UnhealthyNodeReplacement, cl.AutoTerminate)
	}

	_, err := c.SetVisibleToAllUsers(ctx, &emr.SetVisibleToAllUsersInput{
		JobFlowIds: []string{"j-NOPE"}, VisibleToAllUsers: aws.Bool(true),
	})
	if err == nil {
		t.Fatal("expected error for unknown cluster")
	}
}
