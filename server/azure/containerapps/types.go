package containerapps

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/services/containerapps/driver"
)

const (
	provisioningSucceeded = "Succeeded"
	armTypeEnvironment    = providerName + "/" + typeEnvironments
	armTypeContainerApp   = providerName + "/" + typeContainerApps
)

// envRequest is the ARM PUT/PATCH body for a managed environment.
type envRequest struct {
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags,omitempty"`
	Properties envReqProps       `json:"properties"`
}

type envReqProps struct {
	AppLogsConfiguration     *appLogsConfig     `json:"appLogsConfiguration,omitempty"`
	PeerAuthentication       peerAuthentication `json:"peerAuthentication"`
	PeerTrafficConfiguration peerTraffic        `json:"peerTrafficConfiguration"`
}

type enabledSetting struct {
	Enabled bool `json:"enabled"`
}

type peerAuthentication struct {
	MTLS enabledSetting `json:"mtls"`
}

type peerTraffic struct {
	Encryption enabledSetting `json:"encryption"`
}

type envCustomDomain struct {
	CustomDomainVerificationID string `json:"customDomainVerificationId"`
}

type appLogsConfig struct {
	Destination string `json:"destination,omitempty"`
}

type envResponse struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	Location   string            `json:"location"`
	Tags       map[string]string `json:"tags,omitempty"`
	Properties envRespProps      `json:"properties"`
}

type envRespProps struct {
	ProvisioningState    string         `json:"provisioningState"`
	DefaultDomain        string         `json:"defaultDomain,omitempty"`
	StaticIP             string         `json:"staticIp,omitempty"`
	AppLogsConfiguration *appLogsConfig `json:"appLogsConfiguration,omitempty"`
	// azurerm reads the next two without checking that they are there.
	CustomDomainConfiguration envCustomDomain    `json:"customDomainConfiguration"`
	PeerAuthentication        peerAuthentication `json:"peerAuthentication"`
	PeerTrafficConfiguration  peerTraffic        `json:"peerTrafficConfiguration"`
}

// listEnvelope is the ARM {value:[...]} collection response, generic over the
// resource type it carries. nextLink is omitted: the emulator returns a single
// page.
type listEnvelope[R any] struct {
	Value    []R    `json:"value"`
	NextLink string `json:"nextLink,omitempty"`
}

func toEnvInput(req *envRequest) driver.EnvironmentInput {
	in := driver.EnvironmentInput{
		Location:       req.Location,
		Tags:           req.Tags,
		PeerMTLS:       req.Properties.PeerAuthentication.MTLS.Enabled,
		PeerEncryption: req.Properties.PeerTrafficConfiguration.Encryption.Enabled,
	}
	if req.Properties.AppLogsConfiguration != nil {
		in.AppLogs = &driver.AppLogsConfiguration{Destination: req.Properties.AppLogsConfiguration.Destination}
	}

	return in
}

func toEnvResponse(e *driver.Environment) envResponse {
	props := envRespProps{
		ProvisioningState: provisioningSucceeded,
		DefaultDomain:     e.DefaultDomain,
		StaticIP:          e.StaticIP,

		CustomDomainConfiguration: envCustomDomain{CustomDomainVerificationID: e.DomainVerificationID()},
		PeerAuthentication:        peerAuthentication{MTLS: enabledSetting{Enabled: e.PeerMTLS}},
		PeerTrafficConfiguration:  peerTraffic{Encryption: enabledSetting{Enabled: e.PeerEncryption}},
	}
	if e.AppLogs != nil {
		props.AppLogsConfiguration = &appLogsConfig{Destination: e.AppLogs.Destination}
	}

	return envResponse{
		ID:         e.ARMID(),
		Name:       e.Name,
		Type:       armTypeEnvironment,
		Location:   e.Location,
		Tags:       e.Tags,
		Properties: props,
	}
}

// appRequest is the ARM PUT/PATCH body for a container app. identity is a
// top-level sibling of properties in the ManagedServiceIdentity envelope, so it
// is decoded here rather than inside appReqProps.
type appRequest struct {
	Location   string              `json:"location"`
	Tags       map[string]string   `json:"tags,omitempty"`
	Identity   *armManagedIdentity `json:"identity,omitempty"`
	Properties appReqProps         `json:"properties"`
}

// armManagedIdentity is the shared ManagedServiceIdentity envelope carried at the
// top level of a container app. On a request only Type and the keys of
// UserAssignedIdentities are meaningful (its values are empty {}); on a response
// PrincipalID/TenantID and each user-assigned identity's principal/client pair
// are the read-only values Azure fills in.
type armManagedIdentity struct {
	Type                   string                        `json:"type,omitempty"`
	PrincipalID            string                        `json:"principalId,omitempty"`
	TenantID               string                        `json:"tenantId,omitempty"`
	UserAssignedIdentities map[string]*armUserAssignedID `json:"userAssignedIdentities,omitempty"`
}

// armUserAssignedID is the principal/client pair returned for one attached
// user-assigned identity. Empty ({}) in a request body.
type armUserAssignedID struct {
	PrincipalID string `json:"principalId,omitempty"`
	ClientID    string `json:"clientId,omitempty"`
}

type appReqProps struct {
	EnvironmentID        string       `json:"environmentId,omitempty"`
	ManagedEnvironmentID string       `json:"managedEnvironmentId,omitempty"`
	Configuration        *appConfig   `json:"configuration,omitempty"`
	Template             *appTemplate `json:"template,omitempty"`
}

type appConfig struct {
	ActiveRevisionsMode string      `json:"activeRevisionsMode,omitempty"`
	Ingress             *appIngress `json:"ingress,omitempty"`
	Secrets             []appSecret `json:"secrets,omitempty"`
}

type appIngress struct {
	Fqdn          string             `json:"fqdn,omitempty"`
	External      bool               `json:"external,omitempty"`
	TargetPort    int32              `json:"targetPort,omitempty"`
	Transport     string             `json:"transport,omitempty"`
	AllowInsecure bool               `json:"allowInsecure,omitempty"`
	Traffic       []appTrafficWeight `json:"traffic,omitempty"`
}

type appTrafficWeight struct {
	RevisionName   string `json:"revisionName,omitempty"`
	Weight         int32  `json:"weight,omitempty"`
	Label          string `json:"label,omitempty"`
	LatestRevision bool   `json:"latestRevision,omitempty"`
}

type appSecret struct {
	Name        string `json:"name,omitempty"`
	Value       string `json:"value,omitempty"`
	Identity    string `json:"identity,omitempty"`
	KeyVaultURL string `json:"keyVaultUrl,omitempty"`
}

// toAppSecrets renders stored secrets onto the wire shape. withValues is true
// only for the listSecrets action; a GET returns names and Key Vault
// references, never values.
func toAppSecrets(in []driver.AppSecret, withValues bool) []appSecret {
	if len(in) == 0 {
		return nil
	}

	out := make([]appSecret, 0, len(in))

	for i := range in {
		s := appSecret{Name: in[i].Name, Identity: in[i].Identity, KeyVaultURL: in[i].KeyVaultURL}
		if withValues {
			s.Value = in[i].Value
		}

		out = append(out, s)
	}

	return out
}

type appTemplate struct {
	RevisionSuffix string         `json:"revisionSuffix,omitempty"`
	Containers     []appContainer `json:"containers,omitempty"`
	Scale          *appScale      `json:"scale,omitempty"`
}

type appContainer struct {
	Name      string          `json:"name,omitempty"`
	Image     string          `json:"image,omitempty"`
	Env       []appEnvVar     `json:"env,omitempty"`
	Resources *appResources   `json:"resources,omitempty"`
	Probes    json.RawMessage `json:"probes,omitempty"`
}

type appEnvVar struct {
	Name      string `json:"name,omitempty"`
	Value     string `json:"value,omitempty"`
	SecretRef string `json:"secretRef,omitempty"`
}

type appResources struct {
	CPU    *float64 `json:"cpu,omitempty"`
	Memory string   `json:"memory,omitempty"`
}

type appScale struct {
	MinReplicas *int32          `json:"minReplicas,omitempty"`
	MaxReplicas *int32          `json:"maxReplicas,omitempty"`
	Rules       json.RawMessage `json:"rules,omitempty"`
}

type appResponse struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	Type       string              `json:"type"`
	Location   string              `json:"location"`
	Tags       map[string]string   `json:"tags,omitempty"`
	Identity   *armManagedIdentity `json:"identity,omitempty"`
	Properties appRespProps        `json:"properties"`
}

type appRespProps struct {
	ProvisioningState    string       `json:"provisioningState"`
	EnvironmentID        string       `json:"environmentId,omitempty"`
	ManagedEnvironmentID string       `json:"managedEnvironmentId,omitempty"`
	LatestRevisionName   string       `json:"latestRevisionName,omitempty"`
	Configuration        *appConfig   `json:"configuration,omitempty"`
	Template             *appTemplate `json:"template,omitempty"`
}

// toAppInput maps a decoded request onto the provider input. It accepts either
// environmentId or the deprecated managedEnvironmentId, preferring the former.
func toAppInput(req *appRequest) driver.AppInput {
	in := driver.AppInput{
		Location:      req.Location,
		Tags:          req.Tags,
		EnvironmentID: firstNonEmpty(req.Properties.EnvironmentID, req.Properties.ManagedEnvironmentID),
	}

	if c := req.Properties.Configuration; c != nil {
		in.ActiveRevMode = c.ActiveRevisionsMode
		in.Ingress = toIngressModel(c.Ingress)

		for i := range c.Secrets {
			sec := &c.Secrets[i]
			in.Secrets = append(in.Secrets, driver.AppSecret{
				Name: sec.Name, Value: sec.Value, Identity: sec.Identity, KeyVaultURL: sec.KeyVaultURL,
			})
		}
	}

	if t := req.Properties.Template; t != nil {
		in.Template = toTemplateModel(t)
	}

	in.IdentityType, in.UserAssignedIDs = identityInput(req.Identity)

	return in
}

func identityInput(id *armManagedIdentity) (identityType string, userAssigned []string) {
	if id == nil {
		return "", nil
	}

	return id.Type, slices.Sorted(maps.Keys(id.UserAssignedIdentities))
}

func toIngressModel(in *appIngress) *driver.Ingress {
	if in == nil {
		return nil
	}

	out := &driver.Ingress{
		External:      in.External,
		TargetPort:    in.TargetPort,
		Transport:     in.Transport,
		AllowInsecure: in.AllowInsecure,
	}

	for i := range in.Traffic {
		t := in.Traffic[i]
		out.Traffic = append(out.Traffic, driver.TrafficWeight{
			RevisionName: t.RevisionName, Weight: t.Weight, Label: t.Label, LatestRevision: t.LatestRevision,
		})
	}

	return out
}

func toTemplateModel(t *appTemplate) driver.Template {
	out := driver.Template{RevisionSuffix: t.RevisionSuffix}

	if t.Scale != nil {
		out.Scale = &driver.Scale{MinReplicas: t.Scale.MinReplicas, MaxReplicas: t.Scale.MaxReplicas, Rules: t.Scale.Rules}
	}

	for i := range t.Containers {
		c := t.Containers[i]
		cc := driver.Container{Name: c.Name, Image: c.Image, Probes: c.Probes}

		for j := range c.Env {
			cc.Env = append(cc.Env, driver.EnvVar{
				Name: c.Env[j].Name, Value: c.Env[j].Value, SecretRef: c.Env[j].SecretRef,
			})
		}

		if c.Resources != nil {
			r := &driver.ContainerResources{Memory: c.Resources.Memory}
			if c.Resources.CPU != nil {
				r.CPU = *c.Resources.CPU
			}

			cc.Resources = r
		}

		out.Containers = append(out.Containers, cc)
	}

	return out
}

func toAppResponse(a *driver.ContainerApp) appResponse {
	identity := a.Identity()

	return appResponse{
		ID:       a.ARMID(),
		Name:     a.Name,
		Type:     armTypeContainerApp,
		Location: a.Location,
		Tags:     a.Tags,
		Identity: toIdentityResponse(&identity),
		Properties: appRespProps{
			ProvisioningState:    provisioningSucceeded,
			EnvironmentID:        a.EnvironmentID,
			ManagedEnvironmentID: a.EnvironmentID,
			LatestRevisionName:   a.LatestRevisionName,
			Configuration:        toConfigResponse(a),
			Template:             toTemplateResponse(&a.Template),
		},
	}
}

// toIdentityResponse projects a stored managed-identity block onto its ARM wire
// shape. It is nil without an identity, so the field is omitted as in Azure.
func toIdentityResponse(a *driver.ManagedIdentity) *armManagedIdentity {
	if a.IdentityType == "" {
		return nil
	}

	out := &armManagedIdentity{
		Type:        a.IdentityType,
		PrincipalID: a.PrincipalID,
		TenantID:    a.TenantID,
	}

	if len(a.UserAssignedIdentities) > 0 {
		out.UserAssignedIdentities = make(map[string]*armUserAssignedID, len(a.UserAssignedIdentities))
		for id, v := range a.UserAssignedIdentities {
			out.UserAssignedIdentities[id] = &armUserAssignedID{PrincipalID: v.PrincipalID, ClientID: v.ClientID}
		}
	}

	return out
}

func toConfigResponse(a *driver.ContainerApp) *appConfig {
	if a.ActiveRevMode == "" && a.Ingress == nil && len(a.Secrets) == 0 {
		return nil
	}

	cfg := &appConfig{ActiveRevisionsMode: a.ActiveRevMode}

	if a.Ingress != nil {
		cfg.Ingress = &appIngress{
			Fqdn:          a.Fqdn,
			External:      a.Ingress.External,
			TargetPort:    a.Ingress.TargetPort,
			Transport:     a.Ingress.Transport,
			AllowInsecure: a.Ingress.AllowInsecure,
			Traffic:       toTrafficResponse(a.Ingress.Traffic),
		}
	}

	// Real Azure returns secret names only, never values, on a read.
	cfg.Secrets = toAppSecrets(a.Secrets, false)

	return cfg
}

func toTemplateResponse(t *driver.Template) *appTemplate {
	out := &appTemplate{RevisionSuffix: t.RevisionSuffix}

	if t.Scale != nil {
		out.Scale = &appScale{MinReplicas: t.Scale.MinReplicas, MaxReplicas: t.Scale.MaxReplicas, Rules: t.Scale.Rules}
	}

	for i := range t.Containers {
		c := t.Containers[i]
		cc := appContainer{Name: c.Name, Image: c.Image, Probes: c.Probes}

		for j := range c.Env {
			cc.Env = append(cc.Env, appEnvVar{
				Name: c.Env[j].Name, Value: c.Env[j].Value, SecretRef: c.Env[j].SecretRef,
			})
		}

		if c.Resources != nil {
			cpu := c.Resources.CPU
			cc.Resources = &appResources{CPU: &cpu, Memory: c.Resources.Memory}
		}

		out.Containers = append(out.Containers, cc)
	}

	return out
}

func toTrafficResponse(in []driver.TrafficWeight) []appTrafficWeight {
	if len(in) == 0 {
		return nil
	}

	out := make([]appTrafficWeight, 0, len(in))
	for i := range in {
		out = append(out, appTrafficWeight{
			RevisionName:   in[i].RevisionName,
			Weight:         in[i].Weight,
			Label:          in[i].Label,
			LatestRevision: in[i].LatestRevision,
		})
	}

	return out
}

// armTypeRevision is the ARM resource type of a container app's revision.
const armTypeRevision = armTypeContainerApp + "/revisions"

// revisionResponse is the ARM shape of a Microsoft.App containerApps revision.
type revisionResponse struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Type       string            `json:"type"`
	Properties revisionRespProps `json:"properties"`
}

type revisionRespProps struct {
	CreatedTime       string       `json:"createdTime,omitempty"`
	Active            bool         `json:"active"`
	TrafficWeight     int32        `json:"trafficWeight"`
	Replicas          int32        `json:"replicas"`
	ProvisioningState string       `json:"provisioningState,omitempty"`
	RunningState      string       `json:"runningState,omitempty"`
	HealthState       string       `json:"healthState,omitempty"`
	Fqdn              string       `json:"fqdn,omitempty"`
	Template          *appTemplate `json:"template,omitempty"`
}

// toRevisionResponse projects a stored revision onto its ARM wire shape. The id
// is the parent app's ARM id with a /revisions/{name} suffix, matching the URL
// the armappcontainers SDK addresses the revision by.
func toRevisionResponse(rp *azurearm.ResourcePath, rev *driver.Revision) revisionResponse {
	appID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeContainerApps, rp.ResourceName)

	return revisionResponse{
		ID:   appID + "/" + subResourceRevisions + "/" + rev.Name,
		Name: rev.Name,
		Type: armTypeRevision,
		Properties: revisionRespProps{
			CreatedTime:       rev.CreatedTime,
			Active:            rev.Active,
			TrafficWeight:     rev.TrafficWeight,
			Replicas:          rev.Replicas,
			ProvisioningState: rev.ProvisioningState,
			RunningState:      rev.RunningState,
			HealthState:       rev.HealthState,
			Fqdn:              rev.Fqdn,
			Template:          toTemplateResponse(&rev.Template),
		},
	}
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}

	return b
}
