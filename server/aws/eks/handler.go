// Package eks implements the AWS EKS REST/JSON control-plane API as a
// server.Handler. Point the real aws-sdk-go-v2/service/eks client at a
// Server registered with this handler and CreateCluster, CreateNodegroup,
// CreateFargateProfile, CreateAddon, and their friends work against an
// in-memory EKS driver.
//
// Wave 1 covers control-plane resources only; the Kubernetes data plane
// (Pods, Deployments, Services, …) is out of scope and is deferred to
// Wave 2. Until Wave 2 ships, the cluster Endpoint field returns a
// placeholder URL and the CertificateAuthority field returns a stub PEM,
// so kubeconfig generation works syntactically without a real apiserver.
//
// EKS uses REST/JSON (not the AWS query protocol). URL paths follow the
// shape the SDK emits, e.g. POST /clusters, POST
// /clusters/{name}/node-groups, POST /clusters/{name}/addons/{addon}/update.
// The handler's Matches predicate is rooted at /clusters, /tags/ and a few
// exact top-level GET paths so it does not shadow the catch-all S3 handler
// that may be registered alongside.
package eks

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	eksdriver "github.com/stackshy/cloudemu/v2/providers/aws/eks/driver"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/awsidentity"
)

const (
	contentTypeJSON = "application/json"
	maxBodyBytes    = 5 << 20

	pathPrefix = "/clusters"

	// tagsPrefix is the EKS tagging API root: /tags/{resourceArn}.
	tagsPrefix = "/tags/"

	// Top-level GET paths outside /clusters.
	pathAccessPolicies = "/access-policies"
	pathAddonVersions  = "/addons/supported-versions"
	pathAddonSchemas   = "/addons/configuration-schemas"

	// segNodeGroups, segFargateProfiles, segAddons are the EKS sub-resource
	// path segments. Real SDK kebab-cases them (note "node-groups" with a
	// hyphen; the JSON body field is camelCase "nodegroupName").
	segNodeGroups      = "node-groups"
	segFargateProfiles = "fargate-profiles"
	segAddons          = "addons"
	segUpdates         = "updates"
	segUpdateConfig    = "update-config"
	segUpdateVersion   = "update-version"
	segUpdate          = "update"
	segAccessEntries   = "access-entries"
	segAccessPolicies  = "access-policies"
)

// Path-segment counts the dispatcher branches on. Naming each one keeps the
// switch inside ServeHTTP free of magic numbers.
const (
	pathSegsCluster            = 1 // /clusters/{name}
	pathSegsClusterSubresource = 2 // /clusters/{name}/{action}
	pathSegsChildResource      = 3 // /clusters/{name}/{kind}/{child}
	pathSegsChildAction        = 4 // /clusters/{name}/{kind}/{child}/{action}
	pathSegsPolicyAssociation  = 5 // /clusters/{name}/access-entries/{arn}/access-policies/{policyArn}
)

// Handler serves AWS EKS REST/JSON requests against an EKS driver.
type Handler struct {
	eks eksdriver.EKS
	// identities, when set, resolves the cluster creator the way STS
	// GetCallerIdentity reports the caller.
	identities *awsidentity.Resolver
}

// New returns an EKS handler backed by the supplied driver.
func New(eks eksdriver.EKS) *Handler {
	return &Handler{eks: eks}
}

// SetIdentities wires the resolver CreateCluster uses to find the creator.
// Without one the creator comes from the verified principal or the access
// key alone, so sessions STS minted are not recognized.
func (h *Handler) SetIdentities(r *awsidentity.Resolver) { h.identities = r }

// Matches claims requests rooted at /clusters or /tags/, plus the exact
// GET paths for ListAccessPolicies, DescribeAddonVersions and
// DescribeAddonConfiguration. It rejects anything else so the catch-all S3
// handler can serve unrelated REST URLs without interference.
func (*Handler) Matches(r *http.Request) bool {
	return claimsRequest(r)
}

// signingName is the SigV4 signing name of the service.
const signingName = "eks"

// Routes declares the EKS REST API. EKS answers every /tags/ path no service
// before it claimed, so its tag route is a predicate the router tries in
// declared order, after theirs.
func (*Handler) Routes() []server.Route {
	return []server.Route{
		{Service: signingName, Match: server.Match{Template: pathPrefix + "/**"}, Owns: claimsRequest},
		{Service: signingName, Match: server.Match{Template: pathAccessPolicies, Methods: []string{http.MethodGet}}, Owns: claimsRequest},
		{Service: signingName, Match: server.Match{Template: pathAddonVersions, Methods: []string{http.MethodGet}}, Owns: claimsRequest},
		{Service: signingName, Match: server.Match{Template: pathAddonSchemas, Methods: []string{http.MethodGet}}, Owns: claimsRequest},
		{Service: signingName, Owns: claimsRequest},
	}
}

// claimsRequest reports whether r is a request this handler serves.
func claimsRequest(r *http.Request) bool {
	p := r.URL.Path

	switch p {
	case pathPrefix:
		return true
	case pathAccessPolicies, pathAddonVersions, pathAddonSchemas:
		return r.Method == http.MethodGet
	}

	return strings.HasPrefix(p, pathPrefix+"/") || strings.HasPrefix(p, tagsPrefix)
}

// ServeHTTP routes EKS requests by URL shape.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case pathAccessPolicies:
		h.listAccessPolicies(w, r)
		return
	case pathAddonVersions:
		h.describeAddonVersions(w, r)
		return
	case pathAddonSchemas:
		h.describeAddonConfiguration(w, r)
		return
	}

	if strings.HasPrefix(r.URL.Path, tagsPrefix) {
		h.serveTags(w, r, strings.TrimPrefix(r.URL.Path, tagsPrefix))
		return
	}

	parts, ok := splitPath(r.URL.EscapedPath())
	if !ok {
		writeError(w, http.StatusBadRequest, "InvalidParameterException", "malformed path: "+r.URL.Path)
		return
	}

	h.serveClusterPath(w, r, parts)
}

// serveClusterPath dispatches /clusters/... by segment count.
func (h *Handler) serveClusterPath(w http.ResponseWriter, r *http.Request, parts []string) {
	switch len(parts) {
	case 0:
		// /clusters: collection.
		h.serveClustersCollection(w, r)

	case pathSegsCluster:
		// /clusters/{name}: cluster resource.
		h.serveCluster(w, r, parts[0])

	case pathSegsClusterSubresource:
		// /clusters/{name}/{action}: cluster sub-resource.
		h.serveClusterSubresource(w, r, parts[0], parts[1])

	case pathSegsChildResource:
		// /clusters/{name}/{kind}/{child}: child resource.
		h.serveChildResource(w, r, parts[0], parts[1], parts[2])

	case pathSegsChildAction:
		// /clusters/{name}/{kind}/{child}/{action}: child action.
		h.serveChildAction(w, r, parts[0], parts[1], parts[2], parts[3])

	case pathSegsPolicyAssociation:
		if parts[1] != segAccessEntries || parts[3] != segAccessPolicies {
			writeError(w, http.StatusNotFound, "ResourceNotFoundException", "unsupported path: "+r.URL.Path)
			return
		}

		h.disassociateAccessPolicy(w, r, parts[0], parts[2], parts[4])

	default:
		writeError(w, http.StatusNotFound, "ResourceNotFoundException", "unsupported path: "+r.URL.Path)
	}
}

func (h *Handler) serveClustersCollection(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		h.createCluster(w, r)
	case http.MethodGet:
		h.listClusters(w, r)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveCluster(w http.ResponseWriter, r *http.Request, name string) {
	switch r.Method {
	case http.MethodGet:
		h.describeCluster(w, r, name)
	case http.MethodDelete:
		h.deleteCluster(w, r, name)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveClusterSubresource(w http.ResponseWriter, r *http.Request, name, action string) {
	switch action {
	case segUpdateConfig:
		if r.Method != http.MethodPost {
			methodNotAllowed(w)

			return
		}

		h.updateClusterConfig(w, r, name)

	case segUpdates:
		// The SDK posts to /clusters/{n}/updates for UpdateClusterVersion and
		// GETs the same path for ListUpdates.
		switch r.Method {
		case http.MethodPost:
			h.updateClusterVersion(w, r, name)
		case http.MethodGet:
			h.listUpdates(w, r, name)
		default:
			methodNotAllowed(w)
		}

	case segNodeGroups:
		h.serveNodegroupsCollection(w, r, name)

	case segFargateProfiles:
		h.serveFargateCollection(w, r, name)

	case segAddons:
		h.serveAddonsCollection(w, r, name)

	case segAccessEntries:
		h.serveAccessEntriesCollection(w, r, name)

	default:
		writeError(w, http.StatusNotFound, "ResourceNotFoundException",
			"unknown cluster sub-resource: "+action)
	}
}

func (h *Handler) serveNodegroupsCollection(w http.ResponseWriter, r *http.Request, name string) {
	switch r.Method {
	case http.MethodPost:
		h.createNodegroup(w, r, name)
	case http.MethodGet:
		h.listNodegroups(w, r, name)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveFargateCollection(w http.ResponseWriter, r *http.Request, name string) {
	switch r.Method {
	case http.MethodPost:
		h.createFargateProfile(w, r, name)
	case http.MethodGet:
		h.listFargateProfiles(w, r, name)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveAddonsCollection(w http.ResponseWriter, r *http.Request, name string) {
	switch r.Method {
	case http.MethodPost:
		h.createAddon(w, r, name)
	case http.MethodGet:
		h.listAddons(w, r, name)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveChildResource(w http.ResponseWriter, r *http.Request, clusterName, kind, child string) {
	switch kind {
	case segNodeGroups:
		h.serveNodegroup(w, r, clusterName, child)
	case segFargateProfiles:
		h.serveFargateProfile(w, r, clusterName, child)
	case segAddons:
		h.serveAddon(w, r, clusterName, child)
	case segAccessEntries:
		h.serveAccessEntry(w, r, clusterName, child)
	case segUpdates:
		// /clusters/{name}/updates/{updateId}: DescribeUpdate.
		if r.Method != http.MethodGet {
			methodNotAllowed(w)

			return
		}

		h.describeUpdate(w, r, clusterName, child)
	default:
		writeError(w, http.StatusNotFound, "ResourceNotFoundException",
			"unknown child resource: "+kind)
	}
}

func (h *Handler) serveNodegroup(w http.ResponseWriter, r *http.Request, clusterName, ngName string) {
	switch r.Method {
	case http.MethodGet:
		h.describeNodegroup(w, r, clusterName, ngName)
	case http.MethodDelete:
		h.deleteNodegroup(w, r, clusterName, ngName)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveFargateProfile(w http.ResponseWriter, r *http.Request, clusterName, profileName string) {
	switch r.Method {
	case http.MethodGet:
		h.describeFargateProfile(w, r, clusterName, profileName)
	case http.MethodDelete:
		h.deleteFargateProfile(w, r, clusterName, profileName)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveAddon(w http.ResponseWriter, r *http.Request, clusterName, addonName string) {
	switch r.Method {
	case http.MethodGet:
		h.describeAddon(w, r, clusterName, addonName)
	case http.MethodDelete:
		h.deleteAddon(w, r, clusterName, addonName)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) serveChildAction(w http.ResponseWriter, r *http.Request, clusterName, kind, child, action string) {
	if kind == segAccessEntries && action == segAccessPolicies {
		h.serveEntryPolicies(w, r, clusterName, child)

		return
	}

	if r.Method != http.MethodPost {
		methodNotAllowed(w)

		return
	}

	switch {
	case kind == segNodeGroups && action == segUpdateConfig:
		h.updateNodegroupConfig(w, r, clusterName, child)
	case kind == segNodeGroups && action == segUpdateVersion:
		h.updateNodegroupVersion(w, r, clusterName, child)
	case kind == segAddons && action == segUpdate:
		h.updateAddon(w, r, clusterName, child)
	default:
		writeError(w, http.StatusNotFound, "ResourceNotFoundException",
			"unknown child action: "+kind+"/"+action)
	}
}

// splitPath strips the /clusters prefix from an escaped path and splits the
// rest. Each segment is percent-decoded after the split, so a principal ARN
// sent as role%2Fname stays one segment. The slice is empty for the bare
// /clusters URL. ok is false when a segment has a bad escape.
func splitPath(escaped string) (parts []string, ok bool) {
	rest := strings.TrimPrefix(escaped, pathPrefix)
	rest = strings.TrimPrefix(rest, "/")

	if rest == "" {
		return nil, true
	}

	parts = strings.Split(rest, "/")
	for i, seg := range parts {
		dec, err := url.PathUnescape(seg)
		if err != nil {
			return nil, false
		}

		parts[i] = dec
	}

	return parts, true
}

func methodNotAllowed(w http.ResponseWriter) {
	writeError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "InvalidParameterException", "invalid JSON: "+err.Error())

		return false
	}

	return true
}

// writeJSON encodes v as the JSON response body. Real EKS only ever returns
// 200 on success (errors go through writeError), so the status is fixed.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(v)
}

// IAMService returns the IAM service prefix of the operations this handler
// serves.
func (*Handler) IAMService() string { return signingName }
