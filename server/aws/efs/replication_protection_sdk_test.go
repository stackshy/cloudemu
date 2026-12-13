package efs_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsefs "github.com/aws/aws-sdk-go-v2/service/efs"
	efstypes "github.com/aws/aws-sdk-go-v2/service/efs/types"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

func sdkFS(t *testing.T, c *awsefs.Client, token string) *string {
	t.Helper()

	fs, err := c.CreateFileSystem(context.Background(), &awsefs.CreateFileSystemInput{CreationToken: aws.String(token)})
	if err != nil {
		t.Fatalf("CreateFileSystem %s: %v", token, err)
	}

	return fs.FileSystemId
}

func sdkProtection(t *testing.T, c *awsefs.Client, id *string) efstypes.ReplicationOverwriteProtection {
	t.Helper()

	out, err := c.DescribeFileSystems(context.Background(), &awsefs.DescribeFileSystemsInput{FileSystemId: id})
	if err != nil || len(out.FileSystems) != 1 {
		t.Fatalf("DescribeFileSystems: %v", err)
	}

	return out.FileSystems[0].FileSystemProtection.ReplicationOverwriteProtection
}

func sdkStatus(err error) int {
	var re *smithyhttp.ResponseError
	if errors.As(err, &re) {
		return re.HTTPStatusCode()
	}

	return 0
}

func sdkCreateRepl(c *awsefs.Client, src, dst *string) error {
	_, err := c.CreateReplicationConfiguration(context.Background(), &awsefs.CreateReplicationConfigurationInput{
		SourceFileSystemId: src, Destinations: []efstypes.DestinationToCreate{{FileSystemId: dst}},
	})

	return err
}

func TestSDKReplicationDestinationProtection(t *testing.T) {
	ctx := context.Background()
	c := newEFSClient(t)
	src, dst := sdkFS(t, c, "rp-src"), sdkFS(t, c, "rp-dst")

	var verr *efstypes.ValidationException

	err := sdkCreateRepl(c, src, dst)
	if !errors.As(err, &verr) || sdkStatus(err) != http.StatusBadRequest {
		t.Fatalf("ENABLED destination: want ValidationException 400, got %v", err)
	}

	if _, err = c.DescribeReplicationConfigurations(ctx, &awsefs.DescribeReplicationConfigurationsInput{FileSystemId: src}); err == nil {
		t.Fatal("failed create left a replication on the source")
	}

	if _, err = c.UpdateFileSystemProtection(ctx, &awsefs.UpdateFileSystemProtectionInput{
		FileSystemId: dst, ReplicationOverwriteProtection: efstypes.ReplicationOverwriteProtectionDisabled,
	}); err != nil {
		t.Fatal(err)
	}

	if err = sdkCreateRepl(c, src, dst); err != nil {
		t.Fatalf("DISABLED destination: %v", err)
	}

	if got := sdkProtection(t, c, dst); got != efstypes.ReplicationOverwriteProtectionReplicating {
		t.Fatalf("destination protection = %s, want REPLICATING", got)
	}

	var cerr *efstypes.ConflictException

	err = sdkCreateRepl(c, src, sdkFS(t, c, "rp-other"))
	if !errors.As(err, &cerr) || sdkStatus(err) != http.StatusConflict {
		t.Fatalf("second create from source: want ConflictException 409, got %v", err)
	}

	other := sdkFS(t, c, "rp-src2")

	err = sdkCreateRepl(c, other, dst)
	if !errors.As(err, &cerr) || sdkStatus(err) != http.StatusConflict {
		t.Fatalf("destination already replicating: want ConflictException 409, got %v", err)
	}

	if _, err = c.DeleteReplicationConfiguration(ctx, &awsefs.DeleteReplicationConfigurationInput{SourceFileSystemId: src}); err != nil {
		t.Fatal(err)
	}

	if got := sdkProtection(t, c, dst); got != efstypes.ReplicationOverwriteProtectionEnabled {
		t.Fatalf("after delete destination protection = %s, want ENABLED", got)
	}
}

func TestSDKReplicationSourceAsDestinationAndMultiDestination(t *testing.T) {
	c := newEFSClient(t)
	src := sdkFS(t, c, "rp2-src")

	var verr *efstypes.ValidationException

	if err := sdkCreateRepl(c, src, src); !errors.As(err, &verr) {
		t.Fatalf("source as destination: want ValidationException, got %v", err)
	}

	_, err := c.CreateReplicationConfiguration(context.Background(), &awsefs.CreateReplicationConfigurationInput{
		SourceFileSystemId: src,
		Destinations:       []efstypes.DestinationToCreate{{Region: aws.String("us-west-2")}, {Region: aws.String("eu-west-1")}},
	})
	if !errors.As(err, &verr) || sdkStatus(err) != http.StatusBadRequest {
		t.Fatalf("2 destinations: want ValidationException 400, got %v", err)
	}
}

func TestSDKDeleteReplicationConfigurationByDestination(t *testing.T) {
	ctx := context.Background()
	c := newEFSClient(t)
	src, dst, other := sdkFS(t, c, "dd-src"), sdkFS(t, c, "dd-dst"), sdkFS(t, c, "dd-other")

	if _, err := c.UpdateFileSystemProtection(ctx, &awsefs.UpdateFileSystemProtectionInput{
		FileSystemId: dst, ReplicationOverwriteProtection: efstypes.ReplicationOverwriteProtectionDisabled,
	}); err != nil {
		t.Fatal(err)
	}

	if err := sdkCreateRepl(c, src, dst); err != nil {
		t.Fatal(err)
	}

	var nf *efstypes.ReplicationNotFound

	_, err := c.DeleteReplicationConfiguration(ctx, &awsefs.DeleteReplicationConfigurationInput{SourceFileSystemId: other})
	if !errors.As(err, &nf) || sdkStatus(err) != http.StatusNotFound {
		t.Fatalf("not in replication: want ReplicationNotFound 404, got %v", err)
	}

	if _, err = c.DeleteReplicationConfiguration(ctx, &awsefs.DeleteReplicationConfigurationInput{SourceFileSystemId: dst}); err != nil {
		t.Fatalf("delete via destination id: %v", err)
	}

	if got := sdkProtection(t, c, dst); got != efstypes.ReplicationOverwriteProtectionEnabled {
		t.Fatalf("destination protection = %s, want ENABLED", got)
	}

	if _, err = c.DescribeReplicationConfigurations(ctx, &awsefs.DescribeReplicationConfigurationsInput{FileSystemId: src}); !errors.As(err, &nf) {
		t.Fatalf("source still has a replication: %v", err)
	}
}
