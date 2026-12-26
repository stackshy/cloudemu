package cloudwatch_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awscw "github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"

	"github.com/stackshy/cloudemu/v2/config"
	cwprovider "github.com/stackshy/cloudemu/v2/providers/aws/cloudwatch"
	cwserver "github.com/stackshy/cloudemu/v2/server/aws/cloudwatch"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

func newWidgetServer(t *testing.T, seedMetrics int) *httptest.Server {
	t.Helper()

	p := cwprovider.New(config.NewOptions())
	now := time.Now().UTC()

	for i := 0; i < seedMetrics; i++ {
		var data []mondriver.MetricDatum

		for k := 0; k < 6; k++ {
			data = append(data, mondriver.MetricDatum{
				Namespace: "W/App", MetricName: "Load", Value: float64(10*k + i%7),
				Dimensions: map[string]string{"Host": fmt.Sprintf("h%04d", i)},
				Timestamp:  now.Add(-time.Duration(k) * 10 * time.Minute),
			})
		}

		if err := p.PutMetricData(context.Background(), data); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	ts := httptest.NewServer(cwserver.New(p))
	t.Cleanup(ts.Close)

	return ts
}

func widgetJSON(t *testing.T, v map[string]any) string {
	t.Helper()

	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

func decodePNG(t *testing.T, b []byte) image.Image {
	t.Helper()

	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("not a PNG: %v", err)
	}

	return img
}

func countColor(img image.Image, c color.Color) int {
	n := 0
	b := img.Bounds()

	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if r1, g1, b1, _ := img.At(x, y).RGBA(); true {
				r2, g2, b2, _ := c.RGBA()
				if r1 == r2 && g1 == g2 && b1 == b2 {
					n++
				}
			}
		}
	}

	return n
}

func widgetQuery(t *testing.T, ts *httptest.Server, widget, format string) (int, http.Header, []byte) {
	t.Helper()

	form := url.Values{"Action": {"GetMetricWidgetImage"}, "Version": {"2010-08-01"}}
	if widget != "" {
		form.Set("MetricWidget", widget)
	}

	if format != "" {
		form.Set("OutputFormat", format)
	}

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/", strings.NewReader(form.Encode())) //nolint:noctx // test request
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", monitoringAuth)

	return doCW(t, req)
}

var hostMetric = []any{"W/App", "Load", "Host", "h0000"}

func basicWidget(extra map[string]any) map[string]any {
	w := map[string]any{"metrics": []any{hostMetric}, "width": 320, "height": 200}
	for k, v := range extra {
		w[k] = v
	}

	return w
}

// TestWidgetImageQueryPNG checks the png and image/png outputs on the query
// protocol: size, content type and that data drew a colored line.
func TestWidgetImageQueryPNG(t *testing.T) {
	ts := newWidgetServer(t, 1)
	widget := widgetJSON(t, basicWidget(nil))

	status, _, body := widgetQuery(t, ts, widget, "png")
	if status != http.StatusOK {
		t.Fatalf("status %d: %s", status, body)
	}

	var resp struct {
		Image string `xml:"GetMetricWidgetImageResult>MetricWidgetImage"`
	}
	if err := xml.Unmarshal(body, &resp); err != nil {
		t.Fatal(err)
	}

	raw, err := base64.StdEncoding.DecodeString(resp.Image)
	if err != nil {
		t.Fatal(err)
	}

	img := decodePNG(t, raw)
	if b := img.Bounds(); b.Dx() != 320 || b.Dy() != 200 {
		t.Fatalf("size %v, want 320x200", b)
	}

	if countColor(img, color.RGBA{31, 119, 180, 255}) < 50 {
		t.Fatal("expected the first palette color to be drawn")
	}

	status, hdr, body := widgetQuery(t, ts, widget, "image/png")
	if status != http.StatusOK || hdr.Get("Content-Type") != "image/png" {
		t.Fatalf("image/png: status %d type %q", status, hdr.Get("Content-Type"))
	}

	if b := decodePNG(t, body).Bounds(); b.Dx() != 320 || b.Dy() != 200 {
		t.Fatalf("raw size %v", b)
	}
}

// TestWidgetImageForms covers row forms, math and default size.
func TestWidgetImageForms(t *testing.T) {
	ts := newWidgetServer(t, 3)

	cases := map[string]map[string]any{
		"dot inheritance": {"metrics": []any{hostMetric, []any{".", ".", ".", "h0001"}}},
		"options":         {"metrics": []any{append(append([]any{}, hostMetric...), map[string]any{"id": "a", "stat": "Maximum", "period": 60, "label": "x"})}},
		"expression": {"metrics": []any{
			append(append([]any{}, hostMetric...), map[string]any{"id": "m1", "visible": false}),
			[]any{map[string]any{"expression": "m1*2", "id": "e1"}},
		}},
		"search":         {"metrics": []any{[]any{map[string]any{"expression": `SEARCH('{W/App,Host} MetricName="Load"', 'Average', 60)`}}}},
		"sum of metrics": {"metrics": []any{hostMetric, []any{".", ".", ".", "h0002"}, []any{map[string]any{"expression": "SUM(METRICS())"}}}},
		"absolute range": {"metrics": []any{hostMetric}, "start": "2020-01-01T00:00:00.000Z", "end": "2020-01-02T00:00:00Z"},
		"relative":       {"metrics": []any{hostMetric}, "start": "-P30D", "end": "PT0H", "view": "pie", "yAxis": map[string]any{"left": map[string]any{"min": 0, "max": 100}}},
		"1x1":            {"metrics": []any{hostMetric}, "width": 1, "height": 1},
		"2000x2000":      {"metrics": []any{hostMetric}, "width": 2000, "height": 2000},
	}

	for name, w := range cases {
		t.Run(name, func(t *testing.T) {
			status, _, body := widgetQuery(t, ts, widgetJSON(t, w), "")
			if status != http.StatusOK {
				t.Fatalf("status %d: %s", status, body)
			}

			var resp struct {
				Image string `xml:"GetMetricWidgetImageResult>MetricWidgetImage"`
			}
			if err := xml.Unmarshal(body, &resp); err != nil {
				t.Fatal(err)
			}

			raw, _ := base64.StdEncoding.DecodeString(resp.Image)
			cfg, err := png.DecodeConfig(bytes.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}

			wantW, wantH := 600, 400
			if v, ok := w["width"].(int); ok {
				wantW = v
			}

			if v, ok := w["height"].(int); ok {
				wantH = v
			}

			if cfg.Width != wantW || cfg.Height != wantH {
				t.Fatalf("size %dx%d, want %dx%d", cfg.Width, cfg.Height, wantW, wantH)
			}
		})
	}
}

func TestWidgetImageTwoSeriesTwoColors(t *testing.T) {
	ts := newWidgetServer(t, 3)
	w := basicWidget(map[string]any{"metrics": []any{hostMetric, []any{".", ".", ".", "h0001"}}})

	_, _, body := widgetQuery(t, ts, widgetJSON(t, w), "")

	var resp struct {
		Image string `xml:"GetMetricWidgetImageResult>MetricWidgetImage"`
	}
	_ = xml.Unmarshal(body, &resp)
	raw, _ := base64.StdEncoding.DecodeString(resp.Image)
	img := decodePNG(t, raw)

	for _, c := range []color.RGBA{{31, 119, 180, 255}, {255, 127, 14, 255}} {
		if countColor(img, c) == 0 {
			t.Errorf("color %v not drawn", c)
		}
	}
}

func TestWidgetImageErrors(t *testing.T) {
	ts := newWidgetServer(t, 1)

	many := make([]any, 101)
	for i := range many {
		many[i] = hostMetric
	}

	big := basicWidget(map[string]any{"title": strings.Repeat("x", 101*1024)})

	cases := []struct {
		name, widget, format, code string
	}{
		{"missing", "", "", "MissingParameter"},
		{"bad json", "{", "", "InvalidParameterValue"},
		{"no metrics", `{"metrics":[]}`, "", "InvalidParameterValue"},
		{"101 metrics", widgetJSON(t, map[string]any{"metrics": many}), "", "InvalidParameterValue"},
		{"width 0", widgetJSON(t, basicWidget(map[string]any{"width": 0})), "", "InvalidParameterValue"},
		{"height -5", widgetJSON(t, basicWidget(map[string]any{"height": -5})), "", "InvalidParameterValue"},
		{"width 2001", widgetJSON(t, basicWidget(map[string]any{"width": 2001})), "", "InvalidParameterValue"},
		{"end before start", widgetJSON(t, basicWidget(map[string]any{"start": "-PT1H", "end": "-PT2H"})), "", "InvalidParameterValue"},
		{"bad time", widgetJSON(t, basicWidget(map[string]any{"start": "yesterday"})), "", "InvalidParameterValue"},
		{"bad view", widgetJSON(t, basicWidget(map[string]any{"view": "donut"})), "", "InvalidParameterValue"},
		{"bad period", widgetJSON(t, basicWidget(map[string]any{"period": 61})), "", "InvalidParameterValue"},
		{"odd row", `{"metrics":[["W/App","Load","Host"]]}`, "", "InvalidParameterValue"},
		{"dot first", `{"metrics":[[".","Load"]]}`, "", "InvalidParameterValue"},
		{"duplicate id", `{"metrics":[["A","B",{"id":"m1"}],["A","C",{"id":"m1"}]]}`, "", "InvalidParameterValue"},
		{"bad expression", `{"metrics":[[{"expression":"FOO(m1)"}]]}`, "", "ValidationError"},
		{"jpeg", widgetJSON(t, basicWidget(nil)), "jpeg", "InvalidParameterValue"},
		{"svg", widgetJSON(t, basicWidget(nil)), "svg", "InvalidParameterValue"},
		{"over 100KB", widgetJSON(t, big), "", "InvalidParameterValue"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, _, body := widgetQuery(t, ts, c.widget, c.format)
			if status != http.StatusBadRequest || !bytes.Contains(body, []byte("<Code>"+c.code+"</Code>")) {
				t.Fatalf("status %d, want 400 %s: %s", status, c.code, body)
			}
		})
	}
}

// TestWidgetImageCBORAndJSON checks the SDK (rpc-v2-cbor) and awsJson1_0.
func TestWidgetImageCBORAndJSON(t *testing.T) {
	ts := newWidgetServer(t, 1)
	widget := widgetJSON(t, basicWidget(nil))

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	if err != nil {
		t.Fatal(err)
	}

	c := awscw.NewFromConfig(cfg, func(o *awscw.Options) { o.BaseEndpoint = aws.String(ts.URL) })

	out, err := c.GetMetricWidgetImage(context.Background(), &awscw.GetMetricWidgetImageInput{
		MetricWidget: aws.String(widget), OutputFormat: aws.String("png"),
	})
	if err != nil {
		t.Fatalf("sdk: %v", err)
	}

	if b := decodePNG(t, out.MetricWidgetImage).Bounds(); b.Dx() != 320 || b.Dy() != 200 {
		t.Fatalf("sdk size %v", b)
	}

	_, err = c.GetMetricWidgetImage(context.Background(), &awscw.GetMetricWidgetImageInput{
		MetricWidget: aws.String(widget), OutputFormat: aws.String("image/png"),
	})
	if code := sdkErrCode(t, err); code != "InvalidParameterValue" {
		t.Fatalf("sdk image/png code %q", code)
	}

	_, err = c.GetMetricWidgetImage(context.Background(), &awscw.GetMetricWidgetImageInput{
		MetricWidget: aws.String(widgetJSON(t, basicWidget(map[string]any{"width": 0}))),
	})
	if code := sdkErrCode(t, err); code != "InvalidParameterValue" {
		t.Fatalf("sdk width 0 code %q", code)
	}

	body, _ := json.Marshal(map[string]string{"MetricWidget": widget, "OutputFormat": "png"})
	r := jsonCall(t, ts, "GetMetricWidgetImage", string(body))

	s, _ := r.body["MetricWidgetImage"].(string)
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil || r.status != http.StatusOK {
		t.Fatalf("json status %d err %v: %s", r.status, err, r.raw)
	}

	if b := decodePNG(t, raw).Bounds(); b.Dx() != 320 {
		t.Fatalf("json size %v", b)
	}

	body, _ = json.Marshal(map[string]string{"MetricWidget": widget, "OutputFormat": "image/png"})

	r = jsonCall(t, ts, "GetMetricWidgetImage", string(body))
	if r.status != http.StatusBadRequest || r.header.Get("X-Amzn-Query-Error") != "InvalidParameterValue;Sender" {
		t.Fatalf("json image/png: %d %v", r.status, r.header)
	}
}

// TestSearchCappedAt500 checks SEARCH returns at most 500 series.
func TestSearchCappedAt500(t *testing.T) {
	ts := newWidgetServer(t, 520)

	cfg, _ := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	c := awscw.NewFromConfig(cfg, func(o *awscw.Options) { o.BaseEndpoint = aws.String(ts.URL) })

	now := time.Now()
	out, err := c.GetMetricData(context.Background(), &awscw.GetMetricDataInput{
		StartTime: aws.Time(now.Add(-time.Hour)), EndTime: aws.Time(now.Add(time.Minute)),
		MaxDatapoints: aws.Int32(100000),
		MetricDataQueries: []cwtypes.MetricDataQuery{{
			Id: aws.String("s"), Expression: aws.String(`SEARCH('{W/App,Host} MetricName="Load"', 'Average', 600)`),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if n := len(out.MetricDataResults); n != 500 {
		t.Fatalf("series = %d, want 500", n)
	}
}

type listCounter struct {
	*cwprovider.Mock
	lists int
}

func (l *listCounter) ListMetricsActive(ctx context.Context, within time.Duration) ([]mondriver.MetricIdentifier, error) {
	l.lists++

	return l.Mock.ListMetricsActive(ctx, within)
}

// TestSearchListsMetricsOncePerRequest checks that several SEARCH expressions
// in one request share one metric listing.
func TestSearchListsMetricsOncePerRequest(t *testing.T) {
	lc := &listCounter{Mock: cwprovider.New(config.NewOptions())}
	_ = lc.PutMetricData(context.Background(), []mondriver.MetricDatum{
		{Namespace: "W/App", MetricName: "Load", Value: 1, Dimensions: map[string]string{"Host": "a"}, Timestamp: time.Now()},
	})

	ts := httptest.NewServer(cwserver.New(lc))
	t.Cleanup(ts.Close)

	widget := `{"metrics":[[{"expression":"SEARCH('{W/App,Host}', 'Average', 60)"}],` +
		`[{"expression":"SEARCH('MetricName=Load', 'Sum', 60)"}],[{"expression":"SEARCH('Load', 'Maximum', 60)"}]]}`

	if status, _, body := widgetQuery(t, ts, widget, ""); status != http.StatusOK {
		t.Fatalf("status %d: %s", status, body)
	}

	if lc.lists != 1 {
		t.Fatalf("metric listings = %d, want 1", lc.lists)
	}
}
