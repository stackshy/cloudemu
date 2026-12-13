package secretsmanager

import (
	"crypto/rand"
	"encoding/base64"
	"math/big"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// defaultPasswordLength is GetRandomPassword's default when PasswordLength is
// unset, matching the real service.
const defaultPasswordLength = 32

// maxPasswordLength is GetRandomPassword's documented maximum PasswordLength.
// A larger request is a ValidationException in the real service.
const maxPasswordLength = 4096

// isBinary reports whether a request carried its payload as SecretBinary
// (SecretString empty, SecretBinary present).
func isBinary(secretString string, secretBinary []byte) bool {
	return secretString == "" && len(secretBinary) > 0
}

// pageWindow resolves an opaque NextToken + MaxResults into a [start,end) window
// over a stable set of length total, returning the token for the next page
// ("" on the last page). The caller sorts before paginating so the offset token
// stays valid across pages.
func pageWindow(token string, maxResults int32, total int) (start, end int, next string, err error) {
	start, err = decodePageToken(token)
	if err != nil {
		return 0, 0, "", err
	}

	if start > total {
		start = total
	}

	limit := int(maxResults)
	if limit <= 0 {
		limit = total - start
	}

	end = start + limit
	if end >= total {
		return start, total, "", nil
	}

	return start, end, encodePageToken(end), nil
}

func encodePageToken(offset int) string {
	return base64.StdEncoding.EncodeToString([]byte(strconv.Itoa(offset)))
}

func decodePageToken(token string) (int, error) {
	if token == "" {
		return 0, nil
	}

	b, err := base64.StdEncoding.DecodeString(token)
	if err != nil {
		return 0, cerrors.New(cerrors.InvalidArgument, "invalid NextToken")
	}

	n, err := strconv.Atoi(string(b))
	if err != nil || n < 0 {
		return 0, cerrors.New(cerrors.InvalidArgument, "invalid NextToken")
	}

	return n, nil
}

// passwordClasses returns the included character classes for a
// GetRandomPassword request, each already stripped of ExcludeCharacters, in the
// order lower, upper, digit, punctuation, space. Empty classes are omitted.
func passwordClasses(req getRandomPasswordRequest) []string {
	const (
		lower = "abcdefghijklmnopqrstuvwxyz"
		upper = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
		digit = "0123456789"
		punct = "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~"
		space = " "
	)

	candidates := []struct {
		set     string
		exclude bool
	}{
		{lower, req.ExcludeLowercase},
		{upper, req.ExcludeUppercase},
		{digit, req.ExcludeNumbers},
		{punct, req.ExcludePunctuation},
		{space, !req.IncludeSpace},
	}

	var classes []string

	for _, c := range candidates {
		if c.exclude {
			continue
		}

		if s := stripExcluded(c.set, req.ExcludeCharacters); s != "" {
			classes = append(classes, s)
		}
	}

	return classes
}

// randomPassword generates a password honoring GetRandomPassword's character-set
// toggles. When RequireEachIncludedType is set the result is guaranteed to carry
// at least one character from every included class, and a length shorter than
// the number of included classes is rejected.
func randomPassword(req getRandomPasswordRequest) (string, error) {
	classes := passwordClasses(req)
	if len(classes) == 0 {
		return "", cerrors.New(cerrors.InvalidArgument, "no characters available to generate password")
	}

	length := req.PasswordLength
	if length <= 0 {
		length = defaultPasswordLength
	}

	// Real GetRandomPassword caps PasswordLength at 4096 (ValidationException
	// beyond it); enforce the same bound so an oversized length can't drive an
	// unbounded allocation.
	if length > maxPasswordLength {
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"PasswordLength must be between 1 and %d", maxPasswordLength)
	}

	if req.RequireEachIncludedType && length < int64(len(classes)) {
		return "", cerrors.New(cerrors.InvalidArgument,
			"PasswordLength too short to include one of each required character type")
	}

	out, err := buildPassword(classes, length, req.RequireEachIncludedType)
	if err != nil {
		return "", err
	}

	if err := shuffleRunes(out); err != nil {
		return "", err
	}

	return string(out), nil
}

// buildPassword assembles the character slice: when requireEach is set it seeds
// one guaranteed rune from each class, then fills the remainder from the pooled
// classes. The result is unshuffled.
func buildPassword(classes []string, length int64, requireEach bool) ([]rune, error) {
	pool := []rune(strings.Join(classes, ""))
	out := make([]rune, 0, length)

	if requireEach {
		for _, class := range classes {
			c, err := pickRune([]rune(class))
			if err != nil {
				return nil, err
			}

			out = append(out, c)
		}
	}

	for int64(len(out)) < length {
		c, err := pickRune(pool)
		if err != nil {
			return nil, err
		}

		out = append(out, c)
	}

	return out, nil
}

// pickRune returns a uniformly random rune from runes.
func pickRune(runes []rune) (rune, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(len(runes))))
	if err != nil {
		return 0, cerrors.New(cerrors.Internal, "random source failure")
	}

	return runes[n.Int64()], nil
}

// shuffleRunes performs a Fisher-Yates shuffle so the guaranteed seed characters
// aren't clustered at the front.
func shuffleRunes(r []rune) error {
	for i := len(r) - 1; i > 0; i-- {
		j, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			return cerrors.New(cerrors.Internal, "random source failure")
		}

		k := j.Int64()
		r[i], r[k] = r[k], r[i]
	}

	return nil
}

func stripExcluded(pool, exclude string) string {
	if exclude == "" {
		return pool
	}

	var b strings.Builder

	for _, c := range pool {
		if !strings.ContainsRune(exclude, c) {
			b.WriteRune(c)
		}
	}

	return b.String()
}
