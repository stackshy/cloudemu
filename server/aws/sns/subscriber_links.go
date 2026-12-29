package sns

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

const (
	actionConfirmSubscription = "ConfirmSubscription"
	signingCertPrefix         = "/SimpleNotificationService-"
	signingCertSuffix         = ".pem"
)

// certificateSigner holds the certificate of the deliveries. It is a file the
// server hands out, not an operation of SNS.
type certificateSigner interface {
	SigningCertificatePEM() ([]byte, error)
}

// isSigningCertPath reports whether path addresses the certificate that http(s)
// deliveries are signed with.
func isSigningCertPath(path string) bool {
	return strings.HasPrefix(path, signingCertPrefix) && strings.HasSuffix(path, signingCertSuffix)
}

func (h *Handler) serveSigningCert(w http.ResponseWriter) {
	signer, ok := h.notif.(certificateSigner)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "operation not supported"))
		return
	}

	pem, err := signer.SigningCertificatePEM()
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

// isConfirmLink reports whether r is a SubscribeURL. A subscriber endpoint
// holds no AWS credentials, and real SNS authenticates the link by its token
// alone. It reads the Action that ServeHTTP runs, the first one, so a second
// Action cannot make another operation public.
func isConfirmLink(r *http.Request) bool {
	return r.URL.Query().Get("Action") == actionConfirmSubscription
}
