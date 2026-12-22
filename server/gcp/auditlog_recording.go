package gcp

import (
	"context"
	"net/http"
	"reflect"
	"strings"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	"github.com/stackshy/cloudemu/v2/server"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

const (
	// auditLogID is the log real Cloud Audit Logs writes Admin Activity
	// entries to.
	auditLogID = "cloudaudit.googleapis.com%2Factivity"
	// defaultAuditPrincipal is the caller recorded when a request carries no
	// identity the emulator can attribute (auth is accepted but not verified).
	defaultAuditPrincipal = "cloudemu@localhost"

	auditLoggingService = "logging"
	verbCreate          = "create"
	verbInsert          = "insert"
	computeService      = "compute"
	projectsSegment     = "projects"
)

// recordAuditLogEvent derives a Cloud Audit Log Admin Activity entry from a
// served GCP REST request and writes it into Cloud Logging. It runs as the
// server's post-dispatch observer. Reads and log traffic are skipped.
func recordAuditLogEvent(logs logdriver.Logging, h server.Handler, r *http.Request, defaultProject string, clock config.Clock) {
	writer, ok := logs.(logdriver.GCPLogging)
	if !ok || r.Method == http.MethodGet || r.Method == http.MethodHead || isLoggingOperation(r.URL.Path) {
		return
	}

	project := projectctx.FromPath(r.URL.Path)
	if project == "" {
		project = r.URL.Query().Get("project")
	}

	if project == "" {
		project = defaultProject
	}

	service := auditService(h, r.URL.Path)
	method := auditMethodName(service, r)
	serviceName := service + ".googleapis.com"

	_ = writer.WriteEntries(context.Background(), &logdriver.WriteEntriesRequest{
		Entries: []logdriver.GCPLogEntry{{
			LogName:   "projects/" + project + "/logs/" + auditLogID,
			Severity:  "NOTICE",
			Timestamp: clock.Now().UTC(),
			Resource: &logdriver.MonitoredResource{
				Type:   "audited_resource",
				Labels: map[string]string{"project_id": project, "service": serviceName, "method": method},
			},
			ProtoPayload: map[string]any{
				"@type":              "type.googleapis.com/google.cloud.audit.AuditLog",
				"serviceName":        serviceName,
				"methodName":         method,
				"resourceName":       auditResourceName(service, r),
				"authenticationInfo": map[string]any{"principalEmail": defaultAuditPrincipal},
			},
		}},
	})
}

// isLoggingOperation reports whether a path writes, reads or deletes logs,
// which must not be audit recorded.
func isLoggingOperation(path string) bool {
	return strings.Contains(path, "/entries:") || strings.Contains(path, "/logs")
}

// auditServiceNames maps a handler package to the API name of its audit logs
// where the two differ.
func auditServiceNames() map[string]string {
	return map[string]string{
		"cloudlogging": auditLoggingService, "vpc": computeService, "loadbalancer": computeService,
		"gcs": "storage", "kms": "cloudkms", "memorystore": "redis", "gke": "container",
		"cloudrun": "run", "clouddns": "dns", "scheduler": "cloudscheduler",
		"resourcemanager": "cloudresourcemanager", "bigtable": "bigtableadmin",
	}
}

// auditService names the API that served the request, from the handler's
// package, falling back to the path prefix.
func auditService(h server.Handler, path string) string {
	if t := reflect.TypeOf(h); t != nil && t.Kind() == reflect.Pointer {
		if pkg, ok := strings.CutPrefix(t.Elem().PkgPath(), "github.com/stackshy/cloudemu/v2/server/gcp/"); ok {
			if name, found := auditServiceNames()[pkg]; found {
				return name
			}

			return pkg
		}
	}

	first, _, _ := strings.Cut(strings.Trim(path, "/"), "/")

	return strings.TrimSuffix(first, ".googleapis.com")
}

// resourceSegments are the path segments from "projects" on, or the whole path
// after the version for APIs without a project in it.
func resourceSegments(path string) []string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, p := range parts {
		if p == projectsSegment {
			return parts[i:]
		}
	}

	for i, p := range parts {
		if len(p) > 1 && p[0] == 'v' && p[1] >= '0' && p[1] <= '9' {
			return parts[i+1:]
		}
	}

	return parts
}

// auditResourceName is the schemeless resource name, with the new id of a
// create that names it in the query.
func auditResourceName(service string, r *http.Request) string {
	segs := resourceSegments(r.URL.Path)
	if service == computeService && r.Method == http.MethodPost && len(segs) > 1 && isComputeVerb(segs[len(segs)-1]) {
		segs = segs[:len(segs)-1]
	}

	name, _, _ := strings.Cut(strings.Join(segs, "/"), ":")

	if r.Method == http.MethodPost {
		for key, v := range r.URL.Query() {
			if strings.HasSuffix(key, "Id") && len(v) > 0 && v[0] != "" {
				return name + "/" + v[0]
			}
		}
	}

	return name
}

// auditMethodName is "{service}.{collection}.{verb}", for example
// cloudsql.instances.create.
func auditMethodName(service string, r *http.Request) string {
	segs := resourceSegments(r.URL.Path)
	verb := auditVerb(service, r.Method)

	if len(segs) > 0 {
		if last, action, ok := strings.Cut(segs[len(segs)-1], ":"); ok {
			segs[len(segs)-1], verb = last, action
		}
	}

	// A compute custom verb trails the instance it acts on.
	if service == computeService && r.Method == http.MethodPost && len(segs) > 1 && isComputeVerb(segs[len(segs)-1]) {
		verb, segs = segs[len(segs)-1], segs[:len(segs)-1]
	}

	name := service + "." + auditCollection(segs) + "." + verb
	if service == computeService {
		return "v1." + name
	}

	return name
}

// auditCollection is the last collection segment of a resource path.
func auditCollection(segs []string) string {
	collection := ""

	for i := 0; i < len(segs); i += 2 {
		switch segs[i] {
		case projectsSegment, "locations", "regions", "zones":
			if i+2 < len(segs) {
				continue
			}
		case "global":
			i--
			continue
		}

		collection = segs[i]
	}

	return collection
}

// isComputeVerb reports whether a path segment is a custom method such as stop
// or setLabels, and not a collection such as addresses.
func isComputeVerb(s string) bool {
	for _, p := range []string{"start", "stop", "reset", "suspend", "resume", "set", "add", "remove", "attach", "detach", "resize"} {
		if rest, ok := strings.CutPrefix(s, p); ok && (rest == "" || rest[0] >= 'A' && rest[0] <= 'Z') {
			return true
		}
	}

	return false
}

func auditVerb(service, method string) string {
	switch {
	case method == http.MethodDelete:
		return "delete"
	case method == http.MethodPatch:
		return "patch"
	case method == http.MethodPut && service != "pubsub":
		return "update"
	case service == computeService:
		return verbInsert
	default:
		return verbCreate
	}
}
