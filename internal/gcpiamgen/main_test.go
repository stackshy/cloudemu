package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const supportPage = `<table>
<tr><td class="column1-class"><code translate="no" dir="ltr">iam.denypolicies.create</code></td>
  <td class="column2-class"><code translate="no" dir="ltr">NOT_SUPPORTED</code></td></tr>
<tr><td class="column1-class"><code>storage.objects.get</code></td>
  <td class="column2-class"><code>SUPPORTED</code></td></tr>
<tr><td class="column1-class"><code>storage.objects.list</code></td>
  <td class="column2-class"><code>SUPPORTED</code></td></tr>
<tr><td class="column1-class"><code>storage.folders.get</code></td>
  <td class="column2-class"><code>SUPPORTED</code></td></tr>
</table>`

const storagePage = `<table>
<tr>
<td class="role-description">
<h4 class="role-title add-link" id="storage.viewer">Storage &amp; Viewer
<sup class="launch-stage-pre-ga">Beta</sup>
</h4>
<p>(<code translate="no">roles/<wbr>storage.viewer</code>)</p>
<span class="role-description custom"><p>
Views objects.
</p><aside class="note">Not part of it.</aside></span>
</td>
<td class="role-permissions">
  <span class="iamperm-wildcard"><code>storage.objects.*</code></span>
  <ul><li><code>storage.<wbr>objects.<wbr>list</code></li><li><code>storage.objects.get</code></li></ul>
  <p><code>storage.folders.get</code></p>
</td>
</tr>
<tr>
<td><h4 class="permission-name add-link" id="x"><code>storage.objects.get</code></h4></td>
<td>
<a>Viewer</a> (<code class="role-name" translate="no">roles/<wbr>viewer</code>)
<a>Owner</a> (<code class="role-name" translate="no">roles/<wbr>owner</code>)
<a>Storage Viewer</a> (<code class="role-name" translate="no">roles/<wbr>storage.viewer</code>)
</td>
</tr>
</table>`

// writePages writes the saved reference pages with storage as the only service.
func writePages(t *testing.T, storage string) string {
	t.Helper()

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, rolesDir), 0o755); err != nil {
		t.Fatal(err)
	}

	for name, body := range map[string]string{
		supportFile:                             supportPage,
		rolesIndexFile:                          `<a href="/iam/docs/roles-permissions/storage">Storage</a>`,
		filepath.Join(rolesDir, "storage.html"): storage,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return dir
}

// rows returns the lines of a rendered file without its comments.
func rows(data string) string {
	var out []string

	for _, line := range strings.Split(data, "\n") {
		if !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}

	return strings.Join(out, "\n")
}

func TestValidateArgs(t *testing.T) {
	if err := validateArgs("/tmp/pages", "2026-12-25"); err != nil {
		t.Errorf("valid args rejected: %v", err)
	}

	cases := map[string][2]string{
		"missing pages":    {"", "2026-12-25"},
		"missing date":     {"/tmp/pages", ""},
		"single digit day": {"/tmp/pages", "2026-12-5"},
		"invalid calendar": {"/tmp/pages", "2026-02-30"},
		"timestamp":        {"/tmp/pages", "2026-12-25T00:00:00Z"},
		"not a date":       {"/tmp/pages", "yesterday"},
	}

	for name, args := range cases {
		if err := validateArgs(args[0], args[1]); !errors.Is(err, errArgs) {
			t.Errorf("%s: err = %v, want errArgs", name, err)
		}
	}
}

func TestRender(t *testing.T) {
	c, err := read(writePages(t, storagePage))
	if err != nil {
		t.Fatal(err)
	}

	permissions, roles := c.renderPermissions("2026-12-25"), c.renderRoles("2026-12-25")

	want := "iam.denypolicies\tNOT_SUPPORTED\t-\tcreate\n" +
		"storage.folders\tSUPPORTED\t-\tget\n" +
		"storage.objects\tSUPPORTED\t-\tlist\n" +
		"storage.objects\tSUPPORTED\towner,viewer\tget\n"
	if got := rows(permissions); got != want {
		t.Errorf("permissions.txt =\n%s\nwant\n%s", got, want)
	}

	want = "roles/storage.viewer\tBETA\tStorage & Viewer\tViews objects.\tstorage.folders:get storage.objects:*\n"
	if got := rows(roles); got != want {
		t.Errorf("roles.txt =\n%s\nwant\n%s", got, want)
	}

	for name, data := range map[string]string{"permissions.txt": permissions, "roles.txt": roles} {
		if !strings.Contains(data, "CC BY 4.0") || !strings.Contains(data, "read 2026-12-25") {
			t.Errorf("%s header lacks the license or date: %.400s", name, data)
		}
	}
}

// A changed page layout stops the run instead of writing a partial catalog.
func TestReadRejectsUnknownLayout(t *testing.T) {
	for name, page := range map[string]string{
		"no permissions":          strings.ReplaceAll(storagePage, "role-permissions", "other"),
		"unknown stage":           strings.ReplaceAll(storagePage, "Beta", "Alpha"),
		"empty page":              "",
		"renamed role title":      strings.ReplaceAll(storagePage, "role-title", "new-role-title"),
		"renamed permission name": strings.ReplaceAll(storagePage, "permission-name", "new-permission-name"),
		// The role has as many objects verbs as the catalog, but not the same.
		"permission not in the catalog": strings.ReplaceAll(storagePage, "objects.<wbr>list", "objects.delete"),
		"page over the size limit":      storagePage + strings.Repeat(" ", maxPageBytes),
	} {
		if _, err := read(writePages(t, page)); !errors.Is(err, errParse) {
			t.Errorf("%s: err = %v, want errParse", name, err)
		}
	}

	dir := writePages(t, storagePage)
	if err := os.Remove(filepath.Join(dir, rolesDir, "storage.html")); err != nil {
		t.Fatal(err)
	}

	if _, err := read(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing service page: err = %v, want os.ErrNotExist", err)
	}

	if _, err := read(filepath.Join(dir, "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing dir: err = %v, want os.ErrNotExist", err)
	}
}

// A service with no roles or no permissions says so, and is not refused.
func TestReadAcceptsEmptySections(t *testing.T) {
	roles, permission, _ := strings.Cut(storagePage, "<tr>\n<td><h4")

	for name, page := range map[string]string{
		"no roles":       "<p>" + noRolesNote + ".</p><table><tr>\n<td><h4" + permission,
		"no permissions": roles + "</table><p>" + noPermissionsNote + ".</p>",
	} {
		if _, err := read(writePages(t, page)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
