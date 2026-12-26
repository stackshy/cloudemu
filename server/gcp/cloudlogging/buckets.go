package cloudlogging

import (
	"net/http"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/server/gcp/opmeta"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// logBucketJSON is the Cloud Logging LogBucket resource.
type logBucketJSON struct {
	Name             string            `json:"name,omitempty"`
	Description      string            `json:"description,omitempty"`
	RetentionDays    int32             `json:"retentionDays,omitempty"`
	Locked           bool              `json:"locked,omitempty"`
	LifecycleState   string            `json:"lifecycleState,omitempty"`
	AnalyticsEnabled bool              `json:"analyticsEnabled,omitempty"`
	RestrictedFields []string          `json:"restrictedFields,omitempty"`
	IndexConfigs     []indexConfigJSON `json:"indexConfigs,omitempty"`
	CmekSettings     *cmekSettingsJSON `json:"cmekSettings,omitempty"`
	CreateTime       string            `json:"createTime,omitempty"`
	UpdateTime       string            `json:"updateTime,omitempty"`
}

type indexConfigJSON struct {
	FieldPath string `json:"fieldPath"`
	Type      string `json:"type"`
}

type cmekSettingsJSON struct {
	KmsKeyName string `json:"kmsKeyName,omitempty"`
}

// logViewJSON is the Cloud Logging LogView resource.
type logViewJSON struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Filter      string `json:"filter,omitempty"`
	CreateTime  string `json:"createTime,omitempty"`
	UpdateTime  string `json:"updateTime,omitempty"`
}

func (b *logBucketJSON) indexConfigs() []logdriver.LogIndexConfig {
	out := make([]logdriver.LogIndexConfig, 0, len(b.IndexConfigs))
	for _, c := range b.IndexConfigs {
		out = append(out, logdriver.LogIndexConfig{FieldPath: c.FieldPath, Type: c.Type})
	}

	return out
}

func (b *logBucketJSON) kmsKey() string {
	if b.CmekSettings == nil {
		return ""
	}

	return b.CmekSettings.KmsKeyName
}

// bucketName is the resource name of a bucket under a parent.
func bucketName(parent, location, id string) string {
	if !strings.Contains(parent, "/") {
		parent = projectsSeg + "/" + parent
	}

	return parent + "/" + locationsSeg + "/" + location + "/" + bucketsCollection + "/" + id
}

func bucketConverter(parent string) func(*logdriver.LogBucket) logBucketJSON {
	return func(b *logdriver.LogBucket) logBucketJSON {
		out := logBucketJSON{
			Name: bucketName(parent, b.Location, b.Name), Description: b.Description,
			RetentionDays: b.RetentionDays, Locked: b.Locked, LifecycleState: b.LifecycleState,
			AnalyticsEnabled: b.AnalyticsEnabled, RestrictedFields: b.RestrictedFields,
			CreateTime: formatTime(b.CreatedAt), UpdateTime: formatTime(b.UpdatedAt),
		}

		for _, c := range b.IndexConfigs {
			out.IndexConfigs = append(out.IndexConfigs, indexConfigJSON{FieldPath: c.FieldPath, Type: c.Type})
		}

		if b.CMEKKeyName != "" {
			out.CmekSettings = &cmekSettingsJSON{KmsKeyName: b.CMEKKeyName}
		}

		return out
	}
}

// serveBuckets serves a location's buckets and their views.
func (h *Handler) serveBuckets(w http.ResponseWriter, r *http.Request, gcp logdriver.GCPLogging, rt *route) {
	if bucket, rest, nested := strings.Cut(rt.id, "/"); nested {
		collection, view, _ := strings.Cut(rest, "/")
		if collection != viewsCollection {
			gcprest.WriteError(w, http.StatusNotFound, "notFound", "unrecognized Cloud Logging path")
			return
		}

		serveViews(w, r, gcp, rt, bucket, view)

		return
	}

	if rt.verb != "" {
		h.serveAsyncBucket(w, r, gcp, rt)
		return
	}

	update := func() { updateBucket(w, r, gcp, rt) }

	crud{
		list: func() {
			buckets, err := gcp.ListBuckets(r.Context(), rt.parent, rt.location)
			respondList(w, r, "buckets", buckets, err, bucketConverter(rt.parent))
		},
		create: func() { createBucket(w, r, gcp, rt) },
		get: func() {
			b, err := gcp.GetBucket(r.Context(), rt.parent, rt.location, rt.id)
			respond(w, b, err, bucketConverter(rt.parent))
		},
		patch:  update,
		put:    update,
		remove: func() { respondEmpty(w, gcp.DeleteBucket(r.Context(), rt.parent, rt.location, rt.id)) },
	}.serve(w, r, rt.id)
}

// createBucket takes the id from the bucketId query parameter.
func createBucket(w http.ResponseWriter, r *http.Request, gcp logdriver.GCPLogging, rt *route) {
	if b, ok, err := createFromBody(w, r, gcp, rt); ok {
		respond(w, b, err, bucketConverter(rt.parent))
	}
}

// createFromBody creates the bucket the request describes. ok is false when
// the body could not be decoded and the response is already written.
func createFromBody(
	w http.ResponseWriter, r *http.Request, gcp logdriver.GCPLogging, rt *route,
) (*logdriver.LogBucket, bool, error) {
	var body logBucketJSON
	if !gcprest.DecodeJSON(w, r, &body) {
		return nil, false, nil
	}

	id := r.URL.Query().Get("bucketId")
	if id == "" {
		id = body.Name
	}

	b, err := gcp.CreateBucket(r.Context(), rt.parent, rt.location, &logdriver.LogBucket{
		Name: id, Description: body.Description, RetentionDays: body.RetentionDays, Locked: body.Locked,
		AnalyticsEnabled: body.AnalyticsEnabled, RestrictedFields: body.RestrictedFields,
		IndexConfigs: body.indexConfigs(), CMEKKeyName: body.kmsKey(),
	})

	return b, true, err
}

// updateBucket applies the fields updateMask names. Without a mask only the
// fields the body sets are applied.
func updateBucket(w http.ResponseWriter, r *http.Request, gcp logdriver.GCPLogging, rt *route) {
	if b, ok, err := updateFromBody(w, r, gcp, rt); ok {
		respond(w, b, err, bucketConverter(rt.parent))
	}
}

func updateFromBody(
	w http.ResponseWriter, r *http.Request, gcp logdriver.GCPLogging, rt *route,
) (*logdriver.LogBucket, bool, error) {
	var body logBucketJSON
	if !gcprest.DecodeJSON(w, r, &body) {
		return nil, false, nil
	}

	mask := r.URL.Query().Get("updateMask")
	named := func(field string, present bool) bool {
		if mask == "" {
			return present
		}

		return maskHas(mask, field)
	}

	b, err := gcp.UpdateBucket(r.Context(), rt.parent, rt.location, rt.id, &logdriver.BucketUpdate{
		Description: body.Description, SetDescription: named("description", body.Description != ""),
		RetentionDays: body.RetentionDays, SetRetentionDays: named("retentionDays", body.RetentionDays != 0),
		Locked: body.Locked, SetLocked: named("locked", body.Locked),
		AnalyticsEnabled: body.AnalyticsEnabled, SetAnalytics: named("analyticsEnabled", body.AnalyticsEnabled),
		RestrictedFields: body.RestrictedFields, SetRestrictedFields: named("restrictedFields", body.RestrictedFields != nil),
		IndexConfigs: body.indexConfigs(), SetIndexConfigs: named("indexConfigs", body.IndexConfigs != nil),
		CMEKKeyName: body.kmsKey(),
		SetCMEK:     named("cmekSettings", body.CmekSettings != nil) || named("cmekSettings.kmsKeyName", false),
	})

	return b, true, err
}

// serveAsyncBucket serves createAsync and updateAsync, which finish at once
// and return a done operation holding the bucket. The operation is recorded, so
// a later operations.get returns it again.
func (h *Handler) serveAsyncBucket(w http.ResponseWriter, r *http.Request, gcp logdriver.GCPLogging, rt *route) {
	run := createFromBody

	switch {
	case rt.verb == verbUpdateAsync && rt.id != "":
		run = updateFromBody
	case rt.verb != verbCreateAsync || rt.id != "":
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unrecognized Cloud Logging path")
		return
	}

	if !allow(w, r, http.MethodPost) {
		return
	}

	if b, ok, err := run(w, r, gcp, rt); ok {
		respond(w, b, err, func(b *logdriver.LogBucket) bucketOperationJSON {
			out := bucketConverter(rt.parent)(b)
			op := doneBucketOperation(b.UpdatedAt, &out)
			h.ops.RegisterWithMetadata(op.Name, op.Response, op.Metadata)

			return op
		})
	}
}

// bucketOperationJSON is the google.longrunning.Operation of an async bucket
// call.
type bucketOperationJSON struct {
	Name     string         `json:"name"`
	Done     bool           `json:"done"`
	Metadata map[string]any `json:"metadata"`
	Response any            `json:"response"`
}

func doneBucketOperation(now time.Time, b *logBucketJSON) bucketOperationJSON {
	const typePrefix = "type.googleapis.com/google.logging.v2."

	location, _, _ := strings.Cut(b.Name, "/"+bucketsCollection+"/")

	return bucketOperationJSON{
		Name:     location + "/" + operationsCollection + "/" + opmeta.NewID(now),
		Done:     true,
		Metadata: map[string]any{typeKey: typePrefix + "BucketMetadata", "state": "OPERATION_STATE_SUCCEEDED"},
		Response: struct {
			Type string `json:"@type"`
			logBucketJSON
		}{typePrefix + "LogBucket", *b},
	}
}

func viewConverter(parent, location, bucket string) func(*logdriver.LogView) logViewJSON {
	return func(v *logdriver.LogView) logViewJSON {
		return logViewJSON{
			Name:        bucketName(parent, location, bucket) + "/" + viewsCollection + "/" + v.Name,
			Description: v.Description, Filter: v.Filter,
			CreateTime: formatTime(v.CreatedAt), UpdateTime: formatTime(v.UpdatedAt),
		}
	}
}

func serveViews(w http.ResponseWriter, r *http.Request, gcp logdriver.GCPLogging, rt *route, bucket, id string) {
	convert := viewConverter(rt.parent, rt.location, bucket)

	crud{
		list: func() {
			views, err := gcp.ListViews(r.Context(), rt.parent, rt.location, bucket)
			respondList(w, r, "views", views, err, convert)
		},
		create: func() {
			var body logViewJSON
			if gcprest.DecodeJSON(w, r, &body) {
				v, err := gcp.CreateView(r.Context(), rt.parent, rt.location, bucket, &logdriver.LogView{
					Name: r.URL.Query().Get("viewId"), Description: body.Description, Filter: body.Filter,
				})
				respond(w, v, err, convert)
			}
		},
		get: func() {
			v, err := gcp.GetView(r.Context(), rt.parent, rt.location, bucket, id)
			respond(w, v, err, convert)
		},
		patch: func() {
			var body logViewJSON
			if gcprest.DecodeJSON(w, r, &body) {
				mask := r.URL.Query().Get("updateMask")
				if mask == "" {
					mask = "filter,description"
				}

				v, err := gcp.UpdateView(r.Context(), rt.parent, rt.location, bucket, id,
					&logdriver.LogView{Description: body.Description, Filter: body.Filter}, strings.Split(mask, ","))
				respond(w, v, err, convert)
			}
		},
		remove: func() { respondEmpty(w, gcp.DeleteView(r.Context(), rt.parent, rt.location, bucket, id)) },
	}.serve(w, r, id)
}
