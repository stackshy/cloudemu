package composer

import (
	"context"

	cdriver "github.com/stackshy/cloudemu/v2/services/composer/driver"
)

// ListImageVersions lists images to create an environment with. This is a
// sample, not Google's live list; create accepts other versions too.
func (*Mock) ListImageVersions(context.Context, string, string) ([]cdriver.ImageVersion, error) {
	python := []string{"3.11"}

	return []cdriver.ImageVersion{
		{ID: cdriver.DefaultImageVersion, IsDefault: true, PythonVersions: python},
		{ID: "composer-2.9.8-airflow-2.9.3", PythonVersions: python},
		{ID: "composer-3-airflow-2.10.2", PythonVersions: python},
	}, nil
}
