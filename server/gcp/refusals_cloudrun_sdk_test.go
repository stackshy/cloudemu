package gcp_test

import (
	"context"

	"google.golang.org/api/cloudfunctions/v1"
	cloudfunctionsv2 "google.golang.org/api/cloudfunctions/v2"
	"google.golang.org/api/option"
	"google.golang.org/api/run/v2"
	"google.golang.org/api/secretmanager/v1"
)

// badLookups asks Cloud Run, Cloud Functions and Secret Manager for things that
// are not there, or not under that parent.
func badLookups() []refusal {
	const parent = "projects/demo/locations/us-central1"

	return []refusal{
		{"run task of a missing execution", sdkCall(run.NewService, func(s *run.Service) (any, error) {
			return s.Projects.Locations.Jobs.Executions.Tasks.Get(parent + "/jobs/none/executions/none/tasks/none-0").Do()
		})},
		{"run host without a service", sdkCall(run.NewService, func(s *run.Service) (any, error) {
			s.BasePath = "https://none-0123456789.us-central1.run.app/"

			return s.Projects.Locations.Services.Get(parent + "/services/none").Do()
		})},
		{"2nd gen function on the v1 API", func(ctx context.Context, o option.ClientOption) error {
			_ = sdkCall(cloudfunctionsv2.NewService, func(s *cloudfunctionsv2.Service) (any, error) {
				return s.Projects.Locations.Functions.Create(parent, &cloudfunctionsv2.Function{
					Environment: "GEN_2",
					BuildConfig: &cloudfunctionsv2.BuildConfig{Runtime: "go121", EntryPoint: "Hello", Source: &cloudfunctionsv2.Source{
						StorageSource: &cloudfunctionsv2.StorageSource{Bucket: "b", Object: "o.zip"},
					}},
				}).FunctionId("second").Do()
			})(ctx, o)

			return sdkCall(cloudfunctions.NewService, func(s *cloudfunctions.Service) (any, error) {
				return s.Projects.Locations.Functions.Get(parent + "/functions/second").Do()
			})(ctx, o)
		}},
		{"secret location", sdkCall(secretmanager.NewService, func(s *secretmanager.Service) (any, error) {
			return s.Projects.Locations.Get("projects/demo/locations/moon-1").Do()
		})},
	}
}
