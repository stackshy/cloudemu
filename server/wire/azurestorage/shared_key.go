package azurestorage

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Service is the letter the ss parameter of an account SAS names a storage
// service with.
type Service string

// The storage services with a data plane here.
const (
	BlobService  Service = "b"
	QueueService Service = "q"
	TableService Service = "t"
)

// name is the service in the canonicalized resource of a service SAS.
func (s Service) name() string {
	return map[Service]string{BlobService: "blob", QueueService: "queue", TableService: "table"}[s]
}

// The authorization schemes signed with an account key.
const (
	schemeSharedKey     = "SharedKey"
	schemeSharedKeyLite = "SharedKeyLite"
)

const (
	headerDate   = "Date"
	headerMSDate = "X-Ms-Date"
	paramComp    = "comp"
)

// SharedKey is the credential of an "Authorization: SharedKey" or
// "SharedKeyLite" header.
type SharedKey struct {
	Account   string
	Signature string
	Lite      bool
}

// ParseSharedKey reads the SharedKey credential of r. ok is false when the
// header is absent, of another scheme or malformed.
func ParseSharedKey(r *http.Request) (k SharedKey, ok bool) {
	scheme, value, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if scheme != schemeSharedKey && scheme != schemeSharedKeyLite {
		return k, false
	}

	account, sig, ok := strings.Cut(strings.TrimSpace(value), ":")

	return SharedKey{Account: account, Signature: sig, Lite: scheme == schemeSharedKeyLite}, ok && account != "" && sig != ""
}

// SignedDate is the date a SharedKey signature covers: x-ms-date, else Date.
func SignedDate(r *http.Request) string {
	if d := r.Header.Get(headerMSDate); d != "" {
		return d
	}

	return r.Header.Get(headerDate)
}

// Signs reports whether k is the signature of r for service svc made with
// key, a base64 account key.
// https://learn.microsoft.com/en-us/rest/api/storageservices/authorize-with-shared-key
func (k SharedKey) Signs(r *http.Request, svc Service, key string) bool {
	return equalSignature(Sign(key, k.stringToSign(r, svc)), k.Signature)
}

func (k SharedKey) stringToSign(r *http.Request, svc Service) string {
	switch {
	case svc == TableService && k.Lite:
		return join(SignedDate(r), compResource(k.Account, r.URL))
	case svc == TableService:
		return join(r.Method, r.Header.Get("Content-MD5"), r.Header.Get("Content-Type"), SignedDate(r), compResource(k.Account, r.URL))
	case k.Lite:
		return join(r.Method, r.Header.Get("Content-MD5"), r.Header.Get("Content-Type"), dateLine(r),
			canonicalHeaders(r.Header)+compResource(k.Account, r.URL))
	}

	length := ""
	if r.ContentLength > 0 {
		length = strconv.FormatInt(r.ContentLength, 10)
	}

	return join(r.Method, r.Header.Get("Content-Encoding"), r.Header.Get("Content-Language"), length,
		r.Header.Get("Content-MD5"), r.Header.Get("Content-Type"), dateLine(r), r.Header.Get("If-Modified-Since"),
		r.Header.Get("If-Match"), r.Header.Get("If-None-Match"), r.Header.Get("If-Unmodified-Since"), r.Header.Get("Range"),
		canonicalHeaders(r.Header)+canonicalResource(k.Account, r.URL))
}

// dateLine is the Date line of blob and queue signatures: empty when x-ms-date
// is set, which is signed with the other x-ms- headers.
func dateLine(r *http.Request) string {
	if r.Header.Get(headerMSDate) != "" {
		return ""
	}

	return r.Header.Get(headerDate)
}

// canonicalHeaders holds one line for every x-ms- header, by name.
func canonicalHeaders(h http.Header) string {
	lines := make([]string, 0, len(h))

	for name, values := range h {
		if name = strings.ToLower(name); strings.HasPrefix(name, "x-ms-") {
			lines = append(lines, name+":"+strings.TrimSpace(strings.Join(values, ","))+"\n")
		}
	}

	slices.Sort(lines)

	return strings.Join(lines, "")
}

// canonicalResource is the account, the encoded path and every query
// parameter on a line of its own.
func canonicalResource(account string, u *url.URL) string {
	params := map[string][]string{}

	for name, values := range u.Query() {
		name = strings.ToLower(name)
		params[name] = append(params[name], values...)
	}

	names := make([]string, 0, len(params))
	for name := range params {
		names = append(names, name)
	}

	slices.Sort(names)

	var b strings.Builder

	b.WriteString(resourcePath(account, u))

	for _, name := range names {
		slices.Sort(params[name])
		b.WriteString("\n" + name + ":" + strings.Join(params[name], ","))
	}

	return b.String()
}

// compResource is the short form of the table service and of SharedKeyLite:
// only the comp parameter is signed.
func compResource(account string, u *url.URL) string {
	if comp := u.Query().Get(paramComp); comp != "" {
		return resourcePath(account, u) + "?" + paramComp + "=" + comp
	}

	return resourcePath(account, u)
}

func resourcePath(account string, u *url.URL) string {
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}

	return "/" + account + path
}

// Sign returns the base64 HMAC-SHA256 of toSign under key, a base64 account
// key. A key that is no base64 is used as it is.
func Sign(key, toSign string) string {
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		raw = []byte(key)
	}

	mac := hmac.New(sha256.New, raw)
	_, _ = mac.Write([]byte(toSign))

	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func equalSignature(want, got string) bool { return hmac.Equal([]byte(want), []byte(got)) }

func join(fields ...string) string { return strings.Join(fields, "\n") }
