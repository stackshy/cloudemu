package apigatewayv2

import (
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/apigatewayv2/driver"
)

const trueValue = "true"

const (
	// methodOptions is the method of a CORS preflight.
	methodOptions = "OPTIONS"

	hdrOrigin       = "Origin"
	hdrReqMethod    = "Access-Control-Request-Method"
	hdrReqHeaders   = "Access-Control-Request-Headers"
	hdrAllowOrigin  = "Access-Control-Allow-Origin"
	hdrAllowMethods = "Access-Control-Allow-Methods"
	hdrAllowHeaders = "Access-Control-Allow-Headers"
	hdrAllowCreds   = "Access-Control-Allow-Credentials"
	hdrExpose       = "Access-Control-Expose-Headers"
	hdrMaxAge       = "Access-Control-Max-Age"
)

// header returns the first value of a request header, matched case-insensitively.
func header(h map[string][]string, name string) string {
	for k, v := range h {
		if strings.EqualFold(k, name) && len(v) > 0 {
			return v[0]
		}
	}

	return ""
}

// originAllowed reports whether origin matches one of the configured entries:
// "*", an exact origin, or a "scheme://*" prefix wildcard.
func originAllowed(c *driver.Cors, origin string) bool {
	for _, o := range c.AllowOrigins {
		switch {
		case o == "*", o == origin:
			return true
		case strings.HasSuffix(o, "*") && strings.HasPrefix(origin, strings.TrimSuffix(o, "*")):
			return true
		}
	}

	return false
}

// isPreflight reports an OPTIONS request carrying both Origin and
// Access-Control-Request-Method, the shape API Gateway answers itself when CORS
// is configured.
func isPreflight(in *driver.InvokeInput) bool {
	return in.Method == methodOptions && header(in.Headers, hdrOrigin) != "" && header(in.Headers, hdrReqMethod) != ""
}

// corsHeaders returns the response headers for an allowed origin, nil otherwise.
func corsHeaders(c *driver.Cors, in *driver.InvokeInput, preflight bool) map[string][]string {
	origin := header(in.Headers, hdrOrigin)
	if origin == "" || !originAllowed(c, origin) {
		return nil
	}

	out := map[string][]string{hdrAllowOrigin: {origin}}
	if !c.AllowCredentials && contains(c.AllowOrigins, "*") {
		out[hdrAllowOrigin] = []string{"*"}
	}

	if c.AllowCredentials {
		out[hdrAllowCreds] = []string{trueValue}
	}

	if !preflight {
		if len(c.ExposeHeaders) > 0 {
			out[hdrExpose] = []string{strings.Join(c.ExposeHeaders, ", ")}
		}

		return out
	}

	addPreflightHeaders(out, c, in)

	return out
}

// addPreflightHeaders adds the headers only a preflight response carries.
func addPreflightHeaders(out map[string][]string, c *driver.Cors, in *driver.InvokeInput) {
	if len(c.AllowMethods) > 0 {
		out[hdrAllowMethods] = []string{strings.Join(c.AllowMethods, ", ")}
	}

	if hs := allowedRequestHeaders(c, in); hs != "" {
		out[hdrAllowHeaders] = []string{hs}
	}

	if c.MaxAge > 0 {
		out[hdrMaxAge] = []string{strconv.Itoa(c.MaxAge)}
	}
}

// allowedRequestHeaders is the configured allow list, or the requested headers
// when the configuration allows "*".
func allowedRequestHeaders(c *driver.Cors, in *driver.InvokeInput) string {
	if contains(c.AllowHeaders, "*") {
		return header(in.Headers, hdrReqHeaders)
	}

	return strings.Join(c.AllowHeaders, ", ")
}

func contains(list []string, v string) bool {
	for _, e := range list {
		if e == v {
			return true
		}
	}

	return false
}

// applyCORS replaces any CORS headers the integration returned with the
// configured ones: API Gateway ignores backend CORS headers when CORS is set.
func applyCORS(c *driver.Cors, in *driver.InvokeInput, out *driver.InvokeOutput) {
	for k := range out.Headers {
		if strings.HasPrefix(strings.ToLower(k), "access-control-") {
			delete(out.Headers, k)
		}
	}

	for k, v := range corsHeaders(c, in, false) {
		out.Headers[k] = v
	}
}
