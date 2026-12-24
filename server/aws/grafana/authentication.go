package grafana

import (
	"net/http"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

func (h *Handler) updateWorkspaceAuthentication(w http.ResponseWriter, r *http.Request, segs []string) {
	var in driver.UpdateAuthenticationInput
	if !decodeBody(w, r, &in) {
		return
	}

	in.ID = segs[segWorkspace]

	out, err := h.g.UpdateWorkspaceAuthentication(r.Context(), &in)
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, authenticationResponse{Authentication: authenticationDescription(out)})
}

func (h *Handler) describeWorkspaceAuthentication(w http.ResponseWriter, r *http.Request, segs []string) {
	out, err := h.g.DescribeWorkspaceAuthentication(r.Context(), segs[segWorkspace])
	if err != nil {
		writeErr(w, err)

		return
	}

	writeJSON(w, http.StatusOK, authenticationResponse{Authentication: authenticationDescription(out)})
}

// ssoClientID is the placeholder IAM Identity Center client id reported for a
// workspace that uses AWS_SSO. It is a stable computed value.
const ssoClientID = "cloudemu-sso-client"

type authenticationResponse struct {
	Authentication authentication `json:"authentication"`
}

// authentication is an AuthenticationDescription.
type authentication struct {
	Providers []string            `json:"providers"`
	AwsSso    *ssoAuthentication  `json:"awsSso,omitempty"`
	Saml      *samlAuthentication `json:"saml,omitempty"`
}

type ssoAuthentication struct {
	ClientID string `json:"ssoClientId"`
}

type samlAuthentication struct {
	Status        string                    `json:"status"`
	Configuration *driver.SamlConfiguration `json:"configuration,omitempty"`
}

// authenticationDescription renders a workspace's AuthenticationDescription
// object for the authentication operations.
func authenticationDescription(w *driver.Workspace) authentication {
	out := authentication{Providers: orEmptyStrings(w.AuthenticationProviders)}

	if slices.Contains(w.AuthenticationProviders, driver.AuthAWSSSO) {
		out.AwsSso = &ssoAuthentication{ClientID: ssoClientID}
	}

	if slices.Contains(w.AuthenticationProviders, driver.AuthSAML) {
		out.Saml = &samlAuthentication{Status: w.SamlConfigurationStatus, Configuration: w.SamlConfiguration}
	}

	return out
}
