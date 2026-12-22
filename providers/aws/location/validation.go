package location

import (
	"regexp"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/location/driver"
)

// resourceNamePattern is the documented name pattern and length of all five
// resource types.
var resourceNamePattern = regexp.MustCompile(`^[-._\w]{1,100}$`)

func validateName(field, name string) error {
	if name == "" {
		return validation("%s is required", field)
	}

	if !resourceNamePattern.MatchString(name) {
		return validation("%s must be 1 to 100 letters, digits, hyphens, periods or underscores", field)
	}

	return nil
}

// missing reports a lookup that found nothing: a name no resource can have is
// invalid, any other is not found.
func missing(kind, name string) error {
	if err := validateName(kind+" name", name); err != nil {
		return err
	}

	return notFound(kind, name)
}

func validateOneOf(field, value string, allowed ...string) error {
	if slices.Contains(allowed, value) {
		return nil
	}

	return validation("%s %q is not valid, must be one of %v", field, value, allowed)
}

func validateDataSource(value string) error {
	if value == "" {
		return validation("DataSource is required")
	}

	return validateOneOf("DataSource", value, driver.DataSourceEsri, driver.DataSourceGrab, driver.DataSourceHere)
}

func validateMapStyle(style string) error {
	if style == "" {
		return validation("Configuration.Style is required")
	}

	return validateOneOf("Configuration.Style", style,
		"VectorEsriDarkGrayCanvas",
		"RasterEsriImagery",
		"VectorEsriLightGrayCanvas",
		"VectorEsriTopographic",
		"VectorEsriStreets",
		"VectorEsriNavigation",
		"VectorHereContrast",
		"VectorHereBerlin", // deprecated name of VectorHereContrast, still works
		"VectorHereExplore",
		"VectorHereExploreTruck",
		"RasterHereExploreSatellite",
		"HybridHereExploreSatellite",
		"VectorGrabStandardLight",
		"VectorGrabStandardDark",
		"VectorOpenDataStandardLight",
		"VectorOpenDataStandardDark",
		"VectorOpenDataVisualizationLight",
		"VectorOpenDataVisualizationDark",
	)
}

// The optional enums below accept an empty value as not sent.

func validatePositionFiltering(value string) error {
	if value == "" {
		return nil
	}

	return validateOneOf("PositionFiltering", value, driver.PositionFilteringTimeBased,
		driver.PositionFilteringDistanceBased, driver.PositionFilteringAccuracyBased)
}

func validateIntendedUse(value string) error {
	if value == "" {
		return nil
	}

	return validateOneOf("IntendedUse", value, driver.IntendedUseSingleUse, driver.IntendedUseStorage)
}

func validatePricingPlan(value string) error {
	if value == "" {
		return nil
	}

	return validateOneOf("PricingPlan", value, driver.PricingPlanRequestBasedUsage)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}
