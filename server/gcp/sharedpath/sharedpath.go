// Package sharedpath carries an optional API hint for GCP REST paths that more
// than one service serves on the emulator's single port.
//
// Real GCP tells these services apart by host: GKE, AlloyDB and Managed Kafka
// all serve /v1/projects/{p}/locations/{l}/clusters, on container, alloydb and
// managedkafka.googleapis.com. A client pointed at the emulator sends the
// emulator's own Host, so the hint is opt-in and comes from either:
//
//   - the Host header, <api>.googleapis.com (also <api>.mtls.googleapis.com,
//     <region>-<api>.googleapis.com and <api>.localhost), or
//   - a path alias whose first segment is the googleapis host, for example
//     http://localhost:4569/alloydb.googleapis.com/v1/projects/... The
//     server strips that segment before routing and records the host.
//
// API honors only the labels in a fixed set, so an unknown label never makes a
// handler yield. Named also reports the googleapis hosts outside that set, for a
// path that every API serves.
package sharedpath

import (
	"context"
	"net"
	"net/http"
	"strings"
)

// Labels are the googleapis host labels of the services that share a REST path
// with another service.
const (
	AlloyDB             = "alloydb"
	Container           = "container"
	ManagedKafka        = "managedkafka"
	Spanner             = "spanner"
	SQLAdmin            = "sqladmin"
	AIPlatform          = "aiplatform"
	IntrusionDetection  = "ids"
	File                = "file"
	Redis               = "redis"
	SecureSourceManager = "securesourcemanager"
	DataFusion          = "datafusion"
	GKEBackup           = "gkebackup"
	BackupDR            = "backupdr"
	Dataform            = "dataform"
	ArtifactRegistry    = "artifactregistry"
	CloudRun            = "run"
	CloudScheduler      = "cloudscheduler"
	Metastore           = "metastore"
	SecretManager       = "secretmanager"
)

// Compute is the label of the compute API, which shares no path.
const Compute = "compute"

const (
	googleapisSuffix = ".googleapis.com"
	localhostSuffix  = ".localhost"
	mtlsSuffix       = ".mtls"
	regionalSuffix   = ".rep" // <api>.<region>.rep.googleapis.com
)

// ctxKey holds the known label of the path alias, hostKey its host as sent.
type (
	ctxKey  struct{}
	hostKey struct{}
)

// API returns the hinted label: the one WithHost recorded from the path alias,
// else the one in the Host header. It returns "" when neither names a known
// label.
func API(r *http.Request) string {
	if v, ok := r.Context().Value(ctxKey{}).(string); ok {
		return v
	}

	return hostLabel(r.Host)
}

// Named returns the API of the googleapis host that the path alias, else the
// Host header, names, also when it is not a known label. It returns "" when
// neither names one; an unknown <name>.localhost is a name of this machine.
func Named(r *http.Request) string {
	host, ok := r.Context().Value(hostKey{}).(string)
	if !ok {
		host = r.Host
	}

	if label := hostLabel(host); label != "" {
		return label
	}

	name, ok := strings.CutSuffix(hostName(host), googleapisSuffix)
	if !ok {
		return ""
	}

	name = strings.TrimSuffix(name, mtlsSuffix)

	if regional, ok := strings.CutSuffix(name, regionalSuffix); ok {
		name, _, _ = strings.Cut(regional, ".")
	}

	// <region>-<api>, as in hostLabel.
	return name[strings.LastIndexByte(name, '-')+1:]
}

// Is reports whether the request is hinted for mine.
func Is(r *http.Request, mine string) bool {
	return API(r) == mine
}

// Yield reports whether the hint names a member of group other than mine. A
// hint for an API outside the group is ignored.
func Yield(r *http.Request, mine string, group ...string) bool {
	api := API(r)
	if api == "" || api == mine {
		return false
	}

	for _, g := range group {
		if g == api {
			return true
		}
	}

	return false
}

// WithHost returns ctx with host and its label (when known) as the hint, which
// wins over the Host header.
func WithHost(ctx context.Context, host string) context.Context {
	ctx = context.WithValue(ctx, hostKey{}, host)

	if label := hostLabel(host); label != "" {
		return context.WithValue(ctx, ctxKey{}, label)
	}

	return ctx
}

// hostName returns host in lower case, without its port.
func hostName(host string) string {
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}

	return strings.ToLower(h)
}

// hostLabel maps a host (with or without port) to a known label, or "".
func hostLabel(host string) string {
	h := hostName(host)

	switch {
	case strings.HasSuffix(h, googleapisSuffix):
		h = strings.TrimSuffix(h, googleapisSuffix)
	case strings.HasSuffix(h, localhostSuffix):
		h = strings.TrimSuffix(h, localhostSuffix)
	default:
		return ""
	}

	h = strings.TrimSuffix(h, mtlsSuffix)

	if known(h) {
		return h
	}

	// <region>-<api>, e.g. us-central1-aiplatform.
	if i := strings.LastIndexByte(h, '-'); i >= 0 && known(h[i+1:]) {
		return h[i+1:]
	}

	return ""
}

// IsZone reports whether location is a zone such as us-central1-a, as opposed
// to a region (us-central1) or the "-" wildcard.
func IsZone(location string) bool {
	i := strings.LastIndexByte(location, '-')
	if i <= 0 || len(location)-i != 2 || !strings.Contains(location[:i], "-") {
		return false
	}

	c := location[i+1]

	return c >= 'a' && c <= 'z' && location[i-1] >= '0' && location[i-1] <= '9'
}

func known(label string) bool {
	switch label {
	case AlloyDB, Container, ManagedKafka, Spanner, SQLAdmin, AIPlatform, IntrusionDetection,
		File, Redis, SecureSourceManager, DataFusion, GKEBackup, BackupDR, Dataform, ArtifactRegistry, CloudRun,
		CloudScheduler, Metastore, SecretManager:
		return true
	default:
		return false
	}
}
