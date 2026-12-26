package cloudfunctions

import "strconv"

const (
	fieldRuntime          = "runtime"
	fieldIngressSettings  = "ingressSettings"
	fieldDockerRegistry   = "dockerRegistry"
	fieldSourceArchive    = "sourceArchiveUrl"
	fieldSourceUpload     = "sourceUploadUrl"
	fieldSourceRepository = "sourceRepository"
)

// maskGen1Patch reduces a v1 PATCH body to what its update mask names. A field
// outside the mask is dropped, and a named one the body leaves out takes the
// value a function created without it has. What is left are the values to write.
// Without a mask the body stays as it is and only its non-empty fields apply.
func maskGen1Patch(body *cloudFunction, mask updateMask, p functionPath) {
	if !mask.explicit() {
		return
	}

	for _, f := range []struct {
		field    string
		value    *string
		fallback string
	}{
		{field: fieldRuntime, value: &body.Runtime},
		{field: "entryPoint", value: &body.EntryPoint, fallback: p.name},
		{field: "timeout", value: &body.Timeout, fallback: strconv.Itoa(gen1DefaultTimeoutSeconds) + "s"},
		{field: "serviceAccountEmail", value: &body.ServiceAccountEmail, fallback: gen1ServiceAccount(p.project)},
		{field: fieldIngressSettings, value: &body.IngressSettings, fallback: defaultIngress},
		{field: fieldDockerRegistry, value: &body.DockerRegistry, fallback: defaultDockerRegistry},
		{field: fieldSourceArchive, value: &body.SourceArchiveURL},
		{field: fieldSourceUpload, value: &body.SourceUploadURL},
	} {
		*f.value = maskedValue(mask, f.field, *f.value, f.fallback)
	}

	body.AvailableMemory = maskedValue(mask, "availableMemoryMb", body.AvailableMemory, gen1DefaultMemoryMb)
	body.Labels = maskedMap(mask, "labels", body.Labels)
	body.EnvVariables = maskedMap(mask, "environmentVariables", body.EnvVariables)

	if !mask.covers(fieldSourceRepository) && !mask.reachesInto(fieldSourceRepository) {
		body.SourceRepository = nil
	}
}

func maskedValue[T comparable](mask updateMask, field string, value, fallback T) T {
	var zero T

	switch {
	case !mask.covers(field):
		return zero
	case value == zero:
		return fallback
	default:
		return value
	}
}

// maskedMap returns nil for a field outside the mask, which the backend leaves
// alone, and an empty map for one to clear.
func maskedMap(mask updateMask, field string, value map[string]string) map[string]string {
	switch {
	case !mask.covers(field):
		return nil
	case value == nil:
		return map[string]string{}
	default:
		return value
	}
}

// applyGen1Source records the deploy source of a masked PATCH body. A function
// has a single source, so a new one replaces whichever it had.
func applyGen1Source(m *gen1Meta, body *cloudFunction, mask updateMask) {
	if body.SourceArchiveURL != "" || body.SourceUploadURL != "" || body.SourceRepository != nil {
		m.sourceArchiveURL = body.SourceArchiveURL
		m.sourceUploadURL = body.SourceUploadURL
		m.sourceRepository = body.SourceRepository

		return
	}

	if mask.names(fieldSourceArchive) {
		m.sourceArchiveURL = ""
	}

	if mask.names(fieldSourceUpload) {
		m.sourceUploadURL = ""
	}

	if mask.names(fieldSourceRepository) {
		m.sourceRepository = nil
	}
}
