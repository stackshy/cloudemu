package configservice

import (
	"maps"
	"slices"
)

type packInputParamJSON struct {
	ParameterName  string `json:"ParameterName"`
	ParameterValue string `json:"ParameterValue"`
}

func packParamsToMap(in []packInputParamJSON) map[string]string {
	if len(in) == 0 {
		return nil
	}

	out := make(map[string]string, len(in))
	for _, p := range in {
		out[p.ParameterName] = p.ParameterValue
	}

	return out
}

func packParamsToWire(in map[string]string) []packInputParamJSON {
	out := make([]packInputParamJSON, 0, len(in))
	for _, name := range slices.Sorted(maps.Keys(in)) {
		out = append(out, packInputParamJSON{ParameterName: name, ParameterValue: in[name]})
	}

	return out
}
