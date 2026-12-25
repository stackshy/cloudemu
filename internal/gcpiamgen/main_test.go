package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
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

// docsSite serves the reference pages with storage as the only service.
func docsSite(t *testing.T, storage string) string {
	t.Helper()

	mux := http.NewServeMux()
	for path, body := range map[string]string{
		supportPath:            supportPage,
		rolesPath:              `<a href="/iam/docs/roles-permissions/storage">Storage</a>`,
		rolesPath + "/storage": storage,
	} {
		mux.HandleFunc(path, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
	}

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	return srv.URL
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

func TestRender(t *testing.T) {
	c, err := read(context.Background(), docsSite(t, storagePage))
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
		"no permissions": strings.ReplaceAll(storagePage, "role-permissions", "other"),
		"unknown stage":  strings.ReplaceAll(storagePage, "Beta", "Alpha"),
	} {
		if _, err := read(context.Background(), docsSite(t, page)); !errors.Is(err, errParse) {
			t.Errorf("%s: err = %v, want errParse", name, err)
		}
	}

	if _, err := read(context.Background(), docsSite(t, storagePage)+"/missing"); !errors.Is(err, errStatus) {
		t.Errorf("missing page: err = %v, want errStatus", err)
	}
}
