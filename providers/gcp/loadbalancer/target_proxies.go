package loadbalancer

// Target TCP and SSL proxy and target instance rules.

import "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"

func prepareBackendProxy(res *driver.GCPResource) error {
	if str(res.Body, "service") == "" {
		return requiredField("service")
	}

	if res.Collection == collTargetSSLProxies {
		certs, _ := res.Body[collSSLCertificates].([]any)
		if len(certs) == 0 && str(res.Body, "certificateMap") == "" {
			return requiredField(collSSLCertificates)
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
