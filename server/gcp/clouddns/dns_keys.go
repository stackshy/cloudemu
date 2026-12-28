package clouddns

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
)

type dnsKeyDigestJSON struct {
	Type   string `json:"type"`
	Digest string `json:"digest"`
}

type dnsKeyJSON struct {
	Kind         string             `json:"kind"`
	ID           string             `json:"id"`
	Type         string             `json:"type"`
	Algorithm    string             `json:"algorithm"`
	KeyLength    int                `json:"keyLength"`
	KeyTag       int                `json:"keyTag"`
	IsActive     bool               `json:"isActive"`
	PublicKey    string             `json:"publicKey"`
	CreationTime string             `json:"creationTime,omitempty"`
	Digests      []dnsKeyDigestJSON `json:"digests,omitempty"`
}

type dnsKeysListResponse struct {
	Kind          string       `json:"kind"`
	DNSKeys       []dnsKeyJSON `json:"dnsKeys"`
	NextPageToken string       `json:"nextPageToken,omitempty"`
}

func dnsKeyToJSON(k *dnsdriver.DNSKey, created string) dnsKeyJSON {
	out := dnsKeyJSON{
		Kind: kindDNSKey, ID: k.ID, Type: k.Type, Algorithm: k.Algorithm, KeyLength: k.KeyLength, KeyTag: k.KeyTag,
		IsActive: k.IsActive, PublicKey: k.PublicKey, CreationTime: created,
	}

	for _, d := range k.Digests {
		out.Digests = append(out.Digests, dnsKeyDigestJSON{Type: d.Type, Digest: d.Digest})
	}

	return out
}

func (h *Handler) serveDNSKeys(w http.ResponseWriter, r *http.Request, rt *route) {
	x, ok := h.extras(w)
	if !ok {
		return
	}

	if r.Method != http.MethodGet {
		writeUnsupported(w)
		return
	}

	id, err := h.resolveZoneID(r.Context(), rt.project, rt.zone)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	info, err := h.dns.GetZone(r.Context(), id)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	keys, err := x.ListDNSKeys(r.Context(), id, digestTypesOf(r))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	created := zoneCreationTime(info)

	if rt.changeID != "" {
		writeDNSKey(w, keys, rt.changeID, created)
		return
	}

	out := make([]dnsKeyJSON, 0, len(keys))
	for i := range keys {
		out = append(out, dnsKeyToJSON(&keys[i], created))
	}

	gcprest.WriteJSON(w, http.StatusOK, dnsKeysListResponse{Kind: kindDNSKeysList, DNSKeys: out})
}

func digestTypesOf(r *http.Request) []string {
	if v := r.URL.Query().Get("digestType"); v != "" {
		return strings.Split(v, ",")
	}

	return nil
}

func writeDNSKey(w http.ResponseWriter, keys []dnsdriver.DNSKey, id, created string) {
	for i := range keys {
		if keys[i].ID == id {
			gcprest.WriteJSON(w, http.StatusOK, dnsKeyToJSON(&keys[i], created))
			return
		}
	}

	gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "The 'parameters.dnsKeyId' resource named '"+id+"' does not exist."))
}
