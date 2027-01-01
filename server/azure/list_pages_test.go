package azure_test

import (
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest/listpages"
	blobprovider "github.com/stackshy/cloudemu/v2/providers/azure/blobstorage"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestListPagesContinueAfterTheLastItem deletes the item of each page before it
// asks for the next one: no item is skipped.
func TestListPagesContinueAfterTheLastItem(t *testing.T) {
	cloud := cloudemu.NewAzure(config.WithAzureSubscriptions("sub-1"))

	if err := cloud.BlobStorage.SetBlobServiceProperties(t.Context(), blobprovider.AccountName,
		storagedriver.BlobServiceProperties{IsVersioningEnabled: true}); err != nil {
		t.Fatal(err)
	}

	blob := httptest.NewServer(azureserver.New(azureserver.Drivers{BlobStorage: cloud.BlobStorage}))
	t.Cleanup(blob.Close)

	arm := httptest.NewServer(azureserver.NewFromProvider(cloud))
	t.Cleanup(arm.Close)

	// The marker of a blob list is XML, the link of an ARM list JSON.
	blobPage := func(t *testing.T, query, token string) (names, versions []string, next string) {
		t.Helper()

		body, _ := listpages.Call(t, http.MethodGet, blob.URL+query+"&maxresults=1&marker="+url.QueryEscape(token), "")

		var out struct {
			Containers []string `xml:"Containers>Container>Name"`
			Versions   []string `xml:"Blobs>Blob>VersionId"`
			NextMarker string   `xml:"NextMarker"`
		}
		if err := xml.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}

		return out.Containers, out.Versions, out.NextMarker
	}

	tests := []struct {
		name string
		list func(t *testing.T) listpages.List
	}{
		{"blob containers", func(t *testing.T) listpages.List {
			names := []string{"cont-a", "cont-b", "cont-c"}
			for _, n := range names {
				listpages.Call(t, http.MethodPut, blob.URL+"/"+n+"?restype=container", "")
			}

			return listpages.List{
				Want: names,
				Page: func(token string) ([]string, string) {
					items, _, next := blobPage(t, "/?comp=list", token)

					return items, next
				},
				Delete: func(n string) { listpages.Call(t, http.MethodDelete, blob.URL+"/"+n+"?restype=container", "") },
			}
		}},
		{"blob versions", func(t *testing.T) listpages.List {
			listpages.Call(t, http.MethodPut, blob.URL+"/versioned?restype=container", "")

			var ids []string

			for _, body := range []string{"1", "2", "3"} {
				_, header := listpages.Call(t, http.MethodPut, blob.URL+"/versioned/b", body, "x-ms-blob-type", "BlockBlob")
				ids = append(ids, header.Get("x-ms-version-id"))
			}

			return listpages.List{
				Want: ids,
				Page: func(token string) ([]string, string) {
					_, items, next := blobPage(t, "/versioned?restype=container&comp=list&include=versions", token)

					return items, next
				},
				Delete: func(id string) {
					listpages.Call(t, http.MethodDelete, blob.URL+"/versioned/b?versionid="+url.QueryEscape(id), "")
				},
			}
		}},
		{"logic workflows", func(t *testing.T) listpages.List {
			const query = "?api-version=2019-05-01"

			group := arm.URL + "/subscriptions/sub-1/resourceGroups/rg-1"
			listpages.Call(t, http.MethodPut, group+"?api-version=2021-04-01", `{"location":"eastus"}`, "Content-Type", "application/json")

			base := group + "/providers/Microsoft.Logic/workflows"
			names := []string{"flow-a", "flow-b", "flow-c"}

			for _, n := range names {
				listpages.Call(t, http.MethodPut, base+"/"+n+query, `{"location":"eastus","properties":{"definition":{
					"$schema":"https://schema.management.azure.com/providers/Microsoft.Logic/schemas/2016-06-01/workflowdefinition.json#",
					"contentVersion":"1.0.0.0"}}}`, "Content-Type", "application/json")
			}

			return listpages.List{
				Want: names,
				Page: func(link string) ([]string, string) {
					if link == "" {
						link = base + query + "&$top=1"
					}

					body, _ := listpages.Call(t, http.MethodGet, link, "")

					if !json.Valid(body) {
						t.Fatalf("not JSON: %s", body)
					}

					return listpages.Items(t, body, "value", "name", "nextLink")
				},
				Delete: func(n string) { listpages.Call(t, http.MethodDelete, base+"/"+n+query, "") },
			}
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { listpages.Check(t, tc.list(t)) })
	}
}
