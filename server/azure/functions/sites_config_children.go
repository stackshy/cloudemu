package functions

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

const (
	configNameAuthSettings   = "authsettings"
	configNameAuthSettingsV2 = "authsettingsv2"
	configNamePublishingCred = "publishingcredentials"
)

// configDoc describes one config/{name} document of a site. deletable is a
// document that can be removed again (backup). get allows GET config/{name};
// listMethod is the verb of config/{name}/list, if any.
type configDoc struct {
	deletable  bool
	get        bool
	listMethod string
}

// lookupConfigDoc returns the stored config document named name (lowercase).
// Shapes follow the Microsoft.Web 2023-12-01 REST reference.
func lookupConfigDoc(name string) (configDoc, bool) {
	switch name {
	case "connectionstrings":
		return configDoc{listMethod: http.MethodPost}, true
	case configNameAuthSettings:
		return configDoc{listMethod: http.MethodPost}, true
	case configNameAuthSettingsV2:
		return configDoc{get: true, listMethod: http.MethodGet}, true
	case "logs":
		return configDoc{get: true}, true
	case "slotconfignames":
		return configDoc{get: true}, true
	case "backup":
		return configDoc{deletable: true, listMethod: http.MethodPost}, true
	case "azurestorageaccounts", "metadata":
		return configDoc{listMethod: http.MethodPost}, true
	default:
		return configDoc{}, false
	}
}

const emptyObject = `{}`

// webConfigDefault is the config/web properties a new Linux site reports
// before any site_config is set.
const webConfigDefault = `{"numberOfWorkers":1,"alwaysOn":false,"ftpsState":"FtpsOnly","minTlsVersion":"1.2",` +
	`"scmMinTlsVersion":"1.2","http20Enabled":false,"use32BitWorkerProcess":true,"webSocketsEnabled":false,` +
	`"loadBalancing":"LeastRequests","managedPipelineMode":"Integrated","remoteDebuggingEnabled":false,` +
	`"scmType":"None","vnetRouteAllEnabled":false,"ipSecurityRestrictionsDefaultAction":"Allow",` +
	`"scmIpSecurityRestrictionsDefaultAction":"Allow","scmIpSecurityRestrictionsUseMain":false,` +
	`"ipSecurityRestrictions":[{"ipAddress":"Any","action":"Allow","priority":2147483647,"name":"Allow all"}],` +
	`"scmIpSecurityRestrictions":[{"ipAddress":"Any","action":"Allow","priority":2147483647,"name":"Allow all"}]}`

// configEnvelope is the ARM body of every config/{name} document.
type configEnvelope struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Type       string          `json:"type"`
	Location   string          `json:"location,omitempty"`
	Properties json.RawMessage `json:"properties"`
}

// configWriteRequest is a config/{name} PUT or PATCH body.
type configWriteRequest struct {
	Properties json.RawMessage `json:"properties"`
}

// serveConfig dispatches .../sites/{name}/config/{config}[/list]. Config names
// and the list action compare case-insensitively, as ARM does: azurerm sends
// config/appSettings while track-1 SDKs send config/appsettings.
//
//nolint:gocritic // rp travels the dispatch chain once per request.
func (*Handler) serveConfig(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store sdrv.FunctionApps) {
	name := strings.ToLower(rp.SubResourceName)
	action := strings.ToLower(rp.SubResourceAction)

	if rp.Rest != "" || (action != "" && action != actionList) {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, "unknown config route"))
		return
	}

	if serveBuiltinConfig(w, r, rp, store, name, action) {
		return
	}

	doc, ok := lookupConfigDoc(name)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonInvalidResourceType,
			"config "+rp.SubResourceName+" is not a known site configuration"))

		return
	}

	serveConfigDoc(w, r, rp, store, name, doc, action)
}

// serveBuiltinConfig serves the config names backed by modeled site fields
// (appsettings, web, publishingcredentials). It reports false for any other.
//
//nolint:gocritic // rp travels the dispatch chain once per request.
func serveBuiltinConfig(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store sdrv.FunctionApps, name, action string,
) bool {
	switch name {
	case configNameAppSettings:
		serveAppSettingsConfig(w, r, rp, store, action)
	case configNameWeb:
		if action != "" {
			writeConfigMethodNotAllowed(w)
			return true
		}

		serveConfigWeb(w, r, rp, store)
	case configNamePublishingCred:
		if action != actionList || r.Method != http.MethodPost {
			writeConfigMethodNotAllowed(w)
			return true
		}

		listPublishingCredentials(w, r, rp, store)
	default:
		return false
	}

	return true
}

//nolint:gocritic // rp travels the dispatch chain once per request.
func serveAppSettingsConfig(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store sdrv.FunctionApps, action string,
) {
	switch {
	case action == actionList && r.Method == http.MethodPost:
		listAppSettings(w, r, rp, store)
	case action == "" && r.Method == http.MethodPut:
		updateAppSettings(w, r, rp, store)
	default:
		writeConfigMethodNotAllowed(w)
	}
}

func writeConfigMethodNotAllowed(w http.ResponseWriter) {
	azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "unsupported config route"))
}

// configDocOp maps a request on a config document to the operation it
// performs: PUT (write), DELETE, GET (read, including the list action), or ""
// when the document does not allow it.
func configDocOp(method, action string, doc configDoc) string {
	switch {
	case action == "" && method == http.MethodPut:
		return http.MethodPut
	case action == "" && method == http.MethodDelete && doc.deletable:
		return http.MethodDelete
	case action == "" && method == http.MethodGet && doc.get, action == actionList && method == doc.listMethod:
		return http.MethodGet
	default:
		return ""
	}
}

//nolint:gocritic // rp travels the dispatch chain once per request.
func serveConfigDoc(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store sdrv.FunctionApps,
	name string, doc configDoc, action string,
) {
	meta, err := store.GetSiteMeta(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	switch configDocOp(r.Method, action, doc) {
	case http.MethodPut:
		putConfigDoc(w, r, rp, store, name)
	case http.MethodDelete:
		deleteConfigDoc(w, r, rp, store, name)
	case http.MethodGet:
		readConfigDoc(w, r, rp, store, meta, name)
	default:
		writeConfigMethodNotAllowed(w)
	}
}

// readConfigDoc writes the stored document or its default.
//
//nolint:gocritic // rp travels the dispatch chain once per request.
func readConfigDoc(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store sdrv.FunctionApps, meta *sdrv.SiteMeta, name string,
) {
	props, err := store.SiteConfigDocument(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, name)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, configBody(rp, meta, name, props))
}

//nolint:gocritic // rp travels the dispatch chain once per request.
func deleteConfigDoc(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store sdrv.FunctionApps, name string) {
	if _, err := store.SetSiteConfigBlob(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName,
		name, nil); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

//nolint:gocritic // rp travels the dispatch chain once per request.
func putConfigDoc(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store sdrv.FunctionApps,
	name string,
) {
	props, ok := decodeConfigProps(w, r)
	if !ok {
		return
	}

	meta, err := store.SetSiteConfigBlob(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName, name, props)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, configBody(rp, meta, name, meta.Configs[name]))
}

// serveConfigWeb serves config/web: GET returns the stored siteConfig over the
// service defaults, PUT replaces it and PATCH merges into it.
//
//nolint:gocritic // rp travels the dispatch chain once per request.
func serveConfigWeb(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store sdrv.FunctionApps) {
	if r.Method != http.MethodGet && r.Method != http.MethodPut && r.Method != http.MethodPatch {
		writeConfigMethodNotAllowed(w)
		return
	}

	meta, err := store.GetSiteMeta(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	if r.Method != http.MethodGet {
		meta, err = writeConfigWeb(w, r, rp, store, meta)
		if meta == nil {
			if err != nil {
				azurearm.WriteCErr(w, err)
			}

			return
		}
	}

	props, _ := json.Marshal(webConfigProps(meta)) //nolint:errchkjson // built from decoded JSON

	azurearm.WriteJSON(w, http.StatusOK, configBody(rp, meta, configNameWeb, props))
}

// writeConfigWeb applies a config/web PUT or PATCH. It returns a nil meta when
// it has already written the response (or err to write).
//
//nolint:gocritic // rp travels the dispatch chain once per request.
func writeConfigWeb(
	w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store sdrv.FunctionApps,
	meta *sdrv.SiteMeta,
) (*sdrv.SiteMeta, error) {
	props, ok := decodeConfigProps(w, r)
	if !ok {
		return nil, nil
	}

	merged := map[string]any{}
	if r.Method == http.MethodPatch {
		overlayJSON(merged, meta.SiteConfig)
	}

	overlayJSON(merged, props)

	if _, err := store.SetSiteConfigBlob(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName,
		configNameWeb, sanitizeSiteConfig(merged)); err != nil {
		return nil, err
	}

	var knobs patchSiteConfig
	if err := json.Unmarshal(props, &knobs); err != nil {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidRequestContent, err.Error()))
		return nil, nil
	}

	return store.PatchSiteMeta(r.Context(), rp.Subscription, meta.ResourceGroup, rp.ResourceName,
		sdrv.SiteMetaPatch{
			LinuxFxVersion: knobs.LinuxFxVersion,
			AlwaysOn:       knobs.AlwaysOn,
			FtpsState:      knobs.FtpsState,
			MinTLSVersion:  knobs.MinTLSVersion,
		})
}

// webConfigProps is the config/web properties: defaults, then the stored
// siteConfig, then the modeled knobs and the app settings.
func webConfigProps(meta *sdrv.SiteMeta) map[string]any {
	out := map[string]any{}
	overlayJSON(out, json.RawMessage(webConfigDefault))
	overlayJSON(out, meta.SiteConfig)

	if meta.LinuxFxVersion != "" {
		out["linuxFxVersion"] = meta.LinuxFxVersion
	}

	if meta.AlwaysOn != nil {
		out["alwaysOn"] = *meta.AlwaysOn
	}

	if meta.FtpsState != "" {
		out["ftpsState"] = meta.FtpsState
	}

	if meta.MinTLSVersion != "" {
		out["minTlsVersion"] = meta.MinTLSVersion
	}

	// Real ARM returns appSettings null on config/web: the values are read
	// only through config/appsettings/list.
	out["appSettings"] = nil

	return out
}

// sanitizeSiteConfig drops the secret-bearing lists from a stored siteConfig:
// app settings live in SiteMeta.AppSettings and connection strings in their
// own config document, so neither is kept twice.
func sanitizeSiteConfig(cfg map[string]any) json.RawMessage {
	if len(cfg) == 0 {
		return nil
	}

	cfg = maps.Clone(cfg)
	delete(cfg, "appSettings")
	delete(cfg, "connectionStrings")

	out, _ := json.Marshal(cfg) //nolint:errchkjson // built from decoded JSON

	return out
}

// overlayJSON copies the top-level keys of a JSON object onto dst. Anything
// that is not an object is ignored.
func overlayJSON(dst map[string]any, raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}

	var src map[string]any
	if json.Unmarshal(raw, &src) != nil {
		return
	}

	maps.Copy(dst, src)
}

// decodeConfigProps reads the properties object of a config write. A missing
// or null object is stored as {}.
func decodeConfigProps(w http.ResponseWriter, r *http.Request) (json.RawMessage, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxControlBytes)

	var req configWriteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidRequestContent, err.Error()))
		return nil, false
	}

	if len(req.Properties) == 0 || string(req.Properties) == "null" {
		return json.RawMessage(emptyObject), true
	}

	var obj map[string]any
	if err := json.Unmarshal(req.Properties, &obj); err != nil {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidRequestContent, "properties must be an object"))
		return nil, false
	}

	return req.Properties, true
}

//nolint:gocritic // rp is request-scoped.
func configBody(rp azurearm.ResourcePath, meta *sdrv.SiteMeta, name string, props json.RawMessage) configEnvelope {
	return configEnvelope{
		ID:         siteID(rp) + "/config/" + name,
		Name:       name,
		Type:       configResourceType,
		Location:   meta.Location,
		Properties: props,
	}
}

// listPublishingCredentials serves POST config/publishingcredentials/list. The
// password is minted once at site create, so repeated calls agree.
//
//nolint:gocritic // rp travels the dispatch chain once per request.
func listPublishingCredentials(w http.ResponseWriter, r *http.Request, rp azurearm.ResourcePath, store sdrv.FunctionApps) {
	meta, err := store.GetSiteMeta(r.Context(), rp.Subscription, rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	user := "$" + meta.Name
	props, _ := json.Marshal(map[string]string{ //nolint:errchkjson // string map
		"publishingUserName": user,
		"publishingPassword": meta.PublishingPassword,
		"scmUri":             "https://" + user + ":" + meta.PublishingPassword + "@" + meta.Name + ".scm.azurewebsites.net",
	})

	azurearm.WriteJSON(w, http.StatusOK, configEnvelope{
		ID:         siteID(rp) + "/publishingcredentials/" + user,
		Name:       meta.Name,
		Type:       providerName + "/" + resourceType + "/publishingcredentials",
		Properties: props,
	})
}
