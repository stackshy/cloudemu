package route53resolver

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/services/route53resolver/driver"
)

const (
	// settleDomainImport is how long an import shows IMPORTING when async
	// settling is on.
	settleDomainImport = 2 * time.Second

	// maxImportDomains is the "Number of DNS Firewall domains in a single
	// Amazon S3 file" quota from the Route 53 quotas page.
	maxImportDomains = 250000

	maxDomainLength = 255
	maxLabelLength  = 63
	maxLineBytes    = 1 << 20
	initLineBytes   = 64 << 10

	schemeS3 = "s3"
)

var (
	errInvalidDomain = errors.New("invalid domain")
	errTooManyDomain = errors.New("too many domains")
	errNoObjectStore = errors.New("no S3 service is available")
)

// parseS3URL accepts s3://bucket/key and the https S3 URL forms (virtual-hosted
// and path style) and returns the bucket and key.
func parseS3URL(raw string) (bucket, key string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", "", false
	}

	path := strings.TrimPrefix(u.Path, "/")

	switch u.Scheme {
	case schemeS3:
		bucket, key = u.Host, path
	case "https", "http":
		bucket, key = splitS3HTTPURL(u.Hostname(), path)
	}

	if bucket == "" || key == "" {
		return "", "", false
	}

	return bucket, key, true
}

// splitS3HTTPURL splits the host and path of an https S3 URL into bucket and key.
func splitS3HTTPURL(host, path string) (bucket, key string) {
	if host == "s3.amazonaws.com" || strings.HasPrefix(host, "s3.") || strings.HasPrefix(host, "s3-") {
		bucket, key, _ = strings.Cut(path, "/")

		return bucket, key
	}

	if b, _, found := strings.Cut(host, ".s3"); found {
		return b, path
	}

	return "", ""
}

// validFirewallDomain applies the UpdateFirewallDomains rules: an optional
// leading "*", then only A-Z a-z 0-9 and "-" with "." label separators, 1-255
// characters, no empty labels (a single trailing dot is allowed).
func validFirewallDomain(d string) bool {
	if d == "" || len(d) > maxDomainLength {
		return false
	}

	rest := strings.TrimPrefix(d, "*")
	if rest != d {
		var hasDot bool

		rest, hasDot = strings.CutPrefix(rest, ".")
		if !hasDot {
			return false
		}
	}

	rest = strings.TrimSuffix(rest, ".")
	if rest == "" {
		return false
	}

	for _, label := range strings.Split(rest, ".") {
		if !validDomainLabel(label) {
			return false
		}
	}

	return true
}

func validDomainLabel(label string) bool {
	if label == "" || len(label) > maxLabelLength {
		return false
	}

	for _, c := range label {
		if !isDomainChar(c) {
			return false
		}
	}

	return true
}

func isDomainChar(c rune) bool {
	return c == '-' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// parseDomainFile reads one domain per line, skipping blank lines and
// duplicates, and reports the first invalid line.
func parseDomainFile(data []byte) ([]string, error) {
	var (
		out  []string
		seen = map[string]struct{}{}
		sc   = bufio.NewScanner(bytes.NewReader(data))
		line int
	)

	sc.Buffer(make([]byte, 0, initLineBytes), maxLineBytes)

	for sc.Scan() {
		line++

		d := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff"))
		if d == "" {
			continue
		}

		if !validFirewallDomain(d) {
			return nil, fmt.Errorf("%w %q on line %d", errInvalidDomain, d, line)
		}

		if _, dup := seen[d]; dup {
			continue
		}

		seen[d] = struct{}{}

		out = append(out, d)
		if len(out) > maxImportDomains {
			return nil, fmt.Errorf("%w: file has more than %d domains", errTooManyDomain, maxImportDomains)
		}
	}

	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("reading domain file: %w", err)
	}

	return out, nil
}

// readDomainFile fetches and parses the S3 object behind a domain file URL.
func (m *Mock) readDomainFile(ctx context.Context, bucket, key string) ([]string, error) {
	if m.objects == nil {
		return nil, fmt.Errorf("cannot read s3://%s/%s: %w", bucket, key, errNoObjectStore)
	}

	obj, err := m.objects.GetObject(ctx, bucket, key)
	if err != nil {
		return nil, fmt.Errorf("cannot read s3://%s/%s: %w", bucket, key, err)
	}

	return parseDomainFile(obj.Data)
}

// viewFWDomainList returns a copy of d with the IMPORTING overlay applied
// while an import's settle window is open.
func (m *Mock) viewFWDomainList(d *driver.FirewallDomainList) driver.FirewallDomainList {
	out := *d.Clone()
	out.Status = m.fwDomSettle.State(d.ID, m.opts.Clock.Now(), d.Status)

	if out.Status != d.Status {
		out.StatusMessage = ""
	}

	return out
}

// ImportFirewallDomains replaces a domain list's domains with the contents of
// an S3 file. Like real AWS the file is fetched after the call is accepted, so
// problems with the file end the import as COMPLETE_IMPORT_FAILED with a
// StatusMessage and leave the existing domains untouched.
func (m *Mock) ImportFirewallDomains(
	ctx context.Context, id, operation, domainFileURL string,
) (*driver.FirewallDomainList, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	d, ok := m.fwDomLists.Get(id)
	if !ok {
		return nil, fwDomainListNotFound(id)
	}

	if operation != domainOpReplace {
		return nil, validationErr("Operation must be REPLACE, got %q", operation)
	}

	bucket, key, ok := parseS3URL(domainFileURL)
	if !ok {
		return nil, validationErr("DomainFileUrl %q is not a valid S3 URL", domainFileURL)
	}

	if cur := m.viewFWDomainList(d); cur.Status == fwStatusImporting {
		return nil, conflict("firewall domain list %q is already importing", id)
	}

	domains, err := m.readDomainFile(ctx, bucket, key)
	if err == nil {
		m.fwDomains.Set(id, domains)
	}

	var updated *driver.FirewallDomainList

	_, _ = m.fwDomLists.Mutate(id, func(p **driver.FirewallDomainList) error {
		d := *p
		if err != nil {
			d.Status = fwStatusImportFailed
			d.StatusMessage = err.Error()
		} else {
			d.Status = fwStatusComplete
			d.StatusMessage = ""
			d.DomainCount = i32(len(domains))
		}

		d.ModifiedAt = m.now()
		updated = d

		return nil
	})

	m.fwDomSettle.Begin(id, fwStatusImporting, m.opts.Clock.Now(), m.opts.SettleDuration(settleDomainImport))

	out := m.viewFWDomainList(updated)

	return &out, nil
}
