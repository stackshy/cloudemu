package cloudsql_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"

	"google.golang.org/api/googleapi"
	sqladmin "google.golang.org/api/sqladmin/v1"
)

// TestSDKCloudSQLListFiltersByUserLabel: instances.list filters on user labels
// and joins terms, as the google_sql_database_instances data source does.
func TestSDKCloudSQLListFiltersByUserLabel(t *testing.T) {
	svc, project := newSDKClient(t)
	ctx := context.Background()

	for name, env := range map[string]string{"orders": "prod", "carts": "dev", "plain": ""} {
		body := &sqladmin.DatabaseInstance{
			Name: name, DatabaseVersion: "MYSQL_8_0", Settings: &sqladmin.Settings{Tier: "db-f1-micro"},
		}
		if env != "" {
			body.Settings.UserLabels = map[string]string{"env": env, "cost_center": "a1"}
		}

		// A key without the underscore is another label.
		if name == "carts" {
			body.Settings.UserLabels["costcenter"] = "b2"
		}

		if _, err := svc.Instances.Insert(project, body).Context(ctx).Do(); err != nil {
			t.Fatalf("Insert %s: %v", name, err)
		}
	}

	for filter, want := range map[string][]string{
		"settings.userLabels.env:prod":                              {"orders"},
		"settings.userLabels.env=dev":                               {"carts"},
		"settings.userLabels.cost_center:a1":                        {"carts", "orders"},
		"settings.userLabels.costcenter:b2":                         {"carts"},
		"settings.userLabels.costcenter:a1":                         nil,
		"settings.userLabels.cost_center:b2":                        nil,
		"settings.userLabels.env:prod OR settings.userLabels.env:x": {"orders"},
		"settings.userLabels.cost_center:a1 name:car":               {"carts"},
		"state:RUNNABLE AND settings.tier:db-f1-micro":              {"carts", "orders", "plain"},
		"state=runnable name=plain":                                 {"plain"},
		"settings.userLabels.team:prod":                             nil,
		"noSuchField:x":                                             nil,
	} {
		out, err := svc.Instances.List(project).Filter(filter).Context(ctx).Do()
		if err != nil {
			t.Fatalf("List %q: %v", filter, err)
		}

		got := []string{}
		for _, it := range out.Items {
			got = append(got, it.Name)
		}

		if !slices.Equal(got, want) {
			t.Errorf("filter %q = %v, want %v", filter, got, want)
		}
	}

	_, err := svc.Instances.List(project).Filter("name:").Context(ctx).Do()

	var apiErr *googleapi.Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusBadRequest {
		t.Fatalf("a filter that does not parse = %v, want 400", err)
	}
}
