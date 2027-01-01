package driver

import "net"

const (
	minBucketNameLen = 3
	maxBucketNameLen = 63
)

// ValidS3BucketName reports whether name satisfies S3's general-purpose bucket
// naming rules: 3-63 chars; lowercase letters, digits, hyphens and dots only;
// begins and ends with a letter or digit; no adjacent periods; not formatted as
// an IP address. See
// https://docs.aws.amazon.com/AmazonS3/latest/userguide/bucketnamingrules.html
func ValidS3BucketName(name string) bool {
	if len(name) < minBucketNameLen || len(name) > maxBucketNameLen {
		return false
	}

	if net.ParseIP(name) != nil {
		return false
	}

	for i := 0; i < len(name); i++ {
		if !validS3BucketNameChar(name, i) {
			return false
		}
	}

	return true
}

// validS3BucketNameChar reports whether name[i] is legal at its position: an
// interior-only hyphen/dot (no leading/trailing, no adjacent periods) or a
// lowercase alphanumeric.
func validS3BucketNameChar(name string, i int) bool {
	c := name[i]

	if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
		return true
	}

	if c != '-' && c != '.' {
		return false
	}

	if i == 0 || i == len(name)-1 {
		return false
	}

	return c != '.' || name[i-1] != '.'
}
