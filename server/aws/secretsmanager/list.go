package secretsmanager

import (
	"context"
	"errors"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// msgInvalidNextToken is the InvalidNextTokenException description from the
// Secrets Manager common errors.
const msgInvalidNextToken = "The NextToken value is invalid."

// secretLister is the AWS ListSecrets surface (filtering, ordering and paging
// live in the provider so the Go library and this handler behave the same).
type secretLister interface {
	ListSecretsPage(ctx context.Context, opts *secretsdriver.ListSecretsOptions) (*secretsdriver.ListSecretsResult, error)
}

// listOptions converts a ListSecrets request to the driver options.
func listOptions(req *listSecretsRequest) *secretsdriver.ListSecretsOptions {
	return &secretsdriver.ListSecretsOptions{
		IncludePlannedDeletion: req.IncludePlannedDeletion,
		Filters:                driverFilters(req.Filters),
		SortBy:                 req.SortBy,
		SortOrder:              req.SortOrder,
		MaxResults:             req.MaxResults,
		NextToken:              req.NextToken,
	}
}

func driverFilters(filters []secretFilter) []secretsdriver.ListSecretFilter {
	out := make([]secretsdriver.ListSecretFilter, len(filters))
	for i, f := range filters {
		out[i] = secretsdriver.ListSecretFilter{Key: f.Key, Values: f.Values}
	}

	return out
}

// listPage runs the ListSecrets query. Drivers without the AWS surface fall
// back to the portable unfiltered list.
func (h *Handler) listPage(r *http.Request, opts *secretsdriver.ListSecretsOptions) (*secretsdriver.ListSecretsResult, error) {
	if l, ok := h.secrets.(secretLister); ok {
		return l.ListSecretsPage(r.Context(), opts)
	}

	infos, err := h.secrets.ListSecrets(r.Context())
	if err != nil {
		return nil, err
	}

	return &secretsdriver.ListSecretsResult{Secrets: infos}, nil
}

// writeListErr maps the ListSecrets constraint errors to their modeled
// exceptions and everything else through writeErr.
func writeListErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, secretsdriver.ErrInvalidListInput):
		// The provider wraps the modeled constraint text after the sentinel.
		msg := strings.TrimPrefix(err.Error(), secretsdriver.ErrInvalidListInput.Error()+": ")
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "ValidationException", msg))
	case errors.Is(err, secretsdriver.ErrInvalidNextToken):
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, "InvalidNextTokenException", msgInvalidNextToken))
	default:
		writeErr(w, err)
	}
}
