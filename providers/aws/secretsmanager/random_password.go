package secretsmanager

import (
	"context"
	"crypto/rand"
	"math/big"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

var _ driver.PasswordGenerator = (*Mock)(nil)

// defaultPasswordLength is GetRandomPassword's default when PasswordLength is
// unset, matching the real service.
const defaultPasswordLength = 32

// maxPasswordLength is GetRandomPassword's documented maximum PasswordLength.
// A larger request is a ValidationException in the real service.
const maxPasswordLength = 4096

// passwordClasses returns the included character classes for a
// GetRandomPassword request, each already stripped of ExcludeCharacters, in the
// order lower, upper, digit, punctuation, space. Empty classes are omitted.
func passwordClasses(cfg *driver.PasswordConfig) []string {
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
		{lower, cfg.ExcludeLowercase},
		{upper, cfg.ExcludeUppercase},
		{digit, cfg.ExcludeNumbers},
		{punct, cfg.ExcludePunctuation},
		{space, !cfg.IncludeSpace},
	}

	var classes []string

	for _, c := range candidates {
		if c.exclude {
			continue
		}

		if s := stripExcluded(c.set, cfg.ExcludeCharacters); s != "" {
			classes = append(classes, s)
		}
	}

	return classes
}

// GetRandomPassword generates a password honoring GetRandomPassword's character-set
// toggles. When RequireEachIncludedType is set the result is guaranteed to carry
// at least one character from every included class, and a length shorter than
// the number of included classes is rejected.
func (*Mock) GetRandomPassword(_ context.Context, cfg driver.PasswordConfig) (string, error) {
	classes := passwordClasses(&cfg)
	if len(classes) == 0 {
		return "", errors.New(errors.InvalidArgument, "no characters available to generate password")
	}

	length := cfg.Length
	if length == 0 {
		length = defaultPasswordLength
	}

	// Real GetRandomPassword bounds PasswordLength to 1-4096
	// (ValidationException outside it); enforce the same bounds so an
	// oversized length can't drive an unbounded allocation and an explicit
	// negative length isn't silently treated as unset.
	if length < 0 || length > maxPasswordLength {
		return "", errors.Newf(errors.InvalidArgument,
			"PasswordLength must be between 1 and %d", maxPasswordLength)
	}

	if cfg.RequireEachIncludedType && length < int64(len(classes)) {
		return "", errors.New(errors.InvalidArgument,
			"PasswordLength too short to include one of each required character type")
	}

	out, err := buildPassword(classes, length, cfg.RequireEachIncludedType)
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
		return 0, errors.New(errors.Internal, "random source failure")
	}

	return runes[n.Int64()], nil
}

// shuffleRunes performs a Fisher-Yates shuffle so the guaranteed seed characters
// aren't clustered at the front.
func shuffleRunes(r []rune) error {
	for i := len(r) - 1; i > 0; i-- {
		j, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			return errors.New(errors.Internal, "random source failure")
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
