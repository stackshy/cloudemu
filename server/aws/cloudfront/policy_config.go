package cloudfront

import (
	"encoding/xml"
	"fmt"

	cfdriver "github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", cfdriver.ErrInvalidArgument, fmt.Sprintf(format, args...))
}

// decodeConfig decodes a config body into v. The root element is
// pinned by v's XMLName, so a body with another root is rejected.
func decodeConfig(body []byte, v any) error {
	if err := xml.Unmarshal(body, v); err != nil {
		return fmt.Errorf("%w: %w", cfdriver.ErrMalformedXML, err)
	}

	return nil
}

// policyConfig is what every policy config holds besides the fields of its kind.
type policyConfig struct {
	Name    string `xml:"Name"`
	Comment string `xml:"Comment"`
	Inner   []byte `xml:",innerxml"`
}

func (c *policyConfig) input() *cfdriver.PolicyInput {
	return &cfdriver.PolicyInput{Name: c.Name, Comment: c.Comment, ConfigXML: c.Inner}
}

func decodeCachePolicy(body []byte) (*cfdriver.PolicyInput, error) {
	var c struct {
		XMLName xml.Name `xml:"CachePolicyConfig"`
		policyConfig
	}

	err := decodeConfig(body, &c)

	return c.input(), err
}

func decodeOriginRequestPolicy(body []byte) (*cfdriver.PolicyInput, error) {
	var c struct {
		XMLName xml.Name `xml:"OriginRequestPolicyConfig"`
		policyConfig
	}

	err := decodeConfig(body, &c)

	return c.input(), err
}

func decodeResponseHeadersPolicy(body []byte) (*cfdriver.PolicyInput, error) {
	var c struct {
		XMLName xml.Name `xml:"ResponseHeadersPolicyConfig"`
		policyConfig
	}

	err := decodeConfig(body, &c)

	return c.input(), err
}
