//go:build unix

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	ec2types "github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	ecrtypes "github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	kmstypes "github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/aws-sdk-go-v2/service/resourceexplorer2"
	rxtypes "github.com/aws/aws-sdk-go-v2/service/resourceexplorer2/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/savingsplans"
	"github.com/aws/aws-sdk-go-v2/service/servicequotas"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// awsRows are the AWS state round-trip rows.
func awsRows() []servetest.Case {
	return []servetest.Case{
		{Name: "aws/s3/bucket", Create: s3BucketCreate, Read: s3BucketRead, Check: s3BucketCheck, Want: s3BucketWant()},
		{
			Name: "aws/s3/metrics-configuration", Create: s3MetricsConfigCreate, Read: s3MetricsConfigRead,
			Want: servetest.Observed{"prefix": "docs/", "tags": "class=blue,env=prod", "all.filter": "none"},
		},
		{Name: "aws/iam/role", Create: iamRoleCreate, Read: iamRoleRead, Want: iamRoleWant()},
		{Name: "aws/ec2/vpc", Create: ec2VPCCreate, Read: ec2VPCRead, Want: ec2VPCWant()},
		{Name: "aws/dynamodb/table", Create: dynamoTableCreate, Read: dynamoTableRead, Want: dynamoTableWant()},
		{
			Name: "aws/dynamodb/transact-token", Create: transactTokenCreate, Read: transactTokenRead, Check: transactTokenCheck,
			Want: transactTokenWant(),
		},
		{Name: "aws/sqs/queue", Create: sqsQueueCreate, Read: sqsQueueRead, Check: sqsQueueCheck, Want: sqsQueueWant()},
		{
			Name: "aws/sqs/active-queues", Create: activeQueuesCreate, Read: activeQueuesRead, Check: activeQueuesCheck,
			Want: activeQueuesWant(), Flags: []string{"--tick-interval", "200ms"},
		},
		{Name: "aws/cloudwatch/metrics", Create: metricsCreate, Read: metricsRead, Check: metricsCheck, Want: metricsWant()},
		{Name: "aws/cloudtrail/failed-event", Create: failedEventCreate, Read: failedEventRead, Want: failedEventWant()},
		{Name: "aws/ocm/cluster", Create: ocmClusterCreate, Read: ocmClusterRead, Want: ocmClusterWant()},
		{Name: "aws/ec2/reserved-instance", Create: riCreate, Read: riRead, Want: riWant()},
		{Name: "aws/savingsplans/plan", Create: spCreate, Read: spRead, Check: spCheckOtherRegion, Want: spWant()},
		{
			Name: "aws/servicequotas/request-history", Create: quotaRequestCreate, Read: quotaRequestRead, Check: quotaRequestCheck,
			Want: quotaRequestWant(),
		},
		{Name: "aws/resourceexplorer2/view", Create: rxCreate, Read: rxRead, Want: rxWant()},
		{
			Name: "aws/resourceexplorer2/default-view", Create: rxDefaultViewCreate, Read: rxDefaultViewRead,
			Want: rxDefaultViewWant(),
		},
		{
			Name: "aws/sts/session", EnforceAuth: true, Create: stsSessionCreate, Read: stsSessionRead, Check: stsSessionCheck,
			Want: stsSessionWant(),
		},
		{Name: "aws/sts/two-roles", Create: stsTwoRolesCreate, Read: stsTwoRolesRead, Want: stsTwoRolesWant()},
		{Name: "aws/lambda/layer-bytes", Create: layerCreate, Read: layerRead, Check: layerCheck, Want: layerWant()},
		{
			Name: "aws/lambda/layer-download", Create: layerDownloadCreate, Read: layerDownloadRead, Check: layerDownloadCheck,
			Want: layerDownloadWant(),
		},
		{
			Name: "aws/s3/multipart-upload", Create: s3MultipartCreate, Read: s3MultipartRead, Check: s3MultipartCheck,
			Want: s3MultipartWant(),
		},
		{
			Name: "aws/ecr/layer-upload", Create: ecrUploadCreate, Read: ecrUploadRead, Check: ecrUploadCheck,
			Want: ecrUploadWant(),
		},
		{
			Name: "aws/ecr/auth-token", EnforceAuth: true, Create: ecrTokenCreate, Read: ecrTokenRead, Check: ecrTokenCheck,
			Want: servetest.Observed{"status": "200"},
		},
		{
			Name: "aws/kms/import-token", Create: kmsImportCreate, Read: kmsImportRead, Check: kmsImportCheck,
			Want: kmsImportWant(),
		},
	}
}

const (
	s3RowBucket = "rt-s3-bucket"
	s3RowKey    = "kept/object.txt"
	s3RowBody   = "body kept across the round trip"
	s3RowPolicy = `{"Version":"2012-10-17","Statement":[{"Sid":"AllowGet","Effect":"Allow","Principal":"*",` +
		`"Action":"s3:GetObject","Resource":"arn:aws:s3:::rt-s3-bucket/*"}]}`
)

func s3BucketCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := awsS3(e.Inst)
	b := aws.String(s3RowBucket)

	if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: b}); err != nil {
		return nil, err
	}

	if _, err := c.PutBucketTagging(ctx, &s3.PutBucketTaggingInput{Bucket: b, Tagging: &s3types.Tagging{TagSet: []s3types.Tag{
		{Key: aws.String("env"), Value: aws.String("prod")}, {Key: aws.String("team"), Value: aws.String("storage")},
	}}}); err != nil {
		return nil, err
	}

	if _, err := c.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: b, Policy: aws.String(s3RowPolicy)}); err != nil {
		return nil, err
	}

	if _, err := c.PutBucketEncryption(ctx, &s3.PutBucketEncryptionInput{
		Bucket: b,
		ServerSideEncryptionConfiguration: &s3types.ServerSideEncryptionConfiguration{Rules: []s3types.ServerSideEncryptionRule{{
			ApplyServerSideEncryptionByDefault: &s3types.ServerSideEncryptionByDefault{SSEAlgorithm: s3types.ServerSideEncryptionAes256},
		}}},
	}); err != nil {
		return nil, err
	}

	if _, err := c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: b, Key: aws.String(s3RowKey), Body: strings.NewReader(s3RowBody), ContentType: aws.String("text/plain"),
		Metadata: map[string]string{"owner": "rt"},
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"bucket": s3RowBucket, "key": s3RowKey}, nil
}

// s3MetricsConfigCreate puts two metrics configurations on a bucket: one with
// a filter of every kind, one without a filter.
func s3MetricsConfigCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	const bucket = "rt-s3-metrics"

	c := awsS3(e.Inst)

	if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		return nil, err
	}

	filter := &s3types.MetricsFilterMemberAnd{Value: s3types.MetricsAndOperator{
		Prefix: aws.String("docs/"),
		Tags: []s3types.Tag{
			{Key: aws.String("class"), Value: aws.String("blue")}, {Key: aws.String("env"), Value: aws.String("prod")},
		},
	}}
	if err := putS3MetricsConfig(ctx, c, bucket, "docs", filter); err != nil {
		return nil, err
	}

	return servetest.Ref{"bucket": bucket}, putS3MetricsConfig(ctx, c, bucket, "all", nil)
}

func s3MetricsConfigRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	list, err := awsS3(e.Inst).ListBucketMetricsConfigurations(ctx, &s3.ListBucketMetricsConfigurationsInput{Bucket: aws.String(r["bucket"])})
	if err != nil {
		return nil, notFound(err, "NoSuchBucket")
	}

	obs := servetest.Observed{}

	for _, cfg := range list.MetricsConfigurationList {
		and, ok := cfg.Filter.(*s3types.MetricsFilterMemberAnd)
		if !ok {
			obs[aws.ToString(cfg.Id)+".filter"] = "none"
			continue
		}

		pairs := make([]string, 0, len(and.Value.Tags))
		for _, tg := range and.Value.Tags {
			pairs = append(pairs, aws.ToString(tg.Key)+"="+aws.ToString(tg.Value))
		}

		obs["prefix"], obs["tags"] = aws.ToString(and.Value.Prefix), strings.Join(pairs, ",")
	}

	return obs, nil
}

// s3BucketWant is what s3BucketCreate wrote, as s3BucketRead reports it.
func s3BucketWant() servetest.Observed {
	return servetest.Observed{
		"encryption.0":       "AES256",
		"object.contentType": "text/plain",
		"object.meta.owner":  "rt",
		"object.size":        "31",
		"policy":             s3RowPolicy,
		"tags":               "env=prod,team=storage",
	}
}

func s3BucketRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := awsS3(e.Inst)
	b := aws.String(r["bucket"])

	if _, err := c.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: b}); err != nil {
		return nil, notFound(err, "NoSuchBucket", "NotFound")
	}

	obs := servetest.Observed{}

	list, err := c.ListBuckets(ctx, &s3.ListBucketsInput{})
	if err != nil {
		return nil, err
	}

	for _, lb := range list.Buckets {
		if aws.ToString(lb.Name) == r["bucket"] {
			obs["creationDate"] = aws.ToTime(lb.CreationDate).UTC().Format(time.RFC3339Nano)
		}
	}

	tags, err := c.GetBucketTagging(ctx, &s3.GetBucketTaggingInput{Bucket: b})
	if err != nil {
		return nil, err
	}

	pairs := make([]string, 0, len(tags.TagSet))
	for _, tg := range tags.TagSet {
		pairs = append(pairs, aws.ToString(tg.Key)+"="+aws.ToString(tg.Value))
	}

	slices.Sort(pairs)
	obs["tags"] = strings.Join(pairs, ",")

	pol, err := c.GetBucketPolicy(ctx, &s3.GetBucketPolicyInput{Bucket: b})
	if err != nil {
		return nil, err
	}

	obs["policy"] = aws.ToString(pol.Policy)

	enc, err := c.GetBucketEncryption(ctx, &s3.GetBucketEncryptionInput{Bucket: b})
	if err != nil {
		return nil, err
	}

	for i, rule := range enc.ServerSideEncryptionConfiguration.Rules {
		obs["encryption."+strconv.Itoa(i)] = string(rule.ApplyServerSideEncryptionByDefault.SSEAlgorithm)
	}

	head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: b, Key: aws.String(r["key"])})
	if err != nil {
		return nil, err
	}

	obs["object.etag"] = aws.ToString(head.ETag)
	obs["object.size"] = strconv.FormatInt(aws.ToInt64(head.ContentLength), 10)
	obs["object.contentType"] = aws.ToString(head.ContentType)
	obs["object.lastModified"] = aws.ToTime(head.LastModified).UTC().Format(time.RFC3339Nano)
	obs["object.meta.owner"] = head.Metadata["owner"]

	return obs, nil
}

// s3BucketCheck reads the object body back: a round trip must keep the bytes,
// not only the size.
func s3BucketCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	out, err := awsS3(e.Inst).GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(r["bucket"]), Key: aws.String(r["key"])})
	if err != nil {
		return err
	}

	defer out.Body.Close()

	body, err := io.ReadAll(out.Body)
	if err != nil {
		return err
	}

	if string(body) != s3RowBody {
		return fmt.Errorf("%w: object body %q, want %q", errMismatch, body, s3RowBody)
	}

	return nil
}

const (
	iamRowRole   = "rt-iam-role"
	iamRowTrust  = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"ec2.amazonaws.com"},"Action":"sts:AssumeRole"}]}`
	iamRowPolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"*"}]}`
	iamRowInline = "rt-inline"
)

func iamRoleCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := awsIAM(e.Inst)

	if _, err := c.CreateRole(ctx, &iam.CreateRoleInput{
		RoleName: aws.String(iamRowRole), AssumeRolePolicyDocument: aws.String(iamRowTrust),
		Description: aws.String("round trip role"), Path: aws.String("/rt/"),
		Tags: []iamtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}},
	}); err != nil {
		return nil, err
	}

	if _, err := c.PutRolePolicy(ctx, &iam.PutRolePolicyInput{
		RoleName: aws.String(iamRowRole), PolicyName: aws.String(iamRowInline), PolicyDocument: aws.String(iamRowPolicy),
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"role": iamRowRole}, nil
}

// iamRoleWant is what iamRoleCreate wrote, as iamRoleRead reports it.
func iamRoleWant() servetest.Observed {
	return servetest.Observed{
		"arn":              "arn:aws:iam::000000000000:role/rt/rt-iam-role",
		"description":      "round trip role",
		"inline.rt-inline": url.QueryEscape(iamRowPolicy),
		"path":             "/rt/",
		"tag.env":          "prod",
		"trust":            url.QueryEscape(iamRowTrust),
	}
}

func iamRoleRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := awsIAM(e.Inst)
	name := aws.String(r["role"])

	got, err := c.GetRole(ctx, &iam.GetRoleInput{RoleName: name})
	if err != nil {
		return nil, notFound(err, "NoSuchEntity")
	}

	role := got.Role
	obs := servetest.Observed{
		"roleId":      aws.ToString(role.RoleId),
		"arn":         aws.ToString(role.Arn),
		"path":        aws.ToString(role.Path),
		"createDate":  aws.ToTime(role.CreateDate).UTC().Format(time.RFC3339Nano),
		"description": aws.ToString(role.Description),
		"trust":       aws.ToString(role.AssumeRolePolicyDocument),
	}

	for _, tg := range role.Tags {
		obs["tag."+aws.ToString(tg.Key)] = aws.ToString(tg.Value)
	}

	pol, err := c.GetRolePolicy(ctx, &iam.GetRolePolicyInput{RoleName: name, PolicyName: aws.String(iamRowInline)})
	if err != nil {
		return nil, err
	}

	obs["inline."+aws.ToString(pol.PolicyName)] = aws.ToString(pol.PolicyDocument)

	return obs, nil
}

func ec2VPCCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := awsEC2(e.Inst)

	vpc, err := c.CreateVpc(ctx, &ec2.CreateVpcInput{
		CidrBlock: aws.String("10.20.0.0/16"),
		TagSpecifications: []ec2types.TagSpecification{{ResourceType: ec2types.ResourceTypeVpc, Tags: []ec2types.Tag{
			{Key: aws.String("Name"), Value: aws.String("rt-vpc")},
		}}},
	})
	if err != nil {
		return nil, err
	}

	vpcID := vpc.Vpc.VpcId

	sub, err := c.CreateSubnet(ctx, &ec2.CreateSubnetInput{
		VpcId: vpcID, CidrBlock: aws.String("10.20.1.0/24"), AvailabilityZone: aws.String(awsRegion + "a"),
	})
	if err != nil {
		return nil, err
	}

	sg, err := c.CreateSecurityGroup(ctx, &ec2.CreateSecurityGroupInput{
		GroupName: aws.String("rt-sg"), Description: aws.String("round trip"), VpcId: vpcID,
	})
	if err != nil {
		return nil, err
	}

	if _, err := c.AuthorizeSecurityGroupIngress(ctx, &ec2.AuthorizeSecurityGroupIngressInput{
		GroupId: sg.GroupId,
		IpPermissions: []ec2types.IpPermission{{
			IpProtocol: aws.String("tcp"), FromPort: aws.Int32(443), ToPort: aws.Int32(443),
			IpRanges: []ec2types.IpRange{{CidrIp: aws.String("10.0.0.0/8")}},
		}},
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"vpc": aws.ToString(vpcID), "subnet": aws.ToString(sub.Subnet.SubnetId), "sg": aws.ToString(sg.GroupId)}, nil
}

// ec2VPCWant is what ec2VPCCreate wrote, as ec2VPCRead reports it.
func ec2VPCWant() servetest.Observed {
	return servetest.Observed{
		"sg.ingress.0": "tcp 443-443 10.0.0.0/8",
		"sg.name":      "rt-sg",
		"subnet.az":    "us-east-1a",
		"subnet.cidr":  "10.20.1.0/24",
		"vpc.cidr":     "10.20.0.0/16",
		"vpc.tag.Name": "rt-vpc",
	}
}

func ec2VPCRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := awsEC2(e.Inst)

	vpcs, err := c.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{VpcIds: []string{r["vpc"]}})
	if err != nil {
		return nil, notFound(err, "InvalidVpcID.NotFound")
	}

	if len(vpcs.Vpcs) != 1 {
		return nil, fmt.Errorf("%w: DescribeVpcs %s returned %d VPCs", servetest.ErrNotFound, r["vpc"], len(vpcs.Vpcs))
	}

	v := vpcs.Vpcs[0]
	obs := servetest.Observed{
		"vpc.id": aws.ToString(v.VpcId), "vpc.cidr": aws.ToString(v.CidrBlock), "vpc.state": string(v.State),
		"vpc.dhcp": aws.ToString(v.DhcpOptionsId), "vpc.default": strconv.FormatBool(aws.ToBool(v.IsDefault)),
		"vpc.owner": aws.ToString(v.OwnerId),
	}

	for _, tg := range v.Tags {
		obs["vpc.tag."+aws.ToString(tg.Key)] = aws.ToString(tg.Value)
	}

	subs, err := c.DescribeSubnets(ctx, &ec2.DescribeSubnetsInput{SubnetIds: []string{r["subnet"]}})
	if err != nil {
		return nil, err
	}

	for _, s := range subs.Subnets {
		obs["subnet.id"], obs["subnet.cidr"] = aws.ToString(s.SubnetId), aws.ToString(s.CidrBlock)
		obs["subnet.az"], obs["subnet.vpc"] = aws.ToString(s.AvailabilityZone), aws.ToString(s.VpcId)
		obs["subnet.arn"] = aws.ToString(s.SubnetArn)
	}

	sgs, err := c.DescribeSecurityGroups(ctx, &ec2.DescribeSecurityGroupsInput{GroupIds: []string{r["sg"]}})
	if err != nil {
		return nil, err
	}

	for _, g := range sgs.SecurityGroups {
		obs["sg.id"], obs["sg.name"], obs["sg.vpc"] = aws.ToString(g.GroupId), aws.ToString(g.GroupName), aws.ToString(g.VpcId)

		for i, p := range g.IpPermissions {
			cidrs := make([]string, 0, len(p.IpRanges))
			for _, rg := range p.IpRanges {
				cidrs = append(cidrs, aws.ToString(rg.CidrIp))
			}

			obs["sg.ingress."+strconv.Itoa(i)] = fmt.Sprintf("%s %d-%d %s",
				aws.ToString(p.IpProtocol), aws.ToInt32(p.FromPort), aws.ToInt32(p.ToPort), strings.Join(cidrs, ","))
		}
	}

	return obs, nil
}

const dynamoRowTable = "rt-table"

func dynamoTableCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := awsDynamoDB(e.Inst)

	if _, err := c.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName: aws.String(dynamoRowTable),
		AttributeDefinitions: []ddbtypes.AttributeDefinition{
			{AttributeName: aws.String("pk"), AttributeType: ddbtypes.ScalarAttributeTypeS},
			{AttributeName: aws.String("owner"), AttributeType: ddbtypes.ScalarAttributeTypeS},
		},
		KeySchema:   []ddbtypes.KeySchemaElement{{AttributeName: aws.String("pk"), KeyType: ddbtypes.KeyTypeHash}},
		BillingMode: ddbtypes.BillingModePayPerRequest,
		GlobalSecondaryIndexes: []ddbtypes.GlobalSecondaryIndex{{
			IndexName:  aws.String("byOwner"),
			KeySchema:  []ddbtypes.KeySchemaElement{{AttributeName: aws.String("owner"), KeyType: ddbtypes.KeyTypeHash}},
			Projection: &ddbtypes.Projection{ProjectionType: ddbtypes.ProjectionTypeAll},
		}},
	}); err != nil {
		return nil, err
	}

	if _, err := c.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(dynamoRowTable),
		Item: map[string]ddbtypes.AttributeValue{
			"pk":    &ddbtypes.AttributeValueMemberS{Value: "item-1"},
			"owner": &ddbtypes.AttributeValueMemberS{Value: "alice"},
			"count": &ddbtypes.AttributeValueMemberN{Value: "3"},
			"photo": &ddbtypes.AttributeValueMemberB{Value: []byte("png")},
			"tags":  &ddbtypes.AttributeValueMemberSS{Value: []string{"a", "b"}},
			"sizes": &ddbtypes.AttributeValueMemberNS{Value: []string{"1", "2"}},
			"parts": &ddbtypes.AttributeValueMemberBS{Value: [][]byte{[]byte("x"), []byte("y")}},
		},
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"table": dynamoRowTable, "pk": "item-1"}, nil
}

// dynamoTableWant is what dynamoTableCreate wrote, as dynamoTableRead reports it.
func dynamoTableWant() servetest.Observed {
	return servetest.Observed{
		"arn":               "arn:aws:dynamodb:us-east-1:000000000000:table/rt-table",
		"gsi.byOwner.count": "1",
		"item.count":        "N:3",
		"item.owner":        "S:alice",
		"item.parts":        "BS:[x y]",
		"item.photo":        "B:png",
		"item.pk":           "S:item-1",
		"item.sizes":        "NS:[1 2]",
		"item.tags":         "SS:[a b]",
	}
}

func dynamoTableRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := awsDynamoDB(e.Inst)

	desc, err := c.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: aws.String(r["table"])})
	if err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	t := desc.Table
	obs := servetest.Observed{
		"arn": aws.ToString(t.TableArn), "id": aws.ToString(t.TableId), "status": string(t.TableStatus),
		"created": aws.ToTime(t.CreationDateTime).UTC().Format(time.RFC3339Nano),
	}

	for _, g := range t.GlobalSecondaryIndexes {
		obs["gsi."+aws.ToString(g.IndexName)] = string(g.IndexStatus) + " " + aws.ToString(g.IndexArn)
	}

	item, err := c.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(r["table"]), ConsistentRead: aws.Bool(true),
		Key: map[string]ddbtypes.AttributeValue{"pk": &ddbtypes.AttributeValueMemberS{Value: r["pk"]}},
	})
	if err != nil {
		return nil, err
	}

	for k, v := range item.Item {
		obs["item."+k] = dynamoValue(v)
	}

	byOwner, err := c.Query(ctx, &dynamodb.QueryInput{
		TableName: aws.String(r["table"]), IndexName: aws.String("byOwner"),
		KeyConditionExpression:    aws.String("#o = :o"),
		ExpressionAttributeNames:  map[string]string{"#o": "owner"},
		ExpressionAttributeValues: map[string]ddbtypes.AttributeValue{":o": &ddbtypes.AttributeValueMemberS{Value: "alice"}},
	})
	if err != nil {
		return nil, err
	}

	obs["gsi.byOwner.count"] = strconv.Itoa(int(byOwner.Count))

	return obs, nil
}

const (
	transactRowTable = "rt-transact"
	transactRowToken = "rt-transact-token-1"
)

func transactTokenCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := awsDynamoDB(e.Inst)

	if _, err := c.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName:            aws.String(transactRowTable),
		AttributeDefinitions: []ddbtypes.AttributeDefinition{{AttributeName: aws.String("pk"), AttributeType: ddbtypes.ScalarAttributeTypeS}},
		KeySchema:            []ddbtypes.KeySchemaElement{{AttributeName: aws.String("pk"), KeyType: ddbtypes.KeyTypeHash}},
		BillingMode:          ddbtypes.BillingModePayPerRequest,
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{}, transactAddOne(ctx, c)
}

// transactAddOne adds one to the row's counter in a transaction that always
// has the same client request token.
func transactAddOne(ctx context.Context, c *dynamodb.Client) error {
	_, err := c.TransactWriteItems(ctx, &dynamodb.TransactWriteItemsInput{
		ClientRequestToken: aws.String(transactRowToken),
		TransactItems: []ddbtypes.TransactWriteItem{{Update: &ddbtypes.Update{
			TableName: aws.String(transactRowTable), UpdateExpression: aws.String("ADD hits :one"),
			Key:                       map[string]ddbtypes.AttributeValue{"pk": &ddbtypes.AttributeValueMemberS{Value: "counter"}},
			ExpressionAttributeValues: map[string]ddbtypes.AttributeValue{":one": &ddbtypes.AttributeValueMemberN{Value: "1"}},
		}}},
	})

	return err
}

// transactTokenWant is what transactTokenCreate wrote, as transactTokenRead reports it.
func transactTokenWant() servetest.Observed { return servetest.Observed{"hits": "N:1"} }

func transactTokenRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	out, err := awsDynamoDB(e.Inst).GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(transactRowTable), ConsistentRead: aws.Bool(true),
		Key: map[string]ddbtypes.AttributeValue{"pk": &ddbtypes.AttributeValueMemberS{Value: "counter"}},
	})
	if err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	return servetest.Observed{"hits": dynamoValue(out.Item["hits"])}, nil
}

// transactTokenCheck retries the transaction after the round trip, well
// inside the 10 minutes a token counts: nothing is written.
func transactTokenCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	if err := transactAddOne(ctx, awsDynamoDB(e.Inst)); err != nil {
		return err
	}

	got, err := transactTokenRead(ctx, e, r)
	if err != nil {
		return err
	}

	if got["hits"] != transactTokenWant()["hits"] {
		return fmt.Errorf("%w: hits %s after a retry with the same token: a second write", errMismatch, got["hits"])
	}

	return nil
}

// dynamoValue renders the scalar attribute types the rows write.
func dynamoValue(v ddbtypes.AttributeValue) string {
	switch x := v.(type) {
	case *ddbtypes.AttributeValueMemberS:
		return "S:" + x.Value
	case *ddbtypes.AttributeValueMemberN:
		return "N:" + x.Value
	case *ddbtypes.AttributeValueMemberB:
		return fmt.Sprintf("B:%s", x.Value)
	case *ddbtypes.AttributeValueMemberSS:
		return fmt.Sprintf("SS:%v", x.Value)
	case *ddbtypes.AttributeValueMemberNS:
		return fmt.Sprintf("NS:%v", x.Value)
	case *ddbtypes.AttributeValueMemberBS:
		return fmt.Sprintf("BS:%s", x.Value)
	default:
		return fmt.Sprintf("%T", v)
	}
}

const (
	sqsRowQueue = "rt-queue"
	sqsRowBody  = "message kept across the round trip"
)

func sqsQueueCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := awsSQS(e.Inst)

	q, err := c.CreateQueue(ctx, &sqs.CreateQueueInput{
		QueueName: aws.String(sqsRowQueue),
		Attributes: map[string]string{
			string(sqstypes.QueueAttributeNameVisibilityTimeout):      "45",
			string(sqstypes.QueueAttributeNameMessageRetentionPeriod): "86400",
		},
		Tags: map[string]string{"env": "prod"},
	})
	if err != nil {
		return nil, err
	}

	if _, err := c.SendMessage(ctx, &sqs.SendMessageInput{QueueUrl: q.QueueUrl, MessageBody: aws.String(sqsRowBody)}); err != nil {
		return nil, err
	}

	return servetest.Ref{"url": aws.ToString(q.QueueUrl)}, nil
}

// sqsQueueWant is what sqsQueueCreate wrote, as sqsQueueRead reports it.
func sqsQueueWant() servetest.Observed {
	return servetest.Observed{
		"ApproximateNumberOfMessages": "1",
		"MessageRetentionPeriod":      "86400",
		"QueueArn":                    "arn:aws:sqs:us-east-1:000000000000:rt-queue",
		"VisibilityTimeout":           "45",
		"tag.env":                     "prod",
	}
}

func sqsQueueRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := awsSQS(e.Inst)

	attrs, err := c.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl: aws.String(r["url"]), AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameAll},
	})
	if err != nil {
		return nil, notFound(err, "AWS.SimpleQueueService.NonExistentQueue", "QueueDoesNotExist")
	}

	obs := servetest.Observed{}

	for _, k := range []sqstypes.QueueAttributeName{
		sqstypes.QueueAttributeNameQueueArn, sqstypes.QueueAttributeNameVisibilityTimeout,
		sqstypes.QueueAttributeNameMessageRetentionPeriod, sqstypes.QueueAttributeNameCreatedTimestamp,
		sqstypes.QueueAttributeNameApproximateNumberOfMessages,
	} {
		obs[string(k)] = attrs.Attributes[string(k)]
	}

	tags, err := c.ListQueueTags(ctx, &sqs.ListQueueTagsInput{QueueUrl: aws.String(r["url"])})
	if err != nil {
		return nil, err
	}

	for k, v := range tags.Tags {
		obs["tag."+k] = v
	}

	return obs, nil
}

// sqsQueueCheck receives the message: its body and checksum survive.
func sqsQueueCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	out, err := awsSQS(e.Inst).ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
		QueueUrl: aws.String(r["url"]), MaxNumberOfMessages: 1, WaitTimeSeconds: 1,
	})
	if err != nil {
		return err
	}

	if len(out.Messages) != 1 {
		return fmt.Errorf("%w: received %d messages, want 1", errMismatch, len(out.Messages))
	}

	m := out.Messages[0]
	sum := md5Hex(sqsRowBody)

	if aws.ToString(m.Body) != sqsRowBody || aws.ToString(m.MD5OfBody) != sum {
		return fmt.Errorf("%w: message %q (md5 %s), want %q (md5 %s)", errMismatch, aws.ToString(m.Body), aws.ToString(m.MD5OfBody), sqsRowBody, sum)
	}

	return nil
}

const (
	activeRowQueue = "rt-active-queue"
	activeRowWait  = 30 * time.Second
)

// activeQueuesCreate sends a message to a queue and waits for the first
// sample of its CloudWatch gauges, which only an active queue publishes.
func activeQueuesCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := awsSQS(e.Inst)

	q, err := c.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String(activeRowQueue)})
	if err != nil {
		return nil, err
	}

	if _, err := c.SendMessage(ctx, &sqs.SendMessageInput{QueueUrl: q.QueueUrl, MessageBody: aws.String(sqsRowBody)}); err != nil {
		return nil, err
	}

	return servetest.Ref{"queue": activeRowQueue}, awaitGaugeSamples(ctx, e, 0)
}

func activeQueuesWant() servetest.Observed { return servetest.Observed{"visible": "Maximum=1 Count"} }

// activeQueuesRead reads the gauge from CloudWatch only: an action on the
// queue would make it active.
func activeQueuesRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	points, err := visibleGauge(ctx, e)
	if err != nil {
		return nil, err
	}

	if len(points) == 0 {
		return nil, servetest.ErrNotFound
	}

	last := points[len(points)-1]

	return servetest.Observed{"visible": fmt.Sprintf("Maximum=%v %s", aws.ToFloat64(last.Maximum), last.Unit)}, nil
}

// activeQueuesCheck restores the state as if it were a minute old, when the
// next sample is due: the queue publishes it without any action on it.
func activeQueuesCheck(ctx context.Context, e *servetest.Env, _ servetest.Ref) error {
	before, err := visibleGauge(ctx, e)
	if err != nil {
		return err
	}

	state, err := e.Inst.Admin().Export(ctx)
	if err != nil {
		return err
	}

	if state, err = minuteOld(ctx, state); err != nil {
		return err
	}

	if err := restoreState(ctx, e.Inst, state); err != nil {
		return err
	}

	return awaitGaugeSamples(ctx, e, gaugeSamples(before))
}

// awaitGaugeSamples waits for more than n samples of the row's gauge.
func awaitGaugeSamples(ctx context.Context, e *servetest.Env, n float64) error {
	for deadline := time.Now().Add(activeRowWait); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		points, err := visibleGauge(ctx, e)
		if err != nil {
			return err
		}

		if gaugeSamples(points) > n {
			return nil
		}
	}

	return fmt.Errorf("%w: queue %s published no new gauge sample within %v", errMismatch, activeRowQueue, activeRowWait)
}

func gaugeSamples(points []cwtypes.Datapoint) float64 {
	n := 0.0
	for i := range points {
		n += aws.ToFloat64(points[i].SampleCount)
	}

	return n
}

// visibleGauge reads the minutes of ApproximateNumberOfMessagesVisible of the
// row's queue, oldest first.
func visibleGauge(ctx context.Context, e *servetest.Env) ([]cwtypes.Datapoint, error) {
	now := time.Now().UTC()

	out, err := awsCloudWatch(e.Inst).GetMetricStatistics(ctx, &cloudwatch.GetMetricStatisticsInput{
		Namespace: aws.String("AWS/SQS"), MetricName: aws.String("ApproximateNumberOfMessagesVisible"),
		Dimensions: []cwtypes.Dimension{{Name: aws.String("QueueName"), Value: aws.String(activeRowQueue)}},
		StartTime:  aws.Time(now.Add(-time.Hour)), EndTime: aws.Time(now.Add(time.Minute)), Period: aws.Int32(60),
		Statistics: []cwtypes.Statistic{cwtypes.StatisticMaximum, cwtypes.StatisticSampleCount},
	})
	if err != nil {
		return nil, err
	}

	slices.SortFunc(out.Datapoints, func(a, b cwtypes.Datapoint) int { return a.Timestamp.Compare(*b.Timestamp) })

	return out.Datapoints, nil
}

const ocmClustersPath = "/api/clusters_mgmt/v1/clusters"

const (
	cwRowNamespace = "RoundTrip"
	cwRowMetric    = "Latency"
	cwRowAlarm     = "rt-latency"
)

// metricsCreate puts a metric with values, a statistic set and a unit, and an
// alarm on it.
func metricsCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := awsCloudWatch(e.Inst)
	at := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	dims := []cwtypes.Dimension{{Name: aws.String("Shop"), Value: aws.String("a")}}

	if _, err := c.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{
		Namespace: aws.String(cwRowNamespace),
		MetricData: []cwtypes.MetricDatum{
			{
				MetricName: aws.String(cwRowMetric), Dimensions: dims, Unit: cwtypes.StandardUnitMilliseconds, Timestamp: &at,
				Values: []float64{10, 20, 40}, Counts: []float64{2, 1, 1},
			},
			{
				MetricName: aws.String(cwRowMetric), Unit: cwtypes.StandardUnitMilliseconds, Timestamp: &at,
				StatisticValues: &cwtypes.StatisticSet{
					SampleCount: aws.Float64(4), Sum: aws.Float64(100), Minimum: aws.Float64(5), Maximum: aws.Float64(50),
				},
			},
		},
	}); err != nil {
		return nil, err
	}

	_, err := c.PutMetricAlarm(ctx, &cloudwatch.PutMetricAlarmInput{
		AlarmName: aws.String(cwRowAlarm), Namespace: aws.String(cwRowNamespace), MetricName: aws.String(cwRowMetric), Dimensions: dims,
		ComparisonOperator: cwtypes.ComparisonOperatorGreaterThanThreshold, Threshold: aws.Float64(1_000), EvaluationPeriods: aws.Int32(1),
		Period: aws.Int32(3_600), Statistic: cwtypes.StatisticMaximum, TreatMissingData: aws.String("notBreaching"),
	})

	return servetest.Ref{"alarm": cwRowAlarm}, err
}

// metricsWant is what metricsCreate put, as metricsRead reports it.
func metricsWant() servetest.Observed {
	return servetest.Observed{
		"series.0": "SampleCount=4 Sum=80 Minimum=10 Maximum=40 p50=10 Milliseconds",
		"series.1": "SampleCount=4 Sum=100 Minimum=5 Maximum=50 p50=none Milliseconds",
	}
}

func metricsRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	c := awsCloudWatch(e.Inst)

	list, err := c.ListMetrics(ctx, &cloudwatch.ListMetricsInput{Namespace: aws.String(cwRowNamespace)})
	if err != nil {
		return nil, err
	}

	if len(list.Metrics) == 0 {
		return nil, servetest.ErrNotFound
	}

	obs := servetest.Observed{}

	for _, m := range list.Metrics {
		s, err := metricStatistics(ctx, c, m.Dimensions)
		if err != nil {
			return nil, err
		}

		// The series with the dimension is 0.
		obs["series."+strconv.Itoa(1-len(m.Dimensions))] = s
	}

	return obs, nil
}

// metricStatistics renders the last day of one series as a single datapoint.
func metricStatistics(ctx context.Context, c *cloudwatch.Client, dims []cwtypes.Dimension) (string, error) {
	const day = 24 * time.Hour

	now := time.Now().UTC()
	in := &cloudwatch.GetMetricStatisticsInput{
		Namespace: aws.String(cwRowNamespace), MetricName: aws.String(cwRowMetric), Dimensions: dims,
		StartTime: aws.Time(now.Add(-day)), EndTime: aws.Time(now.Add(day)), Period: aws.Int32(int32(2 * day / time.Second)),
		Statistics: cwtypes.Statistic("").Values(),
	}

	plain, err := c.GetMetricStatistics(ctx, in)
	if err != nil {
		return "", err
	}

	in.Statistics, in.ExtendedStatistics = nil, []string{"p50"}

	extended, err := c.GetMetricStatistics(ctx, in)
	if err != nil {
		return "", err
	}

	if len(plain.Datapoints) != 1 {
		return "", fmt.Errorf("%w: %d datapoints, want 1", errMismatch, len(plain.Datapoints))
	}

	p50 := "none"

	for _, dp := range extended.Datapoints {
		if v, ok := dp.ExtendedStatistics["p50"]; ok {
			p50 = fmt.Sprint(v)
		}
	}

	dp := plain.Datapoints[0]

	return fmt.Sprintf("SampleCount=%v Sum=%v Minimum=%v Maximum=%v p50=%s %s", aws.ToFloat64(dp.SampleCount), aws.ToFloat64(dp.Sum),
		aws.ToFloat64(dp.Minimum), aws.ToFloat64(dp.Maximum), p50, dp.Unit), nil
}

// metricsCheck puts a value over the threshold: the restored alarm still
// follows its metric.
func metricsCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	c := awsCloudWatch(e.Inst)

	if _, err := c.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{
		Namespace: aws.String(cwRowNamespace),
		MetricData: []cwtypes.MetricDatum{{
			MetricName: aws.String(cwRowMetric), Dimensions: []cwtypes.Dimension{{Name: aws.String("Shop"), Value: aws.String("a")}},
			Value: aws.Float64(2_000), Unit: cwtypes.StandardUnitMilliseconds,
		}},
	}); err != nil {
		return err
	}

	out, err := c.DescribeAlarms(ctx, &cloudwatch.DescribeAlarmsInput{AlarmNames: []string{r["alarm"]}})
	if err != nil {
		return err
	}

	if len(out.MetricAlarms) != 1 || out.MetricAlarms[0].StateValue != cwtypes.StateValueAlarm {
		return fmt.Errorf("%w: alarm after a breaching put = %+v", errMismatch, out.MetricAlarms)
	}

	return nil
}

// ocmClusterCreate drives the OCM REST API the rosa CLI uses, on the AWS
// listener.
func ocmClusterCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	b, err := restCall(ctx, e.Inst.HTTPClient(), http.MethodPost, e.Inst.URL[servetest.AWS]+ocmClustersPath,
		`{"name":"rt-rosa","region":{"id":"us-east-1"},"cloud_provider":{"id":"aws"},"product":{"id":"rosa"}}`,
		http.StatusCreated)
	if err != nil {
		return nil, err
	}

	obs, err := flatJSON(b)
	if err != nil {
		return nil, err
	}

	var id string
	if err := unquote(obs["id"], &id); err != nil {
		return nil, err
	}

	return servetest.Ref{"id": id}, nil
}

// ocmClusterWant is what ocmClusterCreate wrote, as ocmClusterRead reports it.
func ocmClusterWant() servetest.Observed {
	return servetest.Observed{
		"cloud_provider.id": `"aws"`,
		"name":              `"rt-rosa"`,
		"product.id":        `"rosa"`,
		"region.id":         `"us-east-1"`,
	}
}

func ocmClusterRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	b, err := restCall(ctx, e.Inst.HTTPClient(), http.MethodGet,
		e.Inst.URL[servetest.AWS]+ocmClustersPath+"/"+r["id"], "", http.StatusOK)
	if err != nil {
		return nil, err
	}

	return flatJSON(b)
}

// md5Hex is the digest SQS reports for a message body.
func md5Hex(s string) string {
	sum := md5.Sum([]byte(s)) //nolint:gosec // SQS's own body checksum, not a security use

	return hex.EncodeToString(sum[:])
}

func riCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := awsEC2(e.Inst)

	offs, err := c.DescribeReservedInstancesOfferings(ctx, &ec2.DescribeReservedInstancesOfferingsInput{})
	if err != nil {
		return nil, err
	}

	if len(offs.ReservedInstancesOfferings) == 0 {
		return nil, fmt.Errorf("%w: no reserved instance offerings", errMismatch)
	}

	out, err := c.PurchaseReservedInstancesOffering(ctx, &ec2.PurchaseReservedInstancesOfferingInput{
		InstanceCount: aws.Int32(2), ReservedInstancesOfferingId: offs.ReservedInstancesOfferings[0].ReservedInstancesOfferingId,
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"id": aws.ToString(out.ReservedInstancesId)}, nil
}

// riWant is what riCreate wrote, as riRead reports it.
func riWant() servetest.Observed {
	return servetest.Observed{
		"ri.InstanceCount": "2",
	}
}

func riRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	out, err := awsEC2(e.Inst).DescribeReservedInstances(ctx, &ec2.DescribeReservedInstancesInput{
		ReservedInstancesIds: []string{r["id"]},
	})
	if err != nil {
		return nil, notFound(err, "InvalidReservedInstancesId.NotFound", "InvalidParameterValue")
	}

	if len(out.ReservedInstances) == 0 {
		return nil, fmt.Errorf("%w: reserved instance %s", servetest.ErrNotFound, r["id"])
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "ri", out.ReservedInstances[0])
}

const spRowOffering = "sp-offering-compute-1yr-no"

func spCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	out, err := awsSavingsPlans(e.Inst, awsRegion).CreateSavingsPlan(ctx, &savingsplans.CreateSavingsPlanInput{
		SavingsPlanOfferingId: aws.String(spRowOffering), Commitment: aws.String("1.5"),
		Tags: map[string]string{"env": "rt"},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"id": aws.ToString(out.SavingsPlanId)}, nil
}

// spWant is what spCreate wrote, as spRead reports it.
func spWant() servetest.Observed {
	return servetest.Observed{
		"plan.Commitment": `"1.5"`,
		"plan.OfferingId": `"sp-offering-compute-1yr-no"`,
		"plan.Region":     `"us-east-1"`,
		"plan.Tags.env":   `"rt"`,
	}
}

func spRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	return spReadIn(ctx, e, r, awsRegion)
}

func spReadIn(ctx context.Context, e *servetest.Env, r servetest.Ref, region string) (servetest.Observed, error) {
	out, err := awsSavingsPlans(e.Inst, region).DescribeSavingsPlans(ctx, &savingsplans.DescribeSavingsPlansInput{
		SavingsPlanIds: []string{r["id"]},
	})
	if err != nil {
		return nil, err
	}

	if len(out.SavingsPlans) == 0 {
		return nil, fmt.Errorf("%w: savings plan %s in %s", servetest.ErrNotFound, r["id"], region)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "plan", out.SavingsPlans[0])
}

// spCheckOtherRegion reads the plan through another region: Savings Plans
// are account-wide, not regional.
func spCheckOtherRegion(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	home, err := spReadIn(ctx, e, r, awsRegion)
	if err != nil {
		return err
	}

	other, err := spReadIn(ctx, e, r, "eu-west-1")
	if err != nil {
		return err
	}

	if home["plan.savingsPlanArn"] != other["plan.savingsPlanArn"] {
		return fmt.Errorf("%w: plan ARN %s in eu-west-1, %s in %s", errMismatch,
			other["plan.savingsPlanArn"], home["plan.savingsPlanArn"], awsRegion)
	}

	return nil
}

const (
	quotaRowService = "vpc"
	quotaRowCode    = "L-F678F1CE" // VPCs per Region
)

func requestQuota(ctx context.Context, e *servetest.Env, code string, desired float64) (string, error) {
	out, err := awsServiceQuotas(e.Inst).RequestServiceQuotaIncrease(ctx, &servicequotas.RequestServiceQuotaIncreaseInput{
		ServiceCode: aws.String(quotaRowService), QuotaCode: aws.String(code), DesiredValue: aws.Float64(desired),
	})
	if err != nil {
		return "", err
	}

	return aws.ToString(out.RequestedQuota.Id), nil
}

func quotaRequestCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	id, err := requestQuota(ctx, e, quotaRowCode, 42)
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"id": id}, nil
}

// quotaRequestWant is what quotaRequestCreate wrote, as quotaRequestRead
// reports it.
func quotaRequestWant() servetest.Observed {
	return servetest.Observed{
		"request.DesiredValue": "42",
		"request.QuotaCode":    `"L-F678F1CE"`,
		"request.ServiceCode":  `"vpc"`,
		"request.Status":       `"APPROVED"`,
		"quota.Value":          "42",
	}
}

func quotaRequestRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := awsServiceQuotas(e.Inst)

	applied, err := c.GetServiceQuota(ctx, &servicequotas.GetServiceQuotaInput{
		ServiceCode: aws.String(quotaRowService), QuotaCode: aws.String(quotaRowCode),
	})
	if err != nil {
		return nil, err
	}

	out, err := c.ListRequestedServiceQuotaChangeHistory(ctx,
		&servicequotas.ListRequestedServiceQuotaChangeHistoryInput{ServiceCode: aws.String(quotaRowService)})
	if err != nil {
		return nil, err
	}

	ids := make([]string, 0, len(out.RequestedQuotas))

	for i := range out.RequestedQuotas {
		q := out.RequestedQuotas[i]
		if aws.ToString(q.Id) == r["id"] && aws.ToString(q.QuotaCode) == quotaRowCode {
			obs := servetest.Observed{}
			if err := observe(obs, "quota", applied.Quota); err != nil {
				return nil, err
			}

			return obs, observe(obs, "request", q)
		}

		ids = append(ids, aws.ToString(q.Id))
	}

	return nil, fmt.Errorf("%w: quota request %s: RequestedQuotas %v", servetest.ErrNotFound, r["id"], ids)
}

// quotaRequestCheck asks for another increase after the round trip: it must
// not reuse the id of a request made before it.
func quotaRequestCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	id, err := requestQuota(ctx, e, "L-407747CB", 300)
	if err != nil {
		return err
	}

	if id == r["id"] {
		return fmt.Errorf("%w: a new quota request got id %s, which an earlier request has", errMismatch, id)
	}

	return nil
}

func rxCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := awsResourceExplorer(e.Inst)

	idx, err := c.CreateIndex(ctx, &resourceexplorer2.CreateIndexInput{Tags: map[string]string{"env": "rt"}})
	if err != nil {
		return nil, err
	}

	view, err := c.CreateView(ctx, &resourceexplorer2.CreateViewInput{
		ViewName:           aws.String("rt-view"),
		IncludedProperties: []rxtypes.IncludedProperty{{Name: aws.String("tags")}},
		Filters:            &rxtypes.SearchFilter{FilterString: aws.String("service:s3")},
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"index": aws.ToString(idx.Arn), "view": aws.ToString(view.View.ViewArn)}, nil
}

// rxWant is what rxCreate wrote, as rxRead reports it.
func rxWant() servetest.Observed {
	return servetest.Observed{
		"view.Filters.FilterString":      `"service:s3"`,
		"view.IncludedProperties.0.Name": `"tags"`,
		"view.ViewName":                  `"rt-view"`,
	}
}

func rxRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := awsResourceExplorer(e.Inst)

	view, err := c.GetView(ctx, &resourceexplorer2.GetViewInput{ViewArn: aws.String(r["view"])})
	if err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	obs := servetest.Observed{}
	if err := observe(obs, "view", view.View); err != nil {
		return nil, err
	}

	idx, err := c.GetIndex(ctx, &resourceexplorer2.GetIndexInput{})
	if err != nil {
		return nil, fmt.Errorf("index: %w", err)
	}

	obs["index.arn"] = aws.ToString(idx.Arn)
	obs["index.type"] = string(idx.Type)
	obs["index.state"] = string(idx.State)
	obs["index.createdAt"] = aws.ToTime(idx.CreatedAt).UTC().String()

	return obs, nil
}

// rxDefaultViewCreate makes two views and moves the default from the first to
// the second. A region has one default view, so no other row sets it.
func rxDefaultViewCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := awsResourceExplorer(e.Inst)

	var last string

	for _, name := range []string{"rt-first", "rt-default"} {
		view, err := c.CreateView(ctx, &resourceexplorer2.CreateViewInput{ViewName: aws.String(name)})
		if err != nil {
			return nil, err
		}

		last = aws.ToString(view.View.ViewArn)
		if _, err := c.AssociateDefaultView(ctx, &resourceexplorer2.AssociateDefaultViewInput{ViewArn: aws.String(last)}); err != nil {
			return nil, err
		}
	}

	return servetest.Ref{"view": last}, nil
}

// rxDefaultViewWant is what rxDefaultViewCreate wrote, as rxDefaultViewRead
// reports it.
func rxDefaultViewWant() servetest.Observed {
	return servetest.Observed{"defaultView": "rt-default"}
}

func rxDefaultViewRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := awsResourceExplorer(e.Inst)

	def, err := c.GetDefaultView(ctx, &resourceexplorer2.GetDefaultViewInput{})
	if err != nil {
		return nil, err
	}

	if arn := aws.ToString(def.ViewArn); arn != r["view"] {
		return nil, fmt.Errorf("%w: default view is %q, want %s", servetest.ErrNotFound, arn, r["view"])
	}

	view, err := c.GetView(ctx, &resourceexplorer2.GetViewInput{ViewArn: def.ViewArn})
	if err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	return servetest.Observed{
		"defaultView": aws.ToString(view.View.ViewName), "arn": aws.ToString(view.View.ViewArn),
	}, nil
}

const (
	layerRowName   = "rt-layer"
	layerRowBefore = "rt-layer-fn-before" // created before the round trip
	layerRowAfter  = "rt-layer-fn-after"
)

// zipOf builds a deployment package holding one file.
func zipOf(name, body string) ([]byte, error) {
	var buf bytes.Buffer

	zw := zip.NewWriter(&buf)

	w, err := zw.Create(name)
	if err != nil {
		return nil, err
	}

	if _, err := w.Write([]byte(body)); err != nil {
		return nil, err
	}

	if err := zw.Close(); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

// layerCreate publishes a layer and creates a function that imports it.
func layerCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	content, err := zipOf("python/helper.py", "def greet():\n    return 'kept across the round trip'\n")
	if err != nil {
		return nil, err
	}

	out, err := awsLambda(e.Inst).PublishLayerVersion(ctx, &lambda.PublishLayerVersionInput{
		LayerName: aws.String(layerRowName), Content: &lambdatypes.LayerVersionContentInput{ZipFile: content},
		CompatibleRuntimes: []lambdatypes.Runtime{lambdatypes.RuntimePython312},
	})
	if err != nil {
		return nil, err
	}

	r := servetest.Ref{
		"arn": aws.ToString(out.LayerVersionArn), "version": strconv.FormatInt(out.Version, 10),
		"size": strconv.Itoa(len(content)),
	}

	return r, layerFunction(ctx, e, layerRowBefore, r["arn"])
}

// layerWant is what layerCreate wrote, as layerRead reports it.
func layerWant() servetest.Observed {
	return servetest.Observed{
		"function.Handler":           `"index.handler"`,
		"function.Layers.0.Arn":      `"arn:aws:lambda:us-east-1:000000000000:layer:rt-layer:1"`,
		"layer.CompatibleRuntimes.0": `"python3.12"`,
		"layer.LayerArn":             `"arn:aws:lambda:us-east-1:000000000000:layer:rt-layer"`,
		"layer.Version":              "1",
	}
}

func layerRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	v, err := strconv.ParseInt(r["version"], 10, 64)
	if err != nil {
		return nil, err
	}

	out, err := awsLambda(e.Inst).GetLayerVersion(ctx, &lambda.GetLayerVersionInput{
		LayerName: aws.String(layerRowName), VersionNumber: aws.Int64(v),
	})
	if err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	fn, err := awsLambda(e.Inst).GetFunctionConfiguration(ctx, &lambda.GetFunctionConfigurationInput{
		FunctionName: aws.String(layerRowBefore),
	})
	if err != nil {
		return nil, notFound(err, "ResourceNotFoundException")
	}

	obs := servetest.Observed{}

	// Every read signs a new link to the zip.
	if err := observe(obs, "layer", out, "ResultMetadata", "Content.Location"); err != nil {
		return nil, err
	}

	return obs, observe(obs, "function", fn, "ResultMetadata")
}

// layerFunctionZip is the package of the functions that import the layer.
func layerFunctionZip() ([]byte, error) {
	return zipOf("index.py", "def handler(event, context):\n    return 'ok'\n")
}

func layerFunction(ctx context.Context, e *servetest.Env, name, layerARN string) error {
	code, err := layerFunctionZip()
	if err != nil {
		return err
	}

	_, err = awsLambda(e.Inst).CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName: aws.String(name), Runtime: lambdatypes.RuntimePython312, Handler: aws.String("index.handler"),
		Role:   aws.String("arn:aws:iam::000000000000:role/rt-lambda"),
		Code:   &lambdatypes.FunctionCode{ZipFile: code},
		Layers: []string{layerARN},
	})

	return err
}

// layerCheck creates a second function that imports the layer after the round
// trip. Both functions report the size and hash of their own zip, without the
// layer, and the layer's real size.
func layerCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	if err := layerFunction(ctx, e, layerRowAfter, r["arn"]); err != nil {
		return err
	}

	code, err := layerFunctionZip()
	if err != nil {
		return err
	}

	sum := sha256.Sum256(code)
	want := fmt.Sprintf("function CodeSize %d, CodeSha256 %s, layer CodeSize [%s]",
		len(code), base64.StdEncoding.EncodeToString(sum[:]), r["size"])

	for _, name := range []string{layerRowBefore, layerRowAfter} {
		fn, err := awsLambda(e.Inst).GetFunctionConfiguration(ctx, &lambda.GetFunctionConfigurationInput{FunctionName: aws.String(name)})
		if err != nil {
			return err
		}

		sizes := make([]int64, 0, len(fn.Layers))
		for _, l := range fn.Layers {
			sizes = append(sizes, l.CodeSize)
		}

		got := fmt.Sprintf("function CodeSize %d, CodeSha256 %s, layer CodeSize %d", fn.CodeSize, aws.ToString(fn.CodeSha256), sizes)
		if got != want {
			return fmt.Errorf("%w: %s: %s, want %s", errMismatch, name, got, want)
		}
	}

	return nil
}

const layerDownloadName = "rt-layer-download"

func layerDownloadZip() ([]byte, error) {
	return zipOf("python/downloaded.py", "def greet():\n    return 'downloaded'\n")
}

func layerDownloadCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	content, err := layerDownloadZip()
	if err != nil {
		return nil, err
	}

	_, err = awsLambda(e.Inst).PublishLayerVersion(ctx, &lambda.PublishLayerVersionInput{
		LayerName: aws.String(layerDownloadName), Content: &lambdatypes.LayerVersionContentInput{ZipFile: content},
	})

	return servetest.Ref{}, err
}

func layerDownloadWant() servetest.Observed { return servetest.Observed{"layer.Version": "1"} }

// layerDownloadRead leaves out the link: every read signs a new one.
func layerDownloadRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	out, err := layerDownloadVersion(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "layer", out, "ResultMetadata", "Content.Location")
}

func layerDownloadVersion(ctx context.Context, inst *servetest.Instance) (*lambda.GetLayerVersionOutput, error) {
	out, err := awsLambda(inst).GetLayerVersion(ctx, &lambda.GetLayerVersionInput{
		LayerName: aws.String(layerDownloadName), VersionNumber: aws.Int64(1),
	})

	return out, notFound(err, "ResourceNotFoundException")
}

// layerDownloadCheck downloads the layer the way a user does, with a plain GET
// of Content.Location.
func layerDownloadCheck(ctx context.Context, e *servetest.Env, _ servetest.Ref) error {
	out, err := layerDownloadVersion(ctx, e.Inst)
	if err != nil {
		return err
	}

	return wantLayerDownload(ctx, e.Inst, out.Content)
}

// wantLayerDownload fetches the link of a layer version without credentials
// and compares the zip with the hash Lambda reports.
func wantLayerDownload(ctx context.Context, inst *servetest.Instance, content *lambdatypes.LayerVersionContentOutput) error {
	resp, err := rawCall(ctx, inst, http.MethodGet, aws.ToString(content.Location), "", nil)
	if err != nil {
		return err
	}

	if err := resp.want("GET Content.Location", http.StatusOK); err != nil {
		return err
	}

	sum := sha256.Sum256(resp.Body)
	if got := base64.StdEncoding.EncodeToString(sum[:]); got != aws.ToString(content.CodeSha256) {
		return fmt.Errorf("%w: the %d bytes at Content.Location hash to %s, want CodeSha256 %s",
			errMismatch, len(resp.Body), got, aws.ToString(content.CodeSha256))
	}

	return nil
}

const (
	stsRowRole    = "rt-sts-role"
	stsRowRoleARN = "arn:aws:iam::" + rowAccount + ":role/" + stsRowRole
	stsRowTrust   = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::` + rowAccount +
		`:root"},"Action":"sts:AssumeRole"}]}`
)

// stsSessionCreate assumes a role as a seeded IAM user and keeps the temporary
// credentials.
func stsSessionCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := seedAWSKey(ctx, e.Inst); err != nil {
		return nil, err
	}

	cfg := awsConfig(e.Inst, awsRegion, seededAWSKey)

	if _, err := iam.NewFromConfig(cfg).CreateRole(ctx, &iam.CreateRoleInput{
		RoleName: aws.String(stsRowRole), AssumeRolePolicyDocument: aws.String(stsRowTrust),
	}); err != nil {
		return nil, err
	}

	out, err := sts.NewFromConfig(cfg).AssumeRole(ctx, &sts.AssumeRoleInput{
		RoleArn: aws.String(stsRowRoleARN), RoleSessionName: aws.String("rt"),
	})
	if err != nil {
		return nil, err
	}

	return servetest.Ref{
		"id":     aws.ToString(out.Credentials.AccessKeyId),
		"secret": aws.ToString(out.Credentials.SecretAccessKey),
		"token":  aws.ToString(out.Credentials.SessionToken),
		"userID": aws.ToString(out.AssumedRoleUser.AssumedRoleId),
	}, nil
}

// stsSessionWant is the assumed role, as stsSessionRead reports it.
func stsSessionWant() servetest.Observed {
	return servetest.Observed{
		"account": rowAccount,
		"arn":     "arn:aws:sts::" + rowAccount + ":assumed-role/" + stsRowRole + "/rt",
	}
}

func stsSessionRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	return stsCallerIdentity(ctx, e, awsRegion, r["id"], r["secret"], r["token"])
}

func stsCallerIdentity(ctx context.Context, e *servetest.Env, region, id, secret, token string) (servetest.Observed, error) {
	out, err := sts.NewFromConfig(sdkconfig.AWS(e.Inst.URL[servetest.AWS], region, id, secret, token)).
		GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return nil, notFound(err, "InvalidClientTokenId")
	}

	return servetest.Observed{
		"account": aws.ToString(out.Account), "arn": aws.ToString(out.Arn), "userId": aws.ToString(out.UserId),
	}, nil
}

// stsTwoRolesCreate assumes two roles, one after the other, on a server that
// does not enforce auth.
func stsTwoRolesCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := sts.NewFromConfig(awsConfig(e.Inst, awsRegion, fakeAWSKey))
	ref := servetest.Ref{}

	for _, role := range []string{"role-a", "role-b"} {
		if _, err := awsIAM(e.Inst).CreateRole(ctx, &iam.CreateRoleInput{
			RoleName: aws.String(role), AssumeRolePolicyDocument: aws.String(stsRowTrust),
		}); err != nil {
			return nil, err
		}

		out, err := c.AssumeRole(ctx, &sts.AssumeRoleInput{
			RoleArn: aws.String("arn:aws:iam::" + rowAccount + ":role/" + role), RoleSessionName: aws.String("s-" + role),
		})
		if err != nil {
			return nil, err
		}

		ref[role+".id"] = aws.ToString(out.Credentials.AccessKeyId)
		ref[role+".secret"] = aws.ToString(out.Credentials.SecretAccessKey)
		ref[role+".token"] = aws.ToString(out.Credentials.SessionToken)
	}

	return ref, nil
}

// stsTwoRolesWant is each role's own identity, as stsTwoRolesRead reports it.
func stsTwoRolesWant() servetest.Observed {
	return servetest.Observed{
		"role-a": "arn:aws:sts::" + rowAccount + ":assumed-role/role-a/s-role-a",
		"role-b": "arn:aws:sts::" + rowAccount + ":assumed-role/role-b/s-role-b",
	}
}

// stsTwoRolesRead asks who each session is. Without auth a key id that STS does
// not know is a made-up user, so the session is gone then.
func stsTwoRolesRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	obs := servetest.Observed{}

	for _, role := range []string{"role-a", "role-b"} {
		who, err := stsCallerIdentity(ctx, e, awsRegion, r[role+".id"], r[role+".secret"], r[role+".token"])
		if err != nil {
			return nil, err
		}

		if !strings.Contains(who["arn"], ":assumed-role/") {
			return nil, fmt.Errorf("%w: the session of %s is %s", servetest.ErrNotFound, role, who["arn"])
		}

		obs[role] = who["arn"]
	}

	return obs, nil
}

// stsSessionCheck uses the session in another region, and with a wrong secret
// and a wrong token.
func stsSessionCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	got, err := stsCallerIdentity(ctx, e, "eu-west-1", r["id"], r["secret"], r["token"])
	if err != nil {
		return err
	}

	if got["userId"] != r["userID"] {
		return fmt.Errorf("%w: UserId %s in eu-west-1, AssumeRole returned %s", errMismatch, got["userId"], r["userID"])
	}

	_, err = stsCallerIdentity(ctx, e, awsRegion, r["id"], "not-the-secret", r["token"])
	if err := wantAPIError("GetCallerIdentity with a wrong secret", err, http.StatusForbidden, "SignatureDoesNotMatch"); err != nil {
		return err
	}

	_, err = stsCallerIdentity(ctx, e, awsRegion, r["id"], r["secret"], "not-the-token")

	return wantAPIError("GetCallerIdentity with a wrong session token", err, http.StatusForbidden, "InvalidClientTokenId")
}

const (
	s3UploadBucket = "rt-s3-multipart"
	s3UploadKey    = "big/object.bin"
	s3UploadPart   = "the one part sent before the round trip"
)

// s3MultipartCreate starts a multipart upload and sends one part.
func s3MultipartCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := awsS3(e.Inst)
	b, k := aws.String(s3UploadBucket), aws.String(s3UploadKey)

	if _, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: b}); err != nil {
		return nil, err
	}

	up, err := c.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: b, Key: k, ContentType: aws.String("text/plain"), Tagging: aws.String("env=prod"),
	})
	if err != nil {
		return nil, err
	}

	if _, err := c.UploadPart(ctx, &s3.UploadPartInput{
		Bucket: b, Key: k, UploadId: up.UploadId, PartNumber: aws.Int32(1), Body: strings.NewReader(s3UploadPart),
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"upload": aws.ToString(up.UploadId)}, nil
}

// s3MultipartWant is what s3MultipartCreate wrote, as s3MultipartRead reports it.
func s3MultipartWant() servetest.Observed {
	return servetest.Observed{
		"part.1.etag": fmt.Sprintf(`"%x"`, md5.Sum([]byte(s3UploadPart))),
		"part.1.size": strconv.Itoa(len(s3UploadPart)),
		"upload.key":  s3UploadKey,
	}
}

func s3MultipartRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c := awsS3(e.Inst)
	b := aws.String(s3UploadBucket)

	parts, err := c.ListParts(ctx, &s3.ListPartsInput{Bucket: b, Key: aws.String(s3UploadKey), UploadId: aws.String(r["upload"])})
	if err != nil {
		return nil, notFound(err, "NoSuchUpload")
	}

	obs := servetest.Observed{}

	for _, p := range parts.Parts {
		pre := fmt.Sprintf("part.%d.", aws.ToInt32(p.PartNumber))
		obs[pre+"etag"], obs[pre+"size"] = aws.ToString(p.ETag), strconv.FormatInt(aws.ToInt64(p.Size), 10)
	}

	ups, err := c.ListMultipartUploads(ctx, &s3.ListMultipartUploadsInput{Bucket: b})
	if err != nil {
		return nil, err
	}

	for _, u := range ups.Uploads {
		if aws.ToString(u.UploadId) == r["upload"] {
			obs["upload.key"], obs["upload.initiated"] = aws.ToString(u.Key), fmtTime(u.Initiated)
		}
	}

	return obs, nil
}

// s3MultipartCheck completes the upload and reads the object, which has the
// content type and tags given when the upload started.
func s3MultipartCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	c := awsS3(e.Inst)
	b, k := aws.String(s3UploadBucket), aws.String(s3UploadKey)

	if _, err := c.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: b, Key: k, UploadId: aws.String(r["upload"]),
		MultipartUpload: &s3types.CompletedMultipartUpload{Parts: []s3types.CompletedPart{
			{PartNumber: aws.Int32(1), ETag: aws.String(s3MultipartWant()["part.1.etag"])},
		}},
	}); err != nil {
		return err
	}

	out, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: b, Key: k})
	if err != nil {
		return err
	}
	defer out.Body.Close()

	body, err := io.ReadAll(out.Body)
	if err != nil {
		return err
	}

	tags, err := c.GetObjectTagging(ctx, &s3.GetObjectTaggingInput{Bucket: b, Key: k})
	if err != nil {
		return err
	}

	got := fmt.Sprintf("%s, type %s", body, aws.ToString(out.ContentType))
	for _, tg := range tags.TagSet {
		got += fmt.Sprintf(", tag %s=%s", aws.ToString(tg.Key), aws.ToString(tg.Value))
	}

	if want := s3UploadPart + ", type text/plain, tag env=prod"; got != want {
		return fmt.Errorf("%w: object %q, want %q", errMismatch, got, want)
	}

	return nil
}

const (
	ecrUploadRepo  = "rt/layer-upload"
	ecrUploadFirst = "first half of a layer, "
	ecrUploadLast  = "second half"
)

func awsECR(inst *servetest.Instance) *ecr.Client {
	return ecr.NewFromConfig(awsConfig(inst, awsRegion, fakeAWSKey))
}

func ecrLayerPart(ctx context.Context, e *servetest.Env, uploadID, part string, first int) error {
	_, err := awsECR(e.Inst).UploadLayerPart(ctx, &ecr.UploadLayerPartInput{
		RepositoryName: aws.String(ecrUploadRepo), UploadId: aws.String(uploadID), LayerPartBlob: []byte(part),
		PartFirstByte: aws.Int64(int64(first)), PartLastByte: aws.Int64(int64(first + len(part) - 1)),
	})

	return err
}

// ecrUploadCreate opens a layer upload and sends the first of its two parts.
func ecrUploadCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := awsECR(e.Inst)

	if _, err := c.CreateRepository(ctx, &ecr.CreateRepositoryInput{
		RepositoryName: aws.String(ecrUploadRepo), ImageTagMutability: ecrtypes.ImageTagMutabilityImmutable,
	}); err != nil {
		return nil, err
	}

	up, err := c.InitiateLayerUpload(ctx, &ecr.InitiateLayerUploadInput{RepositoryName: aws.String(ecrUploadRepo)})
	if err != nil {
		return nil, err
	}

	id := aws.ToString(up.UploadId)

	return servetest.Ref{"upload": id}, ecrLayerPart(ctx, e, id, ecrUploadFirst, 0)
}

// ecrUploadWant is what ecrUploadCreate wrote, as ecrUploadRead reports it.
func ecrUploadWant() servetest.Observed {
	return servetest.Observed{"repo.RepositoryName": strconv.Quote(ecrUploadRepo), "repo.ImageTagMutability": `"IMMUTABLE"`}
}

// ecrUploadRead reads the repository: no ECR operation reads an open upload.
func ecrUploadRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	out, err := awsECR(e.Inst).DescribeRepositories(ctx, &ecr.DescribeRepositoriesInput{RepositoryNames: []string{ecrUploadRepo}})
	if err != nil {
		return nil, notFound(err, "RepositoryNotFoundException")
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "repo", out.Repositories[0])
}

// ecrUploadCheck sends the last part and completes the upload with the digest
// of the whole layer.
func ecrUploadCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	if err := ecrLayerPart(ctx, e, r["upload"], ecrUploadLast, len(ecrUploadFirst)); err != nil {
		return err
	}

	c := awsECR(e.Inst)
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(ecrUploadFirst+ecrUploadLast)))

	if _, err := c.CompleteLayerUpload(ctx, &ecr.CompleteLayerUploadInput{
		RepositoryName: aws.String(ecrUploadRepo), UploadId: aws.String(r["upload"]), LayerDigests: []string{digest},
	}); err != nil {
		return err
	}

	out, err := c.BatchCheckLayerAvailability(ctx, &ecr.BatchCheckLayerAvailabilityInput{
		RepositoryName: aws.String(ecrUploadRepo), LayerDigests: []string{digest},
	})
	if err != nil {
		return err
	}

	if len(out.Layers) != 1 || out.Layers[0].LayerAvailability != ecrtypes.LayerAvailabilityAvailable {
		return fmt.Errorf("%w: layers %+v, want %s available", errMismatch, out.Layers, digest)
	}

	return nil
}

func awsKMS(inst *servetest.Instance) *kms.Client {
	return kms.NewFromConfig(awsConfig(inst, awsRegion, fakeAWSKey))
}

// kmsImportCreate gets import parameters for an EXTERNAL key and wraps 32
// bytes of key material with them.
func kmsImportCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	c := awsKMS(e.Inst)

	key, err := c.CreateKey(ctx, &kms.CreateKeyInput{Origin: kmstypes.OriginTypeExternal, Description: aws.String("rt import")})
	if err != nil {
		return nil, err
	}

	params, err := c.GetParametersForImport(ctx, &kms.GetParametersForImportInput{
		KeyId: key.KeyMetadata.KeyId, WrappingAlgorithm: kmstypes.AlgorithmSpecRsaesOaepSha256,
		WrappingKeySpec: kmstypes.WrappingKeySpecRsa2048,
	})
	if err != nil {
		return nil, err
	}

	pub, err := x509.ParsePKIXPublicKey(params.PublicKey)
	if err != nil {
		return nil, err
	}

	rsaPub, ok := pub.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("%w: wrapping key is a %T, want RSA", errUnexpected, pub)
	}

	wrapped, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, rsaPub, bytes.Repeat([]byte("k"), 32), nil)
	if err != nil {
		return nil, err
	}

	return servetest.Ref{
		"key": aws.ToString(key.KeyMetadata.KeyId), "token": base64.StdEncoding.EncodeToString(params.ImportToken),
		"wrapped": base64.StdEncoding.EncodeToString(wrapped),
	}, nil
}

// kmsImportWant is what kmsImportCreate wrote, as kmsImportRead reports it.
func kmsImportWant() servetest.Observed {
	return servetest.Observed{
		"key.Description": `"rt import"`, "key.KeyState": `"PendingImport"`, "key.Origin": `"EXTERNAL"`,
	}
}

func kmsImportRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	out, err := awsKMS(e.Inst).DescribeKey(ctx, &kms.DescribeKeyInput{KeyId: aws.String(r["key"])})
	if err != nil {
		return nil, notFound(err, "NotFoundException")
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "key", out.KeyMetadata)
}

// kmsImportCheck imports the wrapped material with the token and uses the key.
func kmsImportCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	c := awsKMS(e.Inst)

	token, err := base64.StdEncoding.DecodeString(r["token"])
	if err != nil {
		return err
	}

	wrapped, err := base64.StdEncoding.DecodeString(r["wrapped"])
	if err != nil {
		return err
	}

	if _, err := c.ImportKeyMaterial(ctx, &kms.ImportKeyMaterialInput{
		KeyId: aws.String(r["key"]), ImportToken: token, EncryptedKeyMaterial: wrapped,
		ExpirationModel: kmstypes.ExpirationModelTypeKeyMaterialDoesNotExpire,
	}); err != nil {
		return err
	}

	_, err = c.Encrypt(ctx, &kms.EncryptInput{KeyId: aws.String(r["key"]), Plaintext: []byte("imported")})

	return err
}

const failedEventTable = "rt-failed-event"

// failedEventCreate leaves a failed call in the CloudTrail event history.
func failedEventCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	_, err := awsDynamoDB(e.Inst).DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(failedEventTable)})

	return servetest.Ref{}, wantAPIError("DeleteTable", err, http.StatusBadRequest, "ResourceNotFoundException")
}

// failedEventWant is the event of failedEventCreate, as failedEventRead reports it.
func failedEventWant() servetest.Observed {
	return servetest.Observed{"code": "ResourceNotFoundException"}
}

func failedEventRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	events, err := trailEvents(ctx, e.Inst, "DeleteTable")
	if err != nil {
		return nil, err
	}

	for _, ev := range events {
		if strings.Contains(ev.ErrorMessage, failedEventTable) {
			return servetest.Observed{"code": ev.ErrorCode, "message": ev.ErrorMessage}, nil
		}
	}

	return nil, fmt.Errorf("event of the failed DeleteTable: %w", servetest.ErrNotFound)
}
