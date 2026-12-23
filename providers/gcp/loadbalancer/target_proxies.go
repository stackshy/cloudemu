package loadbalancer

// Target TCP and SSL proxy and target instance rules.

import "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"

const maxProxyCertificates = 15

// prepareTargetPool checks the failover ratio, which needs a backup pool.
func prepareTargetPool(res *driver.GCPResource) error {
	ratio, ok := res.Body["failoverRatio"]
	if !ok || ratio == nil {
		return nil
	}

	if f, isNumber := ratio.(float64); !isNumber || f < 0 || f > 1 || str(res.Body, "backupPool") == "" {
		return invalidField("failoverRatio", ratio)
	}

	return nil
}

func prepareBackendProxy(res *driver.GCPResource) error {
	if str(res.Body, "service") == "" {
		return requiredField("service")
	}

	if res.Collection == collTargetSSLProxies {
		certs, _ := res.Body[collSSLCertificates].([]any)
		if len(certs) == 0 && str(res.Body, "certificateMap") == "" {
			return requiredField(collSSLCertificates)
		}

		if len(certs) > maxProxyCertificates {
			return invalidField(collSSLCertificates, "more than 15 certificates")
		}
	}

	setDefault(res.Body, "proxyHeader", proxyHeaderNone)

	return checkEnum("proxyHeader", str(res.Body, "proxyHeader"), proxyHeaders())
}

func prepareTargetInstance(res *driver.GCPResource) error {
	if str(res.Body, "instance") == "" {
		return requiredField("instance")
	}

	setDefault(res.Body, "natPolicy", "NO_NAT")

	return checkEnum("natPolicy", str(res.Body, "natPolicy"), []string{"NO_NAT"})
}
