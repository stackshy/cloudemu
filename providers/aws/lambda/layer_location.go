package lambda

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/regionctx"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

const (
	// layerLocationTTL is how long the link to a layer version's zip works:
	// "a link to download the layer archive that's valid for 10 minutes"
	// (API_LayerVersionContentOutput).
	layerLocationTTL = 10 * time.Minute

	locationKeyBytes = 32
)

// newLocationKey returns the key a Mock signs layer links with. It is not in
// the snapshot: a restarted emulator signs new links and refuses the old ones.
func newLocationKey() []byte {
	key := make([]byte, locationKeyBytes)
	_, _ = rand.Read(key)

	return key
}

// layerLocation returns a new link to the zip of lv. It names the region of the
// call, so following it reaches this provider again.
func (m *Mock) layerLocation(ctx context.Context, lv *driver.LayerVersion) driver.LayerLocation {
	loc := driver.LayerLocation{
		AccountID: m.opts.AccountID, Region: regionctx.RegionOr(ctx, m.opts.Region), Name: lv.Name, Version: lv.Version,
		SignedAt: m.opts.Clock.Now().UTC().Truncate(time.Second), Expires: layerLocationTTL,
	}
	loc.Signature = m.signLocation(&loc)

	return loc
}

func (m *Mock) signLocation(loc *driver.LayerLocation) string {
	mac := hmac.New(sha256.New, m.locationKey)
	fmt.Fprintf(mac, "%q %q %q %d %d %d", loc.AccountID, loc.Region, loc.Name, loc.Version, loc.SignedAt.Unix(), loc.Expires)

	return hex.EncodeToString(mac.Sum(nil))
}

// OpenLayerLocation checks a link and returns a copy of the zip it points to.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) OpenLayerLocation(_ context.Context, loc driver.LayerLocation) ([]byte, error) {
	if !hmac.Equal([]byte(loc.Signature), []byte(m.signLocation(&loc))) {
		return nil, cerrors.NewReason(cerrors.PermissionDenied, driver.ReasonLocationSignature,
			"The request signature we calculated does not match the signature you provided. Check your key and signing method.")
	}

	if m.opts.Clock.Now().After(loc.SignedAt.Add(loc.Expires)) {
		return nil, cerrors.NewReason(cerrors.PermissionDenied, driver.ReasonLocationExpired, "Request has expired")
	}

	lv, content, err := m.layerVersion(loc.Name, loc.Version)
	if err != nil || content.Len() != lv.ContentSize {
		return nil, cerrors.New(cerrors.NotFound, "The specified key does not exist.")
	}

	return content.Bytes(), nil
}
