package cloudwatch

import (
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// This file holds the wire shapes of EvaluationWindow.

// evaluationWindowInput is a decoded EvaluationWindow union. Both codecs fill
// it. A nil pointer means the request left EvaluationWindow out.
type evaluationWindowInput struct {
	sliding  bool
	wall     bool
	timezone string
}

// toDriver returns the window for the driver, nil when the request left it out.
// The driver type holds one member, so a union with none or both is refused here.
func (in *evaluationWindowInput) toDriver() (*mondriver.EvaluationWindow, error) {
	if in == nil {
		return nil, nil //nolint:nilnil // no window in the request
	}

	if in.sliding == in.wall {
		return nil, newWireError(errValidation, "EvaluationWindow must specify exactly one of SlidingWindow or WallClockWindow.")
	}

	return &mondriver.EvaluationWindow{WallClock: in.wall, Timezone: in.timezone}, nil
}

// wallClockWindowCBR is the WallClockWindow member of the union.
type wallClockWindowCBR struct {
	Timezone string `cbor:"Timezone,omitempty"`
}

// slidingWindowCBR is the empty SlidingWindow member of the union.
type slidingWindowCBR struct{}

// evaluationWindowCBR is the EvaluationWindow union on the CBOR wire.
type evaluationWindowCBR struct {
	SlidingWindow   *slidingWindowCBR   `cbor:"SlidingWindow,omitempty"`
	WallClockWindow *wallClockWindowCBR `cbor:"WallClockWindow,omitempty"`
}

func (w *evaluationWindowCBR) input() *evaluationWindowInput {
	if w == nil {
		return nil
	}

	in := &evaluationWindowInput{sliding: w.SlidingWindow != nil, wall: w.WallClockWindow != nil}
	if w.WallClockWindow != nil {
		in.timezone = w.WallClockWindow.Timezone
	}

	return in
}

func toEvaluationWindowCBR(w *mondriver.EvaluationWindow) *evaluationWindowCBR {
	switch {
	case w == nil:
		return nil
	case w.WallClock:
		return &evaluationWindowCBR{WallClockWindow: &wallClockWindowCBR{Timezone: w.Timezone}}
	default:
		return &evaluationWindowCBR{SlidingWindow: &slidingWindowCBR{}}
	}
}

// wallClockWindowXML is the WallClockWindow member in query XML.
type wallClockWindowXML struct {
	Timezone string `xml:"Timezone,omitempty"`
}

// evaluationWindowXML is the EvaluationWindow union in query XML.
type evaluationWindowXML struct {
	SlidingWindow   *struct{}           `xml:"SlidingWindow"`
	WallClockWindow *wallClockWindowXML `xml:"WallClockWindow"`
}

func toEvaluationWindowXML(w *mondriver.EvaluationWindow) *evaluationWindowXML {
	switch {
	case w == nil:
		return nil
	case w.WallClock:
		return &evaluationWindowXML{WallClockWindow: &wallClockWindowXML{Timezone: w.Timezone}}
	default:
		return &evaluationWindowXML{SlidingWindow: &struct{}{}}
	}
}
