package bedrockagentruntime_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	prov "github.com/stackshy/cloudemu/v2/providers/aws/bedrockagentruntime"
	srv "github.com/stackshy/cloudemu/v2/server/aws/bedrockagentruntime"
)

// TestGenerateQueryModeRefusal pins that an unknown mode is refused before the
// other members are checked.
func TestGenerateQueryModeRefusal(t *testing.T) {
	h := srv.New(prov.New(config.NewOptions()))

	for body, want := range map[string]string{
		`{"transformationConfiguration":{"mode":"SPEECH"}}`:      `{"__type":"ValidationException","message":"1 validation error detected: Value 'SPEECH' at 'transformationConfiguration.mode' failed to satisfy constraint: Member must satisfy enum value set: [TEXT_TO_SQL]"}`,
		`{"transformationConfiguration":{"mode":"TEXT_TO_SQL"}}`: `{"__type":"ValidationException","message":"2 validation errors detected: Value null at 'queryGenerationInput.text' failed to satisfy constraint: Member must not be null; Value null at 'transformationConfiguration.textToSqlConfiguration.knowledgeBaseConfiguration.knowledgeBaseArn' failed to satisfy constraint: Member must not be null"}`,
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/generateQuery", strings.NewReader(body)))

		if got := strings.TrimSpace(w.Body.String()); w.Code != http.StatusBadRequest || got != want {
			t.Errorf("%s = %d %s, want 400 %s", body, w.Code, got, want)
		}
	}
}
