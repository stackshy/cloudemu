package clouddns

import (
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

const (
	maxRoutingItems = 100

	mxFields  = 2
	srvFields = 4
	soaFields = 7
	caaFields = 3
	maxUint8  = 255
	maxUint16 = 65535

	maxCharacterString = 255
	decimalEscape      = 4
	charEscape         = 2

	typeAlias = "ALIAS"
	typeNS    = "NS"
	typeCAA   = "CAA"
	typePTR   = "PTR"
	typeCNAME = "CNAME"
	typeSOA   = "SOA"
	typeTXT   = "TXT"
)

// recordTypes are the record set types Cloud DNS serves.
func recordTypes() []string {
	return strings.Fields("A AAAA ALIAS CAA CNAME DNSKEY DS HTTPS IPSECKEY MX NAPTR NS PTR SOA SPF SRV SSHFP SVCB TLSA TXT")
}

// ValidateRecordSet implements driver.GCPExtras with the package rules.
//
//cloudemu:nointercept a check inside the intercepted record write; no Cloud DNS operation
func (*Mock) ValidateRecordSet(cfg *driver.RecordConfig) error {
	return ValidateRecordSet(cfg)
}

// ValidateRecordSet applies Cloud DNS's record set rules: a known type, rrdata
// in the type's presentation format, and a well-formed routing policy instead
// of (never beside) static rrdatas. The wire layer uses it for drivers without
// the GCP extras.
func ValidateRecordSet(cfg *driver.RecordConfig) error {
	rtype := strings.ToUpper(cfg.Type)
	if !slices.Contains(recordTypes(), rtype) {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for 'entity.change.additions.type': '%s'", cfg.Type)
	}

	if cfg.RoutingPolicy == nil {
		return validateRrdatas(rtype, cfg.Values)
	}

	if len(cfg.Values) > 0 {
		return cerrors.New(cerrors.InvalidArgument, "A record set cannot have both rrdatas and a routingPolicy.")
	}

	p := cloneRouting(cfg.RoutingPolicy)
	p.DropEmptyTargets()

	return validateRouting(rtype, p)
}

func validateRrdatas(rtype string, values []string) error {
	if err := driver.ValidateAddresses(rtype, values); err != nil {
		return err
	}

	if rtype == typeCNAME && len(values) > 1 {
		return cerrors.New(cerrors.InvalidArgument, "A CNAME record set can only have one rrdata.")
	}

	valid := rrdataValidator(rtype)

	for i, v := range values {
		if !valid(v) {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid value for 'entity.change.additions.rrdata[%d]' of type %s: '%s'", i, rtype, v)
		}
	}

	return nil
}

func rrdataValidator(rtype string) func(string) bool {
	switch rtype {
	case typeCNAME, typeNS, typePTR, typeAlias:
		return isFQDN
	case "MX":
		return func(v string) bool { return numbersThenName(v, mxFields) }
	case "SRV":
		return func(v string) bool { return numbersThenName(v, srvFields) }
	case typeSOA:
		return validSOA
	case typeCAA:
		return validCAA
	case typeTXT, "SPF":
		return validText
	default:
		return func(v string) bool { return strings.TrimSpace(v) != "" }
	}
}

// isFQDN reports whether v is a fully qualified name with its trailing dot.
func isFQDN(v string) bool {
	return strings.HasSuffix(v, ".") && !strings.ContainsAny(v, " \t")
}

func isUint(v string, limit int) bool {
	n, err := strconv.Atoi(v)

	return err == nil && n >= 0 && n <= limit
}

// numbersThenName checks "n [n n] target." rrdata such as MX and SRV.
func numbersThenName(v string, fields int) bool {
	parts := strings.Fields(v)
	if len(parts) != fields || !isFQDN(parts[fields-1]) {
		return false
	}

	for _, p := range parts[:fields-1] {
		if !isUint(p, maxUint16) {
			return false
		}
	}

	return true
}

func validSOA(v string) bool {
	parts := strings.Fields(v)
	if len(parts) != soaFields || !isFQDN(parts[0]) || !isFQDN(parts[1]) {
		return false
	}

	for _, p := range parts[2:] {
		if _, err := strconv.ParseUint(p, 10, 32); err != nil {
			return false
		}
	}

	return true
}

// validCAA checks `flags tag value`.
func validCAA(v string) bool {
	parts := strings.SplitN(v, " ", caaFields)
	if len(parts) != caaFields || !isUint(parts[0], maxUint8) || parts[1] == "" || strings.TrimSpace(parts[2]) == "" {
		return false
	}

	for _, c := range []byte(strings.ToLower(parts[1])) {
		if !isLower(c) && !isDigit(c) {
			return false
		}
	}

	_, ok := characterStrings(parts[2])

	return ok
}

// validText checks a TXT or SPF rrdata: balanced quotes and at most 255 bytes in
// each character-string.
func validText(v string) bool {
	lengths, ok := characterStrings(v)

	return ok && v != "" && (len(lengths) == 0 || slices.Max(lengths) <= maxCharacterString)
}

// characterStrings splits rrdata into its quoted or space separated
// character-strings and returns the decoded length of each. ok is false when a
// quote is left open.
func characterStrings(v string) (lengths []int, ok bool) {
	n, quoted, open := 0, false, false
	end := func() {
		if open {
			lengths = append(lengths, n)
		}

		n, open = 0, false
	}

	for i := 0; i < len(v); i++ {
		switch c := v[i]; {
		case c == '"':
			end()

			quoted = !quoted
			open = quoted
		case !quoted && (c == ' ' || c == '\t'):
			end()
		default:
			i += escapeWidth(v[i:]) - 1
			n, open = n+1, true
		}
	}

	end()

	return lengths, !quoted
}

// escapeWidth is the number of input bytes that encode the byte at the start of
// s: 4 for \DDD, 2 for \X, else 1.
func escapeWidth(s string) int {
	switch {
	case s[0] != '\\' || len(s) == 1:
		return 1
	case len(s) >= decimalEscape && isDigit(s[1]) && isDigit(s[2]) && isDigit(s[3]):
		return decimalEscape
	default:
		return charEscape
	}
}

func routingError(msg string) error {
	return cerrors.New(cerrors.InvalidArgument, "Invalid value for 'entity.change.additions.routingPolicy': "+msg)
}

// routingItem is the common shape of a wrr or geo item.
type routingItem struct {
	rrdatas []string
	targets *driver.HealthCheckedTargets
}

func validateRouting(rtype string, p *driver.RoutingPolicy) error {
	set := 0

	for _, present := range []bool{p.WRR != nil, p.Geo != nil, p.PrimaryBackup != nil} {
		if present {
			set++
		}
	}

	if set != 1 {
		return routingError("exactly one of wrr, geo or primaryBackup must be set")
	}

	switch {
	case p.WRR != nil:
		return validateWRR(rtype, p)
	case p.Geo != nil:
		return validateGeo(rtype, p.Geo, p.HealthCheck)
	default:
		return validatePrimaryBackup(rtype, p.PrimaryBackup, p.HealthCheck)
	}
}

func validateWRR(rtype string, p *driver.RoutingPolicy) error {
	items := make([]routingItem, 0, len(p.WRR.Items))

	for _, it := range p.WRR.Items {
		if it.Weight < 0 {
			return routingError("weight must not be negative")
		}

		items = append(items, routingItem{it.Rrdatas, it.HealthCheckedTargets})
	}

	return validateItems(rtype, items, p.HealthCheck)
}

func validateGeo(rtype string, g *driver.GeoPolicy, healthCheck string) error {
	items := make([]routingItem, 0, len(g.Items))

	for _, it := range g.Items {
		if it.Location == "" {
			return routingError("every geo item needs a location")
		}

		items = append(items, routingItem{it.Rrdatas, it.HealthCheckedTargets})
	}

	return validateItems(rtype, items, healthCheck)
}

func validatePrimaryBackup(rtype string, p *driver.PrimaryBackupPolicy, healthCheck string) error {
	if p.PrimaryTargets == nil || p.BackupGeoTargets == nil {
		return routingError("primaryBackup needs primaryTargets and backupGeoTargets")
	}

	if p.TrickleTraffic < 0 || p.TrickleTraffic > 1 {
		return routingError("trickleTraffic must be between 0 and 1")
	}

	if err := validateTargetsChecked(p.PrimaryTargets, healthCheck); err != nil {
		return err
	}

	return validateGeo(rtype, p.BackupGeoTargets, healthCheck)
}

func validateItems(rtype string, items []routingItem, healthCheck string) error {
	if len(items) == 0 || len(items) > maxRoutingItems {
		return routingError("a routing policy needs between 1 and " + strconv.Itoa(maxRoutingItems) + " items")
	}

	for _, it := range items {
		if len(it.rrdatas) == 0 && it.targets == nil {
			return routingError("every item needs rrdatas or healthCheckedTargets")
		}

		if err := validateRrdatas(rtype, it.rrdatas); err != nil {
			return err
		}

		if it.targets != nil {
			if err := validateTargetsChecked(it.targets, healthCheck); err != nil {
				return err
			}
		}
	}

	return nil
}

func validateTargetsChecked(t *driver.HealthCheckedTargets, healthCheck string) error {
	if len(t.ExternalEndpoints) == 0 && len(t.InternalLoadBalancers) == 0 {
		return routingError("healthCheckedTargets needs at least one target")
	}

	if len(t.ExternalEndpoints) > 0 && healthCheck == "" {
		return routingError("externalEndpoints require a healthCheck")
	}

	return nil
}

// cloneRouting deep copies a routing policy.
func cloneRouting(in *driver.RoutingPolicy) *driver.RoutingPolicy {
	if in == nil {
		return nil
	}

	out := *in

	if in.WRR != nil {
		items := slices.Clone(in.WRR.Items)
		for i := range items {
			items[i].Rrdatas = slices.Clone(items[i].Rrdatas)
			items[i].HealthCheckedTargets = cloneTargets(items[i].HealthCheckedTargets)
		}

		out.WRR = &driver.WRRPolicy{Items: items}
	}

	out.Geo = cloneGeo(in.Geo)

	if pb := in.PrimaryBackup; pb != nil {
		out.PrimaryBackup = &driver.PrimaryBackupPolicy{
			PrimaryTargets:   cloneTargets(pb.PrimaryTargets),
			BackupGeoTargets: cloneGeo(pb.BackupGeoTargets),
			TrickleTraffic:   pb.TrickleTraffic,
		}
	}

	out.DropEmptyTargets()

	return &out
}

func cloneGeo(in *driver.GeoPolicy) *driver.GeoPolicy {
	if in == nil {
		return nil
	}

	items := slices.Clone(in.Items)
	for i := range items {
		items[i].Rrdatas = slices.Clone(items[i].Rrdatas)
		items[i].HealthCheckedTargets = cloneTargets(items[i].HealthCheckedTargets)
	}

	return &driver.GeoPolicy{Items: items, EnableFencing: in.EnableFencing}
}

func cloneTargets(in *driver.HealthCheckedTargets) *driver.HealthCheckedTargets {
	if in == nil {
		return nil
	}

	return &driver.HealthCheckedTargets{
		InternalLoadBalancers: slices.Clone(in.InternalLoadBalancers),
		ExternalEndpoints:     slices.Clone(in.ExternalEndpoints),
	}
}
