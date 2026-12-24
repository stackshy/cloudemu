package cloudfront

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

// entityErrors are the sentinel errors of one entity kind.
type entityErrors struct {
	notFound, exists, inUse error
}

//nolint:gochecknoglobals // static lookup table
var entityErrorsByKind = map[string]entityErrors{
	driver.EntityOriginAccessIdentity: {
		notFound: driver.ErrNoSuchOriginAccessIdentity, exists: driver.ErrOriginAccessIdentityAlreadyExists,
		inUse: driver.ErrOriginAccessIdentityInUse,
	},
	driver.EntityPublicKey: {
		notFound: driver.ErrNoSuchPublicKey, exists: driver.ErrPublicKeyAlreadyExists, inUse: driver.ErrPublicKeyInUse,
	},
	driver.EntityKeyGroup: {
		notFound: driver.ErrNoSuchResource, exists: driver.ErrKeyGroupAlreadyExists, inUse: driver.ErrKeyGroupInUse,
	},
}

const (
	// canonicalUserBytes is the size of an S3 canonical user id before hex encoding.
	canonicalUserBytes = 32
	// rsaKeyBits is the RSA modulus size CloudFront accepts for public keys.
	rsaKeyBits = 2048
	// maxKeyGroupMembers is the number of public keys one key group can hold.
	maxKeyGroupMembers = 100
)

// newEntityID returns the id of a new entity of kind.
func newEntityID(kind string) string {
	switch kind {
	case driver.EntityOriginAccessIdentity:
		return "E" + randToken(idAlphabet, distributionIDLen)
	case driver.EntityPublicKey:
		return "K" + randToken(idAlphabet, distributionIDLen)
	default:
		return newPolicyID()
	}
}

func entityKey(kind, id string) string { return kind + "/" + id }

func (m *Mock) getEntity(kind, id string) (driver.Entity, bool) {
	e, ok := m.entities.Get(entityKey(kind, id))

	return e, ok
}

func (m *Mock) entityExists(kind, id string) bool {
	_, ok := m.getEntity(kind, id)

	return ok
}

// validateEntity checks the writable fields of an entity of kind. The caller
// holds m.mu.
func (m *Mock) validateEntity(kind string, in *driver.EntityInput) error {
	switch kind {
	case driver.EntityOriginAccessIdentity:
		if in.CallerReference == "" {
			return fmt.Errorf("%w: CallerReference is required", driver.ErrInvalidArgument)
		}
	case driver.EntityPublicKey:
		if in.CallerReference == "" || in.Name == "" {
			return fmt.Errorf("%w: CallerReference and Name are required", driver.ErrInvalidArgument)
		}

		return validatePublicKey(in.EncodedKey)
	default:
		return m.validateKeyGroup(in)
	}

	return nil
}

func (m *Mock) validateKeyGroup(in *driver.EntityInput) error {
	if in.Name == "" {
		return fmt.Errorf("%w: Name is required", driver.ErrInvalidArgument)
	}

	if len(in.Members) == 0 || len(in.Members) > maxKeyGroupMembers {
		return fmt.Errorf("%w: a key group needs 1 to %d public keys", driver.ErrInvalidArgument, maxKeyGroupMembers)
	}

	for _, id := range in.Members {
		if !m.entityExists(driver.EntityPublicKey, id) {
			return fmt.Errorf("%w: public key %s does not exist", driver.ErrInvalidArgument, id)
		}
	}

	return nil
}

// validatePublicKey accepts a PEM PKIX public key that is RSA 2048 or ECDSA P-256.
func validatePublicKey(encoded string) error {
	block, _ := pem.Decode([]byte(encoded))
	if block == nil {
		return fmt.Errorf("%w: EncodedKey is not a PEM encoded public key", driver.ErrInvalidArgument)
	}

	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return fmt.Errorf("%w: EncodedKey is not a valid public key", driver.ErrInvalidArgument)
	}

	switch k := pub.(type) {
	case *rsa.PublicKey:
		if k.N.BitLen() == rsaKeyBits {
			return nil
		}
	case *ecdsa.PublicKey:
		if k.Curve == elliptic.P256() {
			return nil
		}
	}

	return fmt.Errorf("%w: the public key must be RSA 2048 or ECDSA P-256", driver.ErrInvalidArgument)
}

// entityClash reports whether another entity of kind already uses the name or
// caller reference the kind makes unique. The caller holds m.mu.
func (m *Mock) entityClash(kind string, in *driver.EntityInput, exceptID string) bool {
	all := m.entities.All()
	for k := range all {
		if all[k].Kind != kind || all[k].ID == exceptID {
			continue
		}

		switch kind {
		case driver.EntityOriginAccessIdentity:
			if all[k].CallerReference == in.CallerReference {
				return true
			}
		case driver.EntityPublicKey:
			if all[k].CallerReference == in.CallerReference || all[k].Name == in.Name {
				return true
			}
		default:
			if all[k].Name == in.Name {
				return true
			}
		}
	}

	return false
}

// CreateEntity stores a new origin access identity, public key or key group.
func (m *Mock) CreateEntity(_ context.Context, kind string, in *driver.EntityInput) (*driver.Entity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.validateEntity(kind, in); err != nil {
		return nil, err
	}

	if kind == driver.EntityOriginAccessIdentity {
		if prior, ok := m.identityByCallerRef(in.CallerReference); ok {
			// CreateCloudFrontOriginAccessIdentity is idempotent on an identical request.
			if prior.Comment == in.Comment {
				return entityPtr(&prior), nil
			}

			return nil, entityErrorsByKind[kind].exists
		}
	}

	if m.entityClash(kind, in, "") {
		return nil, entityErrorsByKind[kind].exists
	}

	now := m.now()
	e := driver.Entity{
		Kind: kind, ID: newEntityID(kind), ETag: newETag(), Name: in.Name, Comment: in.Comment,
		CallerReference: in.CallerReference, EncodedKey: in.EncodedKey, Members: slices.Clone(in.Members),
		CreatedTime: now, LastModifiedTime: now, Seq: m.nextSeq(),
	}

	if kind == driver.EntityOriginAccessIdentity {
		e.S3CanonicalUserID = canonicalUserID()
	}

	m.entities.Set(entityKey(kind, e.ID), e)

	return entityPtr(&e), nil
}

// identityByCallerRef finds the origin access identity created with ref.
func (m *Mock) identityByCallerRef(ref string) (driver.Entity, bool) {
	all := m.entities.All()
	for k := range all {
		if all[k].Kind == driver.EntityOriginAccessIdentity && all[k].CallerReference == ref {
			return all[k], true
		}
	}

	return driver.Entity{}, false
}

func canonicalUserID() string {
	return hex.EncodeToString([]byte(randToken(idAlphabet, canonicalUserBytes)))
}

// GetEntity returns an entity by kind and id.
func (m *Mock) GetEntity(_ context.Context, kind, id string) (*driver.Entity, error) {
	e, ok := m.getEntity(kind, id)
	if !ok {
		return nil, entityErrorsByKind[kind].notFound
	}

	return entityPtr(&e), nil
}

// UpdateEntity replaces the writable fields of an entity, requiring a matching
// If-Match ETag. A public key's caller reference and key cannot change.
func (m *Mock) UpdateEntity(_ context.Context, kind, id, ifMatch string, in *driver.EntityInput) (*driver.Entity, error) {
	if strings.TrimSpace(ifMatch) == "" {
		return nil, driver.ErrInvalidIfMatchVersion
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	e, ok := m.getEntity(kind, id)
	if !ok {
		return nil, entityErrorsByKind[kind].notFound
	}

	if ifMatch != e.ETag {
		return nil, driver.ErrPreconditionFailed
	}

	if err := m.validateEntity(kind, in); err != nil {
		return nil, err
	}

	if kind == driver.EntityPublicKey && (in.EncodedKey != e.EncodedKey || in.CallerReference != e.CallerReference) {
		return nil, driver.ErrCannotChangeImmutablePublicKeyFields
	}

	if m.entityClash(kind, in, id) {
		return nil, entityErrorsByKind[kind].exists
	}

	e.Name, e.Comment, e.Members = in.Name, in.Comment, slices.Clone(in.Members)
	e.ETag, e.LastModifiedTime = newETag(), m.now()
	m.entities.Set(entityKey(kind, id), e)

	return entityPtr(&e), nil
}

// DeleteEntity removes an entity that no distribution or key group references.
func (m *Mock) DeleteEntity(_ context.Context, kind, id, ifMatch string) error {
	if strings.TrimSpace(ifMatch) == "" {
		return driver.ErrInvalidIfMatchVersion
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	e, ok := m.getEntity(kind, id)
	if !ok {
		return entityErrorsByKind[kind].notFound
	}

	if ifMatch != e.ETag {
		return driver.ErrPreconditionFailed
	}

	if m.entityInUse(kind, id) {
		return entityErrorsByKind[kind].inUse
	}

	m.entities.Delete(entityKey(kind, id))

	return nil
}

// entityInUse reports whether a distribution (or, for a public key, a key
// group) references the entity. The caller holds m.mu.
func (m *Mock) entityInUse(kind, id string) bool {
	if kind == driver.EntityPublicKey {
		all := m.entities.All()
		for k := range all {
			if all[k].Kind == driver.EntityKeyGroup && slices.Contains(all[k].Members, id) {
				return true
			}
		}

		return false
	}

	all := m.dists.All()
	for k := range all {
		d := parseRefs(all[k].ConfigXML)

		refs := d.keyGroups()
		if kind == driver.EntityOriginAccessIdentity {
			refs = d.oaiIDs()
		}

		if slices.Contains(refs, id) {
			return true
		}
	}

	return false
}

// ListEntities returns a page of entities of kind in creation order, starting
// after the entity whose id is marker.
func (m *Mock) ListEntities(_ context.Context, kind, marker string, maxItems int) ([]driver.Entity, string, error) {
	if maxItems < 1 {
		return nil, "", fmt.Errorf("%w: MaxItems must be at least 1", driver.ErrInvalidArgument)
	}

	var items []driver.Entity

	all := m.entities.All()
	for k := range all {
		if all[k].Kind == kind {
			e := all[k]
			items = append(items, *entityPtr(&e))
		}
	}

	sort.Slice(items, func(i, j int) bool { return items[i].Seq < items[j].Seq })

	page, next := pageAfterID(items, marker, maxItems, func(e *driver.Entity) string { return e.ID })

	return page, next, nil
}

// pageAfterID returns up to maxItems items after the one whose id is marker,
// and the marker of the next page ("" on the last).
func pageAfterID[T any](items []T, marker string, maxItems int, id func(*T) string) (page []T, next string) {
	if marker != "" {
		items = afterMarker(items, marker, id)
	}

	if len(items) > maxItems {
		return items[:maxItems], id(&items[maxItems-1])
	}

	return items, ""
}

func entityPtr(e *driver.Entity) *driver.Entity {
	cp := *e
	cp.Members = slices.Clone(e.Members)

	return &cp
}

// afterMarker returns the items after the one whose id is marker, or none when
// no item has that id.
func afterMarker[T any](items []T, marker string, id func(*T) string) []T {
	for i := range items {
		if id(&items[i]) == marker {
			return items[i+1:]
		}
	}

	return nil
}
