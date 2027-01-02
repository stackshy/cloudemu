package iam

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"net/http"
	"sort"
	"strings"
	"time"

	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// certSerialBytes is the certificate serial length Google uses (8 bytes).
const certSerialBytes = 8

const rsaAlgorithm = "RSA"

type publicKeyFormat int

const (
	formatX509 publicKeyFormat = iota
	formatRaw
	formatJWK
)

// publicKeyPrefixes are the www.googleapis.com paths that publish the public
// keys of a service account, each followed by the account email.
//
//nolint:gochecknoglobals // static lookup table
var publicKeyPrefixes = map[string]publicKeyFormat{
	"/service_accounts/v1/metadata/x509/": formatX509,
	"/service_accounts/v1/metadata/raw/":  formatRaw,
	"/service_accounts/v1/metadata/jwk/":  formatJWK,
	"/service_accounts/v1/jwk/":           formatJWK,
	"/robot/v1/metadata/x509/":            formatX509,
	"/robot/v1/metadata/raw/":             formatRaw,
	"/robot/v1/metadata/jwk/":             formatJWK,
}

// IsPublicKeyPath reports whether path publishes service-account public keys.
// Google serves these without credentials.
func IsPublicKeyPath(path string) bool {
	_, _, ok := parsePublicKeyPath(path)

	return ok
}

func parsePublicKeyPath(path string) (format publicKeyFormat, email string, ok bool) {
	i := strings.LastIndex(path, "/")
	if i < 0 {
		return 0, "", false
	}

	format, ok = publicKeyPrefixes[path[:i+1]]
	email = path[i+1:]

	return format, email, ok && strings.Contains(email, "@")
}

// publishedKey is one enabled key of an account, with the private half that
// self-signs its certificate.
type publishedKey struct {
	id        string
	keyType   string
	priv      *rsa.PrivateKey
	createdAt string
}

type rawPublicKey struct {
	Algorithm string `json:"algorithm"`
	KeyID     string `json:"keyid"`
	Modulus   string `json:"modulus"`
	Exponent  string `json:"exponent"`
}

type jsonWebKey struct {
	Alg string `json:"alg"`
	E   string `json:"e"`
	Kid string `json:"kid"`
	Kty string `json:"kty"`
	N   string `json:"n"`
	Use string `json:"use"`
}

// servePublicKeys answers the public key endpoints. Like Google, it answers 404
// for an unknown account and for any method but GET.
func (h *Handler) servePublicKeys(w http.ResponseWriter, r *http.Request) {
	format, email, ok := parsePublicKeyPath(r.URL.Path)
	if !ok || r.Method != http.MethodGet {
		writePublicKeysNotFound(w)
		return
	}

	keys, err := h.publishedKeys(r.Context(), email)
	if err != nil {
		writePublicKeysNotFound(w)
		return
	}

	switch format {
	case formatRaw:
		writeRawKeys(w, keys)
	case formatJWK:
		writeJWKs(w, keys)
	case formatX509:
		writeCertificates(w, email, keys)
	}
}

func writePublicKeysNotFound(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, "NOT_FOUND", "Requested entity was not found.")
}

// publishedKeys returns the account's enabled keys in key id order. It creates
// the Google-managed key when missing, so a verifier that caches the answer
// before the first signature already holds the key that will sign.
func (h *Handler) publishedKeys(ctx context.Context, email string) ([]publishedKey, error) {
	if _, _, err := h.ensureSystemKey(ctx, email); err != nil {
		return nil, err
	}

	keys, err := h.iam.ListAccessKeys(ctx, email)
	if err != nil {
		return nil, err
	}

	out := make([]publishedKey, 0, len(keys))

	for i := range keys {
		if pk, ok := h.toPublishedKey(&keys[i]); ok {
			out = append(out, pk)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })

	return out, nil
}

func (h *Handler) toPublishedKey(k *iamdriver.AccessKeyInfo) (publishedKey, bool) {
	priv := privateKeyFromPEM(k.SecretAccessKey)
	if priv == nil || h.isKeyDisabled(k.AccessKeyID) {
		return publishedKey{}, false
	}

	return newPublishedKey(k, priv), true
}

func newPublishedKey(k *iamdriver.AccessKeyInfo, priv *rsa.PrivateKey) publishedKey {
	return publishedKey{id: k.AccessKeyID, keyType: keyTypeOf(k.SecretAccessKey), priv: priv, createdAt: k.CreatedAt}
}

func writeRawKeys(w http.ResponseWriter, keys []publishedKey) {
	out := make([]rawPublicKey, 0, len(keys))

	for i := range keys {
		n, e := publicNumbers(&keys[i].priv.PublicKey)
		out = append(out, rawPublicKey{
			Algorithm: rsaAlgorithm,
			KeyID:     keys[i].id,
			Modulus:   base64.StdEncoding.EncodeToString(n),
			Exponent:  base64.StdEncoding.EncodeToString(e),
		})
	}

	writeJSON(w, map[string]any{"keyvalues": out})
}

func writeJWKs(w http.ResponseWriter, keys []publishedKey) {
	out := make([]jsonWebKey, 0, len(keys))

	for i := range keys {
		n, e := publicNumbers(&keys[i].priv.PublicKey)
		out = append(out, jsonWebKey{
			Alg: "RS256",
			E:   base64.RawURLEncoding.EncodeToString(e),
			Kid: keys[i].id,
			Kty: rsaAlgorithm,
			N:   base64.RawURLEncoding.EncodeToString(n),
			Use: "sig",
		})
	}

	writeJSON(w, map[string]any{"keys": out})
}

func writeCertificates(w http.ResponseWriter, email string, keys []publishedKey) {
	out := make(map[string]string, len(keys))

	for i := range keys {
		cert, err := certificatePEM(email, &keys[i])
		if err != nil {
			writeError(w, http.StatusInternalServerError, "INTERNAL", "could not build the certificate")
			return
		}

		out[keys[i].id] = cert
	}

	writeJSON(w, out)
}

func publicNumbers(pub *rsa.PublicKey) (n, e []byte) {
	return pub.N.Bytes(), big.NewInt(int64(pub.E)).Bytes()
}

// certificatePEM self-signs the key's certificate. Every input is stored with
// the key and PKCS#1 v1.5 signatures are deterministic, so repeated calls return
// the same certificate.
func certificatePEM(email string, k *publishedKey) (string, error) {
	notBefore, err := time.Parse(time.RFC3339, k.createdAt)
	if err != nil {
		return "", err
	}

	notAfter, err := time.Parse(time.RFC3339, keyValidBefore(k.keyType, k.createdAt))
	if err != nil {
		return "", err
	}

	tmpl := x509.Certificate{
		SerialNumber:          certSerial(k.id),
		Subject:               pkix.Name{CommonName: strings.ReplaceAll(email, "@", ".")},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		SignatureAlgorithm:    x509.SHA256WithRSA,
	}

	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &k.priv.PublicKey, k.priv)
	if err != nil {
		return "", err
	}

	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), nil
}

// certSerial derives a positive certificate serial from the hex key id.
func certSerial(keyID string) *big.Int {
	raw, err := hex.DecodeString(keyID)
	if err != nil {
		raw = []byte(keyID)
	}

	if len(raw) > certSerialBytes {
		raw = raw[:certSerialBytes]
	}

	return new(big.Int).Add(new(big.Int).SetBytes(raw), big.NewInt(1))
}

// addPublicKey supplies only the public material explicitly requested by keys.get.
func addPublicKey(w http.ResponseWriter, out *serviceAccountKey, email string, k *iamdriver.AccessKeyInfo, format string) bool {
	const (
		x509PEM = "TYPE_X509_PEM_FILE"
		rawKey  = "TYPE_RAW_PUBLIC_KEY"
	)

	switch format {
	case "", "TYPE_NONE":
		return true
	case x509PEM, rawKey:
	default:
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid value for publicKeyType: "+format)
		return false
	}

	priv := privateKeyFromPEM(k.SecretAccessKey)
	if priv == nil {
		writeError(w, http.StatusBadRequest, "FAILED_PRECONDITION", "Public key material is unavailable.")
		return false
	}

	var (
		data []byte
		err  error
	)

	if format == x509PEM {
		pk := newPublishedKey(k, priv)

		var cert string
		cert, err = certificatePEM(email, &pk)
		data = []byte(cert)
	} else {
		data, err = x509.MarshalPKIXPublicKey(&priv.PublicKey)
	}

	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "Could not encode the public key.")
		return false
	}

	out.PublicKeyData = base64.StdEncoding.EncodeToString(data)

	return true
}
