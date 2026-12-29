package redshift

import (
	"encoding/xml"
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

type taggedResourceXML struct {
	ResourceName string `xml:"ResourceName"`
	ResourceType string `xml:"ResourceType"`
	Key          string `xml:"Tag>Key"`
	Value        string `xml:"Tag>Value"`
}

type createTagsResponse struct {
	XMLName  xml.Name         `xml:"CreateTagsResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type deleteTagsResponse struct {
	XMLName  xml.Name         `xml:"DeleteTagsResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

type describeTagsResponse struct {
	XMLName   xml.Name            `xml:"DescribeTagsResponse"`
	Xmlns     string              `xml:"xmlns,attr"`
	Resources []taggedResourceXML `xml:"DescribeTagsResult>TaggedResources>TaggedResource"`
	Marker    string              `xml:"DescribeTagsResult>Marker,omitempty"`
	Metadata  responseMetadata    `xml:"ResponseMetadata"`
}

func (h *Handler) resourceTagger() (rdbdriver.RedshiftTagger, bool) {
	t, ok := h.db.(rdbdriver.RedshiftTagger)

	return t, ok
}

func (h *Handler) createTags(w http.ResponseWriter, r *http.Request) {
	tagger, ok := h.resourceTagger()
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "tagging not supported"))
		return
	}

	if err := tagger.CreateTags(r.Context(), r.Form.Get("ResourceName"), parseRedshiftTags(r.Form)); err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, createTagsResponse{
		Xmlns: Namespace, Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) deleteTags(w http.ResponseWriter, r *http.Request) {
	tagger, ok := h.resourceTagger()
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "tagging not supported"))
		return
	}

	if err := tagger.DeleteTags(r.Context(), r.Form.Get("ResourceName"), awsquery.ListStrings(r.Form, "TagKeys.TagKey")); err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, deleteTagsResponse{
		Xmlns: Namespace, Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) describeTags(w http.ResponseWriter, r *http.Request) {
	tagger, ok := h.resourceTagger()
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "tagging not supported"))
		return
	}

	tags, err := tagger.DescribeTaggedResources(r.Context(), &rdbdriver.RedshiftTagFilter{
		ResourceName: r.Form.Get("ResourceName"),
		ResourceType: r.Form.Get("ResourceType"),
		Keys:         awsquery.ListStrings(r.Form, "TagKeys.TagKey"),
		Values:       awsquery.ListStrings(r.Form, "TagValues.TagValue"),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	page, err := pagination.KeyedPage(tags,
		func(t rdbdriver.RedshiftTaggedResource) []string { return []string{t.ResourceName, t.Key} }, pagination.Ascending,
		r.Form.Get("Marker"), clampMaxRecords(formInt(r.Form.Get("MaxRecords"))))
	if err != nil {
		writeInvalidMarker(w)
		return
	}

	out := make([]taggedResourceXML, 0, len(page.Items))
	for _, t := range page.Items {
		out = append(out, taggedResourceXML{ResourceName: t.ResourceName, ResourceType: t.ResourceType, Key: t.Key, Value: t.Value})
	}

	awsquery.WriteXMLResponse(w, describeTagsResponse{
		Xmlns: Namespace, Resources: out, Marker: page.NextPageToken, Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}
