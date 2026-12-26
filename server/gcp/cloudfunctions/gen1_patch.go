package cloudfunctions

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
func (h *Handler) maskGen1Patch(body *cloudFunction, mask updateMask, p functionPath) {
	if !mask.explicit() {
		return
	}

	h.applyGen1Defaults(body, p)

	for _, f := range []struct {
		field string
		value *string
	}{
		{fieldRuntime, &body.Runtime},
		{"entryPoint", &body.EntryPoint},
		{"timeout", &body.Timeout},
		{"serviceAccountEmail", &body.ServiceAccountEmail},
		{fieldIngressSettings, &body.IngressSettings},
		{fieldDockerRegistry, &body.DockerRegistry},
		{fieldSourceArchive, &body.SourceArchiveURL},
		{fieldSourceUpload, &body.SourceUploadURL},
	} {
		if !mask.covers(f.field) {
			*f.value = ""
		}
	}

	if !mask.covers("availableMemoryMb") {
		body.AvailableMemory = 0
	}

	body.Labels = maskedMap(mask, "labels", body.Labels)
	body.EnvVariables = maskedMap(mask, "environmentVariables", body.EnvVariables)

	if !mask.covers(fieldSourceRepository) && !mask.reachesInto(fieldSourceRepository) {
		body.SourceRepository = nil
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
