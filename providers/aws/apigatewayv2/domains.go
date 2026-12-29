package apigatewayv2

import (
	"context"
	"net"
	"regexp"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

var _ driver.DomainResolver = (*Mock)(nil)

// Custom domain enums and defaults.
const (
	endpointRegional     = "REGIONAL"
	endpointEdge         = "EDGE"
	tlsPolicy10          = "TLS_1_0"
	tlsPolicy12          = "TLS_1_2"
	ipv4                 = "ipv4"
	dualstack            = "dualstack"
	domainAvailable      = "AVAILABLE"
	routingAPIMapping    = "API_MAPPING_ONLY"
	mappingSelectionExpr = "$request.basepath"
	regionalHostedZone   = "Z1UJRXOUMOOFQ8"
	edgeHostedZone       = "Z2FDTNDATAQYW2"
	maxDomainLen         = 253
	maxMappingKeyLen     = 256
	truststoreScheme     = "s3://"

	msgDomainNotFound  = "The domain name resource specified in the request was not found"
	msgMappingNotFound = "The API mapping resource specified in the request was not found"
)

var (
	domainNameRe = regexp.MustCompile(`^(\*\.)?([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$`)
	acmARNRe     = regexp.MustCompile(`^arn:aws[a-z-]*:acm:[a-z0-9-]+:[0-9]{12}:certificate/[A-Za-z0-9-]+$`)
	mappingKeyRe = regexp.MustCompile(`^[A-Za-z0-9$\-_.+!*'(),/]*$`)
)

// reservedDomainSuffixes are the domains whose hosts belong to AWS service
// endpoints (S3 virtual-host, execute-api, Lambda URLs, ECR registries and the
// like) or to the emulator's own local endpoints. AWS issues no certificate for
// them, and a custom domain there would swallow those services' traffic.
//
//nolint:gochecknoglobals // read-only lookup table
var reservedDomainSuffixes = []string{"amazonaws.com", "amazonaws.com.cn", "api.aws", "localhost", "localhost.localstack.cloud"}

// reservedDomain reports whether name is, or is under, a reserved suffix.
func reservedDomain(name string) bool {
	host := strings.TrimPrefix(name, "*.")

	for _, suf := range reservedDomainSuffixes {
		if host == suf || strings.HasSuffix(host, "."+suf) {
			return true
		}
	}

	return false
}

// domainRecord is a custom domain with its API mappings.
type domainRecord struct {
	Domain   driver.DomainName             `json:"domain"`
	Mappings map[string]*driver.APIMapping `json:"mappings,omitempty"`
}

func copyDomainName(d *driver.DomainName) driver.DomainName {
	out := *d
	out.Configurations = append([]driver.DomainNameConfiguration(nil), d.Configurations...)
	out.Tags = copyStrMap(d.Tags)

	if d.MutualTLS != nil {
		mt := *d.MutualTLS
		mt.TruststoreWarnings = append([]string{}, d.MutualTLS.TruststoreWarnings...)
		out.MutualTLS = &mt
	}

	return out
}

func copyDomainRecord(r *domainRecord) *domainRecord {
	out := &domainRecord{Domain: copyDomainName(&r.Domain), Mappings: make(map[string]*driver.APIMapping, len(r.Mappings))}

	for id, mp := range r.Mappings {
		cp := *mp
		out.Mappings[id] = &cp
	}

	return out
}

// CreateDomainName registers a custom domain name.
func (m *Mock) CreateDomainName(_ context.Context, in *driver.CreateDomainNameInput) (*driver.DomainName, error) {
	if len(in.DomainName) > maxDomainLen || !domainNameRe.MatchString(in.DomainName) {
		return nil, badRequest("Invalid domain name: %s", in.DomainName)
	}

	if reservedDomain(in.DomainName) {
		return nil, badRequest("Domain name %s is reserved for AWS service endpoints; use a domain you own", in.DomainName)
	}

	cfgs, err := m.normalizeConfigs(in.Configurations)
	if err != nil {
		return nil, err
	}

	mt, err := checkMutualTLS(in.MutualTLS, cfgs)
	if err != nil {
		return nil, err
	}

	if tagErr := validateTags(in.Tags); tagErr != nil {
		return nil, tagErr
	}

	routing, err := checkRoutingMode(in.RoutingMode)
	if err != nil {
		return nil, err
	}

	dn := driver.DomainName{
		DomainName: in.DomainName, DomainNameARN: "arn:aws:apigateway:" + m.region + "::/domainnames/" + in.DomainName,
		APIMappingSelectionExpression: mappingSelectionExpr, Configurations: cfgs, MutualTLS: mt,
		RoutingMode: routing, Tags: copyStrMap(in.Tags),
	}

	m.acctMu.Lock()
	defer m.acctMu.Unlock()

	if _, exists := m.domains[dn.DomainName]; exists {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "The domain name you provided already exists: %s", dn.DomainName)
	}

	m.domains[dn.DomainName] = &domainRecord{Domain: dn, Mappings: map[string]*driver.APIMapping{}}
	out := copyDomainName(&dn)

	return &out, nil
}

func checkRoutingMode(mode string) (string, error) {
	switch mode {
	case "":
		return routingAPIMapping, nil
	case routingAPIMapping, "ROUTING_RULE_ONLY", "ROUTING_RULE_THEN_API_MAPPING":
		return mode, nil
	}

	return "", badRequest("Invalid routing mode specified: %s", mode)
}

// normalizeConfigs validates the endpoint configurations of a domain and fills
// the generated and defaulted fields. At least one configuration with an ACM
// certificate is required.
func (m *Mock) normalizeConfigs(in []driver.DomainNameConfiguration) ([]driver.DomainNameConfiguration, error) {
	if len(in) == 0 {
		return nil, badRequest("DomainNameConfigurations is required: a certificate ARN must be provided")
	}

	out := make([]driver.DomainNameConfiguration, 0, len(in))

	for i := range in {
		c := in[i]

		if !acmARNRe.MatchString(c.CertificateARN) {
			return nil, badRequest("Invalid certificate ARN specified: %s", c.CertificateARN)
		}

		if c.OwnershipVerificationCertificate != "" && !acmARNRe.MatchString(c.OwnershipVerificationCertificate) {
			return nil, badRequest("Invalid ownership verification certificate ARN specified: %s", c.OwnershipVerificationCertificate)
		}

		c.EndpointType = orDefault(c.EndpointType, endpointRegional)
		c.SecurityPolicy = orDefault(c.SecurityPolicy, tlsPolicy12)
		c.IPAddressType = orDefault(c.IPAddressType, ipv4)

		if err := checkConfigEnums(&c); err != nil {
			return nil, err
		}

		c.APIGatewayDomainName = "d-" + genID() + ".execute-api." + m.region + ".amazonaws.com"
		c.HostedZoneID = regionalHostedZone

		if c.EndpointType == endpointEdge {
			c.HostedZoneID = edgeHostedZone
		}

		c.DomainNameStatus = domainAvailable
		c.CertificateUploadDate = m.now()
		out = append(out, c)
	}

	return out, nil
}

func checkConfigEnums(c *driver.DomainNameConfiguration) error {
	if c.EndpointType != endpointRegional && c.EndpointType != endpointEdge {
		return badRequest("Invalid endpoint type specified: %s", c.EndpointType)
	}

	if c.SecurityPolicy != tlsPolicy10 && c.SecurityPolicy != tlsPolicy12 {
		return badRequest("Invalid security policy specified: %s", c.SecurityPolicy)
	}

	if c.IPAddressType != ipv4 && c.IPAddressType != dualstack {
		return badRequest("Invalid IP address type specified: %s", c.IPAddressType)
	}

	return nil
}

// checkMutualTLS validates the truststore of a mutual TLS configuration; mutual
// TLS needs the TLS 1.2 security policy and a regional endpoint.
func checkMutualTLS(in *driver.MutualTLSAuthentication, cfgs []driver.DomainNameConfiguration) (*driver.MutualTLSAuthentication, error) {
	if in == nil || in.TruststoreURI == "" {
		return nil, nil
	}

	if !strings.HasPrefix(in.TruststoreURI, truststoreScheme) || len(in.TruststoreURI) == len(truststoreScheme) {
		return nil, badRequest("Invalid truststore URI specified: %s", in.TruststoreURI)
	}

	for i := range cfgs {
		if cfgs[i].SecurityPolicy != tlsPolicy12 {
			return nil, badRequest("Mutual TLS requires the TLS_1_2 security policy")
		}
	}

	return &driver.MutualTLSAuthentication{
		TruststoreURI: in.TruststoreURI, TruststoreVersion: in.TruststoreVersion, TruststoreWarnings: []string{},
	}, nil
}

// GetDomainName returns one custom domain.
func (m *Mock) GetDomainName(_ context.Context, name string) (*driver.DomainName, error) {
	m.acctMu.RLock()
	defer m.acctMu.RUnlock()

	rec, ok := m.domains[name]
	if !ok {
		return nil, cerrors.New(cerrors.NotFound, msgDomainNotFound)
	}

	out := copyDomainName(&rec.Domain)

	return &out, nil
}

// GetDomainNames lists one page of custom domains, ordered by name.
func (m *Mock) GetDomainNames(_ context.Context, page *driver.PageInput) ([]driver.DomainName, string, error) {
	m.acctMu.RLock()
	all := make([]driver.DomainName, 0, len(m.domains))

	for _, rec := range m.domains {
		all = append(all, copyDomainName(&rec.Domain))
	}

	m.acctMu.RUnlock()

	return pageOf(all, func(a, b driver.DomainName) bool { return a.DomainName < b.DomainName }, page)
}

// UpdateDomainName replaces the endpoint configurations, mutual TLS settings or
// routing mode of a domain.
func (m *Mock) UpdateDomainName(_ context.Context, name string, in *driver.UpdateDomainNameInput) (*driver.DomainName, error) {
	m.acctMu.Lock()
	defer m.acctMu.Unlock()

	rec, ok := m.domains[name]
	if !ok {
		return nil, cerrors.New(cerrors.NotFound, msgDomainNotFound)
	}

	next := copyDomainName(&rec.Domain)

	if len(in.Configurations) > 0 {
		cfgs, err := m.normalizeConfigs(in.Configurations)
		if err != nil {
			return nil, err
		}

		for i := range cfgs {
			if i < len(next.Configurations) {
				cfgs[i].APIGatewayDomainName = next.Configurations[i].APIGatewayDomainName
			}
		}

		next.Configurations = cfgs
	}

	if in.MutualTLS != nil {
		mt, err := checkMutualTLS(in.MutualTLS, next.Configurations)
		if err != nil {
			return nil, err
		}

		next.MutualTLS = mt
	}

	if in.RoutingMode != nil {
		mode, err := checkRoutingMode(*in.RoutingMode)
		if err != nil {
			return nil, err
		}

		next.RoutingMode = mode
	}

	rec.Domain = next
	out := copyDomainName(&next)

	return &out, nil
}

// DeleteDomainName removes a custom domain and its API mappings.
func (m *Mock) DeleteDomainName(_ context.Context, name string) error {
	m.acctMu.Lock()
	defer m.acctMu.Unlock()

	if _, ok := m.domains[name]; !ok {
		return cerrors.New(cerrors.NotFound, msgDomainNotFound)
	}

	delete(m.domains, name)

	return nil
}

// CreateAPIMapping maps a base path of a domain to an API stage.
func (m *Mock) CreateAPIMapping(_ context.Context, domain string, in *driver.CreateAPIMappingInput) (*driver.APIMapping, error) {
	if err := validateMappingKey(in.APIMappingKey); err != nil {
		return nil, err
	}

	if err := m.checkMappingTarget(in.APIID, in.Stage); err != nil {
		return nil, err
	}

	m.acctMu.Lock()
	defer m.acctMu.Unlock()

	rec, ok := m.domains[domain]
	if !ok {
		return nil, cerrors.New(cerrors.NotFound, msgDomainNotFound)
	}

	if mappingKeyTaken(rec, in.APIMappingKey, "") {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "The API mapping key you provided already exists: %q", in.APIMappingKey)
	}

	mp := &driver.APIMapping{APIMappingID: genID(), APIID: in.APIID, Stage: in.Stage, APIMappingKey: in.APIMappingKey}
	rec.Mappings[mp.APIMappingID] = mp
	out := *mp

	return &out, nil
}

func validateMappingKey(key string) error {
	// A key may contain "/" between segments but not at either end.
	if len(key) > maxMappingKeyLen || !mappingKeyRe.MatchString(key) || strings.Trim(key, "/") != key {
		return badRequest("Invalid API mapping key specified: %s", key)
	}

	return nil
}

// checkMappingTarget requires the API and its stage to exist.
func (m *Mock) checkMappingTarget(apiID, stage string) error {
	if apiID == "" || stage == "" {
		return badRequest("ApiId and Stage are required")
	}

	ad, err := m.getAPI(apiID)
	if err != nil {
		return err
	}

	if _, ok := ad.stages[stage]; !ok {
		return cerrors.Newf(cerrors.NotFound, "Invalid stage identifier specified %s", stage)
	}

	return nil
}

func mappingKeyTaken(rec *domainRecord, key, except string) bool {
	for id, mp := range rec.Mappings {
		if id != except && mp.APIMappingKey == key {
			return true
		}
	}

	return false
}

// GetAPIMapping returns one API mapping.
func (m *Mock) GetAPIMapping(_ context.Context, domain, id string) (*driver.APIMapping, error) {
	m.acctMu.RLock()
	defer m.acctMu.RUnlock()

	mp, err := m.findMapping(domain, id)
	if err != nil {
		return nil, err
	}

	out := *mp

	return &out, nil
}

// findMapping returns the stored mapping. acctMu must be held.
func (m *Mock) findMapping(domain, id string) (*driver.APIMapping, error) {
	rec, ok := m.domains[domain]
	if !ok {
		return nil, cerrors.New(cerrors.NotFound, msgDomainNotFound)
	}

	mp, ok := rec.Mappings[id]
	if !ok {
		return nil, cerrors.New(cerrors.NotFound, msgMappingNotFound)
	}

	return mp, nil
}

// GetAPIMappings lists one page of a domain's mappings, ordered by id.
func (m *Mock) GetAPIMappings(_ context.Context, domain string, page *driver.PageInput) ([]driver.APIMapping, string, error) {
	m.acctMu.RLock()

	rec, ok := m.domains[domain]
	if !ok {
		m.acctMu.RUnlock()

		return nil, "", cerrors.New(cerrors.NotFound, msgDomainNotFound)
	}

	all := make([]driver.APIMapping, 0, len(rec.Mappings))
	for _, mp := range rec.Mappings {
		all = append(all, *mp)
	}

	m.acctMu.RUnlock()

	return pageOf(all, func(a, b driver.APIMapping) bool { return a.APIMappingID < b.APIMappingID }, page)
}

// UpdateAPIMapping applies the non-nil fields of in to a mapping. The target is
// checked before acctMu is taken so the lock order stays API then account.
func (m *Mock) UpdateAPIMapping(ctx context.Context, domain, id string, in *driver.UpdateAPIMappingInput) (*driver.APIMapping, error) {
	cur, err := m.GetAPIMapping(ctx, domain, id)
	if err != nil {
		return nil, err
	}

	next := *cur
	setString(&next.APIID, in.APIID)
	setString(&next.Stage, in.Stage)
	setString(&next.APIMappingKey, in.APIMappingKey)

	if keyErr := validateMappingKey(next.APIMappingKey); keyErr != nil {
		return nil, keyErr
	}

	if targetErr := m.checkMappingTarget(next.APIID, next.Stage); targetErr != nil {
		return nil, targetErr
	}

	m.acctMu.Lock()
	defer m.acctMu.Unlock()

	mp, err := m.findMapping(domain, id)
	if err != nil {
		return nil, err
	}

	if mappingKeyTaken(m.domains[domain], next.APIMappingKey, id) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "The API mapping key you provided already exists: %q", next.APIMappingKey)
	}

	*mp = next
	out := next

	return &out, nil
}

// DeleteAPIMapping removes an API mapping.
func (m *Mock) DeleteAPIMapping(_ context.Context, domain, id string) error {
	m.acctMu.Lock()
	defer m.acctMu.Unlock()

	if _, err := m.findMapping(domain, id); err != nil {
		return err
	}

	delete(m.domains[domain].Mappings, id)

	return nil
}

// hostOnly lowercases host and drops any port.
func hostOnly(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}

	return strings.ToLower(host)
}

// domainFor finds the registered domain serving host: the exact name, else the
// wildcard (*.example.com) covering exactly one more label. acctMu must be held.
func (m *Mock) domainFor(host string) (*domainRecord, bool) {
	host = hostOnly(host)

	if rec, ok := m.domains[host]; ok {
		return rec, true
	}

	if _, parent, found := strings.Cut(host, "."); found {
		rec, ok := m.domains["*."+parent]

		return rec, ok
	}

	return nil, false
}

// HasDomain reports whether host is served by a registered custom domain, exact
// or wildcard.
//
//cloudemu:nointercept a routing lookup on the data plane; no AWS operation
func (m *Mock) HasDomain(host string) bool {
	m.acctMu.RLock()
	defer m.acctMu.RUnlock()

	_, ok := m.domainFor(host)

	return ok
}

// ResolveDomain maps a request to a custom domain to its API and stage. An
// exact domain name wins over a wildcard one. The longest mapping key that
// prefixes the path wins, an empty key serves the whole path, and rest is what
// is left after the key.
//
//cloudemu:nointercept a routing lookup on the data plane; no AWS operation
func (m *Mock) ResolveDomain(host, path string) (apiID, stage, rest string, ok bool) {
	m.acctMu.RLock()
	defer m.acctMu.RUnlock()

	rec, found := m.domainFor(host)
	if !found {
		return "", "", "", false
	}

	var best *driver.APIMapping

	for _, mp := range rec.Mappings {
		if !keyMatches(mp.APIMappingKey, path) {
			continue
		}

		if best == nil || len(mp.APIMappingKey) > len(best.APIMappingKey) {
			best = mp
		}
	}

	if best == nil {
		return "", "", "", false
	}

	rest = "/" + strings.TrimPrefix(strings.TrimPrefix(path, "/"+best.APIMappingKey), "/")
	if best.APIMappingKey == "" {
		rest = path
	}

	return best.APIID, best.Stage, rest, true
}

// keyMatches reports whether a mapping key addresses path.
func keyMatches(key, path string) bool {
	if key == "" {
		return true
	}

	p := "/" + key

	return path == p || strings.HasPrefix(path, p+"/")
}
