package archguard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"
)

const sdkConfigDir = "internal/sdkconfig/"

// TestGuardOneFakeCredential keeps the credentials of SDK clients in tests in
// one place: no test file outside internal/sdkconfig declares an Azure token
// credential (a GetToken method) or builds static AWS credentials.
// sdkconfig.AWS reads no environment variable and no shared config file, so a
// real profile can never leak into a test. The contrib modules but
// contrib/terraform are separate builds and not scanned.
func TestGuardOneFakeCredential(t *testing.T) {
	s := repo(t)

	var problems []string

	for _, rel := range s.files {
		if !strings.HasSuffix(rel, "_test.go") || strings.HasPrefix(rel, sdkConfigDir) {
			continue
		}

		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		problems = append(problems, credentialProblems(s.fset, f)...)
	}

	slices.Sort(problems)

	for _, p := range problems {
		t.Error(p)
	}
}

// credentialProblems returns the token credentials f declares and the static
// AWS credentials it builds.
func credentialProblems(fset *token.FileSet, f *ast.File) []string {
	var out []string

	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncDecl:
			if n.Recv != nil && n.Name.Name == "GetToken" && takesTokenOptions(n.Type) {
				out = append(out, fmt.Sprintf("%s: a token credential of its own: use sdkconfig.AzureCredential() or "+
					"sdkconfig.AzureTokenCredential(token)", fset.Position(n.Pos())))
			}
		case *ast.SelectorExpr:
			if n.Sel.Name == "NewStaticCredentialsProvider" {
				out = append(out, fmt.Sprintf("%s: static AWS credentials: use sdkconfig.AWS(endpoint, region, accessKey, secretKey, session)",
					fset.Position(n.Pos())))
			}
		}

		return true
	})

	return out
}

// takesTokenOptions reports whether the last parameter of fn is a
// policy.TokenRequestOptions.
func takesTokenOptions(fn *ast.FuncType) bool {
	if len(fn.Params.List) == 0 {
		return false
	}

	sel, ok := fn.Params.List[len(fn.Params.List)-1].Type.(*ast.SelectorExpr)

	return ok && sel.Sel.Name == "TokenRequestOptions"
}

func TestOneFakeCredentialCatches(t *testing.T) {
	t.Parallel()

	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, "x_test.go", `package x

type fakeCred struct{}

func (fakeCred) GetToken(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) { return azcore.AccessToken{}, nil }

func (lexer) GetToken() string { return "" }

var a = sdkconfig.AWS("", "us-east-1", "test", "test", "")
var b = credentials.NewStaticCredentialsProvider("test", "test", "")
`, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}

	got := credentialProblems(fset, f)
	if len(got) != 2 || !strings.HasPrefix(got[0], "x_test.go:5:") || !strings.HasPrefix(got[1], "x_test.go:10:") {
		t.Fatalf("problems = %q, want the credential of line 5 and the provider of line 10", got)
	}
}
