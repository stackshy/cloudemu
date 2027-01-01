package explorer

import (
	"context"
	"encoding/base64"
	"sort"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/cost"
	"github.com/stackshy/cloudemu/v2/services/resourcediscovery"
)

const (
	defaultMaxResults = 20
	spMetricCovered   = "SpendCoveredBySavingsPlans"
	dayDuration       = 24 * time.Hour
	percentScale      = 100.0
	halfUpfront       = 0.5
	tokenPrefix       = "offset:"

	dimLinkedAccount   = "LINKED_ACCOUNT"
	dimRegion          = "REGION"
	dimService         = "SERVICE"
	dimInstanceFamily  = "INSTANCE_FAMILY"
	dimPlanARN         = "SAVINGS_PLAN_ARN"
	dimPlanType        = "SAVINGS_PLANS_TYPE"
	dimPaymentOption   = "PAYMENT_OPTION"
	dimInstanceTypeFam = "INSTANCE_TYPE_FAMILY"

	keySpendCovered  = "SpendCoveredBySavingsPlan"
	keyTotalCost     = "TotalCost"
	keyOnDemandCost  = "OnDemandCost"
	keyRegion        = "Region"
	keyService       = "Service"
	keyCoveragePct   = "CoveragePercentage"
	keyInstanceFam   = "InstanceFamily"
	keyTotalCommit   = "TotalCommitment"
	keyNetSavings    = "NetSavings"
	keyAmortRecur    = "AmortizedRecurringCommitment"
	keyUtilizationPc = "UtilizationPercentage"
	keyUsedCommit    = "UsedCommitment"
	keyUnusedCommit  = "UnusedCommitment"
	keyAmortUpfront  = "AmortizedUpfrontCommitment"

	sortAscending  = "ASCENDING"
	sortDescending = "DESCENDING"
)

var (
	coverageFilterDims = map[string]bool{ //nolint:gochecknoglobals // static lookup table
		dimLinkedAccount: true, dimRegion: true, dimService: true, dimInstanceFamily: true,
	}
	coverageGroupDims = map[string]bool{ //nolint:gochecknoglobals // static lookup table
		dimInstanceFamily: true, dimRegion: true, dimService: true,
	}
	utilizationFilterDims = map[string]bool{ //nolint:gochecknoglobals // static lookup table
		dimLinkedAccount: true, dimPlanARN: true, dimPlanType: true, dimRegion: true,
		dimPaymentOption: true, dimInstanceTypeFam: true,
	}
	detailsFilterDims = map[string]bool{ //nolint:gochecknoglobals // static lookup table
		dimLinkedAccount: true, dimPlanARN: true, dimRegion: true, dimPaymentOption: true, dimInstanceTypeFam: true,
	}
	coverageSortKeys = map[string]bool{ //nolint:gochecknoglobals // static lookup table
		keySpendCovered: true, keyOnDemandCost: true, keyCoveragePct: true, keyTotalCost: true,
		keyInstanceFam: true, keyRegion: true, keyService: true,
	}
	utilizationSortKeys = map[string]bool{ //nolint:gochecknoglobals // static lookup table
		keyUtilizationPc: true, keyTotalCommit: true, keyUsedCommit: true,
		keyUnusedCommit: true, keyNetSavings: true,
	}
	detailsSortKeys = map[string]bool{ //nolint:gochecknoglobals // static lookup table
		keyUtilizationPc: true, keyTotalCommit: true, keyUsedCommit: true,
		keyUnusedCommit: true, keyNetSavings: true,
		keyAmortRecur: true, keyAmortUpfront: true,
	}
	detailDataTypes = map[string]bool{ //nolint:gochecknoglobals // static lookup table
		"ATTRIBUTES": true, "UTILIZATION": true, "AMORTIZED_COMMITMENT": true, "SAVINGS": true,
	}
)

func dataUnavailable(msg string) error {
	return cerrors.NewReason(cerrors.NotFound, ReasonDataUnavailable, msg)
}

func invalidNextToken() error {
	return cerrors.NewReason(cerrors.InvalidArgument, ReasonInvalidNextToken, "The NextToken is invalid.")
}

func invalid(format string, args ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, args...)
}

// reportPlans reads the plans in force during a TimePeriod. The provider
// checks the period.
func (x *Explorer) reportPlans(ctx context.Context, q *spQuery, tp *DateInterval) error {
	if x.plans == nil {
		return cerrors.New(cerrors.Unimplemented, "this explorer has no Savings Plans")
	}

	if tp == nil {
		return invalid("TimePeriod is required")
	}

	var err error

	if q.start, err = parseDate(tp.Start); err != nil {
		return err
	}

	if q.end, err = parseDate(tp.End); err != nil {
		return err
	}

	q.plans, err = x.plans(ctx, q.start, q.end)

	return err
}

// spGranularity validates a DAILY/MONTHLY granularity; empty means the whole
// period as one bucket.
func spGranularity(g string) (string, error) {
	switch strings.ToUpper(g) {
	case "":
		return "", nil
	case granularityDaily, granularityMonthly:
		return strings.ToUpper(g), nil
	default:
		return "", invalid("Granularity %q is not supported; use DAILY or MONTHLY", g)
	}
}

// spQuery is the validated common part of a Savings Plans request and the
// plans in force during its window.
type spQuery struct {
	start, end time.Time
	gran       string
	filter     filterSet
	plans      []cost.Commitment
}

// prepare reads the plans of the window and validates the granularity, Filter
// and SortBy shared by every Savings Plans operation against that operation's
// allow-lists.
func (x *Explorer) prepare(
	ctx context.Context, tp *DateInterval, gran string, f *Expression, filterDims map[string]bool,
	sortBy *SortDefinition, sortKeys map[string]bool,
) (*spQuery, error) {
	q := &spQuery{filter: filterSet{}}

	if err := x.reportPlans(ctx, q, tp); err != nil {
		return nil, err
	}

	var err error
	if q.gran, err = spGranularity(gran); err != nil {
		return nil, err
	}

	err = validateSort(sortBy, sortKeys)
	if err != nil {
		return nil, err
	}

	err = parseFilter(f, filterDims, q.filter)
	if err != nil {
		return nil, err
	}

	return q, nil
}

// spBuckets splits the window into report buckets (one whole-period bucket when
// no granularity was requested).
func spBuckets(start, end time.Time, gran string) ([]DateInterval, error) {
	iv := DateInterval{Start: formatBucket(start, granularityDaily), End: formatBucket(end, granularityDaily)}
	if gran == "" {
		return []DateInterval{iv}, nil
	}

	return buckets(iv, gran)
}

type filterSet map[string][][]string

// parseFilter flattens an Expression of ANDed Dimensions into a filterSet.
// Values within one dimension are OR'd; dimensions are AND'd.
func parseFilter(e *Expression, allowed map[string]bool, out filterSet) error {
	if e == nil {
		return nil
	}

	if len(e.Or) > 0 || e.Not != nil || e.Tags != nil || e.CostCategories != nil || e.ProductAttributes != nil {
		return invalid("Only AND of Dimensions is supported in the Filter")
	}

	if err := addDimension(e.Dimensions, allowed, out); err != nil {
		return err
	}

	for i := range e.And {
		if err := parseFilter(&e.And[i], allowed, out); err != nil {
			return err
		}
	}

	return nil
}

func addDimension(d *DimensionFilter, allowed map[string]bool, out filterSet) error {
	if d == nil {
		return nil
	}

	if !allowed[d.Key] {
		return invalid("Filter dimension %q is not supported by this operation", d.Key)
	}

	if len(d.Values) == 0 {
		return invalid("Filter dimension %q requires Values", d.Key)
	}

	out[d.Key] = append(out[d.Key], d.Values)

	return nil
}

// matches reports whether val satisfies every value set filtered on key.
func (f filterSet) matches(key, val string) bool {
	for _, set := range f[key] {
		found := false

		for _, v := range set {
			if v == val {
				found = true

				break
			}
		}

		if !found {
			return false
		}
	}

	return true
}

func validateSort(s *SortDefinition, keys map[string]bool) error {
	if s == nil {
		return nil
	}

	if !keys[s.Key] {
		return invalid("SortBy Key %q is not supported by this operation", s.Key)
	}

	if o := strings.ToUpper(s.SortOrder); o != "" && o != sortAscending && o != sortDescending {
		return invalid("SortBy SortOrder %q must be ASCENDING or DESCENDING", s.SortOrder)
	}

	return nil
}

// paginate applies MaxResults/NextToken to items and returns the page plus the
// token for the next one.
func paginate[T any](items []T, maxResults *int, token *string) (page []T, next string, err error) {
	size := defaultMaxResults

	if maxResults != nil {
		if *maxResults < 1 {
			return nil, "", invalid("MaxResults must be at least 1")
		}

		size = *maxResults
	}

	offset, err := decodeToken(token, len(items))
	if err != nil {
		return nil, "", err
	}

	end := pagination.End(offset, size, len(items))
	if end >= len(items) {
		return items[offset:], "", nil
	}

	return items[offset:end], base64.StdEncoding.EncodeToString([]byte(tokenPrefix + strconv.Itoa(end))), nil
}

// decodeToken returns the offset a NextToken encodes (0 when absent).
func decodeToken(token *string, n int) (int, error) {
	if token == nil || *token == "" {
		return 0, nil
	}

	raw, err := base64.StdEncoding.DecodeString(*token)
	if err != nil || !strings.HasPrefix(string(raw), tokenPrefix) {
		return 0, invalidNextToken()
	}

	offset, err := strconv.Atoi(strings.TrimPrefix(string(raw), tokenPrefix))
	if err != nil || offset < 0 || offset > n {
		return 0, invalidNextToken()
	}

	return offset, nil
}

// sortItems orders items by the requested key; num/str extract the sort value.
func sortItems[T any](items []T, s *SortDefinition, num func(*T, string) (float64, bool), str func(*T, string) string) {
	if s == nil {
		return
	}

	desc := strings.EqualFold(s.SortOrder, sortDescending)

	sort.SliceStable(items, func(i, j int) bool {
		if a, ok := num(&items[i], s.Key); ok {
			b, _ := num(&items[j], s.Key)
			if desc {
				return a > b
			}

			return a < b
		}

		a, b := str(&items[i], s.Key), str(&items[j], s.Key)
		if desc {
			return a > b
		}

		return a < b
	})
}

// spReport is the shared per-request working set: the SP-eligible usage replayed
// across the window at day resolution with the overlapping plans drawn down, and
// each resource's instance family for the INSTANCE_FAMILY dimension.
type spReport struct {
	start, end time.Time
	lines      []cost.LineItem
	comms      []cost.Commitment
	family     map[string]string
}

// eligibleInventory is the usage Savings Plans can cover: EC2 instances and
// Lambda functions (other services are never SP-eligible).
type eligibleInventory []resourcediscovery.Resource

func (e eligibleInventory) ListAll(context.Context) ([]resourcediscovery.Resource, error) {
	return e, nil
}

func isEligible(r *resourcediscovery.Resource) bool {
	return (r.Service == resourcediscovery.ServiceCompute && r.Type == resourcediscovery.TypeInstance) ||
		r.Service == resourcediscovery.ServiceServerless
}

func instanceFamily(sku string) string {
	fam, _, found := strings.Cut(sku, ".")
	if !found {
		return ""
	}

	return fam
}

// load builds the report: the plans of q that keep(c) accepts, drawn down
// against the eligible inventory one day at a time.
func (x *Explorer) load(ctx context.Context, q *spQuery, keep func(*cost.Commitment) bool) (*spReport, error) {
	rep := &spReport{start: q.start, end: q.end, family: map[string]string{}}

	for i := range q.plans {
		if keep(&q.plans[i]) {
			rep.comms = append(rep.comms, q.plans[i])
		}
	}

	res, err := x.inv.ListAll(ctx)
	if err != nil {
		return nil, err
	}

	var inv eligibleInventory

	for i := range res {
		if isEligible(&res[i]) {
			inv = append(inv, res[i])
			rep.family[res[i].ID] = instanceFamily(res[i].SKU)
		}
	}

	rep.lines, err = cost.LineItems(ctx, inv, rep.comms, q.start, q.end, dayDuration)
	if err != nil {
		return nil, err
	}

	return rep, nil
}

func (r *spReport) linesIn(bs, be time.Time) []cost.LineItem {
	var out []cost.LineItem

	for i := range r.lines {
		if !r.lines[i].UsageStart.Before(bs) && r.lines[i].UsageStart.Before(be) {
			out = append(out, r.lines[i])
		}
	}

	return out
}

// chunks walks [bs,be) in the same day steps the line items were built with.
func chunks(bs, be time.Time, fn func(ds, de time.Time)) {
	for ds := bs; ds.Before(be); ds = ds.Add(dayDuration) {
		de := ds.Add(dayDuration)
		if de.After(be) {
			de = be
		}

		fn(ds, de)
	}
}

func commitmentOver(comms []cost.Commitment, bs, be time.Time) float64 {
	var total float64

	chunks(bs, be, func(ds, de time.Time) { total += cost.AvailableCommitment(ds, de, comms) })

	return total
}

// amortizedOver splits the commitment offered over [bs,be) into its amortized
// upfront and recurring parts by each plan's payment option. All Upfront is all
// upfront, No Upfront all recurring. Partial Upfront amortizes the plan's stored
// upfront payment over its term (the rest is recurring), or 50/50 when the buyer
// supplied no upfront amount.
func amortizedOver(comms []cost.Commitment, bs, be time.Time) (upfront, recurring float64) {
	chunks(bs, be, func(ds, de time.Time) {
		hours := de.Sub(ds).Hours()

		for i := range comms {
			c := &comms[i]
			if !ds.Before(c.End) || ds.Before(c.Start) {
				continue
			}

			amt := c.HourlyCommitmentUSD * hours
			up := upfrontShare(c, amt, hours)
			upfront += up
			recurring += amt - up
		}
	})

	return upfront, recurring
}

func upfrontShare(c *cost.Commitment, amt, hours float64) float64 {
	switch c.Attributes[cost.AttrPaymentOption] {
	case "ALL_UPFRONT":
		return amt
	case "PARTIAL_UPFRONT":
		termHours := c.End.Sub(c.Start).Hours()

		upfront, err := strconv.ParseFloat(c.Attributes[cost.AttrUpfrontUSD], 64)
		if err != nil || upfront <= 0 || termHours <= 0 {
			return amt * halfUpfront
		}

		perHour := upfront / termHours
		if perHour > c.HourlyCommitmentUSD {
			perHour = c.HourlyCommitmentUSD
		}

		return perHour * hours
	default:
		return 0
	}
}

func ratio(part, whole float64) float64 {
	if whole <= 0 {
		return 0
	}

	return part / whole * percentScale
}

type covEntry struct {
	iv      DateInterval
	attrs   map[string]string
	total   float64
	covered float64
}

// GetSavingsPlansCoverage reports how much of the eligible spend the plans cover.
func (x *Explorer) GetSavingsPlansCoverage(ctx context.Context, in *SavingsPlansCoverageInput) (*SavingsPlansCoverageOutput, error) {
	q, err := x.prepare(ctx, in.TimePeriod, in.Granularity, in.Filter, coverageFilterDims, in.SortBy, coverageSortKeys)
	if err != nil {
		return nil, err
	}

	groupKeys, err := validateCoverageRequest(in, q.gran)
	if err != nil {
		return nil, err
	}

	bks, err := spBuckets(q.start, q.end, q.gran)
	if err != nil {
		return nil, err
	}

	filter := q.filter

	rep, err := x.load(ctx, q, func(*cost.Commitment) bool { return true })
	if err != nil {
		return nil, err
	}

	var entries []covEntry

	for _, iv := range bks {
		bs, _ := parseDate(iv.Start)
		be, _ := parseDate(iv.End)

		entries = append(entries, x.coverageBucket(rep, iv, rep.linesIn(bs, be), filter, groupKeys)...)
	}

	sortItems(entries, in.SortBy, coverageNum, coverageStr)

	page, next, err := paginate(entries, in.MaxResults, in.NextToken)
	if err != nil {
		return nil, err
	}

	out := &SavingsPlansCoverageOutput{SavingsPlansCoverages: make([]SavingsPlansCoverage, 0, len(page)), NextToken: next}

	for i := range page {
		e := &page[i]
		out.SavingsPlansCoverages = append(out.SavingsPlansCoverages, SavingsPlansCoverage{
			Attributes: e.attrs,
			TimePeriod: e.iv,
			Coverage: CoverageData{
				CoveragePercentage:         formatAmount(ratio(e.covered, e.total)),
				OnDemandCost:               formatAmount(e.total - e.covered),
				SpendCoveredBySavingsPlans: formatAmount(e.covered),
				TotalCost:                  formatAmount(e.total),
			},
		})
	}

	return out, nil
}

func validateCoverageRequest(in *SavingsPlansCoverageInput, gran string) ([]string, error) {
	if len(in.GroupBy) > 0 && gran != "" {
		return nil, invalid("Granularity can't be set if GroupBy is set")
	}

	for _, m := range in.Metrics {
		if m != spMetricCovered {
			return nil, invalid("Metric %q is not supported; the only valid value is %s", m, spMetricCovered)
		}
	}

	keys := make([]string, 0, len(in.GroupBy))

	for _, g := range in.GroupBy {
		if !strings.EqualFold(g.Type, "DIMENSION") || !coverageGroupDims[g.Key] {
			return nil, invalid("GroupBy %s/%s is not supported; use INSTANCE_FAMILY, REGION or SERVICE", g.Type, g.Key)
		}

		keys = append(keys, g.Key)
	}

	return keys, nil
}

func (r *spReport) lineValue(l *cost.LineItem, key, account string) string {
	switch key {
	case dimRegion:
		return l.Region
	case dimService:
		return displayName(l.Service)
	case dimInstanceFamily:
		return r.family[l.ID]
	default:
		return account
	}
}

// coverageBucket aggregates one report bucket. Commitment drawdown was settled
// over all eligible usage first; the Filter and GroupBy only select which lines
// are reported.
func (x *Explorer) coverageBucket(rep *spReport, iv DateInterval, lines []cost.LineItem, f filterSet, groupKeys []string) []covEntry {
	groups := map[string]*covEntry{}

	var order []string

	for i := range lines {
		l := &lines[i]
		if !x.lineMatches(rep, l, f) {
			continue
		}

		attrs := map[string]string{}
		parts := make([]string, 0, len(groupKeys))

		for _, k := range groupKeys {
			v := rep.lineValue(l, k, x.accountID)
			attrs[k] = v

			parts = append(parts, v)
		}

		id := strings.Join(parts, "\x00")

		e, ok := groups[id]
		if !ok {
			e = &covEntry{iv: iv, attrs: attrs}
			groups[id] = e

			order = append(order, id)
		}

		e.total += l.UnblendedCostUSD
		if l.CommitmentID != "" {
			e.covered += l.UnblendedCostUSD
		}
	}

	if len(groupKeys) == 0 {
		e := groups[""]
		if e == nil {
			e = &covEntry{iv: iv, attrs: map[string]string{}}
		}

		return []covEntry{*e}
	}

	sort.Strings(order)

	out := make([]covEntry, 0, len(order))
	for _, id := range order {
		out = append(out, *groups[id])
	}

	return out
}

func (x *Explorer) lineMatches(rep *spReport, l *cost.LineItem, f filterSet) bool {
	for _, k := range []string{dimRegion, dimService, dimInstanceFamily, dimLinkedAccount} {
		if len(f[k]) > 0 && !f.matches(k, rep.lineValue(l, k, x.accountID)) {
			return false
		}
	}

	return true
}

func coverageNum(e *covEntry, key string) (float64, bool) {
	switch key {
	case keySpendCovered:
		return e.covered, true
	case keyOnDemandCost:
		return e.total - e.covered, true
	case keyCoveragePct:
		return ratio(e.covered, e.total), true
	case keyTotalCost:
		return e.total, true
	default:
		return 0, false
	}
}

func coverageStr(e *covEntry, key string) string {
	switch key {
	case keyInstanceFam:
		return e.attrs[dimInstanceFamily]
	case keyRegion:
		return e.attrs[dimRegion]
	default:
		return e.attrs[dimService]
	}
}

// planKeep builds the commitment predicate for a plan-level Filter.
func (x *Explorer) planKeep(f filterSet) func(*cost.Commitment) bool {
	return func(c *cost.Commitment) bool {
		vals := map[string]string{
			dimLinkedAccount:   x.accountID,
			dimPlanARN:         c.Attributes[cost.AttrARN],
			dimPlanType:        c.Attributes[cost.AttrPlanType],
			dimRegion:          c.Scope,
			dimPaymentOption:   c.Attributes[cost.AttrPaymentOption],
			dimInstanceTypeFam: c.Attributes[cost.AttrInstanceFamily],
		}

		for k := range f {
			if !f.matches(k, vals[k]) {
				return false
			}
		}

		return true
	}
}

// spStats is one bucket's (or plan's) commitment accounting.
type spStats struct {
	commit, used, upfront, recurring float64
}

func (s *spStats) add(o spStats) {
	s.commit += o.commit
	s.used += o.used
	s.upfront += o.upfront
	s.recurring += o.recurring
}

func (s spStats) utilization() Utilization {
	unused := s.commit - s.used
	if unused < 0 {
		unused = 0
	}

	return Utilization{
		TotalCommitment:       formatAmount(s.commit),
		UsedCommitment:        formatAmount(s.used),
		UnusedCommitment:      formatAmount(unused),
		UtilizationPercentage: formatAmount(ratio(s.used, s.commit)),
	}
}

// savings: covered usage is billed at the commitment's own dollars in this
// emulator's dollar-commitment model, so the on-demand equivalent equals the used
// commitment and net savings are zero (no discount rate is modeled).
func (s spStats) savings() Savings {
	return Savings{NetSavings: formatAmount(0), OnDemandCostEquivalent: formatAmount(s.used)}
}

func (s spStats) aggregates() UtilizationAggregates {
	return UtilizationAggregates{Utilization: s.utilization(), Savings: s.savings(), AmortizedCommitment: s.amortized()}
}

func (s spStats) amortized() AmortizedCommitment {
	return AmortizedCommitment{
		AmortizedRecurringCommitment: formatAmount(s.recurring),
		AmortizedUpfrontCommitment:   formatAmount(s.upfront),
		TotalAmortizedCommitment:     formatAmount(s.upfront + s.recurring),
	}
}

func statsNum(s *spStats, key string) (float64, bool) {
	switch key {
	case keyUtilizationPc:
		return ratio(s.used, s.commit), true
	case keyTotalCommit:
		return s.commit, true
	case keyUsedCommit:
		return s.used, true
	case keyUnusedCommit:
		return s.commit - s.used, true
	case keyNetSavings:
		return 0, true
	case keyAmortRecur:
		return s.recurring, true
	case keyAmortUpfront:
		return s.upfront, true
	default:
		return 0, false
	}
}

type utilBucket struct {
	iv    DateInterval
	stats spStats
}

// GetSavingsPlansUtilization reports how much of the commitment was used.
func (x *Explorer) GetSavingsPlansUtilization(
	ctx context.Context, in *SavingsPlansUtilizationInput,
) (*SavingsPlansUtilizationOutput, error) {
	q, err := x.prepare(ctx, in.TimePeriod, in.Granularity, in.Filter, utilizationFilterDims, in.SortBy, utilizationSortKeys)
	if err != nil {
		return nil, err
	}

	bks, err := spBuckets(q.start, q.end, q.gran)
	if err != nil {
		return nil, err
	}

	rep, err := x.load(ctx, q, x.planKeep(q.filter))
	if err != nil {
		return nil, err
	}

	if len(rep.comms) == 0 {
		return nil, dataUnavailable("No Savings Plans data is available for the requested period and filter.")
	}

	items := make([]utilBucket, 0, len(bks))

	var total spStats

	for _, iv := range bks {
		bs, _ := parseDate(iv.Start)
		be, _ := parseDate(iv.End)
		st := rep.stats(rep.comms, bs, be, "")

		total.add(st)

		items = append(items, utilBucket{iv: iv, stats: st})
	}

	sortItems(items, in.SortBy,
		func(b *utilBucket, k string) (float64, bool) { return statsNum(&b.stats, k) },
		func(*utilBucket, string) string { return "" })

	out := &SavingsPlansUtilizationOutput{
		Total:                          total.aggregates(),
		SavingsPlansUtilizationsByTime: make([]UtilizationByTime, 0, len(items)),
	}

	for i := range items {
		b := &items[i]
		out.SavingsPlansUtilizationsByTime = append(out.SavingsPlansUtilizationsByTime, UtilizationByTime{
			TimePeriod: b.iv, Utilization: b.stats.utilization(), Savings: b.stats.savings(), AmortizedCommitment: b.stats.amortized(),
		})
	}

	return out, nil
}

// stats accounts [bs,be) for comms: commitment offered, the covered spend (of
// planID only when set), and the amortized split.
func (r *spReport) stats(comms []cost.Commitment, bs, be time.Time, planID string) spStats {
	var used float64

	lines := r.linesIn(bs, be)
	for i := range lines {
		if lines[i].CommitmentID != "" && (planID == "" || lines[i].CommitmentID == planID) {
			used += lines[i].UnblendedCostUSD
		}
	}

	up, rec := amortizedOver(comms, bs, be)

	return spStats{commit: commitmentOver(comms, bs, be), used: used, upfront: up, recurring: rec}
}

type planStats struct {
	c     cost.Commitment
	stats spStats
}

// GetSavingsPlansUtilizationDetails reports the use of each plan.
func (x *Explorer) GetSavingsPlansUtilizationDetails(
	ctx context.Context, in *SavingsPlansUtilizationDetailsInput,
) (*SavingsPlansUtilizationDetailsOutput, error) {
	q, err := x.prepare(ctx, in.TimePeriod, "", in.Filter, detailsFilterDims, in.SortBy, detailsSortKeys)
	if err != nil {
		return nil, err
	}

	for _, dt := range in.DataType {
		if !detailDataTypes[dt] {
			return nil, invalid("DataType %q is not supported", dt)
		}
	}

	rep, err := x.load(ctx, q, x.planKeep(q.filter))
	if err != nil {
		return nil, err
	}

	if len(rep.comms) == 0 {
		return nil, dataUnavailable("No Savings Plans data is available for the requested period and filter.")
	}

	plans := make([]planStats, 0, len(rep.comms))

	var total spStats

	for i := range rep.comms {
		c := rep.comms[i]
		st := rep.stats([]cost.Commitment{c}, q.start, q.end, c.ID)

		total.add(st)

		plans = append(plans, planStats{c: c, stats: st})
	}

	sortItems(plans, in.SortBy,
		func(p *planStats, k string) (float64, bool) { return statsNum(&p.stats, k) },
		func(*planStats, string) string { return "" })

	page, next, err := paginate(plans, in.MaxResults, in.NextToken)
	if err != nil {
		return nil, err
	}

	out := &SavingsPlansUtilizationDetailsOutput{
		SavingsPlansUtilizationDetails: make([]SavingsPlansUtilizationDetail, 0, len(page)),
		Total:                          total.aggregates(),
		TimePeriod:                     DateInterval{Start: formatBucket(q.start, granularityDaily), End: formatBucket(q.end, granularityDaily)},
		NextToken:                      next,
	}

	for i := range page {
		out.SavingsPlansUtilizationDetails = append(out.SavingsPlansUtilizationDetails, x.detail(&page[i], in.DataType))
	}

	return out, nil
}

// detail shapes one plan's row, restricted to the requested DataTypes (all when
// none were given).
func (x *Explorer) detail(p *planStats, dataTypes []string) SavingsPlansUtilizationDetail {
	want := func(dt string) bool {
		if len(dataTypes) == 0 {
			return true
		}

		for _, d := range dataTypes {
			if d == dt {
				return true
			}
		}

		return false
	}

	d := SavingsPlansUtilizationDetail{SavingsPlanArn: p.c.Attributes[cost.AttrARN]}

	if want("ATTRIBUTES") {
		d.Attributes = map[string]string{
			"Region":           p.c.Scope,
			"PaymentOption":    p.c.Attributes[cost.AttrPaymentOption],
			"SavingsPlansType": p.c.Attributes[cost.AttrPlanType],
			"InstanceFamily":   p.c.Attributes[cost.AttrInstanceFamily],
			"LinkedAccount":    x.accountID,
			"SavingsPlanArn":   p.c.Attributes[cost.AttrARN],
		}
	}

	if want("UTILIZATION") {
		u := p.stats.utilization()
		d.Utilization = &u
	}

	if want("SAVINGS") {
		sv := p.stats.savings()
		d.Savings = &sv
	}

	if want("AMORTIZED_COMMITMENT") {
		a := p.stats.amortized()
		d.AmortizedCommitment = &a
	}

	return d
}
