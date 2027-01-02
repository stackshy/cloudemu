package compute_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

const zonesBase = "/compute/v1/projects/p1/zones/us-central1-a"

const globalBase = "/compute/v1/projects/p1/global"

func restCall(t *testing.T, ts *httptest.Server, method, path, body string) (int, map[string]any) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}

	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)

	return resp.StatusCode, out
}

func TestGCEDiskValidationAndSizes(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("p1"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Compute: cloud.GCE, Networking: cloud.VPC, Operations: cloud.Operations}))
	t.Cleanup(ts.Close)

	for body, want := range map[string]int{
		`{"name":"d1","type":"zones/us-central1-a/diskTypes/pd-bogus"}`: 404,
		`{"name":"D_BAD"}`: 400,
		`{"name":"d1","sourceImage":"global/images/nope"}`:       404,
		`{"name":"d1","sourceSnapshot":"global/snapshots/nope"}`: 404,
		`{"name":"blank"}`: 200,
		`{"name":"ssd","type":"zones/us-central1-a/diskTypes/pd-ssd"}`:                                          200,
		`{"name":"win","sourceImage":"projects/windows-cloud/global/images/family/windows-2022"}`:               200,
		`{"name":"tiny","sizeGb":"1","sourceImage":"projects/windows-cloud/global/images/family/windows-2022"}`: 400,
	} {
		if code, out := restCall(t, ts, http.MethodPost, zonesBase+"/disks", body); code != want {
			t.Errorf("%s: code=%d want %d (%v)", body, code, want, out)
		}
	}

	for disk, size := range map[string]string{"blank": "500", "ssd": "100", "win": "50"} {
		if _, out := restCall(t, ts, http.MethodGet, zonesBase+"/disks/"+disk, ""); out["sizeGb"] != size {
			t.Errorf("%s sizeGb=%v want %s", disk, out["sizeGb"], size)
		}
	}

	restCall(t, ts, http.MethodPost, zonesBase+"/disks/ssd/createSnapshot", `{"name":"snap1"}`)
	restCall(t, ts, http.MethodPost, zonesBase+"/disks",
		`{"name":"from-snap","sourceSnapshot":"global/snapshots/snap1"}`)

	_, out := restCall(t, ts, http.MethodGet, zonesBase+"/disks/from-snap", "")
	if out["sizeGb"] != "100" || out["sourceSnapshot"] != "global/snapshots/snap1" {
		t.Errorf("from-snap=%v", out)
	}
}

func TestGCEImageValidationDeprecateAndPatch(t *testing.T) {
	cloud := cloudemu.NewGCP(config.WithGCPProjects("p1"))
	ts := httptest.NewServer(gcpserver.New(gcpserver.Drivers{Compute: cloud.GCE, Networking: cloud.VPC, Operations: cloud.Operations}))
	t.Cleanup(ts.Close)

	restCall(t, ts, http.MethodPost, zonesBase+"/disks", `{"name":"src","sizeGb":"20"}`)

	for body, want := range map[string]int{
		`{"name":"none"}`: 400,
		`{"name":"gone","sourceDisk":"zones/us-central1-a/disks/nope"}`:                                   404,
		`{"name":"img1","family":"fam","description":"one","sourceDisk":"zones/us-central1-a/disks/src"}`: 200,
	} {
		if code, out := restCall(t, ts, http.MethodPost, globalBase+"/images", body); code != want {
			t.Errorf("%s: code=%d want %d (%v)", body, code, want, out)
		}
	}

	if code, out := restCall(t, ts, http.MethodPatch, globalBase+"/images/img1", `{"description":"two"}`); code != 200 {
		t.Fatalf("patch: %d %v", code, out)
	}

	_, out := restCall(t, ts, http.MethodGet, globalBase+"/images/family/fam", "")
	if out["name"] != "img1" || out["description"] != "two" || out["diskSizeGb"] != "20" {
		t.Errorf("family image=%v", out)
	}

	if code, out := restCall(t, ts, http.MethodPost, globalBase+"/images/img1/deprecate", `{"state":"DEPRECATED"}`); code != 200 {
		t.Fatalf("deprecate: %d %v", code, out)
	}

	if code, _ := restCall(t, ts, http.MethodGet, globalBase+"/images/family/fam", ""); code != 404 {
		t.Errorf("deprecated family code=%d want 404", code)
	}

	restCall(t, ts, http.MethodPost, globalBase+"/images/img1/deprecate", `{}`)

	if code, _ := restCall(t, ts, http.MethodGet, globalBase+"/images/family/fam", ""); code != 200 {
		t.Errorf("undeprecated family code=%d want 200", code)
	}
}

// TestGCEDiskSizeRange checks that an explicit disk size must lie within the
// disk type's range, on disks.insert, disks.resize and instances.insert.
func TestGCEDiskSizeRange(t *testing.T) {
	ts := reviewServer(t)

	const (
		ssd     = `,"type":"zones/us-central1-a/diskTypes/pd-ssd"`
		hdb     = `,"type":"zones/us-central1-a/diskTypes/hyperdisk-balanced"`
		extreme = `,"type":"zones/us-central1-a/diskTypes/pd-extreme"`
	)

	for i, tc := range []struct {
		size, diskType string
		want           int
	}{
		{`"-5"`, ssd, 400}, {`-5`, "", 400}, {`"0"`, "", 400}, {`"5"`, ssd, 200}, {`"9"`, "", 200},
		{`"65537"`, ssd, 400}, {`"999999"`, "", 400}, {`"3"`, hdb, 400}, {`"499"`, extreme, 400},
		{`"10"`, ssd, 200}, {`"65536"`, ssd, 200}, {`10`, "", 200}, {`null`, "", 200}, {`"4"`, hdb, 200}, {`"500"`, extreme, 200},
	} {
		name := fmt.Sprintf("size-%d", i)
		out := expectCode(t, ts, tc.want, http.MethodPost, zonesBase+"/disks", `{"name":"`+name+`","sizeGb":`+tc.size+tc.diskType+`}`)

		if tc.want == 200 {
			continue
		}

		want := "Invalid value for field 'resource.sizeGb': '" + strings.Trim(tc.size, `"`) + "'."
		if text := toJSON(t, out); !strings.Contains(text, want) {
			t.Errorf("sizeGb %s: error %s does not contain %q", tc.size, text, want)
		}

		expectCode(t, ts, 404, http.MethodGet, zonesBase+"/disks/"+name, "")
	}

	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/disks", `{"name":"grow","sizeGb":"10"}`)

	resize := zonesBase + "/disks/grow/resize"
	for _, size := range []string{"-5", "0", "5", "65537", "999999"} {
		expectCode(t, ts, 400, http.MethodPost, resize, `{"sizeGb":"`+size+`"}`)
	}

	if out := expectCode(t, ts, 200, http.MethodGet, zonesBase+"/disks/grow", ""); out["sizeGb"] != "10" {
		t.Errorf("sizeGb after refused resizes=%v want 10", out["sizeGb"])
	}

	expectCode(t, ts, 200, http.MethodPost, resize, `{"sizeGb":"65536"}`)

	for _, size := range []string{"-5", "0", "5", "65537"} {
		expectCode(t, ts, 400, http.MethodPost, zonesBase+"/instances", instanceWithDiskSize(size))
		expectCode(t, ts, 404, http.MethodGet, zonesBase+"/instances/sized", "")
	}

	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/instances", instanceWithDiskSize("10"))
}

func TestGCEInsertLocalSSD(t *testing.T) {
	ts := reviewServer(t)
	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/instances", `{
		"name":"scratch-vm","machineType":"n2-standard-4","disks":[
			{"boot":true,"initializeParams":{"diskSizeGb":"10"}},
			{"type":"SCRATCH","initializeParams":{"diskName":"scratch","diskType":"zones/us-central1-a/diskTypes/local-ssd","diskSizeGb":"750"}}
		]}`)

	disk := expectCode(t, ts, 200, http.MethodGet, zonesBase+"/disks/scratch", "")
	if disk["sizeGb"] != "750" || !strings.HasSuffix(fmt.Sprint(disk["type"]), "/local-ssd") {
		t.Fatalf("want a 750 GB local SSD, got %v", disk)
	}
}

func instanceWithDiskSize(size string) string {
	return `{"name":"sized","machineType":"e2-micro","disks":[{"boot":true,"initializeParams":{"diskSizeGb":"` + size + `"}}]}`
}

// TestGCESourceIDsNameTheSource checks that the source ids of images and disks
// are the ids of the resources they were created from, also after the source is
// deleted and recreated under the same name.
func TestGCESourceIDsNameTheSource(t *testing.T) {
	ts := reviewServer(t)

	idOf := func(path string) any {
		t.Helper()
		return expectCode(t, ts, 200, http.MethodGet, path, "")["id"]
	}

	check := func(path, field string, want any) {
		t.Helper()

		if got := expectCode(t, ts, 200, http.MethodGet, path, "")[field]; got != want {
			t.Errorf("%s %s=%v want %v", path, field, got, want)
		}
	}

	disk, snap, image := zonesBase+"/disks/src", globalBase+"/snapshots/snap", globalBase+"/images/img"
	public := "/compute/v1/projects/debian-cloud/global/images/family/debian-12"

	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/disks", `{"name":"src","sizeGb":"10"}`)
	expectCode(t, ts, 200, http.MethodPost, disk+"/createSnapshot", `{"name":"snap"}`)
	expectCode(t, ts, 200, http.MethodPost, globalBase+"/images",
		`{"name":"img","family":"fam","sourceDisk":"projects/p1/zones/us-central1-a/disks/src"}`)

	for name, source := range map[string]string{
		"from-snap":   `"sourceSnapshot":"global/snapshots/snap"`,
		"from-img":    `"sourceImage":"global/images/img"`,
		"from-fam":    `"sourceImage":"projects/p1/global/images/family/fam"`,
		"from-public": `"sourceImage":"projects/debian-cloud/global/images/family/debian-12"`,
	} {
		expectCode(t, ts, 200, http.MethodPost, zonesBase+"/disks", `{"name":"`+name+`",`+source+`}`)
	}

	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/instances",
		`{"name":"vm","machineType":"e2-micro","disks":[{"boot":true,"initializeParams":{"sourceImage":"global/images/img"}}]}`)

	diskID, snapID, imageID := idOf(disk), idOf(snap), idOf(image)

	check(image, "sourceDiskId", diskID)
	check(snap, "sourceDiskId", diskID)
	check(zonesBase+"/disks/from-snap", "sourceSnapshotId", snapID)
	check(zonesBase+"/disks/from-img", "sourceImageId", imageID)
	check(zonesBase+"/disks/from-fam", "sourceImageId", imageID)
	check(zonesBase+"/disks/vm", "sourceImageId", imageID)
	check(zonesBase+"/disks/from-public", "sourceImageId", idOf(public))

	expectCode(t, ts, 200, http.MethodDelete, disk, "")
	expectCode(t, ts, 200, http.MethodPost, zonesBase+"/disks", `{"name":"src","sizeGb":"10"}`)

	if idOf(disk) == diskID {
		t.Fatal("the recreated disk kept its id")
	}

	check(image, "sourceDiskId", diskID)
}
