package monitoring

import (
	"slices"
	"strings"
	"time"
)

const (
	uptimeSuffixLen  = 11
	maxUptimeTimeout = time.Minute
	minRegions       = 3
	httpPort         = 80
	httpsPort        = 443
	methodGet        = "GET"
)

func prepareUptimeCheck(doc map[string]any) error {
	const field = "uptime_check_config"

	if str(doc, fieldDisplayName) == "" {
		return invalidField(field+".display_name", "a display name is required.")
	}

	d, err := parseDuration(field+".timeout", str(doc, "timeout"))
	if err != nil {
		return err
	}

	if d < time.Second || d > maxUptimeTimeout {
		return invalidField(field+".timeout", "must be between 1 and 60 seconds.")
	}

	setDefault(doc, "period", "60s")

	if !slices.Contains([]string{"60s", "300s", "600s", "900s"}, str(doc, "period")) {
		return invalidField(field+".period", "must be 60s, 300s, 600s or 900s.")
	}

	if countSet(doc, "monitoredResource", "resourceGroup", "syntheticMonitor") != 1 {
		return invalidField(field, "exactly one of monitored_resource, resource_group or synthetic_monitor must be set.")
	}

	if obj(doc, "syntheticMonitor") == nil && countSet(doc, "httpCheck", "tcpCheck") != 1 {
		return invalidField(field, "exactly one of http_check or tcp_check must be set.")
	}

	if err := checkProbe(field, doc); err != nil {
		return err
	}

	setDefault(doc, "checkerType", "STATIC_IP_CHECKERS")

	return checkRegions(strList(doc, "selectedRegions"))
}

func countSet(doc map[string]any, keys ...string) int {
	n := 0

	for _, k := range keys {
		if obj(doc, k) != nil {
			n++
		}
	}

	return n
}

func checkProbe(field string, doc map[string]any) error {
	if tcp := obj(doc, "tcpCheck"); tcp != nil {
		if p, ok := num(tcp, "port"); !ok || p <= 0 {
			return invalidField(field+".tcp_check.port", "a port is required.")
		}

		return nil
	}

	if h := obj(doc, "httpCheck"); h != nil {
		return checkHTTPProbe(field, h)
	}

	return nil
}

func checkHTTPProbe(field string, h map[string]any) error {
	setDefault(h, "requestMethod", methodGet)
	setDefault(h, "path", "/")

	if p := str(h, "path"); !strings.HasPrefix(p, "/") {
		h["path"] = "/" + p
	}

	port := httpPort
	if ssl, _ := h["useSsl"].(bool); ssl {
		port = httpsPort
	}

	if p, ok := num(h, "port"); !ok || p == 0 {
		h["port"] = port
	}

	if str(h, "requestMethod") == methodGet && str(h, "body") != "" {
		return invalidField(field+".http_check.body", "a body is not allowed with GET.")
	}

	return nil
}

// checkRegions requires the selected regions to cover at least three checker
// locations. USA alone holds three.
func checkRegions(regions []string) error {
	if len(regions) == 0 {
		return nil
	}

	locations := 0

	for _, r := range regions {
		if r == "USA" {
			locations += minRegions
		} else {
			locations++
		}
	}

	if locations < minRegions {
		return invalidField("uptime_check_config.selected_regions", "the regions must cover at least 3 locations.")
	}

	return nil
}
