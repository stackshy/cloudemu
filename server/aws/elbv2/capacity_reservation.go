package elbv2

import (
	"net/http"
	"strconv"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
)

const (
	opDescribeCapacityReservation = "DescribeCapacityReservation"
	opModifyCapacityReservation   = "ModifyCapacityReservation"
)

type zoneCapacityXML struct {
	AvailabilityZone       string  `xml:"AvailabilityZone"`
	EffectiveCapacityUnits float64 `xml:"EffectiveCapacityUnits"`
	State                  struct {
		Code string `xml:"Code"`
	} `xml:"State"`
}

type capacityResult struct {
	CapacityReservationState struct {
		Member []zoneCapacityXML `xml:"member"`
	} `xml:"CapacityReservationState"`
	DecreaseRequestsRemaining   int32  `xml:"DecreaseRequestsRemaining"`
	LastModifiedTime            string `xml:"LastModifiedTime,omitempty"`
	MinimumLoadBalancerCapacity *struct {
		CapacityUnits int32 `xml:"CapacityUnits"`
	} `xml:"MinimumLoadBalancerCapacity,omitempty"`
}

func capacityResultOf(c *lbdriver.CapacityReservation) capacityResult {
	var res capacityResult

	for _, z := range c.Zones {
		x := zoneCapacityXML{AvailabilityZone: z.AvailabilityZone, EffectiveCapacityUnits: z.EffectiveUnits}
		x.State.Code = z.State
		res.CapacityReservationState.Member = append(res.CapacityReservationState.Member, x)
	}

	res.DecreaseRequestsRemaining = c.DecreaseRequestsRemaining

	if !c.LastModified.IsZero() {
		res.LastModifiedTime = c.LastModified.UTC().Format(time.RFC3339)
	}

	if c.MinUnits > 0 {
		res.MinimumLoadBalancerCapacity = &struct {
			CapacityUnits int32 `xml:"CapacityUnits"`
		}{c.MinUnits}
	}

	return res
}

func (h *Handler) capacityManager(w http.ResponseWriter, op string) (lbdriver.CapacityReservationManager, bool) {
	cm, ok := h.lb.(lbdriver.CapacityReservationManager)
	if !ok {
		writeUnsupported(w, op)
	}

	return cm, ok
}

func (h *Handler) describeCapacityReservation(w http.ResponseWriter, r *http.Request) {
	cm, ok := h.capacityManager(w, opDescribeCapacityReservation)
	if !ok {
		return
	}

	c, err := cm.DescribeCapacityReservation(r.Context(), r.Form.Get("LoadBalancerArn"))
	if err != nil {
		writeErr(w, err)
		return
	}

	writeResult(w, opDescribeCapacityReservation, capacityResultOf(c))
}

func (h *Handler) modifyCapacityReservation(w http.ResponseWriter, r *http.Request) {
	cm, ok := h.capacityManager(w, opModifyCapacityReservation)
	if !ok {
		return
	}

	var units *int32

	if raw := r.Form.Get("MinimumLoadBalancerCapacity.CapacityUnits"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil {
			writeErr(w, cerrors.Newf(cerrors.InvalidArgument, "CapacityUnits '%s' is not a valid integer", raw))
			return
		}

		u := int32(n)
		units = &u
	}

	reset := r.Form.Get("ResetCapacityReservation") == formTrue

	c, err := cm.ModifyCapacityReservation(r.Context(), r.Form.Get("LoadBalancerArn"), units, reset)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeResult(w, opModifyCapacityReservation, capacityResultOf(c))
}
