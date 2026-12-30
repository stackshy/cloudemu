package dynamodb_test

import (
	"context"
	"encoding/hex"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/internal/drivertest"
)

// keyType is one key attribute type and values of it in DynamoDB's order.
type keyType struct {
	name    string
	typ     ddbtypes.ScalarAttributeType
	ordered []ddbtypes.AttributeValue
}

func keyTypes() []keyType {
	bin := func(b ...byte) ddbtypes.AttributeValue { return &ddbtypes.AttributeValueMemberB{Value: b} }

	return []keyType{
		{"Number", ddbtypes.ScalarAttributeTypeN, []ddbtypes.AttributeValue{
			nAttr("-1000"), nAttr("-5"), nAttr("-1.5"), nAttr("0"), nAttr("0.25"), nAttr("2"), nAttr("10"), nAttr("100"), nAttr("1000"),
		}},
		{"String", ddbtypes.ScalarAttributeTypeS, []ddbtypes.AttributeValue{
			sAttr("A"), sAttr("Z"), sAttr("a"), sAttr("a b"), sAttr("aa"), sAttr("ab"), sAttr("b"), sAttr("é"), sAttr("日本"),
		}},
		{"Binary", ddbtypes.ScalarAttributeTypeB, []ddbtypes.AttributeValue{
			bin(0), bin(0, 0), bin(0, 1), bin(1), bin(0x7f), bin(0x80), bin(0x80, 0), bin(0xfe), bin(0xff),
		}},
	}
}

// render prints a key value as an id.
func render(v ddbtypes.AttributeValue) string {
	switch a := v.(type) {
	case *ddbtypes.AttributeValueMemberN:
		return a.Value
	case *ddbtypes.AttributeValueMemberS:
		return a.Value
	case *ddbtypes.AttributeValueMemberB:
		return hex.EncodeToString(a.Value)
	}

	return ""
}

func renderAll(vs []ddbtypes.AttributeValue) []string {
	out := make([]string, 0, len(vs))
	for _, v := range vs {
		out = append(out, render(v))
	}

	return out
}

// createKeyTable creates a table keyed by pk and, when skType is set, sk.
func createKeyTable(t *testing.T, c *dynamodb.Client, name string, pkType, skType ddbtypes.ScalarAttributeType) {
	t.Helper()

	in := &dynamodb.CreateTableInput{
		TableName: aws.String(name), BillingMode: ddbtypes.BillingModePayPerRequest,
		AttributeDefinitions: []ddbtypes.AttributeDefinition{{AttributeName: aws.String("pk"), AttributeType: pkType}},
		KeySchema:            []ddbtypes.KeySchemaElement{{AttributeName: aws.String("pk"), KeyType: ddbtypes.KeyTypeHash}},
	}

	if skType != "" {
		in.AttributeDefinitions = append(in.AttributeDefinitions, ddbtypes.AttributeDefinition{AttributeName: aws.String("sk"), AttributeType: skType})
		in.KeySchema = append(in.KeySchema, ddbtypes.KeySchemaElement{AttributeName: aws.String("sk"), KeyType: ddbtypes.KeyTypeRange})
	}

	_, err := c.CreateTable(context.Background(), in)
	require.NoError(t, err)
}

// TestQueryScanPaginators walks Query (forward and backward) and Scan with
// the SDK paginators, two items a page, over number, string and binary keys.
// A Query lists the partition in DynamoDB's sort key order. After the first
// page the change deletes the page's last item, the one LastEvaluatedKey
// names: the walk goes on right after it.
func TestQueryScanPaginators(t *testing.T) {
	ctx := context.Background()

	for _, kt := range keyTypes() {
		for _, forward := range []bool{true, false} {
			name := kt.name + "/QueryForward"
			if !forward {
				name = kt.name + "/QueryBackward"
			}

			t.Run(name, func(t *testing.T) { checkQueryPages(t, ctx, kt, forward) })
		}

		t.Run(kt.name+"/Scan", func(t *testing.T) { checkScanPages(t, ctx, kt) })
	}
}

func checkQueryPages(t *testing.T, ctx context.Context, kt keyType, forward bool) {
	c, _ := newSuiteDDBEnv(t)
	createKeyTable(t, c, "query-table", ddbtypes.ScalarAttributeTypeS, kt.typ)

	byID := map[string]ddbtypes.AttributeValue{}

	for _, i := range []int{4, 0, 8, 2, 6, 1, 7, 3, 5} {
		suiteDDBPut(t, c, "query-table", map[string]ddbtypes.AttributeValue{"pk": sAttr("p"), "sk": kt.ordered[i]})
		byID[render(kt.ordered[i])] = kt.ordered[i]
	}

	suiteDDBPut(t, c, "query-table", map[string]ddbtypes.AttributeValue{"pk": sAttr("other"), "sk": kt.ordered[0]})

	newPager := func() drivertest.Pager {
		p := dynamodb.NewQueryPaginator(c, &dynamodb.QueryInput{
			TableName: aws.String("query-table"), Limit: aws.Int32(2), ScanIndexForward: aws.Bool(forward),
			KeyConditionExpression:    aws.String("pk = :p"),
			ExpressionAttributeValues: map[string]ddbtypes.AttributeValue{":p": sAttr("p")},
		})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *dynamodb.QueryOutput) []string {
			ids := make([]string, 0, len(o.Items))
			for _, it := range o.Items {
				ids = append(ids, render(it["sk"]))
			}

			return ids
		})
	}

	want := renderAll(kt.ordered)
	if !forward {
		slices.Reverse(want)
	}

	var got []string

	for p := newPager(); p.More(); {
		ids, err := p.Next()
		require.NoError(t, err)

		got = append(got, ids...)
	}

	require.Equal(t, want, got, "the partition in DynamoDB's order")

	drivertest.CheckKeyedPages(t, newPager, func(first []string) {
		_, err := c.DeleteItem(ctx, &dynamodb.DeleteItemInput{
			TableName: aws.String("query-table"), Key: map[string]ddbtypes.AttributeValue{"pk": sAttr("p"), "sk": byID[first[len(first)-1]]},
		})
		require.NoError(t, err)
	})
}

func checkScanPages(t *testing.T, ctx context.Context, kt keyType) {
	c, _ := newSuiteDDBEnv(t)
	createKeyTable(t, c, "scan-table", kt.typ, "")

	byID := map[string]ddbtypes.AttributeValue{}

	for _, v := range kt.ordered {
		suiteDDBPut(t, c, "scan-table", map[string]ddbtypes.AttributeValue{"pk": v})
		byID[render(v)] = v
	}

	newPager := func() drivertest.Pager {
		p := dynamodb.NewScanPaginator(c, &dynamodb.ScanInput{TableName: aws.String("scan-table"), Limit: aws.Int32(2)})

		return drivertest.SDKPager(ctx, p.HasMorePages, p.NextPage, func(o *dynamodb.ScanOutput) []string {
			ids := make([]string, 0, len(o.Items))
			for _, it := range o.Items {
				ids = append(ids, render(it["pk"]))
			}

			return ids
		})
	}

	drivertest.CheckKeyedPages(t, newPager, func(first []string) {
		_, err := c.DeleteItem(ctx, &dynamodb.DeleteItemInput{
			TableName: aws.String("scan-table"), Key: map[string]ddbtypes.AttributeValue{"pk": byID[first[len(first)-1]]},
		})
		require.NoError(t, err)
	})
}
