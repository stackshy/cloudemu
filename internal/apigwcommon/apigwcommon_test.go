package apigwcommon

import (
	"encoding/base64"
	"testing"
)

func TestJWTClaimsAndScopes(t *testing.T) {
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"scope":"a b","scp":["c"],"n":1,"s":"x"}`))

	claims, ok := JWTClaims("h." + payload + ".s")
	if !ok {
		t.Fatal("valid token rejected")
	}

	if !HasScope(claims, []string{"b"}) || HasScope(claims, []string{"c"}) {
		t.Fatalf("scope claim must win over scp: %v", TokenScopes(claims))
	}

	delete(claims, "scope")

	if !HasScope(claims, []string{"c"}) {
		t.Fatal("scp claim not read")
	}

	if got := ClaimStrings(claims); got["s"] != "x" || got["n"] != "1" {
		t.Fatalf("ClaimStrings = %v", got)
	}

	for _, bad := range []string{"", "a.b", "a.!!.c", "a." + base64.RawURLEncoding.EncodeToString([]byte("nojson")) + ".c"} {
		if _, ok := JWTClaims(bad); ok {
			t.Errorf("JWTClaims(%q) accepted", bad)
		}
	}
}

func TestExpandStageVariables(t *testing.T) {
	out, missing := ExpandStageVariables("a-${stageVariables.x}-${stageVariables.y}", map[string]string{"x": "1"})
	if out != "a-1-" || missing != "y" {
		t.Fatalf("got %q missing %q", out, missing)
	}
}

func TestExtractLambdaTargetAndGlob(t *testing.T) {
	uri := "arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/arn:aws:lambda:us-east-1:1:function:f/invocations"
	if got := ExtractLambdaTarget(uri); got != "arn:aws:lambda:us-east-1:1:function:f" {
		t.Fatalf("target = %q", got)
	}

	if got := ExtractLambdaTarget("arn:aws:lambda:us-east-1:1:function:f"); got != "arn:aws:lambda:us-east-1:1:function:f" {
		t.Fatalf("bare ARN changed: %q", got)
	}

	if !Glob("execute-api:*", "execute-api:Invoke") || Glob("a?c", "abbc") || !Glob("a?c", "abc") {
		t.Fatal("glob mismatch")
	}
}
