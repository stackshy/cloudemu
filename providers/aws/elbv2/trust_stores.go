package elbv2

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/objstore"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ driver.TrustStoreManager = (*Mock)(nil)

// Trust store limits, from the ALB quotas page
// (https://docs.aws.amazon.com/elasticloadbalancing/latest/application/load-balancer-limits.html).
const (
	maxTrustStores       = 20
	maxCACertificates    = 25
	maxCACertificateSize = 16 * 1024
	maxTrustStoreName    = 32
)

// trustStoreNameRE is the Name pattern from the CreateTrustStore reference.
var (
	errObjectNotFound      = errors.New("object not found")
	errVersionsUnsupported = errors.New("object versions are not supported")
)

const msgInvalidCACert = "The CA certificates bundle contains an invalid certificate"

var trustStoreNameRE = regexp.MustCompile(`^([a-zA-Z0-9]+-)*[a-zA-Z0-9]+$`)

// trustStoreRec is a trust store, the S3 object its CA bundle was read from
// and its revocation lists.
type trustStoreRec struct {
	Info        driver.TrustStore        `json:"info"`
	BundleObj   driver.StoredObject      `json:"bundleObj"`
	Revocations map[int64]*revocationRec `json:"revocations,omitempty"`
	NextRevID   int64                    `json:"nextRevId"`
}

// SetObjectStore links the mock to S3 so CreateTrustStore, ModifyTrustStore and
// AddTrustStoreRevocations can read CA bundles and revocation lists. Without it
// every read reports the object as not found.
func (m *Mock) SetObjectStore(s objstore.Reader) {
	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	m.objects = s
}

// versionedReader is the optional S3 capability to read one object version.
type versionedReader interface {
	GetObjectVersion(ctx context.Context, bucket, key, versionID string) (*storagedriver.Object, error)
}

// readS3 reads the object named by src. It returns the bytes and the version id
// that was read, which pins the content for later Location URLs.
func (m *Mock) readS3(ctx context.Context, src driver.BundleSource) (data []byte, version string, err error) {
	if m.objects == nil || src.Bucket == "" || src.Key == "" {
		return nil, "", errObjectNotFound
	}

	var obj *storagedriver.Object

	if src.Version != "" {
		vr, ok := m.objects.(versionedReader)
		if !ok {
			return nil, "", errVersionsUnsupported
		}

		obj, err = vr.GetObjectVersion(ctx, src.Bucket, src.Key, src.Version)
	} else {
		obj, err = m.objects.GetObject(ctx, src.Bucket, src.Key)
	}

	if err != nil {
		return nil, "", err
	}

	version = src.Version
	if version == "" {
		version = obj.Info.VersionID
	}

	return append([]byte(nil), obj.Data...), version, nil
}

// trustStoreView reports a trust store's status, overlaying the settle window.
func (m *Mock) trustStoreView(rec *trustStoreRec) driver.TrustStore {
	info := rec.Info
	info.Status = m.trustSettle.State(info.ARN, m.opts.Clock.Now(), rec.Info.Status)
	info.Tags = copyStringMap(rec.Info.Tags)

	var total int64
	for _, r := range rec.Revocations {
		total += r.Info.NumberOfRevokedEntries
	}

	info.TotalRevokedEntries = total

	return info
}

func (m *Mock) beginTrustStoreSettle(arn string) {
	m.trustSettle.Begin(arn, driver.TrustStoreCreating, m.opts.Clock.Now(), m.opts.SettleDuration(settle.DefaultLBSettle))
}

func trustStoreNotFound(arn string) error {
	return &driver.CodedError{Code: driver.ErrCodeTrustStoreNotFound, Message: fmt.Sprintf("Trust store '%s' not found", arn)}
}

// parseCABundle validates a CA bundle the way the ALB mutual-authentication page
// describes: PEM, certificates inside BEGIN/END CERTIFICATE, '#' comment lines,
// no blank lines. It returns the number of certificates.
func parseCABundle(data []byte) (int, error) {
	text := strings.TrimRight(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if strings.TrimSpace(text) == "" {
		return 0, invalidBundle("The CA certificates bundle is empty")
	}

	var p bundleParser

	for _, line := range strings.Split(text, "\n") {
		if err := p.feed(line); err != nil {
			return 0, err
		}
	}

	if p.inCert || p.count == 0 {
		return 0, invalidBundle(msgNotPEM)
	}

	if p.count > maxCACertificates {
		return 0, invalidBundle(fmt.Sprintf("The CA certificates bundle has more than %d certificates", maxCACertificates))
	}

	return p.count, nil
}

// bundleParser walks a CA bundle line by line.
type bundleParser struct {
	block  []string
	count  int
	inCert bool
}

func (p *bundleParser) feed(line string) error {
	switch {
	case strings.TrimSpace(line) == "":
		return invalidBundle("The CA certificates bundle must not contain blank lines")
	case p.inCert:
		return p.certLine(line)
	case line == pemBegin:
		p.inCert = true
		p.block = []string{line}
	case strings.HasPrefix(line, "#"):
	default:
		return invalidBundle(msgNotPEM)
	}

	return nil
}

func (p *bundleParser) certLine(line string) error {
	p.block = append(p.block, line)

	if line != pemEnd {
		return nil
	}

	if err := checkCACertificate(p.block); err != nil {
		return err
	}

	p.count++
	p.inCert = false

	return nil
}

const (
	pemBegin  = "-----BEGIN CERTIFICATE-----"
	pemEnd    = "-----END CERTIFICATE-----"
	msgNotPEM = "The CA certificates bundle must be PEM encoded certificates"
)

func invalidBundle(msg string) error {
	return &driver.CodedError{Code: driver.ErrCodeInvalidCaBundle, Message: msg}
}

func checkCACertificate(lines []string) error {
	p, _ := pem.Decode([]byte(strings.Join(lines, "\n") + "\n"))
	if p == nil || p.Type != "CERTIFICATE" {
		return &driver.CodedError{Code: driver.ErrCodeInvalidCaBundle, Message: msgInvalidCACert}
	}

	if len(p.Bytes) > maxCACertificateSize {
		return &driver.CodedError{Code: driver.ErrCodeInvalidCaBundle, Message: "A CA certificate exceeds the 16 KB size limit"}
	}

	if _, err := x509.ParseCertificate(p.Bytes); err != nil {
		return &driver.CodedError{Code: driver.ErrCodeInvalidCaBundle, Message: msgInvalidCACert}
	}

	return nil
}

// loadBundle reads and validates a CA bundle from S3 and returns the version
// read, which pins the Location URL.
func (m *Mock) loadBundle(ctx context.Context, src driver.BundleSource) (version string, certs int, err error) {
	data, version, err := m.readS3(ctx, src)
	if err != nil {
		return "", 0, &driver.CodedError{
			Code:    driver.ErrCodeCaBundleNotFound,
			Message: fmt.Sprintf("The CA certificates bundle s3://%s/%s does not exist", src.Bucket, src.Key),
		}
	}

	n, err := parseCABundle(data)
	if err != nil {
		return "", 0, err
	}

	return version, n, nil
}

func validateTrustStoreName(name string) error {
	if len(name) < 1 || len(name) > maxTrustStoreName || !trustStoreNameRE.MatchString(name) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Trust store name '%s' must be 1-%d characters of letters, digits and hyphens, not starting or ending with a hyphen",
			name, maxTrustStoreName)
	}

	return nil
}

// CreateTrustStore creates a trust store from a CA bundle in S3. The bundle is
// read and validated at this point; its S3 location and version are recorded.
func (m *Mock) CreateTrustStore(
	ctx context.Context, name string, src driver.BundleSource, tags map[string]string,
) (*driver.TrustStore, error) {
	if err := validateTrustStoreName(name); err != nil {
		return nil, err
	}

	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	for _, rec := range m.trustStores {
		if rec.Info.Name == name {
			return nil, &driver.CodedError{
				Code:    driver.ErrCodeDuplicateTrustStoreName,
				Message: fmt.Sprintf("A trust store with name '%s' already exists", name),
			}
		}
	}

	if len(m.trustStores) >= maxTrustStores {
		return nil, &driver.CodedError{
			Code:    driver.ErrCodeTooManyTrustStores,
			Message: fmt.Sprintf("You have reached the limit of %d trust stores", maxTrustStores),
		}
	}

	version, n, err := m.loadBundle(ctx, src)
	if err != nil {
		return nil, err
	}

	arn := idgen.AWSARN("elasticloadbalancing", m.opts.Region, m.opts.AccountID, "truststore/"+name+"/"+arnID())
	rec := &trustStoreRec{
		Info: driver.TrustStore{
			Name: name, ARN: arn, Status: driver.TrustStoreActive,
			NumberOfCACertificates: n, Tags: copyStringMap(tags),
		},
		BundleObj:   driver.StoredObject{Bucket: src.Bucket, Key: src.Key, Version: version},
		Revocations: map[int64]*revocationRec{},
		NextRevID:   1,
	}

	m.trustStores[arn] = rec
	m.beginTrustStoreSettle(arn)

	out := m.trustStoreView(rec)

	return &out, nil
}

// DescribeTrustStores lists trust stores, optionally filtered by ARN or name. A
// named store that does not exist is TrustStoreNotFound.
func (m *Mock) DescribeTrustStores(_ context.Context, arns, names []string) ([]driver.TrustStore, error) {
	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	var out []driver.TrustStore

	if len(arns) == 0 && len(names) == 0 {
		for _, rec := range m.trustStores {
			out = append(out, m.trustStoreView(rec))
		}
	}

	for _, arn := range arns {
		rec, ok := m.trustStores[arn]
		if !ok {
			return nil, trustStoreNotFound(arn)
		}

		out = append(out, m.trustStoreView(rec))
	}

	for _, name := range names {
		rec := m.trustStoreByName(name)
		if rec == nil {
			return nil, trustStoreNotFound(name)
		}

		out = append(out, m.trustStoreView(rec))
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ARN < out[j].ARN })

	return out, nil
}

func (m *Mock) trustStoreByName(name string) *trustStoreRec {
	for _, rec := range m.trustStores {
		if rec.Info.Name == name {
			return rec
		}
	}

	return nil
}

// trustStoreReady is TrustStoreNotReady while the store is still being created.
func (m *Mock) trustStoreReady(rec *trustStoreRec) error {
	if m.trustSettle.State(rec.Info.ARN, m.opts.Clock.Now(), driver.TrustStoreActive) != driver.TrustStoreActive {
		return &driver.CodedError{
			Code:    driver.ErrCodeTrustStoreNotReady,
			Message: fmt.Sprintf("Trust store '%s' is not ready", rec.Info.ARN),
		}
	}

	return nil
}

// ModifyTrustStore replaces the CA bundle of a trust store. Revocation lists are
// kept. The reference does not list TrustStoreNotReady for this operation, so a
// store still being created can be modified.
func (m *Mock) ModifyTrustStore(ctx context.Context, arn string, src driver.BundleSource) (*driver.TrustStore, error) {
	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	rec, ok := m.trustStores[arn]
	if !ok {
		return nil, trustStoreNotFound(arn)
	}

	version, n, err := m.loadBundle(ctx, src)
	if err != nil {
		return nil, err
	}

	rec.BundleObj = driver.StoredObject{Bucket: src.Bucket, Key: src.Key, Version: version}
	rec.Info.NumberOfCACertificates = n

	m.beginTrustStoreSettle(arn)

	out := m.trustStoreView(rec)

	return &out, nil
}

// trustStoreListeners returns the ARNs of listeners whose mutual authentication
// uses the trust store.
func (m *Mock) trustStoreListeners(arn string) []string {
	var out []string

	all := m.listeners.All()

	for lArn := range all {
		if ma := all[lArn].MutualAuth; ma != nil && ma.TrustStoreARN == arn {
			out = append(out, lArn)
		}
	}

	sort.Strings(out)

	return out
}

// trustStoreLoadBalancers returns the ARNs of the load balancers with a listener
// that uses the trust store, each once. Associations are per load balancer: the
// trust store sharing guide bills "per trust store association with an
// Application Load Balancer" and lets owners "list all Application Load
// Balancers using a shared trust store".
func (m *Mock) trustStoreLoadBalancers(arn string) []string {
	seen := map[string]struct{}{}

	all := m.listeners.All()

	for lArn := range all {
		li := all[lArn]
		if li.MutualAuth != nil && li.MutualAuth.TrustStoreARN == arn {
			seen[li.LBARN] = struct{}{}
		}
	}

	out := make([]string, 0, len(seen))
	for lbARN := range seen {
		out = append(out, lbARN)
	}

	sort.Strings(out)

	return out
}

// DeleteTrustStore deletes a trust store that no listener uses. The in-use scan
// and the delete run under the same lock listener attachment takes, so a
// listener can never end up pointing at a deleted store.
func (m *Mock) DeleteTrustStore(_ context.Context, arn string) error {
	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	if _, ok := m.trustStores[arn]; !ok {
		return trustStoreNotFound(arn)
	}

	if len(m.trustStoreListeners(arn)) > 0 {
		return &driver.CodedError{
			Code:    driver.ErrCodeTrustStoreInUse,
			Message: fmt.Sprintf("Trust store '%s' is in use by a listener", arn),
		}
	}

	delete(m.trustStores, arn)
	m.trustSettle.Clear(arn)

	return nil
}

// GetTrustStoreBundle locates the CA bundle object read for the trust store.
func (m *Mock) GetTrustStoreBundle(_ context.Context, arn string) (*driver.StoredObject, error) {
	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	rec, ok := m.trustStores[arn]
	if !ok {
		return nil, trustStoreNotFound(arn)
	}

	obj := rec.BundleObj

	return &obj, nil
}

// DescribeTrustStoreAssociations returns the load balancers that use the trust
// store.
func (m *Mock) DescribeTrustStoreAssociations(_ context.Context, arn string) ([]string, error) {
	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	if _, ok := m.trustStores[arn]; !ok {
		return nil, trustStoreNotFound(arn)
	}

	return m.trustStoreLoadBalancers(arn), nil
}

// DeleteSharedTrustStoreAssociation removes a cross-account association. No
// resource share exists in-emulator, so every association is same-account.
func (m *Mock) DeleteSharedTrustStoreAssociation(_ context.Context, trustStoreARN, resourceARN string) error {
	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	if _, ok := m.trustStores[trustStoreARN]; !ok {
		return trustStoreNotFound(trustStoreARN)
	}

	for _, lbARN := range m.trustStoreLoadBalancers(trustStoreARN) {
		if lbARN == resourceARN {
			return &driver.CodedError{
				Code:    driver.ErrCodeDeleteAssociationSameAccount,
				Message: "The association cannot be deleted because the resource is in the same account as the trust store",
			}
		}
	}

	return &driver.CodedError{
		Code:    driver.ErrCodeAssociationNotFound,
		Message: fmt.Sprintf("No association between trust store '%s' and '%s'", trustStoreARN, resourceARN),
	}
}

// GetResourcePolicy returns the resource policy of a trust store. Policies only
// exist for stores shared through AWS RAM, which is not emulated, so every
// resource reports ResourceNotFound.
func (*Mock) GetResourcePolicy(_ context.Context, resourceARN string) (string, error) {
	return "", &driver.CodedError{
		Code:    driver.ErrCodeResourceNotFound,
		Message: fmt.Sprintf("No resource policy found for '%s'", resourceARN),
	}
}

// addTrustStoreTags merges tags into a trust store; an unknown ARN is ignored,
// like the other resource kinds.
func (m *Mock) addTrustStoreTags(arn string, tags map[string]string) {
	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	rec, ok := m.trustStores[arn]
	if !ok {
		return
	}

	if rec.Info.Tags == nil {
		rec.Info.Tags = map[string]string{}
	}

	for k, v := range tags {
		rec.Info.Tags[k] = v
	}
}

// removeTrustStoreTags deletes tag keys from a trust store.
func (m *Mock) removeTrustStoreTags(arn string, keys []string) {
	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	rec, ok := m.trustStores[arn]
	if !ok {
		return
	}

	for _, k := range keys {
		delete(rec.Info.Tags, k)
	}
}
