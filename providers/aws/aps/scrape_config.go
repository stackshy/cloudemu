package aps

import (
	"net/netip"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// Restrictions of an APS managed collector on its scrape configuration.
const (
	minScrapeInterval = 30 * time.Second
	// defaultScrapeInterval is what Prometheus uses when no interval is set.
	defaultScrapeInterval = time.Minute
	kubernetesAPIHost     = "kubernetes.default.svc"
	serviceAccountFile    = "/var/run/secrets/kubernetes.io/serviceaccount/token"

	// exporterJobOpenSearch and exporterJobKafka are the job names a scrape
	// configuration must contain when the scraper runs that managed exporter.
	exporterJobOpenSearch = "opensearch-exporter"
	exporterJobKafka      = "kafka-exporter"
)

// Service discovery sections. The suffix marks every kind Prometheus knows.
const (
	sdSuffix       = "_sd_configs"
	sdKubernetes   = "kubernetes_sd_configs"
	sdDNS          = "dns_sd_configs"
	fieldScrapeCfg = "scrapeConfiguration"
)

// scrapeConfigFile is the subset of a Prometheus configuration a managed
// collector accepts: strict decoding rejects every other top-level section.
type scrapeConfigFile struct {
	Global        scrapeGlobal `yaml:"global"`
	ScrapeConfigs []scrapeJob  `yaml:"scrape_configs"`
}

// scrapeGlobal and scrapeJob collect the settings that are not validated in
// Rest.
type scrapeGlobal struct {
	ScrapeInterval string               `yaml:"scrape_interval"`
	ScrapeTimeout  string               `yaml:"scrape_timeout"`
	Rest           map[string]yaml.Node `yaml:",inline"`
}

type scrapeJob struct {
	JobName        string               `yaml:"job_name"`
	ScrapeInterval string               `yaml:"scrape_interval"`
	ScrapeTimeout  string               `yaml:"scrape_timeout"`
	Authorization  *scrapeAuthorization `yaml:"authorization"`
	StaticConfigs  []scrapeStatic       `yaml:"static_configs"`
	Rest           map[string]yaml.Node `yaml:",inline"`
}

type scrapeAuthorization struct {
	Type            string               `yaml:"type"`
	CredentialsFile string               `yaml:"credentials_file"`
	Rest            map[string]yaml.Node `yaml:",inline"`
}

type scrapeStatic struct {
	Targets []string             `yaml:"targets"`
	Rest    map[string]yaml.Node `yaml:",inline"`
}

func invalidScrapeConfig(format string, args ...any) error {
	return validation(fieldScrapeCfg, "Invalid scrape configuration: "+format, args...)
}

// checkScrapeConfiguration validates a scraper's base64 scrape configuration
// against the managed collector's documented restrictions for its source and
// exporters.
func checkScrapeConfiguration(blob string, source driver.ScraperSource, exporters []driver.ScraperExporter) error {
	raw, err := decodeDefinition(fieldScrapeCfg, blob)
	if err != nil {
		return err
	}

	var file scrapeConfigFile
	if err = decodeStrictYAML(raw, &file); err != nil {
		return invalidScrapeConfig("%v", err)
	}

	interval, err := checkScrapeTiming("global", file.Global.ScrapeInterval, file.Global.ScrapeTimeout, defaultScrapeInterval)
	if err != nil {
		return err
	}

	jobs := map[string]bool{}

	for i := range file.ScrapeConfigs {
		job := &file.ScrapeConfigs[i]

		if job.JobName == "" {
			return invalidScrapeConfig("job_name is empty")
		}

		if jobs[job.JobName] {
			return invalidScrapeConfig("found multiple scrape configs with job name %q", job.JobName)
		}

		jobs[job.JobName] = true

		if err := job.check(source.EKS != nil, interval); err != nil {
			return err
		}
	}

	return checkExporterJobs(jobs, exporters)
}

// checkExporterJobs checks that each managed exporter has its named job.
func checkExporterJobs(jobs map[string]bool, exporters []driver.ScraperExporter) error {
	for i := range exporters {
		want := exporterJobOpenSearch
		if exporters[i].Kafka != nil {
			want = exporterJobKafka
		}

		if !jobs[want] {
			return invalidScrapeConfig("a scraper with this exporter needs a job named %q", want)
		}
	}

	return nil
}

// checkScrapeTiming checks an interval and timeout that may each be unset, and
// returns the interval in effect: its own, or else the inherited one.
func checkScrapeTiming(where, interval, timeout string, inherited time.Duration) (time.Duration, error) {
	every, ok := parsePromDuration(interval)
	if interval != "" && !ok {
		return 0, invalidScrapeConfig("%s: not a valid duration string: %q", where, interval)
	}

	if interval != "" && every < minScrapeInterval {
		return 0, invalidScrapeConfig("%s: scrape_interval must be at least %s", where, minScrapeInterval)
	}

	if interval == "" {
		every = inherited
	}

	limit, ok := parsePromDuration(timeout)
	if timeout != "" && !ok {
		return 0, invalidScrapeConfig("%s: not a valid duration string: %q", where, timeout)
	}

	if limit > every {
		return 0, invalidScrapeConfig("%s: scrape timeout greater than scrape interval", where)
	}

	return every, nil
}

// check validates a job; interval is the one it inherits from the global section.
func (j *scrapeJob) check(eks bool, interval time.Duration) error {
	if _, err := checkScrapeTiming("job "+j.JobName, j.ScrapeInterval, j.ScrapeTimeout, interval); err != nil {
		return err
	}

	allowed := []string{sdKubernetes}
	if !eks {
		allowed = append(allowed, sdDNS)
	}

	for key := range j.Rest {
		if strings.HasSuffix(key, sdSuffix) && !slices.Contains(allowed, key) {
			return invalidScrapeConfig("job %s: %s is not supported, use %s", j.JobName, key, strings.Join(allowed, " or "))
		}
	}

	// The remaining restrictions are documented for collectors in an EKS cluster.
	if !eks {
		return nil
	}

	if err := j.checkAuthorization(); err != nil {
		return err
	}

	return j.checkTargets()
}

func (j *scrapeJob) checkAuthorization() error {
	a := j.Authorization
	if a == nil {
		return nil
	}

	if (a.Type != "" && !strings.EqualFold(a.Type, "Bearer")) || a.CredentialsFile != serviceAccountFile {
		return invalidScrapeConfig("job %s: authorization must be of type Bearer with credentials_file %s", j.JobName, serviceAccountFile)
	}

	return nil
}

// checkTargets checks that static targets are IP addresses, or the Kubernetes
// API server, optionally with a port.
func (j *scrapeJob) checkTargets() error {
	for i := range j.StaticConfigs {
		for _, target := range j.StaticConfigs[i].Targets {
			if !isScrapeTarget(target) {
				return invalidScrapeConfig("job %s: static target %q must be an IP address", j.JobName, target)
			}
		}
	}

	return nil
}

func isScrapeTarget(target string) bool {
	if target == kubernetesAPIHost || strings.HasPrefix(target, kubernetesAPIHost+":") {
		return true
	}

	if _, err := netip.ParseAddrPort(target); err == nil {
		return true
	}

	_, err := netip.ParseAddr(target)

	return err == nil
}
