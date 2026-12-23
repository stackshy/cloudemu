package sfn_test

import (
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

// intrinsicCase evaluates one intrinsic through a Pass state's Parameters.
type intrinsicCase struct {
	name, expr, want string
}

func TestIntrinsicFunctions(t *testing.T) {
	cases := []intrinsicCase{
		{"Array", `States.Array('a', 1, $.n)`, `["a",1,3]`},
		{"ArrayPartition", `States.ArrayPartition($.list, 2)`, `[[1,2],[3,4],[5]]`},
		{"ArrayContains hit", `States.ArrayContains($.list, 4)`, `true`},
		{"ArrayContains miss", `States.ArrayContains($.list, 9)`, `false`},
		{"ArrayRange", `States.ArrayRange(1, 9, 2)`, `[1,3,5,7,9]`},
		{"ArrayRange descending", `States.ArrayRange(3, 1, -1)`, `[3,2,1]`},
		{"ArrayGetItem", `States.ArrayGetItem($.list, 2)`, `3`},
		{"ArrayLength", `States.ArrayLength($.list)`, `5`},
		{"ArrayUnique keeps first-seen order", `States.ArrayUnique($.dups)`, `[3,1,2]`},
		{"Base64Encode", `States.Base64Encode('Hello World')`, `"SGVsbG8gV29ybGQ="`},
		{"Base64Decode", `States.Base64Decode('SGVsbG8gV29ybGQ=')`, `"Hello World"`},
		{"Hash MD5", `States.Hash('hello', 'MD5')`, `"5d41402abc4b2a76b9719d911017c592"`},
		{"Hash SHA-1", `States.Hash('hello', 'SHA-1')`, `"aaf4c61ddcc5e8a2dabede0f3b482cd9aea9434d"`},
		{"Hash SHA-256", `States.Hash('hello', 'SHA-256')`,
			`"2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"`},
		{"Hash SHA-384", `States.Hash('hello', 'SHA-384')`,
			`"59e1748777448c69de6b800d7a33bbfb9ff1b463e44354c3553bcdb9c666fa90125a3c79f90397bdf5f6a13de828684f"`},
		{"Hash SHA-512", `States.Hash('hello', 'SHA-512')`,
			`"9b71d224bd62f3785d96d46ad3ea3d73319bfbc2890caadae2dff72519673ca72323c3d99ba5c11d7c7acc6e14b8c5da0c4663475c2e5c3adef46f73bcdec043"`},
		{"JsonMerge", `States.JsonMerge($.a, $.b, false)`, `{"x":1,"y":3,"z":4}`},
		{"StringToJson", `States.StringToJson('{"k":[1,2]}')`, `{"k":[1,2]}`},
		{"JsonToString", `States.JsonToString($.a)`, `"{\"x\":1,\"y\":2}"`},
		{"MathAdd", `States.MathAdd($.n, 39)`, `42`},
		{"MathAdd negative", `States.MathAdd(-5, 2)`, `-3`},
		{"StringSplit", `States.StringSplit('1,2;3', ',;')`, `["1","2","3"]`},
		{"Format", `States.Format('hi {} #{}', 'bob', $.n)`, `"hi bob #3"`},
		{"MathRandom seeded range", `States.MathRandom(5, 6, 1)`, `5`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exec := runIntrinsic(t, tc.expr)
			requireOK(t, exec)

			if !jsonEqual(t, exec.Output, `{"r":`+tc.want+`}`) {
				t.Fatalf("%s = %s, want %s", tc.expr, exec.Output, tc.want)
			}
		})
	}
}

func TestIntrinsicUUIDAndRandom(t *testing.T) {
	uuid := outputMap(t, runIntrinsic(t, `States.UUID()`))["r"].(string)
	if len(uuid) != 36 || uuid[14] != '4' {
		t.Fatalf("UUID = %q, want a v4 UUID", uuid)
	}

	n := outputMap(t, runIntrinsic(t, `States.MathRandom(10, 20)`))["r"].(float64)
	if n < 10 || n >= 20 {
		t.Fatalf("MathRandom(10,20) = %v, want in [10,20)", n)
	}
}

func TestIntrinsicFailures(t *testing.T) {
	for _, expr := range []string{
		`States.ArrayGetItem($.list, 99)`,
		`States.ArrayPartition($.list, 0)`,
		`States.ArrayRange(1, 5000, 1)`,
		`States.ArrayRange(1, 5, 0)`,
		`States.ArrayLength($.n)`,
		`States.Base64Decode('###')`,
		`States.Hash('x', 'CRC32')`,
		`States.JsonMerge($.a, $.b, true)`,
		`States.StringToJson('{not json')`,
		`States.MathAdd('a', 1)`,
		`States.MathRandom(-9000000000000000000, 9000000000000000000)`,
		`States.ArrayPartition($.list, 9223372036854775807)`,
		`States.NoSuchFunction(1)`,
	} {
		exec := runIntrinsic(t, expr)
		if exec.Status != driver.ExecStatusFailed || exec.Error != "States.IntrinsicFailure" {
			t.Errorf("%s -> %s/%s, want FAILED States.IntrinsicFailure", expr, exec.Status, exec.Error)
		}
	}
}

// runIntrinsic evaluates expr in a Pass state against a fixed input.
func runIntrinsic(t *testing.T, expr string) *driver.Execution {
	t.Helper()

	def := `{"StartAt":"P","States":{"P":{"Type":"Pass","Parameters":{"r.$":"` + strings.ReplaceAll(expr, `"`, `\"`) + `"},"End":true}}}`
	input := `{"n":3,"list":[1,2,3,4,5],"dups":[3,1,3,2,1],"a":{"x":1,"y":2},"b":{"y":3,"z":4}}`

	p := newAWS(t)

	return runExpress(t, p, "intrinsic", def, input)
}
