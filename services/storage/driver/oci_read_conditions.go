package driver

// OCIReadConditions are the if-match and if-none-match of GetObject and
// HeadObject. An empty one is absent.
type OCIReadConditions struct {
	IfMatch     string
	IfNoneMatch string
}

// OCIObjectRead is an object read under OCIReadConditions. A failed if-match is
// an error with this as its detail.
type OCIObjectRead struct {
	Info ObjectInfo
	// Details are those of the current version, nil for one read by its id.
	Details *OCIObjectDetails
	Data    []byte // nil from HeadObjectIf
	// NotModified means the if-none-match names this version, so the caller's
	// copy is current. Data is nil then.
	NotModified bool
}
