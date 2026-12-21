package sns

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // SNS SignatureVersion 1 is defined as SHA1withRSA
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"strings"
	"time"
)

const (
	// SigningCertPath is the path, on the emulator's AWS endpoint, that serves
	// the certificate http(s) deliveries are signed with. The SigningCertURL of
	// every message points at it.
	SigningCertPath = "/SimpleNotificationService-cloudemu.pem"

	signatureVersion1 = "1"
	signatureVersion2 = "2"

	signerKeyBits     = 2048
	signerCertYears   = 10
	signerCertSubject = "sns.amazonaws.com"
)

// messageSigner signs SNS HTTP messages with an emulator-generated RSA key and
// holds the matching self-signed certificate.
type messageSigner struct {
	key     *rsa.PrivateKey
	certPEM []byte
}

func newMessageSigner(now time.Time) (*messageSigner, error) {
	key, err := rsa.GenerateKey(rand.Reader, signerKeyBits)
	if err != nil {
		return nil, fmt.Errorf("generate signing key: %w", err)
	}

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: signerCertSubject},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(signerCertYears, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("create signing certificate: %w", err)
	}

	return &messageSigner{
		key:     key,
		certPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
	}, nil
}

// sign returns the base64 signature of the string-to-sign: SHA1withRSA for
// SignatureVersion 1, SHA256withRSA for 2.
func (s *messageSigner) sign(stringToSign, version string) (string, error) {
	var (
		hash   crypto.Hash
		digest []byte
	)

	if version == signatureVersion2 {
		sum := sha256.Sum256([]byte(stringToSign))
		hash, digest = crypto.SHA256, sum[:]
	} else {
		sum := sha1.Sum([]byte(stringToSign)) //nolint:gosec // see import
		hash, digest = crypto.SHA1, sum[:]
	}

	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, hash, digest)
	if err != nil {
		return "", fmt.Errorf("sign message: %w", err)
	}

	return base64.StdEncoding.EncodeToString(sig), nil
}

// field is one name/value pair of an SNS string-to-sign.
type field struct{ name, value string }

// stringToSign renders the canonical string SNS signs: each field as
// "Name\nValue\n", in the order the SNS docs list per message type.
func stringToSign(fields []field) string {
	var b strings.Builder

	for _, f := range fields {
		b.WriteString(f.name)
		b.WriteByte('\n')
		b.WriteString(f.value)
		b.WriteByte('\n')
	}

	return b.String()
}
