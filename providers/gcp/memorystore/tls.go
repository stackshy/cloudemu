package memorystore

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // the API defines the fingerprint as SHA-1
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
)

const (
	transitServerAuthentication = "SERVER_AUTHENTICATION"
	transitDisabled             = "DISABLED"

	// tlsRedisPort is the port of an instance with in-transit encryption.
	tlsRedisPort = 6378

	// caValidYears is how long a Memorystore certificate authority is valid.
	caValidYears = 10
	caSerialBits = 127
)

// servesTLS reports whether an instance has in-transit encryption.
func servesTLS(spec *driver.RedisSpec) bool {
	return spec != nil && spec.TransitEncryptionMode == transitServerAuthentication
}

// redisPort is the port an instance listens on.
func redisPort(spec *driver.RedisSpec) int {
	if servesTLS(spec) {
		return tlsRedisPort
	}

	return defaultRedisPort
}

// serverCACerts issues the certificate authority of a new instance, none
// without in-transit encryption.
func serverCACerts(spec *driver.RedisSpec, now time.Time) ([]driver.RedisServerCA, error) {
	if !servesTLS(spec) {
		return nil, nil
	}

	ca, err := newServerCA(now)
	if err != nil {
		return nil, errors.Newf(errors.Internal, "create server CA certificate: %v", err)
	}

	return []driver.RedisServerCA{*ca}, nil
}

// newServerCA issues a self-signed CA certificate. Its key is not kept: nothing
// signs with it, since cloudemu does not terminate TLS for Redis.
func newServerCA(now time.Time) (*driver.RedisServerCA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}

	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), caSerialBits))
	if err != nil {
		return nil, err
	}

	// A certificate holds whole seconds.
	notBefore := now.UTC().Truncate(time.Second)
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{Organization: []string{"cloudemu"}, CommonName: "Memorystore for Redis Server CA"},
		NotBefore:             notBefore,
		NotAfter:              notBefore.AddDate(caValidYears, 0, 0),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}

	sum := sha1.Sum(der) //nolint:gosec // see import

	return &driver.RedisServerCA{
		SerialNumber:    serial.String(),
		Cert:            string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		CreateTime:      tmpl.NotBefore.Format(time.RFC3339),
		ExpireTime:      tmpl.NotAfter.Format(time.RFC3339),
		SHA1Fingerprint: hex.EncodeToString(sum[:]),
	}, nil
}
