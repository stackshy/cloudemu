package gqlschema_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/gqlschema"
)

const sample = `
"A post"
type Post implements Node @key(fields: "id") {
  id: ID!
  "title docs"
  title(upper: Boolean = false, tags: [String!] = ["a", "b"]): String
  tags: [String!]!
}

interface Node { id: ID! }
union Result = Post | Comment
type Comment { body: String }
enum Color { RED GREEN }
input NewPost { title: String!, color: Color = RED }
scalar Money
directive @key(fields: String!) repeatable on OBJECT | INTERFACE

type Query {
  getPost(id: ID!): Post
  search(q: String): [Result]
}
type Mutation { addPost(in: NewPost!): Post }
schema { query: Query mutation: Mutation }
`

func TestParseAndValidateSample(t *testing.T) {
	s, err := gqlschema.Parse(sample)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	if err = gqlschema.Validate(s); err != nil {
		t.Fatalf("Validate: %v", err)
	}

	if len(s.Definitions) != 9 {
		t.Fatalf("definitions = %d, want 9", len(s.Definitions))
	}

	post, _ := s.Lookup("Post")
	if post.Kind != gqlschema.KindObject || post.Description != "A post" || len(post.Fields) != 3 {
		t.Fatalf("Post = %+v", post)
	}

	if got := post.Fields[2].Type.String(); got != "[String!]!" {
		t.Fatalf("tags type = %s", got)
	}

	if !strings.HasPrefix(post.Source, `"A post"`) || !strings.HasSuffix(post.Source, "}") {
		t.Fatalf("Source = %q", post.Source)
	}

	if s.RootName("query") != "Query" || s.RootName("mutation") != "Mutation" || s.RootName("subscription") != "" {
		t.Fatalf("roots = %v", s.Roots)
	}

	re, err := gqlschema.Parse(s.SDL())
	if err != nil || len(re.Definitions) != 9 {
		t.Fatalf("re-parse of SDL(): %v", err)
	}
}

func TestConventionalRoots(t *testing.T) {
	s, err := gqlschema.Parse("type Query { a: Int }")
	if err != nil {
		t.Fatal(err)
	}

	if err = gqlschema.Validate(s); err != nil || s.RootName("query") != "Query" {
		t.Fatalf("validate: %v", err)
	}
}

func TestSyntaxErrors(t *testing.T) {
	for name, src := range map[string]string{
		"unclosed brace":    "type Query { a: Int",
		"missing colon":     "type Query { a Int }",
		"bad char":          "type Query { a: Int } ?",
		"unterminated str":  `type Query { a: Int } "oops`,
		"executable doc":    "query { a }",
		"extend":            "extend type Query { b: Int }",
		"bad schema op":     "schema { foo: Query }",
		"unclosed list":     "type Query { a: [Int }",
		"directive no name": "type Query @ { a: Int }",
	} {
		_, err := gqlschema.Parse(src)

		var se *gqlschema.SyntaxError
		if !errors.As(err, &se) {
			t.Errorf("%s: want SyntaxError, got %v", name, err)
		}
	}
}

func TestValidationErrors(t *testing.T) {
	for name, src := range map[string]string{
		"no query":       "type Post { id: ID }",
		"unknown field":  "type Query { a: Nope }",
		"unknown arg":    "type Query { a(x: Nope): Int }",
		"duplicate":      "type Query { a: Int } type Query { b: Int }",
		"empty type":     "type Query",
		"empty enum":     "enum E type Query { a: E }",
		"bad union":      "union U = Missing type Query { a: U }",
		"bad interface":  "type Query implements Nope { a: Int }",
		"bad root type":  "type Query { a: Int } schema { query: Q }",
		"root not query": "type Mutation { a: Int } schema { mutation: Mutation }",
	} {
		s, err := gqlschema.Parse(src)
		if err != nil {
			t.Errorf("%s: parse: %v", name, err)

			continue
		}

		var ve *gqlschema.ValidationError
		if err = gqlschema.Validate(s); !errors.As(err, &ve) {
			t.Errorf("%s: want ValidationError, got %v", name, err)
		}
	}
}

func TestIntrospectionJSON(t *testing.T) {
	s, _ := gqlschema.Parse(sample)

	b, err := gqlschema.IntrospectionJSON(s)
	if err != nil {
		t.Fatal(err)
	}

	var doc struct {
		Data struct {
			Schema struct {
				QueryType    map[string]string `json:"queryType"`
				Subscription any               `json:"subscriptionType"`
				Types        []map[string]any  `json:"types"`
			} `json:"__schema"`
		} `json:"data"`
	}

	if err = json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}

	if doc.Data.Schema.QueryType["name"] != "Query" || doc.Data.Schema.Subscription != nil {
		t.Fatalf("roots: %+v", doc.Data.Schema)
	}

	post, _ := s.Lookup("Post")
	typ := gqlschema.IntrospectType(s, post)

	fields, _ := typ["fields"].([]any)
	ifaces, _ := typ["interfaces"].([]any)

	if typ["kind"] != "OBJECT" || len(fields) != 3 || len(ifaces) != 1 {
		t.Fatalf("Post introspection: %+v", typ)
	}
}
