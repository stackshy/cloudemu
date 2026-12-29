package aws_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest/listpages"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

// TestListPagesContinueAfterTheLastItem deletes the item of each page before it
// asks for the next one: no item is skipped.
func TestListPagesContinueAfterTheLastItem(t *testing.T) {
	const (
		acm   = "CertificateManager."
		ecr   = "AmazonEC2ContainerRegistry_V20150921."
		ecs   = "AmazonEC2ContainerServiceV20141113."
		fixed = `{"fixedResponse":{"statusCode":404}}`
	)

	ts := httptest.NewServer(awsserver.NewFromProvider(cloudemu.NewAWS()))
	t.Cleanup(ts.Close)

	scope := func(service string) string {
		return "AWS4-HMAC-SHA256 Credential=test/20260101/us-east-1/" + service + "/aws4_request, SignedHeaders=host, Signature=0"
	}
	rpc := func(t *testing.T, target string, in map[string]any) []byte {
		t.Helper()

		body, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}

		out, _ := listpages.Call(t, http.MethodPost, ts.URL+"/", string(body),
			"X-Amz-Target", target, "Content-Type", "application/x-amz-json-1.1")

		return out
	}
	str := func(t *testing.T, answer []byte, field string) string {
		t.Helper()

		var doc map[string]any
		if err := json.Unmarshal(answer, &doc); err != nil {
			t.Fatal(err)
		}

		s, _ := doc[field].(string)

		return s
	}
	batch := func(t *testing.T, op, body string) []byte {
		t.Helper()

		out, _ := listpages.Call(t, http.MethodPost, ts.URL+"/v1/"+op, body,
			"Authorization", scope("batch"), "Content-Type", "application/json")

		return out
	}
	paged := func(in map[string]any, sizeKey, tokenKey, token string) map[string]any {
		in[sizeKey] = 1
		if token != "" {
			in[tokenKey] = token
		}

		return in
	}

	tests := []struct {
		name string
		list func(t *testing.T) listpages.List
	}{
		{"acm certificates", func(t *testing.T) listpages.List {
			var arns []string
			for _, d := range []string{"a", "b", "c"} {
				arns = append(arns, str(t, rpc(t, acm+"RequestCertificate", map[string]any{"DomainName": d + ".example.com"}), "CertificateArn"))
			}

			slices.Sort(arns)

			return listpages.List{
				Want: arns,
				Page: func(token string) ([]string, string) {
					out := rpc(t, acm+"ListCertificates", paged(map[string]any{}, "MaxItems", "NextToken", token))

					return listpages.Items(t, out, "CertificateSummaryList", "CertificateArn", "NextToken")
				},
				Delete: func(arn string) { rpc(t, acm+"DeleteCertificate", map[string]any{"CertificateArn": arn}) },
			}
		}},
		{"ecr repositories", func(t *testing.T) listpages.List {
			names := []string{"repo-a", "repo-b", "repo-c"}
			for _, n := range names {
				rpc(t, ecr+"CreateRepository", map[string]any{"repositoryName": n})
			}

			return listpages.List{
				Want: names,
				Page: func(token string) ([]string, string) {
					out := rpc(t, ecr+"DescribeRepositories", paged(map[string]any{}, "maxResults", "nextToken", token))

					return listpages.Items(t, out, "repositories", "repositoryName", "nextToken")
				},
				Delete: func(n string) { rpc(t, ecr+"DeleteRepository", map[string]any{"repositoryName": n}) },
			}
		}},
		{"ecs task definitions, newest revision first", func(t *testing.T) listpages.List {
			var arns []string

			for i := 1; i <= 11; i++ {
				rpc(t, ecs+"RegisterTaskDefinition", map[string]any{
					"family": "fam", "containerDefinitions": []any{map[string]any{"name": "c", "image": "busybox", "memory": 64}},
				})

				arns = append(arns, fmt.Sprintf("arn:aws:ecs:us-east-1:123456789012:task-definition/fam:%d", i))
			}

			slices.Reverse(arns)

			return listpages.List{
				Want: arns,
				Page: func(token string) ([]string, string) {
					out := rpc(t, ecs+"ListTaskDefinitions", paged(map[string]any{"sort": "DESC"}, "maxResults", "nextToken", token))

					return listpages.Items(t, out, "taskDefinitionArns", "", "nextToken")
				},
				Delete: func(arn string) { rpc(t, ecs+"DeregisterTaskDefinition", map[string]any{"taskDefinition": arn}) },
			}
		}},
		{"ecs capacity providers in the order of the request", func(t *testing.T) listpages.List {
			names := []string{"cp-c", "cp-a", "cp-b"}
			for _, n := range names {
				rpc(t, ecs+"CreateCapacityProvider", map[string]any{"name": n, "autoScalingGroupProvider": map[string]any{
					"autoScalingGroupArn": "arn:aws:autoscaling:us-east-1:000000000000:autoScalingGroup:1:autoScalingGroupName/" + n,
				}})
			}

			return listpages.List{
				Want: names,
				Page: func(token string) ([]string, string) {
					out := rpc(t, ecs+"DescribeCapacityProviders",
						paged(map[string]any{"capacityProviders": names}, "maxResults", "nextToken", token))

					return listpages.Items(t, out, "capacityProviders", "name", "nextToken")
				},
				Delete: func(n string) { rpc(t, ecs+"DeleteCapacityProvider", map[string]any{"capacityProvider": n}) },
			}
		}},
		{"batch job definitions", func(t *testing.T) listpages.List {
			var arns []string
			for range 11 {
				arns = append(arns, str(t, batch(t, "registerjobdefinition", `{"jobDefinitionName":"jd","type":"container",
					"containerProperties":{"image":"busybox","vcpus":1,"memory":64}}`), "jobDefinitionArn"))
			}

			return listpages.List{
				Want: arns,
				Page: func(token string) ([]string, string) {
					out := batch(t, "describejobdefinitions",
						fmt.Sprintf(`{"jobDefinitionName":"jd","status":"ACTIVE","maxResults":1,"nextToken":%q}`, token))

					return listpages.Items(t, out, "jobDefinitions", "jobDefinitionArn", "nextToken")
				},
				Delete: func(arn string) { batch(t, "deregisterjobdefinition", fmt.Sprintf(`{"jobDefinition":%q}`, arn)) },
			}
		}},
		{"vpc lattice rules by priority", func(t *testing.T) listpages.List {
			lattice := func(method, path, body string) []byte {
				out, _ := listpages.Call(t, method, ts.URL+path, body,
					"Authorization", scope("vpc-lattice"), "Content-Type", "application/json")

				return out
			}

			service := str(t, lattice(http.MethodPost, "/services", `{"name":"svc-pages"}`), "id")
			listener := str(t, lattice(http.MethodPost, "/services/"+service+"/listeners",
				`{"name":"http","protocol":"HTTP","port":80,"defaultAction":`+fixed+`}`), "id")
			rules := "/services/" + service + "/listeners/" + listener + "/rules"
			ids := map[int]string{}

			for _, p := range []int{30, 10, 20} {
				ids[p] = str(t, lattice(http.MethodPost, rules, fmt.Sprintf(
					`{"name":"r%d","priority":%d,"match":{"httpMatch":{"method":"GET"}},"action":%s}`, p, p, fixed)), "id")
			}

			page := func(size int, token string) ([]string, string) {
				out := lattice(http.MethodGet, fmt.Sprintf("%s?maxResults=%d&nextToken=%s", rules, size, url.QueryEscape(token)), "")

				return listpages.Items(t, out, "items", "id", "nextToken")
			}
			first, _ := page(1, "") // the default rule, which cannot be deleted

			return listpages.List{
				Want: []string{first[0], ids[10], ids[20], ids[30]},
				Page: func(token string) ([]string, string) { return page(1, token) },
				Delete: func(id string) {
					if id != first[0] {
						lattice(http.MethodDelete, rules+"/"+id, "")
					}
				},
			}
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { listpages.Check(t, tc.list(t)) })
	}
}
