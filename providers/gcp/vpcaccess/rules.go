package vpcaccess

import (
	"context"
	"encoding/json"
	"math"
	"net"
	"sort"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/gcperr"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	vpcdriver "github.com/stackshy/cloudemu/v2/services/vpcaccess/driver"
)

const (
	maxConnectorIDLen = 25
	connectorPrefix   = 28
	ipv4Bits          = 32

	fieldName          = "name"
	fieldNetwork       = "network"
	fieldIPCIDRRange   = "ipCidrRange"
	fieldSubnet        = "subnet"
	fieldMachineType   = "machineType"
	fieldMinInstances  = "minInstances"
	fieldMaxInstances  = "maxInstances"
	fieldMinThroughput = "minThroughput"
	fieldMaxThroughput = "maxThroughput"
	fieldState         = "state"
	fieldProjects      = "connectedProjects"

	subnetName      = "name"
	subnetProjectID = "projectId"

	subnetNamePath    = fieldSubnet + "." + subnetName
	subnetProjectPath = fieldSubnet + "." + subnetProjectID
	wildcardPath      = "*"

	// CloudEmu has no data plane, so a connector is READY as soon as it exists.
	readyState = "READY"

	// privatePurpose is the purpose of a regular subnet.
	privatePurpose = "PRIVATE"

	defaultMachineType  = "e2-micro"
	defaultMinInstances = 2
	defaultMaxInstances = 10

	// The documented instance counts: 2 to 9 for the minimum, 3 to 10 for the
	// maximum.
	lowestMinInstances  = 2
	highestMinInstances = 9
	lowestMaxInstances  = 3
	highestMaxInstances = 10

	// mbpsPerInstance is the throughput of one e2-micro instance, the unit the
	// throughput fields are expressed in whatever the machine type.
	mbpsPerInstance = 100
)

// scaleBound is one end of a connector's size, which the API expresses both as
// an instance count and as a throughput.
type scaleBound struct {
	instances  string // JSON name of the instance count
	throughput string // JSON name of the throughput
	low, high  int64  // instances the API accepts
	def        int64  // instances when neither is set
}

func minScale() scaleBound {
	return scaleBound{
		instances: fieldMinInstances, throughput: fieldMinThroughput,
		low: lowestMinInstances, high: highestMinInstances, def: defaultMinInstances,
	}
}

func maxScale() scaleBound {
	return scaleBound{
		instances: fieldMaxInstances, throughput: fieldMaxThroughput,
		low: lowestMaxInstances, high: highestMaxInstances, def: defaultMaxInstances,
	}
}

// check refuses a set count or throughput outside what the API accepts.
func (b scaleBound) check(fields map[string]json.RawMessage) error {
	if n := intField(fields, b.instances); n != 0 && (n < b.low || n > b.high) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"invalid connector.%s %d: it must be from %d through %d", b.instances, n, b.low, b.high)
	}

	lowMbps, highMbps := b.low*mbpsPerInstance, b.high*mbpsPerInstance

	if mbps := intField(fields, b.throughput); mbps != 0 &&
		(mbps < lowMbps || mbps > highMbps || mbps%mbpsPerInstance != 0) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"invalid connector.%s %d: it must be a multiple of %d from %d through %d",
			b.throughput, mbps, mbpsPerInstance, lowMbps, highMbps)
	}

	return nil
}

// checkOrder refuses a size whose minimum is not below its maximum.
func checkOrder(low, high int64) error {
	if low < high {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"the connector minimum of %d instances (%d Mbps) must be lower than its maximum of %d instances (%d Mbps)",
		low, low*mbpsPerInstance, high, high*mbpsPerInstance)
}

// checkSize refuses an invalid instance count or throughput of a new connector.
func checkSize(fields map[string]json.RawMessage) error {
	low, high := minScale(), maxScale()

	if err := low.check(fields); err != nil {
		return err
	}

	if err := high.check(fields); err != nil {
		return err
	}

	return checkOrder(low.count(fields), high.count(fields))
}

// checkMachineType refuses a set machine type a connector cannot run on.
func checkMachineType(fields map[string]json.RawMessage) error {
	switch t := stringField(fields, fieldMachineType); t {
	case "", "f1-micro", defaultMachineType, "e2-standard-4":
		return nil
	default:
		return cerrors.Newf(cerrors.InvalidArgument,
			"invalid connector.%s %q: it must be f1-micro, e2-micro or e2-standard-4", fieldMachineType, t)
	}
}

// checkSettings refuses an invalid size or machine type of a new connector.
func checkSettings(fields map[string]json.RawMessage) error {
	if err := checkSize(fields); err != nil {
		return err
	}

	return checkMachineType(fields)
}

// canonicalFieldName maps snake_case spellings accepted by protobuf JSON onto
// their canonical camelCase field names.
func canonicalFieldName(name string) string {
	switch name {
	case "ip_cidr_range":
		return fieldIPCIDRRange
	case "machine_type":
		return fieldMachineType
	case "min_instances":
		return fieldMinInstances
	case "max_instances":
		return fieldMaxInstances
	case "min_throughput":
		return fieldMinThroughput
	case "max_throughput":
		return fieldMaxThroughput
	case "connected_projects":
		return fieldProjects
	case "project_id":
		return subnetProjectID
	default:
		return name
	}
}

func duplicateField(canon, first, second string) error {
	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid JSON payload received. Duplicate field %q (given as %q and %q).", canon, first, second)
}

// normalizeFields checks the names and JSON types of a connector body and
// returns a copy in one form: canonical camelCase keys, integers as plain
// numbers, and no member that is unset (null, empty or zero) or output-only,
// which the API ignores on input. Conflicting alternate spellings (such as
// machineType and machine_type) are rejected deterministically.
func normalizeFields(in map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage, len(in))
	seen := make(map[string]string, len(in))

	for _, k := range sortedKeys(in) {
		canon := canonicalFieldName(k)
		if prev, dup := seen[canon]; dup {
			return nil, duplicateField(canon, prev, k)
		}

		seen[canon] = k

		v, err := normalizeField(k, canon, in[k])
		if err != nil {
			return nil, err
		}

		if v != nil {
			out[canon] = v
		}
	}

	return out, nil
}

// sortedKeys returns the names in order, so that of several bad members the
// same one is always reported.
func sortedKeys(in map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	return keys
}

// normalizeField returns the stored form of one body member, nil when unset.
func normalizeField(rawKey, key string, raw json.RawMessage) (json.RawMessage, error) {
	switch key {
	case fieldName, fieldState, fieldProjects:
		return nil, nil
	case fieldNetwork, fieldIPCIDRRange, fieldMachineType:
		return normalizeString(key, raw)
	case fieldMinInstances, fieldMaxInstances, fieldMinThroughput, fieldMaxThroughput:
		return normalizeInt(key, raw)
	case fieldSubnet:
		return normalizeSubnet(raw)
	default:
		return nil, unknownName("connector", rawKey)
	}
}

func unknownName(parent, key string) error {
	return cerrors.Newf(cerrors.InvalidArgument,
		"Invalid JSON payload received. Unknown name %q at '%s': Cannot find field.", key, parent)
}

func invalidValue(path, kind string, raw json.RawMessage) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Invalid value at 'connector.%s' (%s), %s", path, kind, raw)
}

func normalizeString(path string, raw json.RawMessage) (json.RawMessage, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, invalidValue(path, "TYPE_STRING", raw)
	}

	if s == "" {
		return nil, nil
	}

	return append(json.RawMessage(nil), raw...), nil
}

// normalizeInt accepts what a JSON int32 may look like: a whole decimal
// number, also written as 4.0 or in a string. Go-specific numeric syntax (hex
// floats, underscores) and nonzero fractions that would round to an integer are
// rejected.
func normalizeInt(path string, raw json.RawMessage) (json.RawMessage, error) {
	if isNull(raw) {
		return nil, nil
	}

	text := string(raw)
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, invalidValue(path, "TYPE_INT32", raw)
		}
	}

	n, ok := parseExactInt32(text)
	if !ok {
		return nil, invalidValue(path, "TYPE_INT32", raw)
	}

	if n == 0 {
		return nil, nil
	}

	return intJSON(int64(n)), nil
}

// parseExactInt32 parses a decimal JSON number (optionally with a fraction or
// exponent) that represents an exact int32 without rounding or Go-specific
// syntax such as hex floats or underscores.
func parseExactInt32(s string) (int32, bool) {
	if s == "" {
		return 0, false
	}

	neg := s[0] == '-'
	if neg {
		s = s[1:]
	}

	mantissa, exp, expOverflow, ok := splitExponent(s)
	if !ok {
		return 0, false
	}

	digits, fracLen, ok := parseMantissa(mantissa)
	if !ok {
		return 0, false
	}

	digits = strings.TrimLeft(digits, "0")
	if digits == "" {
		return 0, true
	}

	if expOverflow {
		return 0, false
	}

	trimmed := strings.TrimRight(digits, "0")

	return scaleDigitsToInt32(trimmed, exp+len(digits)-len(trimmed)-fracLen, neg)
}

func splitExponent(s string) (mantissa string, exp int, overflow, ok bool) {
	mantissa, expStr, hasExp := strings.Cut(s, "e")
	if !hasExp {
		mantissa, expStr, hasExp = strings.Cut(s, "E")
	}

	if !hasExp {
		return mantissa, 0, false, true
	}

	exp, overflow, ok = parseExponent(expStr)

	return mantissa, exp, overflow, ok
}

func scaleDigitsToInt32(digits string, exp int, neg bool) (int32, bool) {
	const maxInt32Digits = 10

	if exp < 0 || len(digits)+exp > maxInt32Digits {
		return 0, false
	}

	var val int64
	for i := 0; i < len(digits); i++ {
		val = val*10 + int64(digits[i]-'0')
	}

	for i := 0; i < exp; i++ {
		val *= 10
	}

	if neg {
		val = -val
	}

	if val < math.MinInt32 || val > math.MaxInt32 {
		return 0, false
	}

	return int32(val), true
}

func parseMantissa(s string) (digits string, fracLen int, ok bool) {
	intPart, fracPart, hasFrac := strings.Cut(s, ".")
	if intPart == "" || !allDigits(intPart) {
		return "", 0, false
	}

	if len(intPart) > 1 && intPart[0] == '0' {
		return "", 0, false
	}

	if !hasFrac {
		return intPart, 0, true
	}

	if fracPart == "" || !allDigits(fracPart) {
		return "", 0, false
	}

	return intPart + fracPart, len(fracPart), true
}

func parseExponent(s string) (exp int, overflow, ok bool) {
	if s == "" {
		return 0, false, false
	}

	neg := false
	if s[0] == '+' || s[0] == '-' {
		neg = s[0] == '-'
		s = s[1:]
	}

	if s == "" || !allDigits(s) {
		return 0, false, false
	}

	const maxExp = 1 << 20

	for i := 0; i < len(s); i++ {
		exp = exp*10 + int(s[i]-'0')
		if exp > maxExp {
			return 0, true, true
		}
	}

	if neg {
		exp = -exp
	}

	return exp, false, true
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}

	return true
}

// normalizeSubnet checks the members of the subnet message and returns them
// under their canonical camelCase names, rejecting duplicate spellings.
func normalizeSubnet(raw json.RawMessage) (json.RawMessage, error) {
	if isNull(raw) {
		return nil, nil
	}

	var in map[string]json.RawMessage
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, invalidValue(fieldSubnet, "type.googleapis.com/google.cloud.vpcaccess.v1.Subnet", raw)
	}

	out := make(map[string]json.RawMessage, len(in))
	seen := make(map[string]string, len(in))

	for _, k := range sortedKeys(in) {
		canon := canonicalFieldName(k)
		if prev, dup := seen[canon]; dup {
			return nil, duplicateField(fieldSubnet+"."+canon, prev, k)
		}

		seen[canon] = k

		if canon != subnetName && canon != subnetProjectID {
			return nil, unknownName("connector."+fieldSubnet, k)
		}

		v, err := normalizeString(fieldSubnet+"."+canon, in[k])
		if err != nil {
			return nil, err
		}

		if v != nil {
			out[canon] = v
		}
	}

	if len(out) == 0 {
		return nil, nil
	}

	return json.Marshal(out)
}

func isNull(raw json.RawMessage) bool {
	return len(raw) == 0 || string(raw) == "null"
}

// count returns the instance count fields ask for: the count itself, else the
// one the throughput needs, else the default.
func (b scaleBound) count(fields map[string]json.RawMessage) int64 {
	if n := intField(fields, b.instances); n != 0 {
		return n
	}

	if mbps := intField(fields, b.throughput); mbps != 0 {
		return mbps / mbpsPerInstance
	}

	return b.def
}

// store writes n instances and the matching throughput into fields.
func (b scaleBound) store(fields map[string]json.RawMessage, n int64) {
	fields[b.instances] = intJSON(n)
	fields[b.throughput] = intJSON(n * mbpsPerInstance)
}

// setDefaults fills what the API reports for every connector: the output-only
// fields, the machine type and the size. They are stored once, at create, so
// every later read is the same.
func setDefaults(fields map[string]json.RawMessage) {
	fields[fieldState] = json.RawMessage(`"` + readyState + `"`)
	fields[fieldProjects] = json.RawMessage(`[]`)

	setMachineType(fields, stringField(fields, fieldMachineType))

	for _, b := range []scaleBound{minScale(), maxScale()} {
		b.store(fields, b.count(fields))
	}
}

// setMachineType stores t, or the default when t is empty.
func setMachineType(fields map[string]json.RawMessage, t string) {
	if t == "" {
		t = defaultMachineType
	}

	fields[fieldMachineType] = json.RawMessage(strconv.Quote(t))
}

func intJSON(n int64) json.RawMessage {
	return json.RawMessage(strconv.Itoa(int(n)))
}

// intField reads a top-level integer member of a connector body, 0 when unset.
func intField(fields map[string]json.RawMessage, key string) int64 {
	n, _ := strconv.ParseInt(string(fields[key]), 10, 32)

	return n
}

// validConnectorID reports whether id matches ^[a-z][-a-z0-9]{0,23}[a-z0-9]$:
// 2 to 25 characters, a lowercase letter first, a letter or digit last.
func validConnectorID(id string) bool {
	if len(id) < 2 || len(id) > maxConnectorIDLen || id[len(id)-1] == '-' {
		return false
	}

	for i := 0; i < len(id); i++ {
		if !labelChar(id[i], i == 0) {
			return false
		}
	}

	return true
}

// labelChar reports whether c may appear at its position of the id: a
// lowercase letter anywhere, a digit or dash after the first character.
func labelChar(c byte, first bool) bool {
	if c >= 'a' && c <= 'z' {
		return true
	}

	return !first && (c == '-' || (c >= '0' && c <= '9'))
}

// stringField reads a top-level string member of a connector body.
func stringField(fields map[string]json.RawMessage, key string) string {
	var s string

	if raw, ok := fields[key]; ok {
		_ = json.Unmarshal(raw, &s)
	}

	return s
}

// lastSegment returns the final path segment of a network reference.
func lastSegment(ref string) string {
	for i := len(ref) - 1; i >= 0; i-- {
		if ref[i] == '/' {
			return ref[i+1:]
		}
	}

	return ref
}

// subnetRef is the subnet message of a connector.
type subnetRef struct {
	Name      string `json:"name,omitempty"`
	ProjectID string `json:"projectId,omitempty"`
}

// subnetOf reads a connector's subnet, whose project is the connector's own
// unless it names one. ok is false for a connector on a network and a range.
func subnetOf(project string, fields map[string]json.RawMessage) (ref subnetRef, ok bool) {
	raw, set := fields[fieldSubnet]
	if !set || json.Unmarshal(raw, &ref) != nil {
		return subnetRef{}, false
	}

	if ref.ProjectID == "" {
		ref.ProjectID = project
	}

	return ref, true
}

// checkSubnet enforces what a connector's subnet must be: named without an
// ipCidrRange beside it, and an existing /28 PRIVATE subnet of the connector's
// region. A network beside it is accepted, because gcloud always sends one. It
// reads the VPC, so the caller must not hold the lock.
func (m *Mock) checkSubnet(ctx context.Context, cfg *vpcdriver.Config, fields map[string]json.RawMessage) error {
	ref, ok := subnetOf(cfg.Project, fields)
	if !ok {
		return nil
	}

	if err := checkSubnetRef(ref, fields); err != nil {
		return err
	}

	if m.subnets == nil {
		return nil
	}

	all, err := m.subnets.DescribeSubnets(scope.WithProject(ctx, ref.ProjectID), nil)
	if err != nil {
		return err
	}

	for i := range all {
		if all[i].AvailabilityZone == cfg.Location && subnetNamed(&all[i], ref.Name) {
			return checkSubnetShape(&all[i], ref.Name)
		}
	}

	return cerrors.Newf(cerrors.NotFound, "The resource 'projects/%s/regions/%s/subnetworks/%s' was not found",
		ref.ProjectID, cfg.Location, ref.Name)
}

func checkSubnetRef(ref subnetRef, fields map[string]json.RawMessage) error {
	if ref.Name == "" {
		return cerrors.New(cerrors.InvalidArgument, "connector.subnet.name is required when connector.subnet is set")
	}

	if ref.ProjectID == "-" || ref.ProjectID == "_" {
		return cerrors.Newf(cerrors.InvalidArgument,
			"connector.subnet.projectId %q is invalid: wildcard project IDs are not allowed", ref.ProjectID)
	}

	if cidr := stringField(fields, fieldIPCIDRRange); cidr != "" {
		return cerrors.Newf(cerrors.InvalidArgument,
			"connector.ipCidrRange %q cannot be set together with connector.subnet %q", cidr, ref.Name)
	}

	return nil
}

// subnetNamed reports whether s has the compute name name. A subnet made
// through the Go API without one goes by its ID.
func subnetNamed(s *netdriver.SubnetInfo, name string) bool {
	if tag := s.Tags[netdriver.GCPSubnetNameTag]; tag != "" {
		return tag == name
	}

	return s.ID == name
}

// checkSubnetShape refuses a subnet that is not a /28 or not PRIVATE.
func checkSubnetShape(s *netdriver.SubnetInfo, name string) error {
	if p := s.Tags[netdriver.GCPSubnetPurposeTag]; p != "" && p != privatePurpose {
		return cerrors.Newf(cerrors.InvalidArgument,
			"connector.subnet %q has purpose %s: a connector needs a PRIVATE subnet", name, p)
	}

	_, n, err := net.ParseCIDR(s.CIDRBlock)
	if err == nil {
		if ones, bits := n.Mask.Size(); ones == connectorPrefix && bits == ipv4Bits {
			return nil
		}
	}

	return cerrors.Newf(cerrors.InvalidArgument,
		"connector.subnet %q has the range %s: a connector needs a /28 subnet", name, s.CIDRBlock)
}

// validateCreate checks a new connector's identity and fields, including VPC
// subnet and network checks that read the VPC and must run without m.mu.
func (m *Mock) validateCreate(ctx context.Context, cfg *vpcdriver.Config) (map[string]json.RawMessage, error) {
	if cfg.ID == "" {
		return nil, gcperr.MissingID(connectorsColl)
	}

	if cfg.Location == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "location is required")
	}

	if !validConnectorID(cfg.ID) {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"connector id %q is invalid: it must match ^[a-z][-a-z0-9]{0,23}[a-z0-9]$", cfg.ID)
	}

	fields, err := normalizeFields(cfg.Fields)
	if err != nil {
		return nil, err
	}

	err = checkSettings(fields)
	if err != nil {
		return nil, err
	}

	err = m.checkSubnet(ctx, cfg, fields)
	if err != nil {
		return nil, err
	}

	err = m.checkNetwork(ctx, cfg, fields)
	if err != nil {
		return nil, err
	}

	return fields, nil
}

// checkPlacement checks where a new connector goes against the other
// connectors: nothing else may use its subnet or its range. The caller holds
// the lock.
func (m *Mock) checkPlacement(cfg *vpcdriver.Config, fields map[string]json.RawMessage) error {
	ref, ok := subnetOf(cfg.Project, fields)
	if !ok {
		return m.checkConnectorRange(cfg.Project, fields)
	}

	for _, r := range m.connectors.All() {
		if other, has := subnetOf(r.Project, r.Fields); has && other == ref && r.Location == cfg.Location {
			return cerrors.Newf(cerrors.InvalidArgument,
				"connector.subnet %q is already used by connector %q: each connector needs its own subnet", ref.Name, r.ID)
		}
	}

	return nil
}

// checkNetwork validates the network and range fields of a non-subnet
// connector and, when a NetworkChecker is wired, verifies that the network
// exists and that the range does not overlap a subnetwork. It reads the VPC,
// so the caller must not hold the lock.
func (m *Mock) checkNetwork(ctx context.Context, cfg *vpcdriver.Config, fields map[string]json.RawMessage) error {
	if _, hasSubnet := subnetOf(cfg.Project, fields); hasSubnet {
		return nil
	}

	network, cidr, _, err := parseRangeFields(fields)
	if err != nil {
		return err
	}

	if m.networks == nil {
		return nil
	}

	netProject := scope.FromPath(network)
	if netProject == "" {
		netProject = cfg.Project
	}

	return m.networks.CheckConnectorRangeGCP(scope.WithProject(ctx, netProject), network, cidr)
}

// checkConnectorRange enforces the connector range rules: a network-based
// connector needs a network and an ipCidrRange that is a valid /28, and that
// range may not overlap another connector's range on the same network in the
// project. The caller holds the lock.
func (m *Mock) checkConnectorRange(project string, fields map[string]json.RawMessage) error {
	network, cidr, mine, err := parseRangeFields(fields)
	if err != nil {
		return err
	}

	if id := m.overlappingConnector(project, lastSegment(network), mine); id != "" {
		return cerrors.Newf(cerrors.InvalidArgument, "ipCidrRange %q overlaps the range of connector %q", cidr, id)
	}

	return nil
}

// parseRangeFields validates that a non-subnet connector sets both a network
// and a valid internal /28 ipCidrRange.
func parseRangeFields(fields map[string]json.RawMessage) (network, cidr string, parsed *net.IPNet, err error) {
	network = stringField(fields, fieldNetwork)
	cidr = stringField(fields, fieldIPCIDRRange)

	if lastSegment(network) == "" || cidr == "" {
		return "", "", nil, cerrors.New(cerrors.InvalidArgument,
			"a connector needs either a subnet, or a network and an ipCidrRange")
	}

	mine, err := parseConnectorRange(cidr)
	if err != nil {
		return "", "", nil, err
	}

	return network, cidr, mine, nil
}

// overlappingConnector returns the id of a connector of the project on the same
// network whose range overlaps mine, or "".
func (m *Mock) overlappingConnector(project, network string, mine *net.IPNet) string {
	for _, r := range m.connectors.All() {
		if r.Project != project || lastSegment(stringField(r.Fields, fieldNetwork)) != network {
			continue
		}

		if _, other, err := net.ParseCIDR(stringField(r.Fields, fieldIPCIDRRange)); err == nil &&
			(other.Contains(mine.IP) || mine.Contains(other.IP)) {
			return r.ID
		}
	}

	return ""
}

// parseConnectorRange parses a connector's ipCidrRange, which must be an
// aligned /28.
func parseConnectorRange(cidr string) (*net.IPNet, error) {
	ip, n, err := net.ParseCIDR(cidr)
	if err != nil || !ip.Equal(n.IP) {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "ipCidrRange %q is not a valid CIDR range", cidr)
	}

	if ones, bits := n.Mask.Size(); ones != connectorPrefix || bits != ipv4Bits {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "ipCidrRange %q must be a /28 range", cidr)
	}

	if !internalRange(n.IP) {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"ipCidrRange %q is not a range of internal addresses, for example 10.8.0.0/28", cidr)
	}

	return n, nil
}

// internalRange reports whether ip lies in a private range a VPC subnet can
// use. No range here is smaller than a /28, so the first address decides.
func internalRange(ip net.IP) bool {
	if ip.IsPrivate() {
		return true
	}

	for _, cidr := range []string{
		"100.64.0.0/10",   // shared address space, RFC 6598
		"192.0.0.0/24",    // IETF protocol assignments, RFC 6890
		"192.0.2.0/24",    // documentation, RFC 5737
		"198.51.100.0/24", // documentation, RFC 5737
		"203.0.113.0/24",  // documentation, RFC 5737
		"192.88.99.0/24",  // former 6to4 relay, RFC 7526
		"198.18.0.0/15",   // benchmarking, RFC 2544
		"240.0.0.0/4",     // class E, RFC 5735
	} {
		if _, n, err := net.ParseCIDR(cidr); err == nil && n.Contains(ip) {
			return true
		}
	}

	return false
}

// maskPaths resolves an update mask to the set of fields it covers, a subnet as
// its two members. An empty mask covers the fields set in desired. "*" covers
// every field that can change, and a fixed one only when desired sets it, so
// that a changed value is refused rather than ignored. Output-only paths are
// ignored and any other path is refused.
func maskPaths(mask []string, desired map[string]json.RawMessage) (map[string]bool, error) {
	paths := map[string]bool{}

	if len(mask) == 0 || (len(mask) == 1 && mask[0] == wildcardPath) {
		for f := range desired {
			addPath(paths, f)
		}

		if len(mask) == 1 {
			for _, f := range []string{
				fieldMachineType, fieldMinInstances, fieldMaxInstances, fieldMinThroughput, fieldMaxThroughput,
			} {
				addPath(paths, f)
			}
		}

		return paths, nil
	}

	for _, p := range mask {
		if !addPath(paths, p) {
			return nil, cerrors.Newf(cerrors.InvalidArgument,
				"invalid update_mask path %q: it does not name a field of a connector", p)
		}
	}

	return paths, nil
}

// addPath adds one path to the set. It returns false for an unknown path.
func addPath(paths map[string]bool, path string) bool {
	switch path {
	case fieldName, fieldState, fieldProjects:
	case fieldSubnet:
		paths[subnetNamePath], paths[subnetProjectPath] = true, true
	case fieldNetwork, fieldIPCIDRRange, fieldMachineType, fieldMinInstances, fieldMaxInstances,
		fieldMinThroughput, fieldMaxThroughput, subnetNamePath, subnetProjectPath:
		paths[path] = true
	default:
		return false
	}

	return true
}

// patchFields returns stored with the fields named by paths taken from desired.
func patchFields(project string, stored, desired map[string]json.RawMessage, paths map[string]bool) (
	map[string]json.RawMessage, error,
) {
	if err := checkFixed(project, stored, desired, paths); err != nil {
		return nil, err
	}

	next := vpcdriver.Resource{Fields: stored}.Clone().Fields
	if next == nil {
		next = make(map[string]json.RawMessage)
	}

	if paths[fieldMachineType] {
		if err := checkMachineType(desired); err != nil {
			return nil, err
		}

		setMachineType(next, stringField(desired, fieldMachineType))
	}

	if err := patchSize(next, desired, paths); err != nil {
		return nil, err
	}

	return next, nil
}

// sameNetwork reports whether two network references name the same network,
// comparing the last path segment and the project (defaulting to project when
// a reference omits one).
func sameNetwork(project, from, to string) bool {
	if from == "" && to == "" {
		return true
	}

	if from == "" || to == "" || lastSegment(from) != lastSegment(to) {
		return false
	}

	fromProj := scope.FromPath(from)
	if fromProj == "" {
		fromProj = project
	}

	toProj := scope.FromPath(to)
	if toProj == "" {
		toProj = project
	}

	return fromProj == toProj
}

// checkFixed refuses a change to what is set at creation: the network, the
// range and the subnet. The same value sent back is accepted.
func checkFixed(project string, stored, desired map[string]json.RawMessage, paths map[string]bool) error {
	fromNet, toNet := stringField(stored, fieldNetwork), stringField(desired, fieldNetwork)
	if paths[fieldNetwork] && !sameNetwork(project, fromNet, toNet) {
		return fixedErr(fieldNetwork, fromNet, toNet)
	}

	if from, to := stringField(stored, fieldIPCIDRRange), stringField(desired, fieldIPCIDRRange); paths[fieldIPCIDRRange] && from != to {
		return fixedErr(fieldIPCIDRRange, from, to)
	}

	from, _ := subnetOf(project, stored)
	want, _ := subnetOf(project, desired)
	to := from

	if paths[subnetNamePath] {
		to.Name = want.Name
	}

	if paths[subnetProjectPath] && (want.ProjectID != "" || from.ProjectID != project) {
		to.ProjectID = want.ProjectID
	}

	if from != to {
		return fixedErr(fieldSubnet, from.ProjectID+"/"+from.Name, to.ProjectID+"/"+to.Name)
	}

	return nil
}

func fixedErr(field, from, to string) error {
	return cerrors.Newf(cerrors.InvalidArgument,
		"connector.%s cannot be changed after the connector is created: it is %q, the request has %q", field, from, to)
}

// patchSize applies the masked instance counts and throughput to next.
func patchSize(next, desired map[string]json.RawMessage, paths map[string]bool) error {
	if !paths[fieldMinInstances] && !paths[fieldMinThroughput] && !paths[fieldMaxInstances] && !paths[fieldMaxThroughput] {
		return nil
	}

	low, err := patchCount(minScale(), next, desired, paths)
	if err != nil {
		return err
	}

	high, err := patchCount(maxScale(), next, desired, paths)
	if err != nil {
		return err
	}

	if err := checkOrder(low, high); err != nil {
		return err
	}

	minScale().store(next, low)
	maxScale().store(next, high)

	return nil
}

// patchCount returns the instance count of one bound after a patch: the
// masked one, which can only go up, or the current one when it is not masked.
func patchCount(b scaleBound, stored, desired map[string]json.RawMessage, paths map[string]bool) (int64, error) {
	masked := map[string]json.RawMessage{}

	for _, f := range []string{b.instances, b.throughput} {
		if paths[f] {
			masked[f] = desired[f]
		}
	}

	current := b.count(stored)
	if len(masked) == 0 {
		return current, nil
	}

	if err := b.check(masked); err != nil {
		return 0, err
	}

	n := b.count(masked)
	if n < current {
		return 0, cerrors.Newf(cerrors.InvalidArgument,
			"Decreasing the number of instances for existing connectors is not supported: connector.%s is %d, the request has %d",
			b.instances, current, n)
	}

	return n, nil
}
