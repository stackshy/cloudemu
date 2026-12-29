//go:build unix

package main

import (
	"context"
	"errors"

	accesscontextmanager "google.golang.org/api/accesscontextmanager/v1"
	certificatemanager "google.golang.org/api/certificatemanager/v1"
	cloudkms "google.golang.org/api/cloudkms/v1"
	crm "google.golang.org/api/cloudresourcemanager/v3"
	"google.golang.org/api/compute/v1"
	iam "google.golang.org/api/iam/v1"
	ids "google.golang.org/api/ids/v1"
	networkconnectivity "google.golang.org/api/networkconnectivity/v1"
	privateca "google.golang.org/api/privateca/v1"
	secretmanager "google.golang.org/api/secretmanager/v1"
	servicedirectory "google.golang.org/api/servicedirectory/v1"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// gcpSecurityRows are the state round-trip rows of the GCP security and
// network services.
func gcpSecurityRows() []servetest.Case {
	return []servetest.Case{
		{Name: "gcp/accesscontextmanager/policy+level+perimeter", Create: acmCreate, Read: acmRead, Want: acmWant()},
		{Name: "gcp/certificatemanager/certificate+map+entry", Create: certManagerCreate, Read: certManagerRead, Want: certManagerWant()},
		{Name: "gcp/cloudids/endpoint", Create: cloudidsCreate, Read: cloudidsRead, Want: cloudidsWant()},
		{Name: "gcp/iam/service-account+key+role", Create: iamCreate, Read: iamRead, Want: iamWant()},
		{Name: "gcp/kms/key+versions", Create: kmsCreate, Read: kmsRead, Want: kmsWant()},
		{Name: "gcp/lb/http-load-balancer", Create: lbCreate, Read: lbRead, Want: lbWant()},
		{Name: "gcp/networkconnectivity/hub+spoke", Create: nccCreate, Read: nccRead, Want: nccWant()},
		{Name: "gcp/privateca/pool+authority+certificate", Create: privatecaCreate, Read: privatecaRead, Want: privatecaWant()},
		{Name: "gcp/resourceiam/project-policy", Create: projectPolicyCreate, Read: projectPolicyRead, Want: projectPolicyWant()},
		{Name: "gcp/secretmanager/secret+versions", Create: secretCreate, Read: secretRead, Want: secretWant()},
		{Name: "gcp/servicedirectory/endpoint", Create: servicedirectoryCreate, Read: servicedirectoryRead, Want: servicedirectoryWant()},
	}
}

const (
	gcpProjectName    = "projects/" + gcpProject
	gcpGlobalLocation = gcpProjectName + "/locations/global"
)

func acmCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", accesscontextmanager.NewService)
	if err != nil {
		return nil, err
	}

	op, err := svc.AccessPolicies.Create(&accesscontextmanager.AccessPolicy{
		Parent: "organizations/123456789012", Title: "rt policy",
	}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	policy, err := responseName(op.Response)
	if err != nil {
		return nil, err
	}

	level, perimeter := policy+"/accessLevels/rt_level", policy+"/servicePerimeters/rt_perimeter"

	return servetest.Ref{"policy": policy, "level": level, "perimeter": perimeter}, errors.Join(
		gcpDo(svc.AccessPolicies.AccessLevels.Create(policy, &accesscontextmanager.AccessLevel{
			Name: level, Title: "rt level", Description: "kept",
			Basic: &accesscontextmanager.BasicLevel{CombiningFunction: "OR", Conditions: []*accesscontextmanager.Condition{{
				IpSubnetworks: []string{"203.0.113.0/24"}, Regions: []string{"DE"}, Members: []string{"user:rt@example.com"},
			}}},
		}).Context(ctx).Do),
		gcpDo(svc.AccessPolicies.ServicePerimeters.Create(policy, &accesscontextmanager.ServicePerimeter{
			Name: perimeter, Title: "rt perimeter", PerimeterType: "PERIMETER_TYPE_REGULAR",
			Status: &accesscontextmanager.ServicePerimeterConfig{
				RestrictedServices: []string{"storage.googleapis.com"}, AccessLevels: []string{level},
			},
		}).Context(ctx).Do),
	)
}

// acmWant is what acmCreate wrote, as acmRead reports it.
func acmWant() servetest.Observed {
	return servetest.Observed{
		"level.basic.combiningFunction":            `"OR"`,
		"level.basic.conditions.0.ipSubnetworks.0": `"203.0.113.0/24"`,
		"level.basic.conditions.0.members.0":       `"user:rt@example.com"`,
		"level.basic.conditions.0.regions.0":       `"DE"`,
		"level.description":                        `"kept"`,
		"level.title":                              `"rt level"`,
		"perimeter.perimeterType":                  `"PERIMETER_TYPE_REGULAR"`,
		"perimeter.status.restrictedServices.0":    `"storage.googleapis.com"`,
		"perimeter.title":                          `"rt perimeter"`,
		"policy.parent":                            `"organizations/123456789012"`,
		"policy.title":                             `"rt policy"`,
	}
}

func acmRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", accesscontextmanager.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGet(got, "policy", svc.AccessPolicies.Get(r["policy"]).Context(ctx).Do)
	gcpGet(got, "level", svc.AccessPolicies.AccessLevels.Get(r["level"]).Context(ctx).Do)
	gcpGet(got, "perimeter", svc.AccessPolicies.ServicePerimeters.Get(r["perimeter"]).Context(ctx).Do)

	return got.result()
}

func certManagerCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", certificatemanager.NewService)
	if err != nil {
		return nil, err
	}

	loc := svc.Projects.Locations
	auth, cert := gcpGlobalLocation+"/dnsAuthorizations/rt-auth", gcpGlobalLocation+"/certificates/rt-cert"
	certMap := gcpGlobalLocation + "/certificateMaps/rt-map"

	ref := servetest.Ref{
		"auth": auth, "certificate": cert, "map": certMap, "entry": certMap + "/certificateMapEntries/rt-entry",
	}

	return ref, errors.Join(
		gcpDo(loc.DnsAuthorizations.Create(gcpGlobalLocation, &certificatemanager.DnsAuthorization{
			Domain: "rt.example.com", Description: "kept", Labels: map[string]string{"env": "prod"},
		}).DnsAuthorizationId("rt-auth").Context(ctx).Do),
		gcpDo(loc.Certificates.Create(gcpGlobalLocation, &certificatemanager.Certificate{
			Description: "managed leaf", Scope: "EDGE_CACHE", Labels: map[string]string{"tier": "edge"},
			Managed: &certificatemanager.ManagedCertificate{Domains: []string{"rt.example.com"}, DnsAuthorizations: []string{auth}},
		}).CertificateId("rt-cert").Context(ctx).Do),
		gcpDo(loc.CertificateMaps.Create(gcpGlobalLocation, &certificatemanager.CertificateMap{
			Description: "rt map", Labels: map[string]string{"app": "rt"},
		}).CertificateMapId("rt-map").Context(ctx).Do),
		gcpDo(loc.CertificateMaps.CertificateMapEntries.Create(certMap, &certificatemanager.CertificateMapEntry{
			Description: "rt entry", Hostname: "rt.example.com", Certificates: []string{cert}, Labels: map[string]string{"app": "rt"},
		}).CertificateMapEntryId("rt-entry").Context(ctx).Do),
	)
}

// certManagerWant is what certManagerCreate wrote, as certManagerRead reports
// it.
func certManagerWant() servetest.Observed {
	return servetest.Observed{
		"auth.description":                        `"kept"`,
		"auth.domain":                             `"rt.example.com"`,
		"auth.labels.env":                         `"prod"`,
		"certificate.description":                 `"managed leaf"`,
		"certificate.labels.tier":                 `"edge"`,
		"certificate.managed.dnsAuthorizations.0": `"projects/cloudemu-local/locations/global/dnsAuthorizations/rt-auth"`,
		"certificate.managed.domains.0":           `"rt.example.com"`,
		"certificate.scope":                       `"EDGE_CACHE"`,
		"entry.certificates.0":                    `"projects/cloudemu-local/locations/global/certificates/rt-cert"`,
		"entry.description":                       `"rt entry"`,
		"entry.hostname":                          `"rt.example.com"`,
		"entry.labels.app":                        `"rt"`,
		"map.description":                         `"rt map"`,
		"map.labels.app":                          `"rt"`,
	}
}

func certManagerRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", certificatemanager.NewService)
	if err != nil {
		return nil, err
	}

	got, loc := newGCPReads(), svc.Projects.Locations
	gcpGet(got, "auth", loc.DnsAuthorizations.Get(r["auth"]).Context(ctx).Do)
	gcpGet(got, "certificate", loc.Certificates.Get(r["certificate"]).Context(ctx).Do)
	gcpGet(got, "map", loc.CertificateMaps.Get(r["map"]).Context(ctx).Do)
	gcpGet(got, "entry", loc.CertificateMaps.CertificateMapEntries.Get(r["entry"]).Context(ctx).Do)

	return got.result()
}

func cloudidsCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", ids.NewService)
	if err != nil {
		return nil, err
	}

	zone := gcpProjectName + "/locations/" + gcpZone

	return servetest.Ref{"endpoint": zone + "/endpoints/rt-ids"},
		gcpDo(svc.Projects.Locations.Endpoints.Create(zone, &ids.Endpoint{
			Network: "default", Severity: "MEDIUM", Description: "kept", Labels: map[string]string{"env": "prod"},
			TrafficLogs: true, ThreatExceptions: []string{"30001"},
		}).EndpointId("rt-ids").Context(ctx).Do)
}

// cloudidsWant is what cloudidsCreate wrote, as cloudidsRead reports it.
func cloudidsWant() servetest.Observed {
	return servetest.Observed{
		"endpoint.description":        `"kept"`,
		"endpoint.labels.env":         `"prod"`,
		"endpoint.name":               `"projects/cloudemu-local/locations/us-central1-a/endpoints/rt-ids"`,
		"endpoint.network":            `"default"`,
		"endpoint.severity":           `"MEDIUM"`,
		"endpoint.threatExceptions.0": `"30001"`,
		"endpoint.trafficLogs":        "true",
	}
}

func cloudidsRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", ids.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGet(got, "endpoint", svc.Projects.Locations.Endpoints.Get(r["endpoint"]).Context(ctx).Do)

	return got.result()
}

func iamCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", iam.NewService)
	if err != nil {
		return nil, err
	}

	accounts := svc.Projects.ServiceAccounts

	sa, err := accounts.Create(gcpProjectName, &iam.CreateServiceAccountRequest{
		AccountId: "rt-account", ServiceAccount: &iam.ServiceAccount{DisplayName: "rt account", Description: "kept"},
	}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	kept, err := accounts.Keys.Create(sa.Name, &iam.CreateServiceAccountKeyRequest{}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	disabled, err := accounts.Keys.Create(sa.Name, &iam.CreateServiceAccountKeyRequest{}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	ref := servetest.Ref{
		"account": sa.Name, "key": kept.Name, "disabledKey": disabled.Name, "role": gcpProjectName + "/roles/rtRole",
	}

	return ref, errors.Join(
		gcpDo(accounts.Keys.Disable(disabled.Name, &iam.DisableServiceAccountKeyRequest{}).Context(ctx).Do),
		gcpDo(svc.Projects.Roles.Create(gcpProjectName, &iam.CreateRoleRequest{
			RoleId: "rtRole", Role: &iam.Role{
				Title: "RT role", Description: "kept", Stage: "BETA",
				IncludedPermissions: []string{"storage.buckets.get", "storage.objects.list"},
			},
		}).Context(ctx).Do),
	)
}

// iamWant is what iamCreate wrote, as iamRead reports it.
func iamWant() servetest.Observed {
	return servetest.Observed{
		"account.description":        `"kept"`,
		"account.displayName":        `"rt account"`,
		"account.email":              `"rt-account@cloudemu-local.iam.gserviceaccount.com"`,
		"disabledKey.disabled":       "true",
		"key.keyAlgorithm":           `"KEY_ALG_RSA_2048"`,
		"role.description":           `"kept"`,
		"role.includedPermissions.0": `"storage.buckets.get"`,
		"role.includedPermissions.1": `"storage.objects.list"`,
		"role.stage":                 `"BETA"`,
		"role.title":                 `"RT role"`,
	}
}

// iamRead also reads each key's public key, so a restore that makes a new key
// pair under the old id fails the row.
func iamRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", iam.NewService)
	if err != nil {
		return nil, err
	}

	got, accounts := newGCPReads(), svc.Projects.ServiceAccounts
	gcpGet(got, "account", accounts.Get(r["account"]).Context(ctx).Do)
	gcpGet(got, "key", accounts.Keys.Get(r["key"]).PublicKeyType("TYPE_X509_PEM_FILE").Context(ctx).Do)
	gcpGet(got, "disabledKey", accounts.Keys.Get(r["disabledKey"]).PublicKeyType("TYPE_X509_PEM_FILE").Context(ctx).Do)
	gcpGet(got, "role", svc.Projects.Roles.Get(r["role"]).Context(ctx).Do)

	return got.result()
}

const (
	kmsPlaintext = "a2VwdCBhY3Jvc3M="
	kmsAAD       = "cnQ="
)

// kmsCreate encrypts with version 1 and then makes version 2 the primary, so
// kmsRead decrypts with a version that is no longer the primary.
func kmsCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", cloudkms.NewService)
	if err != nil {
		return nil, err
	}

	ring := gcpLocation + "/keyRings/rt-ring"
	key, keys := ring+"/cryptoKeys/rt-key", svc.Projects.Locations.KeyRings.CryptoKeys

	if err := errors.Join(
		gcpDo(svc.Projects.Locations.KeyRings.Create(gcpLocation, &cloudkms.KeyRing{}).KeyRingId("rt-ring").Context(ctx).Do),
		gcpDo(keys.Create(ring, &cloudkms.CryptoKey{
			Purpose: "ENCRYPT_DECRYPT", Labels: map[string]string{"env": "prod"}, DestroyScheduledDuration: "172800s",
			VersionTemplate: &cloudkms.CryptoKeyVersionTemplate{Algorithm: "GOOGLE_SYMMETRIC_ENCRYPTION", ProtectionLevel: "HSM"},
		}).CryptoKeyId("rt-key").Context(ctx).Do),
	); err != nil {
		return nil, err
	}

	enc, err := keys.Encrypt(key, &cloudkms.EncryptRequest{
		Plaintext: kmsPlaintext, AdditionalAuthenticatedData: kmsAAD,
	}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"ring": ring, "key": key, "ciphertext": enc.Ciphertext}, errors.Join(
		gcpDo(keys.CryptoKeyVersions.Create(key, &cloudkms.CryptoKeyVersion{}).Context(ctx).Do),
		gcpDo(keys.UpdatePrimaryVersion(key, &cloudkms.UpdateCryptoKeyPrimaryVersionRequest{CryptoKeyVersionId: "2"}).Context(ctx).Do),
	)
}

// kmsWant is what kmsCreate wrote, as kmsRead reports it.
func kmsWant() servetest.Observed {
	return servetest.Observed{
		"decrypted.plaintext":                 `"a2VwdCBhY3Jvc3M="`,
		"key.destroyScheduledDuration":        `"172800s"`,
		"key.labels.env":                      `"prod"`,
		"key.primary.name":                    `"` + gcpLocation + `/keyRings/rt-ring/cryptoKeys/rt-key/cryptoKeyVersions/2"`,
		"key.purpose":                         `"ENCRYPT_DECRYPT"`,
		"key.versionTemplate.protectionLevel": `"HSM"`,
		"ring.name":                           `"projects/cloudemu-local/locations/us-central1/keyRings/rt-ring"`,
		"version1.state":                      `"ENABLED"`,
	}
}

func kmsRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", cloudkms.NewService)
	if err != nil {
		return nil, err
	}

	got, rings := newGCPReads(), svc.Projects.Locations.KeyRings
	gcpGet(got, "ring", rings.Get(r["ring"]).Context(ctx).Do)
	gcpGet(got, "key", rings.CryptoKeys.Get(r["key"]).Context(ctx).Do)
	gcpGet(got, "version1", rings.CryptoKeys.CryptoKeyVersions.Get(r["key"]+"/cryptoKeyVersions/1").Context(ctx).Do)
	gcpGet(got, "decrypted", rings.CryptoKeys.Decrypt(r["key"], &cloudkms.DecryptRequest{
		Ciphertext: r["ciphertext"], AdditionalAuthenticatedData: kmsAAD,
	}).Context(ctx).Do)

	return got.result()
}

func lbCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/compute/v1/", compute.NewService)
	if err != nil {
		return nil, err
	}

	const global = gcpProjectName + "/global/"

	return servetest.Ref{}, errors.Join(
		gcpDo(svc.HealthChecks.Insert(gcpProject, &compute.HealthCheck{
			Name: "rt-hc", Type: "HTTP", Description: "kept", CheckIntervalSec: 7, TimeoutSec: 3, UnhealthyThreshold: 4,
			HttpHealthCheck: &compute.HTTPHealthCheck{Port: 8080, RequestPath: "/healthz"},
		}).Context(ctx).Do),
		gcpDo(svc.BackendServices.Insert(gcpProject, &compute.BackendService{
			Name: "rt-bs", Description: "kept", Protocol: "HTTP", PortName: "web", TimeoutSec: 45, SessionAffinity: "CLIENT_IP",
			LoadBalancingScheme: "EXTERNAL_MANAGED", HealthChecks: []string{global + "healthChecks/rt-hc"}, EnableCDN: true,
			ConnectionDraining: &compute.ConnectionDraining{DrainingTimeoutSec: 90},
			CdnPolicy:          &compute.BackendServiceCdnPolicy{CacheMode: "CACHE_ALL_STATIC", DefaultTtl: 1800, ClientTtl: 900, MaxTtl: 3600},
		}).Context(ctx).Do),
		gcpDo(svc.BackendServices.AddSignedUrlKey(gcpProject, "rt-bs", &compute.SignedUrlKey{
			KeyName: "rt-url-key", KeyValue: "nZtRohdNF9m3cKM24IcK4w==",
		}).Context(ctx).Do),
		gcpDo(svc.UrlMaps.Insert(gcpProject, &compute.UrlMap{
			Name: "rt-map", DefaultService: global + "backendServices/rt-bs",
			HostRules: []*compute.HostRule{{Hosts: []string{"rt.example.com"}, PathMatcher: "all"}},
			PathMatchers: []*compute.PathMatcher{{
				Name: "all", DefaultService: global + "backendServices/rt-bs",
				PathRules: []*compute.PathRule{{Paths: []string{"/static/*"}, Service: global + "backendServices/rt-bs"}},
			}},
		}).Context(ctx).Do),
		gcpDo(svc.TargetHttpProxies.Insert(gcpProject, &compute.TargetHttpProxy{
			Name: "rt-proxy", UrlMap: global + "urlMaps/rt-map",
		}).Context(ctx).Do),
		gcpDo(svc.GlobalForwardingRules.Insert(gcpProject, &compute.ForwardingRule{
			Name: "rt-rule", Description: "kept", Target: global + "targetHttpProxies/rt-proxy", PortRange: "8080-8080",
			IPProtocol: "TCP", LoadBalancingScheme: "EXTERNAL_MANAGED", Labels: map[string]string{"env": "prod"},
		}).Context(ctx).Do),
	)
}

// lbWant is what lbCreate wrote, as lbRead reports it.
func lbWant() servetest.Observed {
	return servetest.Observed{
		"backendService.cdnPolicy.cacheMode":                   `"CACHE_ALL_STATIC"`,
		"backendService.cdnPolicy.defaultTtl":                  "1800",
		"backendService.cdnPolicy.signedUrlKeyNames.0":         `"rt-url-key"`,
		"backendService.connectionDraining.drainingTimeoutSec": "90",
		"backendService.description":                           `"kept"`,
		"backendService.enableCDN":                             "true",
		"backendService.loadBalancingScheme":                   `"EXTERNAL_MANAGED"`,
		"backendService.sessionAffinity":                       `"CLIENT_IP"`,
		"backendService.timeoutSec":                            "45",
		"forwardingRule.description":                           `"kept"`,
		"forwardingRule.labels.env":                            `"prod"`,
		"forwardingRule.portRange":                             `"8080-8080"`,
		"healthCheck.checkIntervalSec":                         "7",
		"healthCheck.httpHealthCheck.requestPath":              `"/healthz"`,
		"healthCheck.unhealthyThreshold":                       "4",
		"proxy.name":                                           `"rt-proxy"`,
		"urlMap.hostRules.0.hosts.0":                           `"rt.example.com"`,
		"urlMap.pathMatchers.0.pathRules.0.paths.0":            `"/static/*"`,
	}
}

func lbRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/compute/v1/", compute.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGet(got, "healthCheck", svc.HealthChecks.Get(gcpProject, "rt-hc").Context(ctx).Do)
	gcpGet(got, "backendService", svc.BackendServices.Get(gcpProject, "rt-bs").Context(ctx).Do)
	gcpGet(got, "urlMap", svc.UrlMaps.Get(gcpProject, "rt-map").Context(ctx).Do)
	gcpGet(got, "proxy", svc.TargetHttpProxies.Get(gcpProject, "rt-proxy").Context(ctx).Do)
	gcpGet(got, "forwardingRule", svc.GlobalForwardingRules.Get(gcpProject, "rt-rule").Context(ctx).Do)

	return got.result()
}

func nccCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", networkconnectivity.NewService)
	if err != nil {
		return nil, err
	}

	hub, loc := gcpGlobalLocation+"/hubs/rt-hub", svc.Projects.Locations

	return servetest.Ref{"hub": hub, "spoke": gcpGlobalLocation + "/spokes/rt-spoke"}, errors.Join(
		gcpDo(loc.Global.Hubs.Create(gcpGlobalLocation, &networkconnectivity.Hub{
			Description: "kept", Labels: map[string]string{"env": "prod"}, ExportPsc: true,
		}).HubId("rt-hub").Context(ctx).Do),
		gcpDo(loc.Spokes.Create(gcpGlobalLocation, &networkconnectivity.Spoke{
			Hub: hub, Description: "vpc spoke", Labels: map[string]string{"team": "net"},
			LinkedVpcNetwork: &networkconnectivity.LinkedVpcNetwork{
				Uri: gcpProjectName + "/global/networks/default", ExcludeExportRanges: []string{"10.91.0.0/24"},
			},
		}).SpokeId("rt-spoke").Context(ctx).Do),
	)
}

// nccWant is what nccCreate wrote, as nccRead reports it.
func nccWant() servetest.Observed {
	return servetest.Observed{
		"hub.description":   `"kept"`,
		"hub.exportPsc":     "true",
		"hub.labels.env":    `"prod"`,
		"spoke.description": `"vpc spoke"`,
		"spoke.hub":         `"projects/cloudemu-local/locations/global/hubs/rt-hub"`,
		"spoke.labels.team": `"net"`,
		"spoke.linkedVpcNetwork.excludeExportRanges.0": `"10.91.0.0/24"`,
	}
}

func nccRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", networkconnectivity.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGet(got, "hub", svc.Projects.Locations.Global.Hubs.Get(r["hub"]).Context(ctx).Do)
	gcpGet(got, "spoke", svc.Projects.Locations.Spokes.Get(r["spoke"]).Context(ctx).Do)

	return got.result()
}

func privatecaCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", privateca.NewService)
	if err != nil {
		return nil, err
	}

	pool, pools := gcpLocation+"/caPools/rt-pool", svc.Projects.Locations.CaPools
	authority := pool + "/certificateAuthorities/rt-root"
	subject := &privateca.SubjectConfig{Subject: &privateca.Subject{CommonName: "rt root", Organization: "rt"}}

	return servetest.Ref{"pool": pool, "authority": authority, "certificate": pool + "/certificates/rt-leaf"}, errors.Join(
		gcpDo(pools.Create(gcpLocation, &privateca.CaPool{
			Tier: "ENTERPRISE", Labels: map[string]string{"env": "prod"},
			PublishingOptions: &privateca.PublishingOptions{PublishCaCert: true, PublishCrl: true},
			IssuancePolicy:    &privateca.IssuancePolicy{MaximumLifetime: "2592000s"},
		}).CaPoolId("rt-pool").Context(ctx).Do),
		gcpDo(pools.CertificateAuthorities.Create(pool, &privateca.CertificateAuthority{
			Type: "SELF_SIGNED", Lifetime: "315360000s", Labels: map[string]string{"role": "root"},
			KeySpec: &privateca.KeyVersionSpec{Algorithm: "EC_P256_SHA256"},
			Config: &privateca.CertificateConfig{SubjectConfig: subject, X509Config: &privateca.X509Parameters{
				CaOptions: &privateca.CaOptions{IsCa: true},
				KeyUsage:  &privateca.KeyUsage{BaseKeyUsage: &privateca.KeyUsageOptions{CertSign: true, CrlSign: true}},
			}},
		}).CertificateAuthorityId("rt-root").Context(ctx).Do),
		gcpDo(pools.CertificateAuthorities.Enable(authority, &privateca.EnableCertificateAuthorityRequest{}).Context(ctx).Do),
		gcpDo(pools.Certificates.Create(pool, &privateca.Certificate{
			Lifetime: "86400s", Labels: map[string]string{"use": "leaf"},
		}).CertificateId("rt-leaf").Context(ctx).Do),
	)
}

// privatecaWant is what privatecaCreate wrote, as privatecaRead reports it.
func privatecaWant() servetest.Observed {
	return servetest.Observed{
		"authority.config.subjectConfig.subject.commonName": `"rt root"`,
		"authority.keySpec.algorithm":                       `"EC_P256_SHA256"`,
		"authority.labels.role":                             `"root"`,
		"authority.lifetime":                                `"315360000s"`,
		"authority.state":                                   `"ENABLED"`,
		"authority.type":                                    `"SELF_SIGNED"`,
		"certificate.labels.use":                            `"leaf"`,
		"certificate.lifetime":                              `"86400s"`,
		"pool.issuancePolicy.maximumLifetime":               `"2592000s"`,
		"pool.labels.env":                                   `"prod"`,
		"pool.publishingOptions.publishCrl":                 "true",
		"pool.tier":                                         `"ENTERPRISE"`,
	}
}

func privatecaRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", privateca.NewService)
	if err != nil {
		return nil, err
	}

	got, pools := newGCPReads(), svc.Projects.Locations.CaPools
	gcpGet(got, "pool", pools.Get(r["pool"]).Context(ctx).Do)
	gcpGet(got, "authority", pools.CertificateAuthorities.Get(r["authority"]).Context(ctx).Do)
	gcpGet(got, "certificate", pools.Certificates.Get(r["certificate"]).Context(ctx).Do)

	return got.result()
}

func projectPolicyCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", crm.NewService)
	if err != nil {
		return nil, err
	}

	// Without auditConfigs in the mask, IAM keeps the stored ones.
	return servetest.Ref{"project": gcpProjectName},
		gcpDo(svc.Projects.SetIamPolicy(gcpProjectName, &crm.SetIamPolicyRequest{UpdateMask: "bindings,etag,auditConfigs", Policy: &crm.Policy{
			Version: 3,
			Bindings: []*crm.Binding{
				{Role: "roles/viewer", Members: []string{"user:viewer@example.com"}},
				{Role: "roles/storage.admin", Members: []string{"group:ops@example.com"}, Condition: &crm.Expr{
					Title: "until 2030", Description: "kept", Expression: `request.time < timestamp("2030-01-01T00:00:00Z")`,
				}},
			},
			AuditConfigs: []*crm.AuditConfig{{
				Service:         "storage.googleapis.com",
				AuditLogConfigs: []*crm.AuditLogConfig{{LogType: "DATA_READ", ExemptedMembers: []string{"user:viewer@example.com"}}},
			}},
		}}).Context(ctx).Do)
}

// projectPolicyWant is what projectPolicyCreate wrote, as projectPolicyRead
// reports it.
func projectPolicyWant() servetest.Observed {
	return servetest.Observed{
		"policy.auditConfigs.0.auditLogConfigs.0.exemptedMembers.0": `"user:viewer@example.com"`,
		"policy.auditConfigs.0.auditLogConfigs.0.logType":           `"DATA_READ"`,
		"policy.auditConfigs.0.service":                             `"storage.googleapis.com"`,
		"policy.bindings.0.members.0":                               `"user:viewer@example.com"`,
		"policy.bindings.1.condition.description":                   `"kept"`,
		"policy.bindings.1.condition.title":                         `"until 2030"`,
		"policy.bindings.1.role":                                    `"roles/storage.admin"`,
		"policy.version":                                            "3",
	}
}

func projectPolicyRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", crm.NewService)
	if err != nil {
		return nil, err
	}

	got := newGCPReads()
	gcpGetSet(got, "policy", svc.Projects.GetIamPolicy(r["project"], &crm.GetIamPolicyRequest{
		Options: &crm.GetPolicyOptions{RequestedPolicyVersion: 3},
	}).Context(ctx).Do, func(p *crm.Policy) bool { return len(p.Bindings) > 0 })

	return got.result()
}

func secretCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", secretmanager.NewService)
	if err != nil {
		return nil, err
	}

	secret, secrets := gcpProjectName+"/secrets/rt-secret", svc.Projects.Secrets

	return servetest.Ref{"secret": secret}, errors.Join(
		gcpDo(secrets.Create(gcpProjectName, &secretmanager.Secret{
			Labels: map[string]string{"env": "prod"}, Annotations: map[string]string{"owner": "rt"}, VersionDestroyTtl: "172800s",
			Replication: &secretmanager.Replication{UserManaged: &secretmanager.UserManaged{
				Replicas: []*secretmanager.Replica{{Location: gcpRegion}, {Location: "us-east1"}},
			}},
		}).SecretId("rt-secret").Context(ctx).Do),
		gcpDo(secrets.AddVersion(secret, &secretmanager.AddSecretVersionRequest{
			Payload: &secretmanager.SecretPayload{Data: "b2xk"},
		}).Context(ctx).Do),
		gcpDo(secrets.AddVersion(secret, &secretmanager.AddSecretVersionRequest{
			Payload: &secretmanager.SecretPayload{Data: "a2VwdA=="},
		}).Context(ctx).Do),
		gcpDo(secrets.Versions.Disable(secret+"/versions/1", &secretmanager.DisableSecretVersionRequest{}).Context(ctx).Do),
		gcpDo(secrets.Patch(secret, &secretmanager.Secret{
			VersionAliases: map[string]string{"current": "2"},
		}).UpdateMask("versionAliases").Context(ctx).Do),
		gcpDo(secrets.SetIamPolicy(secret, &secretmanager.SetIamPolicyRequest{Policy: &secretmanager.Policy{
			Bindings: []*secretmanager.Binding{{Role: "roles/secretmanager.secretAccessor", Members: []string{"user:rt@example.com"}}},
		}}).Context(ctx).Do),
	)
}

// secretWant is what secretCreate wrote, as secretRead reports it.
func secretWant() servetest.Observed {
	return servetest.Observed{
		"payload.name":                                       `"projects/cloudemu-local/secrets/rt-secret/versions/2"`,
		"payload.payload.data":                               `"a2VwdA=="`,
		"policy.bindings.0.members.0":                        `"user:rt@example.com"`,
		"secret.annotations.owner":                           `"rt"`,
		"secret.labels.env":                                  `"prod"`,
		"secret.replication.userManaged.replicas.1.location": `"us-east1"`,
		"secret.versionAliases.current":                      `"2"`,
		"secret.versionDestroyTtl":                           `"172800s"`,
		"version1.state":                                     `"DISABLED"`,
	}
}

func secretRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", secretmanager.NewService)
	if err != nil {
		return nil, err
	}

	got, secrets := newGCPReads(), svc.Projects.Secrets
	gcpGet(got, "secret", secrets.Get(r["secret"]).Context(ctx).Do)
	gcpGet(got, "version1", secrets.Versions.Get(r["secret"]+"/versions/1").Context(ctx).Do)
	gcpGet(got, "payload", secrets.Versions.Access(r["secret"]+"/versions/latest").Context(ctx).Do)
	gcpGet(got, "policy", secrets.GetIamPolicy(r["secret"]).Context(ctx).Do)

	return got.result()
}

func servicedirectoryCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := gcpSetup(ctx, e, "/", servicedirectory.NewService)
	if err != nil {
		return nil, err
	}

	namespace, namespaces := gcpLocation+"/namespaces/rt-ns", svc.Projects.Locations.Namespaces
	service := namespace + "/services/rt-svc"

	return servetest.Ref{"namespace": namespace, "service": service, "endpoint": service + "/endpoints/rt-ep"}, errors.Join(
		gcpDo(namespaces.Create(gcpLocation, &servicedirectory.Namespace{
			Labels: map[string]string{"env": "prod"},
		}).NamespaceId("rt-ns").Context(ctx).Do),
		gcpDo(namespaces.Services.Create(namespace, &servicedirectory.Service{
			Annotations: map[string]string{"team": "core"},
		}).ServiceId("rt-svc").Context(ctx).Do),
		gcpDo(namespaces.Services.Endpoints.Create(service, &servicedirectory.Endpoint{
			Address: "10.92.0.7", Port: 8443, Annotations: map[string]string{"proto": "grpc"},
			Network: "projects/123456789012/locations/global/networks/default",
		}).EndpointId("rt-ep").Context(ctx).Do),
	)
}

// servicedirectoryWant is what servicedirectoryCreate wrote, as
// servicedirectoryRead reports it.
func servicedirectoryWant() servetest.Observed {
	return servetest.Observed{
		"endpoint.address":           `"10.92.0.7"`,
		"endpoint.annotations.proto": `"grpc"`,
		"endpoint.network":           `"projects/123456789012/locations/global/networks/default"`,
		"endpoint.port":              "8443",
		"namespace.labels.env":       `"prod"`,
		"service.annotations.team":   `"core"`,
	}
}

func servicedirectoryRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := gcpClient(ctx, e.Inst, "/", servicedirectory.NewService)
	if err != nil {
		return nil, err
	}

	got, namespaces := newGCPReads(), svc.Projects.Locations.Namespaces
	gcpGet(got, "namespace", namespaces.Get(r["namespace"]).Context(ctx).Do)
	gcpGet(got, "service", namespaces.Services.Get(r["service"]).Context(ctx).Do)
	gcpGet(got, "endpoint", namespaces.Services.Endpoints.Get(r["endpoint"]).Context(ctx).Do)

	return got.result()
}
