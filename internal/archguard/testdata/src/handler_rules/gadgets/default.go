package gadgets

// The other ways to fill in a default.

func tierOf(g *gadget) string {
	if g.Tier == "" { // want
		return "STANDARD"
	}

	return g.Tier
}

type gadgetSpec struct {
	Size    *int
	Port    int32
	Tier    string
	Enabled *bool
}

func ptr[T any](v T) *T { return &v }

func fillSpec(in, out *gadgetSpec) (string, int32) {
	tier := "STANDARD"
	if in.Tier != "" { // want
		tier = in.Tier
	}

	port := int32(8080)
	if in.Port > 0 { // want
		port = in.Port
	}

	out.Tier = defaultTier
	if in.Tier != "" { // want
		out.Tier = in.Tier
	}

	if in.Size == nil { // want
		n := 10
		in.Size = &n
	}

	if in.Enabled == nil { // want
		in.Enabled = ptr(true)
	}

	// Copying a given value over a stored one is no default.
	stored := out.Tier
	if in.Tier != "" {
		stored = in.Tier
	}

	return tier + stored, port
}

func pathOr(p string) string {
	if p == "" {
		return "/"
	}

	return p
}
