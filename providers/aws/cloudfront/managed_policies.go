package cloudfront

import (
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

// managedETag is the fixed ETag of every AWS managed policy.
const managedETag = "E23ZP02F085DFQ"

// managedModified is the fixed LastModifiedTime of every AWS managed policy.
//
//nolint:gochecknoglobals // constant timestamp
var managedModified = time.Date(2022, time.January, 1, 0, 0, 0, 0, time.UTC)

// Behavior values shared by the managed policy configs.
const (
	behaviorNone      = "none"
	behaviorAll       = "all"
	behaviorWhitelist = "whitelist"
)

// nameList renders a <tag><Quantity/><Items>...</Items></tag> list whose items
// are <item>name</item>, or "" for an empty list.
func nameList(tag, item string, names []string) string {
	if len(names) == 0 {
		return ""
	}

	var b strings.Builder

	b.WriteString("<" + tag + "><Quantity>" + strconv.Itoa(len(names)) + "</Quantity><Items>")

	for _, n := range names {
		b.WriteString("<" + item + ">" + n + "</" + item + ">")
	}

	b.WriteString("</Items></" + tag + ">")

	return b.String()
}

// behaviorBlock renders <tag><behaviorTag>behavior</behaviorTag>[<listTag>...]</tag>.
func behaviorBlock(tag, behaviorTag, behavior, listTag string, names []string) string {
	return "<" + tag + "><" + behaviorTag + ">" + behavior + "</" + behaviorTag + ">" +
		nameList(listTag, "Name", names) + "</" + tag + ">"
}

// managedCache is the shape of a managed cache policy.
type managedCache struct {
	id, name, comment string
	minTTL, defTTL    int
	maxTTL            int
	gzip, brotli      bool
	headers           []string
	cookies, queries  string
	queryNames        []string
}

func (c *managedCache) policy() driver.Policy {
	cfg := "<Comment>" + c.comment + "</Comment><DefaultTTL>" + strconv.Itoa(c.defTTL) + "</DefaultTTL><MaxTTL>" +
		strconv.Itoa(c.maxTTL) + "</MaxTTL><MinTTL>" + strconv.Itoa(c.minTTL) + "</MinTTL><Name>" + c.name + "</Name>" +
		"<ParametersInCacheKeyAndForwardedToOrigin>" +
		behaviorBlock("CookiesConfig", "CookieBehavior", c.cookies, "Cookies", nil) +
		"<EnableAcceptEncodingBrotli>" + strconv.FormatBool(c.brotli) + "</EnableAcceptEncodingBrotli>" +
		"<EnableAcceptEncodingGzip>" + strconv.FormatBool(c.gzip) + "</EnableAcceptEncodingGzip>" +
		cacheHeaders(c.headers) +
		behaviorBlock("QueryStringsConfig", "QueryStringBehavior", c.queries, "QueryStrings", c.queryNames) +
		"</ParametersInCacheKeyAndForwardedToOrigin>"

	return managedPolicy(driver.PolicyKindCache, c.id, c.name, c.comment, cfg)
}

func cacheHeaders(names []string) string {
	if len(names) == 0 {
		return behaviorBlock("HeadersConfig", "HeaderBehavior", behaviorNone, "Headers", nil)
	}

	return behaviorBlock("HeadersConfig", "HeaderBehavior", behaviorWhitelist, "Headers", names)
}

func managedPolicy(kind, id, name, comment, cfg string) driver.Policy {
	return driver.Policy{
		Kind: kind, ID: id, ETag: managedETag, Name: name, Comment: comment,
		ConfigXML: []byte(cfg), LastModifiedTime: managedModified, Managed: true,
	}
}

// Header names the managed policies repeat.
const (
	hdrViewerCountry = "CloudFront-Viewer-Country"
	hdrOriginCap     = "Origin"
	hdrHostCap       = "Host"
	hdrHost          = "host"
	hdrOrigin        = "origin"
	hdrACRHeaders    = "access-control-request-headers"
	hdrACRMethod     = "access-control-request-method"
	hdrUserAgent     = "user-agent"
)

// Managed cache policy TTLs.
const (
	ttlDay  = 86400
	ttlYear = 31536000
)

func managedCachePolicies() []driver.Policy {
	cs := []managedCache{
		{
			id: "2e54312d-136d-493c-8eb9-b001f22f67d2", name: "Managed-Amplify", comment: "Policy for Amplify origin",
			minTTL: 2, defTTL: 2, maxTTL: 600, gzip: true, brotli: true,
			headers: []string{"Authorization", hdrViewerCountry, hdrHostCap}, cookies: behaviorAll, queries: behaviorAll,
		},
		{
			id: "4135ea2d-6df8-44a3-9df3-4b5a84be39ad", name: "Managed-CachingDisabled",
			comment: "Policy with caching disabled", cookies: behaviorNone, queries: behaviorNone,
		},
		{
			id: "658327ea-f89d-4fab-a63d-7e88639e58f6", name: "Managed-CachingOptimized",
			comment: "Policy with caching enabled. Supports Gzip and Brotli compression.",
			minTTL:  1, defTTL: ttlDay, maxTTL: ttlYear, gzip: true, brotli: true, cookies: behaviorNone, queries: behaviorNone,
		},
		{
			id: "b2884449-e4de-46a7-ac36-70bc7f1ddd6d", name: "Managed-CachingOptimizedForUncompressedObjects",
			comment: "Policy for Elemental MediaPackage origins with caching enabled. Does not support compression.",
			minTTL:  1, defTTL: ttlDay, maxTTL: ttlYear, cookies: behaviorNone, queries: behaviorNone,
		},
		{
			id: "08627262-05a9-4f76-9ded-b50ca2e3a84f", name: "Managed-Elemental-MediaPackage",
			comment: "Policy for Elemental MediaPackage Origin",
			minTTL:  0, defTTL: ttlDay, maxTTL: ttlYear, gzip: true, headers: []string{hdrOriginCap}, cookies: behaviorNone,
			queries: behaviorWhitelist, queryNames: []string{"aws.manifestfilter", "start", "end", "m"},
		},
		{
			id: "83da9c7e-98b4-4e11-a168-04f0df8e2c65", name: "Managed-UseOriginCacheControlHeaders",
			comment: "Policy for origins that return Cache-Control headers. Query strings are not included in the cache key.",
			minTTL:  0, defTTL: 0, maxTTL: ttlYear, gzip: true, brotli: true,
			headers: originCacheHeaders(), cookies: behaviorAll, queries: behaviorNone,
		},
		{
			id: "4cc15a8a-d715-48a4-82b8-cc0b614638fe", name: "Managed-UseOriginCacheControlHeaders-QueryStrings",
			comment: "Policy for origins that return Cache-Control headers. Query strings are included in the cache key.",
			minTTL:  0, defTTL: 0, maxTTL: ttlYear, gzip: true, brotli: true,
			headers: originCacheHeaders(), cookies: behaviorAll, queries: behaviorAll,
		},
	}

	out := make([]driver.Policy, 0, len(cs))
	for i := range cs {
		out = append(out, cs[i].policy())
	}

	return out
}

func originCacheHeaders() []string {
	return []string{hdrHostCap, hdrOriginCap, "X-HTTP-Method-Override", "X-HTTP-Method", "X-Method-Override"}
}

// managedOrigin is the shape of a managed origin request policy.
type managedOrigin struct {
	id, name, comment string
	headerBehavior    string
	headers           []string
	cookies, queries  string
}

func (o *managedOrigin) policy() driver.Policy {
	cfg := "<Comment>" + o.comment + "</Comment>" +
		behaviorBlock("CookiesConfig", "CookieBehavior", o.cookies, "Cookies", nil) +
		behaviorBlock("HeadersConfig", "HeaderBehavior", o.headerBehavior, "Headers", o.headers) +
		"<Name>" + o.name + "</Name>" +
		behaviorBlock("QueryStringsConfig", "QueryStringBehavior", o.queries, "QueryStrings", nil)

	return managedPolicy(driver.PolicyKindOriginRequest, o.id, o.name, o.comment, cfg)
}

// Origin request header behaviors.
const (
	headersAllViewer         = "allViewer"
	headersAllViewerAndCF    = "allViewerAndWhitelistCloudFront"
	headersAllExcept         = "allExcept"
	originPolicyAllViewerMsg = "Policy to forward all parameters in viewer requests"
)

// Header names in the origin request policies are served lowercase: CloudFront
// lowercases origin request policy header names when it stores them, while the
// docs print them capitalized.
func managedOriginRequestPolicies() []driver.Policy {
	specs := []managedOrigin{
		{
			id: "216adef6-5c7f-47e4-b989-5492eafa07d3", name: "Managed-AllViewer", comment: originPolicyAllViewerMsg,
			headerBehavior: headersAllViewer, cookies: behaviorAll, queries: behaviorAll,
		},
		{
			id: "33f36d7e-f396-46d9-90e0-52428a34d9dc", name: "Managed-AllViewerAndCloudFrontHeaders-2022-06",
			comment:        "Policy to forward all parameters in viewer requests and all CloudFront headers released through June 2022",
			headerBehavior: headersAllViewerAndCF, headers: cloudFrontHeaders(), cookies: behaviorAll, queries: behaviorAll,
		},
		{
			id: "b689b0a8-53d0-40ab-baf2-68738e2966ac", name: "Managed-AllViewerExceptHostHeader",
			comment:        "Policy to forward all parameters in viewer requests except for the Host header",
			headerBehavior: headersAllExcept, headers: []string{hdrHost}, cookies: behaviorAll, queries: behaviorAll,
		},
		{
			id: "59781a5b-3903-41f3-afcb-af62929ccde1", name: "Managed-CORS-CustomOrigin",
			comment:        "Policy for creating CORS requests to a custom origin",
			headerBehavior: behaviorWhitelist, headers: []string{hdrOrigin}, cookies: behaviorNone, queries: behaviorNone,
		},
		{
			id: "88a5eaf4-2fd4-4709-b370-b4c650ea3fcf", name: "Managed-CORS-S3Origin",
			comment:        "Policy for creating CORS requests to an S3 origin",
			headerBehavior: behaviorWhitelist, cookies: behaviorNone, queries: behaviorNone,
			headers: []string{hdrOrigin, hdrACRHeaders, hdrACRMethod},
		},
		{
			id: "775133bc-15f2-49f9-abea-afb2e0bf67d2", name: "Managed-Elemental-MediaTailor-PersonalizedManifests",
			comment:        "Policy for Elemental MediaTailor personalized manifests",
			headerBehavior: behaviorWhitelist, cookies: behaviorNone, queries: behaviorAll,
			headers: []string{hdrOrigin, hdrACRHeaders, hdrACRMethod, hdrUserAgent, "x-forwarded-for"},
		},
		{
			id: "bf0718e1-ba1e-49d1-88b1-f726733018ae", name: "Managed-HostHeaderOnly",
			comment:        "Policy to forward only the Host header",
			headerBehavior: behaviorWhitelist, headers: []string{hdrHost}, cookies: behaviorNone, queries: behaviorNone,
		},
		{
			id: "acba4595-bd28-49b8-b9fe-13317c0390fa", name: "Managed-UserAgentRefererHeaders",
			comment:        "Policy that includes only the User-Agent and Referer headers, and no query strings or cookies",
			headerBehavior: behaviorWhitelist, headers: []string{hdrUserAgent, "referer"}, cookies: behaviorNone, queries: behaviorNone,
		},
	}

	out := make([]driver.Policy, 0, len(specs))
	for i := range specs {
		out = append(out, specs[i].policy())
	}

	return out
}

// cloudFrontHeaders are the CloudFront headers of the AllViewerAndCloudFrontHeaders-2022-06 policy.
func cloudFrontHeaders() []string {
	return []string{
		"CloudFront-Forwarded-Proto", "CloudFront-Is-Android-Viewer", "CloudFront-Is-Desktop-Viewer",
		"CloudFront-Is-IOS-Viewer", "CloudFront-Is-Mobile-Viewer", "CloudFront-Is-SmartTV-Viewer",
		"CloudFront-Is-Tablet-Viewer", "CloudFront-Viewer-Address", "CloudFront-Viewer-ASN", "CloudFront-Viewer-City",
		hdrViewerCountry, "CloudFront-Viewer-Country-Name", "CloudFront-Viewer-Country-Region",
		"CloudFront-Viewer-Country-Region-Name", "CloudFront-Viewer-Http-Version", "CloudFront-Viewer-Latitude",
		"CloudFront-Viewer-Longitude", "CloudFront-Viewer-Metro-Code", "CloudFront-Viewer-Postal-Code",
		"CloudFront-Viewer-Time-Zone", "CloudFront-Viewer-TLS",
	}
}

// Response headers policy fragments.
const (
	corsOriginsAny = "<AccessControlAllowOrigins><Quantity>1</Quantity><Items><Origin>*</Origin></Items></AccessControlAllowOrigins>"
	corsNoHeaders  = "<AccessControlAllowHeaders><Quantity>0</Quantity></AccessControlAllowHeaders>"
	corsNoExpose   = "<AccessControlExposeHeaders><Quantity>0</Quantity></AccessControlExposeHeaders>"
	corsExposeAny  = "<AccessControlExposeHeaders><Quantity>1</Quantity><Items><Header>*</Header></Items></AccessControlExposeHeaders>"

	corsSimple = "<CorsConfig><AccessControlAllowCredentials>false</AccessControlAllowCredentials>" + corsNoHeaders +
		"<AccessControlAllowMethods><Quantity>2</Quantity><Items><Method>GET</Method><Method>HEAD</Method></Items>" +
		"</AccessControlAllowMethods>" + corsOriginsAny + corsNoExpose + "<OriginOverride>false</OriginOverride></CorsConfig>"

	corsPreflight = "<CorsConfig><AccessControlAllowCredentials>false</AccessControlAllowCredentials>" + corsNoHeaders +
		"<AccessControlAllowMethods><Quantity>7</Quantity><Items><Method>DELETE</Method><Method>GET</Method>" +
		"<Method>HEAD</Method><Method>OPTIONS</Method><Method>PATCH</Method><Method>POST</Method><Method>PUT</Method>" +
		"</Items></AccessControlAllowMethods>" + corsOriginsAny + corsExposeAny + "<OriginOverride>false</OriginOverride></CorsConfig>"

	securityHeaders = "<SecurityHeadersConfig>" +
		"<ContentTypeOptions><Override>true</Override></ContentTypeOptions>" +
		"<FrameOptions><FrameOption>SAMEORIGIN</FrameOption><Override>false</Override></FrameOptions>" +
		"<ReferrerPolicy><Override>false</Override><ReferrerPolicy>strict-origin-when-cross-origin</ReferrerPolicy></ReferrerPolicy>" +
		"<StrictTransportSecurity><AccessControlMaxAgeSec>31536000</AccessControlMaxAgeSec>" +
		"<IncludeSubdomains>false</IncludeSubdomains><Override>false</Override><Preload>false</Preload></StrictTransportSecurity>" +
		"<XSSProtection><ModeBlock>true</ModeBlock><Override>false</Override><Protection>true</Protection></XSSProtection>" +
		"</SecurityHeadersConfig>"
)

func managedResponseHeadersPolicies() []driver.Policy {
	type spec struct{ id, name, comment, body string }

	specs := []spec{
		{
			"e61eb60c-9c35-4d20-a928-2b84e02af89c", "Managed-CORS-and-SecurityHeadersPolicy",
			"Policy with a set of security headers and CORS headers for simple CORS requests from any origin",
			corsSimple + securityHeaders,
		},
		{
			"5cc3b908-e619-4b99-88e5-2cf7f45965bd", "Managed-CORS-With-Preflight",
			"Policy for CORS requests from any origin, including preflight requests", corsPreflight,
		},
		{
			"eaab4381-ed33-4a86-88ca-d9558dc6cd63", "Managed-CORS-with-preflight-and-SecurityHeadersPolicy",
			"Policy with a set of security headers and CORS headers for preflight requests from any origin",
			corsPreflight + securityHeaders,
		},
		{
			"67f7725c-6f97-4210-82d7-5512b31e9d03", "Managed-SecurityHeadersPolicy",
			"Policy with a set of security headers that CloudFront adds to all responses", securityHeaders,
		},
		{
			"60669652-455b-4ae9-85a4-c4c02393f86c", "Managed-SimpleCORS",
			"Policy for simple CORS requests from any origin", corsSimple,
		},
	}

	out := make([]driver.Policy, 0, len(specs))

	for _, s := range specs {
		cfg := "<Comment>" + s.comment + "</Comment>" + s.body + "<Name>" + s.name + "</Name>"
		out = append(out, managedPolicy(driver.PolicyKindResponseHeaders, s.id, s.name, s.comment, cfg))
	}

	return out
}

// managedPolicies returns every AWS managed policy, cache policies first.
func managedPolicies() []driver.Policy {
	out := managedCachePolicies()
	out = append(out, managedOriginRequestPolicies()...)

	return append(out, managedResponseHeadersPolicies()...)
}
