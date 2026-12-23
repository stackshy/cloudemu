package azurearm

import (
	"net/http"
)

// Headers of an ARM long-running operation reply. Azure-AsyncOperation is kept
// in ARM's spelling.
const (
	asyncOperationHeader = "Azure-AsyncOperation"
	retryAfterHeader     = "Retry-After"
)

// statusProbe is a ResponseWriter that keeps only the status code.
type statusProbe struct {
	header http.Header
	status int
}

func (p *statusProbe) Header() http.Header { return p.header }

func (p *statusProbe) Write(b []byte) (int, error) {
	if p.status == 0 {
		p.status = http.StatusOK
	}

	return len(b), nil
}

func (p *statusProbe) WriteHeader(status int) {
	if p.status == 0 {
		p.status = status
	}
}

// Exists reports whether a GET of r's URL, served by serve, answers 200. A
// createOrUpdate PUT uses it to tell a create from a replace before it writes.
func Exists(r *http.Request, serve http.HandlerFunc) bool {
	get := r.Clone(r.Context())
	get.Method = http.MethodGet
	get.Body = http.NoBody
	get.ContentLength = 0

	probe := &statusProbe{header: http.Header{}}
	serve(probe, get)

	return probe.status == http.StatusOK
}

// putWriter rewrites a createOrUpdate reply the way ARM sends it: 201 when the
// PUT created the resource, 200 when it replaced one, and an
// Azure-AsyncOperation header on either.
type putWriter struct {
	http.ResponseWriter

	created bool
	opURL   string
	wrote   bool
}

// NewPutWriter wraps w for a createOrUpdate PUT. created says whether the
// resource was absent before the request; opURL, when set, is the
// operation-status URL sent in Azure-AsyncOperation on a 200 or 201. Error and
// 202 replies pass through unchanged.
func NewPutWriter(w http.ResponseWriter, created bool, opURL string) http.ResponseWriter {
	return &putWriter{ResponseWriter: w, created: created, opURL: opURL}
}

func (p *putWriter) WriteHeader(status int) {
	if p.wrote {
		return
	}

	p.wrote = true

	if status == http.StatusOK || status == http.StatusCreated {
		if p.created {
			status = http.StatusCreated
		}

		//nolint:staticcheck // handlers may set the header under ARM's spelling, a non-canonical key
		if p.opURL != "" && len(p.Header()[asyncOperationHeader]) == 0 && p.Header().Get(asyncOperationHeader) == "" {
			p.Header()[asyncOperationHeader] = []string{p.opURL}

			// The operation has already finished; tell pollers not to wait.
			if p.Header().Get(retryAfterHeader) == "" {
				p.Header().Set(retryAfterHeader, "0")
			}
		}
	}

	p.ResponseWriter.WriteHeader(status)
}

func (p *putWriter) Write(b []byte) (int, error) {
	if !p.wrote {
		p.WriteHeader(http.StatusOK)
	}

	return p.ResponseWriter.Write(b)
}

// OperationStatusURL is the locations/{location}/operationStatuses URL of an
// operation under provider, on the host the request came in on.
func OperationStatusURL(r *http.Request, subscription, provider, location, opID string) string {
	return requestScheme(r) + "://" + r.Host + "/subscriptions/" + subscription + "/providers/" + provider +
		"/locations/" + location + "/operationStatuses/" + opID + "?api-version=2024-05-01"
}

// requestScheme is the scheme the request came in on.
func requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}

	return "http"
}
