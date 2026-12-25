package cloudfront_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/cloudfront"
	"github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

func pemKey(t *testing.T, bits int) string {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, bits)
	requireNoError(t, err)

	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	requireNoError(t, err)

	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

func newPublicKey(t *testing.T, m *cloudfront.Mock, name string) *driver.Entity {
	t.Helper()

	e, err := m.CreateEntity(context.Background(), driver.EntityPublicKey, &driver.EntityInput{
		CallerReference: "ref-" + name, Name: name, EncodedKey: pemKey(t, 2048),
	})
	requireNoError(t, err)

	return e
}

func wantErr(t *testing.T, err, want error) {
	t.Helper()

	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func TestOriginAccessIdentityLifecycle(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	oai, err := m.CreateEntity(ctx, driver.EntityOriginAccessIdentity, &driver.EntityInput{CallerReference: "r1", Comment: "c"})
	requireNoError(t, err)

	if len(oai.ID) != 14 || oai.ID[0] != 'E' || len(oai.S3CanonicalUserID) != 64 {
		t.Errorf("identity shape: id=%q canonical=%q", oai.ID, oai.S3CanonicalUserID)
	}

	again, err := m.CreateEntity(ctx, driver.EntityOriginAccessIdentity, &driver.EntityInput{CallerReference: "r1", Comment: "c"})
	requireNoError(t, err)

	if again.ID != oai.ID || again.ETag != oai.ETag {
		t.Errorf("identical create returned %+v, want the original %+v", again, oai)
	}

	_, err = m.CreateEntity(ctx, driver.EntityOriginAccessIdentity, &driver.EntityInput{CallerReference: "r1", Comment: "different"})
	wantErr(t, err, driver.ErrOriginAccessIdentityAlreadyExists)

	_, err = m.CreateEntity(ctx, driver.EntityOriginAccessIdentity, &driver.EntityInput{})
	wantErr(t, err, driver.ErrInvalidArgument)

	_, err = m.UpdateEntity(ctx, driver.EntityOriginAccessIdentity, oai.ID, "", &driver.EntityInput{CallerReference: "r1"})
	wantErr(t, err, driver.ErrInvalidIfMatchVersion)

	_, err = m.UpdateEntity(ctx, driver.EntityOriginAccessIdentity, oai.ID, "stale", &driver.EntityInput{CallerReference: "r1"})
	wantErr(t, err, driver.ErrPreconditionFailed)

	upd, err := m.UpdateEntity(ctx, driver.EntityOriginAccessIdentity, oai.ID, oai.ETag,
		&driver.EntityInput{CallerReference: "r1", Comment: "changed"})
	requireNoError(t, err)

	if upd.Comment != "changed" || upd.ETag == oai.ETag {
		t.Errorf("update did not rotate: %+v", upd)
	}

	cfg := strings.Replace(sampleConfig, "<OriginAccessIdentity></OriginAccessIdentity>",
		"<OriginAccessIdentity>origin-access-identity/cloudfront/"+oai.ID+"</OriginAccessIdentity>", 1)
	dist, err := m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "ref-1", ConfigXML: []byte(cfg)})
	requireNoError(t, err)

	wantErr(t, m.DeleteEntity(ctx, driver.EntityOriginAccessIdentity, oai.ID, upd.ETag), driver.ErrOriginAccessIdentityInUse)

	_, err = m.UpdateDistribution(ctx, &driver.UpdateDistributionInput{
		ID: dist.ID, IfMatch: dist.ETag, CallerReference: "ref-1", ConfigXML: []byte(sampleConfig),
	})
	requireNoError(t, err)

	wantErr(t, m.DeleteEntity(ctx, driver.EntityOriginAccessIdentity, oai.ID, "stale"), driver.ErrPreconditionFailed)
	requireNoError(t, m.DeleteEntity(ctx, driver.EntityOriginAccessIdentity, oai.ID, upd.ETag))

	_, err = m.GetEntity(ctx, driver.EntityOriginAccessIdentity, oai.ID)
	wantErr(t, err, driver.ErrNoSuchOriginAccessIdentity)
}

func TestDistributionRejectsUnknownOriginAccessIdentity(t *testing.T) {
	cfg := strings.Replace(sampleConfig, "<OriginAccessIdentity></OriginAccessIdentity>",
		"<OriginAccessIdentity>origin-access-identity/cloudfront/ENOPE</OriginAccessIdentity>", 1)

	_, err := newMock().CreateDistribution(context.Background(),
		&driver.CreateDistributionInput{CallerReference: "ref-1", ConfigXML: []byte(cfg)})
	wantErr(t, err, driver.ErrInvalidOriginAccessIdentity)
}

func TestPublicKeyValidation(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	cases := map[string]*driver.EntityInput{
		"not pem":   {CallerReference: "a", Name: "a", EncodedKey: "garbage"},
		"short rsa": {CallerReference: "b", Name: "b", EncodedKey: pemKey(t, 1024)},
		"no name":   {CallerReference: "c", EncodedKey: pemKey(t, 2048)},
	}

	for name, in := range cases {
		_, err := m.CreateEntity(ctx, driver.EntityPublicKey, in)
		if !errors.Is(err, driver.ErrInvalidArgument) {
			t.Errorf("%s: err = %v, want InvalidArgument", name, err)
		}
	}

	pk := newPublicKey(t, m, "good")

	_, err := m.CreateEntity(ctx, driver.EntityPublicKey, &driver.EntityInput{CallerReference: "other", Name: "good", EncodedKey: pemKey(t, 2048)})
	wantErr(t, err, driver.ErrPublicKeyAlreadyExists)

	_, err = m.UpdateEntity(ctx, driver.EntityPublicKey, pk.ID, pk.ETag,
		&driver.EntityInput{CallerReference: pk.CallerReference, Name: "good", EncodedKey: pemKey(t, 2048)})
	wantErr(t, err, driver.ErrCannotChangeImmutablePublicKeyFields)

	upd, err := m.UpdateEntity(ctx, driver.EntityPublicKey, pk.ID, pk.ETag,
		&driver.EntityInput{CallerReference: pk.CallerReference, Name: "renamed", EncodedKey: pk.EncodedKey, Comment: "x"})
	requireNoError(t, err)

	if upd.Name != "renamed" {
		t.Errorf("name = %q", upd.Name)
	}
}

func TestKeyGroupLifecycleAndInUse(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	pk := newPublicKey(t, m, "k1")

	_, err := m.CreateEntity(ctx, driver.EntityKeyGroup, &driver.EntityInput{Name: "g", Members: []string{"KNOPE"}})
	wantErr(t, err, driver.ErrInvalidArgument)

	_, err = m.CreateEntity(ctx, driver.EntityKeyGroup, &driver.EntityInput{Name: "g"})
	wantErr(t, err, driver.ErrInvalidArgument)

	kg, err := m.CreateEntity(ctx, driver.EntityKeyGroup, &driver.EntityInput{Name: "g", Members: []string{pk.ID}})
	requireNoError(t, err)

	_, err = m.CreateEntity(ctx, driver.EntityKeyGroup, &driver.EntityInput{Name: "g", Members: []string{pk.ID}})
	wantErr(t, err, driver.ErrKeyGroupAlreadyExists)

	wantErr(t, m.DeleteEntity(ctx, driver.EntityPublicKey, pk.ID, pk.ETag), driver.ErrPublicKeyInUse)

	cfg := sampleConfig + `<DefaultCacheBehavior><TargetOriginId>o1</TargetOriginId><TrustedKeyGroups><Enabled>true</Enabled>` +
		`<Quantity>1</Quantity><Items><KeyGroup>` + kg.ID + `</KeyGroup></Items></TrustedKeyGroups></DefaultCacheBehavior>`
	dist, err := m.CreateDistribution(ctx, &driver.CreateDistributionInput{CallerReference: "ref-1", ConfigXML: []byte(cfg)})
	requireNoError(t, err)

	wantErr(t, m.DeleteEntity(ctx, driver.EntityKeyGroup, kg.ID, kg.ETag), driver.ErrKeyGroupInUse)

	ids, err := m.ListDistributionIDsByRef(ctx, driver.RefKeyGroup, kg.ID)
	requireNoError(t, err)

	if len(ids) != 1 || ids[0] != dist.ID {
		t.Errorf("by key group = %v, want [%s]", ids, dist.ID)
	}

	_, err = m.CreateDistribution(ctx, &driver.CreateDistributionInput{
		CallerReference: "ref-2", ConfigXML: []byte(strings.Replace(cfg, kg.ID, "gone", 1)),
	})
	wantErr(t, err, driver.ErrTrustedKeyGroupDoesNotExist)

	_, err = m.UpdateDistribution(ctx, &driver.UpdateDistributionInput{
		ID: dist.ID, IfMatch: dist.ETag, CallerReference: "ref-1", ConfigXML: []byte(sampleConfig),
	})
	requireNoError(t, err)
	requireNoError(t, m.DeleteEntity(ctx, driver.EntityKeyGroup, kg.ID, kg.ETag))
	requireNoError(t, m.DeleteEntity(ctx, driver.EntityPublicKey, pk.ID, pk.ETag))
}

func TestListEntitiesPaging(t *testing.T) {
	ctx := context.Background()
	m := newMock()

	for _, n := range []string{"a", "b", "c"} {
		newPublicKey(t, m, n)
	}

	page, next, err := m.ListEntities(ctx, driver.EntityPublicKey, "", 2)
	requireNoError(t, err)

	if len(page) != 2 || next != page[1].ID || page[0].Name != "a" {
		t.Fatalf("page 1 = %+v next=%q", page, next)
	}

	empty, _, err := m.ListEntities(ctx, driver.EntityPublicKey, "unknown-marker", 2)
	requireNoError(t, err)

	if len(empty) != 0 {
		t.Errorf("unknown marker returned %d items, want none", len(empty))
	}

	page, next, err = m.ListEntities(ctx, driver.EntityPublicKey, next, 2)
	requireNoError(t, err)

	if len(page) != 1 || next != "" || page[0].Name != "c" {
		t.Fatalf("page 2 = %+v next=%q", page, next)
	}

	_, _, err = m.ListEntities(ctx, driver.EntityPublicKey, "", 0)
	wantErr(t, err, driver.ErrInvalidArgument)
}

func TestEntitiesSnapshotRestore(t *testing.T) {
	ctx := context.Background()
	m := newMock()
	pk := newPublicKey(t, m, "snap")

	kg, err := m.CreateEntity(ctx, driver.EntityKeyGroup, &driver.EntityInput{Name: "g", Members: []string{pk.ID}})
	requireNoError(t, err)

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := newMock()
	requireNoError(t, restored.Restore(ctx, data))

	got, err := restored.GetEntity(ctx, driver.EntityKeyGroup, kg.ID)
	requireNoError(t, err)

	if got.ETag != kg.ETag || len(got.Members) != 1 || got.Members[0] != pk.ID {
		t.Errorf("restored %+v, want %+v", got, kg)
	}
}
