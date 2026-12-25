package resourcediscovery

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseSupportedARN(t *testing.T) {
	tests := []struct {
		name      string
		arn       string
		wantSvc   string
		wantType  string
		wantID    string
		wantErr   bool
		errSubstr string
	}{
		{name: "s3 bucket", arn: "arn:aws:s3:::my-bucket", wantSvc: "s3", wantID: "my-bucket"},
		{name: "dynamodb table", arn: "arn:aws:dynamodb:us-east-1:111:table/MyTable", wantSvc: "dynamodb", wantType: "table", wantID: "MyTable"},
		{name: "ec2 instance", arn: "arn:aws:ec2:us-east-1:111:instance/i-abc", wantSvc: "ec2", wantType: "instance", wantID: "i-abc"},
		{name: "ec2 volume", arn: "arn:aws:ec2:us-east-1:111:volume/vol-abc", wantSvc: "ec2", wantType: "volume", wantID: "vol-abc"},
		{name: "ec2 snapshot", arn: "arn:aws:ec2:us-east-1:111:snapshot/snap-abc", wantSvc: "ec2", wantType: "snapshot", wantID: "snap-abc"},
		{name: "ec2 image", arn: "arn:aws:ec2:us-east-1:111:image/ami-abc", wantSvc: "ec2", wantType: "image", wantID: "ami-abc"},
		{name: "vpc", arn: "arn:aws:ec2:us-east-1:111:vpc/vpc-abc", wantSvc: "ec2", wantType: "vpc", wantID: "vpc-abc"},
		{name: "subnet", arn: "arn:aws:ec2:us-east-1:111:subnet/subnet-abc", wantSvc: "ec2", wantType: "subnet", wantID: "subnet-abc"},
		{name: "security-group", arn: "arn:aws:ec2:us-east-1:111:security-group/sg-abc", wantSvc: "ec2", wantType: "security-group", wantID: "sg-abc"},
		{name: "lambda function", arn: "arn:aws:lambda:us-east-1:111:function:fn", wantSvc: "lambda", wantType: "function", wantID: "fn"},
		{name: "lambda function versioned", arn: "arn:aws:lambda:us-east-1:111:function:fn:2", wantSvc: "lambda", wantType: "function", wantID: "fn"},
		{name: "secrets manager", arn: "arn:aws:secretsmanager:us-east-1:111:secret:db-pw", wantSvc: "secretsmanager", wantType: "secret", wantID: "db-pw"},
		{name: "sns topic", arn: "arn:aws:sns:us-east-1:111:my-topic", wantSvc: "sns", wantID: "my-topic"},
		{name: "sqs queue", arn: "arn:aws:sqs:us-east-1:111:my-queue", wantSvc: "sqs", wantID: "my-queue"},
		{name: "ec2 unsupported type", arn: "arn:aws:ec2:us-east-1:111:natgateway/nat-abc", wantErr: true, errSubstr: "is not supported"},
		{name: "sns subscription rejected (real colon shape)", arn: "arn:aws:sns:us-east-1:111:MyTopic:8a21-uuid", wantErr: true, errSubstr: "expected SNS topic"},
		{name: "sns subscription rejected (mock slash shape)", arn: "arn:aws:sns:us-east-1:111:subscription/uuid", wantErr: true, errSubstr: "expected SNS topic"},
		{name: "kms unsupported service", arn: "arn:aws:kms:us-east-1:111:key/abc", wantErr: true, errSubstr: "not yet supported"},
		{name: "non-aws partition", arn: "arn:azure:s3:::x", wantErr: true, errSubstr: "only AWS ARNs"},
		{name: "malformed", arn: "not-an-arn", wantErr: true, errSubstr: "only AWS ARNs"},
		{name: "missing parts", arn: "arn:aws:s3", wantErr: true, errSubstr: "malformed ARN"},
		{name: "s3 object rejected", arn: "arn:aws:s3:::bkt/obj.txt", wantErr: true, errSubstr: "object ARNs are not supported"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseSupportedARN(tt.arn)
			if tt.wantErr {
				require.Error(t, err)
				assert.True(t, strings.Contains(err.Error(), tt.errSubstr),
					"error %q did not contain %q", err.Error(), tt.errSubstr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantSvc, got.service)
			assert.Equal(t, tt.wantType, got.resourceType)
			assert.Equal(t, tt.wantID, got.id)
		})
	}
}
