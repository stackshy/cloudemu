package vpc

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/server/wire/gcplist"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	subnetRoleTag = netdriver.GCPSubnetRoleTag
)

// subnetGeneration returns the mutation counter of a subnetwork: it starts at
// zero and the provider moves it up on every change, so the fingerprint
// changes with it.
func subnetGeneration(tags map[string]string) int {
	n, _ := strconv.Atoi(tags[netdriver.GCPSubnetGenerationTag])

	return n
}

// subnetFingerprint is the optimistic-concurrency token of a subnetwork. It
// covers the name, primary range and mutation counter, so any patch, PGA flip
// or range expansion produces a new value.
func subnetFingerprint(info *netdriver.SubnetInfo) string {
	return fingerprintOf(tagOr(info.Tags, subnetNameTag, info.ID), info.CIDRBlock, strconv.Itoa(subnetGeneration(info.Tags)))
}

// subnetRole is the role a subnetwork reads back: only proxy-only purposes
// have one, defaulting to ACTIVE.
func subnetRole(tags map[string]string) string {
	if !netdriver.GCPProxyOnlyPurpose(tags[subnetPurposeTag]) {
		return ""
	}

	return tagOr(tags, subnetRoleTag, netdriver.GCPSubnetRoleActive)
}

// usableSubnetwork is one entry of subnetworks.listUsable.
type usableSubnetwork struct {
	Subnetwork        string           `json:"subnetwork"`
	Network           string           `json:"network"`
	IPCIDRRange       string           `json:"ipCidrRange"`
	SecondaryIPRanges []secondaryRange `json:"secondaryIpRanges,omitempty"`
	StackType         string           `json:"stackType,omitempty"`
	Purpose           string           `json:"purpose,omitempty"`
	Role              string           `json:"role,omitempty"`
}

type usableSubnetworksList struct {
	Kind          string             `json:"kind"`
	ID            string             `json:"id"`
	Items         []usableSubnetwork `json:"items"`
	SelfLink      string             `json:"selfLink"`
	NextPageToken string             `json:"nextPageToken,omitempty"`
}

// listedSubnetwork is a usableSubnetwork while it is filtered and sorted: the
// reply has no creation time, but orderBy sorts by it.
type listedSubnetwork struct {
	usableSubnetwork
	created string
}

// MarshalJSON adds the creation time for orderBy to read.
func (l *listedSubnetwork) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		usableSubnetwork
		CreationTimestamp string `json:"creationTimestamp"`
	}{l.usableSubnetwork, l.created})
}

// listUsableSubnetworks serves aggregated/subnetworks/listUsable: every
// subnetwork of the project the caller may use, as a flat list.
//
//nolint:gocritic // rp is a request-scoped value
func (h *Handler) listUsableSubnetworks(w http.ResponseWriter, r *http.Request, rp gcprest.ResourcePath) {
	infos, err := h.net.DescribeSubnets(r.Context(), nil)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	host := hostOf(r)
	items := make([]*listedSubnetwork, 0, len(infos))

	for i := range infos {
		s := &infos[i]
		scope := rp
		scope.ScopeName = s.AvailabilityZone
		resp := toSubnetworkResponse(s, scope, host)

		entry := usableSubnetwork{
			Subnetwork:        resp.SelfLink,
			Network:           resp.Network,
			IPCIDRRange:       resp.IPCIDRRange,
			SecondaryIPRanges: resp.SecondaryIPRanges,
			StackType:         resp.StackType,
			Purpose:           resp.Purpose,
			Role:              resp.Role,
		}
		items = append(items, &listedSubnetwork{usableSubnetwork: entry, created: s.CreatedAt.UTC().Format(time.RFC3339Nano)})
	}

	page, next, ok := gcplist.FilterPage(w, r, items, func(u *listedSubnetwork) string {
		// Page by region and name: a name alone is unique only within a region.
		_, key, _ := strings.Cut(u.Subnetwork, "/"+gcprest.ScopeRegions+"/")

		return key
	})
	if !ok {
		return
	}

	out := make([]usableSubnetwork, len(page))
	for i := range page {
		out[i] = page[i].usableSubnetwork
	}

	gcprest.WriteJSON(w, http.StatusOK, usableSubnetworksList{
		Kind:          "compute#usableSubnetworksAggregatedList",
		ID:            "projects/" + rp.Project + "/aggregated/subnetworks/listUsable",
		Items:         out,
		SelfLink:      host + "/compute/v1/projects/" + rp.Project + "/aggregated/subnetworks/listUsable",
		NextPageToken: next,
	})
}
