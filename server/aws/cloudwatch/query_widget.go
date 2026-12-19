package cloudwatch

import (
	"encoding/base64"
	"encoding/xml"
	"net/http"
)

type getMetricWidgetImageResultXML struct {
	XMLName           xml.Name `xml:"GetMetricWidgetImageResult"`
	MetricWidgetImage string   `xml:"MetricWidgetImage"`
}

// queryGetMetricWidgetImage is the query protocol codec. OutputFormat
// image/png answers with the raw PNG, as the API reference describes.
func (h *Handler) queryGetMetricWidgetImage(w http.ResponseWriter, r *http.Request) {
	format := r.Form.Get("OutputFormat")

	img, err := h.widgetImageCore(r.Context(), r.Form.Get("MetricWidget"), format, true)
	if err != nil {
		writeQueryDriverErr(w, err)
		return
	}

	if format == formatImagePNG {
		w.Header().Set("Content-Type", formatImagePNG)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(img) //nolint:gosec // PNG bytes served as image/png with nosniff, not HTML

		return
	}

	writeQueryResponse(w, "GetMetricWidgetImageResponse",
		getMetricWidgetImageResultXML{MetricWidgetImage: base64.StdEncoding.EncodeToString(img)})
}
