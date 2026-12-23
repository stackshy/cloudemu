package resourceexplorer2

import (
	"maps"
	"slices"
	"time"

	"github.com/stackshy/cloudemu/v2/services/resourceexplorer2/driver"
)

type pageRequest struct {
	MaxResults *int32 `json:"MaxResults"`
	NextToken  string `json:"NextToken"`
}

func (p pageRequest) page() driver.Page {
	return driver.Page{NextToken: p.NextToken, MaxResults: p.MaxResults}
}

type arnRequest struct {
	Arn string `json:"Arn"`
}

type viewArnRequest struct {
	ViewArn string `json:"ViewArn"`
}

type searchFilter struct {
	FilterString string `json:"FilterString"`
}

type includedProperty struct {
	Name string `json:"Name"`
}

type tagsBody struct {
	Tags map[string]string `json:"Tags"`
}

type createViewRequest struct {
	ViewName           string             `json:"ViewName"`
	ClientToken        *string            `json:"ClientToken"`
	Scope              *string            `json:"Scope"`
	Filters            searchFilter       `json:"Filters"`
	IncludedProperties []includedProperty `json:"IncludedProperties"`
	Tags               map[string]string  `json:"Tags"`
}

type updateViewRequest struct {
	ViewArn            string              `json:"ViewArn"`
	Filters            *searchFilter       `json:"Filters"`
	IncludedProperties *[]includedProperty `json:"IncludedProperties"`
}

type indexSummary struct {
	Arn    string `json:"Arn"`
	Region string `json:"Region"`
	Type   string `json:"Type"`
}

type indexList struct {
	Indexes   []indexSummary `json:"Indexes"`
	NextToken string         `json:"NextToken,omitempty"`
}

type getIndexResponse struct {
	Arn             string            `json:"Arn"`
	Type            string            `json:"Type"`
	State           string            `json:"State"`
	CreatedAt       string            `json:"CreatedAt"`
	LastUpdatedAt   string            `json:"LastUpdatedAt"`
	ReplicatingFrom []string          `json:"ReplicatingFrom,omitempty"`
	ReplicatingTo   []string          `json:"ReplicatingTo,omitempty"`
	Tags            map[string]string `json:"Tags"`
}

type viewWire struct {
	ViewArn            string             `json:"ViewArn"`
	ViewName           string             `json:"ViewName"`
	Owner              string             `json:"Owner"`
	Scope              string             `json:"Scope"`
	Filters            searchFilter       `json:"Filters"`
	IncludedProperties []includedProperty `json:"IncludedProperties"`
	LastUpdatedAt      string             `json:"LastUpdatedAt"`
}

type viewList struct {
	Views     []string `json:"Views"`
	NextToken string   `json:"NextToken,omitempty"`
}

type viewError struct {
	ViewArn      string `json:"ViewArn"`
	ErrorMessage string `json:"ErrorMessage"`
}

type tagEntry struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

type resourceProperty struct {
	Name           string     `json:"Name"`
	LastReportedAt string     `json:"LastReportedAt"`
	Data           []tagEntry `json:"Data"`
}

type resourceWire struct {
	Arn             string             `json:"Arn"`
	OwningAccountID string             `json:"OwningAccountId"`
	Region          string             `json:"Region"`
	ResourceType    string             `json:"ResourceType"`
	Service         string             `json:"Service"`
	LastReportedAt  string             `json:"LastReportedAt"`
	Properties      []resourceProperty `json:"Properties"`
}

type resourceCount struct {
	TotalResources int  `json:"TotalResources"`
	Complete       bool `json:"Complete"`
}

type searchResponse struct {
	Resources []resourceWire `json:"Resources"`
	Count     *resourceCount `json:"Count,omitempty"`
	ViewArn   string         `json:"ViewArn,omitempty"`
	NextToken string         `json:"NextToken,omitempty"`
}

type errorDetails struct {
	Code    string `json:"Code"`
	Message string `json:"Message"`
}

type indexStatus struct {
	Status       string        `json:"Status"`
	Index        *indexSummary `json:"Index,omitempty"`
	ErrorDetails *errorDetails `json:"ErrorDetails,omitempty"`
}

type viewStatus struct {
	Status       string        `json:"Status"`
	View         *viewWire     `json:"View,omitempty"`
	ErrorDetails *errorDetails `json:"ErrorDetails,omitempty"`
}

type regionStatus struct {
	Region string      `json:"Region"`
	Index  indexStatus `json:"Index"`
	View   viewStatus  `json:"View"`
}

func timestamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func nonNilTags(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}

	return m
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}

	return s
}

func propertyNames(in []includedProperty) []string {
	out := make([]string, 0, len(in))
	for _, p := range in {
		out = append(out, p.Name)
	}

	return out
}

func toIndexSummary(idx *driver.Index) indexSummary {
	return indexSummary{Arn: idx.ARN, Region: idx.Region, Type: idx.Type}
}

func toIndexList(in []driver.Index, next string) indexList {
	out := indexList{Indexes: make([]indexSummary, 0, len(in)), NextToken: next}
	for i := range in {
		out.Indexes = append(out.Indexes, toIndexSummary(&in[i]))
	}

	return out
}

func toView(v *driver.View) *viewWire {
	if v == nil {
		return nil
	}

	props := make([]includedProperty, 0, len(v.IncludedProperties))
	for _, name := range v.IncludedProperties {
		props = append(props, includedProperty{Name: name})
	}

	return &viewWire{
		ViewArn: v.ARN, ViewName: v.Name, Owner: v.Owner, Scope: v.Scope,
		Filters:            searchFilter{FilterString: v.FilterString},
		IncludedProperties: props,
		LastUpdatedAt:      timestamp(v.LastUpdatedAt),
	}
}

func toResources(in []driver.Resource) []resourceWire {
	out := make([]resourceWire, len(in))

	for i := range in {
		r := &in[i]
		out[i] = resourceWire{
			Arn: r.ARN, OwningAccountID: r.OwningAccountID, Region: r.Region,
			ResourceType: r.ResourceType, Service: r.Service,
			LastReportedAt: timestamp(r.LastReportedAt),
			Properties:     toProperties(r),
		}
	}

	return out
}

func toProperties(r *driver.Resource) []resourceProperty {
	if len(r.Tags) == 0 {
		return []resourceProperty{}
	}

	data := make([]tagEntry, 0, len(r.Tags))
	for _, k := range slices.Sorted(maps.Keys(r.Tags)) {
		data = append(data, tagEntry{Key: k, Value: r.Tags[k]})
	}

	return []resourceProperty{{Name: driver.PropertyTags, LastReportedAt: timestamp(r.LastReportedAt), Data: data}}
}

func toErrorDetails(s driver.SetupStep) *errorDetails {
	if s.ErrorCode == "" {
		return nil
	}

	return &errorDetails{Code: s.ErrorCode, Message: s.ErrorMessage}
}

func toRegionStatus(st *driver.RegionStatus) regionStatus {
	out := regionStatus{
		Region: st.Region,
		Index:  indexStatus{Status: st.IndexStep.Status, ErrorDetails: toErrorDetails(st.IndexStep)},
		View:   viewStatus{Status: st.ViewStep.Status, View: toView(st.View), ErrorDetails: toErrorDetails(st.ViewStep)},
	}

	if st.Index != nil {
		idx := toIndexSummary(st.Index)
		out.Index.Index = &idx
	}

	return out
}
