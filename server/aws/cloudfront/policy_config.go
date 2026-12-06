package cloudfront

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"slices"
	"strconv"
	"strings"

	cfdriver "github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

// maxPolicyCommentLen is the longest comment a policy accepts.
const maxPolicyCommentLen = 128

// Cache policy TTL defaults and limits (CloudFront API Reference,
// CachePolicyConfig).
const (
	defaultTTLSeconds = 86400
	maxTTLSeconds     = 31536000
)

// Behavior values of the cache and origin request policy configs.
const (
	behaviorNone           = "none"
	behaviorAll            = "all"
	behaviorWhitelist      = "whitelist"
	behaviorAllExcept      = "allExcept"
	behaviorAllViewer      = "allViewer"
	behaviorAllViewerAndCF = "allViewerAndWhitelistCloudFront"
)

// qlist is a CloudFront <Quantity>/<Items> list. The item elements are kept
// by name and text, so one type reads every list shape.
type qlist struct {
	Quantity *int `xml:"Quantity"`
	Items    struct {
		Any []struct {
			XMLName xml.Name
			Text    string `xml:",chardata"`
		} `xml:",any"`
	} `xml:"Items"`
}

// consistent reports whether Quantity, when sent, matches the item count.
func (l *qlist) consistent() bool {
	return l == nil || l.Quantity == nil || *l.Quantity == len(l.Items.Any)
}

func (l *qlist) names() []string {
	if l == nil {
		return nil
	}

	out := make([]string, 0, len(l.Items.Any))
	for _, it := range l.Items.Any {
		out = append(out, it.Text)
	}

	return out
}

// behaviorIn is one of the CookiesConfig, HeadersConfig and QueryStringsConfig
// blocks; only the fields of the block's own kind are populated.
type behaviorIn struct {
	CookieBehavior      string `xml:"CookieBehavior"`
	HeaderBehavior      string `xml:"HeaderBehavior"`
	QueryStringBehavior string `xml:"QueryStringBehavior"`
	Cookies             *qlist `xml:"Cookies"`
	Headers             *qlist `xml:"Headers"`
	QueryStrings        *qlist `xml:"QueryStrings"`
}

// behaviorKind selects one of the three list blocks.
type behaviorKind struct {
	configTag, behaviorTag, listTag string
	behavior                        func(*behaviorIn) string
	list                            func(*behaviorIn) *qlist
}

//nolint:gochecknoglobals // static lookup table
var (
	cookiesKind = behaviorKind{
		"CookiesConfig", "CookieBehavior", "Cookies",
		func(b *behaviorIn) string { return b.CookieBehavior }, func(b *behaviorIn) *qlist { return b.Cookies },
	}
	headersKind = behaviorKind{
		"HeadersConfig", "HeaderBehavior", "Headers",
		func(b *behaviorIn) string { return b.HeaderBehavior }, func(b *behaviorIn) *qlist { return b.Headers },
	}
	queryKind = behaviorKind{
		"QueryStringsConfig", "QueryStringBehavior", "QueryStrings",
		func(b *behaviorIn) string { return b.QueryStringBehavior }, func(b *behaviorIn) *qlist { return b.QueryStrings },
	}
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", cfdriver.ErrInvalidArgument, fmt.Sprintf(format, args...))
}

// needsList reports whether a behavior is only meaningful with a name list.
func needsList(behavior string) bool {
	return behavior == behaviorWhitelist || behavior == behaviorAllExcept || behavior == behaviorAllViewerAndCF
}

// render validates one behavior block against the behaviors allowed for it and
// returns its canonical XML. A nil block is accepted when optional (rendered
// as "none") and rejected otherwise.
func (k *behaviorKind) render(b *behaviorIn, allowed []string, optional bool) (string, error) {
	if b == nil {
		if !optional {
			return "", invalid("%s is required", k.configTag)
		}

		b = &behaviorIn{}
	}

	behavior := k.behavior(b)
	if behavior == "" && optional {
		behavior = behaviorNone
	}

	if !slices.Contains(allowed, behavior) {
		return "", invalid("%s must be one of %s", k.behaviorTag, strings.Join(allowed, ", "))
	}

	list := k.list(b)
	if !list.consistent() {
		return "", cfdriver.ErrInconsistentQuantities
	}

	var names []string

	if needsList(behavior) {
		if names = list.names(); len(names) == 0 {
			return "", invalid("%s %s requires at least one %s item", k.behaviorTag, behavior, k.listTag)
		}
	}

	return "<" + k.configTag + "><" + k.behaviorTag + ">" + esc(behavior) + "</" + k.behaviorTag + ">" +
		renderNames(k.listTag, names) + "</" + k.configTag + ">", nil
}

func renderNames(tag string, names []string) string {
	if len(names) == 0 {
		return ""
	}

	var b strings.Builder

	b.WriteString("<" + tag + "><Items>")

	for _, n := range names {
		b.WriteString("<Name>" + esc(n) + "</Name>")
	}

	b.WriteString("</Items><Quantity>" + strconv.Itoa(len(names)) + "</Quantity></" + tag + ">")

	return b.String()
}

func esc(s string) string {
	var b bytes.Buffer

	_ = xml.EscapeText(&b, []byte(s))

	return b.String()
}

// decodeConfig decodes the policy config body into v. The root element is
// pinned by v's XMLName, so a body with another root is rejected.
func decodeConfig(body []byte, v any) error {
	if err := xml.Unmarshal(body, v); err != nil {
		return fmt.Errorf("%w: %w", errMalformedXML, err)
	}

	return nil
}

func checkNameComment(name, comment string) error {
	if name == "" {
		return invalid("Name is required")
	}

	if len(comment) > maxPolicyCommentLen {
		return invalid("Comment cannot be longer than %d characters", maxPolicyCommentLen)
	}

	return nil
}

// cachePolicyIn decodes a <CachePolicyConfig>.
type cachePolicyIn struct {
	XMLName    xml.Name `xml:"CachePolicyConfig"`
	Comment    string   `xml:"Comment"`
	DefaultTTL *int64   `xml:"DefaultTTL"`
	MaxTTL     *int64   `xml:"MaxTTL"`
	MinTTL     *int64   `xml:"MinTTL"`
	Name       string   `xml:"Name"`
	Params     *struct {
		Cookies *behaviorIn `xml:"CookiesConfig"`
		Brotli  bool        `xml:"EnableAcceptEncodingBrotli"`
		Gzip    bool        `xml:"EnableAcceptEncodingGzip"`
		Headers *behaviorIn `xml:"HeadersConfig"`
		Query   *behaviorIn `xml:"QueryStringsConfig"`
	} `xml:"ParametersInCacheKeyAndForwardedToOrigin"`
}

func valueOr(v *int64, def int64) int64 {
	if v != nil {
		return *v
	}

	return def
}

// ttls validates and defaults the TTL trio the way CachePolicyConfig documents:
// MinTTL is required, an absent DefaultTTL is 86400 (or MinTTL if larger), an
// absent MaxTTL is 31536000 (or DefaultTTL if either is larger), and
// MinTTL <= DefaultTTL <= MaxTTL.
func (c *cachePolicyIn) ttls() (minTTL, defTTL, maxTTL int64, err error) {
	if c.MinTTL == nil {
		return 0, 0, 0, invalid("MinTTL is required")
	}

	minTTL = *c.MinTTL

	defTTL = valueOr(c.DefaultTTL, max(defaultTTLSeconds, minTTL))

	maxDefault := int64(maxTTLSeconds)
	if minTTL > maxTTLSeconds || defTTL > maxTTLSeconds {
		maxDefault = defTTL
	}

	maxTTL = valueOr(c.MaxTTL, maxDefault)

	if minTTL < 0 || defTTL < 0 || maxTTL < 0 {
		return 0, 0, 0, invalid("TTL values cannot be negative")
	}

	if minTTL > defTTL || defTTL > maxTTL {
		return 0, 0, 0, invalid("TTLs must satisfy MinTTL <= DefaultTTL <= MaxTTL")
	}

	return minTTL, defTTL, maxTTL, nil
}

// canonCachePolicy validates a CachePolicyConfig body and renders it the way
// CloudFront returns it: defaults filled in, unused name lists dropped.
func canonCachePolicy(body []byte) (*cfdriver.PolicyInput, error) {
	var c cachePolicyIn
	if err := decodeConfig(body, &c); err != nil {
		return nil, err
	}

	if err := checkNameComment(c.Name, c.Comment); err != nil {
		return nil, err
	}

	minTTL, defTTL, maxTTL, err := c.ttls()
	if err != nil {
		return nil, err
	}

	var cookies, headers, query *behaviorIn

	gzip, brotli := false, false

	if c.Params != nil {
		cookies, headers, query = c.Params.Cookies, c.Params.Headers, c.Params.Query
		gzip, brotli = c.Params.Gzip, c.Params.Brotli
	}

	cookiesXML, err := cookiesKind.render(cookies, []string{behaviorNone, behaviorWhitelist, behaviorAllExcept, behaviorAll}, true)
	if err != nil {
		return nil, err
	}

	headersXML, err := headersKind.render(headers, []string{behaviorNone, behaviorWhitelist}, true)
	if err != nil {
		return nil, err
	}

	queryXML, err := queryKind.render(query, []string{behaviorNone, behaviorWhitelist, behaviorAllExcept, behaviorAll}, true)
	if err != nil {
		return nil, err
	}

	cfg := "<Comment>" + esc(c.Comment) + "</Comment><DefaultTTL>" + strconv.FormatInt(defTTL, 10) +
		"</DefaultTTL><MaxTTL>" + strconv.FormatInt(maxTTL, 10) + "</MaxTTL><MinTTL>" + strconv.FormatInt(minTTL, 10) +
		"</MinTTL><Name>" + esc(c.Name) + "</Name><ParametersInCacheKeyAndForwardedToOrigin>" + cookiesXML +
		"<EnableAcceptEncodingBrotli>" + strconv.FormatBool(brotli) + "</EnableAcceptEncodingBrotli>" +
		"<EnableAcceptEncodingGzip>" + strconv.FormatBool(gzip) + "</EnableAcceptEncodingGzip>" +
		headersXML + queryXML + "</ParametersInCacheKeyAndForwardedToOrigin>"

	return &cfdriver.PolicyInput{Name: c.Name, Comment: c.Comment, ConfigXML: []byte(cfg)}, nil
}

// originRequestPolicyIn decodes an <OriginRequestPolicyConfig>.
type originRequestPolicyIn struct {
	XMLName xml.Name    `xml:"OriginRequestPolicyConfig"`
	Comment string      `xml:"Comment"`
	Cookies *behaviorIn `xml:"CookiesConfig"`
	Headers *behaviorIn `xml:"HeadersConfig"`
	Name    string      `xml:"Name"`
	Query   *behaviorIn `xml:"QueryStringsConfig"`
}

// canonOriginRequestPolicy validates an OriginRequestPolicyConfig body and
// renders it the way CloudFront returns it. The cookie, header and query
// string blocks are required.
func canonOriginRequestPolicy(body []byte) (*cfdriver.PolicyInput, error) {
	var c originRequestPolicyIn
	if err := decodeConfig(body, &c); err != nil {
		return nil, err
	}

	if err := checkNameComment(c.Name, c.Comment); err != nil {
		return nil, err
	}

	cookiesXML, err := cookiesKind.render(c.Cookies, []string{behaviorNone, behaviorWhitelist, behaviorAll, behaviorAllExcept}, false)
	if err != nil {
		return nil, err
	}

	headersXML, err := headersKind.render(c.Headers,
		[]string{behaviorNone, behaviorWhitelist, behaviorAllViewer, behaviorAllViewerAndCF, behaviorAllExcept}, false)
	if err != nil {
		return nil, err
	}

	queryXML, err := queryKind.render(c.Query, []string{behaviorNone, behaviorWhitelist, behaviorAll, behaviorAllExcept}, false)
	if err != nil {
		return nil, err
	}

	cfg := "<Comment>" + esc(c.Comment) + "</Comment>" + cookiesXML + headersXML + "<Name>" + esc(c.Name) + "</Name>" + queryXML

	return &cfdriver.PolicyInput{Name: c.Name, Comment: c.Comment, ConfigXML: []byte(cfg)}, nil
}

// responseHeadersPolicyIn decodes a <ResponseHeadersPolicyConfig>. The config
// is large and open-ended, so it is kept verbatim; only the fields the
// emulator interprets are lifted out.
type responseHeadersPolicyIn struct {
	XMLName xml.Name `xml:"ResponseHeadersPolicyConfig"`
	Comment string   `xml:"Comment"`
	Name    string   `xml:"Name"`
	Cors    *struct {
		AllowHeaders  *qlist `xml:"AccessControlAllowHeaders"`
		AllowMethods  *qlist `xml:"AccessControlAllowMethods"`
		AllowOrigins  *qlist `xml:"AccessControlAllowOrigins"`
		ExposeHeaders *qlist `xml:"AccessControlExposeHeaders"`
	} `xml:"CorsConfig"`
	Custom *qlist `xml:"CustomHeadersConfig"`
	Remove *qlist `xml:"RemoveHeadersConfig"`
	Inner  []byte `xml:",innerxml"`
}

// canonResponseHeadersPolicy validates a ResponseHeadersPolicyConfig body and
// keeps its XML verbatim.
func canonResponseHeadersPolicy(body []byte) (*cfdriver.PolicyInput, error) {
	var c responseHeadersPolicyIn
	if err := decodeConfig(body, &c); err != nil {
		return nil, err
	}

	if err := checkNameComment(c.Name, c.Comment); err != nil {
		return nil, err
	}

	lists := []*qlist{c.Custom, c.Remove}
	if c.Cors != nil {
		lists = append(lists, c.Cors.AllowHeaders, c.Cors.AllowMethods, c.Cors.AllowOrigins, c.Cors.ExposeHeaders)
	}

	for _, l := range lists {
		if !l.consistent() {
			return nil, cfdriver.ErrInconsistentQuantities
		}
	}

	return &cfdriver.PolicyInput{Name: c.Name, Comment: c.Comment, ConfigXML: c.Inner}, nil
}
