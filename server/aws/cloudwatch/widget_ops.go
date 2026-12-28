package cloudwatch

import (
	"net/http"

	"github.com/fxamacker/cbor/v2"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

type getMetricWidgetImageInput struct {
	MetricWidget string `cbor:"MetricWidget"`
	OutputFormat string `cbor:"OutputFormat,omitempty"`
}

type getMetricWidgetImageOutput struct {
	MetricWidgetImage []byte `cbor:"MetricWidgetImage"`
}

// getMetricWidgetImage is the rpc-v2-cbor and awsJson1_0 codec. A raw
// image/png body does not fit either envelope, so only png is allowed.
func (h *Handler) getMetricWidgetImage(w http.ResponseWriter, r *http.Request, body []byte) {
	var in getMetricWidgetImageInput
	if err := cbor.Unmarshal(body, &in); err != nil {
		writeDriverErr(w, cerrors.NewReason(cerrors.InvalidArgument, errSerialization, err.Error()))
		return
	}

	img, err := h.widgetImageCore(r.Context(), in.MetricWidget, in.OutputFormat, false)
	if err != nil {
		writeDriverErr(w, err)
		return
	}

	writeCBORResponse(w, getMetricWidgetImageOutput{MetricWidgetImage: img})
}
