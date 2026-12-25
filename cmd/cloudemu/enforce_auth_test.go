//go:build unix

package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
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
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	awseks "github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	gcpiam "google.golang.org/api/iam/v1"
	"google.golang.org/api/option"
	storagev1 "google.golang.org/api/storage/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestServeEnforceAuth holds the --enforce-auth rows: each cloud's
// authentication answers through real clients, and the admin control plane.
func TestServeEnforceAuth(t *testing.T) {
	auth := []servetest.Option{servetest.WithEnforceAuth("")}

	runServeRows(t, []serveRow{
		{Name: "aws/auth/unsigned", Opts: auth, Run: awsUnsignedRejected},
		{Name: "aws/auth/seeded-key", Opts: auth, Run: awsSeededKeyWorks},
		{Name: "aws/auth/bad-signature", Opts: auth, Run: awsBadSignature},
		{Name: "aws/auth/dynamodb-shape", Opts: auth, Run: awsDynamoDBAuthShape},
		{Name: "azure/auth/bearer", Opts: auth, Run: azureBearer},
		{Name: "gcp/auth/bearer", Opts: auth, Run: gcpBearer},
		{
			Name: "openshift/auth/oauth",
			Opts: append(auth, servetest.WithProviders(servetest.Azure, servetest.K8s)),
			Run:  openshiftOAuthToken,
		},
		{Name: "admin/auth", Leg: servetest.LegOther, Opts: auth, Run: adminAuth},
		{
			Name: "k8s/auth/eks-get-token",
			Opts: append(auth, servetest.WithProviders(servetest.AWS, servetest.K8s)),
			Run:  eksGetTokenAccepted,
		},
	})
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
// with 403 SignatureDoesNotMatch, read by the SDK of a query service (STS)
// and a JSON service (DynamoDB). The S3 REST-XML shape of the same refusal is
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

	return wantAPIError("ListTables with a wrong secret", err, http.StatusForbidden, "SignatureDoesNotMatch")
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
