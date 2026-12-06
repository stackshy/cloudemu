package sigv4

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"

	"github.com/stackshy/cloudemu/v2/config"
)

const s3ControlTagsURL = "http://example.local/v20180820/tags/arn%3Aaws%3As3%3A%3A%3Abucket"

// signS3 signs r for service s3 with the path escaped once (escapeTwice=false,
// as the S3 client signs) or twice (as the S3 Control client signs).
func signS3(t *testing.T, r *http.Request, escapeTwice bool) {
	t.Helper()

	sum := sha256.Sum256(nil)
	creds := aws.Credentials{AccessKeyID: testAKID, SecretAccessKey: testSecret}
	signer := v4.NewSigner(func(o *v4.SignerOptions) { o.DisableURIPathEscaping = !escapeTwice })

	if err := signer.SignHTTP(r.Context(), creds, r, hex.EncodeToString(sum[:]), "s3", "us-east-1", time.Now()); err != nil {
		t.Fatalf("sign: %v", err)
	}
}

// TestVerifyS3ControlPathEncoding checks an S3 Control request is verified
// with the path escaped twice only when it signs the account header, so a
// signature cannot be moved between the S3 and S3 Control encodings.
func TestVerifyS3ControlPathEncoding(t *testing.T) {
	tests := []struct {
		name        string
		escapeTwice bool
		header      bool // set X-Amz-Account-Id before signing
		addAfter    bool // set X-Amz-Account-Id after signing (unsigned)
		wantOK      bool
	}{
		{name: "S3 Control signs the account header", escapeTwice: true, header: true, wantOK: true},
		{name: "S3 path-style request without the header", escapeTwice: false, wantOK: true},
		{name: "an unsigned account header is rejected", escapeTwice: true, addAfter: true},
		{name: "S3 Control signature without the header", escapeTwice: true},
		{name: "S3 signature with a signed account header", escapeTwice: false, header: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, err := http.NewRequest(http.MethodGet, s3ControlTagsURL, http.NoBody)
			if err != nil {
				t.Fatal(err)
			}

			if tc.header {
				r.Header.Set("X-Amz-Account-Id", "000000000000")
			}

			signS3(t, r, tc.escapeTwice)

			if tc.addAfter {
				r.Header.Set("X-Amz-Account-Id", "000000000000")
			}

			_, aerr := Verify(r, nil, lookupOK(testSecret), config.RealClock{})
			if gotOK := aerr == nil; gotOK != tc.wantOK {
				t.Fatalf("Verify ok = %v (%v), want %v", gotOK, aerr, tc.wantOK)
			}
		})
	}
}
