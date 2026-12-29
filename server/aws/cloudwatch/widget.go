package cloudwatch

import (
	"context"
	"net/http"

	"github.com/fxamacker/cbor/v2"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

type getMetricWidgetImageInput struct {
	MetricWidget string `cbor:"MetricWidget"`
	OutputFormat string `cbor:"OutputFormat,omitempty"`
}

type getMetricWidgetImageOutput struct {
	MetricWidgetImage []byte `cbor:"MetricWidgetImage"`
}

const formatImagePNG = "image/png"

// widgetImageCore draws a widget. raw reports whether the protocol can answer
// with a raw image body.
func (h *Handler) widgetImageCore(ctx context.Context, widget, format string, raw bool) ([]byte, error) {
	renderer, ok := h.monitoring.(mondriver.MetricWidgetRenderer)
	if !ok {
		return nil, newWireError(errUnknownOperation, "metric widget images are not supported")
	}

	img, err := renderer.MetricWidgetImage(ctx, &mondriver.MetricWidgetRequest{Widget: widget, Format: format, RawImage: raw})

	return img, invalidParameterError(err)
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
