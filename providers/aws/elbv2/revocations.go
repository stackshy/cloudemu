package elbv2

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"sort"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// Revocation limits from the ALB quotas page.
const (
	maxRevocationLists   = 30
	maxRevocationEntries = 500000
	revocationTypeCRL    = "CRL"
)

// revocationRec is one revocation list of a trust store.
type revocationRec struct {
	Info driver.TrustStoreRevocation `json:"info"`
	Obj  driver.StoredObject         `json:"obj"`
}

// parseCRL reads a PEM or DER certificate revocation list and returns the
// number of revoked entries.
func parseCRL(data []byte) (int64, error) {
	der := data

	if p, _ := pem.Decode(data); p != nil {
		der = p.Bytes
	}

	crl, err := x509.ParseRevocationList(der)
	if err != nil {
		return 0, cerrors.NewReason(cerrors.InvalidArgument, driver.ELBReasonInvalidRevocationContent,
			"The revocation file is not a valid certificate revocation list")
	}

	return int64(len(crl.RevokedCertificateEntries)), nil
}

// AddTrustStoreRevocations reads each CRL from S3 and adds it to the trust store.
// The batch is all-or-nothing.
func (m *Mock) AddTrustStoreRevocations(
	ctx context.Context, arn string, srcs []driver.BundleSource,
) ([]driver.TrustStoreRevocation, error) {
	for _, src := range srcs {
		if src.RevocationType != "" && src.RevocationType != "CRL" {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "RevocationType '%s' must be CRL", src.RevocationType)
		}
	}

	if len(srcs) == 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "RevocationContents must contain at least one revocation file")
	}

	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	rec, ok := m.trustStores[arn]
	if !ok {
		return nil, trustStoreNotFound(arn)
	}

	// Reject an over-quota batch before reading anything from S3.
	if len(rec.Revocations)+len(srcs) > maxRevocationLists {
		return nil, tooManyRevocations()
	}

	type pending struct {
		src     driver.BundleSource
		version string
		entries int64
	}

	var batch []pending

	total := int64(0)
	for _, r := range rec.Revocations {
		total += r.Info.NumberOfRevokedEntries
	}

	for _, src := range srcs {
		data, version, err := m.readS3(ctx, src)
		if err != nil {
			return nil, cerrors.NewReasonf(cerrors.NotFound, driver.ELBReasonRevocationContentNotFound,
				"The revocation file s3://%s/%s does not exist", src.Bucket, src.Key)
		}

		n, err := parseCRL(data)
		if err != nil {
			return nil, err
		}

		total += n

		batch = append(batch, pending{src, version, n})
	}

	if total > maxRevocationEntries {
		return nil, tooManyRevocations()
	}

	out := make([]driver.TrustStoreRevocation, 0, len(batch))

	for _, p := range batch {
		id := rec.NextRevID
		rec.NextRevID++

		info := driver.TrustStoreRevocation{
			ID: id, Type: revocationTypeCRL, TrustStoreARN: arn, NumberOfRevokedEntries: p.entries,
		}
		rec.Revocations[id] = &revocationRec{
			Info: info,
			Obj:  driver.StoredObject{Bucket: p.src.Bucket, Key: p.src.Key, Version: p.version},
		}

		out = append(out, info)
	}

	return out, nil
}

func tooManyRevocations() error {
	return cerrors.NewReason(cerrors.ResourceExhausted, driver.ELBReasonTooManyRevocationEntries,
		"The trust store has too many revocation lists or revocation entries")
}

func revocationNotFound(id int64) error {
	return cerrors.NewReasonf(cerrors.NotFound, driver.ELBReasonRevocationIDNotFound, "Revocation ID '%d' not found", id)
}

// RemoveTrustStoreRevocations removes revocation lists by id; if any id is
// unknown nothing is removed.
func (m *Mock) RemoveTrustStoreRevocations(_ context.Context, arn string, ids []int64) error {
	if len(ids) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "RevocationIds must contain at least one revocation id")
	}

	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	rec, ok := m.trustStores[arn]
	if !ok {
		return trustStoreNotFound(arn)
	}

	for _, id := range ids {
		if _, ok := rec.Revocations[id]; !ok {
			return revocationNotFound(id)
		}
	}

	for _, id := range ids {
		delete(rec.Revocations, id)
	}

	return nil
}

// DescribeTrustStoreRevocations lists a trust store's revocation lists, in id
// order, optionally filtered by id.
func (m *Mock) DescribeTrustStoreRevocations(_ context.Context, arn string, ids []int64) ([]driver.TrustStoreRevocation, error) {
	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	rec, ok := m.trustStores[arn]
	if !ok {
		return nil, trustStoreNotFound(arn)
	}

	var out []driver.TrustStoreRevocation

	if len(ids) == 0 {
		for _, r := range rec.Revocations {
			out = append(out, r.Info)
		}
	}

	for _, id := range ids {
		r, ok := rec.Revocations[id]
		if !ok {
			return nil, revocationNotFound(id)
		}

		out = append(out, r.Info)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })

	return out, nil
}

// GetTrustStoreRevocationContent locates the revocation list object read when it was added.
func (m *Mock) GetTrustStoreRevocationContent(_ context.Context, arn string, id int64) (*driver.StoredObject, error) {
	m.tsMu.Lock()
	defer m.tsMu.Unlock()

	rec, ok := m.trustStores[arn]
	if !ok {
		return nil, trustStoreNotFound(arn)
	}

	r, ok := rec.Revocations[id]
	if !ok {
		return nil, revocationNotFound(id)
	}

	obj := r.Obj

	return &obj, nil
}
