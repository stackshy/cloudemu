package redshift

import (
	"net/http"
	"net/url"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// timeLayout is how response timestamps are written.
const timeLayout = "2006-01-02T15:04:05.000Z"

// featureActions maps the operations that are not in the ServeHTTP switch to
// their handlers.
//
//nolint:gochecknoglobals // static lookup table
var featureActions = map[string]func(*Handler, http.ResponseWriter, *http.Request){
	"EnableLogging":                        (*Handler).enableLogging,
	"DisableLogging":                       (*Handler).disableLogging,
	"DescribeLoggingStatus":                (*Handler).describeLoggingStatus,
	"ModifyClusterSubnetGroup":             (*Handler).modifyClusterSubnetGroup,
	"ResizeCluster":                        (*Handler).resizeCluster,
	"CreateClusterSecurityGroup":           (*Handler).createClusterSecurityGroup,
	"DescribeClusterSecurityGroups":        (*Handler).describeClusterSecurityGroups,
	"DeleteClusterSecurityGroup":           (*Handler).deleteClusterSecurityGroup,
	"AuthorizeClusterSecurityGroupIngress": (*Handler).authorizeClusterSecurityGroupIngress,
	"RevokeClusterSecurityGroupIngress":    (*Handler).revokeClusterSecurityGroupIngress,
	"DescribeClusterVersions":              (*Handler).describeClusterVersions,
	"DescribeOrderableClusterOptions":      (*Handler).describeOrderableClusterOptions,
	"DescribeReservedNodeOfferings":        (*Handler).describeReservedNodeOfferings,
	"DescribeReservedNodes":                (*Handler).describeReservedNodes,
	"PurchaseReservedNodeOffering":         (*Handler).purchaseReservedNodeOffering,
	"CreateScheduledAction":                (*Handler).createScheduledAction,
	"DescribeScheduledActions":             (*Handler).describeScheduledActions,
	"ModifyScheduledAction":                (*Handler).modifyScheduledAction,
	"DeleteScheduledAction":                (*Handler).deleteScheduledAction,
}

// knownAction reports whether action is a Redshift operation served here.
func knownAction(action string) bool {
	if _, ok := redshiftActions[action]; ok {
		return true
	}

	_, ok := featureActions[action]

	return ok
}

func (h *Handler) serveFeature(w http.ResponseWriter, r *http.Request, action string) {
	serve, ok := featureActions[action]
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "unknown Redshift action: "+action))
		return
	}

	serve(h, w, r)
}

// writeUnsupported answers an operation the backing driver does not implement.
func writeUnsupported(w http.ResponseWriter, r *http.Request) {
	writeErr(w, cerrors.New(cerrors.Unimplemented, r.Form.Get("Action")+" is not supported"))
}

func optionalFormString(form url.Values, key string) *string {
	if !form.Has(key) {
		return nil
	}

	v := form.Get(key)

	return &v
}

// parseOptionalTime returns the time value of key, or nil when the form omits it.
func parseOptionalTime(form url.Values, key string) (*time.Time, error) {
	v := form.Get(key)
	if v == "" {
		return nil, nil //nolint:nilnil // nil means the parameter was not sent.
	}

	t, err := parseISOTime(v)
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid %s %q: use an ISO 8601 time", key, v)
	}

	return &t, nil
}

// parseISOTime reads an ISO 8601 time in one of the forms clients send.
func parseISOTime(v string) (t time.Time, err error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02T15:04Z", time.DateOnly} {
		if t, err = time.Parse(layout, v); err == nil {
			return t, nil
		}
	}

	return t, err
}

// parseTimeRange reads StartTime and EndTime. One that was not sent is zero.
func parseTimeRange(form url.Values) (start, end time.Time, err error) {
	from, err := parseOptionalTime(form, "StartTime")
	if err != nil {
		return start, end, err
	}

	to, err := parseOptionalTime(form, "EndTime")
	if err != nil {
		return start, end, err
	}

	if from != nil {
		start = *from
	}

	if to != nil {
		end = *to
	}

	return start, end, nil
}
