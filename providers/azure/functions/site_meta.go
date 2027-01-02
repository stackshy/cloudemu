package functions

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

var (
	_ driver.FunctionApps       = (*Mock)(nil)
	_ driver.ScopedFunctionApps = (*Mock)(nil)
)

// keyBytes is the entropy of a generated function/host key before base64.
const keyBytes = 32

// defaultKeyName is the name of the default key Azure provisions for a host and
// for each function.
const defaultKeyName = "default"

// emulatorTenantID is the single Azure AD directory all emulated resources
// report as their tenant, matching the value used by VM/AKS/ACR identity.
const emulatorTenantID = "11111111-1111-1111-1111-111111111111"

// identityTypeNone is the ARM ResourceIdentityType "None" value: no identity
// attached.
const identityTypeNone = "None"

// siteStateRunning is the state a freshly-created site reports; a stop switches
// it to siteStateStopped and a start switches it back.
const (
	siteStateRunning = "Running"
	siteStateStopped = "Stopped"
)

// identitySeed derives the deterministic system-assigned principal seed for a
// site from its (resourceGroup, name), so the synthesized principalId is stable
// across GET/List for the same site.
func identitySeed(in *driver.SiteMeta) string {
	return in.ResourceGroup + "/" + in.Name
}

// resolveSiteIdentity normalizes a submitted managed identity: for a
// system-assigned identity it synthesizes a deterministic principal/tenant GUID
// pair, and for each user-assigned identity a deterministic principal/client
// GUID pair, keyed by seed so the same site always reports the same identity
// across GET/List. A nil or "None" identity resolves to nil (no identity).
func resolveSiteIdentity(in *driver.SiteIdentity, seed string) *driver.SiteIdentity {
	if in == nil || in.Type == "" || strings.EqualFold(in.Type, identityTypeNone) {
		return nil
	}

	out := &driver.SiteIdentity{Type: in.Type}

	if strings.Contains(strings.ToLower(in.Type), "systemassigned") {
		out.PrincipalID = idgen.SyntheticGUID("principal/site/" + seed)
		out.TenantID = emulatorTenantID
	}

	if len(in.UserAssigned) > 0 {
		out.UserAssigned = make(map[string]driver.UserAssignedIdentity, len(in.UserAssigned))
		for id := range in.UserAssigned {
			out.UserAssigned[id] = driver.UserAssignedIdentity{
				PrincipalID: idgen.SyntheticGUID("principal/uai/" + id),
				ClientID:    idgen.SyntheticGUID("client/uai/" + id),
			}
		}
	}

	return out
}

// UpsertSiteMeta creates the site metadata on first call and updates the mutable
// fields on subsequent calls, preserving generated keys and deployed functions.
//
//nolint:gocritic // in is the by-value request payload, cloned on store.
func (m *Mock) UpsertSiteMeta(_ context.Context, in driver.SiteMeta) (*driver.SiteMeta, error) {
	if err := checkSiteValues(&in); err != nil {
		return nil, err
	}

	in.Location = cmp.Or(in.Location, defaultSiteLocation)

	m.sitesMu.Lock()
	defer m.sitesMu.Unlock()

	if cur, ok := m.sites.Get(in.Name); ok {
		if !siteInScope(cur, in.Subscription, in.ResourceGroup) {
			return nil, siteNameTakenErr(in.Name)
		}

		if in.Location != "" && !strings.EqualFold(cur.Location, in.Location) {
			return nil, cerrors.Newf(cerrors.InvalidArgument,
				"site location cannot be changed from %q to %q", cur.Location, in.Location)
		}

		existing := cur.Clone()
		existing.ServerFarmID = in.ServerFarmID
		existing.HTTPSOnly = in.HTTPSOnly
		existing.Reserved = in.Reserved
		existing.AppSettings = maps.Clone(in.AppSettings)

		// A nil in.SiteConfig means the PUT omitted siteConfig, so the web
		// config set earlier (by a site PUT or config/web) is kept, as ARM does.
		if in.SiteConfig != nil {
			existing.LinuxFxVersion = in.LinuxFxVersion
			existing.AlwaysOn = cloneBoolPtr(in.AlwaysOn)
			existing.FtpsState = in.FtpsState
			existing.MinTLSVersion = in.MinTLSVersion
			existing.SiteConfig = slices.Clone(in.SiteConfig)
		}

		// An empty in.Kind means the request omitted kind, so the existing kind
		// is preserved rather than reverting to the create-time default.
		if in.Kind != "" {
			existing.Kind = in.Kind
		}

		// A nil in.Identity means the request omitted the identity block, so the
		// already-attached identity is preserved (real ARM PUT semantics).
		if in.Identity != nil {
			existing.Identity = resolveSiteIdentity(in.Identity, identitySeed(&in))
		}

		m.sites.Set(in.Name, existing)

		return existing.Clone(), nil
	}

	meta := in.Clone()
	meta.Identity = resolveSiteIdentity(in.Identity, identitySeed(&in))
	meta.ProvisioningState = "Succeeded"
	meta.State = siteStateRunning
	fillSite(meta)
	meta.MasterKey = generateKey()
	meta.HostFunctionKeys = map[string]string{defaultKeyName: generateKey()}
	meta.SystemKeys = map[string]string{}
	meta.PublishingPassword = generateKey()

	if meta.Functions == nil {
		meta.Functions = map[string]*driver.SiteFunction{}
	}

	m.sites.Set(in.Name, meta)

	return meta.Clone(), nil
}

// PatchSiteMeta applies a partial update to a site's metadata, scoped like
// GetSiteMeta, preserving every field the patch leaves nil (unlike UpsertSiteMeta,
// which is a full replace suited to PUT). Generated keys, deployed functions and
// the running state are untouched.
//
//nolint:gocritic // patch is the by-value request payload, applied under the lock.
func (m *Mock) PatchSiteMeta(
	_ context.Context, subscription, resourceGroup, name string, patch driver.SiteMetaPatch,
) (*driver.SiteMeta, error) {
	return m.mutateSite(subscription, resourceGroup, name, func(meta *driver.SiteMeta) { applySiteMetaPatch(meta, patch) })
}

// applySiteMetaPatch overlays the supplied (non-nil) patch fields onto meta.
//
//nolint:gocritic // patch is the by-value request payload, applied under the lock.
func applySiteMetaPatch(meta *driver.SiteMeta, patch driver.SiteMetaPatch) {
	if patch.Location != nil {
		meta.Location = *patch.Location
	}

	if patch.Kind != nil {
		meta.Kind = cmp.Or(*patch.Kind, defaultSiteKind)
	}

	if patch.ServerFarmID != nil {
		meta.ServerFarmID = *patch.ServerFarmID
	}

	if patch.HTTPSOnly != nil {
		meta.HTTPSOnly = *patch.HTTPSOnly
	}

	if patch.Reserved != nil {
		meta.Reserved = *patch.Reserved
	}

	if patch.LinuxFxVersion != nil {
		meta.LinuxFxVersion = *patch.LinuxFxVersion
	}

	applySiteConfigPatch(meta, patch)

	if patch.Identity != nil {
		meta.Identity = resolveSiteIdentity(patch.Identity, identitySeed(meta))
	}

	if patch.AppSettings != nil {
		meta.AppSettings = maps.Clone(*patch.AppSettings)
	}
}

// applySiteConfigPatch overlays the supplied site_config knobs (AlwaysOn,
// FtpsState, MinTLSVersion) onto meta, each preserved when the patch leaves it
// nil. Split out of applySiteMetaPatch to keep that function's branch count low.
//
//nolint:gocritic // patch mirrors applySiteMetaPatch's by-value payload.
func applySiteConfigPatch(meta *driver.SiteMeta, patch driver.SiteMetaPatch) {
	if patch.AlwaysOn != nil {
		meta.AlwaysOn = cloneBoolPtr(patch.AlwaysOn)
	}

	if patch.FtpsState != nil {
		meta.FtpsState = *patch.FtpsState
	}

	if patch.MinTLSVersion != nil {
		meta.MinTLSVersion = *patch.MinTLSVersion
	}
}

// SetSiteState toggles a site's running state (start/stop), scoped like
// GetSiteMeta. It leaves every other field untouched.
func (m *Mock) SetSiteState(_ context.Context, subscription, resourceGroup, name, state string) (*driver.SiteMeta, error) {
	return m.mutateSite(subscription, resourceGroup, name, func(meta *driver.SiteMeta) { meta.State = state })
}

// touchFunction moves the last-modified time of the function behind a site to
// now, for the site changes that do not go through UpdateFunction.
func (m *Mock) touchFunction(name string) {
	m.funcs.Update(name, func(fd funcData) funcData {
		fd.info.LastModified = m.opts.Clock.Now().UTC().Format(time.RFC3339)

		return fd
	})
}

// GetSiteMeta returns the site metadata, scoped to the given subscription and
// resource group. Azure Web App names are globally unique, so this is a plain
// name lookup guarded by a scope check (not a composite-keyed lookup): a site
// that exists under a different subscription/resource group than requested is
// NotFound here, exactly as real ARM answers a GET against the wrong
// resourceGroups segment.
func (m *Mock) GetSiteMeta(_ context.Context, subscription, resourceGroup, name string) (*driver.SiteMeta, error) {
	m.sitesMu.RLock()
	defer m.sitesMu.RUnlock()

	meta, ok := m.sites.Get(name)
	if !ok || meta.Subscription != subscription || !strings.EqualFold(meta.ResourceGroup, resourceGroup) {
		return nil, cerrors.Newf(cerrors.NotFound, "site %s not found", name)
	}

	return meta.Clone(), nil
}

// DeleteSiteMeta removes the site metadata, scoped to the given subscription
// and resource group (see GetSiteMeta). A site that exists under a different
// scope is left untouched: a DELETE against the wrong resourceGroups segment
// must not delete another resource group's site. A site that doesn't exist at
// all is also left untouched (ignored) so this can trail a portable
// DeleteFunction without racing.
func (m *Mock) DeleteSiteMeta(_ context.Context, subscription, resourceGroup, name string) error {
	m.sitesMu.Lock()
	defer m.sitesMu.Unlock()

	meta, ok := m.sites.Get(name)
	if !ok || meta.Subscription != subscription || !strings.EqualFold(meta.ResourceGroup, resourceGroup) {
		return nil
	}

	m.sites.Delete(name)

	return nil
}

// UpdateAppSettings replaces a site's app settings only, preserving every
// other stored field. This is the ARM contract for PUT .../config/appsettings
// ("Replaces the application settings of an app", not the whole site), and
// is scoped exactly like GetSiteMeta/DeleteSiteMeta.
func (m *Mock) UpdateAppSettings(
	_ context.Context, subscription, resourceGroup, name string, settings map[string]string,
) (*driver.SiteMeta, error) {
	return m.mutateSite(subscription, resourceGroup, name, func(meta *driver.SiteMeta) {
		meta.AppSettings = maps.Clone(settings)
	})
}

// SiteNameOwnedElsewhere reports whether a site of this name exists under a
// different subscription or resource group. Site names are global DNS labels
// (*.azurewebsites.net), so a PUT of that name anywhere else must be refused
// before it touches the name-keyed function record.
func (m *Mock) SiteNameOwnedElsewhere(_ context.Context, subscription, resourceGroup, name string) bool {
	m.sitesMu.RLock()
	defer m.sitesMu.RUnlock()

	meta, ok := m.sites.Get(name)

	return ok && !siteInScope(meta, subscription, resourceGroup)
}

// siteInScope reports whether a site belongs to the subscription and resource
// group.
func siteInScope(s *driver.SiteMeta, subscription, resourceGroup string) bool {
	return s.Subscription == subscription && strings.EqualFold(s.ResourceGroup, resourceGroup)
}

func siteNameTakenErr(name string) error {
	return cerrors.NewReasonf(cerrors.AlreadyExists, driver.ReasonConflict, "Website with given name %s already exists.", name)
}

// GetFunctionScoped returns the function only when it belongs to the given
// subscription and resource group. The underlying portable function record
// (m.funcs, driver.Serverless) is keyed by name alone across every resource
// group (matching real Azure's globally-unique Web App names), so scope is
// enforced here via the site metadata before ever touching that store,
// closing the gap where an ARM GET against the wrong resourceGroups segment
// would otherwise return another resource group's site.
func (m *Mock) GetFunctionScoped(ctx context.Context, subscription, resourceGroup, name string) (*driver.FunctionInfo, error) {
	m.sitesMu.RLock()
	meta, ok := m.sites.Get(name)
	m.sitesMu.RUnlock()

	if !ok || meta.Subscription != subscription || !strings.EqualFold(meta.ResourceGroup, resourceGroup) {
		return nil, cerrors.Newf(cerrors.NotFound, "site %s not found", name)
	}

	return m.GetFunction(ctx, name)
}

// DeleteFunctionScoped deletes the function and its site metadata only when
// the site belongs to the given subscription and resource group (see
// GetFunctionScoped). The site keeps its name until the function is gone, so
// no other resource group can take the name while a function engine removes the
// code, which runs without sitesMu.
func (m *Mock) DeleteFunctionScoped(ctx context.Context, subscription, resourceGroup, name string) (err error) {
	defer m.Extensions().Deleted(ctx, &err, subscription, resourceGroup, "Microsoft.Web/sites", name)

	release := m.engineOps.HoldKeys(ctx, name)
	defer release()

	if _, err := m.GetFunctionScoped(ctx, subscription, resourceGroup, name); err != nil {
		return err
	}

	if err := m.removeFunction(ctx, name); err != nil {
		return err
	}

	return m.DeleteSiteMeta(ctx, subscription, resourceGroup, name)
}

// ListSiteMeta returns the sites in the given resource group, or all sites in
// the subscription when resourceGroup is empty.
func (m *Mock) ListSiteMeta(_ context.Context, subscription, resourceGroup string) ([]driver.SiteMeta, error) {
	m.sitesMu.RLock()
	defer m.sitesMu.RUnlock()

	all := m.sites.All()
	out := make([]driver.SiteMeta, 0, len(all))

	for _, meta := range all {
		if subscription != "" && meta.Subscription != subscription {
			continue
		}

		if resourceGroup != "" && !strings.EqualFold(meta.ResourceGroup, resourceGroup) {
			continue
		}

		out = append(out, *meta.Clone())
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// CreateSiteFunction adds a function to a site (ARM CreateOrUpdate is a PUT, so
// this also updates an existing function). It reports created=true only when the
// function is new. A newly-created function gets a generated default key; an
// overwrite preserves the existing function's keys (unless the request supplies
// its own), so a re-PUT with no keys (the shape the wire handler sends) never
// silently rotates the caller's function key.
func (m *Mock) CreateSiteFunction(_ context.Context, site string, fn driver.SiteFunction) (*driver.SiteFunction, bool, error) {
	m.sitesMu.Lock()
	defer m.sitesMu.Unlock()

	cur, ok := m.sites.Get(site)
	if !ok {
		return nil, false, cerrors.Newf(cerrors.NotFound, "site %s not found", site)
	}

	existing, existed := cur.Functions[fn.Name]

	stored := fn.Clone()
	if len(stored.Keys) == 0 {
		if existed {
			stored.Keys = maps.Clone(existing.Keys)
		} else {
			stored.Keys = map[string]string{defaultKeyName: generateKey()}
		}
	}

	meta := cur.Clone()
	if meta.Functions == nil {
		meta.Functions = map[string]*driver.SiteFunction{}
	}

	meta.Functions[fn.Name] = stored
	m.sites.Set(site, meta)

	return stored.Clone(), !existed, nil
}

// GetSiteFunction returns one function of a site, or NotFound.
func (m *Mock) GetSiteFunction(_ context.Context, site, name string) (*driver.SiteFunction, error) {
	m.sitesMu.RLock()
	defer m.sitesMu.RUnlock()

	fn, err := m.lookupFunction(site, name)
	if err != nil {
		return nil, err
	}

	return fn.Clone(), nil
}

// ListSiteFunctions returns a site's functions sorted by name, or NotFound when
// the site does not exist.
func (m *Mock) ListSiteFunctions(_ context.Context, site string) ([]driver.SiteFunction, error) {
	m.sitesMu.RLock()
	defer m.sitesMu.RUnlock()

	meta, ok := m.sites.Get(site)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "site %s not found", site)
	}

	out := make([]driver.SiteFunction, 0, len(meta.Functions))
	for _, fn := range meta.Functions {
		out = append(out, *fn.Clone())
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// DeleteSiteFunction removes a function from a site.
func (m *Mock) DeleteSiteFunction(ctx context.Context, site, name string) (err error) {
	defer m.Extensions().DeletedID(ctx, &err, containers.ChildID(m.siteID(site), "functions", name))

	m.sitesMu.Lock()
	defer m.sitesMu.Unlock()

	cur, ok := m.sites.Get(site)
	if !ok {
		return cerrors.Newf(cerrors.NotFound, "site %s not found", site)
	}

	if _, ok := cur.Functions[name]; !ok {
		return cerrors.Newf(cerrors.NotFound, "function %s not found", name)
	}

	meta := cur.Clone()
	delete(meta.Functions, name)
	m.sites.Set(site, meta)

	return nil
}

// FunctionKeys returns the keys of one function, or NotFound.
func (m *Mock) FunctionKeys(_ context.Context, site, name string) (map[string]string, error) {
	m.sitesMu.RLock()
	defer m.sitesMu.RUnlock()

	fn, err := m.lookupFunction(site, name)
	if err != nil {
		return nil, err
	}

	return maps.Clone(fn.Keys), nil
}

// lookupFunction resolves a function within a site under the caller's lock.
func (m *Mock) lookupFunction(site, name string) (*driver.SiteFunction, error) {
	meta, ok := m.sites.Get(site)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "site %s not found", site)
	}

	fn, ok := meta.Functions[name]
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "function %s not found", name)
	}

	return fn, nil
}

// cloneBoolPtr returns an independent copy of a *bool so a stored SiteMeta never
// aliases the caller's pointer (COW safety).
func cloneBoolPtr(b *bool) *bool {
	if b == nil {
		return nil
	}

	v := *b

	return &v
}

// generateKey returns a URL-safe base64 secret used for host and function keys.
func generateKey() string {
	buf := make([]byte, keyBytes)
	if _, err := rand.Read(buf); err != nil {
		return "cloudemu-key"
	}

	return base64.RawURLEncoding.EncodeToString(buf)
}

// checkSiteValues refuses site values Azure refuses.
func checkSiteValues(in *driver.SiteMeta) error {
	if !validSiteName(in.Name) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"site name %q is not valid: 2 to 60 alphanumerics and hyphens, not starting or ending with a hyphen", in.Name)
	}

	switch in.FtpsState {
	case "", "AllAllowed", "FtpsOnly", "Disabled":
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "ftpsState %q is not valid", in.FtpsState)
	}

	switch in.MinTLSVersion {
	case "", "1.0", "1.1", "1.2", "1.3":
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "minTlsVersion %q is not valid", in.MinTLSVersion)
	}

	return nil
}

func validSiteName(name string) bool {
	if len(name) < 2 || len(name) > maxSiteName || name[0] == '-' || name[len(name)-1] == '-' {
		return false
	}

	for _, c := range name {
		if !siteAlnum(c) && c != '-' {
			return false
		}
	}

	return true
}

func siteAlnum(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

const maxSiteName = 60
