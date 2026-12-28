package cosmosaccount

import (
	"crypto/sha256"
	"encoding/base64"
	"maps"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// Key roles used to derive the four deterministic master keys an account
// exposes. Real Cosmos keys are opaque base64 blobs; the emulator derives them
// from the account name so ListKeys is stable across calls and every key is
// distinct.
const (
	rolePrimary           = "primary"
	roleSecondary         = "secondary"
	rolePrimaryReadonly   = "primary-readonly"
	roleSecondaryReadonly = "secondary-readonly"
)

// keyRole maps the regenerateKey keyKind values to key roles.
func keyRole(kind string) (string, bool) {
	switch strings.ToLower(kind) {
	case "primary":
		return rolePrimary, true
	case "secondary":
		return roleSecondary, true
	case "primaryreadonly":
		return rolePrimaryReadonly, true
	case "secondaryreadonly":
		return roleSecondaryReadonly, true
	default:
		return "", false
	}
}

// accountKey derives a stable, base64 pseudo-key for one role of an account.
// version is how often the key was regenerated; version 0 is the original.
func accountKey(name, role string, versions map[string]int) string {
	seed := name + ":" + role
	if v := versions[role]; v > 0 {
		seed += ":" + strconv.Itoa(v)
	}

	sum := sha256.Sum256([]byte(seed))

	return base64.StdEncoding.EncodeToString(sum[:])
}

// MasterKeys returns the keys of account name that open its data plane:
// readWrite holds the primary and secondary key, readOnly the two that only
// read. attrs is the state of the account, which counts key rotations.
func MasterKeys(name string, attrs *dbdriver.AccountAttributes) (readWrite, readOnly []string) {
	v := attrs.KeyVersions

	return []string{accountKey(name, rolePrimary, v), accountKey(name, roleSecondary, v)},
		[]string{accountKey(name, rolePrimaryReadonly, v), accountKey(name, roleSecondaryReadonly, v)}
}

// keyVersions returns the account's key regeneration counts.
func (h *Handler) keyVersions(r *http.Request, name string) map[string]int {
	if h.attrs == nil {
		return nil
	}

	attrs, err := h.attrs.TableAttributes(r.Context(), name)
	if err != nil {
		return nil
	}

	return attrs.KeyVersions
}

// regenerateKey rotates one of the account's four keys. Real Azure runs it as
// a long-running operation; the emulator completes it inline with an empty
// 200 so the SDK poller finishes on the first response.
func (h *Handler) regenerateKey(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body armRegenerateKey
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	role, ok := keyRole(body.KeyKind)
	if !ok {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonBadRequest,
			"Invalid keyKind '"+body.KeyKind+"'. Valid values are primary, secondary, primaryReadonly and secondaryReadonly."))

		return
	}

	if h.attrs != nil {
		if _, err := h.attrs.UpdateTableAttributes(r.Context(), rp.ResourceName,
			func(cur dbdriver.AccountAttributes) dbdriver.AccountAttributes {
				next := maps.Clone(cur.KeyVersions)
				if next == nil {
					next = make(map[string]int, 1)
				}

				next[role]++
				cur.KeyVersions = next

				return cur
			}); err != nil {
			azurearm.WriteCErr(w, err)
			return
		}
	}

	w.WriteHeader(http.StatusOK)
}

// listKeysResult builds the DatabaseAccountListKeysResult (all four keys).
func listKeysResult(name string, v map[string]int) armListKeysResult {
	return armListKeysResult{
		PrimaryMasterKey:           accountKey(name, rolePrimary, v),
		SecondaryMasterKey:         accountKey(name, roleSecondary, v),
		PrimaryReadonlyMasterKey:   accountKey(name, rolePrimaryReadonly, v),
		SecondaryReadonlyMasterKey: accountKey(name, roleSecondaryReadonly, v),
	}
}

// readOnlyKeysResult builds the DatabaseAccountListReadOnlyKeysResult.
func readOnlyKeysResult(name string, v map[string]int) armReadOnlyKeysResult {
	return armReadOnlyKeysResult{
		PrimaryReadonlyMasterKey:   accountKey(name, rolePrimaryReadonly, v),
		SecondaryReadonlyMasterKey: accountKey(name, roleSecondaryReadonly, v),
	}
}

// connectionStringsResult builds the four SQL-API connection strings, one per
// key kind, matching the DatabaseAccountListConnectionStringsResult shape. base
// is the emulator's scheme://host, so the embedded AccountEndpoint resolves back
// to the emulator (see documentEndpoint).
func connectionStringsResult(base, name string, v map[string]int) armConnectionStringsResult {
	entry := func(desc, key, kind string) armConnectionString {
		return armConnectionString{
			ConnectionString: "AccountEndpoint=" + documentEndpoint(base, name) + ";AccountKey=" + key + ";",
			Description:      desc,
			KeyKind:          kind,
			Type:             "Sql",
		}
	}

	return armConnectionStringsResult{
		ConnectionStrings: []armConnectionString{
			entry("Primary SQL Connection String", accountKey(name, rolePrimary, v), "Primary"),
			entry("Secondary SQL Connection String", accountKey(name, roleSecondary, v), "Secondary"),
			entry("Primary Read-Only SQL Connection String", accountKey(name, rolePrimaryReadonly, v), "PrimaryReadonly"),
			entry("Secondary Read-Only SQL Connection String", accountKey(name, roleSecondaryReadonly, v), "SecondaryReadonly"),
		},
	}
}
