package gcs

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

const (
	objectRetentionEnabled = "Enabled"
	// etagMetagenerationTag is the protobuf tag of a bucket etag's only field.
	etagMetagenerationTag = 0x08
)

// verbatimSettings are the bucket fields stored and returned as raw JSON.
func verbatimSettings(res *bucketResource) map[string]*json.RawMessage {
	return map[string]*json.RawMessage{
		"website":    &res.Website,
		"logging":    &res.Logging,
		"billing":    &res.Billing,
		"encryption": &res.Encryption,
		"autoclass":  &res.Autoclass,
		"rpo":        &res.Rpo,
	}
}

// bucketETag is GCS's opaque bucket etag, derived from the metageneration.
func bucketETag(metageneration int64) string {
	buf := binary.AppendUvarint([]byte{etagMetagenerationTag}, uint64(max(metageneration, 0)))

	return base64.StdEncoding.EncodeToString(buf)
}

// withBucketSettings adds soft delete, object retention, default hold and the
// verbatim settings to a bucket resource.
func (h *Handler) withBucketSettings(ctx context.Context, name string, res *bucketResource) {
	if h.softDelete != nil {
		if seconds, effective, err := h.softDelete.BucketSoftDeletePolicyGCS(ctx, name); err == nil {
			res.SoftDeletePolicy = &softDeletePolicy{
				RetentionDurationSeconds: strconv.FormatInt(seconds, 10), EffectiveTime: effective,
			}
		}
	}

	if h.settings == nil {
		return
	}

	if on, err := h.settings.ObjectRetentionEnabledGCS(ctx, name); err == nil && on {
		res.ObjectRetention = &objectRetention{Mode: objectRetentionEnabled}
	}

	hold, extras, err := h.settings.BucketSettingsGCS(ctx, name)
	if err != nil {
		return
	}

	if hold {
		res.DefaultEventBasedHold = &hold
	}

	for key, field := range verbatimSettings(res) {
		*field = extras[key]
	}
}

// applyCreateSettings persists the configuration of a buckets.insert that may
// reject the whole request.
func (h *Handler) applyCreateSettings(r *http.Request, body *bucketResource) error {
	ctx := r.Context()

	if err := h.applyCreateAttrs(ctx, body); err != nil {
		return err
	}

	if err := h.applyIAMConfig(ctx, body.Name, body.IamConfiguration); err != nil {
		return err
	}

	if err := h.applyRetention(ctx, body.Name, body.RetentionPolicy); err != nil {
		return err
	}

	if queryBool(r.URL.Query(), "enableObjectRetention") && h.settings != nil {
		if err := h.settings.EnableObjectRetentionGCS(ctx, body.Name); err != nil {
			return err
		}
	}

	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}

	if err := h.applyBucketSettings(r, body.Name, body, raw); err != nil {
		return err
	}

	return h.applyBucketACLs(r, body.Name, body)
}

// applyCreateAttrs sets the location, storage class and labels of a new bucket.
func (h *Handler) applyCreateAttrs(ctx context.Context, body *bucketResource) error {
	if h.ext != nil {
		if err := h.ext.SetBucketAttrsGCS(ctx, body.Name, body.Location, body.StorageClass); err != nil {
			return err
		}
	}

	if len(body.Labels) == 0 {
		return nil
	}

	return h.bucket.PutBucketTagging(ctx, body.Name, body.Labels)
}

// applyBucketSettings applies softDeletePolicy, defaultEventBasedHold and the
// verbatim settings. A PATCH key set to null removes the setting; a PUT
// replaces, so omitted settings are removed too.
func (h *Handler) applyBucketSettings(r *http.Request, name string, body *bucketResource, raw []byte) error {
	ctx := r.Context()

	if err := h.applySoftDelete(ctx, name, body.SoftDeletePolicy); err != nil {
		return err
	}

	if h.settings == nil {
		return nil
	}

	replace := r.Method == http.MethodPut

	if body.DefaultEventBasedHold != nil || replace {
		on := body.DefaultEventBasedHold != nil && *body.DefaultEventBasedHold
		if err := h.settings.SetBucketDefaultHoldGCS(ctx, name, on); err != nil {
			return err
		}
	}

	return h.applyVerbatimSettings(ctx, name, body, raw, replace)
}

func (h *Handler) applyVerbatimSettings(
	ctx context.Context, name string, body *bucketResource, raw []byte, replace bool,
) error {
	var sent map[string]json.RawMessage
	if err := json.Unmarshal(raw, &sent); err != nil {
		return cerrors.New(cerrors.InvalidArgument, err.Error())
	}

	patch := map[string]json.RawMessage{}

	for key := range verbatimSettings(body) {
		if v, ok := sent[key]; ok {
			patch[key] = v
		}
	}

	return h.settings.SetBucketExtrasGCS(ctx, name, patch, replace)
}

func (h *Handler) applySoftDelete(ctx context.Context, name string, p *softDeletePolicy) error {
	if h.softDelete == nil || p == nil {
		return nil
	}

	var seconds int64

	if p.RetentionDurationSeconds != "" {
		n, err := strconv.ParseInt(p.RetentionDurationSeconds, 10, 64)
		if err != nil {
			return cerrors.Newf(cerrors.InvalidArgument, "invalid retentionDurationSeconds %q", p.RetentionDurationSeconds)
		}

		seconds = n
	}

	return h.softDelete.SetBucketSoftDeletePolicyGCS(ctx, name, seconds)
}

// applyExplicitNulls turns a PATCH key sent as JSON null into the empty value
// that clears it, since decoding a null leaves the field absent.
func applyExplicitNulls(method string, raw []byte, body *bucketResource) {
	if method != http.MethodPatch {
		return
	}

	var sent map[string]json.RawMessage
	if json.Unmarshal(raw, &sent) != nil {
		return
	}

	isNull := func(key string) bool { return string(sent[key]) == "null" }

	if isNull("versioning") {
		body.Versioning = &bucketVersioning{}
	}

	if isNull("lifecycle") {
		body.Lifecycle = &bucketLifecycle{}
	}

	if isNull("cors") {
		body.Cors = []corsRule{}
	}

	if isNull("retentionPolicy") {
		body.RetentionPolicy = &retentionPolicy{}
	}
}

// bucketReadPrecondition evaluates ifMetagenerationMatch/NotMatch on a
// buckets.get.
func (h *Handler) bucketReadPrecondition(r *http.Request, name string) (status int, short bool, err error) {
	pre, err := bucketPrecondition(r.URL.Query())
	if err != nil {
		return 0, false, err
	}

	status, short = evalReadPrecondition(pre, 0, h.bucketMetageneration(r.Context(), name))

	return status, short, nil
}

// bucketCreated returns the bucket's creation time.
func (h *Handler) bucketCreated(ctx context.Context, name string) string {
	buckets, err := h.bucket.ListBuckets(ctx)
	if err != nil {
		return ""
	}

	for _, b := range buckets {
		if b.Name == name {
			return b.CreatedAt
		}
	}

	return ""
}
