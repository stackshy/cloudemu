package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeSpec(t *testing.T, root, path, body string) {
	t.Helper()

	path = filepath.Join(root, "specification", path)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRun(t *testing.T) {
	const (
		sub   = "/subscriptions/{s}"
		group = sub + "/resourceGroups/{g}"
		sql   = group + "/providers/Microsoft.Sql/servers/{n}"
	)

	specs := t.TempDir()
	writeSpec(t, specs, "sql/resource-manager/Microsoft.Sql/stable/2021-11-01/servers.json", `{"paths":{
		"`+sql+`":{"get":{},"put":{}},
		"`+sql+`/databases/{d}":{"get":{}},
		"`+sql+`/databases/{d}/pause":{"parameters":[],"post":{}},
		"`+sql+`/providers/Microsoft.Insights/diagnosticSettings":{"get":{}},
		"/{scope}/providers/{namespace}/{type}/{name}":{"get":{}},
		"`+group+`/validate":{"get":{}}}}`)
	writeSpec(t, specs, "sql/resource-manager/Microsoft.Sql/SQL/preview/2022-02-01-preview/more.json",
		"\ufeff"+`{"x-ms-paths":{"`+group+`/providers/microsoft.sql/Servers/{n}?x":{"put":{}}},
		"paths":{"`+group+`/providers/microsoft.sql/Servers/{n}":{"put":{}}}}`)
	writeSpec(t, specs, "sql/resource-manager/Microsoft.Sql/stable/2021-11-01/examples/x.json", `not JSON`)
	writeSpec(t, specs, "sql/data-plane/Microsoft.Sql/stable/2020-01-01/x.json", `{"paths":{"/providers/Microsoft.Data/x":{"get":{}}}}`)
	writeSpec(t, specs, "resources/resource-manager/Microsoft.Resources/stable/2021-04-01/resources.json", `{"paths":{
		"`+group+`":{"put":{}},"`+group+`/exportTemplate":{"post":{}},"`+sub+`/providers/{ns}/register":{"post":{}},
		"`+sub+`/resources":{"get":{}},"/subscriptions":{"get":{}}}}`)

	out := filepath.Join(t.TempDir(), "out.json")
	if err := run(specs, out); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}

	const want = `{
  "Microsoft.Insights": {
    "diagnosticSettings": ["2021-11-01"]
  },
  "Microsoft.Resources": {
    "providers": ["2021-04-01"],
    "resourceGroups": ["2021-04-01"],
    "subscriptions": ["2021-04-01"],
    "subscriptions/resources": ["2021-04-01"]
  },
  "Microsoft.Sql": {
    "Servers": ["2021-11-01","2022-02-01-preview"],
    "servers/databases": ["2021-11-01"]
  }
}
`
	if string(got) != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
}

func TestRunRefusesBadInput(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out.json")

	if err := run(t.TempDir(), out); err == nil {
		t.Error("no specification directory: want an error")
	}

	empty := t.TempDir()
	writeSpec(t, empty, "readme.json", `{}`)

	if err := run(empty, out); !errors.Is(err, errNoSpecs) {
		t.Errorf("no specification: %v, want errNoSpecs", err)
	}

	broken := t.TempDir()
	writeSpec(t, broken, "x/resource-manager/Microsoft.X/stable/2021-01-01/x.json", `{`)

	if err := run(broken, out); err == nil {
		t.Error("broken JSON: want an error")
	}
}
