package vault

import (
	"errors"
	"fmt"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// ErrNoEtagMatch marks an if-match precondition that did not hold. It wraps a
// FailedPrecondition, so a portable caller still sees that code.
var ErrNoEtagMatch = errors.New("no etag match")

// newEtag mints the etag a resource carries until its next mutation.
func newEtag() string { return idgen.GenerateID("etag-") }

// checkEtag enforces an if-match precondition against a stored etag. An empty
// want is unconditional, and * matches any etag, as in HTTP.
func checkEtag(current, want string) error {
	if want == "" || want == "*" || want == current {
		return nil
	}

	return fmt.Errorf("%w: %w", ErrNoEtagMatch,
		cerrors.Newf(cerrors.FailedPrecondition, "if-match %s does not match the current etag", want))
}

// vaultMatchLocked is vaultLocked under an if-match precondition.
func (m *Mock) vaultMatchLocked(id, ifMatch string) (*vaultData, error) {
	v, err := m.vaultLocked(id)
	if err != nil {
		return nil, err
	}

	return v, checkEtag(v.Etag, ifMatch)
}

// keyMatchLocked is keyLocked under an if-match precondition.
func (m *Mock) keyMatchLocked(id, ifMatch string) (*keyData, error) {
	k, err := m.keyLocked(id)
	if err != nil {
		return nil, err
	}

	return k, checkEtag(k.Etag, ifMatch)
}

// secretMatchLocked is secretLocked under an if-match precondition.
func (m *Mock) secretMatchLocked(id, ifMatch string) (*secretData, error) {
	s, err := m.secretLocked(id)
	if err != nil {
		return nil, err
	}

	return s, checkEtag(s.Etag, ifMatch)
}

// versionMatching is versionByNumber under an if-match precondition.
func versionMatching(s *secretData, number int64, ifMatch string) (*versionData, error) {
	v, err := versionByNumber(s, number)
	if err != nil {
		return nil, err
	}

	return v, checkEtag(v.Etag, ifMatch)
}

// moveCompartment points a resource's scope at another compartment and returns
// its new etag. Callers hold mu.
func moveCompartment(sc *scope.Scope, etag *string, compartmentID, ifMatch string) (string, error) {
	if compartmentID == "" {
		return "", cerrors.New(cerrors.InvalidArgument, "compartmentId is required")
	}

	if err := checkEtag(*etag, ifMatch); err != nil {
		return "", err
	}

	*sc = scope.Scope{Compartment: compartmentID}
	*etag = newEtag()

	return *etag, nil
}

// fillEtagsLocked gives an etag to every resource restored from a snapshot
// taken before etags were stored.
func (m *Mock) fillEtagsLocked() {
	for _, v := range m.vaults.SortedValues() {
		fillEtag(&v.Etag)
	}

	for _, k := range m.keys.SortedValues() {
		fillEtag(&k.Etag)
	}

	for _, kv := range m.keyVersions.SortedValues() {
		fillEtag(&kv.Etag)
	}

	for _, s := range m.secrets.SortedValues() {
		fillEtag(&s.Etag)

		for _, v := range s.Versions {
			fillEtag(&v.Etag)
		}
	}
}

func fillEtag(etag *string) {
	if *etag == "" {
		*etag = newEtag()
	}
}
