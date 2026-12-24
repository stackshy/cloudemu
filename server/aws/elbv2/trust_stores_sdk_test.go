package elbv2_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awselbv2 "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	elbv2types "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
	"github.com/aws/smithy-go"

	"github.com/stackshy/cloudemu/v2"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

type trustEnv struct {
	client *awselbv2.Client
	cloud  *awsprovider.Provider
	url    string
	ca     []byte
	crl    []byte
}

func newTrustEnv(t *testing.T) *trustEnv {
	t.Helper()

	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	if err != nil {
		t.Fatal(err)
	}

	cfg.BaseEndpoint = aws.String(ts.URL)

	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "ca"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	caCert, _ := x509.ParseCertificate(der)
	crlDER, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		Number: big.NewInt(1), ThisUpdate: time.Now(), NextUpdate: time.Now().Add(time.Hour),
		RevokedCertificateEntries: []x509.RevocationListEntry{
			{SerialNumber: big.NewInt(7), RevocationTime: time.Now()},
			{SerialNumber: big.NewInt(8), RevocationTime: time.Now()},
		},
	}, caCert, key)
	if err != nil {
		t.Fatal(err)
	}

	env := &trustEnv{
		client: awselbv2.NewFromConfig(cfg), cloud: cloud, url: ts.URL,
		ca:  pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		crl: pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: crlDER}),
	}

	ctx := context.Background()
	if err := cloud.S3.CreateBucket(ctx, "pki"); err != nil {
		t.Fatal(err)
	}

	if err := cloud.S3.PutObject(ctx, "pki", "ca.pem", env.ca, "application/x-pem-file", nil); err != nil {
		t.Fatal(err)
	}

	if err := cloud.S3.PutObject(ctx, "pki", "dir/my crl.pem", env.crl, "application/x-pem-file", nil); err != nil {
		t.Fatal(err)
	}

	return env
}

func apiCode(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorCode()
	}

	return ""
}

func (e *trustEnv) createStore(t *testing.T, name string) string {
	t.Helper()

	out, err := e.client.CreateTrustStore(context.Background(), &awselbv2.CreateTrustStoreInput{
		Name: aws.String(name), CaCertificatesBundleS3Bucket: aws.String("pki"), CaCertificatesBundleS3Key: aws.String("ca.pem"),
		Tags: []elbv2types.Tag{{Key: aws.String("env"), Value: aws.String("test")}},
	})
	if err != nil {
		t.Fatalf("CreateTrustStore: %v", err)
	}

	return aws.ToString(out.TrustStores[0].TrustStoreArn)
}

func fetch(t *testing.T, url string) []byte {
	t.Helper()

	resp, err := http.Get(url) //nolint:gosec,noctx // test server URL
	if err != nil {
		t.Fatal(err)
	}

	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", url, resp.StatusCode, body)
	}

	return body
}

func TestSDKTrustStoreLifecycle(t *testing.T) {
	env := newTrustEnv(t)
	ctx := context.Background()
	c := env.client

	arn := env.createStore(t, "my-store")

	desc, err := c.DescribeTrustStores(ctx, &awselbv2.DescribeTrustStoresInput{Names: []string{"my-store"}})
	if err != nil {
		t.Fatal(err)
	}

	ts := desc.TrustStores[0]
	if aws.ToString(ts.TrustStoreArn) != arn || ts.Status != elbv2types.TrustStoreStatusActive ||
		aws.ToInt32(ts.NumberOfCaCertificates) != 1 || aws.ToInt64(ts.TotalRevokedEntries) != 0 {
		t.Fatalf("trust store = %+v", ts)
	}

	tags, err := c.DescribeTags(ctx, &awselbv2.DescribeTagsInput{ResourceArns: []string{arn}})
	if err != nil || len(tags.TagDescriptions) != 1 || aws.ToString(tags.TagDescriptions[0].Tags[0].Key) != "env" {
		t.Fatalf("DescribeTags = %+v, %v", tags, err)
	}

	bundle, err := c.GetTrustStoreCaCertificatesBundle(ctx, &awselbv2.GetTrustStoreCaCertificatesBundleInput{TrustStoreArn: aws.String(arn)})
	if err != nil {
		t.Fatal(err)
	}

	if got := fetch(t, aws.ToString(bundle.Location)); !bytes.Equal(got, env.ca) {
		t.Fatalf("bundle Location returned %d bytes, want the stored bundle", len(got))
	}

	_, err = c.CreateTrustStore(ctx, &awselbv2.CreateTrustStoreInput{
		Name: aws.String("my-store"), CaCertificatesBundleS3Bucket: aws.String("pki"), CaCertificatesBundleS3Key: aws.String("ca.pem"),
	})
	if apiCode(err) != "DuplicateTrustStoreName" {
		t.Fatalf("duplicate: %v", err)
	}

	_, err = c.CreateTrustStore(ctx, &awselbv2.CreateTrustStoreInput{
		Name: aws.String("other"), CaCertificatesBundleS3Bucket: aws.String("pki"), CaCertificatesBundleS3Key: aws.String("missing"),
	})
	if apiCode(err) != "CaCertificatesBundleNotFound" {
		t.Fatalf("missing bundle: %v", err)
	}

	_, err = c.DescribeTrustStores(ctx, &awselbv2.DescribeTrustStoresInput{TrustStoreArns: []string{arn + "x"}})
	var nf *elbv2types.TrustStoreNotFoundException
	if !errors.As(err, &nf) {
		t.Fatalf("unknown arn: %v", err)
	}

	_, err = c.ModifyTrustStore(ctx, &awselbv2.ModifyTrustStoreInput{
		TrustStoreArn: aws.String(arn), CaCertificatesBundleS3Bucket: aws.String("pki"), CaCertificatesBundleS3Key: aws.String("ca.pem"),
	})
	if err != nil {
		t.Fatalf("ModifyTrustStore: %v", err)
	}

	if _, err = c.DeleteTrustStore(ctx, &awselbv2.DeleteTrustStoreInput{TrustStoreArn: aws.String(arn)}); err != nil {
		t.Fatalf("DeleteTrustStore: %v", err)
	}
}

func TestSDKTrustStorePaging(t *testing.T) {
	env := newTrustEnv(t)

	for _, n := range []string{"a", "b", "c"} {
		env.createStore(t, n)
	}

	first, err := env.client.DescribeTrustStores(context.Background(), &awselbv2.DescribeTrustStoresInput{PageSize: aws.Int32(2)})
	if err != nil || len(first.TrustStores) != 2 || first.NextMarker == nil {
		t.Fatalf("page 1 = %+v, %v", first, err)
	}

	second, err := env.client.DescribeTrustStores(context.Background(), &awselbv2.DescribeTrustStoresInput{
		PageSize: aws.Int32(2), Marker: first.NextMarker,
	})
	if err != nil || len(second.TrustStores) != 1 || second.NextMarker != nil {
		t.Fatalf("page 2 = %+v, %v", second, err)
	}
}

func TestSDKTrustStoreRevocations(t *testing.T) {
	env := newTrustEnv(t)
	ctx := context.Background()
	c := env.client
	arn := env.createStore(t, "rev")

	add, err := c.AddTrustStoreRevocations(ctx, &awselbv2.AddTrustStoreRevocationsInput{
		TrustStoreArn: aws.String(arn),
		RevocationContents: []elbv2types.RevocationContent{
			{RevocationType: elbv2types.RevocationTypeCrl, S3Bucket: aws.String("pki"), S3Key: aws.String("dir/my crl.pem")},
		},
	})
	if err != nil {
		t.Fatalf("AddTrustStoreRevocations: %v", err)
	}

	r := add.TrustStoreRevocations[0]
	if aws.ToInt64(r.RevocationId) != 1 || aws.ToInt64(r.NumberOfRevokedEntries) != 2 || r.RevocationType != elbv2types.RevocationTypeCrl {
		t.Fatalf("revocation = %+v", r)
	}

	desc, err := c.DescribeTrustStoreRevocations(ctx, &awselbv2.DescribeTrustStoreRevocationsInput{TrustStoreArn: aws.String(arn)})
	if err != nil || len(desc.TrustStoreRevocations) != 1 {
		t.Fatalf("describe = %+v, %v", desc, err)
	}

	store, _ := c.DescribeTrustStores(ctx, &awselbv2.DescribeTrustStoresInput{TrustStoreArns: []string{arn}})
	if aws.ToInt64(store.TrustStores[0].TotalRevokedEntries) != 2 {
		t.Fatalf("total revoked = %v", store.TrustStores[0].TotalRevokedEntries)
	}

	content, err := c.GetTrustStoreRevocationContent(ctx, &awselbv2.GetTrustStoreRevocationContentInput{
		TrustStoreArn: aws.String(arn), RevocationId: aws.Int64(1),
	})
	if err != nil {
		t.Fatal(err)
	}

	if got := fetch(t, aws.ToString(content.Location)); !bytes.Equal(got, env.crl) {
		t.Fatalf("revocation Location returned %d bytes, want the CRL", len(got))
	}

	_, err = c.AddTrustStoreRevocations(ctx, &awselbv2.AddTrustStoreRevocationsInput{
		TrustStoreArn: aws.String(arn),
		RevocationContents: []elbv2types.RevocationContent{
			{RevocationType: elbv2types.RevocationTypeCrl, S3Bucket: aws.String("pki"), S3Key: aws.String("ca.pem")},
		},
	})
	if apiCode(err) != "InvalidRevocationContent" {
		t.Fatalf("not a CRL: %v", err)
	}

	_, err = c.RemoveTrustStoreRevocations(ctx, &awselbv2.RemoveTrustStoreRevocationsInput{
		TrustStoreArn: aws.String(arn), RevocationIds: []int64{42},
	})
	if apiCode(err) != "RevocationIdNotFound" {
		t.Fatalf("remove unknown: %v", err)
	}

	if _, err = c.RemoveTrustStoreRevocations(ctx, &awselbv2.RemoveTrustStoreRevocationsInput{
		TrustStoreArn: aws.String(arn), RevocationIds: []int64{1},
	}); err != nil {
		t.Fatalf("remove: %v", err)
	}
}

func TestSDKMutualAuthenticationAndInUse(t *testing.T) {
	env := newTrustEnv(t)
	ctx := context.Background()
	c := env.client
	tsARN := env.createStore(t, "mtls")

	lb, err := c.CreateLoadBalancer(ctx, &awselbv2.CreateLoadBalancerInput{
		Name: aws.String("mtls-lb"), Subnets: []string{"subnet-1", "subnet-2"},
	})
	if err != nil {
		t.Fatal(err)
	}

	lbARN := aws.ToString(lb.LoadBalancers[0].LoadBalancerArn)

	listener, err := c.CreateListener(ctx, &awselbv2.CreateListenerInput{
		LoadBalancerArn: aws.String(lbARN), Protocol: elbv2types.ProtocolEnumHttps, Port: aws.Int32(443),
		Certificates:   []elbv2types.Certificate{{CertificateArn: aws.String("arn:aws:acm:us-east-1:123456789012:certificate/x")}},
		DefaultActions: []elbv2types.Action{{Type: elbv2types.ActionTypeEnumFixedResponse, FixedResponseConfig: &elbv2types.FixedResponseActionConfig{StatusCode: aws.String("200")}}},
		MutualAuthentication: &elbv2types.MutualAuthenticationAttributes{
			Mode: aws.String("verify"), TrustStoreArn: aws.String(tsARN), IgnoreClientCertificateExpiry: aws.Bool(true),
		},
	})
	if err != nil {
		t.Fatalf("CreateListener: %v", err)
	}

	ma := listener.Listeners[0].MutualAuthentication
	if aws.ToString(ma.Mode) != "verify" || aws.ToString(ma.TrustStoreArn) != tsARN ||
		!aws.ToBool(ma.IgnoreClientCertificateExpiry) || ma.TrustStoreAssociationStatus != elbv2types.TrustStoreAssociationStatusEnumActive ||
		ma.AdvertiseTrustStoreCaNames != elbv2types.AdvertiseTrustStoreCaNamesEnumOff {
		t.Fatalf("mutual auth = %+v", ma)
	}

	lARN := aws.ToString(listener.Listeners[0].ListenerArn)

	got, err := c.DescribeListeners(ctx, &awselbv2.DescribeListenersInput{ListenerArns: []string{lARN}})
	if err != nil || aws.ToString(got.Listeners[0].MutualAuthentication.TrustStoreArn) != tsARN {
		t.Fatalf("describe listener = %+v, %v", got, err)
	}

	assoc, err := c.DescribeTrustStoreAssociations(ctx, &awselbv2.DescribeTrustStoreAssociationsInput{TrustStoreArn: aws.String(tsARN)})
	if err != nil || len(assoc.TrustStoreAssociations) != 1 || aws.ToString(assoc.TrustStoreAssociations[0].ResourceArn) != lbARN {
		t.Fatalf("associations = %+v, %v", assoc, err)
	}

	_, err = c.DeleteTrustStore(ctx, &awselbv2.DeleteTrustStoreInput{TrustStoreArn: aws.String(tsARN)})
	var inUse *elbv2types.TrustStoreInUseException
	if !errors.As(err, &inUse) {
		t.Fatalf("delete in use: %v", err)
	}

	_, err = c.DeleteSharedTrustStoreAssociation(ctx, &awselbv2.DeleteSharedTrustStoreAssociationInput{
		TrustStoreArn: aws.String(tsARN), ResourceArn: aws.String(lbARN),
	})
	if apiCode(err) != "DeleteAssociationSameAccount" {
		t.Fatalf("shared association: %v", err)
	}

	_, err = c.DeleteSharedTrustStoreAssociation(ctx, &awselbv2.DeleteSharedTrustStoreAssociationInput{
		TrustStoreArn: aws.String(tsARN), ResourceArn: aws.String(lARN),
	})
	if apiCode(err) != "AssociationNotFound" {
		t.Fatalf("unassociated: %v", err)
	}

	_, err = c.ModifyListener(ctx, &awselbv2.ModifyListenerInput{
		ListenerArn:          aws.String(lARN),
		MutualAuthentication: &elbv2types.MutualAuthenticationAttributes{Mode: aws.String("off")},
	})
	if err != nil {
		t.Fatalf("ModifyListener off: %v", err)
	}

	if _, err = c.DeleteTrustStore(ctx, &awselbv2.DeleteTrustStoreInput{TrustStoreArn: aws.String(tsARN)}); err != nil {
		t.Fatalf("delete after off: %v", err)
	}

	// mutual TLS needs an HTTPS listener.
	_, err = c.CreateListener(ctx, &awselbv2.CreateListenerInput{
		LoadBalancerArn: aws.String(lbARN), Protocol: elbv2types.ProtocolEnumHttp, Port: aws.Int32(80),
		DefaultActions:       []elbv2types.Action{{Type: elbv2types.ActionTypeEnumFixedResponse, FixedResponseConfig: &elbv2types.FixedResponseActionConfig{StatusCode: aws.String("200")}}},
		MutualAuthentication: &elbv2types.MutualAuthenticationAttributes{Mode: aws.String("passthrough")},
	})
	if apiCode(err) != "ValidationError" {
		t.Fatalf("http mutual auth: %v", err)
	}

	// AdvertiseTrustStoreCaNames only takes on or off.
	_, err = c.ModifyListener(ctx, &awselbv2.ModifyListenerInput{
		ListenerArn: aws.String(lARN),
		MutualAuthentication: &elbv2types.MutualAuthenticationAttributes{
			Mode: aws.String("passthrough"), AdvertiseTrustStoreCaNames: elbv2types.AdvertiseTrustStoreCaNamesEnum("yes"),
		},
	})
	if apiCode(err) != "ValidationError" {
		t.Fatalf("advertise ca names: %v", err)
	}
}

func TestSDKCapacityReservationAndResourcePolicy(t *testing.T) {
	env := newTrustEnv(t)
	ctx := context.Background()
	c := env.client

	lb, err := c.CreateLoadBalancer(ctx, &awselbv2.CreateLoadBalancerInput{
		Name: aws.String("cap-lb"), Subnets: []string{"subnet-1", "subnet-2"},
	})
	if err != nil {
		t.Fatal(err)
	}

	lbARN := aws.String(aws.ToString(lb.LoadBalancers[0].LoadBalancerArn))

	d, err := c.DescribeCapacityReservation(ctx, &awselbv2.DescribeCapacityReservationInput{LoadBalancerArn: lbARN})
	if err != nil || d.MinimumLoadBalancerCapacity != nil || len(d.CapacityReservationState) == 0 {
		t.Fatalf("empty describe = %+v, %v", d, err)
	}

	m, err := c.ModifyCapacityReservation(ctx, &awselbv2.ModifyCapacityReservationInput{
		LoadBalancerArn: lbARN, MinimumLoadBalancerCapacity: &elbv2types.MinimumLoadBalancerCapacity{CapacityUnits: aws.Int32(300)},
	})
	if err != nil {
		t.Fatalf("modify: %v", err)
	}

	if aws.ToInt32(m.MinimumLoadBalancerCapacity.CapacityUnits) != 300 || m.LastModifiedTime == nil ||
		m.CapacityReservationState[0].State.Code != elbv2types.CapacityReservationStateEnumProvisioned {
		t.Fatalf("modified = %+v", m)
	}

	_, err = c.ModifyCapacityReservation(ctx, &awselbv2.ModifyCapacityReservationInput{
		LoadBalancerArn: lbARN, MinimumLoadBalancerCapacity: &elbv2types.MinimumLoadBalancerCapacity{CapacityUnits: aws.Int32(50)},
	})
	var ic *elbv2types.InvalidConfigurationRequestException
	if !errors.As(err, &ic) {
		t.Fatalf("below minimum: %v", err)
	}

	_, err = c.DescribeCapacityReservation(ctx, &awselbv2.DescribeCapacityReservationInput{LoadBalancerArn: aws.String("arn:nope")})
	if apiCode(err) != "LoadBalancerNotFound" {
		t.Fatalf("unknown lb: %v", err)
	}

	if _, err = c.ModifyCapacityReservation(ctx, &awselbv2.ModifyCapacityReservationInput{
		LoadBalancerArn: lbARN, ResetCapacityReservation: aws.Bool(true),
	}); err != nil {
		t.Fatalf("reset: %v", err)
	}

	// Network and Gateway Load Balancers use the 2,750 LCU per zone minimum.
	for _, lbType := range []elbv2types.LoadBalancerTypeEnum{elbv2types.LoadBalancerTypeEnumNetwork, elbv2types.LoadBalancerTypeEnumGateway} {
		zonal, err := c.CreateLoadBalancer(ctx, &awselbv2.CreateLoadBalancerInput{
			Name: aws.String("cap-" + string(lbType)), Type: lbType, Subnets: []string{"subnet-1"},
		})
		if err != nil {
			t.Fatal(err)
		}

		zARN := zonal.LoadBalancers[0].LoadBalancerArn

		_, err = c.ModifyCapacityReservation(ctx, &awselbv2.ModifyCapacityReservationInput{
			LoadBalancerArn: zARN, MinimumLoadBalancerCapacity: &elbv2types.MinimumLoadBalancerCapacity{CapacityUnits: aws.Int32(300)},
		})
		if !errors.As(err, &ic) {
			t.Fatalf("%s below zonal minimum: %v", lbType, err)
		}

		if _, err = c.ModifyCapacityReservation(ctx, &awselbv2.ModifyCapacityReservationInput{
			LoadBalancerArn: zARN, MinimumLoadBalancerCapacity: &elbv2types.MinimumLoadBalancerCapacity{CapacityUnits: aws.Int32(2750)},
		}); err != nil {
			t.Fatalf("%s reservation: %v", lbType, err)
		}
	}

	_, err = c.GetResourcePolicy(ctx, &awselbv2.GetResourcePolicyInput{ResourceArn: aws.String("arn:aws:elasticloadbalancing:us-east-1:1:truststore/x/y")})
	var rnf *elbv2types.ResourceNotFoundException
	if !errors.As(err, &rnf) {
		t.Fatalf("GetResourcePolicy: %v", err)
	}
}
