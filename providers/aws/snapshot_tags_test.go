package aws_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
)

// TestGuardGlobalTagsMatchGlobalServices keeps the ",global" snapshot tags on
// Provider in step with GlobalServices. A global service tagged regional would
// be saved once per region, and a regional one tagged global would lose every
// region but one, so each Snapshottable GlobalServices field must be a Provider
// field of the same name tagged ",global", each ",global" field must be in
// GlobalServices, and a region built from the globals must share the instance.
func TestGuardGlobalTagsMatchGlobalServices(t *testing.T) {
	base := awsprovider.New()
	region := awsprovider.NewRegional(base.Globals(), config.WithRegion("eu-west-1"))

	pv, rv := reflect.ValueOf(base).Elem(), reflect.ValueOf(region).Elem()
	gt := reflect.TypeFor[awsprovider.GlobalServices]()
	snapType := reflect.TypeFor[snapshot.Snapshottable]()

	for i := range gt.NumField() {
		gf := gt.Field(i)
		if !gf.Type.Implements(snapType) {
			continue
		}

		pf, ok := pv.Type().FieldByName(gf.Name)
		if !ok {
			t.Errorf("GlobalServices.%s has no Provider field", gf.Name)
			continue
		}

		if _, opt, _ := strings.Cut(pf.Tag.Get("snapshot"), ","); opt != "global" {
			t.Errorf("Provider.%s is a global service but its snapshot tag is %q", gf.Name, pf.Tag.Get("snapshot"))
		}
	}

	for i := range pv.NumField() {
		pf := pv.Type().Field(i)
		if _, opt, _ := strings.Cut(pf.Tag.Get("snapshot"), ","); opt != "global" {
			continue
		}

		if gf, ok := gt.FieldByName(pf.Name); !ok || gf.Type != pf.Type {
			t.Errorf("Provider.%s is tagged global but GlobalServices has no %s field of type %s", pf.Name, pf.Name, pf.Type)
		}

		if pv.Field(i).Pointer() != rv.Field(i).Pointer() {
			t.Errorf("Provider.%s is tagged global but a region built from Globals() has its own instance", pf.Name)
		}
	}
}
