package apigateway

import (
	"net/http"
	"strings"
)

// resourceKind describes the operations of one REST resource noun.
type resourceKind struct {
	// collection is the shape of the collection path ("" when it has none).
	collection string
	// item is the shape of one item.
	item string
	// noun and plural name the operations: CreateStage, GetStage, GetStages.
	noun, plural string
	// putItem makes PUT on the item a Put<noun> rather than an update.
	putItem bool
	// createOnItem makes POST on the item a Create<noun> (CreateResource).
	createOnItem bool
	// noCollectionCreate drops POST on the collection.
	noCollectionCreate bool
}

// resourceKinds lists every control-plane resource this handler routes. A
// shape replaces each id or name segment with "*".
//
//nolint:gochecknoglobals // static lookup table
var resourceKinds = []resourceKind{
	{collection: "/restapis", item: "/restapis/*", noun: "RestApi", plural: "RestApis", putItem: true},
	{collection: "/restapis/*/resources", item: "/restapis/*/resources/*", noun: "Resource", plural: "Resources",
		createOnItem: true, noCollectionCreate: true},
	{collection: "/restapis/*/deployments", item: "/restapis/*/deployments/*", noun: "Deployment", plural: "Deployments"},
	{collection: "/restapis/*/stages", item: "/restapis/*/stages/*", noun: "Stage", plural: "Stages"},
	{collection: "/restapis/*/authorizers", item: "/restapis/*/authorizers/*", noun: "Authorizer", plural: "Authorizers"},
	{collection: "/restapis/*/models", item: "/restapis/*/models/*", noun: "Model", plural: "Models"},
	{collection: "/restapis/*/requestvalidators", item: "/restapis/*/requestvalidators/*",
		noun: "RequestValidator", plural: "RequestValidators"},
	{collection: "/restapis/*/gatewayresponses", item: "/restapis/*/gatewayresponses/*",
		noun: "GatewayResponse", plural: "GatewayResponses", putItem: true, noCollectionCreate: true},
	{collection: "/restapis/*/documentation/parts", item: "/restapis/*/documentation/parts/*",
		noun: "DocumentationPart", plural: "DocumentationParts"},
	{collection: "/restapis/*/documentation/versions", item: "/restapis/*/documentation/versions/*",
		noun: "DocumentationVersion", plural: "DocumentationVersions"},
	{item: "/restapis/*/resources/*/methods/*", noun: "Method", putItem: true},
	{item: "/restapis/*/resources/*/methods/*/integration", noun: "Integration", putItem: true},
	{item: "/restapis/*/resources/*/methods/*/responses/*", noun: "MethodResponse", putItem: true},
	{item: "/restapis/*/resources/*/methods/*/integration/responses/*", noun: "IntegrationResponse", putItem: true},
	{collection: "/apikeys", item: "/apikeys/*", noun: "ApiKey", plural: "ApiKeys"},
	{collection: "/usageplans", item: "/usageplans/*", noun: "UsagePlan", plural: "UsagePlans"},
	{collection: "/domainnames", item: "/domainnames/*", noun: "DomainName", plural: "DomainNames"},
	{collection: "/vpclinks", item: "/vpclinks/*", noun: "VpcLink", plural: "VpcLinks"},
	{collection: "/clientcertificates", item: "/clientcertificates/*", noun: "ClientCertificate",
		plural: "ClientCertificates"},
}

// operationNames maps method plus request shape to the API Gateway operation.
//
//nolint:gochecknoglobals // static lookup table built once from resourceKinds
var operationNames = buildOperationNames()

func buildOperationNames() map[string]string {
	m := map[string]string{
		"GET /restapis/*/stages/*/exports/*": "GetExport",
		"POST /tags/*":                       "TagResource",
		"DELETE /tags/*":                     "UntagResource",
		"GET /tags/*":                        "GetTags",
		"GET /account":                       "GetAccount",
		"PATCH /account":                     "UpdateAccount",
	}

	for i := range resourceKinds {
		k := &resourceKinds[i]

		if k.collection != "" {
			m["GET "+k.collection] = "Get" + k.plural

			if !k.noCollectionCreate {
				m["POST "+k.collection] = "Create" + k.noun
			}
		}

		m["GET "+k.item] = "Get" + k.noun
		m["PATCH "+k.item] = "Update" + k.noun
		m["DELETE "+k.item] = "Delete" + k.noun

		if k.putItem {
			m["PUT "+k.item] = "Put" + k.noun
		}

		if k.createOnItem {
			m["POST "+k.item] = "Create" + k.noun
		}
	}

	return m
}

// literalSegments are the fixed path words below /restapis; every other
// segment is an id or name.
//
//nolint:gochecknoglobals // static lookup table
var literalSegments = map[string]bool{
	subResources: true, subDeployments: true, subStages: true, subDocs: true, subAuthorizers: true,
	subModels: true, subValidators: true, subGwResponses: true, subExports: true,
	"methods": true, "integration": true, "responses": true, "parts": true, "versions": true,
}

// OperationName returns the API Gateway control-plane operation of a request
// for CloudTrail, or "" for the data plane (an API invocation) and for paths
// that match no operation.
func (h *Handler) OperationName(r *http.Request) string {
	if isHostDataPlane(r) || isPathDataPlane(r) || h.isCustomDomain(r) {
		return ""
	}

	// A tag ARN carries slashes of its own, so it is not split into segments.
	if strings.HasPrefix(r.URL.Path, tagsPrefix) {
		return operationNames[r.Method+" /tags/*"]
	}

	p := strings.Trim(r.URL.Path, "/")
	if p == "" {
		return ""
	}

	segs := strings.Split(p, "/")

	var b strings.Builder

	b.WriteString(r.Method)
	b.WriteString(" ")

	for i, seg := range segs {
		b.WriteString("/")

		// The first segment is the API root (restapis, apikeys, ...); below
		// /restapis, only the known fixed words are kept.
		if i == 0 || literalSegments[seg] {
			b.WriteString(seg)
		} else {
			b.WriteString("*")
		}
	}

	return operationNames[b.String()]
}
