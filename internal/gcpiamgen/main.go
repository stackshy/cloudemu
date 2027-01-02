// Command gcpiamgen rebuilds the IAM catalog of predefined roles and
// permissions (services/iam/driver/gcproles/roles.txt and permissions.txt) from
// saved copies of Google's public IAM reference pages.
//
// It reads local files only, so `go generate ./...` does not run it. To
// refresh the catalog, save the support level page, the index and one page
// per service into a directory (for example /tmp/gcp-iam-pages):
//
//	dir=/tmp/gcp-iam-pages
//	mkdir -p "$dir/roles-permissions"
//	curl -fsSL https://docs.cloud.google.com/iam/docs/custom-roles-permissions-support \
//	  -o "$dir/custom-roles-permissions-support.html"
//	curl -fsSL https://docs.cloud.google.com/iam/docs/roles-permissions \
//	  -o "$dir/roles-permissions.html"
//	grep -oE 'href="/iam/docs/roles-permissions/[a-z0-9-]+"' "$dir/roles-permissions.html" |
//	  sed 's|.*/||;s|"$||' | sort -u | while read -r s; do
//	    curl -fsSL "https://docs.cloud.google.com/iam/docs/roles-permissions/$s" \
//	      -o "$dir/roles-permissions/$s.html"
//	  done
//
// Then run it from the module root with that directory and the date the pages
// were downloaded, and review the diff:
//
//	go run ./internal/gcpiamgen -pages "$dir" -date YYYY-MM-DD
package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	docsHost    = "https://docs.cloud.google.com"
	supportPath = "/iam/docs/custom-roles-permissions-support"
	rolesPath   = "/iam/docs/roles-permissions"

	supportFile    = "custom-roles-permissions-support.html"
	rolesIndexFile = "roles-permissions.html"
	rolesDir       = "roles-permissions"
	pageExt        = ".html"

	catalogDir = "services/iam/driver/gcproles"
	// outputMode is the permission for a newly written file. git tracks only the
	// executable bit, so the checked-in mode is unaffected.
	outputMode = 0o600

	maxPageBytes = 64 << 20

	// A service page says so when a section has no table.
	noRolesNote       = "There are no IAM roles for this service"
	noPermissionsNote = "There are no IAM permissions for this service"
	// rolesOnlyService is the page of the job function roles, which has no
	// permissions section.
	rolesOnlyService = "jobfunctions"

	stageGA   = "GA"
	stageBeta = "BETA"

	// license is the attribution the pages' license asks for.
	license = "# Copyright Google LLC, licensed under CC BY 4.0 (https://creativecommons.org/licenses/by/4.0/).\n" +
		"# Changes: extracted from the HTML tables and regrouped by internal/gcpiamgen.\n"
)

var (
	errArgs  = errors.New("invalid arguments")
	errParse = errors.New("page layout not recognized")
)

// The parts of the reference pages the catalog is built from.
var (
	supportRow = regexp.MustCompile(
		`<td class="column1-class"><code[^>]*>([^<]+)</code></td>\s*<td class="column2-class"><code[^>]*>([^<]+)</code></td>`)
	serviceLink = regexp.MustCompile(`href="` + rolesPath + `/([a-z0-9-]+)"`)

	roleTitle       = regexp.MustCompile(`(?s)<h4 class="role-title[^>]*>(.*?)</h4>`)
	roleName        = regexp.MustCompile(`\(<code[^>]*>(roles/[^<]+)</code>\)`)
	roleDescription = regexp.MustCompile(`(?s)<span class="role-description[^>]*>(.*?)</span>`)
	rolePermissions = regexp.MustCompile(`(?s)<td class="role-permissions">(.*?)</td>`)
	notice          = regexp.MustCompile(`(?s)<aside.*?</aside>`)
	launchStage     = regexp.MustCompile(`(?s)<sup[^>]*>(.*?)</sup>`)

	permissionName = regexp.MustCompile(`<h4 class="permission-name[^>]*><code[^>]*>([^<]+)</code></h4>`)
	basicRole      = regexp.MustCompile(`<code class="role-name"[^>]*>roles/([a-z]+)</code>`)

	code = regexp.MustCompile(`<code[^>]*>([^<]+)</code>`)
	tag  = regexp.MustCompile(`<[^>]*>`)
)

// basicRoles are the basic roles in the order permissions.txt lists them.
func basicRoles() []string {
	return []string{"admin", "owner", "writer", "editor", "reader", "viewer"}
}

// role is one predefined role.
type role struct {
	name, stage, title, description string
	permissions                     []string
}

// catalog is everything read from the pages.
type catalog struct {
	support map[string]string          // permission -> custom role support level
	basic   map[string]map[string]bool // permission -> basic roles that include it
	roles   map[string]role
}

func main() {
	pagesDir := flag.String("pages", "", "directory containing saved reference pages (required)")
	date := flag.String("date", "", "date the pages were read, in YYYY-MM-DD format (required)")
	flag.Parse()

	if err := validateArgs(*pagesDir, *date); err != nil {
		log.Fatalf("gcpiamgen: %v", err)
	}

	c, err := read(*pagesDir)
	if err != nil {
		log.Fatalf("gcpiamgen: %v", err)
	}

	for name, data := range map[string]string{
		"permissions.txt": c.renderPermissions(*date),
		"roles.txt":       c.renderRoles(*date),
	} {
		if err := os.WriteFile(filepath.Join(catalogDir, name), []byte(data), outputMode); err != nil {
			log.Fatalf("gcpiamgen: %v", err)
		}
	}
}

func validateArgs(pagesDir, date string) error {
	if pagesDir == "" {
		return fmt.Errorf("%w: -pages is required", errArgs)
	}

	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return fmt.Errorf("%w: -date must be YYYY-MM-DD (got %q)", errArgs, date)
	}

	return nil
}

// read loads the support level page, the index and the page of every service
// from dir.
func read(dir string) (*catalog, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	c := &catalog{support: map[string]string{}, basic: map[string]map[string]bool{}, roles: map[string]role{}}

	support, err := readPage(root, supportFile)
	if err != nil {
		return nil, err
	}

	for _, m := range supportRow.FindAllStringSubmatch(support, -1) {
		c.support[m[1]] = m[2]
	}

	index, err := readPage(root, rolesIndexFile)
	if err != nil {
		return nil, err
	}

	services := serviceSlugs(index)
	if len(c.support) == 0 || len(services) == 0 {
		return nil, fmt.Errorf("%w: %d permissions, %d services", errParse, len(c.support), len(services))
	}

	if err := c.loadServices(root, services); err != nil {
		return nil, err
	}

	if err := c.checkRolePermissions(); err != nil {
		return nil, err
	}

	return c, nil
}

// checkRolePermissions refuses a role with a permission the support level page
// does not list: the pages disagree, and "*" would stand for another set.
func (c *catalog) checkRolePermissions() error {
	for _, name := range slices.Sorted(maps.Keys(c.roles)) {
		for _, p := range c.roles[name].permissions {
			if _, ok := c.support[p]; !ok {
				return fmt.Errorf("%w: %s has permission %q, which %s does not list", errParse, name, p, supportFile)
			}
		}
	}

	return nil
}

func serviceSlugs(index string) []string {
	seen := map[string]bool{}
	for _, m := range serviceLink.FindAllStringSubmatch(index, -1) {
		seen[m[1]] = true
	}

	return slices.Sorted(maps.Keys(seen))
}

func (c *catalog) loadServices(root *os.Root, services []string) error {
	for _, s := range services {
		page, err := readPage(root, filepath.Join(rolesDir, s+pageExt))
		if err != nil {
			return err
		}

		if err := c.addService(s, page); err != nil {
			return fmt.Errorf("%s: %w", s, err)
		}
	}

	return nil
}

// readPage returns a saved page without the line-break hints that split its names.
func readPage(root *os.Root, name string) (string, error) {
	f, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()

	// The extra byte shows that a page is over the limit and would be cut.
	body, err := io.ReadAll(io.LimitReader(f, maxPageBytes+1))
	if err != nil {
		return "", err
	}

	if len(body) > maxPageBytes {
		return "", fmt.Errorf("%w: %s is larger than %d bytes", errParse, name, maxPageBytes)
	}

	return strings.ReplaceAll(string(body), "<wbr>", ""), nil
}

// addService adds the roles and the basic role grants of one service page.
func (c *catalog) addService(service, page string) error {
	var roles, permissions int

	for _, row := range strings.Split(page, "<tr")[1:] {
		if m := permissionName.FindStringSubmatch(row); m != nil {
			c.addBasicRoles(m[1], row)

			permissions++

			continue
		}

		if !roleTitle.MatchString(row) {
			continue
		}

		r, err := parseRole(row)
		if err != nil {
			return err
		}

		c.roles[r.name] = r
		roles++
	}

	// Without its note, a section with nothing parsed has a changed layout.
	if roles == 0 && !strings.Contains(page, noRolesNote) {
		return fmt.Errorf("%w: no roles", errParse)
	}

	if permissions == 0 && service != rolesOnlyService && !strings.Contains(page, noPermissionsNote) {
		return fmt.Errorf("%w: no permissions", errParse)
	}

	return nil
}

func (c *catalog) addBasicRoles(permission, row string) {
	if c.basic[permission] == nil {
		c.basic[permission] = map[string]bool{}
	}

	for _, m := range basicRole.FindAllStringSubmatch(row, -1) {
		c.basic[permission][m[1]] = true
	}
}

func parseRole(row string) (role, error) {
	name := roleName.FindStringSubmatch(row)
	description := roleDescription.FindStringSubmatch(row)
	permissions := rolePermissions.FindStringSubmatch(row)

	if name == nil || description == nil || permissions == nil {
		return role{}, fmt.Errorf("%w: role row %.200q", errParse, row)
	}

	title := roleTitle.FindStringSubmatch(row)[1]
	// Notes and warnings about using a role are not part of its description.
	r := role{name: name[1], stage: stageGA, description: text(notice.ReplaceAllString(description[1], ""))}

	if m := launchStage.FindStringSubmatch(title); m != nil {
		if stage := strings.ToUpper(text(m[1])); stage != stageBeta {
			return role{}, fmt.Errorf("%w: %s has launch stage %q", errParse, r.name, stage)
		}

		r.stage = stageBeta
	}

	r.title = text(launchStage.ReplaceAllString(title, ""))

	for _, m := range code.FindAllStringSubmatch(permissions[1], -1) {
		// "storage.objects.*" heads the list of the permissions it stands for.
		if !strings.HasSuffix(m[1], "*") {
			r.permissions = append(r.permissions, m[1])
		}
	}

	return r, nil
}

// text is the text of an HTML fragment on one line.
func text(fragment string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tag.ReplaceAllString(fragment, ""))), " ")
}

// split cuts a permission into its resource and verb.
func split(permission string) (resource, verb string) {
	i := strings.LastIndex(permission, ".")
	return permission[:i], permission[i+1:]
}

// renderPermissions returns permissions.txt: one line per resource, support
// level and set of basic roles.
func (c *catalog) renderPermissions(date string) string {
	type key struct{ resource, support, basic string }

	verbs := map[key][]string{}

	for p, support := range c.support {
		var in []string

		for _, b := range basicRoles() {
			if c.basic[p][b] {
				in = append(in, b)
			}
		}

		resource, verb := split(p)
		k := key{resource, support, cmp.Or(strings.Join(in, ","), "-")}
		verbs[k] = append(verbs[k], verb)
	}

	var b strings.Builder

	fmt.Fprintf(&b, "# Source: %s%s (read %s)\n# and %s%s (basic roles).\n", docsHost, supportPath, date, docsHost, rolesPath)
	b.WriteString(license)
	b.WriteString("# resource<TAB>custom role support<TAB>basic roles that include it, or -<TAB>verbs\n")

	keys := slices.SortedFunc(maps.Keys(verbs), func(x, y key) int {
		return cmp.Or(cmp.Compare(x.resource, y.resource), cmp.Compare(x.support, y.support), cmp.Compare(x.basic, y.basic))
	})
	for _, k := range keys {
		slices.Sort(verbs[k])
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\n", k.resource, k.support, k.basic, strings.Join(verbs[k], " "))
	}

	return b.String()
}

// renderRoles returns roles.txt: one line per role.
func (c *catalog) renderRoles(date string) string {
	total := map[string]int{}

	for p := range c.support {
		resource, _ := split(p)
		total[resource]++
	}

	var b strings.Builder

	fmt.Fprintf(&b, "# Source: %s%s (read %s).\n", docsHost, rolesPath, date)
	b.WriteString(license)
	b.WriteString("# name<TAB>stage<TAB>title<TAB>description<TAB>resource:verb,verb ... (* = all verbs of the resource, if several)\n")

	for _, name := range slices.Sorted(maps.Keys(c.roles)) {
		r := c.roles[name]
		verbs := map[string][]string{}

		for _, p := range slices.Compact(slices.Sorted(slices.Values(r.permissions))) {
			resource, verb := split(p)
			verbs[resource] = append(verbs[resource], verb)
		}

		grants := make([]string, 0, len(verbs))

		for _, resource := range slices.Sorted(maps.Keys(verbs)) {
			list := strings.Join(verbs[resource], ",")
			if n := len(verbs[resource]); n > 1 && n == total[resource] {
				list = "*"
			}

			grants = append(grants, resource+":"+list)
		}

		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\n", r.name, r.stage, r.title, r.description, strings.Join(grants, " "))
	}

	return b.String()
}
