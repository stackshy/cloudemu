package cloudfront

import (
	"encoding/xml"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire"
	cfdriver "github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

// refList is a ListDistributionsBy<X> operation: it lists the distributions
// that reference one policy or key group.
type refList struct {
	// seg is the REST path segment below /2020-05-31.
	seg string
	op  opID
	ref string
}

//nolint:gochecknoglobals // static lookup table
var refLists = []refList{
	{"distributionsByCachePolicyId", "ListDistributionsByCachePolicyId", cfdriver.RefCachePolicy},
	{"distributionsByOriginRequestPolicyId", "ListDistributionsByOriginRequestPolicyId", cfdriver.RefOriginRequestPolicy},
	{"distributionsByResponseHeadersPolicyId", "ListDistributionsByResponseHeadersPolicyId", cfdriver.RefResponseHeadersPolicy},
	{"distributionsByKeyGroupId", "ListDistributionsByKeyGroupId", cfdriver.RefKeyGroup},
}

// refListPath returns the list served at path p and the id it names.
func refListPath(p string) (*refList, string, bool) {
	for i := range refLists {
		root := apiPrefix + "/" + refLists[i].seg + "/"
		if strings.HasPrefix(p, root) {
			if id := strings.Trim(strings.TrimPrefix(p, root), "/"); id != "" && !strings.Contains(id, "/") {
				return &refLists[i], id, true
			}
		}
	}

	return nil, "", false
}

func classifyRefList(method string, l *refList, id string) (opID, opArgs) {
	if method != http.MethodGet {
		return opUnknown, opArgs{fail: failMethod}
	}

	return l.op, opArgs{id: id}
}

// serveRefList runs op when it is a ListDistributionsBy<X> operation.
func (h *Handler) serveRefList(w http.ResponseWriter, r *http.Request, op opID, id string) bool {
	for i := range refLists {
		if refLists[i].op != op {
			continue
		}

		ids, err := h.cf.ListDistributionIDsByRef(r.Context(), refLists[i].ref, id)
		if err != nil {
			writeErr(w, err)
			return true
		}

		maxItems, marker, ok := pageParams(w, r)
		if !ok {
			return true
		}

		page, next, perr := pageByKey(ids, marker, maxItems, func(s *string) string { return *s })
		if perr != nil {
			writeErr(w, perr)
			return true
		}

		wire.WriteXML(w, http.StatusOK, distributionIDList{
			Xmlns: xmlns, Marker: marker, NextMarker: next, MaxItems: maxItems, IsTruncated: next != "", Quantity: len(page), Items: page,
		})

		return true
	}

	return false
}

// distributionIDList is the <DistributionIdList> response.
type distributionIDList struct {
	XMLName     xml.Name `xml:"DistributionIdList"`
	Xmlns       string   `xml:"xmlns,attr"`
	Marker      string   `xml:"Marker"`
	NextMarker  string   `xml:"NextMarker,omitempty"`
	MaxItems    int      `xml:"MaxItems"`
	IsTruncated bool     `xml:"IsTruncated"`
	Quantity    int      `xml:"Quantity"`
	Items       []string `xml:"Items>DistributionId"`
}

// pageByKey returns up to maxItems items after the one whose key is marker, and
// the key of the last item when more follow ("" on the last page).
func pageByKey[T any](items []T, marker string, maxItems int, key func(*T) string) (page []T, next string, err error) {
	if maxItems < 1 {
		return nil, "", invalid("MaxItems must be at least 1")
	}

	if marker != "" {
		var after []T

		for i := range items {
			if key(&items[i]) == marker {
				after = items[i+1:]
				break
			}
		}

		items = after
	}

	if len(items) > maxItems {
		return items[:maxItems], key(&items[maxItems-1]), nil
	}

	return items, "", nil
}
