package cloudfront

import (
	"context"
	"encoding/xml"
	"fmt"
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

// arnOACPrefix is the resource portion of an origin access control ARN.
const arnOACPrefix = "origin-access-control/"

// maxOACNameLen is the longest origin access control name CloudFront accepts.
const maxOACNameLen = 64

// originsDoc picks the origin access control ids out of a distribution config.
type originsDoc struct {
	Origins []string `xml:"Origins>Items>Origin>OriginAccessControlId"`
}

func validateOACConfig(cfg *driver.OriginAccessControlConfig) error {
	if cfg.Name == "" || len(cfg.Name) > maxOACNameLen {
		return fmt.Errorf("%w: Name must be 1 to %d characters", driver.ErrInvalidArgument, maxOACNameLen)
	}

	if cfg.SigningProtocol != driver.SigningProtocolSigV4 && cfg.SigningProtocol != driver.SigningProtocolSigV4A {
		return fmt.Errorf("%w: SigningProtocol must be sigv4 or sigv4a", driver.ErrInvalidArgument)
	}

	switch cfg.SigningBehavior {
	case driver.SigningBehaviorNever, driver.SigningBehaviorAlways, driver.SigningBehaviorNoOverride, driver.SigningBehaviorAlwaysAmz:
	default:
		return fmt.Errorf("%w: SigningBehavior must be never, always, no-override or always-amz-auth", driver.ErrInvalidArgument)
	}

	switch cfg.OriginType {
	case driver.OriginTypeS3, driver.OriginTypeMediaStore, driver.OriginTypeLambda, driver.OriginTypeMediaPackage:
	default:
		return fmt.Errorf("%w: OriginAccessControlOriginType must be s3, mediastore, lambda or mediapackagev2",
			driver.ErrInvalidArgument)
	}

	return nil
}

// nameTaken reports whether a control other than exceptID already uses name.
// The caller holds m.mu.
func (m *Mock) nameTaken(name, exceptID string) bool {
	all := m.oacs.All()
	for id := range all {
		if id != exceptID && all[id].Config.Name == name {
			return true
		}
	}

	return false
}

// CreateOriginAccessControl stores a new control. Names are unique per account.
func (m *Mock) CreateOriginAccessControl(_ context.Context, cfg *driver.OriginAccessControlConfig) (*driver.OriginAccessControl, error) {
	if err := validateOACConfig(cfg); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.nameTaken(cfg.Name, "") {
		return nil, driver.ErrOriginAccessControlAlreadyExists
	}

	id := newDistributionID()
	oac := driver.OriginAccessControl{
		ID:     id,
		ARN:    idgen.AWSARN("cloudfront", "", m.accountID(), arnOACPrefix+id),
		ETag:   newETag(),
		Config: *cfg,
		Seq:    m.nextSeq(),
	}

	m.oacs.Set(id, oac)

	return &oac, nil
}

// GetOriginAccessControl returns a control by id.
func (m *Mock) GetOriginAccessControl(_ context.Context, id string) (*driver.OriginAccessControl, error) {
	oac, ok := m.oacs.Get(id)
	if !ok {
		return nil, driver.ErrNoSuchOriginAccessControl
	}

	return &oac, nil
}

// UpdateOriginAccessControl replaces a control's config under an If-Match ETag
// and rotates the ETag.
func (m *Mock) UpdateOriginAccessControl(
	_ context.Context, id, ifMatch string, cfg *driver.OriginAccessControlConfig,
) (*driver.OriginAccessControl, error) {
	if strings.TrimSpace(ifMatch) == "" {
		return nil, driver.ErrInvalidIfMatchVersion
	}

	if err := validateOACConfig(cfg); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	oac, ok := m.oacs.Get(id)
	if !ok {
		return nil, driver.ErrNoSuchOriginAccessControl
	}

	if ifMatch != oac.ETag {
		return nil, driver.ErrPreconditionFailed
	}

	if m.nameTaken(cfg.Name, id) {
		return nil, driver.ErrOriginAccessControlAlreadyExists
	}

	oac.Config = *cfg
	oac.ETag = newETag()
	m.oacs.Set(id, oac)

	return &oac, nil
}

// DeleteOriginAccessControl removes a control under an If-Match ETag, unless a
// distribution origin still references it.
func (m *Mock) DeleteOriginAccessControl(_ context.Context, id, ifMatch string) error {
	if strings.TrimSpace(ifMatch) == "" {
		return driver.ErrInvalidIfMatchVersion
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	oac, ok := m.oacs.Get(id)
	if !ok {
		return driver.ErrNoSuchOriginAccessControl
	}

	if ifMatch != oac.ETag {
		return driver.ErrPreconditionFailed
	}

	if m.oacInUse(id) {
		return driver.ErrOriginAccessControlInUse
	}

	m.oacs.Delete(id)

	return nil
}

// oacInUse reports whether any distribution origin references id. The caller
// holds m.mu.
func (m *Mock) oacInUse(id string) bool {
	all := m.dists.All()
	for k := range all {
		for _, ref := range oacRefs(all[k].ConfigXML) {
			if ref == id {
				return true
			}
		}
	}

	return false
}

// ListOriginAccessControls returns a page of controls in creation order. The
// page starts after the control whose id is marker.
func (m *Mock) ListOriginAccessControls(_ context.Context, marker string, maxItems int) ([]driver.OriginAccessControl, string, error) {
	if maxItems < 1 {
		return nil, "", fmt.Errorf("%w: MaxItems must be at least 1", driver.ErrInvalidArgument)
	}

	all := m.oacs.All()
	items := make([]driver.OriginAccessControl, 0, len(all))

	for id := range all {
		items = append(items, all[id])
	}

	sort.Slice(items, func(i, j int) bool { return items[i].Seq < items[j].Seq })

	if marker != "" {
		for i := range items {
			if items[i].ID == marker {
				items = items[i+1:]
				break
			}
		}
	}

	next := ""

	if len(items) > maxItems {
		items = items[:maxItems]
		next = items[maxItems-1].ID
	}

	return items, next, nil
}

// oacRefs returns the trimmed, non-empty origin access control ids the origins
// of a distribution config reference. Comments and other elements are ignored.
func oacRefs(configXML []byte) []string {
	var doc originsDoc

	wrapped := append(append([]byte("<c>"), configXML...), "</c>"...)
	if err := xml.Unmarshal(wrapped, &doc); err != nil {
		return nil
	}

	refs := make([]string, 0, len(doc.Origins))

	for _, r := range doc.Origins {
		if r = strings.TrimSpace(r); r != "" {
			refs = append(refs, r)
		}
	}

	return refs
}

// checkOACRefs fails with ErrInvalidOriginAccessControl when an origin names a
// control that does not exist. The caller holds m.mu.
func (m *Mock) checkOACRefs(configXML []byte) error {
	for _, id := range oacRefs(configXML) {
		if _, ok := m.oacs.Get(id); !ok {
			return driver.ErrInvalidOriginAccessControl
		}
	}

	return nil
}
