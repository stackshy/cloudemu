package loadbalancer

// SSL policy rules (compute.sslPolicies): profile and TLS version defaults and
// the enabled cipher features each profile gives.

import (
	"context"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

const (
	profileCompatible = "COMPATIBLE"
	profileModern     = "MODERN"
	profileRestricted = "RESTRICTED"
	profileCustom     = "CUSTOM"
	profileFIPS       = "FIPS_202205"

	tls12 = "TLS_1_2"
	tls13 = "TLS_1_3"
)

// ListSSLPolicyFeatures implements driver.GCPSSLPolicyCatalog.
func (*Mock) ListSSLPolicyFeatures(context.Context) ([]string, error) {
	return profileFeatures(profileCompatible), nil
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
		"profile":       {profileCompatible, profileModern, profileRestricted, profileCustom, profileFIPS},
		"minTlsVersion": {"TLS_1_0", "TLS_1_1", tls12, tls13},
	})
	if err != nil {
		return err
	}

	if err := checkTLSCombination(profile, str(res.Body, "minTlsVersion")); err != nil {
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
		if s, ok := f.(string); !ok || !slices.Contains(profileFeatures(profileCompatible), s) {
			return invalidField("customFeatures", f)
		}
	}

	res.Body["enabledFeatures"] = cloneValue(custom)

	return nil
}

// checkTLSCombination rejects the profile and version pairs the API does not
// allow: TLS 1.3 needs RESTRICTED, and FIPS_202205 needs TLS 1.2.
func checkTLSCombination(profile, version string) error {
	if (version == tls13 && profile != profileRestricted) || (profile == profileFIPS && version != tls12) {
		return invalidField("minTlsVersion", version+" with profile "+profile)
	}

	return nil
}

func anyStrings(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}

	return out
}
