package serverkit

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/topology"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// The network endpoints below /_cloudemu/.
const (
	netCanConnectPath = "net/can-connect"
	netTracePath      = "net/trace"
)

// serveCanConnect answers
// GET /_cloudemu/net/can-connect?from&to&port&protocol&provider with the
// ConnectivityResult of the backend that holds both instances.
func serveCanConnect(w http.ResponseWriter, r *http.Request, backends []*Backend) {
	q := r.URL.Query()

	from, to := q.Get("from"), q.Get("to")
	if from == "" || to == "" {
		writeNetErr(w, http.StatusBadRequest, "from and to instance IDs are required")

		return
	}

	port, err := netPort(q.Get("port"))
	if err != nil {
		writeNetErr(w, http.StatusBadRequest, err.Error())

		return
	}

	proto := q.Get("protocol")
	if proto == "" {
		proto = "tcp"
	}

	if !validProtocol(proto) {
		writeNetErr(w, http.StatusBadRequest,
			fmt.Sprintf("invalid protocol %q: use tcp, udp, icmp or -1", proto))

		return
	}

	eng, ids, ok := claimEngine(w, r, backends, from, to)
	if !ok {
		return
	}

	// The instances may be in any GCP project.
	res, err := eng.CanConnect(scope.AllProjects(r.Context()), topology.ConnectivityQuery{
		SrcInstanceID: ids[0], DstInstanceID: ids[1], Port: port, Protocol: proto,
	})
	if err != nil {
		writeNetErr(w, http.StatusBadRequest, cerrors.Message(err))

		return
	}

	writeNetJSON(w, res)
}

// serveTrace answers GET /_cloudemu/net/trace?from&to&provider (to is a
// destination IP) with the route hops of the backend that holds from.
func serveTrace(w http.ResponseWriter, r *http.Request, backends []*Backend) {
	q := r.URL.Query()

	from, dest := q.Get("from"), q.Get("to")
	if from == "" || dest == "" {
		writeNetErr(w, http.StatusBadRequest, "from instance ID and to IP are required")

		return
	}

	if net.ParseIP(dest) == nil {
		writeNetErr(w, http.StatusBadRequest, fmt.Sprintf("invalid destination IP %q", dest))

		return
	}

	eng, ids, ok := claimEngine(w, r, backends, from)
	if !ok {
		return
	}

	hops, err := eng.TraceRoute(scope.AllProjects(r.Context()), ids[0], dest)
	if err != nil {
		writeNetErr(w, http.StatusBadRequest, cerrors.Message(err))

		return
	}

	writeNetJSON(w, map[string]any{"hops": hops})
}

// claimEngine finds the one backend whose topology holds every ref, in any id
// form its clients see, and returns its engine and the ids it knows them by.
// The provider parameter limits the search to one backend. When no single
// backend answers, it writes the error and ok is false.
func claimEngine(
	w http.ResponseWriter, r *http.Request, backends []*Backend, refs ...string,
) (eng *topology.Engine, ids []string, ok bool) {
	if provider := r.URL.Query().Get("provider"); provider != "" {
		if backends = withTopology(backends, provider); len(backends) == 0 {
			writeNetErr(w, http.StatusNotFound, fmt.Sprintf("provider %s is not running or has no network topology", provider))

			return nil, nil, false
		}
	}

	found := make([]bool, len(refs))

	var names []string

	for _, b := range withTopology(backends, "") {
		claimed, err := claimAll(r.Context(), b.Topology, refs, found)
		if err != nil {
			writeNetErr(w, http.StatusInternalServerError, cerrors.Message(err))

			return nil, nil, false
		}

		if claimed != nil {
			eng, ids = b.Topology, claimed
			names = append(names, b.Name)
		}
	}

	if len(names) == 1 {
		return eng, ids, true
	}

	writeClaimErr(w, refs, found, names)

	return nil, nil, false
}

// writeClaimErr explains why not exactly one backend holds refs: found marks
// the refs that some backend holds, and names are the backends that hold all.
func writeClaimErr(w http.ResponseWriter, refs []string, found []bool, names []string) {
	for i, ref := range refs {
		if !found[i] {
			writeNetErr(w, http.StatusNotFound, fmt.Sprintf("instance %s not found in any running provider", ref))

			return
		}
	}

	if len(names) == 0 {
		writeNetErr(w, http.StatusBadRequest, strings.Join(refs, " and ")+" belong to different providers")

		return
	}

	writeNetErr(w, http.StatusBadRequest, fmt.Sprintf("%s found in more than one provider (%s): set the provider parameter",
		strings.Join(refs, " and "), strings.Join(names, ", ")))
}

// withTopology returns the backends that have a network model, only the one
// called name when name is set.
func withTopology(backends []*Backend, name string) []*Backend {
	out := make([]*Backend, 0, len(backends))

	for _, b := range backends {
		if b.Topology != nil && (name == "" || b.Name == name) {
			out = append(out, b)
		}
	}

	return out
}

// claimAll returns eng's ids of refs, or nil when it does not hold all of
// them. It marks each ref it holds in found.
func claimAll(ctx context.Context, eng *topology.Engine, refs []string, found []bool) ([]string, error) {
	ids := make([]string, 0, len(refs))

	for i, ref := range refs {
		id, err := eng.ClaimInstance(ctx, ref)
		if cerrors.IsNotFound(err) {
			continue
		}

		if err != nil {
			return nil, err
		}

		found[i] = true

		ids = append(ids, id)
	}

	if len(ids) != len(refs) {
		return nil, nil
	}

	return ids, nil
}

// netPort parses an optional port query value (empty → 0 = any). A port
// outside 0 to 65535 does not exist, so it is refused rather than answered.
func netPort(s string) (int, error) {
	if s == "" {
		return 0, nil
	}

	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("invalid port %q: %w", s, err)
	}

	if n < 0 || n > 65535 {
		return 0, fmt.Errorf("invalid port %d: use 0 to 65535", n)
	}

	return n, nil
}

// validProtocol reports whether p is one of the documented protocols, in
// any letter case.
func validProtocol(p string) bool {
	switch strings.ToLower(p) {
	case "tcp", "udp", "icmp", "-1":
		return true
	default:
		return false
	}
}

func writeNetJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")

	b, err := json.Marshal(v)
	if err != nil {
		writeNetErr(w, http.StatusInternalServerError, err.Error())

		return
	}

	_, _ = w.Write(b)
}

func writeNetErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
