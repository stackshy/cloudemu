package seed

import (
	"errors"
	"fmt"
	"slices"
)

// OfflineTokens takes the offline tokens of the fixtures. The OCM provider of
// AWS implements it.
type OfflineTokens interface {
	SeedOfflineToken(token string) error
}

var (
	errNoOCMDriver  = errors.New("fixtures declare ocmOfflineTokens but Target.OCM is nil")
	errOfflineToken = errors.New("ocmOfflineTokens: an empty token")
)

func validateOfflineTokens(tokens []string, d OfflineTokens) error {
	if len(tokens) > 0 && d == nil {
		return errNoOCMDriver
	}

	if slices.Contains(tokens, "") {
		return errOfflineToken
	}

	return nil
}

func applyOfflineTokens(tokens []string, d OfflineTokens) error {
	for i, token := range tokens {
		if err := d.SeedOfflineToken(token); err != nil {
			return fmt.Errorf("seed OCM offline token %d: %w", i, err)
		}
	}

	return nil
}
