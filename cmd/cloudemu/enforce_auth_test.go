//go:build unix

package main

import (
	"bufio"
	"cmp"
	"context"
	"crypto/md5" //nolint:gosec // the OCI key fingerprint format
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/bigtable"
	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	awseks "github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/oracle/oci-go-sdk/v65/identity"
	gcpiam "google.golang.org/api/iam/v1"
	"google.golang.org/api/option"
	storagev1 "google.golang.org/api/storage/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestServeEnforceAuth holds the --enforce-auth rows: each cloud's
// authentication answers through real clients, and the admin control plane.
func TestServeEnforceAuth(t *testing.T) {
	runServeRows(t, enforceAuthRows())
}

// enforceAuthRows are the rows of TestServeEnforceAuth.
func enforceAuthRows() []serveRow {
	auth := []servetest.Option{servetest.WithEnforceAuth("")}

	return []serveRow{
		{Name: "aws/auth/unsigned", Opts: auth, Run: awsUnsignedRejected},
		{Name: "aws/auth/seeded-key", Opts: auth, Run: awsSeededKeyWorks},
		{Name: "aws/auth/bad-signature", Opts: auth, Run: awsBadSignature},
		{Name: "aws/auth/s3-shape", Opts: auth, Run: awsS3AuthShape},
		{Name: "aws/auth/lambda-shape", Opts: auth, Run: awsLambdaAuthShape},
		{Name: "aws/auth/eks-shape", Opts: auth, Run: awsEKSAuthShape},
		{Name: "aws/auth/dynamodb-shape", Opts: auth, Run: awsDynamoDBAuthShape},
		{Name: "aws/auth/query-forms", Opts: auth, Run: awsQueryFormsAuthorized},
		{Name: "aws/auth/ecr-registry-basic", Opts: auth, Run: awsRegistryBasic},
		{Name: "aws/auth/lambda-layer-download", Opts: auth, Run: awsLayerDownloadUnsigned},
		{Name: "aws/auth/unknown-route-unauthenticated", Opts: auth, Run: awsUnknownRouteUnauthenticated},
		{Name: "aws/auth/ocm-shape", Opts: auth, Run: ocmAuthShape},
		{Name: "aws/auth/ocm-tokens", Opts: auth, Run: ocmTokens},
		{Name: "azure/auth/bearer", Opts: auth, Run: azureBearer},
		{Name: "azure/auth/poll-url", Opts: auth, Run: azurePollNeedsToken},
		{Name: "azure/auth/unknown-route-unauthenticated", Opts: auth, Run: azureUnknownRouteUnauthenticated},
		{Name: "gcp/auth/bearer", Opts: auth, Run: gcpBearer},
		{Name: "gcp/auth/unknown-route-unauthenticated", Opts: auth, Run: gcpUnknownRouteUnauthenticated},
		{
			Name: "gcp/auth/grpc", Opts: append(auth, servetest.WithProviders(servetest.GCP, servetest.GCPGRPC)), Run: grpcNeedsToken,
		},
		{
			Name: "gcp/auth/grpc-token-after-reset", Opts: append(auth, servetest.WithProviders(servetest.GCP, servetest.GCPGRPC)),
			Run: grpcTokenAfterReset,
		},
		{
			Name: "openshift/auth/oauth",
			Opts: append(auth, servetest.WithProviders(servetest.Azure, servetest.K8s)),
			Run:  openshiftOAuthToken,
		},
		{
			Name: "openshift/auth/oauth-wrong-password",
			Opts: append(auth, servetest.WithProviders(servetest.Azure, servetest.K8s)),
			Run:  oauthWrongPassword,
		},
		{
			Name: "openshift/auth/oauth-kubeadmin",
			Opts: append(auth, servetest.WithProviders(servetest.Azure, servetest.K8s)),
			Run:  oauthKubeadmin,
		},
		{
			Name: "openshift/auth/oauth-htpasswd-user",
			Opts: append(auth, servetest.WithProviders(servetest.AWS, servetest.K8s)),
			Run:  oauthHTPasswdUser,
		},
		{Name: "admin/auth", Leg: servetest.LegOther, Opts: auth, Run: adminAuth},
		{
			Name: "k8s/auth/eks-get-token",
			Opts: append(auth, servetest.WithProviders(servetest.AWS, servetest.K8s)),
			Run:  eksGetTokenAccepted,
		},
		{
			Name: "oci/auth/unsigned",
			Opts: append(auth, servetest.WithProviders(servetest.OCI)),
			Run:  ociUnsignedRejected,
		},
		{
			Name: "oci/auth/signed-key",
			Opts: append(auth, servetest.WithProviders(servetest.OCI)),
			Run:  ociSignedKeyWorks,
		},
		{
			Name: "oci/auth/public-bucket",
			Opts: append(auth, servetest.WithProviders(servetest.OCI)),
			Run:  ociPublicBucketAnonymous,
		},
		{
			Name: "k8s/auth/anonymous",
			Opts: append(auth, servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.GCP, servetest.K8s)),
			Run:  k8sAnonymousRefused,
		},
		{
			Name: "k8s/auth/kubeconfig-token",
			Opts: append(auth, servetest.WithProviders(servetest.Azure, servetest.K8s)),
			Run:  k8sKubeconfigToken,
		},
		{
			Name: "k8s/auth/kubectl",
			Opts: append(auth, servetest.WithProviders(servetest.Azure, servetest.K8s)),
			Run:  k8sKubectlToken,
		},
		{
			Name: "k8s/auth/cloud-port",
			Opts: append(auth, servetest.WithProviders(servetest.Azure, servetest.K8s)),
			Run:  k8sCloudPortNeedsClusterToken,
		},
		{
			Name: "k8s/auth/every-cloud-port",
			Opts: append(auth, servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.GCP, servetest.OCI, servetest.K8s)),
			Run:  k8sSameOnEveryCloudPort,
		},
		{
			Name: "k8s/auth/after-restore",
			Opts: append(auth, servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.GCP, servetest.K8s),
				servetest.WithPersist("on-shutdown")),
			Run: k8sTokensAfterRestore,
		},
		{
			Name: "k8s/auth/aks-aad-token", Run: aksEntraToken,
			Opts: append(auth, servetest.WithProviders(servetest.Azure, servetest.K8s)),
			Gap:  aksEntraGap("Unauthorized"),
		},
		{
			Name: "k8s/auth/aks-aad-token-wrong-audience", Run: aksEntraWrongAudience,
			Opts: append(auth, servetest.WithProviders(servetest.Azure, servetest.K8s)),
		},
		{
			Name: "k8s/auth/aks-aad-token-on-local-cluster", Run: aksEntraOnLocalCluster,
			Opts: append(auth, servetest.WithProviders(servetest.Azure, servetest.K8s)),
		},
		{
			Name: "k8s/auth/aks-local-accounts-off", Run: aksLocalAccountsOff,
			Opts: append(auth, servetest.WithProviders(servetest.Azure, servetest.K8s)),
			Gap:  aksEntraGap("want \\[400\\]"),
		},
	}
}

// awsUnsignedRejected is G01: an anonymous ListBuckets is refused with 403.
func awsUnsignedRejected(t *testing.T, inst *servetest.Instance) error {
	anon := s3.NewFromConfig(awsConfig(inst, "us-east-1", fakeAWSKey), func(o *s3.Options) {
		o.UsePathStyle = true
		o.Credentials = aws.AnonymousCredentials{}
	})

	_, err := anon.ListBuckets(t.Context(), &s3.ListBucketsInput{})

	return wantAPIError("anonymous ListBuckets", err, http.StatusForbidden, "")
}

// awsSeededKeyWorks is G02: a key seeded through the admin API signs S3, IAM
// and EC2 calls that succeed.
func awsSeededKeyWorks(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := seedAWSKey(ctx, inst); err != nil {
		return err
	}

	cfg := awsConfig(inst, "us-east-1", seededAWSKey)
	s3c := awsS3With(inst, "us-east-1", seededAWSKey)

	if _, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("g02-bucket")}); err != nil {
		return fmt.Errorf("CreateBucket: %w", err)
	}

	if _, err := s3c.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String("g02-bucket")}); err != nil {
		return fmt.Errorf("HeadBucket: %w", err)
	}

	iamc := iam.NewFromConfig(cfg)
	if _, err := iamc.CreateRole(ctx, &iam.CreateRoleInput{
		RoleName: aws.String("g02-role"), AssumeRolePolicyDocument: aws.String(trustEC2),
	}); err != nil {
		return fmt.Errorf("CreateRole: %w", err)
	}

	if _, err := iamc.GetRole(ctx, &iam.GetRoleInput{RoleName: aws.String("g02-role")}); err != nil {
		return fmt.Errorf("GetRole: %w", err)
	}

	ec2c := ec2.NewFromConfig(cfg)

	vpc, err := ec2c.CreateVpc(ctx, &ec2.CreateVpcInput{CidrBlock: aws.String("10.20.0.0/16")})
	if err != nil {
		return fmt.Errorf("CreateVpc: %w", err)
	}

	out, err := ec2c.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{VpcIds: []string{aws.ToString(vpc.Vpc.VpcId)}})
	if err != nil {
		return fmt.Errorf("DescribeVpcs: %w", err)
	}

	if len(out.Vpcs) != 1 {
		return fmt.Errorf("%w: DescribeVpcs returned %d VPCs, want 1", errUnexpected, len(out.Vpcs))
	}

	return nil
}

// trustEC2 is a role trust policy for EC2.
const trustEC2 = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
	`"Principal":{"Service":"ec2.amazonaws.com"},"Action":"sts:AssumeRole"}]}`

// awsBadSignature is G03: the seeded key id with a wrong secret is refused
// as the SDK of each protocol reads it: 403 SignatureDoesNotMatch from a query
// service (STS), 400 InvalidSignatureException from a JSON one (DynamoDB). The S3 REST-XML shape of the same refusal is
// G04's.
func awsBadSignature(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := seedAWSKey(ctx, inst); err != nil {
		return err
	}

	cfg := awsConfig(inst, "us-east-1", awsKey{id: seededAWSKey.id, secret: "not-the-secret"})

	_, err := sts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err := wantAPIError("GetCallerIdentity with a wrong secret", err, http.StatusForbidden, "SignatureDoesNotMatch"); err != nil {
		return err
	}

	_, err = dynamodb.NewFromConfig(cfg).ListTables(ctx, &dynamodb.ListTablesInput{})

	return wantAPIError("ListTables with a wrong secret", err, http.StatusBadRequest, "InvalidSignatureException")
}

// anonymousAWS is an aws-sdk-go-v2 config that signs nothing.
func anonymousAWS(inst *servetest.Instance) aws.Config {
	cfg := awsConfig(inst, "us-east-1", fakeAWSKey)
	cfg.Credentials = aws.AnonymousCredentials{}

	return cfg
}

// awsS3AuthShape is G04: S3 refuses an unsigned ListBuckets with its own
// <Error> document, and the SDK reads the code.
func awsS3AuthShape(t *testing.T, inst *servetest.Instance) error {
	resp, err := rawCall(t.Context(), inst, http.MethodGet, inst.URL[servetest.AWS]+"/?x-id=ListBuckets", "", nil)
	if err != nil {
		return err
	}

	if err := resp.want("unsigned ListBuckets", http.StatusForbidden); err != nil {
		return err
	}

	if err := bodyContains(resp, "<Error><Code>AccessDenied</Code>"); err != nil {
		return err
	}

	anon := s3.NewFromConfig(anonymousAWS(inst), func(o *s3.Options) { o.UsePathStyle = true })

	_, err = anon.ListBuckets(t.Context(), &s3.ListBucketsInput{})

	return wantAPIError("anonymous ListBuckets", err, http.StatusForbidden, "AccessDenied")
}

// awsLambdaAuthShape is G05: Lambda refuses an unsigned ListFunctions in the
// REST-JSON error shape.
func awsLambdaAuthShape(t *testing.T, inst *servetest.Instance) error {
	if err := restJSONAuthShape(t.Context(), inst, "/2015-03-31/functions/"); err != nil {
		return err
	}

	_, err := lambda.NewFromConfig(anonymousAWS(inst)).ListFunctions(t.Context(), &lambda.ListFunctionsInput{})

	return wantAPIError("anonymous ListFunctions", err, http.StatusForbidden, "MissingAuthenticationTokenException")
}

// awsEKSAuthShape is G06a: EKS refuses an unsigned ListClusters in the
// REST-JSON error shape.
func awsEKSAuthShape(t *testing.T, inst *servetest.Instance) error {
	if err := restJSONAuthShape(t.Context(), inst, "/clusters"); err != nil {
		return err
	}

	_, err := awseks.NewFromConfig(anonymousAWS(inst)).ListClusters(t.Context(), &awseks.ListClustersInput{})

	return wantAPIError("anonymous ListClusters", err, http.StatusForbidden, "MissingAuthenticationTokenException")
}

// restJSONAuthShape sends an unsigned GET of path, which must get 403 with
// X-Amzn-ErrorType MissingAuthenticationTokenException and a JSON body.
func restJSONAuthShape(ctx context.Context, inst *servetest.Instance, path string) error {
	resp, err := rawCall(ctx, inst, http.MethodGet, inst.URL[servetest.AWS]+path, "", nil)
	if err != nil {
		return err
	}

	op := "unsigned GET " + path
	if err := resp.want(op, http.StatusForbidden); err != nil {
		return err
	}

	if got := resp.Header.Get("X-Amzn-Errortype"); got != "MissingAuthenticationTokenException" {
		return fmt.Errorf("%w: %s: X-Amzn-ErrorType %q, want MissingAuthenticationTokenException: %s", errUnexpected, op, got, resp.Body)
	}

	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") || resp.jsonField("message") == nil {
		return fmt.Errorf("%w: %s: Content-Type %q, want a JSON body with a message: %s", errUnexpected, op, ct, resp.Body)
	}

	return nil
}

// awsDynamoDBAuthShape is G07: an unsigned DynamoDB call is refused in the
// JSON 1.0 error shape (content type, __type, X-Amzn-ErrorType), and the SDK
// reads its code.
func awsDynamoDBAuthShape(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	resp, err := rawCall(ctx, inst, http.MethodPost, inst.URL[servetest.AWS]+"/", "{}", map[string]string{
		"X-Amz-Target": "DynamoDB_20120810.ListTables",
		"Content-Type": "application/x-amz-json-1.0",
	})
	if err != nil {
		return err
	}

	if err := resp.want("unsigned ListTables", http.StatusBadRequest, http.StatusForbidden); err != nil {
		return err
	}

	typ, _ := resp.jsonField("__type").(string)

	switch {
	case resp.Header.Get("Content-Type") != "application/x-amz-json-1.0":
		return fmt.Errorf("%w: Content-Type %q, want application/x-amz-json-1.0", errUnexpected, resp.Header.Get("Content-Type"))
	case !strings.Contains(typ, "MissingAuthenticationToken"):
		return fmt.Errorf("%w: __type %q, want MissingAuthenticationToken: %s", errUnexpected, typ, resp.Body)
	case !strings.HasSuffix(typ, resp.Header.Get("X-Amzn-Errortype")):
		return fmt.Errorf("%w: X-Amzn-ErrorType %q does not name __type %q", errUnexpected, resp.Header.Get("X-Amzn-Errortype"), typ)
	}

	anon := dynamodb.NewFromConfig(awsConfig(inst, "us-east-1", fakeAWSKey), func(o *dynamodb.Options) {
		o.Credentials = aws.AnonymousCredentials{}
	})

	_, err = anon.ListTables(ctx, &dynamodb.ListTablesInput{})
	if code := apiCodeOf(err); !strings.Contains(code, "MissingAuthenticationToken") {
		return fmt.Errorf("%w: SDK error code %q, want MissingAuthenticationToken: %v", errUnexpected, code, err)
	}

	return nil
}

// queryAuthCase is one query-protocol request of awsQueryFormsAuthorized: the
// service its SigV4 scope names, its Version and Action, and the IAM action
// AWS authorizes it as.
type queryAuthCase struct {
	signFor, version, action, iamAction string
	path                                string // "/" unless the request goes to a queue URL
	denyCode                            string // the <Code> of the 403; AccessDenied unless set
	kv                                  []string
}

// queryAuthCases are the query APIs the AWS router sends to a handler by their
// SigV4 scope (server.QueryRoutes), one read action each, plus the
// SQS forms that name a queue: in the QueueUrl parameter and as the path.
func queryAuthCases(queueURL, queuePath, keyID string) []queryAuthCase {
	return []queryAuthCase{
		{signFor: "autoscaling", version: "2011-01-01", action: "DescribeAutoScalingGroups", iamAction: "autoscaling:DescribeAutoScalingGroups"},
		{signFor: "cloudformation", version: "2010-05-15", action: "ListStacks", iamAction: "cloudformation:ListStacks"},
		{signFor: "monitoring", version: "2010-08-01", action: "ListMetrics", iamAction: "cloudwatch:ListMetrics"},
		{signFor: "ec2", version: "2016-11-15", action: "DescribeVpcs", iamAction: "ec2:DescribeVpcs", denyCode: "UnauthorizedOperation"},
		{signFor: "elasticache", version: "2015-02-02", action: "DescribeCacheClusters", iamAction: "elasticache:DescribeCacheClusters"},
		{
			signFor: "elasticloadbalancing", version: "2015-12-01", action: "DescribeLoadBalancers",
			iamAction: "elasticloadbalancing:DescribeLoadBalancers",
		},
		{signFor: "iam", version: "2010-05-08", action: "ListUsers", iamAction: "iam:ListUsers"},
		{signFor: "rds", version: "2014-10-31", action: "DescribeDBInstances", iamAction: "rds:DescribeDBInstances"},
		{signFor: "redshift", version: "2012-12-01", action: "DescribeClusters", iamAction: "redshift:DescribeClusters"},
		{signFor: "sns", version: "2010-03-31", action: "ListTopics", iamAction: "sns:ListTopics"},
		{signFor: "sqs", version: sqsQueryVersion, action: "ListQueues", iamAction: "sqs:ListQueues"},
		{
			signFor: "sqs", version: sqsQueryVersion, action: "SendMessage", iamAction: "sqs:SendMessage",
			kv: []string{"QueueUrl", queueURL, "MessageBody", "query form"},
		},
		{
			signFor: "sqs", version: sqsQueryVersion, action: "SendMessage", iamAction: "sqs:SendMessage", path: queuePath,
			kv: []string{"MessageBody", "queue URL path"},
		},
		{signFor: "sts", version: "2011-06-15", action: "GetAccessKeyInfo", iamAction: "sts:GetAccessKeyInfo", kv: []string{"AccessKeyId", keyID}},
	}
}

// awsQueryFormsAuthorized is G53: under --enforce-auth a query-protocol
// request is authorized as the action of the service its SigV4 scope names,
// for every query API serve routes by scope. A user whose policy grants none
// of those actions gets 403 AccessDenied (EC2: UnauthorizedOperation) naming
// <service>:<Action> and changes nothing; a user granted exactly those
// actions gets 200. The same denied SendMessage in the JSON protocol gets 400
// AccessDeniedException. Before queries were routed by service, an SQS query request
// reached EC2 and was authorized as ec2:<Action>.
func awsQueryFormsAuthorized(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := seedAWSKey(ctx, inst); err != nil {
		return err
	}

	admin := sqs.NewFromConfig(awsConfig(inst, "us-east-1", seededAWSKey))

	q, err := admin.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("g53-queue")})
	if err != nil {
		return fmt.Errorf("CreateQueue: %w", err)
	}

	queueURL := aws.ToString(q.QueueUrl)

	u, err := url.Parse(queueURL)
	if err != nil {
		return err
	}

	iamc := iam.NewFromConfig(awsConfig(inst, "us-east-1", seededAWSKey))

	denied, err := iamUserWithPolicy(ctx, iamc, "g53-denied", "s3:ListAllMyBuckets")
	if err != nil {
		return err
	}

	cases := queryAuthCases(queueURL, u.Path, denied.id)

	actions := make([]string, 0, len(cases))
	for _, c := range cases {
		actions = append(actions, c.iamAction)
	}

	allowed, err := iamUserWithPolicy(ctx, iamc, "g53-allowed", actions...)
	if err != nil {
		return err
	}

	for _, c := range cases {
		if err := queryFormAuthz(ctx, inst, c, denied, allowed); err != nil {
			return err
		}
	}

	if err := sqsJSONDenied(ctx, inst, queueURL, denied); err != nil {
		return err
	}

	return wantQueueMessages(ctx, admin, queueURL, "2")
}

// sqsJSONDenied sends SendMessage as denied in the JSON protocol, as the SDK
// does: 400 with X-Amzn-Errortype AccessDeniedException naming
// sqs:SendMessage.
func sqsJSONDenied(ctx context.Context, inst *servetest.Instance, queueURL string, denied awsKey) error {
	const op = "JSON SendMessage without sqs:SendMessage"

	_, sendErr := sqs.NewFromConfig(awsConfig(inst, "us-east-1", denied)).SendMessage(ctx, &sqs.SendMessageInput{
		QueueUrl: aws.String(queueURL), MessageBody: aws.String("json form"),
	})
	if err := wantAPIError(op, sendErr, http.StatusBadRequest, "AccessDeniedException"); err != nil {
		return err
	}

	var re *awshttp.ResponseError
	if !errors.As(sendErr, &re) || re.Response == nil {
		return fmt.Errorf("%w: %s: no HTTP response in %v", errUnexpected, op, sendErr)
	}

	if got := re.Response.Header.Get("X-Amzn-Errortype"); got != "AccessDeniedException" {
		return fmt.Errorf("%w: %s: X-Amzn-Errortype %q, want AccessDeniedException", errUnexpected, op, got)
	}

	if !strings.Contains(sendErr.Error(), "is not authorized to perform: sqs:SendMessage") {
		return fmt.Errorf("%w: %s: the error does not name sqs:SendMessage: %v", errUnexpected, op, sendErr)
	}

	return nil
}

// queryFormAuthz sends c as denied, which must be refused with its 403 code
// naming the IAM action, then as allowed, which must be served.
func queryFormAuthz(ctx context.Context, inst *servetest.Instance, c queryAuthCase, denied, allowed awsKey) error {
	req := queryRequest{signFor: c.signFor, path: cmp.Or(c.path, "/"), params: queryParams(c.action, c.version, c.kv...)}
	op := c.signFor + " " + c.action + " at " + req.path

	req.key = denied

	resp, err := queryCall(ctx, inst, req)
	if err != nil {
		return err
	}

	if err := resp.want(op+" without "+c.iamAction, http.StatusForbidden); err != nil {
		return err
	}

	if err := bodyContains(resp, "<Code>"+cmp.Or(c.denyCode, "AccessDenied")+"</Code>"); err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}

	if err := bodyContains(resp, "is not authorized to perform: "+c.iamAction); err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}

	req.key = allowed

	if resp, err = queryCall(ctx, inst, req); err != nil {
		return err
	}

	return resp.want(op+" with "+c.iamAction, http.StatusOK)
}

// awsLayerDownloadUnsigned checks that the link to a layer version's zip is its
// own proof: it works without credentials, and an altered or missing signature
// is refused.
func awsLayerDownloadUnsigned(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := seedAWSKey(ctx, inst); err != nil {
		return err
	}

	content, err := layerDownloadZip()
	if err != nil {
		return err
	}

	out, err := lambda.NewFromConfig(awsConfig(inst, "us-east-1", seededAWSKey)).PublishLayerVersion(ctx, &lambda.PublishLayerVersionInput{
		LayerName: aws.String(layerDownloadName), Content: &lambdatypes.LayerVersionContentInput{ZipFile: content},
	})
	if err != nil {
		return err
	}

	if err := wantLayerDownload(ctx, inst, out.Content); err != nil {
		return err
	}

	link, err := url.Parse(aws.ToString(out.Content.Location))
	if err != nil {
		return err
	}

	for name, sig := range map[string]string{"an altered": strings.Repeat("0", 64), "an empty": ""} {
		q := link.Query()
		q.Set("X-Amz-Signature", sig)

		altered := *link
		altered.RawQuery = q.Encode()

		resp, err := rawCall(ctx, inst, http.MethodGet, altered.String(), "", nil)
		if err != nil {
			return err
		}

		if err := resp.want("GET Content.Location with "+name+" signature", http.StatusForbidden); err != nil {
			return err
		}
	}

	return nil
}

// iamUserWithPolicy creates an IAM user whose one inline policy allows
// actions on every resource, and returns its access key.
func iamUserWithPolicy(ctx context.Context, c *iam.Client, name string, actions ...string) (awsKey, error) {
	doc, err := json.Marshal(map[string]any{
		"Version":   "2012-10-17",
		"Statement": []map[string]any{{"Effect": "Allow", "Action": actions, "Resource": "*"}},
	})
	if err != nil {
		return awsKey{}, err
	}

	if _, err := c.CreateUser(ctx, &iam.CreateUserInput{UserName: aws.String(name)}); err != nil {
		return awsKey{}, fmt.Errorf("CreateUser %s: %w", name, err)
	}

	if _, err := c.PutUserPolicy(ctx, &iam.PutUserPolicyInput{
		UserName: aws.String(name), PolicyName: aws.String(name), PolicyDocument: aws.String(string(doc)),
	}); err != nil {
		return awsKey{}, fmt.Errorf("PutUserPolicy %s: %w", name, err)
	}

	key, err := c.CreateAccessKey(ctx, &iam.CreateAccessKeyInput{UserName: aws.String(name)})
	if err != nil {
		return awsKey{}, fmt.Errorf("CreateAccessKey %s: %w", name, err)
	}

	return awsKey{id: aws.ToString(key.AccessKey.AccessKeyId), secret: aws.ToString(key.AccessKey.SecretAccessKey)}, nil
}

// wantQueueMessages checks how many messages a queue holds.
func wantQueueMessages(ctx context.Context, c *sqs.Client, queueURL, want string) error {
	attrs, err := c.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl: aws.String(queueURL), AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameApproximateNumberOfMessages},
	})
	if err != nil {
		return fmt.Errorf("GetQueueAttributes: %w", err)
	}

	if got := attrs.Attributes[string(sqstypes.QueueAttributeNameApproximateNumberOfMessages)]; got != want {
		return fmt.Errorf("%w: queue holds %s messages, want %s", errUnexpected, got, want)
	}

	return nil
}

// awsUnknownRouteUnauthenticated: an unsigned call of a service nothing serves
// is refused before it is told that nothing serves it.
func awsUnknownRouteUnauthenticated(t *testing.T, inst *servetest.Instance) error {
	resp, err := rawCall(t.Context(), inst, http.MethodPost, inst.URL[servetest.AWS]+"/", "{}", map[string]string{
		"Content-Type": "application/x-amz-json-1.1",
		"X-Amz-Target": "FrobService.DoFrob",
	})
	if err != nil {
		return err
	}

	const op = "unsigned call of an unknown target"

	if err := resp.want(op, http.StatusBadRequest, http.StatusForbidden); err != nil {
		return err
	}

	if typ, _ := resp.jsonField("__type").(string); !strings.Contains(typ, "MissingAuthenticationToken") {
		return fmt.Errorf("%w: %s: __type %q, want MissingAuthenticationToken: %s", errUnexpected, op, typ, resp.Body)
	}

	return nil
}

// azureUnknownRouteUnauthenticated: an unknown resource provider without a
// token answers 401, and 501 with one.
func azureUnknownRouteUnauthenticated(t *testing.T, inst *servetest.Instance) error {
	return unknownRouteNeedsToken(t, inst, armURL(inst, "/providers/Microsoft.Quantum/operations", "2025-12-15-preview"), armHeaders()["Authorization"])
}

// gcpUnknownRouteUnauthenticated: an unknown API without a token answers 401,
// and 501 with one.
func gcpUnknownRouteUnauthenticated(t *testing.T, inst *servetest.Instance) error {
	return unknownRouteNeedsToken(t, inst, inst.URL[servetest.GCP]+"/v1/projects/"+defaultProject+"/frobs", "Bearer "+inst.AdminToken)
}

// unknownRouteNeedsToken wants 401 from u without credentials and 501 with
// auth, the Authorization header of a caller the cloud knows.
func unknownRouteNeedsToken(t *testing.T, inst *servetest.Instance, u, auth string) error {
	for _, c := range []struct {
		name, auth string
		status     int
	}{{"without a token", "", http.StatusUnauthorized}, {"with a token", auth, http.StatusNotImplemented}} {
		hdr := map[string]string{}
		if c.auth != "" {
			hdr["Authorization"] = c.auth
		}

		resp, err := rawCall(t.Context(), inst, http.MethodGet, u, "", hdr)
		if err != nil {
			return err
		}

		if err := resp.want("unknown route "+c.name, c.status); err != nil {
			return err
		}
	}

	return nil
}

// azureBearer is G09: ARM without a token and with an expired token answers
// 401 InvalidAuthenticationToken; a valid token reads.
func azureBearer(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	u := armURL(inst, "/subscriptions/"+azureSub+"/resourcegroups", "2021-04-01")

	expired := "Bearer " + azureJWT(armAudience, time.Now().Add(-time.Hour))

	for _, c := range []struct{ name, auth string }{{"no token", ""}, {"expired token", expired}} {
		hdr := map[string]string{}
		if c.auth != "" {
			hdr["Authorization"] = c.auth
		}

		resp, err := rawCall(ctx, inst, http.MethodGet, u, "", hdr)
		if err != nil {
			return err
		}

		if err := resp.want("list resource groups with "+c.name, http.StatusUnauthorized); err != nil {
			return err
		}

		if code := resp.jsonField("error.code"); code != "InvalidAuthenticationToken" {
			return fmt.Errorf("%w: %s: error.code %v, want InvalidAuthenticationToken", errUnexpected, c.name, code)
		}
	}

	resp, err := rawCall(ctx, inst, http.MethodGet, u, "", armHeaders())
	if err != nil {
		return err
	}

	return resp.want("list resource groups with a valid token", http.StatusOK)
}

// azurePollNeedsToken is G54: the status URL of an operation answers 401
// without a token, whether the operation exists or not.
func azurePollNeedsToken(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	rg := "/subscriptions/" + azureSub + "/resourcegroups/rg-g54"

	resp, err := rawCall(ctx, inst, http.MethodPut, armURL(inst, rg, "2021-04-01"), `{"location":"eastus"}`, armHeaders())
	if err != nil {
		return err
	}

	if err := resp.want("create resource group", http.StatusCreated); err != nil {
		return err
	}

	resp, err = rawCall(ctx, inst, http.MethodDelete, armURL(inst, rg, "2021-04-01"), "", armHeaders())
	if err != nil {
		return err
	}

	if err := resp.want("delete resource group", http.StatusAccepted); err != nil {
		return err
	}

	unknown := armURL(inst, "/subscriptions/"+azureSub+"/operationresults/never-issued", "2021-04-01")

	for name, u := range map[string]string{"known": resp.Header.Get("Location"), "unknown": unknown} {
		resp, err := rawCall(ctx, inst, http.MethodGet, u, "", nil)
		if err != nil {
			return err
		}

		if err := resp.want("poll of an "+name+" operation without a token", http.StatusUnauthorized); err != nil {
			return err
		}
	}

	return nil
}

// gcpBearer is G10: a call without a token answers 401; a key file of a
// service account signs in at the emulator's /token endpoint (as the Google
// client libraries do) and its token is accepted.
func gcpBearer(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	storageURL := option.WithEndpoint(inst.URL[servetest.GCP] + "/storage/v1/")

	anon, err := storagev1.NewService(ctx, storageURL, option.WithoutAuthentication())
	if err != nil {
		return err
	}

	_, err = anon.Buckets.List(defaultProject).Context(ctx).Do()
	if err := wantAPIError("bucket list without a token", err, http.StatusUnauthorized, ""); err != nil {
		return err
	}

	keyJSON, err := gcpServiceAccountKey(ctx, inst, "g10-sa")
	if err != nil {
		return err
	}

	signed, err := storagev1.NewService(ctx, storageURL, option.WithCredentialsJSON(keyJSON)) //nolint:staticcheck // the key file flow users run
	if err != nil {
		return err
	}

	if _, err := signed.Buckets.Insert(defaultProject, &storagev1.Bucket{Name: "g10-bucket"}).Context(ctx).Do(); err != nil {
		return fmt.Errorf("bucket insert with the key file token: %w", err)
	}

	return nil
}

// defaultProject is serve's --project-id default.
const defaultProject = "cloudemu-local"

// gcpServiceAccountKey creates service account id in the default project with
// the admin token and returns a new key file for it, as `gcloud iam
// service-accounts keys create` writes it.
func gcpServiceAccountKey(ctx context.Context, inst *servetest.Instance, id string) ([]byte, error) {
	svc, err := gcpiam.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP], inst.HTTPClient(), inst.AdminToken)...)
	if err != nil {
		return nil, err
	}

	sa, err := svc.Projects.ServiceAccounts.Create("projects/"+defaultProject,
		&gcpiam.CreateServiceAccountRequest{AccountId: id}).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("create service account: %w", err)
	}

	key, err := svc.Projects.ServiceAccounts.Keys.Create(sa.Name, &gcpiam.CreateServiceAccountKeyRequest{}).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("create key: %w", err)
	}

	return base64.StdEncoding.DecodeString(key.PrivateKeyData)
}

// grpcNeedsToken: the Bigtable admin gRPC port takes the token of a service
// account and refuses a call without one.
func grpcNeedsToken(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	if err := createGCPServiceAccount(ctx, inst, "grpc-sa"); err != nil {
		return err
	}

	token, err := kubectlGCPToken(ctx, inst, "grpc-sa")
	if err != nil {
		return err
	}

	if err := createBigtableInstance(ctx, inst.URL[servetest.GCPGRPC], token, "grpc-instance"); err != nil {
		return fmt.Errorf("CreateInstance with a token: %w", err)
	}

	if err := createBigtableTable(ctx, inst, token, "grpc-instance", "with-token"); err != nil {
		return fmt.Errorf("CreateTable with a token: %w", err)
	}

	err = createBigtableTable(ctx, inst, "", "grpc-instance", "without-token")

	switch {
	case err == nil:
		return fmt.Errorf("%w: CreateTable succeeded without a token", errUnexpected)
	case status.Code(err) != codes.Unauthenticated:
		return fmt.Errorf("%w: CreateTable without a token: %v, want Unauthenticated", errUnexpected, err)
	}

	return nil
}

// grpcTokenAfterReset: the gRPC port runs the gates of the live GCP server, so
// a token issued before a reset stops working.
func grpcTokenAfterReset(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	if err := createGCPServiceAccount(ctx, inst, "grpc-old"); err != nil {
		return err
	}

	token, err := kubectlGCPToken(ctx, inst, "grpc-old")
	if err != nil {
		return err
	}

	if err := createBigtableInstance(ctx, inst.URL[servetest.GCPGRPC], token, "before-reset"); err != nil {
		return fmt.Errorf("CreateInstance before the reset: %w", err)
	}

	if err := inst.Admin().Reset(ctx); err != nil {
		return err
	}

	err = createBigtableInstance(ctx, inst.URL[servetest.GCPGRPC], token, "after-reset")

	switch {
	case err == nil:
		return fmt.Errorf("%w: old token accepted after the reset", errUnexpected)
	case status.Code(err) != codes.Unauthenticated:
		return fmt.Errorf("%w: CreateInstance with the old token: %v, want Unauthenticated", errUnexpected, err)
	}

	return nil
}

// createBigtableTable creates a table over gRPC with token.
func createBigtableTable(ctx context.Context, inst *servetest.Instance, token, instance, table string) error {
	admin, err := bigtable.NewAdminClient(ctx, defaultProject, instance, sdkconfig.GCPGRPC(inst.URL[servetest.GCPGRPC], token)...)
	if err != nil {
		return err
	}
	defer admin.Close()

	return admin.CreateTable(ctx, table)
}

// openshiftOAuthToken is G13: the OpenShift OAuth server of an ARO cluster
// issues a token (the challenging-client flow `oc login` runs) that the
// cluster API accepts for `oc whoami`.
func openshiftOAuthToken(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	kubeconfig, err := aroKubeconfig(ctx, inst, "rg-g13", "aro-g13")
	if err != nil {
		return err
	}

	cfg, err := clientcmd.RESTConfigFromKubeConfig(kubeconfig)
	if err != nil {
		return fmt.Errorf("kubeconfig: %w", err)
	}

	hc, err := k8sHTTPClient(cfg.Host, cfg.CAData, "")
	if err != nil {
		return err
	}

	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	token, err := openshiftChallengeToken(ctx, hc, cfg.Host)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.Host+"/apis/user.openshift.io/v1/users/~", http.NoBody)
	if err != nil {
		return err
	}

	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var user struct {
		Metadata struct{ Name string } `json:"metadata"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&user); err != nil || resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: whoami with the OAuth token: status %d (%v)", errUnexpected, resp.StatusCode, err)
	}

	if user.Metadata.Name != "kubeadmin" {
		return fmt.Errorf("%w: whoami = %q, want kubeadmin", errUnexpected, user.Metadata.Name)
	}

	return nil
}

// openshiftChallengeToken runs the authorize step of `oc login -u kubeadmin`:
// Basic credentials, then the token from the redirect fragment.
func openshiftChallengeToken(ctx context.Context, hc *http.Client, server string) (string, error) {
	u := server + "/oauth/authorize?response_type=token&client_id=openshift-challenging-client"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, http.NoBody)
	if err != nil {
		return "", err
	}

	req.SetBasicAuth("kubeadmin", "cloudemu-kubeadmin")
	req.Header.Set("X-Csrf-Token", "1")

	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}

	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusFound {
		return "", fmt.Errorf("%w: authorize: status %d, want 302", errUnexpected, resp.StatusCode)
	}

	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		return "", err
	}

	frag, err := url.ParseQuery(loc.Fragment)
	if err != nil || frag.Get("access_token") == "" {
		return "", fmt.Errorf("%w: authorize redirect %q carries no access_token", errUnexpected, resp.Header.Get("Location"))
	}

	return frag.Get("access_token"), nil
}

// aroKubeconfig creates resource group rg and ARO cluster name over ARM with a
// valid token and returns the admin kubeconfig listAdminCredentials gives.
func aroKubeconfig(ctx context.Context, inst *servetest.Instance, rg, name string) ([]byte, error) {
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return nil, err
	}

	rgPath := "/subscriptions/" + azureSub + "/resourcegroups/" + rg

	resp, err := rawCall(ctx, inst, http.MethodPut, armURL(inst, rgPath, "2021-04-01"), `{"location":"eastus"}`, armHeaders())
	if err != nil {
		return nil, err
	}

	if err := resp.want("create resource group", http.StatusOK, http.StatusCreated); err != nil {
		return nil, err
	}

	cluster := rgPath + "/providers/Microsoft.RedHatOpenShift/openShiftClusters/" + name

	resp, err = rawCall(ctx, inst, http.MethodPut, armURL(inst, cluster, aroAPIVersion),
		`{"location":"eastus","properties":{"clusterProfile":{"version":"4.15.27"}}}`, armHeaders())
	if err != nil {
		return nil, err
	}

	if err := resp.want("create ARO cluster", http.StatusOK, http.StatusCreated); err != nil {
		return nil, err
	}

	resp, err = rawCall(ctx, inst, http.MethodPost, armURL(inst, cluster+"/listAdminCredentials", aroAPIVersion), "", armHeaders())
	if err != nil {
		return nil, err
	}

	if err := resp.want("listAdminCredentials", http.StatusOK); err != nil {
		return nil, err
	}

	kc, _ := resp.jsonField("kubeconfig").(string)

	return base64.StdEncoding.DecodeString(kc)
}

// aroAPIVersion is a Microsoft.RedHatOpenShift api-version.
const aroAPIVersion = "2023-11-22"

// adminAuth is G14: under --enforce-auth the admin endpoints need the admin
// token, except health.
func adminAuth(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	base := inst.URL[servetest.AWS] + "/_cloudemu/"

	cases := []struct {
		name, path, token string
		want              int
	}{
		{"snapshot without a token", "snapshot", "", http.StatusUnauthorized},
		{"snapshot with a wrong token", "snapshot", "wrong", http.StatusUnauthorized},
		{"snapshot with the admin token", "snapshot", inst.AdminToken, http.StatusOK},
		{"health without a token", "health", "", http.StatusOK},
	}

	for _, c := range cases {
		hdr := map[string]string{}
		if c.token != "" {
			hdr["Authorization"] = "Bearer " + c.token
		}

		resp, err := rawCall(ctx, inst, http.MethodGet, base+c.path, "", hdr)
		if err != nil {
			return err
		}

		if err := resp.want(c.name, c.want); err != nil {
			return err
		}
	}

	return nil
}

// eksGetTokenAccepted is G12f: the token `aws eks get-token` prints (a
// presigned STS GetCallerIdentity URL) is accepted by the cluster API.
func eksGetTokenAccepted(t *testing.T, inst *servetest.Instance) error {
	awsCLI := servetest.RequireTool(t, "aws")
	ctx := t.Context()

	cluster, err := seededEKSCluster(ctx, inst, "g12f")
	if err != nil {
		return err
	}

	cmd := exec.CommandContext(ctx, awsCLI, "eks", "get-token", "--cluster-name", "g12f", "--output", "json")
	cmd.Env = append(servetest.CLIEnv(t, inst, servetest.AWS),
		"AWS_ACCESS_KEY_ID="+seededAWSKey.id, "AWS_SECRET_ACCESS_KEY="+seededAWSKey.secret)

	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("aws eks get-token: %w", err)
	}

	var cred struct {
		Status struct{ Token string } `json:"status"`
	}

	if err := json.Unmarshal(out, &cred); err != nil || !strings.HasPrefix(cred.Status.Token, "k8s-aws-v1.") {
		return fmt.Errorf("%w: aws eks get-token printed no k8s-aws-v1 token: %s", errUnexpected, out)
	}

	hc, err := k8sHTTPClient(cluster.endpoint, cluster.ca, cred.Status.Token)
	if err != nil {
		return err
	}

	resp, err := k8sCall(ctx, hc, http.MethodGet, cluster.endpoint+"/api/v1/namespaces/default/configmaps", "")
	if err != nil {
		return err
	}

	return resp.want("list configmaps with the eks get-token token", http.StatusOK)
}

// eksClusterAccess is an EKS cluster's API endpoint and the CA it advertises.
type eksClusterAccess struct {
	endpoint string
	ca       []byte
}

// seededEKSCluster seeds the AWS key, creates EKS cluster name with it and
// returns what DescribeCluster advertises, as `aws eks update-kubeconfig`
// reads it.
func seededEKSCluster(ctx context.Context, inst *servetest.Instance, name string) (*eksClusterAccess, error) {
	if err := seedAWSKey(ctx, inst); err != nil {
		return nil, err
	}

	c := awseks.NewFromConfig(awsConfig(inst, "us-east-1", seededAWSKey))

	if _, err := c.CreateCluster(ctx, &awseks.CreateClusterInput{
		Name:               aws.String(name),
		RoleArn:            aws.String("arn:aws:iam::000000000000:role/eks-cluster"),
		ResourcesVpcConfig: &ekstypes.VpcConfigRequest{SubnetIds: []string{"subnet-1"}},
	}); err != nil {
		return nil, fmt.Errorf("CreateCluster: %w", err)
	}

	out, err := c.DescribeCluster(ctx, &awseks.DescribeClusterInput{Name: aws.String(name)})
	if err != nil {
		return nil, fmt.Errorf("DescribeCluster: %w", err)
	}

	ca, err := base64.StdEncoding.DecodeString(aws.ToString(out.Cluster.CertificateAuthority.Data))
	if err != nil {
		return nil, err
	}

	return &eksClusterAccess{endpoint: aws.ToString(out.Cluster.Endpoint), ca: ca}, nil
}

// k8sHTTPClient is a client-go HTTP client for a cluster endpoint that trusts
// ca and sends token ("" sends none).
func k8sHTTPClient(endpoint string, ca []byte, token string) (*http.Client, error) {
	return rest.HTTPClientFor(sdkconfig.K8s(endpoint, ca, token))
}

// k8sCall sends one request to the Kubernetes API.
func k8sCall(ctx context.Context, hc *http.Client, method, u, body string) (*rawResponse, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, strings.NewReader(body))
	if err != nil {
		return nil, err
	}

	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	return &rawResponse{Status: resp.StatusCode, Header: resp.Header, Body: b}, nil
}

// TestGuardEveryListenerEnforcesAuth starts serve with every listener under
// --enforce-auth and sends each an unauthenticated write, which must be
// refused: 401 or 403 in the listener's own error format, or
// codes.Unauthenticated on gRPC. A listener without a probe fails, so a new
// listener cannot ship unguarded. testdata/listener_auth.txt lists the
// listeners that accept the write today, each with its open issue, the
// commit that fixes it and the symptom; the fix removes its line.
func TestGuardEveryListenerEnforcesAuth(t *testing.T) {
	known, err := readListenerAuth(filepath.Join("testdata", "listener_auth.txt"))
	if err != nil {
		t.Fatal(err)
	}

	inst := servetest.Start(t,
		servetest.WithLeg(servetest.LegOther),
		servetest.InTestJob(),
		servetest.WithEnforceAuth(""),
		servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.GCP, servetest.GCPGRPC, servetest.OCI, servetest.K8s),
	)

	probes := listenerProbes()
	listeners := inst.Listeners()

	for key := range known {
		if _, ok := listeners[servetest.Cloud(key)]; !ok {
			t.Errorf("listener_auth.txt names %s, which serve does not start: remove the line", key)
		}
	}

	keys := make([]string, 0, len(listeners))
	for c := range listeners {
		keys = append(keys, string(c))
	}

	slices.Sort(keys)

	for _, key := range keys {
		t.Run(key, func(t *testing.T) {
			probe, ok := probes[servetest.Cloud(key)]
			if !ok {
				t.Fatalf("listener %s has no unauthenticated-write probe: add one to listenerProbes", key)
			}

			var gap *servetest.Gap
			if l, ok := known[key]; ok {
				gap = l.gap()
			}

			servetest.Expect(t, gap, "listener "+key, func() error { return probe(t, inst) })
		})
	}
}

// listenerProbe sends one unauthenticated write to a listener and returns nil
// when it is refused the way that listener's cloud refuses it.
type listenerProbe func(t *testing.T, inst *servetest.Instance) error

// listenerProbes has one probe per endpoints-file key.
func listenerProbes() map[servetest.Cloud]listenerProbe {
	return map[servetest.Cloud]listenerProbe{
		servetest.AWS:     probeAWS,
		servetest.Azure:   probeAzure,
		servetest.GCP:     probeGCP,
		servetest.GCPGRPC: probeGCPGRPC,
		servetest.OCI:     probeOCI,
		servetest.K8s:     probeK8s,
	}
}

func probeAWS(t *testing.T, inst *servetest.Instance) error {
	resp, err := rawCall(t.Context(), inst, http.MethodPut, inst.URL[servetest.AWS]+"/probe-bucket", "", nil)
	if err != nil {
		return err
	}

	return refused(resp, "application/xml", "text/xml")
}

func probeAzure(t *testing.T, inst *servetest.Instance) error {
	u := armURL(inst, "/subscriptions/"+azureSub+"/resourcegroups/probe-rg", "2021-04-01")

	resp, err := rawCall(t.Context(), inst, http.MethodPut, u, `{"location":"eastus"}`,
		map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return err
	}

	if err := refused(resp, "application/json"); err != nil {
		return err
	}

	if resp.jsonField("error.code") == nil {
		return fmt.Errorf("%w: no ARM error.code: %s", errUnexpected, resp.Body)
	}

	return nil
}

func probeGCP(t *testing.T, inst *servetest.Instance) error {
	resp, err := rawCall(t.Context(), inst, http.MethodPost, inst.URL[servetest.GCP]+"/storage/v1/b?project="+defaultProject,
		`{"name":"probe-bucket"}`, map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return err
	}

	if err := refused(resp, "application/json"); err != nil {
		return err
	}

	if resp.jsonField("error.code") == nil {
		return fmt.Errorf("%w: no Google error.code: %s", errUnexpected, resp.Body)
	}

	return nil
}

// probeGCPGRPC creates a Bigtable instance with the admin token, then a table
// in it with no token.
func probeGCPGRPC(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	addr := inst.URL[servetest.GCPGRPC]

	if err := createBigtableInstance(ctx, addr, inst.AdminToken, "probe-instance"); err != nil {
		return err
	}

	admin, err := bigtable.NewAdminClient(ctx, defaultProject, "probe-instance", sdkconfig.GCPGRPC(addr, "")...)
	if err != nil {
		return err
	}
	defer admin.Close()

	err = admin.CreateTable(ctx, "probe-table")

	switch {
	case err == nil:
		return fmt.Errorf("%w: CreateTable succeeded without a token", errUnexpected)
	case status.Code(err) != codes.Unauthenticated:
		return fmt.Errorf("%w: CreateTable without a token: %v, want Unauthenticated", errUnexpected, err)
	}

	return nil
}

// createBigtableInstance creates a Bigtable instance over gRPC with token.
func createBigtableInstance(ctx context.Context, addr, token, id string) error {
	ia, err := bigtable.NewInstanceAdminClient(ctx, defaultProject, sdkconfig.GCPGRPC(addr, token)...)
	if err != nil {
		return err
	}
	defer ia.Close()

	return ia.CreateInstance(ctx, &bigtable.InstanceConf{
		InstanceId: id, DisplayName: id, ClusterId: id + "-c1", Zone: "us-central1-b",
		NumNodes: 1, StorageType: bigtable.SSD, InstanceType: bigtable.PRODUCTION,
	})
}

func probeOCI(t *testing.T, inst *servetest.Instance) error {
	resp, err := rawCall(t.Context(), inst, http.MethodPost, inst.URL[servetest.OCI]+"/20160918/vcns",
		`{"compartmentId":"ocid1.tenancy.oc1..aaaaaaaacloudemulocaltenancy","cidrBlock":"10.0.0.0/16"}`,
		map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return err
	}

	if err := refused(resp, "application/json"); err != nil {
		return err
	}

	if resp.jsonField("code") == nil {
		return fmt.Errorf("%w: no OCI error code: %s", errUnexpected, resp.Body)
	}

	return nil
}

// probeK8s creates an EKS cluster with a seeded key, then a ConfigMap in it
// with no token.
func probeK8s(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	cluster, err := seededEKSCluster(ctx, inst, "probe-cluster")
	if err != nil {
		return err
	}

	hc, err := k8sHTTPClient(cluster.endpoint, cluster.ca, "")
	if err != nil {
		return err
	}

	resp, err := k8sCall(ctx, hc, http.MethodPost, cluster.endpoint+"/api/v1/namespaces/default/configmaps",
		`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"probe"}}`)
	if err != nil {
		return err
	}

	if err := refused(resp, "application/json"); err != nil {
		return err
	}

	if kind := resp.jsonField("kind"); kind != "Status" {
		return fmt.Errorf("%w: kind %v, want a Kubernetes Status", errUnexpected, kind)
	}

	return nil
}

// refused checks a 401 or 403 answer in one of the content types.
func refused(resp *rawResponse, contentTypes ...string) error {
	if err := resp.want("unauthenticated write", http.StatusUnauthorized, http.StatusForbidden); err != nil {
		return err
	}

	ct := resp.Header.Get("Content-Type")
	for _, want := range contentTypes {
		if strings.HasPrefix(ct, want) {
			return nil
		}
	}

	return fmt.Errorf("%w: Content-Type %q, want one of %v", errUnexpected, ct, contentTypes)
}

// listenerAuthLine is one line of testdata/listener_auth.txt.
type listenerAuthLine struct{ issue, owner, symptom string }

// gap is the known gap of the line. TestGuardKnownIssueIDs checks the issue
// column of the file statically, the way it checks Gap literals.
func (l listenerAuthLine) gap() *servetest.Gap {
	g := &servetest.Gap{Symptom: l.symptom}
	g.Issues = []string{l.issue}

	return g
}

// errBadListenerLine marks a malformed line of listener_auth.txt.
var errBadListenerLine = errors.New("bad listener_auth.txt line")

// readListenerAuth reads listener<TAB>issue<TAB>owner commit<TAB>symptom
// lines, sorted by listener.
func readListenerAuth(path string) (map[string]listenerAuthLine, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	out := map[string]listenerAuthLine{}
	prev := ""

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Split(sc.Text(), "\t")
		if len(fields) != 4 || fields[0] <= prev || fields[1] == "" || fields[2] == "" || fields[3] == "" {
			return nil, fmt.Errorf("%w: %q (want listener, issue, owner, symptom; sorted, no duplicates)", errBadListenerLine, sc.Text())
		}

		prev = fields[0]
		out[fields[0]] = listenerAuthLine{issue: fields[1], owner: fields[2], symptom: fields[3]}
	}

	return out, sc.Err()
}

// ociVCNClient is the oci-go-sdk networking client aimed at the OCI listener.
func ociVCNClient(inst *servetest.Instance, cp common.ConfigurationProvider) (core.VirtualNetworkClient, error) {
	c, err := core.NewVirtualNetworkClientWithConfigurationProvider(cp)
	if err != nil {
		return c, err
	}

	c.Host = inst.URL[servetest.OCI]

	return c, nil
}

// wantOCIError checks that an oci-go-sdk call failed with status and code.
func wantOCIError(op string, err error, status int, code string) error {
	if err == nil {
		return fmt.Errorf("%w: %s: succeeded, want %d %s", errUnexpected, op, status, code)
	}

	se, ok := common.IsServiceError(err)
	if !ok || se.GetHTTPStatusCode() != status || se.GetCode() != code {
		return fmt.Errorf("%w: %s: %v, want %d %s", errUnexpected, op, err, status, code)
	}

	return nil
}

// ociUnsignedRejected is G11: under --enforce-auth an OCI call with no
// credentials, with a garbage signature, or signed with a key no user holds
// answers 401 NotAuthenticated.
func ociUnsignedRejected(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	u := inst.URL[servetest.OCI] + "/20160918/vcns"
	body := `{"compartmentId":"` + config.DefaultTenancyOCID + `","cidrBlock":"10.0.0.0/16"}`

	for _, c := range []struct{ name, auth string }{
		{"create VCN without credentials", ""},
		{"create VCN with a garbage signature",
			`Signature version="1",keyId="t/u/f",algorithm="rsa-sha256",headers="date",signature="Z2FyYmFnZQ=="`},
	} {
		hdr := map[string]string{"Content-Type": "application/json"}
		if c.auth != "" {
			hdr["Authorization"] = c.auth
		}

		resp, err := rawCall(ctx, inst, http.MethodPost, u, body, hdr)
		if err != nil {
			return err
		}

		if err := resp.want(c.name, http.StatusUnauthorized); err != nil {
			return err
		}

		if code := resp.jsonField("code"); code != "NotAuthenticated" {
			return fmt.Errorf("%w: %s: code %v, want NotAuthenticated", errUnexpected, c.name, code)
		}
	}

	cp, err := sdkconfig.OCI()
	if err != nil {
		return err
	}

	vcn, err := ociVCNClient(inst, cp)
	if err != nil {
		return err
	}

	_, err = vcn.ListVcns(ctx, core.ListVcnsRequest{
		CompartmentId: common.String(config.DefaultTenancyOCID), RequestMetadata: ociNoRetry(),
	})

	return wantOCIError("ListVcns signed with an unknown key", err, http.StatusUnauthorized, "NotAuthenticated")
}

// ociSignedKeyWorks: with the admin token a user is created and given an API
// key, the way the console bootstraps the first key. oci-go-sdk signing with
// that key creates and reads a VCN and lists the key; once the key is
// deleted, the same signature is refused.
func ociSignedKeyWorks(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	userID, fp, keyPEM, err := ociUserWithAPIKey(ctx, inst, "d2-user")
	if err != nil {
		return err
	}

	cp := common.NewRawConfigurationProvider(config.DefaultTenancyOCID, userID, "us-ashburn-1", fp, keyPEM, nil)

	vcn, err := ociVCNClient(inst, cp)
	if err != nil {
		return err
	}

	created, err := vcn.CreateVcn(ctx, core.CreateVcnRequest{
		CreateVcnDetails: core.CreateVcnDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), CidrBlock: common.String("10.0.0.0/16"),
		},
		RequestMetadata: ociNoRetry(),
	})
	if err != nil {
		return fmt.Errorf("CreateVcn signed with the uploaded key: %w", err)
	}

	get := core.GetVcnRequest{VcnId: created.Id, RequestMetadata: ociNoRetry()}
	if _, err := vcn.GetVcn(ctx, get); err != nil {
		return fmt.Errorf("GetVcn signed with the uploaded key: %w", err)
	}

	iam, err := identity.NewIdentityClientWithConfigurationProvider(cp)
	if err != nil {
		return err
	}

	iam.Host = inst.URL[servetest.OCI]

	keys, err := iam.ListApiKeys(ctx, identity.ListApiKeysRequest{UserId: &userID, RequestMetadata: ociNoRetry()})
	if err != nil {
		return fmt.Errorf("ListApiKeys: %w", err)
	}

	if len(keys.Items) != 1 || keys.Items[0].Fingerprint == nil || *keys.Items[0].Fingerprint != fp {
		return fmt.Errorf("%w: ListApiKeys = %+v, want the one key %s", errUnexpected, keys.Items, fp)
	}

	del := identity.DeleteApiKeyRequest{UserId: &userID, Fingerprint: &fp, RequestMetadata: ociNoRetry()}
	if _, err := iam.DeleteApiKey(ctx, del); err != nil {
		return fmt.Errorf("DeleteApiKey: %w", err)
	}

	_, err = vcn.GetVcn(ctx, get)

	return wantOCIError("GetVcn after its key was deleted", err, http.StatusUnauthorized, "NotAuthenticated")
}

// ociPublicBucketAnonymous: under --enforce-auth an object in a bucket with
// publicAccessType ObjectRead is read with curl and no credentials, as on real
// OCI, while the same object in a private bucket stays hidden (404
// BucketNotFound), a missing object answers 404 ObjectNotFound and a write
// without credentials is refused.
func ociPublicBucketAnonymous(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	base := inst.URL[servetest.OCI]
	admin := map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + inst.AdminToken}

	resp, err := rawCall(ctx, inst, http.MethodGet, base+"/n/", "", admin)
	if err != nil {
		return err
	}

	var ns string
	if err := json.Unmarshal(resp.Body, &ns); err != nil || ns == "" {
		return fmt.Errorf("%w: GetNamespace: %s", errUnexpected, resp.Body)
	}

	for bucket, access := range map[string]string{"pub": "ObjectRead", "priv": "NoPublicAccess"} {
		resp, err = rawCall(ctx, inst, http.MethodPost, base+"/n/"+ns+"/b",
			`{"name":"`+bucket+`","compartmentId":"`+config.DefaultTenancyOCID+`","publicAccessType":"`+access+`"}`, admin)
		if err != nil {
			return err
		}

		if err := resp.want("CreateBucket "+bucket, http.StatusOK); err != nil {
			return err
		}

		resp, err = rawCall(ctx, inst, http.MethodPut, base+"/n/"+ns+"/b/"+bucket+"/o/hello.txt", "hello",
			map[string]string{"Authorization": "Bearer " + inst.AdminToken})
		if err != nil {
			return err
		}

		if err := resp.want("PutObject "+bucket, http.StatusOK); err != nil {
			return err
		}
	}

	for _, c := range []struct {
		name, method, path, body string
		status                   int
		code                     string // the OCI error code, when the answer has a body
	}{
		{"anonymous GetObject, public bucket", http.MethodGet, "/b/pub/o/hello.txt", "", http.StatusOK, ""},
		{"anonymous HeadObject, public bucket", http.MethodHead, "/b/pub/o/hello.txt", "", http.StatusOK, ""},
		{"anonymous ListObjects, public bucket", http.MethodGet, "/b/pub/o", "", http.StatusOK, ""},
		{"anonymous GetObject, private bucket", http.MethodGet, "/b/priv/o/hello.txt", "", http.StatusNotFound, "BucketNotFound"},
		{"anonymous GetObject, missing bucket", http.MethodGet, "/b/nobucket/o/hello.txt", "", http.StatusNotFound, "BucketNotFound"},
		{"anonymous GetObject, missing object", http.MethodGet, "/b/pub/o/nope.txt", "", http.StatusNotFound, "ObjectNotFound"},
		{"anonymous PutObject, public bucket", http.MethodPut, "/b/pub/o/new.txt", "x", http.StatusUnauthorized, "NotAuthenticated"},
	} {
		resp, err = rawCall(ctx, inst, c.method, base+"/n/"+ns+c.path, c.body, nil)
		if err != nil {
			return err
		}

		if err := resp.want(c.name, c.status); err != nil {
			return err
		}

		if code := resp.jsonField("code"); c.code != "" && code != c.code {
			return fmt.Errorf("%w: %s: code %v, want %s", errUnexpected, c.name, code, c.code)
		}

		if c.name == "anonymous GetObject, public bucket" && string(resp.Body) != "hello" {
			return fmt.Errorf("%w: %s: body %q, want hello", errUnexpected, c.name, resp.Body)
		}
	}

	return nil
}

// ociUserWithAPIKey creates user name with the admin token and uploads a new
// RSA public key for it. It returns the user OCID, the key fingerprint the
// emulator reports (checked against the OCI format) and the private key PEM.
func ociUserWithAPIKey(ctx context.Context, inst *servetest.Instance, name string) (userID, fp, keyPEM string, err error) {
	base := inst.URL[servetest.OCI] + "/20160918/users"
	admin := map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + inst.AdminToken}

	resp, err := rawCall(ctx, inst, http.MethodPost, base,
		`{"compartmentId":"`+config.DefaultTenancyOCID+`","name":"`+name+`","description":"signs OCI calls"}`, admin)
	if err != nil {
		return "", "", "", err
	}

	if err := resp.want("CreateUser with the admin token", http.StatusOK); err != nil {
		return "", "", "", err
	}

	userID, _ = resp.jsonField("id").(string)

	key, err := rsa.GenerateKey(rand.Reader, ociKeyBits)
	if err != nil {
		return "", "", "", err
	}

	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return "", "", "", err
	}

	upload, _ := json.Marshal(map[string]string{"key": string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))})

	resp, err = rawCall(ctx, inst, http.MethodPost, base+"/"+userID+"/apiKeys", string(upload), admin)
	if err != nil {
		return "", "", "", err
	}

	if err := resp.want("UploadApiKey with the admin token", http.StatusOK); err != nil {
		return "", "", "", err
	}

	fp, _ = resp.jsonField("fingerprint").(string)
	if want := ociFingerprint(der); fp != want {
		return "", "", "", fmt.Errorf("%w: UploadApiKey fingerprint %q, want %q", errUnexpected, fp, want)
	}

	keyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))

	return userID, fp, keyPEM, nil
}

// ociKeyBits is the size of the API signing keys the rows make.
const ociKeyBits = 2048

// ociFingerprint is OCI's API key fingerprint: the MD5 of the DER public key
// as colon-separated hex, what `openssl md5 -c` prints.
func ociFingerprint(der []byte) string {
	sum := md5.Sum(der) //nolint:gosec // the OCI fingerprint format, not a security hash

	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = hex.EncodeToString([]byte{b})
	}

	return strings.Join(parts, ":")
}

// issuedCluster is a cluster's API endpoint, the CA it advertises and the
// bearer token of the kubeconfig the cloud issued ("" when it issues none).
type issuedCluster struct {
	endpoint string
	ca       []byte
	token    string
	raw      []byte // the kubeconfig, when the cloud issued one
}

// aksCluster creates resource group rg and AKS cluster name over ARM and
// returns the admin kubeconfig listClusterAdminCredential gives.
func aksCluster(ctx context.Context, inst *servetest.Instance, rg, name string) (*issuedCluster, error) {
	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return nil, err
	}

	rgPath := "/subscriptions/" + azureSub + "/resourcegroups/" + rg

	resp, err := rawCall(ctx, inst, http.MethodPut, armURL(inst, rgPath, "2021-04-01"), `{"location":"eastus"}`, armHeaders())
	if err != nil {
		return nil, err
	}

	if err := resp.want("create resource group", http.StatusOK, http.StatusCreated); err != nil {
		return nil, err
	}

	cluster := rgPath + "/providers/Microsoft.ContainerService/managedClusters/" + name

	resp, err = rawCall(ctx, inst, http.MethodPut, armURL(inst, cluster, aksAPIVersion),
		`{"location":"eastus","properties":{"dnsPrefix":"`+name+`","agentPoolProfiles":[{"name":"nodepool1","count":1,"mode":"System"}]}}`,
		armHeaders())
	if err != nil {
		return nil, err
	}

	if err := resp.want("create AKS cluster", http.StatusOK, http.StatusCreated); err != nil {
		return nil, err
	}

	return aksAdminCredential(ctx, inst, rg, name)
}

// aksAdminCredential returns the admin kubeconfig listClusterAdminCredential
// gives for AKS cluster name, or servetest.ErrNotFound when there is none.
func aksAdminCredential(ctx context.Context, inst *servetest.Instance, rg, name string) (*issuedCluster, error) {
	cluster := "/subscriptions/" + azureSub + "/resourcegroups/" + rg + "/providers/Microsoft.ContainerService/managedClusters/" + name

	resp, err := rawCall(ctx, inst, http.MethodPost, armURL(inst, cluster+"/listClusterAdminCredential", aksAPIVersion), "", armHeaders())
	if err != nil {
		return nil, err
	}

	if resp.Status == http.StatusNotFound {
		return nil, fmt.Errorf("%w: %s", servetest.ErrNotFound, resp.Body)
	}

	if err := resp.want("listClusterAdminCredential", http.StatusOK); err != nil {
		return nil, err
	}

	var creds struct {
		Kubeconfigs []struct{ Value []byte } `json:"kubeconfigs"`
	}

	if err := json.Unmarshal(resp.Body, &creds); err != nil || len(creds.Kubeconfigs) == 0 {
		return nil, fmt.Errorf("%w: listClusterAdminCredential: %s", errUnexpected, resp.Body)
	}

	return issuedFromKubeconfig(creds.Kubeconfigs[0].Value)
}

// aksAPIVersion is a Microsoft.ContainerService api-version.
const aksAPIVersion = "2024-02-01"

// issuedFromKubeconfig reads the cluster, CA and token of a kubeconfig.
func issuedFromKubeconfig(raw []byte) (*issuedCluster, error) {
	cfg, err := clientcmd.RESTConfigFromKubeConfig(raw)
	if err != nil {
		return nil, fmt.Errorf("kubeconfig: %w", err)
	}

	return &issuedCluster{endpoint: cfg.Host, ca: cfg.CAData, token: cfg.BearerToken, raw: raw}, nil
}

// gkeCluster creates GKE cluster name with the admin token and returns what
// GetCluster advertises, as `gcloud container clusters get-credentials`
// reads it.
func gkeCluster(ctx context.Context, inst *servetest.Instance, name string) (*issuedCluster, error) {
	base := inst.URL[servetest.GCP] + "/v1/projects/" + defaultProject + "/locations/us-central1/clusters"
	hdr := map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + inst.AdminToken}

	resp, err := rawCall(ctx, inst, http.MethodPost, base, `{"cluster":{"name":"`+name+`","initialNodeCount":1}}`, hdr)
	if err != nil {
		return nil, err
	}

	if err := resp.want("create GKE cluster", http.StatusOK); err != nil {
		return nil, err
	}

	resp, err = rawCall(ctx, inst, http.MethodGet, base+"/"+name, "", hdr)
	if err != nil {
		return nil, err
	}

	if err := resp.want("get GKE cluster", http.StatusOK); err != nil {
		return nil, err
	}

	endpoint, _ := resp.jsonField("endpoint").(string)
	caB64, _ := resp.jsonField("masterAuth.clusterCaCertificate").(string)

	ca, err := base64.StdEncoding.DecodeString(caB64)
	if err != nil || endpoint == "" {
		return nil, fmt.Errorf("%w: GKE cluster endpoint %q, CA %q", errUnexpected, endpoint, caB64)
	}

	return &issuedCluster{endpoint: "https://" + endpoint, ca: ca}, nil
}

// k8sAnonymousRefused is G12a, G12c and G12d: an anonymous request to an EKS
// cluster answers 401 Unauthorized outside the health endpoints, and to an AKS
// or GKE cluster 403 Forbidden, where system:anonymous may read only health
// and /version.
func k8sAnonymousRefused(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	eks, err := seededEKSCluster(ctx, inst, "d2-eks")
	if err != nil {
		return err
	}

	if err := anonymousK8s(ctx, "EKS", &issuedCluster{endpoint: eks.endpoint, ca: eks.ca}, http.StatusUnauthorized); err != nil {
		return err
	}

	aks, err := aksCluster(ctx, inst, "rg-d2", "aks-d2")
	if err != nil {
		return err
	}

	if err := anonymousK8s(ctx, "AKS", aks, http.StatusForbidden); err != nil {
		return err
	}

	gke, err := gkeCluster(ctx, inst, "d2-gke")
	if err != nil {
		return err
	}

	return anonymousK8s(ctx, "GKE", gke, http.StatusForbidden)
}

// anonymousK8s sends anonymous requests to cluster c: a ConfigMap create
// answers want with a Kubernetes Status, the health endpoints answer 200, and
// /version answers 200 unless anonymous requests get 401.
func anonymousK8s(ctx context.Context, flavor string, c *issuedCluster, want int) error {
	hc, err := k8sHTTPClient(c.endpoint, c.ca, "")
	if err != nil {
		return err
	}

	resp, err := k8sCall(ctx, hc, http.MethodPost, c.endpoint+"/api/v1/namespaces/default/configmaps",
		`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"anonymous"}}`)
	if err != nil {
		return err
	}

	if err := resp.want(flavor+" anonymous ConfigMap create", want); err != nil {
		return err
	}

	if kind := resp.jsonField("kind"); kind != "Status" {
		return fmt.Errorf("%w: %s anonymous: kind %v, want a Kubernetes Status", errUnexpected, flavor, kind)
	}

	const forbidden = `configmaps is forbidden: User "system:anonymous" cannot create resource "configmaps" in API group "" ` +
		`in the namespace "default"`
	if msg := resp.jsonField("message"); want == http.StatusForbidden && msg != forbidden {
		return fmt.Errorf("%w: %s anonymous: message %v, want %s", errUnexpected, flavor, msg, forbidden)
	}

	open := []string{"/healthz", "/livez", "/readyz"}
	if want != http.StatusUnauthorized {
		open = append(open, "/version")
	}

	for _, p := range open {
		resp, err := k8sCall(ctx, hc, http.MethodGet, c.endpoint+p, "")
		if err != nil {
			return err
		}

		if err := resp.want(flavor+" anonymous GET "+p, http.StatusOK); err != nil {
			return err
		}
	}

	return nil
}

// k8sKubeconfigToken is G12e and G19: the token of a cluster's admin
// kubeconfig works on that cluster; the token of another cluster and a
// garbage token answer 401 and create nothing.
func k8sKubeconfigToken(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	a, err := aksCluster(ctx, inst, "rg-d2", "aks-a")
	if err != nil {
		return err
	}

	b, err := aksCluster(ctx, inst, "rg-d2", "aks-b")
	if err != nil {
		return err
	}

	configMaps := a.endpoint + "/api/v1/namespaces/default/configmaps"

	cases := []struct {
		name, token, method, url, body string
		want                           int
	}{
		{"list namespaces with the cluster's own token", a.token, http.MethodGet, a.endpoint + "/api/v1/namespaces", "", http.StatusOK},
		{"list namespaces with the token of another cluster", b.token, http.MethodGet, a.endpoint + "/api/v1/namespaces", "",
			http.StatusUnauthorized},
		{"create a ConfigMap with a garbage token", "garbage", http.MethodPost, configMaps,
			`{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"garbage"}}`, http.StatusUnauthorized},
		{"read the ConfigMap the garbage token sent", a.token, http.MethodGet, configMaps + "/garbage", "", http.StatusNotFound},
	}

	for _, c := range cases {
		hc, err := k8sHTTPClient(a.endpoint, a.ca, c.token)
		if err != nil {
			return err
		}

		resp, err := k8sCall(ctx, hc, c.method, c.url, c.body)
		if err != nil {
			return err
		}

		if err := resp.want(c.name, c.want); err != nil {
			return err
		}
	}

	return nil
}

// k8sCloudPortNeedsClusterToken: a cluster's API is also mounted under /k8s
// on the cloud ports, and there it takes the same credentials as on the
// Kubernetes listener. An ARM token the Azure gate accepts reaches no
// cluster object, an anonymous request gets AKS's 403, and the cluster's
// kubeconfig token works.
func k8sCloudPortNeedsClusterToken(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := aksCluster(ctx, inst, "rg-d2", "aks-port")
	if err != nil {
		return err
	}

	u, err := url.Parse(c.endpoint)
	if err != nil {
		return err
	}

	onAzure := inst.URL[servetest.Azure] + u.Path
	configMaps := "/api/v1/namespaces/default/configmaps"
	cm := func(name string) string {
		return `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"` + name + `"}}`
	}
	withToken := map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + c.token}

	cases := []struct {
		name, method, url, body string
		header                  map[string]string
		want                    int
	}{
		{"create a ConfigMap on the Azure port with an ARM token", http.MethodPost, onAzure + configMaps, cm("arm-token"),
			armHeaders(), http.StatusUnauthorized},
		{"list namespaces on the Azure port without credentials", http.MethodGet, onAzure + "/api/v1/namespaces", "",
			nil, http.StatusForbidden},
		{"create a ConfigMap on the Azure port with the cluster token", http.MethodPost, onAzure + configMaps, cm("cluster-token"),
			withToken, http.StatusCreated},
	}

	for _, tc := range cases {
		resp, err := rawCall(ctx, inst, tc.method, tc.url, tc.body, tc.header)
		if err != nil {
			return err
		}

		if err := resp.want(tc.name, tc.want); err != nil {
			return err
		}
	}

	hc, err := k8sHTTPClient(c.endpoint, c.ca, c.token)
	if err != nil {
		return err
	}

	for name, want := range map[string]int{"cluster-token": http.StatusOK, "arm-token": http.StatusNotFound} {
		resp, err := k8sCall(ctx, hc, http.MethodGet, c.endpoint+configMaps+"/"+name, "")
		if err != nil {
			return err
		}

		if err := resp.want("read ConfigMap "+name+" on the Kubernetes listener", want); err != nil {
			return err
		}
	}

	return nil
}

// k8sSameOnEveryCloudPort: a cluster's API is mounted under /k8s on the
// Kubernetes listener and on every cloud port, and each cloud port answers
// it like the listener, with auth on or off: an anonymous list, a list with
// the cluster token and a request for a cluster that does not exist.
func k8sSameOnEveryCloudPort(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := aksCluster(ctx, inst, "rg-every-port", "aks-every-port")
	if err != nil {
		return err
	}

	u, err := url.Parse(c.endpoint)
	if err != nil {
		return err
	}

	anonymous, withToken := http.StatusOK, http.StatusOK
	if inst.AdminToken != "" { // --enforce-auth: AKS refuses an anonymous request
		anonymous = http.StatusForbidden
	}

	namespaces := u.Path + "/api/v1/namespaces"
	cases := []struct {
		name, path, token string
		want              int
	}{
		{"anonymous list", namespaces, "", anonymous},
		{"list with the cluster token", namespaces, c.token, withToken},
		{"list in a cluster that does not exist", "/k8s/no-such-cluster/api/v1/namespaces", c.token, http.StatusNotFound},
	}

	for _, tc := range cases {
		hc, err := k8sHTTPClient(c.endpoint, c.ca, tc.token)
		if err != nil {
			return err
		}

		ref, err := k8sCall(ctx, hc, http.MethodGet, inst.URL[servetest.K8s]+tc.path, "")
		if err != nil {
			return err
		}

		if err := ref.want(tc.name+" on the Kubernetes listener", tc.want); err != nil {
			return err
		}

		for _, cloud := range []servetest.Cloud{servetest.AWS, servetest.Azure, servetest.GCP, servetest.OCI} {
			var header map[string]string
			if tc.token != "" {
				header = map[string]string{"Authorization": "Bearer " + tc.token}
			}

			resp, err := rawCall(ctx, inst, http.MethodGet, inst.URL[cloud]+tc.path, "", header)
			if err != nil {
				return err
			}

			op := fmt.Sprintf("%s on the %s port", tc.name, cloud)
			if err := resp.want(op, tc.want); err != nil {
				return err
			}

			if got, want := resp.jsonField("kind"), ref.jsonField("kind"); got != want {
				return fmt.Errorf("%w: %s: kind %v, want %v like the Kubernetes listener", errUnexpected, op, got, want)
			}
		}
	}

	return nil
}

// k8sKubectlToken is CL3: kubectl with an AKS cluster's admin kubeconfig
// lists namespaces; with the token swapped for a garbage one kubectl reports
// Unauthorized.
func k8sKubectlToken(t *testing.T, inst *servetest.Instance) error {
	kubectl := servetest.RequireTool(t, "kubectl")
	ctx := t.Context()

	c, err := aksCluster(ctx, inst, "rg-d2", "aks-kubectl")
	if err != nil {
		return err
	}

	dir := t.TempDir()
	env := servetest.CLIEnv(t, inst, servetest.K8s)

	run := func(kubeconfig []byte) (string, error) {
		path := filepath.Join(dir, "kubeconfig")
		if err := os.WriteFile(path, kubeconfig, 0o600); err != nil {
			return "", err
		}

		cmd := exec.CommandContext(ctx, kubectl, "--kubeconfig", path, "get", "namespaces", "-o", "name")
		cmd.Env = env

		out, err := cmd.CombinedOutput()

		return string(out), err
	}

	out, err := run(c.raw)
	if err != nil || !strings.Contains(out, "namespace/default") {
		return fmt.Errorf("%w: kubectl get namespaces with the issued kubeconfig: %v: %s", errUnexpected, err, out)
	}

	garbage := strings.Replace(string(c.raw), "token: "+c.token, "token: garbage", 1)

	out, err = run([]byte(garbage))
	if err == nil {
		return fmt.Errorf("%w: kubectl with a garbage token succeeded: %s", errUnexpected, out)
	}

	if !strings.Contains(out, "Unauthorized") {
		return fmt.Errorf("%w: kubectl with a garbage token: %s, want Unauthorized", errUnexpected, out)
	}

	return nil
}
