package keyvault

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"

	"software.sslmate.com/src/go-pkcs12"

	"github.com/stackshy/cloudemu/v2/errors"
)

// Content types a certificate's addressable secret can carry. Key Vault uses
// PKCS#12 when the policy does not name one.
const (
	contentTypePKCS12 = "application/x-pkcs12"
	contentTypePEM    = "application/x-pem-file"
)

// PEM block types read from and written to certificate secrets.
const (
	pemCertificate   = "CERTIFICATE"
	pemPKCS8Key      = "PRIVATE KEY"
	pemPKCS1Key      = "RSA PRIVATE KEY"
	pemECKey         = "EC PRIVATE KEY"
	msgInvalidPKCS12 = "The specified PKCS#12 X.509 certificate content can not be read. " +
		"Please check if certificate is in valid PKCS#12 format."
	msgInvalidPEM = "The specified PEM X.509 certificate content is in an unexpected format. " +
		"Please check if certificate is in valid PEM format."
	msgPEMNoKey = "Private key is not specified in the specified X.509 PEM certificate content. " +
		"Please specify private key in the X.509 PEM certificate content."
	msgKeyMismatch = "The specified X.509 certificate content does not contain a private key matching the certificate."
)

// parsedCert is a certificate read from imported content: the private key,
// the certificate that key belongs to, and the rest of the chain.
type parsedCert struct {
	key   crypto.PrivateKey
	leaf  *x509.Certificate
	chain []*x509.Certificate
}

// resolveContentType applies the PKCS#12 default and rejects anything else
// Key Vault does not issue certificates as.
func resolveContentType(ct string) (string, error) {
	switch ct {
	case "", contentTypePKCS12:
		return contentTypePKCS12, nil
	case contentTypePEM:
		return contentTypePEM, nil
	default:
		return "", errors.Newf(errors.InvalidArgument,
			"Content type %q is not supported. Use application/x-pkcs12 or application/x-pem-file.", ct)
	}
}

// certSecretValue builds the value of a certificate's addressable secret: a
// base64 PFX without a password for PKCS#12, or the PKCS#8 private key
// followed by the certificate chain for PEM.
func certSecretValue(contentType string, key crypto.PrivateKey, leaf *x509.Certificate, chain []*x509.Certificate) ([]byte, error) {
	if contentType == contentTypePEM {
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return nil, err
		}

		var buf bytes.Buffer

		_ = pem.Encode(&buf, &pem.Block{Type: pemPKCS8Key, Bytes: der})

		for _, c := range append([]*x509.Certificate{leaf}, chain...) {
			_ = pem.Encode(&buf, &pem.Block{Type: pemCertificate, Bytes: c.Raw})
		}

		return buf.Bytes(), nil
	}

	pfx, err := pkcs12.LegacyDES.Encode(key, leaf, chain, "")
	if err != nil {
		return nil, err
	}

	out := make([]byte, base64.StdEncoding.EncodedLen(len(pfx)))
	base64.StdEncoding.Encode(out, pfx)

	return out, nil
}

// parseImportedCert reads an ImportCertificate value: base64 PKCS#12
// (decrypted with password) or PEM holding a private key and at least one
// certificate. PEM is taken as text or base64-encoded, which is what the SDKs
// and azurerm send. The certificate whose public key matches the private key
// is the leaf; the rest form the chain.
func parseImportedCert(contentType string, value []byte, password string) (*parsedCert, error) {
	if contentType == contentTypePEM {
		if !bytes.Contains(value, []byte("-----BEGIN")) {
			decoded, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(value)))
			if err != nil {
				return nil, errInvalidPEM()
			}

			value = decoded
		}

		return parsePEMBundle(value)
	}

	raw, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(value)))
	if err != nil {
		return nil, errInvalidPKCS12()
	}

	key, leaf, chain, err := pkcs12.DecodeChain(raw, password)
	if err != nil || !supportedCertKey(key) {
		return nil, errInvalidPKCS12()
	}

	// A PFX may hold the CA before the leaf; the leaf is the certificate the
	// private key belongs to.
	return splitLeaf(key, append([]*x509.Certificate{leaf}, chain...))
}

func errInvalidPKCS12() error {
	return errors.New(errors.InvalidArgument, msgInvalidPKCS12)
}

func errInvalidPEM() error {
	return errors.New(errors.InvalidArgument, msgInvalidPEM)
}

func parsePEMBundle(value []byte) (*parsedCert, error) {
	var (
		key   crypto.PrivateKey
		certs []*x509.Certificate
	)

	rest := value

	for {
		var block *pem.Block

		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}

		switch block.Type {
		case pemCertificate:
			c, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				return nil, errInvalidPEM()
			}

			certs = append(certs, c)
		case pemPKCS8Key, pemPKCS1Key, pemECKey:
			k, err := parsePEMKey(block)
			if err != nil {
				return nil, errInvalidPEM()
			}

			key = k
		}
	}

	if len(certs) == 0 {
		return nil, errInvalidPEM()
	}

	if key == nil {
		return nil, errors.New(errors.InvalidArgument, msgPEMNoKey)
	}

	return splitLeaf(key, certs)
}

func parsePEMKey(block *pem.Block) (crypto.PrivateKey, error) {
	switch block.Type {
	case pemPKCS1Key:
		return x509.ParsePKCS1PrivateKey(block.Bytes)
	case pemECKey:
		return x509.ParseECPrivateKey(block.Bytes)
	}

	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}

	if !supportedCertKey(k) {
		return nil, errInvalidPEM()
	}

	return k, nil
}

// splitLeaf orders certs so the one matching key comes first.
func splitLeaf(key crypto.PrivateKey, certs []*x509.Certificate) (*parsedCert, error) {
	signer, _ := key.(crypto.Signer)

	for i, c := range certs {
		if pub, ok := c.PublicKey.(interface{ Equal(crypto.PublicKey) bool }); ok && pub.Equal(signer.Public()) {
			chain := append(append([]*x509.Certificate{}, certs[:i]...), certs[i+1:]...)
			return &parsedCert{key: key, leaf: c, chain: chain}, nil
		}
	}

	return nil, errors.New(errors.InvalidArgument, msgKeyMismatch)
}

func supportedCertKey(k crypto.PrivateKey) bool {
	switch k.(type) {
	case *rsa.PrivateKey, *ecdsa.PrivateKey:
		return true
	default:
		return false
	}
}

// curveName maps a Go curve to the Key Vault JWK curve name.
func curveName(c elliptic.Curve) string {
	switch c {
	case elliptic.P384():
		return crvP384
	case elliptic.P521():
		return crvP521
	default:
		return crvP256
	}
}
