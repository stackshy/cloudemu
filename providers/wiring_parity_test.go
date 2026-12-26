// Package providers_test guards against the "forgotten cross-service SetX
// injector" class of bug: a service mock grows a Set<X>(...) wiring method
// (e.g. SetMonitoring, SetLambdaInvoker) but the provider factory's New()
// never calls it, so the wiring silently no-ops at runtime instead of failing
// to compile.
//
// For each of cloudemu.NewAWS() / NewAzure() / NewGCP() / NewOCI() this file:
//  1. Reflects over every exported *Provider field (a mock pointer, or a
//     driver interface holding one, as OCI's fields are) to discover the
//     cross-service-wiring-shaped Set<X> methods the underlying service mock
//     exposes — a method named Set<Something> that takes exactly one
//     interface-typed parameter (SetMonitoring(mondriver.Monitoring),
//     SetLambdaInvoker(LambdaInvoker), SetNICAttacher(NICAttacher), ...).
//     This deliberately excludes plain resource-attribute setters such as
//     SetAlarmState(ctx, ...) or SetBucketVersioning(ctx, ...): those take a
//     context.Context and/or concrete scalar/struct arguments, not a single
//     injected interface, so they are not "wiring" in the sense this test
//     cares about.
//  2. Parses the provider's own New() source with go/ast and collects every
//     `<recv>.<Field>.<Method>(...)` call it actually makes. Parsing the real
//     source (rather than hand-maintaining a registry that can drift) is the
//     "lightweight, robust, low-maintenance" cross-check: it can never go
//     stale, because it *is* New().
//  3. Fails if a discovered Set<X> method for a field was never called in
//     New() — the exact silent-omission bug audit findings #2/#10 describe —
//     unless the (field, method) pair is in a short, commented exemption
//     list for a documented, deliberate non-wiring.
//
// # Cross-provider event-wiring parity
//
// A small orientation table for the event-delivery paths this test's AWS
// registry exercises, and their Azure/GCP equivalents in the mocks today:
//
//	Path                              AWS                                    Azure                                   GCP
//	--------------------------------  -------------------------------------  --------------------------------------  --------------------------------------
//	Object storage write -> function  S3.SetLambdaInvoker (wired)            N/A: blobstorage/eventgrid expose no    N/A: gcs/eventarc expose no
//	                                                                         invoker injector (Blob->EventGrid->     invoker injector (GCS->Eventarc->
//	                                                                         Functions is not modeled)               CloudFunctions is not modeled)
//	Change stream -> function         DynamoDB.SetStreamInvoker (wired)      N/A: cosmosdb records its change feed   N/A: firestore records its change
//	                                                                         internally but exposes no invoker       stream internally but exposes no
//	                                                                         injector                                invoker injector
//	Event bus -> targets              EventBridge.Set{SQSDeliverer,          EventGrid.Set{ServiceBusDeliverer,      N/A: eventarc exposes SetMonitoring
//	                                  LambdaInvoker,SNSPublisher,            FunctionInvoker} (wired; ServiceBus-    only, no target-delivery injector
//	                                  StepFunctionsStarter} (wired)          Queue/Topic + AzureFunction targets)
//	Topic -> queue fan-out            SNS.SetSQSDeliverer (wired)            N/A: servicebus exposes no fan-out      N/A: pubsub exposes no fan-out
//	                                                                         injector (SetTrigger is a per-queue     injector (SetTrigger is a per-queue
//	                                                                         callback registration, not a           callback registration, not a
//	                                                                         provider-wired interface)               provider-wired interface)
//	Alarm -> notification             CloudWatch.SetSNSPublisher (wired)     N/A: monitor exposes no alert-action    N/A: monitoring exposes no
//	                                                                         injector                                alert-action injector
//	Queue -> function invocation      SQS.SetEventSourceInvoker (wired)      N/A: no invoker injector exposed        N/A: no invoker injector exposed
//
// "N/A" above means the mock exposes no Set<X> injector for that path today
// (so this test has nothing to require there), not that real Azure/GCP lack
// the capability — it is a statement about mock coverage, not the real
// clouds. Where a provider does expose an injector, TestGuardWiringParity*
// enforces New() actually wires it.
package providers_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/providers/aws"
	"github.com/stackshy/cloudemu/v2/providers/azure"
	"github.com/stackshy/cloudemu/v2/providers/gcp"
	"github.com/stackshy/cloudemu/v2/providers/oci"
)

// setXPattern matches the cross-service-wiring method-name shape: Set
// followed by an upper-case-led identifier (SetMonitoring, SetLambdaInvoker,
// ...). A bare "Set" (e.g. the cache mocks' Set(ctx, key, value, ttl)) does
// not match.
var setXPattern = regexp.MustCompile(`^Set[A-Z]`)

// fieldMethod identifies one Provider field's one Set<X> method, e.g.
// {"EC2", "SetMonitoring"}.
type fieldMethod struct {
	field  string
	method string
}

// exemption documents one (field, method) pair that this test's reflection
// pass discovers as an exposed wiring-shaped injector, but that the provider
// factory deliberately does not call — with the reason on record so it reads
// as a decision, not an oversight.
type exemption struct {
	field, method, reason string
}

// awsExemptions lists AWS's deliberate non-wirings.
var awsExemptions = []exemption{
	{
		field:  "APIGateway",
		method: "SetHTTPClient",
		reason: "apigateway.New defaults the HTTP and HTTP_PROXY integration client to a real " +
			"net/http client that does not follow redirects, so integrations call their backends " +
			"in production without any aws.go wiring. SetHTTPClient is only an override that " +
			"swaps in a fake or instrumented client, so New deliberately does not call it.",
	},
	{
		field:  "EventBridge",
		method: "SetHTTPClient",
		reason: "eventbridge.New defaults API destination delivery to a real net/http client " +
			"that does not follow redirects, so targets reach their endpoints without any " +
			"aws.go wiring. SetHTTPClient only swaps in a fake or instrumented client.",
	},
	{
		field:  "SNS",
		method: "SetHTTPClient",
		reason: "sns.New defaults http(s) subscription delivery to a real net/http client with a " +
			"timeout that does not follow redirects, so subscribers are reached without any " +
			"aws.go wiring. SetHTTPClient only swaps in a fake or instrumented client.",
	},
}

// azureExemptions lists Azure's one deliberate non-wiring.
var azureExemptions = []exemption{
	{
		field:  "QueueStorage",
		method: "SetMonitoring",
		reason: "QueueStorage reuses servicebus.Mock for the Azure Queue Storage " +
			"data-plane, but that Mock's metric emission is hardcoded to the " +
			"namespace \"Microsoft.ServiceBus/namespaces\" (see servicebus.go). " +
			"Wiring it here would tag Queue Storage metrics under the wrong " +
			"Azure Monitor namespace, so ServiceBus (the real Service Bus " +
			"instance) is wired and QueueStorage intentionally is not.",
	},
	{
		field:  "Monitor",
		method: "SetWebhookDeliverer",
		reason: "monitor.New defaults webhookDeliverer to a real-HTTP deliverer " +
			"(mirroring how eventgrid.New wires a real httpClient), so an alert " +
			"breach that fires an action group with webhook receivers POSTs to " +
			"them in production without any azure.go wiring. SetWebhookDeliverer " +
			"is only a test override that swaps in a fake to assert delivery, so " +
			"New deliberately does not call this setter.",
	},
}

// gcpExemptions lists GCP's deliberate non-wirings: the notification-delivery
// injectors of the monitoring mock are defaulted (webhook) or wired at the server
// layer (pubsub), and so are the receivers of Pub/Sub messages.
var gcpExemptions = []exemption{
	{
		field:  "CloudMonitoring",
		method: "SetWebhookDeliverer",
		reason: "monitoring.New defaults webhookDeliverer to a real-HTTP deliverer " +
			"(mirroring azure/monitor.New), so an alert-policy breach that targets " +
			"a webhook notification channel POSTs the incident in production without " +
			"any gcp.go wiring. SetWebhookDeliverer is only a test override that " +
			"swaps in a fake to assert delivery, so New deliberately does not call it.",
	},
	{
		field:  "CloudMonitoring",
		method: "SetPubSubPublisher",
		reason: "Pub/Sub topic fanout (topic -> subscriptions) lives in the wire " +
			"handler, not the SQS-shaped message-queue driver, so a breach that " +
			"targets a pubsub notification channel can only publish through the " +
			"server layer. The publisher is wired in server/gcp/gcp.go as an adapter " +
			"over the Pub/Sub handler (the same layer #803 wired the function-" +
			"invoker at), so the provider factory deliberately does not call it.",
	},
	{
		field:  "PubSub",
		method: "SetTriggerDeliverer",
		reason: "an Eventarc trigger turns a message into an event of its bus in the " +
			"Eventarc handler, so server/gcp/gcp.go wires that handler.",
	},
	{
		field:  "PubSub",
		method: "SetFunctionInvoker",
		reason: "the Cloud Functions handler matches a topic to the event triggers of " +
			"its functions, so server/gcp/gcp.go wires that handler.",
	},
}

// ociExemptions lists OCI's deliberate non-wirings: none today.
var ociExemptions []exemption

// exposedInjectors returns, sorted, the names of v's methods shaped like a
// cross-service-wiring injector: Set<X> taking exactly one interface-typed
// parameter. v must be the reflect.Value of an exported *Provider field.
func exposedInjectors(v reflect.Value) []string {
	t := v.Type()

	var out []string

	for i := range t.NumMethod() {
		m := t.Method(i)
		if !setXPattern.MatchString(m.Name) {
			continue
		}

		mt := v.MethodByName(m.Name).Type()
		if mt.NumIn() == 1 && mt.In(0).Kind() == reflect.Interface {
			out = append(out, m.Name)
		}
	}

	return out
}

// parseWiredSetters parses the New() function in the given source file and
// returns every (field, method) pair actually called there as
// `<recv>.<field>.<method>(...)`, where <recv> is whatever local variable
// New() assigns `&Provider{...}` to (normally "p", but this discovers it
// rather than assuming it, so a rename doesn't silently defeat the check).
func parseWiredSetters(t *testing.T, path string) map[fieldMethod]bool {
	t.Helper()

	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}

	funcs := map[string]*ast.FuncDecl{}
	methods := map[string]*ast.FuncDecl{} // methods on *Provider, e.g. OCI's p.wireMonitoring()

	var newFn *ast.FuncDecl

	for _, decl := range file.Decls {
		fd, ok := decl.(*ast.FuncDecl)

		switch {
		case !ok:
		case fd.Recv == nil:
			funcs[fd.Name.Name] = fd
			if fd.Name.Name == "New" {
				newFn = fd
			}
		case len(fd.Recv.List) == 1 && isProviderPtr(fd.Recv.List[0].Type):
			methods[fd.Name.Name] = fd
		}
	}

	if newFn == nil {
		t.Fatalf("%s: no top-level func New() found", path)
	}

	wired := map[fieldMethod]bool{}

	// Assembly may be factored out of New() into same-file helpers it delegates
	// to — New() → newProvider() → newProviderMocks()/wirePostBuildServices(),
	// each split out to stay within the function-length budget — so wiring in any
	// of them still counts. Walk the call graph from New(), scanning every
	// reachable same-file function with its own base provider variables (its
	// parameters plus any local assigned `&Provider{...}` or the result of
	// another same-file assembly helper). foundAssembly guards against a total
	// parse/structure failure: at least one reachable function must actually build
	// or receive a *Provider.
	visited := map[*ast.FuncDecl]bool{}
	foundAssembly := false

	var walk func(fn *ast.FuncDecl)
	walk = func(fn *ast.FuncDecl) {
		if fn == nil || fn.Body == nil || visited[fn] {
			return
		}

		visited[fn] = true

		bases, sawProvider := providerBaseVars(fn, funcs)
		if sawProvider {
			foundAssembly = true
		}

		scanBody(fn.Body, bases, wired)

		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}

			switch f := call.Fun.(type) {
			case *ast.Ident:
				walk(funcs[f.Name])
			case *ast.SelectorExpr:
				if x, ok := f.X.(*ast.Ident); ok && bases[x.Name] {
					walk(methods[f.Sel.Name])
				}
			}

			return true
		})
	}

	walk(newFn)

	if !foundAssembly {
		t.Fatalf("%s: no `&Provider{...}` assembly reachable from New()", path)
	}

	return wired
}

// providerBaseVars returns the local identifiers in fn that name a *Provider
// being assembled — its parameters plus any local assigned `&Provider{...}` or
// the result of another same-file function (e.g. `p := newProviderMocks(o, g)`)
// — and whether fn itself builds or takes a *Provider. scanBody uses the names
// as the accepted receivers for `<base>.<Field>.Set<X>()` wiring calls.
func providerBaseVars(fn *ast.FuncDecl, funcs map[string]*ast.FuncDecl) (bases map[string]bool, sawProvider bool) {
	bases = map[string]bool{}

	if fn.Recv != nil {
		for _, r := range fn.Recv.List {
			for _, nm := range r.Names {
				bases[nm.Name] = true
				sawProvider = true
			}
		}
	}

	if fn.Type.Params != nil {
		for _, p := range fn.Type.Params.List {
			for _, nm := range p.Names {
				bases[nm.Name] = true
			}

			if isProviderPtr(p.Type) {
				sawProvider = true
			}
		}
	}

	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if lit, ok := n.(*ast.CompositeLit); ok {
			if id, ok := lit.Type.(*ast.Ident); ok && id.Name == "Provider" {
				sawProvider = true
			}
		}

		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
			return true
		}

		lhs, ok := as.Lhs[0].(*ast.Ident)
		if !ok {
			return true
		}

		if providerRHS(as.Rhs[0], funcs) {
			bases[lhs.Name] = true
			sawProvider = true
		}

		return true
	})

	return bases, sawProvider
}

// providerRHS reports whether an assignment's right-hand side yields a *Provider
// this file assembles: a `&Provider{...}` literal or a call to another top-level
// function in the same file (e.g. newProviderMocks).
func providerRHS(rhs ast.Expr, funcs map[string]*ast.FuncDecl) bool {
	switch e := rhs.(type) {
	case *ast.UnaryExpr:
		if e.Op != token.AND {
			return false
		}

		cl, ok := e.X.(*ast.CompositeLit)
		if !ok {
			return false
		}

		id, ok := cl.Type.(*ast.Ident)

		return ok && id.Name == "Provider"
	case *ast.CallExpr:
		id, ok := e.Fun.(*ast.Ident)
		if !ok {
			return false
		}

		_, isHelper := funcs[id.Name]

		return isHelper
	default:
		return false
	}
}

// isProviderPtr reports whether a parameter type is *Provider.
func isProviderPtr(t ast.Expr) bool {
	star, ok := t.(*ast.StarExpr)
	if !ok {
		return false
	}

	id, ok := star.X.(*ast.Ident)

	return ok && id.Name == "Provider"
}

// scanBody records every `<base>.<Field>.Set<Method>()` wiring call in body
// whose base identifier is one of the accepted provider variable names. It
// also follows local aliases of provider fields, the shapes OCI's factory
// uses: `c, ok := p.Compute.(*Mock)` then `c.SetNetworking(...)`, and a range
// over `[]any{p.A, p.B}` whose value is asserted to an interface and called.
func scanBody(body *ast.BlockStmt, bases map[string]bool, wired map[fieldMethod]bool) {
	aliases := map[string][]string{}

	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if id, ok := n.Lhs[0].(*ast.Ident); ok && len(n.Rhs) == 1 {
				if fields := aliasFields(n.Rhs[0], bases, aliases); len(fields) > 0 {
					aliases[id.Name] = fields
				}
			}
		case *ast.RangeStmt:
			id, ok := n.Value.(*ast.Ident)
			lit, isLit := n.X.(*ast.CompositeLit)

			if ok && isLit {
				var fields []string
				for _, e := range lit.Elts {
					fields = append(fields, aliasFields(e, bases, aliases)...)
				}

				aliases[id.Name] = fields
			}
		case *ast.CallExpr:
			recordSetCall(n, bases, aliases, wired)
		}

		return true
	})
}

func recordSetCall(call *ast.CallExpr, bases map[string]bool, aliases map[string][]string, wired map[fieldMethod]bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !strings.HasPrefix(sel.Sel.Name, "Set") {
		return
	}

	switch x := sel.X.(type) {
	case *ast.SelectorExpr:
		if base, ok := x.X.(*ast.Ident); ok && bases[base.Name] {
			wired[fieldMethod{field: x.Sel.Name, method: sel.Sel.Name}] = true
		}
	case *ast.Ident:
		for _, f := range aliases[x.Name] {
			wired[fieldMethod{field: f, method: sel.Sel.Name}] = true
		}
	}
}

// aliasFields returns the provider fields e stands for: `<base>.<Field>`, a
// type assertion of it, or a local alias.
func aliasFields(e ast.Expr, bases map[string]bool, aliases map[string][]string) []string {
	switch x := e.(type) {
	case *ast.TypeAssertExpr:
		return aliasFields(x.X, bases, aliases)
	case *ast.ParenExpr:
		return aliasFields(x.X, bases, aliases)
	case *ast.SelectorExpr:
		if base, ok := x.X.(*ast.Ident); ok && bases[base.Name] {
			return []string{x.Sel.Name}
		}
	case *ast.Ident:
		return aliases[x.Name]
	}

	return nil
}

// thisDir returns the directory containing this test file, so the New()
// source files can be located relative to it regardless of the test
// runner's working directory.
func thisDir(t *testing.T) string {
	t.Helper()

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}

	return filepath.Dir(file)
}

// checkWiringParity is the shared body of the per-provider tests: it
// reflects over every exported field of providerPtr's underlying struct,
// checks each discovered wiring-shaped Set<X> method against what newFile's
// New() actually calls, and fails on any mismatch.
func checkWiringParity(t *testing.T, providerPtr any, newFile string, exemptions []exemption) {
	t.Helper()

	wired := parseWiredSetters(t, filepath.Join(thisDir(t), newFile))

	exempt := map[fieldMethod]string{}
	for _, e := range exemptions {
		exempt[fieldMethod{field: e.field, method: e.method}] = e.reason
	}

	used := map[fieldMethod]bool{}

	v := reflect.ValueOf(providerPtr).Elem()
	pt := v.Type()

	for i := range pt.NumField() {
		sf := pt.Field(i)
		fv := v.Field(i)

		switch {
		case !sf.IsExported():
			continue
		case sf.Type.Kind() == reflect.Ptr:
		case sf.Type.Kind() == reflect.Interface && !fv.IsNil() && fv.Elem().Kind() == reflect.Ptr:
			fv = fv.Elem() // a driver interface holding the mock, as in OCI's Provider
		default:
			continue
		}

		for _, method := range exposedInjectors(fv) {
			key := fieldMethod{field: sf.Name, method: method}

			switch {
			case wired[key]:
				if _, isExempt := exempt[key]; isExempt {
					t.Errorf(
						"%s.%s.%s is wired in New() — remove the now-stale exemption for it",
						pt.Name(), sf.Name, method,
					)
				}
			case exempt[key] != "":
				used[key] = true
			default:
				t.Errorf(
					"%s exposes %s.%s but New() (%s) never calls it — either wire it "+
						"in New(), or add a commented exemption if this is deliberate",
					pt.Name(), sf.Name, method, newFile,
				)
			}
		}
	}

	for _, e := range exemptions {
		key := fieldMethod{field: e.field, method: e.method}
		if !used[key] {
			t.Errorf(
				"exemption for %s.%s is unused — the method no longer exists (or is no "+
					"longer this wiring shape), remove the stale exemption entry",
				e.field, e.method,
			)
		}
	}
}

func TestGuardWiringParityAWS(t *testing.T) {
	checkWiringParity(t, aws.New(), filepath.Join("aws", "aws.go"), awsExemptions)
}

func TestGuardWiringParityAzure(t *testing.T) {
	checkWiringParity(t, azure.New(), filepath.Join("azure", "azure.go"), azureExemptions)
}

func TestGuardWiringParityGCP(t *testing.T) {
	checkWiringParity(t, gcp.New(), filepath.Join("gcp", "gcp.go"), gcpExemptions)
}

func TestGuardWiringParityOCI(t *testing.T) {
	checkWiringParity(t, oci.New(), filepath.Join("oci", "oci.go"), ociExemptions)
}
