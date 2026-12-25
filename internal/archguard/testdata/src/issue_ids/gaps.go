package issueids

import "github.com/stackshy/cloudemu/v2/internal/servetest"

var ids = []string{"B1"}

var gaps = []*servetest.Gap{
	&servetest.Gap{Issues: []string{"B1"}, Symptom: "x"},
	&servetest.Gap{Issues: []string{"def-listed"}, Symptom: "x"},
	&servetest.Gap{Issues: []string{"B1", "B1-def-listed"}, Symptom: "x"},
	&servetest.Gap{Issues: []string{"B2"}, Symptom: "x"},             // want
	&servetest.Gap{Issues: []string{"def-deleted"}, Symptom: "x"},    // want
	&servetest.Gap{Issues: []string{"B1-def-deleted"}, Symptom: "x"}, // want
	&servetest.Gap{Issues: ids, Symptom: "x"},                        // want
}
