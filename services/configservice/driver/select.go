package driver

import "strings"

// AllSelectFields is the SelectResourceConfig projection that returns every
// scalar field.
const AllSelectFields = "*"

// ScalarSelectFields returns the fields "SELECT *" expands to: Config returns
// only the top-level scalar fields for it.
func ScalarSelectFields() []string {
	return []string{
		"accountId", "arn", "availabilityZone", "awsRegion", "configurationItemCaptureTime",
		"resourceCreationTime", "resourceId", "resourceName", "resourceType", "version",
	}
}

// SelectField returns the documented name of a projected field. SQL column names
// are case-insensitive; the result keys always use the documented casing.
func SelectField(name string) (string, bool) {
	name = strings.TrimSpace(name)

	for _, f := range append(ScalarSelectFields(),
		"configuration", "configurationItemStatus", "supplementaryConfiguration", "tags") {
		if strings.EqualFold(f, name) {
			return f, true
		}
	}

	return "", false
}

// SelectedFields returns the documented names of the fields a valid query
// projects, in query order. It backs the QueryInfo of the Select operations.
func SelectedFields(expression string) []string {
	const keyword = "select "

	expr := strings.Join(strings.Fields(strings.TrimSuffix(strings.TrimSpace(expression), ";")), " ")
	if len(expr) < len(keyword) || !strings.EqualFold(expr[:len(keyword)], keyword) {
		return nil
	}

	projection := expr[len(keyword):]
	if i := strings.Index(strings.ToLower(projection), " where "); i >= 0 {
		projection = projection[:i]
	}

	if strings.TrimSpace(projection) == AllSelectFields {
		return ScalarSelectFields()
	}

	var out []string

	for _, name := range strings.Split(projection, ",") {
		if f, ok := SelectField(name); ok {
			out = append(out, f)
		}
	}

	return out
}
