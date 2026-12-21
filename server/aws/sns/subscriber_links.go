package sns

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

const (
	signingCertPrefix = "/SimpleNotificationService-"
	signingCertSuffix = ".pem"
)

// isSigningCertPath reports whether path addresses the certificate that http(s)
// deliveries are signed with.
func isSigningCertPath(path string) bool {
	return strings.HasPrefix(path, signingCertPrefix) && strings.HasSuffix(path, signingCertSuffix)
}

// matchesSubscriberLink claims the two GET requests SNS hands subscribers: the
// SubscribeURL (Action=ConfirmSubscription in the query) and the SigningCertURL.
func matchesSubscriberLink(r *http.Request) bool {
	if isSigningCertPath(r.URL.Path) {
		return true
	}

	if err := r.ParseForm(); err != nil {
		return false
	}

	return r.Form.Get("Action") == "ConfirmSubscription"
}

func (h *Handler) serveSigningCert(w http.ResponseWriter) {
	ex, ok := h.extras(w)
	if !ok {
		return
	}

	pem, err := ex.SigningCertificatePEM()
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("Content-Type", "application/x-pem-file")
	_, _ = w.Write(pem)
}

func (h *Handler) putDataProtectionPolicy(w http.ResponseWriter, r *http.Request) {
	ex, ok := h.extras(w)
	if !ok {
		return
	}

	err := ex.PutDataProtectionPolicy(r.Context(),
		topicNameFromARN(r.Form.Get("ResourceArn")), r.Form.Get("DataProtectionPolicy"))
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, putDataProtectionPolicyResponse{
		Xmlns: Namespace, Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) getDataProtectionPolicy(w http.ResponseWriter, r *http.Request) {
	ex, ok := h.extras(w)
	if !ok {
		return
	}

	policy, err := ex.GetDataProtectionPolicy(r.Context(), topicNameFromARN(r.Form.Get("ResourceArn")))
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, getDataProtectionPolicyResponse{
		Xmlns:    Namespace,
		Result:   getDataProtectionPolicyResult{DataProtectionPolicy: policy},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}
