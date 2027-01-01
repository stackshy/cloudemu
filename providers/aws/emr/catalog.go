package emr

import (
	"cmp"
	"context"
	_ "embed" // the catalogs are embedded.
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/emr/driver"
)

// releasesJSON lists the EMR releases, newest first, with their application
// versions, from the "Application versions in Amazon EMR 4.x/5.x/6.x/7.x
// releases" pages of the EMR Release Guide:
// https://docs.aws.amazon.com/emr/latest/ReleaseGuide/emr-release-components.html
//
//go:embed catalog/releases.json
var releasesJSON []byte

// instanceTypesJSON lists the instance types EMR supports. "regions" maps each
// Region to its types, keyed by the minimum releases that support them (one per
// release series); "previousGeneration" types have no Region or minimum
// release. Both come from
// https://docs.aws.amazon.com/emr/latest/ManagementGuide/emr-supported-instance-types.html
// and the sizes under "types" from the EC2 instance type specifications, which
// no longer cover g3s, p2 and p3: those carry their published launch sizes.
//
//go:embed catalog/instance_types.json
var instanceTypesJSON []byte

type releaseEntry struct {
	Label        string            `json:"label"`
	Applications map[string]string `json:"applications"`
}

type instanceTypeEntry struct {
	Type      string  `json:"type"`
	MemoryGB  float32 `json:"memoryGB"`
	VCPU      int32   `json:"vcpu"`
	Disks     int32   `json:"disks"`
	StorageGB int32   `json:"storageGB"`
	Arch      string  `json:"arch"`
	EBS       int     `json:"ebs"` // 0 not EBS-optimized, 1 available, 2 by default
}

type instanceTypeCatalog struct {
	Types              []instanceTypeEntry          `json:"types"`
	PreviousGeneration []string                     `json:"previousGeneration"`
	Regions            map[string]map[string]string `json:"regions"`
}

// The catalogs are parsed on first use, since most callers never ask for them.
//
//nolint:gochecknoglobals // immutable catalogs, built once
var (
	loadReleases      = sync.OnceValue(parseReleases)
	loadInstanceTypes = sync.OnceValue(parseInstanceTypes)
)

// A parse failure of an embedded catalog is a build defect, so it panics.
func parseReleases() []releaseEntry {
	var out []releaseEntry
	if err := json.Unmarshal(releasesJSON, &out); err != nil {
		panic(fmt.Sprintf("emr: releases.json: %v", err))
	}

	return out
}

func parseInstanceTypes() *instanceTypeCatalog {
	out := &instanceTypeCatalog{}
	if err := json.Unmarshal(instanceTypesJSON, out); err != nil {
		panic(fmt.Sprintf("emr: instance_types.json: %v", err))
	}

	return out
}

// ListReleaseLabels returns a page of the EMR release labels newest-first, filtered by
// label prefix and by application ("spark" or "spark@3.5.0").
func (*Mock) ListReleaseLabels(_ context.Context, f driver.ReleaseLabelFilter) (labels []string, next string, err error) {
	size := maxReleaseLabels

	if f.MaxResults != nil {
		size = int(*f.MaxResults)
		if size < 1 || size > maxReleaseLabels {
			return nil, "", validationErrorf("MaxResults must be between 1 and %d.", maxReleaseLabels)
		}
	}

	app, version, _ := strings.Cut(f.Application, "@")

	out := []string{}

	for _, r := range loadReleases() {
		if strings.HasPrefix(r.Label, f.Prefix) && (app == "" || hasApplication(r.Applications, app, version)) {
			out = append(out, r.Label)
		}
	}

	return listPage(out, releasePosition, pagination.Descending, f.NextToken, size)
}

// releasePosition orders release labels by version.
func releasePosition(label string) []string {
	r, _ := parseRelease(label)

	pos := make([]string, len(r))
	for i, n := range r {
		pos[i] = pagination.IntPosition(int64(n))
	}

	return pos
}

// hasApplication matches the name in any case. A version matches exactly or
// without the "-amzn-N" suffix of EMR's own builds.
func hasApplication(apps map[string]string, name, version string) bool {
	for app, v := range apps {
		if !strings.EqualFold(app, name) {
			continue
		}

		return version == "" || v == version || strings.HasPrefix(v, version+"-amzn")
	}

	return false
}

// ListSupportedInstanceTypes returns a page of the instance types a release
// supports in the mock's Region, in the order of the catalog.
func (s *Mock) ListSupportedInstanceTypes(
	_ context.Context, releaseLabel, marker string,
) ([]driver.SupportedInstanceType, string, error) {
	if releaseLabel == "" {
		return nil, "", nullMember("releaseLabel")
	}

	if !knownRelease(releaseLabel) {
		return nil, "", cerrors.Newf(cerrors.InvalidArgument, "The supplied release label is invalid: %s.", releaseLabel)
	}

	catalog := loadInstanceTypes()
	supported := s.supportedTypes(catalog, releaseLabel)
	matched := make([]int, 0, len(supported))

	for i := range catalog.Types {
		if supported[catalog.Types[i].Type] {
			matched = append(matched, i)
		}
	}

	page, next, err := listPage(matched, func(i int) []string { return []string{pagination.IntPosition(int64(i))} },
		pagination.Ascending, marker, pageSize)
	if err != nil {
		return nil, "", err
	}

	out := make([]driver.SupportedInstanceType, 0, len(page))
	for _, i := range page {
		out = append(out, supportedType(&catalog.Types[i]))
	}

	return out, next, nil
}

// supportedTypes returns the names of the instance types a release supports in
// the mock's Region.
func (s *Mock) supportedTypes(catalog *instanceTypeCatalog, releaseLabel string) map[string]bool {
	supported := map[string]bool{}

	for _, t := range catalog.PreviousGeneration {
		supported[t] = true
	}

	for minimums, types := range catalog.Regions[s.region] {
		if !meetsMinimum(releaseLabel, minimums) {
			continue
		}

		for family := range strings.FieldsSeq(types) {
			name, sizes, _ := strings.Cut(family, ":")
			for size := range strings.SplitSeq(sizes, ",") {
				supported[name+"."+size] = true
			}
		}
	}

	return supported
}

func knownRelease(label string) bool {
	for _, r := range loadReleases() {
		if r.Label == label {
			return true
		}
	}

	return false
}

// meetsMinimum reports whether a release is at or past the minimum listed for
// its own series, e.g. emr-6.15.0 against "5.36.1 6.10.0 7.0.0".
func meetsMinimum(label, minimums string) bool {
	r, ok := parseRelease(label)
	if !ok {
		return false
	}

	for m := range strings.FieldsSeq(minimums) {
		if least, _ := parseRelease(m); least[0] == r[0] {
			return r.compare(least) >= 0
		}
	}

	return false
}

func supportedType(t *instanceTypeEntry) driver.SupportedInstanceType {
	const ebsDefault = 2

	family, _, _ := strings.Cut(t.Type, ".")

	return driver.SupportedInstanceType{
		Type:                  t.Type,
		MemoryGB:              t.MemoryGB,
		StorageGB:             t.StorageGB,
		VCPU:                  t.VCPU,
		Is64BitsOnly:          !runs32Bit(t.Type),
		InstanceFamilyID:      family,
		EbsOptimizedAvailable: t.EBS > 0,
		EbsOptimizedByDefault: t.EBS == ebsDefault,
		NumberOfDisks:         t.Disks,
		EbsStorageOnly:        t.Disks == 0,
		Architecture:          t.Arch,
	}
}

// runs32Bit names the listed types that also accept 32-bit AMIs.
func runs32Bit(instanceType string) bool {
	switch instanceType {
	case "m1.small", "m1.medium", "c1.medium":
		return true
	default:
		return false
	}
}

// release is a parsed EMR release label: major, minor and patch.
type release [3]int

// parseRelease reads "emr-6.15.0" or "6.15.0". ok is false for anything else,
// including the empty label of an AMI-version cluster.
func parseRelease(label string) (r release, ok bool) {
	parts := strings.Split(strings.TrimPrefix(label, "emr-"), ".")
	if len(parts) != len(r) {
		return r, false
	}

	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return r, false
		}

		r[i] = n
	}

	return r, true
}

func (r release) compare(o release) int {
	return cmp.Or(cmp.Compare(r[0], o[0]), cmp.Compare(r[1], o[1]), cmp.Compare(r[2], o[2]))
}

// atLeast reports whether label is minimum or later and none of the excluded
// releases. A cluster without a label is not restricted.
func atLeast(label, minimum string, excluded ...string) bool {
	r, ok := parseRelease(label)
	if !ok {
		return true
	}

	least, _ := parseRelease(minimum)

	return r.compare(least) >= 0 && !slices.Contains(excluded, label)
}

// Release requirements from the EMR Management Guide.
func supportsCancelSteps(label string) bool   { return atLeast(label, "emr-4.8.0", "emr-5.0.0") }
func supportsCancelRunning(label string) bool { return atLeast(label, "emr-5.28.0") }
func supportsManagedScaling(label string) bool {
	return atLeast(label, "emr-5.30.0", "emr-6.0.0")
}
func supportsFleets(label string) bool {
	return atLeast(label, "emr-4.8.0", "emr-5.0.0", "emr-5.0.1", "emr-5.0.2", "emr-5.0.3")
}
