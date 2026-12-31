package elbv2

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// fakeObjects is an in-memory objstore.Reader.
type fakeObjects struct {
	mu   sync.Mutex
	objs map[string][]byte
}

func newFakeObjects() *fakeObjects { return &fakeObjects{objs: map[string][]byte{}} }

func (f *fakeObjects) put(bucket, key string, data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.objs[bucket+"/"+key] = data
}

func (f *fakeObjects) GetObject(_ context.Context, bucket, key string) (*storagedriver.Object, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	d, ok := f.objs[bucket+"/"+key]
	if !ok {
		return nil, errors.New(errors.NotFound, "no such key")
	}

	return &storagedriver.Object{Data: d}, nil
}

func testCA(t *testing.T) (certPEM []byte, cert *x509.Certificate, key *ecdsa.PrivateKey) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	requireNoError(t, err)

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	requireNoError(t, err)

	cert, err = x509.ParseCertificate(der)
	requireNoError(t, err)

	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), cert, key
}

func testCRL(t *testing.T, ca *x509.Certificate, key *ecdsa.PrivateKey, revoked int) []byte {
	t.Helper()

	var entries []x509.RevocationListEntry
	for i := 0; i < revoked; i++ {
		entries = append(entries, x509.RevocationListEntry{SerialNumber: big.NewInt(int64(100 + i)), RevocationTime: time.Now()})
	}

	der, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		Number: big.NewInt(1), ThisUpdate: time.Now(), NextUpdate: time.Now().Add(time.Hour),
		RevokedCertificateEntries: entries,
	}, ca, key)
	requireNoError(t, err)

	return pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: der})
}

func newTrustMock(t *testing.T) (*Mock, *fakeObjects, []byte) {
	t.Helper()

	m := newTestMock()
	objs := newFakeObjects()
	m.SetObjectStore(objs)

	ca, _, _ := testCA(t)
	objs.put("certs", "ca.pem", ca)

	return m, objs, ca
}

var bundleSrc = driver.BundleSource{Bucket: "certs", Key: "ca.pem"}

func TestTrustStoreLifecycle(t *testing.T) {
	ctx := context.Background()
	m, objs, ca := newTrustMock(t)

	ts, err := m.CreateTrustStore(ctx, "my-store", bundleSrc, map[string]string{"env": "t"})
	requireNoError(t, err)

	if ts.Status != driver.TrustStoreActive || ts.NumberOfCACertificates != 1 ||
		!strings.Contains(ts.ARN, ":truststore/my-store/") {
		t.Fatalf("created = %+v", ts)
	}

	byName, err := m.DescribeTrustStores(ctx, nil, []string{"my-store"})
	requireNoError(t, err)

	if len(byName) != 1 || byName[0].ARN != ts.ARN || byName[0].Tags["env"] != "t" {
		t.Fatalf("by name = %+v", byName)
	}

	if _, err = m.DescribeTrustStores(ctx, []string{ts.ARN + "x"}, nil); errors.ReasonOf(err) != driver.ELBReasonTrustStoreNotFound {
		t.Fatalf("unknown arn err = %v", err)
	}

	// Modify replaces the bundle with a two-certificate one.
	second, _, _ := testCA(t)
	objs.put("certs", "two.pem", append(append([]byte{}, ca...), second...))

	mod, err := m.ModifyTrustStore(ctx, ts.ARN, driver.BundleSource{Bucket: "certs", Key: "two.pem"})
	requireNoError(t, err)

	if mod.NumberOfCACertificates != 2 {
		t.Fatalf("after modify: %+v", mod)
	}

	loc, err := m.GetTrustStoreBundle(ctx, ts.ARN)
	requireNoError(t, err)

	if loc.Key != "two.pem" {
		t.Fatalf("bundle location = %+v", loc)
	}

	requireNoError(t, m.DeleteTrustStore(ctx, ts.ARN))

	if err = m.DeleteTrustStore(ctx, ts.ARN); errors.ReasonOf(err) != driver.ELBReasonTrustStoreNotFound {
		t.Fatalf("delete twice err = %v", err)
	}
}

func TestTrustStoreCreateValidation(t *testing.T) {
	ctx := context.Background()
	m, objs, ca := newTrustMock(t)

	objs.put("certs", "blank.pem", []byte(string(ca)+"\n"+string(ca)))
	objs.put("certs", "garbage.pem", []byte("hello"))
	objs.put("certs", "badcert.pem", []byte("-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"))
	objs.put("certs", "comments.pem", append([]byte("# my cas\n"), ca...))
	objs.put("certs", "many.pem", []byte(strings.Repeat(string(ca), maxCACertificates+1)))

	tests := []struct {
		name string
		ts   string
		src  driver.BundleSource
		want string
	}{
		{"missing object", "a", driver.BundleSource{Bucket: "certs", Key: "nope.pem"}, driver.ELBReasonCaBundleNotFound},
		{"no bucket", "a", driver.BundleSource{}, driver.ELBReasonCaBundleNotFound},
		{"blank line", "a", driver.BundleSource{Bucket: "certs", Key: "blank.pem"}, driver.ELBReasonInvalidCaBundle},
		{"not pem", "a", driver.BundleSource{Bucket: "certs", Key: "garbage.pem"}, driver.ELBReasonInvalidCaBundle},
		{"bad cert", "a", driver.BundleSource{Bucket: "certs", Key: "badcert.pem"}, driver.ELBReasonInvalidCaBundle},
		{"too many certs", "a", driver.BundleSource{Bucket: "certs", Key: "many.pem"}, driver.ELBReasonInvalidCaBundle},
		{"comments ok", "a", driver.BundleSource{Bucket: "certs", Key: "comments.pem"}, ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := m.CreateTrustStore(ctx, tc.ts, tc.src, nil)
			if got := errors.ReasonOf(err); got != tc.want {
				t.Fatalf("code = %q (%v), want %q", got, err, tc.want)
			}

			if tc.want == "" {
				requireNoError(t, m.DeleteTrustStore(ctx, mustStoreARN(t, m, "a")))
			}
		})
	}

	for _, bad := range []string{"", "-a", "a-", "a b", strings.Repeat("a", 33), "a--b"} {
		if _, err := m.CreateTrustStore(ctx, bad, bundleSrc, nil); !errors.IsInvalidArgument(err) {
			t.Errorf("name %q: err = %v, want invalid argument", bad, err)
		}
	}
}

func mustStoreARN(t *testing.T, m *Mock, name string) string {
	t.Helper()

	out, err := m.DescribeTrustStores(context.Background(), nil, []string{name})
	requireNoError(t, err)

	return out[0].ARN
}

func TestTrustStoreDuplicateAndQuota(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newTrustMock(t)

	_, err := m.CreateTrustStore(ctx, "dup", bundleSrc, nil)
	requireNoError(t, err)

	if _, err = m.CreateTrustStore(ctx, "dup", bundleSrc, nil); errors.ReasonOf(err) != driver.ELBReasonDuplicateTrustStoreName {
		t.Fatalf("dup err = %v", err)
	}

	for i := 1; i < maxTrustStores; i++ {
		_, err = m.CreateTrustStore(ctx, fmt.Sprintf("s%d", i), bundleSrc, nil)
		requireNoError(t, err)
	}

	if _, err = m.CreateTrustStore(ctx, "one-too-many", bundleSrc, nil); errors.ReasonOf(err) != driver.ELBReasonTooManyTrustStores {
		t.Fatalf("quota err = %v", err)
	}
}

func TestTrustStoreAsyncSettle(t *testing.T) {
	ctx := context.Background()
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	m := New(config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"),
		config.WithAccountID("123456789012"), config.WithAsyncSettle()))
	objs := newFakeObjects()
	m.SetObjectStore(objs)

	ca, _, _ := testCA(t)
	objs.put("certs", "ca.pem", ca)

	ts, err := m.CreateTrustStore(ctx, "slow", bundleSrc, nil)
	requireNoError(t, err)

	if ts.Status != driver.TrustStoreCreating {
		t.Fatalf("status = %s, want CREATING", ts.Status)
	}

	// ModifyTrustStore does not list TrustStoreNotReady, so it works while CREATING.
	if _, err = m.ModifyTrustStore(ctx, ts.ARN, bundleSrc); err != nil {
		t.Fatalf("modify while creating: %v", err)
	}

	fc.Advance(time.Minute)

	got, err := m.DescribeTrustStores(ctx, []string{ts.ARN}, nil)
	requireNoError(t, err)

	if got[0].Status != driver.TrustStoreActive {
		t.Fatalf("status after settle = %s", got[0].Status)
	}
}

func TestTrustStoreRevocations(t *testing.T) {
	ctx := context.Background()
	m, objs, _ := newTrustMock(t)

	_, caCert, caKey := testCA(t)
	objs.put("crl", "a.pem", testCRL(t, caCert, caKey, 3))
	objs.put("crl", "b.pem", testCRL(t, caCert, caKey, 2))
	objs.put("crl", "junk.pem", []byte("junk"))

	ts, err := m.CreateTrustStore(ctx, "rev", bundleSrc, nil)
	requireNoError(t, err)

	added, err := m.AddTrustStoreRevocations(ctx, ts.ARN, []driver.BundleSource{{Bucket: "crl", Key: "a.pem"}, {Bucket: "crl", Key: "b.pem"}})
	requireNoError(t, err)

	if len(added) != 2 || added[0].ID != 1 || added[1].ID != 2 || added[0].NumberOfRevokedEntries != 3 || added[0].Type != "CRL" {
		t.Fatalf("added = %+v", added)
	}

	view, err := m.DescribeTrustStores(ctx, []string{ts.ARN}, nil)
	requireNoError(t, err)

	if view[0].TotalRevokedEntries != 5 {
		t.Fatalf("total revoked = %d, want 5", view[0].TotalRevokedEntries)
	}

	// An invalid or missing file rejects the whole batch.
	if _, err = m.AddTrustStoreRevocations(ctx, ts.ARN, []driver.BundleSource{{Bucket: "crl", Key: "a.pem"}, {Bucket: "crl", Key: "junk.pem"}}); errors.ReasonOf(err) != driver.ELBReasonInvalidRevocationContent {
		t.Fatalf("junk err = %v", err)
	}

	if _, err = m.AddTrustStoreRevocations(ctx, ts.ARN, []driver.BundleSource{{Bucket: "crl", Key: "gone.pem"}}); errors.ReasonOf(err) != driver.ELBReasonRevocationContentNotFound {
		t.Fatalf("missing err = %v", err)
	}

	all, err := m.DescribeTrustStoreRevocations(ctx, ts.ARN, nil)
	requireNoError(t, err)

	if len(all) != 2 {
		t.Fatalf("batch not atomic: %+v", all)
	}

	one, err := m.DescribeTrustStoreRevocations(ctx, ts.ARN, []int64{2})
	requireNoError(t, err)

	if len(one) != 1 || one[0].ID != 2 {
		t.Fatalf("by id = %+v", one)
	}

	loc, err := m.GetTrustStoreRevocationContent(ctx, ts.ARN, 1)
	requireNoError(t, err)

	if loc.Bucket != "crl" || loc.Key != "a.pem" {
		t.Fatalf("content location = %+v", loc)
	}

	if err = m.RemoveTrustStoreRevocations(ctx, ts.ARN, []int64{1, 99}); errors.ReasonOf(err) != driver.ELBReasonRevocationIDNotFound {
		t.Fatalf("remove unknown err = %v", err)
	}

	requireNoError(t, m.RemoveTrustStoreRevocations(ctx, ts.ARN, []int64{1}))

	if _, err = m.GetTrustStoreRevocationContent(ctx, ts.ARN, 1); errors.ReasonOf(err) != driver.ELBReasonRevocationIDNotFound {
		t.Fatalf("removed content err = %v", err)
	}

	for name, call := range map[string]func() error{
		"no revocation file": func() error { _, err := m.AddTrustStoreRevocations(ctx, ts.ARN, nil); return err },
		"not a CRL": func() error {
			_, err := m.AddTrustStoreRevocations(ctx, ts.ARN, []driver.BundleSource{{Bucket: "crl", Key: "a.pem", RevocationType: "PEM"}})
			return err
		},
		"no id": func() error { return m.RemoveTrustStoreRevocations(ctx, ts.ARN, nil) },
	} {
		if err := call(); !errors.IsInvalidArgument(err) {
			t.Errorf("%s: err = %v, want InvalidArgument", name, err)
		}
	}

	if _, err = m.AddTrustStoreRevocations(ctx, "nope", []driver.BundleSource{{Bucket: "crl", Key: "a.pem"}}); errors.ReasonOf(err) != driver.ELBReasonTrustStoreNotFound {
		t.Fatalf("unknown store err = %v", err)
	}
}

func TestTrustStoreRevocationListLimit(t *testing.T) {
	ctx := context.Background()
	m, objs, _ := newTrustMock(t)

	_, caCert, caKey := testCA(t)
	objs.put("crl", "a.pem", testCRL(t, caCert, caKey, 1))

	ts, err := m.CreateTrustStore(ctx, "lim", bundleSrc, nil)
	requireNoError(t, err)

	for i := 0; i < maxRevocationLists; i++ {
		_, err = m.AddTrustStoreRevocations(ctx, ts.ARN, []driver.BundleSource{{Bucket: "crl", Key: "a.pem"}})
		requireNoError(t, err)
	}

	if _, err = m.AddTrustStoreRevocations(ctx, ts.ARN, []driver.BundleSource{{Bucket: "crl", Key: "a.pem"}}); errors.ReasonOf(err) != driver.ELBReasonTooManyRevocationEntries {
		t.Fatalf("limit err = %v", err)
	}
}

// An over-quota batch is rejected before any object is read, so missing objects
// do not mask the quota error.
func TestTrustStoreRevocationListLimitBeforeRead(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newTrustMock(t)

	ts, err := m.CreateTrustStore(ctx, "fast", bundleSrc, nil)
	requireNoError(t, err)

	srcs := make([]driver.BundleSource, maxRevocationLists+1)
	for i := range srcs {
		srcs[i] = driver.BundleSource{Bucket: "crl", Key: "missing.pem"}
	}

	if _, err = m.AddTrustStoreRevocations(ctx, ts.ARN, srcs); errors.ReasonOf(err) != driver.ELBReasonTooManyRevocationEntries {
		t.Fatalf("err = %v, want TooManyTrustStoreRevocationEntries", err)
	}
}

func TestTrustStoreResourcePolicyAndSharedAssociation(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newTrustMock(t)

	ts, err := m.CreateTrustStore(ctx, "pol", bundleSrc, nil)
	requireNoError(t, err)

	if _, err = m.GetResourcePolicy(ctx, ts.ARN); errors.ReasonOf(err) != driver.ELBReasonResourceNotFound {
		t.Fatalf("policy err = %v", err)
	}

	if err = m.DeleteSharedTrustStoreAssociation(ctx, "nope", "x"); errors.ReasonOf(err) != driver.ELBReasonTrustStoreNotFound {
		t.Fatalf("unknown store err = %v", err)
	}

	if err = m.DeleteSharedTrustStoreAssociation(ctx, ts.ARN, "arn:other"); errors.ReasonOf(err) != driver.ELBReasonAssociationNotFound {
		t.Fatalf("not associated err = %v", err)
	}

	lb := createTestLB(m)
	li := mustListener(t, m, lb.ARN, &driver.MutualAuth{Mode: "verify", TrustStoreARN: ts.ARN})

	_, err = m.CreateListener(ctx, driver.ListenerConfig{
		LBARN: lb.ARN, Protocol: "HTTPS", Port: 8443, Certificates: testCerts,
		MutualAuth: &driver.MutualAuth{Mode: "verify", TrustStoreARN: ts.ARN},
	})
	requireNoError(t, err)

	// Associations are per load balancer, so two verify listeners give one entry.
	assoc, err := m.DescribeTrustStoreAssociations(ctx, ts.ARN)
	requireNoError(t, err)

	if len(assoc) != 1 || assoc[0] != lb.ARN {
		t.Fatalf("associations = %v, want [%s]", assoc, lb.ARN)
	}

	if err = m.DeleteSharedTrustStoreAssociation(ctx, ts.ARN, lb.ARN); errors.ReasonOf(err) != driver.ELBReasonDeleteAssociationSameAccount {
		t.Fatalf("same account err = %v", err)
	}

	if err = m.DeleteSharedTrustStoreAssociation(ctx, ts.ARN, li.ARN); errors.ReasonOf(err) != driver.ELBReasonAssociationNotFound {
		t.Fatalf("listener arn err = %v", err)
	}
}

func TestTrustStoreARNFormat(t *testing.T) {
	m, _, _ := newTrustMock(t)

	ts, err := m.CreateTrustStore(context.Background(), "fmt", bundleSrc, nil)
	requireNoError(t, err)

	prefix := "arn:aws:elasticloadbalancing:" + m.opts.Region + ":" + m.opts.AccountID + ":truststore/fmt/"
	if !strings.HasPrefix(ts.ARN, prefix) || len(ts.ARN) == len(prefix) {
		t.Fatalf("arn = %s, want prefix %s", ts.ARN, prefix)
	}
}

func TestTrustStoreTags(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newTrustMock(t)

	ts, err := m.CreateTrustStore(ctx, "tagged", bundleSrc, map[string]string{"a": "1"})
	requireNoError(t, err)

	requireNoError(t, m.AddResourceTags(ctx, ts.ARN, map[string]string{"b": "2"}))
	requireNoError(t, m.RemoveResourceTags(ctx, ts.ARN, []string{"a"}))

	got, err := m.DescribeTrustStores(ctx, []string{ts.ARN}, nil)
	requireNoError(t, err)

	if len(got[0].Tags) != 1 || got[0].Tags["b"] != "2" {
		t.Fatalf("tags = %v", got[0].Tags)
	}
}

func TestTrustStoreSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	m, objs, _ := newTrustMock(t)

	_, caCert, caKey := testCA(t)
	objs.put("crl", "a.pem", testCRL(t, caCert, caKey, 4))

	ts, err := m.CreateTrustStore(ctx, "snap", bundleSrc, map[string]string{"k": "v"})
	requireNoError(t, err)

	_, err = m.AddTrustStoreRevocations(ctx, ts.ARN, []driver.BundleSource{{Bucket: "crl", Key: "a.pem"}})
	requireNoError(t, err)

	lb := createTestLB(m)
	mustListener(t, m, lb.ARN, &driver.MutualAuth{Mode: "verify", TrustStoreARN: ts.ARN})

	min := int32(500)
	_, err = m.ModifyCapacityReservation(ctx, lb.ARN, &min, false)
	requireNoError(t, err)

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	m2 := newTestMock()
	requireNoError(t, m2.Restore(ctx, data))

	got, err := m2.DescribeTrustStores(ctx, []string{ts.ARN}, nil)
	requireNoError(t, err)

	if got[0].TotalRevokedEntries != 4 || got[0].Tags["k"] != "v" || got[0].NumberOfCACertificates != 1 {
		t.Fatalf("restored = %+v", got[0])
	}

	revs, err := m2.DescribeTrustStoreRevocations(ctx, ts.ARN, nil)
	requireNoError(t, err)

	if len(revs) != 1 || revs[0].ID != 1 {
		t.Fatalf("restored revocations = %+v", revs)
	}

	if err = m2.DeleteTrustStore(ctx, ts.ARN); errors.ReasonOf(err) != driver.ELBReasonTrustStoreInUse {
		t.Fatalf("restored listener must still pin the store: %v", err)
	}

	capRes, err := m2.DescribeCapacityReservation(ctx, lb.ARN)
	requireNoError(t, err)

	if capRes.MinUnits != 500 {
		t.Fatalf("restored capacity = %+v", capRes)
	}
}

// Exactly one of N concurrent creates of the same name succeeds.
func TestTrustStoreConcurrentCreateSameName(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newTrustMock(t)

	const n = 32

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		ok   int
		dups int
	)

	for i := 0; i < n; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, err := m.CreateTrustStore(ctx, "race", bundleSrc, nil)

			mu.Lock()
			defer mu.Unlock()

			switch {
			case err == nil:
				ok++
			case errors.ReasonOf(err) == driver.ELBReasonDuplicateTrustStoreName:
				dups++
			}
		}()
	}

	wg.Wait()

	if ok != 1 || dups != n-1 {
		t.Fatalf("successes=%d duplicates=%d, want 1 and %d", ok, dups, n-1)
	}
}

// DeleteTrustStore racing a listener that attaches the store must leave either a
// listener on an existing store (delete refused) or no listener (attach refused).
func TestTrustStoreDeleteVersusListenerAttach(t *testing.T) {
	ctx := context.Background()

	for i := 0; i < 50; i++ {
		m, _, _ := newTrustMock(t)

		ts, err := m.CreateTrustStore(ctx, "pin", bundleSrc, nil)
		requireNoError(t, err)

		lb := createTestLB(m)

		var (
			wg                sync.WaitGroup
			delErr, attachErr error
			attached          *driver.ListenerInfo
		)

		wg.Add(2)

		go func() {
			defer wg.Done()

			delErr = m.DeleteTrustStore(ctx, ts.ARN)
		}()

		go func() {
			defer wg.Done()

			attached, attachErr = m.CreateListener(ctx, driver.ListenerConfig{
				LBARN: lb.ARN, Protocol: "HTTPS", Port: 443, Certificates: testCerts,
				MutualAuth: &driver.MutualAuth{Mode: "verify", TrustStoreARN: ts.ARN},
			})
		}()

		wg.Wait()

		switch {
		case delErr == nil && attachErr == nil:
			t.Fatalf("iter %d: delete and attach both succeeded", i)
		case delErr != nil && errors.ReasonOf(delErr) != driver.ELBReasonTrustStoreInUse:
			t.Fatalf("iter %d: delete err = %v, want TrustStoreInUse", i, delErr)
		case attachErr != nil && errors.ReasonOf(attachErr) != driver.ELBReasonTrustStoreNotFound:
			t.Fatalf("iter %d: attach err = %v, want TrustStoreNotFound", i, attachErr)
		case attachErr == nil && attached == nil:
			t.Fatalf("iter %d: no listener", i)
		}
	}
}

func TestTrustStoreConcurrentRevocationIDs(t *testing.T) {
	ctx := context.Background()
	m, objs, _ := newTrustMock(t)

	_, caCert, caKey := testCA(t)
	objs.put("crl", "a.pem", testCRL(t, caCert, caKey, 1))

	ts, err := m.CreateTrustStore(ctx, "ids", bundleSrc, nil)
	requireNoError(t, err)

	const n = 20

	var wg sync.WaitGroup

	for i := 0; i < n; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, _ = m.AddTrustStoreRevocations(ctx, ts.ARN, []driver.BundleSource{{Bucket: "crl", Key: "a.pem"}})
		}()
	}

	wg.Wait()

	revs, err := m.DescribeTrustStoreRevocations(ctx, ts.ARN, nil)
	requireNoError(t, err)

	if len(revs) != n {
		t.Fatalf("got %d revocations, want %d", len(revs), n)
	}

	for i, r := range revs {
		if r.ID != int64(i+1) {
			t.Fatalf("ids not sequential: %+v", revs)
		}
	}
}
