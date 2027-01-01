package functions

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// ConfigKindWeb names the config/web document, stored in SiteMeta.SiteConfig
// rather than in SiteMeta.Configs.
const ConfigKindWeb = "web"

// SetSiteConfigBlob replaces one config/{kind} document of a site, scoped like
// GetSiteMeta. kind is matched case-insensitively. A nil raw removes it.
func (m *Mock) SetSiteConfigBlob(
	_ context.Context, subscription, resourceGroup, name, kind string, raw json.RawMessage,
) (*driver.SiteMeta, error) {
	kind = strings.ToLower(kind)

	if kind == configConnectionStrings && raw != nil {
		if err := checkConnectionStrings(raw); err != nil {
			return nil, err
		}
	}

	return m.mutateSite(subscription, resourceGroup, name, func(meta *driver.SiteMeta) {
		if kind == ConfigKindWeb {
			meta.SiteConfig = slices.Clone(raw)
			return
		}

		if raw == nil {
			delete(meta.Configs, kind)
			return
		}

		if meta.Configs == nil {
			meta.Configs = map[string]json.RawMessage{}
		}

		meta.Configs[kind] = slices.Clone(raw)

		if kind == configAuthSettingsV2 {
			meta.Configs[configAuthSettings] = authSettingsVersion2(meta.Configs[configAuthSettings])
		}
	})
}

// SetPublishingPolicy records whether basic-auth publishing is allowed for the
// "ftp" or "scm" endpoint of a site.
func (m *Mock) SetPublishingPolicy(
	_ context.Context, subscription, resourceGroup, name, kind string, allow bool,
) (*driver.SiteMeta, error) {
	return m.mutateSite(subscription, resourceGroup, name, func(meta *driver.SiteMeta) {
		if meta.PublishingPolicies == nil {
			meta.PublishingPolicies = map[string]bool{}
		}

		meta.PublishingPolicies[strings.ToLower(kind)] = allow
	})
}

// IsSiteNameTaken reports whether any site in any subscription or resource
// group already uses name. Web app names are global (they form the
// <name>.azurewebsites.net host) and compare case-insensitively.
func (m *Mock) IsSiteNameTaken(_ context.Context, name string) bool {
	m.sitesMu.RLock()
	defer m.sitesMu.RUnlock()

	for _, meta := range m.sites.All() {
		if strings.EqualFold(meta.Name, name) {
			return true
		}
	}

	return false
}

// mutateSite applies fn to the stored site under the write lock, scoped like
// GetSiteMeta, and returns a copy of the result.
func (m *Mock) mutateSite(subscription, resourceGroup, name string, fn func(*driver.SiteMeta)) (*driver.SiteMeta, error) {
	m.sitesMu.Lock()
	defer m.sitesMu.Unlock()

	cur, ok := m.sites.Get(name)
	if !ok || !siteInScope(cur, subscription, resourceGroup) {
		return nil, cerrors.Newf(cerrors.NotFound, "site %s not found", name)
	}

	meta := cur.Clone()
	fn(meta)
	m.sites.Set(name, meta)
	m.touchFunction(name)

	return meta.Clone(), nil
}

const (
	configConnectionStrings = "connectionstrings"
	configAuthSettings      = "authsettings"
	configAuthSettingsV2    = "authsettingsv2"
	configBackup            = "backup"

	defaultSiteLocation = "eastus"
	defaultSiteKind     = "functionapp"

	emptyDocument          = `{}`
	authSettingsDefault    = `{"enabled":false,"configVersion":"v1"}`
	slotConfigNamesDefault = `{"connectionStringNames":null,"appSettingNames":null,"azureStorageConfigNames":null}`
)

const authSettingsV2Default = `{"platform":{"enabled":false,"runtimeVersion":"~1"},` +
	`"globalValidation":{"requireAuthentication":false,"unauthenticatedClientAction":"RedirectToLoginPage"},` +
	`"identityProviders":{},"login":{"tokenStore":{"enabled":false}},` +
	`"httpSettings":{"requireHttps":true,"routes":{"apiPrefix":"/.auth"},"forwardProxy":{"convention":"NoProxy"}}}`

const logsDefault = `{"applicationLogs":{"fileSystem":{"level":"Off"},"azureBlobStorage":{"level":"Off"}},` +
	`"httpLogs":{"fileSystem":{"retentionInMb":35,"enabled":false},"azureBlobStorage":{"enabled":false}},` +
	`"failedRequestsTracing":{"enabled":false},"detailedErrorMessages":{"enabled":false}}`

// defaultDocument is what Azure reports for a config document before any write.
func defaultDocument(kind string) string {
	switch kind {
	case configAuthSettings:
		return authSettingsDefault
	case configAuthSettingsV2:
		return authSettingsV2Default
	case "logs":
		return logsDefault
	case "slotconfignames":
		return slotConfigNamesDefault
	default:
		return emptyDocument
	}
}

// SiteConfigDocument returns one config/{kind} document of a site, or its
// default.
func (m *Mock) SiteConfigDocument(ctx context.Context, subscription, resourceGroup, name, kind string) (json.RawMessage, error) {
	meta, err := m.GetSiteMeta(ctx, subscription, resourceGroup, name)
	if err != nil {
		return nil, err
	}

	kind = strings.ToLower(kind)

	if raw, ok := meta.Configs[kind]; ok {
		return raw, nil
	}

	if kind == configBackup {
		return nil, cerrors.NewReasonf(cerrors.NotFound, driver.ReasonNotFound, "no %s configuration is set for the site", kind)
	}

	return json.RawMessage(defaultDocument(kind)), nil
}

// checkConnectionStrings refuses a connection string whose type is not a
// ConnectionStringType value.
func checkConnectionStrings(raw json.RawMessage) error {
	var conns map[string]struct {
		Type string `json:"type"`
	}

	if err := json.Unmarshal(raw, &conns); err != nil {
		return cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonBadRequest, err.Error())
	}

	types := []string{
		"mysql", "sqlserver", "sqlazure", "custom", "notificationhub", "servicebus", "eventhub", "apihub",
		"docdb", "rediscache", "postgresql",
	}

	for name, c := range conns {
		if !slices.Contains(types, strings.ToLower(c.Type)) {
			return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonBadRequest,
				"invalid connection string type '%s' for %s", c.Type, name)
		}
	}

	return nil
}

// authSettingsVersion2 returns the v1 authentication document with version v2,
// from which a client learns that the v2 document applies.
func authSettingsVersion2(v1 json.RawMessage) json.RawMessage {
	doc := map[string]any{}

	if v1 == nil {
		v1 = json.RawMessage(authSettingsDefault)
	}

	if err := json.Unmarshal(v1, &doc); err != nil || doc == nil {
		doc = map[string]any{}
	}

	doc["configVersion"] = "v2"
	out, _ := json.Marshal(doc) //nolint:errchkjson // a decoded JSON object always re-encodes

	return out
}

// CheckSiteOwner refuses a name that a site of another resource group has.
func (m *Mock) CheckSiteOwner(ctx context.Context, subscription, resourceGroup, name string) error {
	if m.SiteNameOwnedElsewhere(ctx, subscription, resourceGroup, name) {
		return siteNameTakenErr(name)
	}

	return nil
}

// CheckSiteName refuses a name check without a name.
//
//cloudemu:nointercept a check of the input alone
func (*Mock) CheckSiteName(name string) error {
	if name == "" {
		return cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonBadRequest, "name is required")
	}

	return nil
}

// fillSite sets the defaults of a site. A restored one can miss them.
func fillSite(s *driver.SiteMeta) {
	s.Location = cmp.Or(s.Location, defaultSiteLocation)
	s.Kind = cmp.Or(s.Kind, defaultSiteKind)
	s.State = cmp.Or(s.State, siteStateRunning)
}
