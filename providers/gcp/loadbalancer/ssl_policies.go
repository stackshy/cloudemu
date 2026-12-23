package loadbalancer

// SSL policy rules (compute.sslPolicies): profile and TLS version defaults and
// the enabled cipher features each profile gives.

import (
	"slices"

	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

const (
	profileCompatible = "COMPATIBLE"
	profileModern     = "MODERN"
	profileRestricted = "RESTRICTED"
	profileCustom     = "CUSTOM"
)

// SSLPolicyFeatures returns the cipher suites a custom SSL policy may list
// (compute.sslPolicies.listAvailableFeatures).
func SSLPolicyFeatures() []string {
	return profileFeatures(profileCompatible)
}

func profileFeatures(profile string) []string {
	restricted := []string{
		"TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256", "TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384",
		"TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256", "TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256",
		"TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384", "TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256",
	}
	modern := append(slices.Clone(restricted),
		"TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA", "TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA",
		"TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA", "TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA")

	switch profile {
	case profileRestricted:
		return restricted
	case profileModern:
		return modern
	}

	return append(modern,
		"TLS_RSA_WITH_AES_128_GCM_SHA256", "TLS_RSA_WITH_AES_256_GCM_SHA384",
		"TLS_RSA_WITH_AES_128_CBC_SHA", "TLS_RSA_WITH_AES_256_CBC_SHA", "TLS_RSA_WITH_3DES_EDE_CBC_SHA")
}

func prepareSSLPolicy(res *driver.GCPResource) error {
	setDefault(res.Body, "profile", profileCompatible)
	setDefault(res.Body, "minTlsVersion", "TLS_1_0")

	profile := str(res.Body, "profile")

	err := checkEnums(res.Body, map[string][]string{
		"profile":       {profileCompatible, profileModern, profileRestricted, profileCustom, "FIPS_202205"},
		"minTlsVersion": {"TLS_1_0", "TLS_1_1", "TLS_1_2", "TLS_1_3"},
	})
	if err != nil {
		return err
	}

	custom, _ := res.Body["customFeatures"].([]any)

	if profile != profileCustom {
		if len(custom) > 0 {
			return invalidField("customFeatures", "set with profile "+profile)
		}

		res.Body["enabledFeatures"] = anyStrings(profileFeatures(profile))

		return nil
	}

	if len(custom) == 0 {
		return requiredField("customFeatures")
	}

	for _, f := range custom {
		if s, ok := f.(string); !ok || !slices.Contains(SSLPolicyFeatures(), s) {
			return invalidField("customFeatures", f)
		}
	}

	res.Body["enabledFeatures"] = cloneValue(custom)

	return nil
}

func anyStrings(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}

	return out
}
