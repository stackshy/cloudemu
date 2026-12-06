package transfer_test

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awstransfer "github.com/aws/aws-sdk-go-v2/service/transfer"
	transfertypes "github.com/aws/aws-sdk-go-v2/service/transfer/types"
)

var workflowIDRe = regexp.MustCompile(`^w-[a-z0-9]{17}$`)

const (
	testRole = "arn:aws:iam::123456789012:role/transfer"
	testSID  = "S-1-5-21-1234567890-123456789-1234567890-1234"
)

func newServerID(t *testing.T, c *awstransfer.Client, in *awstransfer.CreateServerInput) string {
	t.Helper()

	out, err := c.CreateServer(context.Background(), in)
	if err != nil {
		t.Fatalf("CreateServer: %v", err)
	}

	return aws.ToString(out.ServerId)
}

func TestSDKAccessLifecycle(t *testing.T) {
	ctx := context.Background()
	c := newTransferClient(t)
	id := newServerID(t, c, &awstransfer.CreateServerInput{})

	_, err := c.CreateAccess(ctx, &awstransfer.CreateAccessInput{
		ServerId: aws.String(id), ExternalId: aws.String(testSID),
		Role: aws.String(testRole), HomeDirectory: aws.String("/bucket/a"),
	})
	if err != nil {
		t.Fatalf("CreateAccess: %v", err)
	}

	_, err = c.CreateAccess(ctx, &awstransfer.CreateAccessInput{
		ServerId: aws.String(id), ExternalId: aws.String(testSID), Role: aws.String(testRole),
	})

	var exists *transfertypes.ResourceExistsException
	if !errors.As(err, &exists) {
		t.Fatalf("duplicate CreateAccess err = %v, want ResourceExistsException", err)
	}

	d, err := c.DescribeAccess(ctx, &awstransfer.DescribeAccessInput{ServerId: aws.String(id), ExternalId: aws.String(testSID)})
	if err != nil {
		t.Fatalf("DescribeAccess: %v", err)
	}

	if aws.ToString(d.Access.HomeDirectory) != "/bucket/a" || d.Access.HomeDirectoryType != transfertypes.HomeDirectoryTypePath {
		t.Fatalf("unexpected access: %+v", d.Access)
	}

	_, err = c.UpdateAccess(ctx, &awstransfer.UpdateAccessInput{
		ServerId: aws.String(id), ExternalId: aws.String(testSID), HomeDirectory: aws.String("/bucket/b"),
	})
	if err != nil {
		t.Fatalf("UpdateAccess: %v", err)
	}

	l, err := c.ListAccesses(ctx, &awstransfer.ListAccessesInput{ServerId: aws.String(id)})
	if err != nil || len(l.Accesses) != 1 || aws.ToString(l.Accesses[0].HomeDirectory) != "/bucket/b" {
		t.Fatalf("ListAccesses = %+v, %v", l, err)
	}

	// Deleting the server cascades its accesses.
	if _, err = c.DeleteServer(ctx, &awstransfer.DeleteServerInput{ServerId: aws.String(id)}); err != nil {
		t.Fatalf("DeleteServer: %v", err)
	}

	_, err = c.ListAccesses(ctx, &awstransfer.ListAccessesInput{ServerId: aws.String(id)})

	var nf *transfertypes.ResourceNotFoundException
	if !errors.As(err, &nf) {
		t.Fatalf("ListAccesses after server delete err = %v, want ResourceNotFoundException", err)
	}
}

func TestSDKAccessValidationAndDelete(t *testing.T) {
	ctx := context.Background()
	c := newTransferClient(t)
	id := newServerID(t, c, &awstransfer.CreateServerInput{})

	bad := []*awstransfer.CreateAccessInput{
		{ServerId: aws.String(id), ExternalId: aws.String("not-a-sid"), Role: aws.String(testRole)},
		{ServerId: aws.String(id), ExternalId: aws.String(testSID), Role: aws.String(testRole),
			HomeDirectoryType: transfertypes.HomeDirectoryTypeLogical},
		{ServerId: aws.String(id), ExternalId: aws.String(testSID), Role: aws.String(testRole),
			HomeDirectoryMappings: []transfertypes.HomeDirectoryMapEntry{{Entry: aws.String("/"), Target: aws.String("/b")}}},
		{ServerId: aws.String(id), ExternalId: aws.String(testSID), Role: aws.String(testRole), HomeDirectory: aws.String("relative")},
	}

	for i, in := range bad {
		_, err := c.CreateAccess(ctx, in)

		var ir *transfertypes.InvalidRequestException
		if !errors.As(err, &ir) {
			t.Fatalf("case %d: err = %v, want InvalidRequestException", i, err)
		}
	}

	_, err := c.CreateAccess(ctx, &awstransfer.CreateAccessInput{
		ServerId: aws.String("s-0000000000000000f"), ExternalId: aws.String(testSID), Role: aws.String(testRole),
	})

	var nf *transfertypes.ResourceNotFoundException
	if !errors.As(err, &nf) {
		t.Fatalf("CreateAccess on missing server err = %v", err)
	}

	_, err = c.DeleteAccess(ctx, &awstransfer.DeleteAccessInput{ServerId: aws.String(id), ExternalId: aws.String(testSID)})
	if !errors.As(err, &nf) {
		t.Fatalf("DeleteAccess missing err = %v", err)
	}
}

func TestSDKWorkflowLifecycleAndServerDetails(t *testing.T) {
	ctx := context.Background()
	c := newTransferClient(t)

	steps := []transfertypes.WorkflowStep{
		{
			Type: transfertypes.WorkflowStepTypeCopy,
			CopyStepDetails: &transfertypes.CopyStepDetails{
				Name:                    aws.String("copy"),
				OverwriteExisting:       transfertypes.OverwriteExistingTrue,
				SourceFileLocation:      aws.String("${original.file}"),
				DestinationFileLocation: &transfertypes.InputFileLocation{S3FileLocation: &transfertypes.S3InputFileLocation{Bucket: aws.String("b"), Key: aws.String("k/")}},
			},
		},
		{
			Type: transfertypes.WorkflowStepTypeTag,
			TagStepDetails: &transfertypes.TagStepDetails{
				Name: aws.String("tag"), Tags: []transfertypes.S3Tag{{Key: aws.String("k"), Value: aws.String("v")}},
			},
		},
	}

	cw, err := c.CreateWorkflow(ctx, &awstransfer.CreateWorkflowInput{
		Description: aws.String("my workflow"), Steps: steps,
		Tags: []transfertypes.Tag{{Key: aws.String("env"), Value: aws.String("dev")}},
	})
	if err != nil {
		t.Fatalf("CreateWorkflow: %v", err)
	}

	wid := aws.ToString(cw.WorkflowId)
	if !workflowIDRe.MatchString(wid) {
		t.Fatalf("WorkflowId %q", wid)
	}

	dw, err := c.DescribeWorkflow(ctx, &awstransfer.DescribeWorkflowInput{WorkflowId: aws.String(wid)})
	if err != nil {
		t.Fatalf("DescribeWorkflow: %v", err)
	}

	w := dw.Workflow
	if len(w.Steps) != 2 || w.Steps[0].CopyStepDetails == nil || len(w.Tags) != 1 ||
		aws.ToString(w.Arn) != "arn:aws:transfer:us-east-1:123456789012:workflow/"+wid {
		t.Fatalf("unexpected workflow: %+v", w)
	}

	tags, err := c.ListTagsForResource(ctx, &awstransfer.ListTagsForResourceInput{Arn: w.Arn})
	if err != nil || len(tags.Tags) != 1 {
		t.Fatalf("ListTagsForResource = %+v, %v", tags, err)
	}

	_, err = c.CreateWorkflow(ctx, &awstransfer.CreateWorkflowInput{
		Steps: []transfertypes.WorkflowStep{{Type: "BOGUS"}},
	})

	var ir *transfertypes.InvalidRequestException
	if !errors.As(err, &ir) {
		t.Fatalf("bad step err = %v, want InvalidRequestException", err)
	}

	wd := &transfertypes.WorkflowDetails{OnUpload: []transfertypes.WorkflowDetail{
		{WorkflowId: aws.String(wid), ExecutionRole: aws.String(testRole)},
	}}
	sid := newServerID(t, c, &awstransfer.CreateServerInput{WorkflowDetails: wd})

	ds, err := c.DescribeServer(ctx, &awstransfer.DescribeServerInput{ServerId: aws.String(sid)})
	if err != nil {
		t.Fatalf("DescribeServer: %v", err)
	}

	if ds.Server.WorkflowDetails == nil || len(ds.Server.WorkflowDetails.OnUpload) != 1 ||
		aws.ToString(ds.Server.WorkflowDetails.OnUpload[0].WorkflowId) != wid {
		t.Fatalf("WorkflowDetails not echoed: %+v", ds.Server.WorkflowDetails)
	}

	_, err = c.UpdateServer(ctx, &awstransfer.UpdateServerInput{
		ServerId:        aws.String(sid),
		WorkflowDetails: &transfertypes.WorkflowDetails{OnUpload: []transfertypes.WorkflowDetail{}},
	})
	if err != nil {
		t.Fatalf("UpdateServer detach: %v", err)
	}

	_, err = c.CreateServer(ctx, &awstransfer.CreateServerInput{WorkflowDetails: &transfertypes.WorkflowDetails{
		OnUpload: []transfertypes.WorkflowDetail{{WorkflowId: aws.String("w-00000000000000000"), ExecutionRole: aws.String(testRole)}},
	}})

	var nf *transfertypes.ResourceNotFoundException
	if !errors.As(err, &nf) {
		t.Fatalf("CreateServer with unknown workflow err = %v", err)
	}

	lw, err := c.ListWorkflows(ctx, &awstransfer.ListWorkflowsInput{})
	if err != nil || len(lw.Workflows) != 1 {
		t.Fatalf("ListWorkflows = %+v, %v", lw, err)
	}

	if _, err = c.DeleteWorkflow(ctx, &awstransfer.DeleteWorkflowInput{WorkflowId: aws.String(wid)}); err != nil {
		t.Fatalf("DeleteWorkflow: %v", err)
	}

	_, err = c.DescribeWorkflow(ctx, &awstransfer.DescribeWorkflowInput{WorkflowId: aws.String(wid)})
	if !errors.As(err, &nf) {
		t.Fatalf("DescribeWorkflow after delete err = %v", err)
	}
}
