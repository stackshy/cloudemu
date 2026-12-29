package cloudwatch

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"sort"
	"time"
)

// plotSeries is one line of the chart.
type plotSeries struct {
	times  []time.Time
	values []float64
}

const (
	chartMargin   = 8
	chartGridRows = 4
	chartGridCols = 6
	chartDotSize  = 1
	flatPad       = 1.0
)

func chartBackground() color.RGBA { return color.RGBA{255, 255, 255, 255} }
func chartFrame() color.RGBA      { return color.RGBA{160, 160, 160, 255} }
func chartGrid() color.RGBA       { return color.RGBA{225, 225, 225, 255} }

func chartPalette(i int) color.RGBA {
	p := [...]color.RGBA{
		{31, 119, 180, 255}, {255, 127, 14, 255}, {44, 160, 44, 255}, {214, 39, 40, 255}, {148, 103, 189, 255},
		{140, 86, 75, 255}, {227, 119, 194, 255}, {127, 127, 127, 255}, {188, 189, 34, 255}, {23, 190, 207, 255},
	}

	return p[i%len(p)]
}

// renderLineChart draws every series as a line over [start, end]. It draws no
// text, whatever view the widget asked for.
func renderLineChart(width, height int, start, end time.Time, series []plotSeries, yMin, yMax *float64) []byte {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	fill(img, img.Bounds(), chartBackground())

	box := image.Rect(chartMargin, chartMargin, width-chartMargin, height-chartMargin)
	if box.Dx() > 1 && box.Dy() > 1 {
		drawFrame(img, box)

		lo, hi := yRange(series, yMin, yMax)
		span := end.Sub(start).Seconds()

		for i, s := range series {
			plotLine(img, box, s, start, span, lo, hi, chartPalette(i))
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)

	return buf.Bytes()
}

func fill(img *image.RGBA, r image.Rectangle, c color.RGBA) {
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetRGBA(x, y, c)
		}
	}
}

func drawFrame(img *image.RGBA, box image.Rectangle) {
	for i := 1; i < chartGridRows; i++ {
		y := box.Min.Y + box.Dy()*i/chartGridRows
		for x := box.Min.X; x < box.Max.X; x++ {
			img.SetRGBA(x, y, chartGrid())
		}
	}

	for i := 1; i < chartGridCols; i++ {
		x := box.Min.X + box.Dx()*i/chartGridCols
		for y := box.Min.Y; y < box.Max.Y; y++ {
			img.SetRGBA(x, y, chartGrid())
		}
	}

	for x := box.Min.X; x < box.Max.X; x++ {
		img.SetRGBA(x, box.Min.Y, chartFrame())
		img.SetRGBA(x, box.Max.Y-1, chartFrame())
	}

	for y := box.Min.Y; y < box.Max.Y; y++ {
		img.SetRGBA(box.Min.X, y, chartFrame())
		img.SetRGBA(box.Max.X-1, y, chartFrame())
	}
}

func yRange(series []plotSeries, yMin, yMax *float64) (lo, hi float64) {
	lo, hi = math.Inf(1), math.Inf(-1)

	for _, s := range series {
		for _, v := range s.values {
			lo, hi = math.Min(lo, v), math.Max(hi, v)
		}
	}

	if math.IsInf(lo, 1) {
		lo, hi = 0, 1
	}

	if yMin != nil {
		lo = *yMin
	}

	if yMax != nil {
		hi = *yMax
	}

	if hi <= lo {
		lo, hi = lo-flatPad, lo+flatPad
	}

	return lo, hi
}

func plotLine(img *image.RGBA, box image.Rectangle, s plotSeries, start time.Time, span, lo, hi float64, c color.RGBA) {
	order := make([]int, len(s.times))
	for i := range order {
		order[i] = i
	}

	sortByTime(order, s.times)

	px, py, have := 0, 0, false

	for _, i := range order {
		fx := 0.0
		if span > 0 {
			fx = s.times[i].Sub(start).Seconds() / span
		}

		fy := (s.values[i] - lo) / (hi - lo)
		x := box.Min.X + int(math.Round(clamp01(fx)*float64(box.Dx()-1)))
		y := box.Max.Y - 1 - int(math.Round(clamp01(fy)*float64(box.Dy()-1)))

		if have {
			line(img, px, py, x, y, c)
		}

		dot(img, x, y, c)

		px, py, have = x, y, true
	}
}

func sortByTime(order []int, t []time.Time) {
	sort.SliceStable(order, func(i, j int) bool { return t[order[i]].Before(t[order[j]]) })
}

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }

func dot(img *image.RGBA, x, y int, c color.RGBA) {
	b := img.Bounds()

	for dy := -chartDotSize; dy <= chartDotSize; dy++ {
		for dx := -chartDotSize; dx <= chartDotSize; dx++ {
			if p := image.Pt(x+dx, y+dy); p.In(b) {
				img.SetRGBA(p.X, p.Y, c)
			}
		}
	}
}

// line draws a Bresenham line.
func line(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	dx, dy := abs(x1-x0), -abs(y1-y0)
	sx, sy := sign(x1-x0), sign(y1-y0)
	e := dx + dy

	for {
		img.SetRGBA(x0, y0, c)

		if x0 == x1 && y0 == y1 {
			return
		}

		e2 := 2 * e
		if e2 >= dy {
			e += dy
			x0 += sx
		}

		if e2 <= dx {
			e += dx
			y0 += sy
		}
	}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}

	return v
}

func sign(v int) int {
	switch {
	case v < 0:
		return -1
	case v > 0:
		return 1
	}

	return 0
}
