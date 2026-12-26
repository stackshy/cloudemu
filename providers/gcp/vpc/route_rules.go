package vpc

import (
	"context"
	"encoding/json"
	"net"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	maxRoutePriority       = 65535
	defaultRoutePriority   = 1000
	defaultInternetGateway = "default-internet-gateway"
)

// routeBody is the part of a route body the checks read.
type routeBody struct {
	Network         string `json:"network"`
	DestRange       string `json:"destRange"`
	Priority        *int   `json:"priority"`
	NextHopInstance string `json:"nextHopInstance"`
	NextHopIP       string `json:"nextHopIp"`
	NextHopGateway  string `json:"nextHopGateway"`
	NextHopVPN      string `json:"nextHopVpnTunnel"`
	NextHopILB      string `json:"nextHopIlb"`
}

// CheckGCPRouteInsert applies the checks compute runs on routes.insert that need
// no lookup: a valid name and destRange, a priority in range, exactly one next
// hop and a network. It returns the priority of the route.
func (*Mock) CheckGCPRouteInsert(_ context.Context, name string, body json.RawMessage) (int, error) {
	if err := checkName(name); err != nil {
		return 0, err
	}

	var b routeBody
	if err := json.Unmarshal(body, &b); err != nil {
		return 0, cerrors.New(cerrors.InvalidArgument, "malformed route body")
	}

	if err := checkRouteFields(&b); err != nil {
		return 0, err
	}

	if b.Network == "" {
		return 0, &driver.GCPRequiredFieldError{Field: "resource.network"}
	}

	if b.Priority == nil {
		return defaultRoutePriority, nil
	}

	return *b.Priority, nil
}

// checkRouteFields validates destRange, priority, the single next hop, and its
// IP address or gateway.
func checkRouteFields(b *routeBody) error {
	if _, ok := networkCIDR(b.DestRange); !ok {
		return invalidField("resource.destRange", b.DestRange,
			"Must be an IPv4 or IPv6 CIDR range that starts at its network address.")
	}

	if b.Priority != nil && (*b.Priority < 0 || *b.Priority > maxRoutePriority) {
		return invalidField("resource.priority", strconv.Itoa(*b.Priority), "Must be between 0 and 65535.")
	}

	hops := 0

	for _, v := range []string{b.NextHopInstance, b.NextHopIP, b.NextHopGateway, b.NextHopVPN, b.NextHopILB} {
		if v != "" {
			hops++
		}
	}

	if hops != 1 {
		return cerrors.New(cerrors.InvalidArgument,
			"Exactly one of nextHopInstance, nextHopIp, nextHopVpnTunnel, nextHopGateway or nextHopIlb must be specified.")
	}

	if b.NextHopIP != "" && net.ParseIP(b.NextHopIP) == nil {
		return invalidField("resource.nextHopIp", b.NextHopIP, "Invalid IP address.")
	}

	if b.NextHopGateway != "" && !isInternetGatewayRef(b.NextHopGateway) {
		return invalidField("resource.nextHopGateway", b.NextHopGateway,
			"The only supported gateway is "+defaultInternetGateway+".")
	}

	return nil
}

// isInternetGatewayRef reports whether ref names the default internet gateway,
// by bare name or by partial or full URL.
func isInternetGatewayRef(ref string) bool {
	const partial = "global/gateways/" + defaultInternetGateway

	return ref == defaultInternetGateway || ref == partial || strings.HasSuffix(ref, "/"+partial)
}
