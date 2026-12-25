package secretsmanager

import (
	"net/http"
	"sort"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/awsjson"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// batchGetSecretValue retrieves the AWSCURRENT value of up to a page of secrets
// named by SecretIdList (or matched by Filters). A missing (or otherwise
// unreadable) secret is reported per-item in Errors rather than failing the
// whole batch, matching the real service. A request with neither SecretIdList
// nor Filters is rejected as InvalidParameterException, as real AWS does.
func (h *Handler) batchGetSecretValue(w http.ResponseWriter, r *http.Request) {
	var req batchGetSecretValueRequest
	if !wire.DecodeJSON(w, r, &req) {
		return
	}

	if !validateBatchRequest(w, &req) {
		return
	}

	ids := req.SecretIDList

	if len(req.Filters) > 0 {
		// Filters are always validated, even when SecretIdList takes precedence.
		matched, err := h.filteredSecretIDs(r, req.Filters)
		if err != nil {
			writeListErr(w, err)
			return
		}

		if len(ids) == 0 {
			ids = matched
		}
	}

	start, end, next, err := pageWindow(req.NextToken, req.MaxResults, len(ids))
	if err != nil {
		writeErr(w, err)
		return
	}

	values := make([]secretValueEntry, 0, end-start)
	errs := make([]batchErrorEntry, 0)

	for _, id := range ids[start:end] {
		entry, apiErr := h.batchLookup(r, id)
		if apiErr != nil {
			errs = append(errs, *apiErr)
			continue
		}

		values = append(values, *entry)
	}

	wire.WriteJSON(w, batchGetSecretValueResponse{SecretValues: values, Errors: errs, NextToken: next})
}

// validateBatchRequest rejects a BatchGetSecretValue request with neither
// SecretIdList nor Filters (InvalidParameterException) or with a malformed
// filter (ValidationException), writing the error. It reports whether the
// request is valid.
func validateBatchRequest(w http.ResponseWriter, req *batchGetSecretValueRequest) bool {
	if len(req.SecretIDList) == 0 && len(req.Filters) == 0 {
		awsjson.WriteError(w, http.StatusBadRequest,
			"InvalidParameterException", "either SecretIdList or Filters must be provided")

		return false
	}

	return true
}

// filteredSecretIDs returns the names of secrets matching the BatchGetSecretValue
// filters, in the stable (by-name) order the offset NextToken relies on.
func (h *Handler) filteredSecretIDs(r *http.Request, filters []secretFilter) ([]string, error) {
	res, err := h.listPage(r, &secretsdriver.ListSecretsOptions{Filters: driverFilters(filters)})
	if err != nil {
		return nil, err
	}

	ids := make([]string, 0, len(res.Secrets))

	for i := range res.Secrets {
		ids = append(ids, res.Secrets[i].Name)
	}

	sort.Strings(ids)

	return ids, nil
}

// batchLookup resolves one secret id to its AWSCURRENT value, returning a
// per-item error entry (rather than a fatal error) when the secret is missing or
// unreadable.
func (h *Handler) batchLookup(r *http.Request, secretID string) (*secretValueEntry, *batchErrorEntry) {
	name := resolveSecretID(secretID)

	info, err := h.secrets.GetSecret(r.Context(), name)
	if err != nil {
		return nil, &batchErrorEntry{SecretID: secretID, ErrorCode: batchErrorCode(err), Message: cerrors.Message(err)}
	}

	ver, err := h.getVersion(r, name, "", "")
	if err != nil {
		return nil, &batchErrorEntry{SecretID: secretID, ErrorCode: batchErrorCode(err), Message: cerrors.Message(err)}
	}

	entry := secretValueEntry{
		ARN:           info.ResourceID,
		Name:          info.Name,
		VersionID:     ver.VersionID,
		VersionStages: stagesForVersion(h.versionStages(r, name), ver),
		CreatedDate:   epochSeconds(ver.CreatedAt),
	}

	if ver.Binary {
		entry.SecretBinary = ver.Value
	} else {
		entry.SecretString = string(ver.Value)
	}

	return &entry, nil
}

// batchErrorCode maps a canonical cloudemu error to the per-item ErrorCode
// BatchGetSecretValue reports.
func batchErrorCode(err error) string {
	switch {
	case cerrors.IsNotFound(err):
		return "ResourceNotFoundException"
	case cerrors.IsFailedPrecondition(err):
		return "InvalidRequestException"
	case cerrors.IsInvalidArgument(err):
		return "InvalidParameterException"
	default:
		return "InternalServiceError"
	}
}
