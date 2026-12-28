package azure

import (
	"net/http"
	"net/url"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
)

// copySourcer is the blob handler, which knows the blob a request copies from.
type copySourcer interface {
	CopySource(r *http.Request) (account, container, blob string, u *url.URL)
}

// checkCopySource checks that the caller may read the blob a copy starts from.
// An Entra token, and the key of the same account, open it too; any other
// source needs a SAS or a token of its own, or a public container.
// https://learn.microsoft.com/en-us/rest/api/storageservices/copy-blob#authorization
func (a storageAuthenticator) checkCopySource(r *storageRequest, c *server.Call) error {
	h, ok := handlerAs[copySourcer](c)
	if !ok || r.Method != http.MethodPut || r.Header.Get("X-Ms-Copy-Source") == "" {
		return nil
	}

	account, container, blob, u := h.CopySource(r.Request)
	if container == "" || blob == "" { // the handler refuses a URL that names no blob
		return nil
	}

	src := storageRequest{account: account, path: container + "/" + blob, q: u.Query()}
	src.q.Del("comp") // the handler reads the blob whatever its comp is
	src.Request = (&http.Request{
		Method: http.MethodGet, URL: u, Host: u.Host, Header: http.Header{}, RemoteAddr: r.RemoteAddr,
	}).WithContext(r.Context())

	if token := r.Header.Get("X-Ms-Copy-Source-Authorization"); token != "" {
		src.Header.Set("Authorization", token)
	} else if opens(r, &src) {
		return nil
	}

	err := a.checkSource(&src)
	if cerrors.IsNotFound(err) {
		return cerrors.NewReason(cerrors.NotFound, azurestorage.ReasonCannotVerifyCopySource, "The specified resource does not exist.")
	}

	return err
}

// checkSource checks the credentials in the URL of a copy source.
func (a storageAuthenticator) checkSource(src *storageRequest) error {
	if sas, ok := azurestorage.RequestSAS(src.Request); ok {
		if err := a.checkLimits(src, sas); err != nil {
			return err
		}
	}

	_, err := a.signIn(src)

	return err
}

// opens reports whether the credentials of r read src as well.
func opens(r, src *storageRequest) bool {
	if _, ok := bearerToken(r.Request); ok {
		return true
	}

	_, ok := azurestorage.ParseSharedKey(r.Request)

	return ok && r.accountName() == src.accountName()
}
