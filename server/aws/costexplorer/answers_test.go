package costexplorer_test

import (
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	spdriver "github.com/stackshy/cloudemu/v2/services/savingsplans/driver"
)

// TestAnswers pins the answers of every operation, refused and accepted, byte
// for byte.
func TestAnswers(t *testing.T) {
	const (
		golden = "testdata/answers.golden"
		june   = `"TimePeriod":{"Start":"2024-06-10","End":"2024-06-12"}`
		dim    = `"Filter":{"Dimensions":{"Key":"%s","Values":["%s"]}}`
	)

	fc := config.NewFakeClock(spStart)
	cloud := cloudemu.NewAWS(config.WithClock(fc))

	if _, err := cloud.EC2.RunInstances(t.Context(), computedriver.InstanceConfig{
		ImageID: "ami-1", InstanceType: "t3.micro", Tags: map[string]string{"team": "a"},
	}, 2); err != nil {
		t.Fatal(err)
	}

	if _, err := cloud.SavingsPlans.CreateSavingsPlan(t.Context(), &spdriver.CreateInput{
		OfferingID: "sp-offering-compute-1yr-no", Commitment: "0.01",
	}); err != nil {
		t.Fatal(err)
	}

	fc.Set(spStart.Add(72 * time.Hour))

	h := awsserver.New(awsserver.DriversFrom(cloud))
	id := regexp.MustCompile(`savingsplan/[0-9a-f-]+`)

	var out strings.Builder

	for _, tc := range []struct {
		op     string
		bodies []string
	}{
		{"GetCostAndUsage", []string{
			`{}`, `{"TimePeriod":{}}`, `{"TimePeriod":{"Start":"2024-06-10","End":"2024-06-10"}}`, `{` + june + `}`,
			`{` + june + `,"Granularity":"HOURLY","Metrics":["UsageQuantity"],"TimePeriod":{"Start":"2024-06-10","End":"2024-06-10T02:00:00Z"}}`,
			`{` + june + `,"Granularity":"daily","GroupBy":[{"Type":"DIMENSION","Key":"SERVICE"}]}`,
		}},
		{"GetCostForecast", []string{`{}`, `{` + june + `}`, `{` + june + `,"Granularity":"HOURLY"}`, `{` + june + `,"Granularity":"DAILY"}`}},
		{"GetDimensionValues", []string{`{}`, `{"Dimension":"REGION"}`, `{"Dimension":"SERVICE"}`}},
		{"GetTags", []string{`{}`, `{"TagKey":"team"}`, `{"TagKey":"gone"}`}},
		{"GetSavingsPlansCoverage", []string{
			`{}`, `{"TimePeriod":{"Start":"x"}}`, `{` + june + `}`, `{` + june + `,"Granularity":"HOURLY"}`,
			`{` + june + `,"Granularity":"DAILY","MaxResults":1}`, `{` + june + `,"Granularity":"DAILY","MaxResults":1,"NextToken":"b2Zmc2V0OjE="}`,
			`{` + june + `,"MaxResults":0}`, `{` + june + `,"NextToken":"!"}`, `{` + june + `,"NextToken":"b2Zmc2V0Ojk5"}`,
			`{` + june + `,"Metrics":["Other"]}`, `{` + june + `,"GroupBy":[{"Type":"DIMENSION","Key":"REGION"}]}`,
			`{` + june + `,"GroupBy":[{"Type":"TAG","Key":"REGION"}]}`,
			`{` + june + `,"Granularity":"DAILY","GroupBy":[{"Type":"DIMENSION","Key":"REGION"}]}`,
			`{` + june + `,"SortBy":{"Key":"Nope"}}`, `{` + june + `,"SortBy":{"Key":"TotalCost","SortOrder":"UP"}}`,
			`{` + june + `,"Filter":{"Or":[{}]}}`, `{` + june + `,"Filter":{"Tags":{}}}`,
			`{` + june + `,` + fmt.Sprintf(dim, "AZ", "a") + `}`, `{` + june + `,"Filter":{"And":[{"Dimensions":{"Key":"REGION"}}]}}`,
			`{` + june + `,` + fmt.Sprintf(dim, "REGION", "mars-1") + `}`,
		}},
		{"GetSavingsPlansUtilization", []string{
			`{}`, `{` + june + `}`, `{` + june + `,"Granularity":"DAILY","SortBy":{"Key":"UsedCommitment","SortOrder":"DESCENDING"}}`,
			`{` + june + `,"SortBy":{"Key":"TotalCost"}}`, `{` + june + `,` + fmt.Sprintf(dim, "PAYMENT_OPTION", "NO_UPFRONT") + `}`,
		}},
		{"GetSavingsPlansUtilizationDetails", []string{
			`{}`, `{` + june + `}`, `{` + june + `,"DataType":["SAVINGS"]}`, `{` + june + `,"DataType":["ALL"]}`,
			`{` + june + `,` + fmt.Sprintf(dim, "SAVINGS_PLANS_TYPE", "Compute") + `}`,
			`{` + june + `,` + fmt.Sprintf(dim, "REGION", "mars-1") + `}`, `{` + june + `,"NextToken":"b2Zmc2V0"}`,
		}},
		{"GetReservationCoverage", []string{`{}`}},
	} {
		for _, body := range tc.bodies {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
			r.Header.Set("X-Amz-Target", "AWSInsightsIndexService."+tc.op)
			r.Header.Set("Content-Type", "application/x-amz-json-1.1")

			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)

			fmt.Fprintf(&out, "%s %s\n%d %s\n\n", tc.op, body, w.Code, strings.TrimSpace(id.ReplaceAllString(w.Body.String(), "savingsplan/id")))
		}
	}

	if flag.Lookup("update").Value.String() == "true" {
		if err := os.WriteFile(golden, []byte(out.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}

	if out.String() != string(want) {
		t.Errorf("the answers differ from %s, got:\n%s", golden, out.String())
	}
}
