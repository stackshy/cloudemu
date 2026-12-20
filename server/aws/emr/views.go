package emr

func clusterSummaries(in []*cluster) []clusterSummaryWire {
	if in == nil {
		return nil
	}

	out := make([]clusterSummaryWire, 0, len(in))
	for _, x := range in {
		out = append(out, toClusterSummaryWire(x))
	}

	return out
}
func stepSummaries(in []*step) []stepSummaryWire {
	if in == nil {
		return nil
	}

	out := make([]stepSummaryWire, 0, len(in))
	for _, x := range in {
		out = append(out, toStepSummaryWire(x))
	}

	return out
}
func groupViews(in []*instanceGroup) []instanceGroupWire {
	if in == nil {
		return nil
	}

	out := make([]instanceGroupWire, 0, len(in))
	for _, x := range in {
		out = append(out, toInstanceGroupWire(x))
	}

	return out
}
func instanceViews(in []*instance) []instanceWire {
	if in == nil {
		return nil
	}

	out := make([]instanceWire, 0, len(in))
	for _, x := range in {
		out = append(out, toInstanceWire(x))
	}

	return out
}
func bootstrapViews(in []bootstrapAction) []commandWire {
	if in == nil {
		return nil
	}

	out := make([]commandWire, 0, len(in))
	for _, x := range in {
		out = append(out, commandWire{Name: x.Name, ScriptPath: x.ScriptPath, Args: x.Args})
	}

	return out
}
func securityViews(in []securityConfigurationSummaryWire) []securityConfigurationSummaryResponse {
	if in == nil {
		return nil
	}

	out := make([]securityConfigurationSummaryResponse, 0, len(in))
	for _, x := range in {
		out = append(out, securityConfigurationSummaryResponse{Name: x.Name, CreationDateTime: epoch(x.Created)})
	}

	return out
}

type securityConfigurationSummaryResponse struct {
	Name             string   `json:"Name"`
	CreationDateTime *float64 `json:"CreationDateTime"`
}
