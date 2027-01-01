package workrequest_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/ociwork"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	"github.com/stackshy/cloudemu/v2/server/oci/workrequest"
	"github.com/stackshy/cloudemu/v2/server/wire/ocirest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

// recordFor records a finished work request on one resource and returns its id.
func recordFor(t *testing.T, s *operations.Mock, operation, resourceID string) string {
	t.Helper()

	op, err := s.Record(ociwork.Request(
		config.NewOptions(config.WithRegion("us-ashburn-1")),
		"core", "compartment-a", operation,
		opdriver.Resource{Type: "volume", Action: ociwork.Created, ID: resourceID},
	))
	require.NoError(t, err)

	return op.Name
}

// getList sends ListWorkRequests with the given query.
func getList(s *operations.Mock, query url.Values) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	workrequest.NewHandler(s).ServeHTTP(rec,
		httptest.NewRequest(http.MethodGet, "/20160918/workRequests?"+query.Encode(), nil))

	return rec
}

// listedIDs returns the work request ids of a 200 answer, in order.
func listedIDs(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var got []ocirest.WorkRequestBody
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))

	ids := make([]string, 0, len(got))
	for i := range got {
		ids = append(ids, got[i].ID)
	}

	return ids
}

func TestHandlerListFiltersByResourceID(t *testing.T) {
	s := newStore()
	one := recordFor(t, s, "CREATE_VOLUME", "ocid1.volume.oc1..one")
	recordFor(t, s, "CREATE_VOLUME", "ocid1.volume.oc1..two")
	oneAgain := recordFor(t, s, "UPDATE_VOLUME", "ocid1.volume.oc1..one")

	t.Run("match", func(t *testing.T) {
		rec := getList(s, url.Values{"compartmentId": {"compartment-a"}, "resourceId": {"ocid1.volume.oc1..one"}})
		assert.Equal(t, []string{one, oneAgain}, listedIDs(t, rec), "only that resource's work requests, oldest first")
	})

	t.Run("no match", func(t *testing.T) {
		rec := getList(s, url.Values{"compartmentId": {"compartment-a"}, "resourceId": {"ocid1.volume.oc1..none"}})
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.JSONEq(t, `[]`, rec.Body.String())
	})

	t.Run("second resource", func(t *testing.T) {
		both, err := s.Record(ociwork.Request(
			config.NewOptions(config.WithRegion("us-ashburn-1")),
			"compute", "compartment-a", "STOP_INSTANCE",
			opdriver.Resource{Type: "instance", Action: ociwork.Updated, ID: "ocid1.instance.oc1..first"},
			opdriver.Resource{Type: "instance", Action: ociwork.Updated, ID: "ocid1.instance.oc1..second"},
		))
		require.NoError(t, err)

		rec := getList(s, url.Values{"compartmentId": {"compartment-a"}, "resourceId": {"ocid1.instance.oc1..second"}})
		assert.Equal(t, []string{both.Name}, listedIDs(t, rec), "a work request matches every resource it names")
	})

	t.Run("pages the filtered list", func(t *testing.T) {
		query := url.Values{"compartmentId": {"compartment-a"}, "resourceId": {"ocid1.volume.oc1..one"}, "limit": {"1"}}
		rec := getList(s, query)
		assert.Equal(t, []string{one}, listedIDs(t, rec))

		query.Set("page", rec.Header().Get("opc-next-page"))
		rec = getList(s, query)
		assert.Equal(t, []string{oneAgain}, listedIDs(t, rec))
		assert.Empty(t, rec.Header().Get("opc-next-page"))
	})
}

func TestHandlerListPagesWithLimit(t *testing.T) {
	s := newStore()
	want := []string{
		recordFor(t, s, "CREATE_VOLUME", "ocid1.volume.oc1..one"),
		recordFor(t, s, "CREATE_VOLUME", "ocid1.volume.oc1..two"),
		recordFor(t, s, "CREATE_VOLUME", "ocid1.volume.oc1..three"),
	}

	query := url.Values{"compartmentId": {"compartment-a"}, "limit": {"1"}}

	for i, id := range want {
		rec := getList(s, query)
		require.Equal(t, []string{id}, listedIDs(t, rec), "page %d", i+1)

		next := rec.Header().Get("opc-next-page")
		if i == len(want)-1 {
			assert.Empty(t, next, "the last page should not set opc-next-page")
			break
		}

		require.NotEmpty(t, next, "a further page should set opc-next-page")
		query.Set("page", next)
	}
}

func TestHandlerListRefusesBadQuery(t *testing.T) {
	s := newStore()
	recordFor(t, s, "CREATE_VOLUME", "ocid1.volume.oc1..one")

	tests := []struct {
		name  string
		query url.Values
	}{
		{name: "page is not a token", query: url.Values{"compartmentId": {"compartment-a"}, "page": {"bogus"}}},
		{name: "page is negative", query: url.Values{"compartmentId": {"compartment-a"}, "page": {"-1"}}},
		{
			name:  "compartmentId is missing",
			query: url.Values{"resourceId": {"ocid1.volume.oc1..one"}, "limit": {"1"}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := getList(s, tc.query)
			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

			var body ocirest.ErrorBody
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			assert.Equal(t, "InvalidParameter", body.Code)
		})
	}
}
