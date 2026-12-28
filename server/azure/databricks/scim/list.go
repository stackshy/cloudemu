package scim

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/azure/databricks"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// SCIM list response schema URN.
const listResponseSchema = "urn:ietf:params:scim:api:messages:2.0:ListResponse"

// listResponse is the SCIM list envelope.
type listResponse struct {
	Schemas      []string                     `json:"schemas"`
	TotalResults int                          `json:"totalResults"`
	StartIndex   int                          `json:"startIndex"`
	ItemsPerPage int                          `json:"itemsPerPage"`
	Resources    []map[string]json.RawMessage `json:"Resources"`
}

// list answers one page. The SDK asks for the page after the last resource
// until a page is empty.
func (h *Handler) list(w http.ResponseWriter, r *http.Request, kind driver.PrincipalKind) {
	ctx, q := r.Context(), r.URL.Query()

	match, ok := parseFilter(q.Get("filter"))
	if !ok {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "unsupported filter: "+q.Get("filter")))

		return
	}

	all, err := h.dp.ListPrincipals(ctx, scope.DataPlaneID(ctx), kind)
	if err != nil {
		databricks.WriteDataPlaneError(w, err)

		return
	}

	found := []map[string]json.RawMessage{}
	start, count := max(1, number(q.Get("startIndex"), 1)), number(q.Get("count"), len(all))
	total := 0

	for i := range all {
		if !match(&all[i]) {
			continue
		}

		total++

		if total < start || len(found) >= count {
			continue
		}

		body, err := selected(r, viewPrincipal(&all[i]))
		if err != nil {
			writeErr(w, cerrors.New(cerrors.Internal, err.Error()))

			return
		}

		found = append(found, body)
	}

	writeJSON(w, listResponse{
		Schemas: []string{listResponseSchema}, TotalResults: total, StartIndex: start, ItemsPerPage: len(found), Resources: found,
	})
}

func number(s string, def int) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}

	return n
}

// comparison is the filter form the API documents: attribute, operator, value.
func comparison() *regexp.Regexp {
	return regexp.MustCompile(`(?i)^\s*([a-z.]+)\s+(eq|ne|co|sw)\s+("[^"]*"|'[^']*'|\S+)\s*$`)
}

// parseFilter returns the test a filter asks for. Only a single comparison is
// supported.
func parseFilter(filter string) (match func(*driver.Principal) bool, ok bool) {
	if filter == "" {
		return func(*driver.Principal) bool { return true }, true
	}

	const attribute, operator, value = 1, 2, 3

	m := comparison().FindStringSubmatch(filter)
	if m == nil {
		return nil, false
	}

	attr, want := strings.ToLower(m[attribute]), strings.ToLower(strings.Trim(m[value], `"'`))
	if _, known := filterAttribute(&driver.Principal{}, attr); !known {
		return nil, false
	}

	return func(p *driver.Principal) bool {
		got, _ := filterAttribute(p, attr)
		got = strings.ToLower(got)

		switch strings.ToLower(m[operator]) {
		case "eq":
			return got == want
		case "ne":
			return got != want
		case "co":
			return strings.Contains(got, want)
		default:
			return strings.HasPrefix(got, want)
		}
	}, true
}

func filterAttribute(p *driver.Principal, attr string) (value string, ok bool) {
	switch attr {
	case attrID:
		return p.ID, true
	case "username":
		return p.UserName, true
	case "displayname":
		return p.DisplayName, true
	case "applicationid":
		return p.ApplicationID, true
	case "externalid":
		return p.ExternalID, true
	case "active":
		return strconv.FormatBool(p.Active), true
	default:
		return "", false
	}
}
