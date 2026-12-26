package savingsplans

import (
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/savingsplans/driver"
)

func TestCreateRejectsOutOfRangeCommitment(t *testing.T) {
	s, _ := newTestStore(t)

	bad := []string{
		"0", "0.000", "-1", "-0.5", "0.0009", "1000000.01", "NaN", "Inf", "1.123456", "abc", "",
		"1e2", "0x1p3", "+5", "1.23456e2", " 1", "1.", ".5",
	}
	for _, c := range bad {
		t.Run(c, func(t *testing.T) {
			_, err := s.CreateSavingsPlan(t.Context(), &driver.CreateInput{OfferingID: storeTestOffering, Commitment: c})
			if !cerrors.IsInvalidArgument(err) {
				t.Fatalf("commitment %q: err = %v, want InvalidArgument", c, err)
			}
		})
	}

	good := []string{"0.001", "1", "1.500", "0.12345", "1000000", "123.456"}
	for _, c := range good {
		t.Run("ok_"+c, func(t *testing.T) {
			if _, err := s.CreateSavingsPlan(t.Context(), &driver.CreateInput{OfferingID: storeTestOffering, Commitment: c}); err != nil {
				t.Fatalf("commitment %q: unexpected error %v", c, err)
			}
		})
	}
}

func TestTagsRejectInvalidKeys(t *testing.T) {
	s, _ := newTestStore(t)

	_, err := s.CreateSavingsPlan(t.Context(), &driver.CreateInput{
		OfferingID: storeTestOffering,
		Commitment: "1",
		Tags:       map[string]string{"": "v"},
	})
	if !cerrors.IsInvalidArgument(err) {
		t.Fatalf("create with empty tag key: err = %v, want InvalidArgument", err)
	}

	if _, err := s.CreateSavingsPlan(t.Context(), &driver.CreateInput{OfferingID: storeTestOffering, Commitment: "1"}); err != nil {
		t.Fatalf("create: %v", err)
	}

	arn := describe(t, s)[0].ARN

	cases := map[string]map[string]string{
		"empty key":  {"": "v"},
		"long key":   {strings.Repeat("k", maxTagKeyLength+1): "v"},
		"long value": {"k": strings.Repeat("v", maxTagValueLength+1)},
		"aws: key":   {"aws:team": "v"},
		"AWS: key":   {"AWS:team": "v"},
		"Aws: key":   {"Aws:Team": "v"},
	}
	for name, tags := range cases {
		if err := s.TagResource(t.Context(), arn, tags); !cerrors.IsInvalidArgument(err) {
			t.Fatalf("%s: err = %v, want InvalidArgument", name, err)
		}
	}

	if tags, _ := s.ListTagsForResource(t.Context(), arn); len(tags) != 0 {
		t.Fatalf("rejected tags must not be stored: %v", tags)
	}

	if err := s.TagResource(t.Context(), arn, map[string]string{"k": ""}); err != nil {
		t.Fatalf("empty tag value is valid: %v", err)
	}
}

func TestDescribeOfferingsRejectsUnknownFilterNameStore(t *testing.T) {
	s, _ := newTestStore(t)

	for _, name := range []string{"instancefamily", "Region", "bogus", ""} {
		_, err := s.DescribeSavingsPlansOfferings(t.Context(), &driver.OfferingFilter{Attrs: []driver.Filter{{Name: name, Values: []string{"x"}}}})
		if !cerrors.IsInvalidArgument(err) {
			t.Fatalf("filter name %q: err = %v, want InvalidArgument", name, err)
		}
	}
}

func TestDescribeOfferingsFilters(t *testing.T) {
	s, _ := newTestStore(t)

	ids := func(f *driver.OfferingFilter) []string {
		matched, err := s.DescribeSavingsPlansOfferings(t.Context(), f)
		if err != nil {
			t.Fatalf("describeOfferings: %v", err)
		}

		var out []string
		for _, o := range matched {
			out = append(out, o.ID)
		}

		return out
	}

	cases := []struct {
		name string
		f    *driver.OfferingFilter
		want []string
	}{
		{"productType SageMaker", &driver.OfferingFilter{ProductType: "SageMaker"}, []string{"sp-offering-sagemaker-1yr-no"}},
		{"productType Fargate", &driver.OfferingFilter{ProductType: "Fargate"},
			[]string{"sp-offering-compute-1yr-no", "sp-offering-compute-3yr-all"}},
		{"productType RDS", &driver.OfferingFilter{ProductType: "RDS"}, nil},
		{"instanceFamily m5", &driver.OfferingFilter{Attrs: []driver.Filter{{Name: "instanceFamily", Values: []string{"m5"}}}},
			[]string{"sp-offering-ec2-1yr-partial"}},
		{"instanceFamily c5", &driver.OfferingFilter{Attrs: []driver.Filter{{Name: "instanceFamily", Values: []string{"c5"}}}}, nil},
		{"region match", &driver.OfferingFilter{Attrs: []driver.Filter{{Name: "region", Values: []string{storeTestRegion}}}},
			[]string{"sp-offering-ec2-1yr-partial"}},
		{"region miss", &driver.OfferingFilter{Attrs: []driver.Filter{{Name: "region", Values: []string{"eu-west-1"}}}}, nil},
		{"paymentOptions", &driver.OfferingFilter{PaymentOptions: []string{paymentAllUpfront}},
			[]string{"sp-offering-compute-3yr-all"}},
		{"durations", &driver.OfferingFilter{Durations: []int64{termThreeYear}},
			[]string{"sp-offering-compute-3yr-all"}},
		{"currencies EUR", &driver.OfferingFilter{Currencies: []string{"EUR"}}, nil},
		{"serviceCodes", &driver.OfferingFilter{ServiceCodes: []string{"AmazonSageMaker"}},
			[]string{"sp-offering-sagemaker-1yr-no"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ids(tc.f)
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
