package vpc

import (
	"context"
	"encoding/json"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// ASNs a Cloud Router can use: the RFC 6996 private ranges, and the one public
// ASN Google reserves for Partner Interconnect.
const (
	minPrivateASN16        = 64512
	maxPrivateASN16        = 65534
	minPrivateASN32        = 4200000000
	maxPrivateASN32        = 4294967294
	partnerInterconnectASN = 16550
)

// routerBody is the part of a router body the field checks read.
type routerBody struct {
	Bgp struct {
		Asn json.Number `json:"asn"`
	} `json:"bgp"`
	Nats []struct {
		NatIPAllocateOption string `json:"natIpAllocateOption"`
	} `json:"nats"`
}

// CheckGCPRouterInsert checks the name and fields of a new Cloud Router.
func (*Mock) CheckGCPRouterInsert(_ context.Context, name string, body json.RawMessage) error {
	b, decodeErr := decodeRouterBody(body)
	if decodeErr != nil {
		return decodeErr
	}

	if err := checkName(name); err != nil {
		return err
	}

	if err := checkRouterFields(b); err != nil {
		return err
	}

	_, err := requiredNetwork(body)

	return err
}

// CheckGCPRouterChange checks the body a patch or update sends for a Cloud
// Router. next is the router as the request leaves it, which must stay on the
// network of prior.
func (*Mock) CheckGCPRouterChange(_ context.Context, project string, prior, body, next json.RawMessage) error {
	b, decodeErr := decodeRouterBody(body)
	if decodeErr != nil {
		return decodeErr
	}

	if err := checkRouterFields(b); err != nil {
		return err
	}

	requested, err := requiredNetwork(next)
	if err != nil {
		return err
	}

	if !sameNetwork(requested, bodyNetwork(prior), project) {
		return invalidField("resource.network", requested, "The network of a router cannot be changed.")
	}

	return nil
}

// missingNetwork reports a body that leaves out its required network.
func missingNetwork() error {
	return &driver.GCPRequiredFieldError{Field: "resource.network"}
}

// requiredNetwork returns the network of a body, which must name one.
func requiredNetwork(body json.RawMessage) (string, error) {
	network := bodyNetwork(body)
	if network == "" {
		return "", missingNetwork()
	}

	return network, nil
}

// bodyNetwork returns the network reference of a body, or "".
func bodyNetwork(body json.RawMessage) string {
	var b struct {
		Network string `json:"network"`
	}

	_ = json.Unmarshal(body, &b)

	return b.Network
}

func decodeRouterBody(body json.RawMessage) (*routerBody, error) {
	var b routerBody
	if err := json.Unmarshal(body, &b); err != nil {
		return nil, cerrors.New(cerrors.InvalidArgument, "malformed body")
	}

	return &b, nil
}

// checkRouterFields validates the router fields that need no lookup: the BGP
// ASN and the NAT IP allocation option of each NAT gateway.
func checkRouterFields(b *routerBody) error {
	if asn := b.Bgp.Asn.String(); asn != "" && !validRouterASN(asn) {
		return invalidField("resource.bgp.asn", asn,
			"Must be a private ASN (64512-65534 or 4200000000-4294967294) or 16550.")
	}

	for i := range b.Nats {
		switch opt := b.Nats[i].NatIPAllocateOption; opt {
		case "", "AUTO_ONLY", "MANUAL_ONLY":
		default:
			return invalidField("resource.nats["+strconv.Itoa(i)+"].natIpAllocateOption", opt,
				"Must be AUTO_ONLY or MANUAL_ONLY.")
		}
	}

	return nil
}

// validRouterASN reports whether s is an ASN a Cloud Router can use.
func validRouterASN(s string) bool {
	asn, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return false
	}

	return asn == partnerInterconnectASN ||
		(asn >= minPrivateASN16 && asn <= maxPrivateASN16) ||
		(asn >= minPrivateASN32 && asn <= maxPrivateASN32)
}
