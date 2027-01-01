package emr

// deref returns the pointed-to string, or "" for a nil pointer.
func deref(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}

// derefBool returns the pointed-to bool, or def for a nil pointer.
func derefBool(b *bool, def bool) bool {
	if b == nil {
		return def
	}

	return *b
}

// derefInt32 returns the pointed-to int32, or 0 for a nil pointer.
func derefInt32(v *int32) int32 {
	if v == nil {
		return 0
	}

	return *v
}
