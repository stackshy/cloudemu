package elbv2

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

// maxVerifyListeners is the per-load-balancer quota of listeners using mutual
// TLS in verify mode (ALB quotas page, Trust stores).
const maxVerifyListeners = 2

// AdvertiseTrustStoreCaNames values (MutualAuthenticationAttributes reference).
const (
	advertiseCANamesOn  = "on"
	advertiseCANamesOff = "off"
)

// lockForMutualAuth takes the trust store lock when a listener change touches
// mutual authentication, so a trust store cannot be deleted between the check
// that it exists and the listener being stored. The returned func unlocks.
func (m *Mock) lockForMutualAuth(ma *driver.MutualAuth) func() {
	if ma == nil {
		return func() {}
	}

	m.tsMu.Lock()

	return m.tsMu.Unlock
}

// checkMutualAuthListener reports whether a listener can use a mutual TLS mode
// other than off. CreateListener documents MutualAuthentication for "[HTTPS and
// TLS listeners]" and MutualAuthenticationAttributes lists off, passthrough and
// verify for Application Load Balancers but only off and verify for Network Load
// Balancers. The error texts are best-effort; the reference gives none.
func checkMutualAuthListener(lbType, protocol, mode string) error {
	if lbType == lbTypeNetwork {
		if protocol != protocolTLS {
			return errors.Newf(errors.InvalidArgument,
				"Mutual authentication mode '%s' is only supported on TLS listeners of a Network Load Balancer", mode)
		}

		if mode == driver.MutualAuthPassthrough {
			return errors.New(errors.InvalidArgument,
				"Mutual authentication mode 'passthrough' is not supported by Network Load Balancers")
		}

		return nil
	}

	if protocol != protocolHTTPS {
		return errors.Newf(errors.InvalidArgument,
			"Mutual authentication mode '%s' is only supported on HTTPS listeners of an Application Load Balancer", mode)
	}

	return nil
}

// resolveMutualAuth validates a listener's requested mutual TLS configuration
// and returns the value to store. The mode defaults to off, the listener must
// allow the mode (checkMutualAuthListener), and verify needs a trust store. The
// caller holds tsMu.
func (m *Mock) resolveMutualAuth(lb *driver.LBInfo, protocol, listenerARN string, req *driver.MutualAuth) (*driver.MutualAuth, error) {
	out := &driver.MutualAuth{
		Mode: req.Mode, TrustStoreARN: req.TrustStoreARN,
		IgnoreClientCertificateExpiry: req.IgnoreClientCertificateExpiry, AdvertiseCANames: req.AdvertiseCANames,
	}

	if out.Mode == "" {
		out.Mode = driver.MutualAuthOff
	}

	switch out.AdvertiseCANames {
	case "":
		out.AdvertiseCANames = advertiseCANamesOff
	case advertiseCANamesOn, advertiseCANamesOff:
	default:
		return nil, errors.Newf(errors.InvalidArgument,
			"AdvertiseTrustStoreCaNames '%s' must be one of on, off", out.AdvertiseCANames)
	}

	switch out.Mode {
	case driver.MutualAuthOff:
		out.TrustStoreARN = ""
		return out, nil
	case driver.MutualAuthPassthrough, driver.MutualAuthVerify:
	default:
		return nil, errors.Newf(errors.InvalidArgument,
			"Mutual authentication mode '%s' must be one of off, passthrough, verify", out.Mode)
	}

	if err := checkMutualAuthListener(lb.Type, protocol, out.Mode); err != nil {
		return nil, err
	}

	if out.Mode == driver.MutualAuthPassthrough {
		if out.TrustStoreARN != "" {
			return nil, errors.New(errors.InvalidArgument, "A trust store cannot be specified in passthrough mode")
		}

		return out, nil
	}

	return m.attachTrustStore(lb, listenerARN, out)
}

// attachTrustStore finishes verify mode: the trust store must exist and be ready
// and the load balancer must have room for another verify-mode listener.
func (m *Mock) attachTrustStore(lb *driver.LBInfo, listenerARN string, out *driver.MutualAuth) (*driver.MutualAuth, error) {
	if out.TrustStoreARN == "" {
		return nil, errors.New(errors.InvalidArgument, "A trust store must be specified when the mutual authentication mode is verify")
	}

	rec, ok := m.trustStores[out.TrustStoreARN]
	if !ok {
		return nil, trustStoreNotFound(out.TrustStoreARN)
	}

	if err := m.trustStoreReady(rec); err != nil {
		return nil, err
	}

	verify := 0

	all := m.listeners.All()

	for arn := range all {
		li := all[arn]
		if li.LBARN == lb.ARN && arn != listenerARN && li.MutualAuth != nil && li.MutualAuth.Mode == driver.MutualAuthVerify {
			verify++
		}
	}

	if verify >= maxVerifyListeners {
		return nil, invalidConfig("A load balancer supports at most %d listeners in mutual TLS verify mode", maxVerifyListeners)
	}

	out.AssociationStatus = "active"

	return out, nil
}

// cloneMutualAuth copies a mutual authentication value so stored state never
// aliases a caller's.
func cloneMutualAuth(ma *driver.MutualAuth) *driver.MutualAuth {
	if ma == nil {
		return nil
	}

	c := *ma

	return &c
}

// applyModifiedMutualAuth merges a ModifyListener mutual authentication request
// into the listener. A request replaces the configuration; without one, an
// existing verify configuration is kept but must still fit the listener's
// (possibly new) protocol. The caller holds tsMu.
func (m *Mock) applyModifiedMutualAuth(li *driver.ListenerInfo, req *driver.MutualAuth) error {
	if req == nil {
		if li.MutualAuth != nil && li.MutualAuth.Mode != driver.MutualAuthOff {
			return checkMutualAuthListener(m.lbType(li.LBARN), li.Protocol, li.MutualAuth.Mode)
		}

		return nil
	}

	lb, ok := m.lbs.Get(li.LBARN)
	if !ok {
		return errors.Newf(errors.NotFound, "load balancer %q not found", li.LBARN)
	}

	ma, err := m.resolveMutualAuth(&lb, li.Protocol, li.ARN, req)
	if err != nil {
		return err
	}

	li.MutualAuth = ma

	return nil
}
