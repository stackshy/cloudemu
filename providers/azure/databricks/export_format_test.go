package databricks

import "testing"

func TestExportFormatDefaultsToSource(t *testing.T) {
	m := newTestMock()

	if got := m.ExportFormat(""); got != "SOURCE" {
		t.Errorf("ExportFormat(\"\") = %q, want SOURCE", got)
	}

	if got := m.ExportFormat("HTML"); got != "HTML" {
		t.Errorf("ExportFormat(HTML) = %q", got)
	}
}
