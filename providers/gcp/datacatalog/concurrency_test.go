package datacatalog_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	dcdriver "github.com/stackshy/cloudemu/v2/services/datacatalog/driver"
)

// TestConcurrentTagTemplateFields adds and deletes fields of one template from
// two goroutines while a third reads it and scribbles on what it got. A stored
// value is never written in place and a caller only gets copies, so the race
// detector must stay quiet and the template keeps the fields it started with.
func TestConcurrentTagTemplateFields(t *testing.T) {
	const writes = 50

	m, ctx := newMock(), context.Background()
	seedTemplate(t, m)

	var wg sync.WaitGroup

	for w := range 2 {
		wg.Go(func() {
			for n := range writes {
				id := fmt.Sprintf("f%d_%d", w, n)

				tt, err := m.CreateTagTemplateField(ctx, &dcdriver.TagTemplateFieldConfig{
					Project: project, Location: location, Template: "tmpl", FieldID: id,
					Field: dcdriver.TagTemplateField{PrimitiveType: "STRING"},
				})
				if err != nil {
					t.Errorf("CreateTagTemplateField: %v", err)
					return
				}

				clear(tt.Fields)

				if err := m.DeleteTagTemplateField(ctx, project, location, "tmpl", id, true); err != nil {
					t.Errorf("DeleteTagTemplateField: %v", err)
					return
				}
			}
		})
	}

	wg.Go(func() {
		for range writes {
			tt, err := m.GetTagTemplate(ctx, project, location, "tmpl")
			if err != nil {
				t.Errorf("GetTagTemplate: %v", err)
				return
			}

			clear(tt.Fields)
		}
	})

	wg.Wait()

	tt, err := m.GetTagTemplate(ctx, project, location, "tmpl")
	requireNoError(t, err, "GetTagTemplate")

	if len(tt.Fields) != 2 || tt.Fields["s"].PrimitiveType != "STRING" || len(tt.Fields["e"].EnumValues) != 2 {
		t.Fatalf("fields = %+v, want s and e", tt.Fields)
	}
}
