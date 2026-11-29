package analyze

import (
	"encoding/json"
	"errors"
	"go/types"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/tools/go/packages"
)

func analyzeApp(t *testing.T, name string) (*Manifest, error) {
	t.Helper()
	return Analyze(filepath.Join("testdata", name))
}

// route.go is the app's own package, so a constant that is near the name of a switch, such as
// SSL, Demo or Cahce, is the app's and is not taken for a typo.
func TestConstantsNearSwitchNamesAreTheAppsOwn(t *testing.T) {
	if _, err := analyzeApp(t, "ownconstants"); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
}

// OnCommand in app/hooks.go is a hook, which the program calls with the root of its command line.
func TestOnCommandHook(t *testing.T) {
	m, err := analyzeApp(t, "commands")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if want := []string{"OnCommand"}; !reflect.DeepEqual(m.Hooks, want) {
		t.Errorf("Hooks = %v, want %v", m.Hooks, want)
	}
}

// hooks.go and setup.ts live in app/, above the domains. At the root of the app they are refused
// with their new place, so an app from before the move does not lose its hooks without a word.
func TestHooksAndSetupAtTheRootAreRefused(t *testing.T) {
	_, err := analyzeApp(t, "oldplaces")
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{
		"hooks.go:1: hooks.go belongs in app/: move it to app/hooks.go",
		"setup.ts:1: setup.ts belongs in app/: move it to app/setup.ts",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}
}

// HEAD, OPTIONS and TRACE are method handlers in manifest order, OPTIONS next to a page too, and a
// route may have HEAD alone.
func TestHeadOptionsTraceHandlers(t *testing.T) {
	m, err := analyzeApp(t, "headoptions")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	got := map[string][]string{}
	for _, r := range m.Routes {
		for _, h := range r.Handlers {
			got[r.Dir] = append(got[r.Dir], h.Method)
			if h.Method != "GET" && h.Method != "POST" {
				if h.Input != "" || h.Output != "" || h.Form {
					t.Errorf("%s %s has %+v", r.Dir, h.Method, h)
				}
			}
		}
	}
	want := map[string][]string{"app/api": {"GET", "HEAD", "OPTIONS", "TRACE"}, "app/probe": {"HEAD"}, "app/page": {"POST", "OPTIONS"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("handlers %v, want %v", got, want)
	}
}

func TestValidApp(t *testing.T) {
	m, err := analyzeApp(t, "valid")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if m.Module != "example.com/valid" {
		t.Errorf("Module = %q", m.Module)
	}
	if want := []string{"OnStart", "OnRequest"}; !reflect.DeepEqual(m.Hooks, want) {
		t.Errorf("Hooks = %v, want %v", m.Hooks, want)
	}

	layouts := map[string]Layout{}
	for _, l := range m.Layouts {
		layouts[l.ID] = l
	}
	if len(layouts) != 4 {
		t.Fatalf("got %d layouts: %+v", len(m.Layouts), m.Layouts)
	}
	const project = "app/projects/projectId+"
	wantLayouts := []struct {
		id, dir, parent, path, pkg string
		tsx, load                  bool
		routes                     []string
	}{
		{"app/layout", "app", "", "/", "example.com/valid/app", true, true,
			[]string{"app/route", "app/api/health/route", "app/auth/login/route", "app/auth/register/route", "app/files/path++/route",
				project + "/route", project + "/export/route", project + "/orders/orderId+/route"}},
		{"app/auth/layout", "app/auth", "app/layout", "/auth", "example.com/valid/app/auth", true, true,
			[]string{"app/auth/login/route", "app/auth/register/route"}},
		{"app/files/layout", "app/files", "app/layout", "/files", "", true, false, []string{"app/files/path++/route"}},
		{project + "/layout", project, "app/layout", "/projects/{projectId}", "example.com/valid/" + project, true, true,
			[]string{project + "/route", project + "/export/route", project + "/orders/orderId+/route"}},
	}
	for _, w := range wantLayouts {
		l := layouts[w.id]
		if l.Dir != w.dir || l.Parent != w.parent || l.Path != w.path || l.Package != w.pkg || l.TSX != w.tsx || (l.Load != nil) != w.load {
			t.Errorf("layout %s = %+v, want %+v", w.id, l, w)
		}
		if !reflect.DeepEqual(l.Routes, w.routes) {
			t.Errorf("layout %s routes = %v, want %v", w.id, l.Routes, w.routes)
		}
	}
	if got := layouts[project+"/layout"].Load; got == nil || got.Type != "example.com/valid/"+project+".Project" ||
		len(got.Query) != 0 || got.Input != "" {
		t.Errorf("project layout Load = %+v", got)
	}
	if got := layouts["app/layout"].Load; got == nil || len(got.Query) != 0 {
		t.Errorf("root layout Load = %+v", got)
	}
	// A Layout takes its query parameters as its second parameter too.
	if got := layouts["app/auth/layout"].Load; got == nil || got.Input != "example.com/valid/app/auth.Next" || !reflect.DeepEqual(got.Query, []string{"next"}) ||
		!reflect.DeepEqual(got.Fields, []QueryField{{Name: "next", Type: "string", Kind: "string"}}) {
		t.Errorf("auth layout Load = %+v", got)
	}

	routes := map[string]Route{}
	for _, r := range m.Routes {
		routes[r.ID] = r
	}
	if len(routes) != 8 {
		t.Fatalf("got %d routes: %+v", len(m.Routes), m.Routes)
	}
	wantRoutes := []struct {
		id, dir, path    string
		page, ssr, memo  bool
		methods, layouts []string
	}{
		{"app/route", "app", "/", true, true, true, nil, []string{"app/layout"}},
		{"app/auth/login/route", "app/auth/login", "/auth/login", true, true, true, []string{"POST"}, []string{"app/layout", "app/auth/layout"}},
		{"app/auth/register/route", "app/auth/register", "/auth/register", true, true, true, nil, []string{"app/layout", "app/auth/layout"}},
		{project + "/route", project, "/projects/{projectId}", true, false, false, nil, []string{"app/layout", project + "/layout"}},
		{project + "/orders/orderId+/route", project + "/orders/orderId+", "/projects/{projectId}/orders/{orderId}", true, true, true,
			[]string{"POST", "DELETE"}, []string{"app/layout", project + "/layout"}},
		{"app/files/path++/route", "app/files/path++", "/files/{path...}", true, true, true, nil, []string{"app/layout", "app/files/layout"}},
		{"app/api/health/route", "app/api/health", "/api/health", false, true, true, []string{"GET"}, []string{"app/layout"}},
		{project + "/export/route", project + "/export", "/projects/{projectId}/export", false, true, true, []string{"GET"}, []string{"app/layout", project + "/layout"}},
	}
	for _, w := range wantRoutes {
		r := routes[w.id]
		if r.Dir != w.dir || r.Path != w.path || r.Page != w.page || r.SSR != w.ssr || r.Memo != w.memo ||
			!reflect.DeepEqual(handlerMethods(r), w.methods) || !reflect.DeepEqual(r.Layouts, w.layouts) {
			t.Errorf("route %s = %+v, want %+v", w.id, r, w)
		}
	}

	for id, r := range routes {
		want := time.Duration(0)
		if id == "app/auth/register/route" {
			want = 10 * time.Minute
		}
		if r.Cache != want {
			t.Errorf("route %s Cache = %v, want %v", id, r.Cache, want)
		}
	}

	if r := routes["app/route"]; r.Load == nil || r.Load.Type != "string" || !reflect.DeepEqual(r.Load.Query, []string{"ref"}) {
		t.Errorf("home Load = %+v", r.Load)
	}
	// The project page takes page and sort as its second parameter.
	if r := routes[project+"/route"]; r.Load == nil || r.Load.Type != "[]string" ||
		!reflect.DeepEqual(r.Load.Query, []string{"page", "sort"}) ||
		!reflect.DeepEqual(r.Load.Fields, []QueryField{{Name: "page", Type: "int", Kind: "int"}, {Name: "sort", Type: "string", Kind: "string"}}) {
		t.Errorf("project page Load = %+v", r.Load)
	}
	detail := routes[project+"/orders/orderId+/route"]
	if detail.Load == nil || detail.Load.Type != "*example.com/valid/"+project+"/orders/orderId+.Order" {
		t.Errorf("detail Load = %+v", detail.Load)
	}
	if detail.Package != "example.com/valid/"+project+"/orders/orderId+" {
		t.Errorf("detail Package = %q", detail.Package)
	}
	if r := routes["app/auth/register/route"]; r.Load != nil {
		t.Errorf("register Load = %+v, want nil", r.Load)
	}
}

// Domain code lives in the folders under app/: a package may hold a domain and a page, or only a
// domain, packages under app/ import each other in one direction, and the domains import the
// root package for the database. The analyzer takes all of it as a plain app.
func TestDomainsUnderApp(t *testing.T) {
	m, err := analyzeApp(t, "domains")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if want := []string{"OnStart"}; !reflect.DeepEqual(m.Hooks, want) {
		t.Errorf("Hooks = %v, want %v", m.Hooks, want)
	}
	const pkg = "example.com/domains/"
	const project = "app/projects/project+"
	wantRoutes := map[string]struct{ pkg, load string }{
		"app/customers/route":            {pkg + "app/customers", "[]" + pkg + "app/customers.Customer"},
		"app/projects/route":             {pkg + "app/projects", "[]" + pkg + "app/projects.Project"},
		project + "/orders/order+/route": {pkg + project + "/orders/order+", pkg + project + "/orders.Order"},
	}
	if len(m.Routes) != len(wantRoutes) {
		t.Fatalf("got %d routes: %+v", len(m.Routes), m.Routes)
	}
	for _, r := range m.Routes {
		w, ok := wantRoutes[r.ID]
		if !ok || r.Package != w.pkg || r.Load == nil || r.Load.Type != w.load {
			t.Errorf("route %s = %+v, Load %+v, want %+v", r.ID, r, r.Load, w)
		}
	}
	layouts := map[string]string{}
	for _, l := range m.Layouts {
		if l.Load != nil {
			layouts[l.ID] = l.Load.Type
		}
	}
	if want := map[string]string{"app/layout": "[]" + pkg + "app/projects.Project", project + "/layout": pkg + "app/projects.Project"}; !reflect.DeepEqual(layouts, want) {
		t.Errorf("Layout types = %v, want %v", layouts, want)
	}
}

func handlerMethods(r Route) []string {
	var methods []string
	for _, h := range r.Handlers {
		methods = append(methods, h.Method)
	}
	return methods
}

// A method handler takes an optional input after the Ctx and returns an optional result before
// the error. The input and the result are recorded with their Go types.
func TestTypedHandlers(t *testing.T) {
	m, err := analyzeApp(t, "handlers")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	const orders = "example.com/handlers/app/orders."
	const note = "example.com/handlers/app/note."
	want := map[string][]Handler{
		"app/orders/route": {
			{Method: "GET", Input: orders + "Filter", Output: "[]" + orders + "Order"},
			{Method: "POST", Input: orders + "ShipInput"},
			{Method: "PUT", Output: orders + "Order"},
			{Method: "PATCH", Input: orders + "ShipInput", Output: "*" + orders + "Order"},
			{Method: "DELETE"},
		},
		"app/note/route": {
			{Method: "POST", Input: note + "note", Output: note + "note"},
			{Method: "PUT", Input: "struct{Text string \"json:\\\"text\\\"\"}"},
		},
	}
	for _, r := range m.Routes {
		got := make([]Handler, len(r.Handlers))
		for i, h := range r.Handlers {
			if (h.Input == "") != (h.InputType == nil) || (h.Output == "") != (h.OutputType == nil) {
				t.Errorf("%s %s: types %v %v do not match %q %q", r.ID, h.Method, h.InputType, h.OutputType, h.Input, h.Output)
			}
			got[i] = Handler{Method: h.Method, Input: h.Input, Output: h.Output}
		}
		if !reflect.DeepEqual(got, want[r.ID]) {
			t.Errorf("%s handlers = %+v, want %+v", r.ID, got, want[r.ID])
		}
	}
}

// A POST, PUT or PATCH input may hold files as fields of its own. The manifest marks such a
// handler, whose input is sent as a form. In TypeScript a file is a Blob.
func TestUploadHandlers(t *testing.T) {
	m, err := analyzeApp(t, "uploads")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	routes := map[string]Route{}
	for _, r := range m.Routes {
		routes[r.ID] = r
	}
	forms := func(r Route) map[string]bool {
		out := map[string]bool{}
		for _, h := range r.Handlers {
			out[h.Method] = h.Form
		}
		return out
	}
	if got, want := forms(routes["app/photos/route"]), map[string]bool{"POST": true, "PUT": true, "PATCH": false}; !reflect.DeepEqual(got, want) {
		t.Errorf("photos forms = %v, want %v", got, want)
	}
	var inputs []types.Type
	for _, h := range routes["app/photos/route"].Handlers {
		inputs = append(inputs, h.InputType)
	}
	shapes, decls, _, err := TSShapes(inputs, TSScope{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"UploadInput", "AlbumInput", "RenameInput"}
	if !reflect.DeepEqual(shapes, want) {
		t.Errorf("input shapes =\n%q\nwant\n%q", shapes, want)
	}
	wantDecls := []string{
		"export type UploadInput = {\n  title: string\n  tags: string[]\n  photo: Blob | null\n  draft?: boolean\n}",
		"export type AlbumInput = {\n  name: string\n  photos: Blob[]\n  cover?: Blob | null\n}",
		"export type RenameInput = {\n  title: string\n}",
	}
	if !reflect.DeepEqual(decls, wantDecls) {
		t.Errorf("input decls =\n%q\nwant\n%q", decls, wantDecls)
	}
	// A named type whose underlying type is a file, or a slice of files, is a file too: the input
	// comes as a form, as its TypeScript type says.
	named := routes["app/named/route"]
	if got := forms(named); !reflect.DeepEqual(got, map[string]bool{"POST": true}) {
		t.Errorf("named forms = %v", got)
	}
	shapes, decls, _, err = TSShapes([]types.Type{named.Handlers[0].InputType}, TSScope{})
	if err != nil || !reflect.DeepEqual(shapes, []string{"Input"}) || !reflect.DeepEqual(decls, []string{"export type Input = {\n  title: string\n  files: Blob[]\n  cover: Blob | null\n  extras: Blob[]\n}"}) {
		t.Errorf("named input shape = %q, %q, %v", shapes, decls, err)
	}
}

// Each violation must be reported with its file and line. want lists, per expected error,
// substrings that one single error message must all contain.
func TestViolations(t *testing.T) {
	cases := []struct {
		app  string
		want [][]string
	}{
		{"duppath", [][]string{
			{"app/items/key+/route.go:1:", "app/items/id+ and app/items/key+", "parameter directories"},
			{"app/shops/shop+/a/page.tsx:1:", "app/shops/rest++ and app/shops/shop+", "parameter directories"},
		}},
		{"ongetpage", [][]string{{"app/page/route.go:7:", "GET", "page.tsx"}}},
		{"apiload", [][]string{{"app/api/route.go:7:", "Load", "page.tsx"}}},
		{"badhandler", [][]string{
			{"app/api/route.go:15:", "Validate", "func() error", "func(c *tifa.Ctx) error"},
			{"app/api/route.go:19:", "GET input", "Nested.Inner", "query string"},
			{"app/api/route.go:21:", "POST input", "*example.com/badhandler/app/api.Tagged", "struct"},
			{"app/api/route.go:23:", "PUT input", "Tagged.Name", "form tag", "app/api/route.go:10"},
			{"app/api/route.go:27:", "DELETE input", "Embeds.Tagged", "embedded"},
			{"app/api/route.go:27:", "DELETE input", "Embeds.Tagged.Name", "form tag"},
			{"app/bindform/route.go:16:", "c.Bind", "in.Filter.Tag", "form tag", "json"},
			{"app/bindform/route.go:23:", "c.BindQuery", "q.Tag", "form tag", "json"},
			{"app/more/route.go:15:", "GET input", ".Data", "query string"},
			{"app/more/route.go:17:", "POST input", "Iface.V", "interface"},
			{"app/more/route.go:19:", "PUT result", "chan"},
			{"app/more/route.go:21:", "PATCH input", "Deep.Inner.N", "form tag"},
			{"app/more/route.go:23:", "DELETE must have one of the signatures"},
			{"app/text/route.go:58:", "POST input", "Input.ID", "UnmarshalText"},
			{"app/text/route.go:58:", "POST input", "Input.Codes[]", "UnmarshalText", "not string"},
			{"app/text/route.go:58:", "POST input", "Input.Raw", "UnmarshalJSON"},
			{"app/text/route.go:58:", "POST input", "Input.ByID[key]", "UnmarshalText"},
			{"app/text/route.go:58:", "POST input", "Input.ByDur", "time.Duration"},
			{"app/text/route.go:98:", "GET input", "text.Word", "MarshalText", "query string"},
			// A field whose own type, a slice too, or whose element reads or writes itself as text.
			{"app/textquery/route.go:35:", "GET input", "Query.Tags", "MarshalText", "UnmarshalText", "query string"},
			{"app/textquery/route.go:35:", "GET input", "Query.IDs", "MarshalText", "UnmarshalText", "query string"},
			{"app/textquery/route.go:35:", "GET input", "Query.Levels", "MarshalText", "UnmarshalText", "query string"},
			{"app/textquery/route.go:37:", "DELETE input", "Query.Tags", "MarshalText", "UnmarshalText"},
			{"app/textquery/route.go:37:", "DELETE input", "Query.IDs", "MarshalText", "UnmarshalText"},
			{"app/textquery/route.go:37:", "DELETE input", "Query.Levels", "MarshalText", "UnmarshalText"},
			{"app/textquery/route.go:44:", "POST input", "Upload.Tags", "MarshalText", "UnmarshalText", "form", "does not call"},
		}},
		{"badvalidate", [][]string{
			{"app/api/route.go:7:", "Validate", "func() error", "func(c *tifa.Ctx) error", "POST"},
			{"app/api/route.go:11:", "Validate", "func() error", "func(c *tifa.Ctx) error", "PUT"},
			{"app/api/route.go:15:", "Validate", "func() error", "func(c *tifa.Ctx) error", "PATCH"},
			{"app/api/route.go:20:", "c.SetHeader", "Validate"},
			{"app/api/route.go:21:", "c.JSON", "Validate"},
			{"app/api/route.go:28:", "c.Bind", "Validate"},
			{"app/api/route.go:31:", "c.Writer", "Validate"},
			{"app/api/route.go:32:", "c.SetReadTimeout", "Validate"},
			{"app/helper/route.go:11:", "c.SetCookie", "Validate"},
		}},
		{"badupload", [][]string{
			{"app/get/route.go:13:", "GET input", "Input.File", "request body", "POST, PUT or PATCH"},
			{"app/get/route.go:15:", "DELETE input", "Input.File", "request body", "POST, PUT or PATCH"},
			{"app/nested/route.go:25:", "POST input", "Deep.Inner.File", "field of the input itself"},
			{"app/nested/route.go:27:", "PUT input", "Value.File", "*multipart.FileHeader"},
			{"app/nested/route.go:29:", "PATCH input", "Mapped.Files", "field of the input itself"},
			{"app/mixed/route.go:18:", "POST input", "Mixed.Meta", "holds a file", "strings, numbers, bools"},
			{"app/texted/route.go:19:", "POST input", "Input.Files", "MarshalText", "UnmarshalText", "file"},
			{"app/result/route.go:13:", "Load result", "Data.File", "multipart.FileHeader", "input"},
			{"app/result/route.go:15:", "POST result", "multipart.FileHeader", "input"},
		}},
		{"dirnames", [][]string{
			{"app/a%b/page.tsx:1:", `"%"`},
			{"app/1x+/page.tsx:1:", "parameter name"},
			{"app/rest++/more/page.tsx:1:", "rest of the path"},
			{"app/id+/x/id+/page.tsx:1:", "twice"},
			{"app/x~1/page.tsx:1:", "x~1"},
		}},
		{"foreignfolders", [][]string{
			{"app/$id/page.tsx:1:", "Remix or React Router", "id+", ". See docs/pages-and-data/routing.md#urls-come-from-folders"},
			{"app/(marketing)/page.tsx:1:", "route group of Next.js", "there are no route groups"},
			{"app/[...slug]/page.tsx:1:", "catch-all route of Next.js", "slug++"},
			{"app/@modal/page.tsx:1:", "parallel route slot of Next.js"},
			{"app/[id]/page.tsx:1:", "dynamic route of Next.js and SvelteKit", "id+"},
		}},
		{"layoutparam", [][]string{{"app/projects/route.go:8:", `"projectId"`, `"/projects"`}}},
		{"layoutpath", [][]string{
			{"app/shop/route.go:7:", "c.Path", "Layout", "stale", "useRouterState({ select: (s) => s.location.pathname })", "layouts.md#breadcrumbs-and-the-current-page"},
			{"app/shop/route.go:10:", "c.Path", "Layout", "stale", "useRouterState"},
		}},
		{"usenonancestor", [][]string{
			{"app/shop/route.go:11:", "admin.Layout", "does not wrap"},
			{"app/shop/route.go:19:", "tifa.Use(c, Layout)", "its own result"},
		}},
		{"useclosure", [][]string{
			{"app/page/route.go:12:", "package-level function", "closure"},
			{"app/page/route.go:13:", "package-level function", "method"},
		}},
		{"badhook", [][]string{
			{"app/hooks.go:", "OnRequest must have the signature func(c *tifa.Ctx, next func(*tifa.Ctx) error) error"},
			{"app/hooks.go:", "OnCommand must have the signature func(root *cobra.Command)"},
		}},
		{"badtype", [][]string{
			{"app/page/route.go:56:", "Data.Updates", "chan int"},
			{"app/page/route.go:56:", "Data.ByScore", "map[float64]string"},
			{"app/page/route.go:56:", "Data.Items[].Extra", "any"},
			{"app/page/route.go:56:", "Data.Raw", "json.RawMessage", "MarshalJSON"},
			{"app/page/route.go:56:", "Data.Bytes[]", "MarshalJSON"},
			{"app/page/route.go:56:", "Data.Ptrs[]", "MarshalJSON"},
			{"app/page/route.go:56:", "Data.Text", "interface"},
			{"app/page/route.go:56:", "Data.Bad", "bad'name"},
			{"app/page/route.go:56:", "Data.Append", "AppendText"},
			{"app/page/route.go:56:", "Data.Stream", "MarshalJSONTo"},
		}},
		{"htmlbad", [][]string{
			{"app/page/route.go:9:", "Data.ByHTML", "tifa.HTML", "map key"},
			{"app/api/route.go:9:", "POST input", "Input.Body", "tifa.HTML", "sanitize"},
			{"app/bare/route.go:5:", "Load result", "tifa.HTML", "struct field"},
			{"app/named/route.go:7:", "Load result", "tifa.HTML", "struct field"},
			{"app/ptr/route.go:5:", "Layout result", "tifa.HTML", "struct field"},
		}},
		{"badshape", [][]string{
			{"app/page/route.go:120:", "Data.Both", "MarshalJSONTo"},
			{"app/page/route.go:120:", "Data.Bytes[]", "AppendText"},
			{"app/page/route.go:120:", "Data.Embed", `"embed"`},
			{"app/page/route.go:120:", "Data.Hex", `"format:hex"`},
			{"app/page/route.go:120:", "Data.Oops", `"string:oops"`},
			{"app/page/route.go:120:", "Data.Unknown", `"inline"`},
			{"app/page/route.go:120:", "Data.Comma", `""`},
			{"app/page/route.go:120:", "Data.Twice", "twice"},
			{"app/page/route.go:120:", "Data.Named", "string option"},
			{"app/page/route.go:120:", "Data.ByText", "interface"},
			{"app/page/route.go:120:", "Data.Wrong", "MarshalJSONTo", "rename"},
			{"app/page/route.go:120:", "Data.Shadow", "MarshalText", "signature"},
			{"app/page/route.go:120:", "Data.Prom", "MarshalText", "embedded"},
			{"app/page/route.go:120:", "Data.App", "AppendJSON"},
			{"app/page/route.go:120:", "Data.Stamp", "MarshalJSON"},
			{"app/page/route.go:120:", "Data.Num", "string option"},
			{"app/page/route.go:120:", "Data.ByPtr", "pointer"},
			{"app/page/route.go:120:", "Data.secret", "unexported embedded"},
			{"app/page/route.go:120:", "Data.Dur", "time.Duration"},
			{"app/page/route.go:120:", "Data.Flag", "string option"},
			{"app/page/route.go:120:", "Data.Text", "string option"},
			{"app/page/route.go:120:", "Data.Dup2", "Dup1", "share the JSON name"},
			{"app/page/route.go:120:", "Data.tagged", "unexported field", "json tag"},
			{"app/page/route.go:120:", "Data.Locked", "none json v2 can write"},
			{"app/page/route.go:120:", "Data.Wrap.Status", "not a struct"},
			{"app/page/route.go:120:", "Data.Reads.Parsed", "UnmarshalText", "embedded struct"},
			{"app/page/route.go:120:", "Data.Opts.Extra", "tag options"},
			{"app/page/route.go:120:", "Data.ByDur", "time.Duration"},
		}},
		{"badpath", [][]string{
			{"app/a/b+/route.go:1:", `"/a/{b}"`, `"/{a}/b"`, "conflicts"},
			{"app/a/b+/c/route.go:1:", `"/a/{b}/c"`, `"/{a}/b/c"`, "conflicts"},
			{"app/d/b/z+/route.go:1:", `"/d/b/{z}"`, `"/{a}/b/c"`, "conflicts"},
			{"app/d/q+/rest++/route.go:1:", `"/d/{q}/{rest...}"`, `"/d/{q}"`, `"/{a}/b"`, "conflicts"},
			{"app/d/q+/rest++/route.go:1:", `"/d/{q}/{rest...}" conflicts`, `"/{a}/b/c"`},
			// app/declared has const Path = "/declared": the app's own constant, no error.
		}},
		// A name the build can see is checked against the path, one it cannot is read when the page runs.
		{"paramname", [][]string{
			{"app/items/key+/route.go:11:", `"id"`, `"/items/{key}"`},
			// The same check in a method handler and in a function of the module it passes the Ctx to.
			{"app/items/key+/route.go:20:", `"other"`, `"/items/{key}"`},
		}},
		// The framework writes the answer of a page, so Load, Layout and the functions they call do not.
		{"loadwrite", [][]string{
			{"app/route.go:5:", "c.NoContent", "writes the response", "Layout"},
			{"app/page/route.go:10:", "c.JSON", "writes the response", "Load"},
			{"out/out.go:5:", "c.Text", "writes the response"},
		}},
		// c.Query in Load, Layout and the functions they call is refused, also through a struct that embeds the Ctx.
		{"embeddedctx", [][]string{{"app/page/route.go:10:", "c.Query", "second parameter", "func Load(c *tifa.Ctx, q Filter)"}}},
		// The walk follows the Ctx as an argument and as the receiver of a method, a struct that embeds it
		// included, and each call it reaches is refused as a read of the query string.
		{"ctxallowed", [][]string{
			{"app/page/route.go:16:", "c.Query", "second parameter"},
			{"app/page/route.go:17:", "c.Query", "second parameter"},
			{"app/page/route.go:21:", "c.Query", "second parameter"},
			{"db/db.go:16:", "c.Query", "second parameter"},
			{"db/db.go:18:", "c.Query", "second parameter"},
			{"db/db.go:20:", "c.Query", "second parameter"},
			{"db/db.go:22:", "c.Query", "second parameter"},
		}},
		// Helpers that receive the Ctx are followed, across packages, through two levels, through a struct
		// embedding the Ctx and through recursion, and a read of the query string in any of them is refused.
		// A Layout gets the same words with its own signature in the example.
		// An app whose module path starts with the path of Tifa is read like any other.
		{"ownprefix", [][]string{{"filters/filters.go:6:", "c.Query", "second parameter"}}},
		{"queryinload", [][]string{
			{"app/route.go:10:", "c.QueryValues", "func Layout(c *tifa.Ctx, q Filter)"},
			{"db/db.go:8:", "c.Query", "func Load(c *tifa.Ctx, q Filter)"},
			{"db/db.go:10:", "c.Query"},
			{"db/db.go:13:", "c.QueryValues"},
			{"db/db.go:18:", "c.Query"},
			{"db/db.go:26:", "c.Query"},
		}},
		{"badquery", [][]string{
			{"app/pointer/route.go:7:", "second parameter of Load", "must be a struct", "pointer"},
			{"app/notstruct/route.go:5:", "second parameter of Load", "must be a struct"},
			{"app/three/route.go:7:", "Load must have one of the signatures", "func(c *tifa.Ctx) (T, error)", "func(c *tifa.Ctx, q Filter) (T, error)"},
			{"app/three/route.go:9:", "Layout must have one of the signatures", "func(c *tifa.Ctx, q Filter) (T, error)"},
			{"app/embedded/route.go:14:", "Load query", "Filter.Paging", "embedded"},
			{"app/badtype/route.go:16:", "Layout query", "Filter.Since", "MarshalText", "UnmarshalText"},
			{"app/badtype/route.go:16:", "Layout query", "Filter.Tags", "map[string]string"},
			{"app/badtype/route.go:16:", "Layout query", "Filter.Raw", "[]byte"},
			{"app/badtype/route.go:16:", "Layout query", "Filter.Ptr", "*int"},
			{"app/file/route.go:13:", "Load query", "Filter.Photo", "is a file", "request body"},
			{"app/validated/route.go:20:", "c.Path", "stale in a Layout"},
			{"app/oddvalidate/route.go:9:", "Validate must have the signature", "the query parameters before Load runs"},
			{"app/float32/route.go:14:", "Load query", "Filter.Price", "float32", "Declare it float64"},
			{"app/float32/route.go:14:", "Load query", "Filter.Prices", "[]float32", "Declare it float64"},
			{"app/float32/route.go:14:", "Load query", "Filter.Weight", "a float32", "Declare it float64"},
		}},
		// A name that a Layout and a page below it share has one type, and the two places are named.
		{"querytypes", [][]string{
			{"app/list/route.go:10:", `"page"`, "type string here", "int at app/list/route.go:6"},
			{"app/list/route.go:10:", `"page"`, "type string here", "int at app/route.go:6"},
		}},
		// tifa.Use takes a Layout function with no query parameters. The type checker says so in its own
		// words, and the build adds what to do.
		{"uselayoutquery", [][]string{{"app/page/route.go:9:", "tifa.Use", "second parameter", "cannot be passed to tifa.Use"}}},
		{"bindquery", [][]string{
			{"app/list/route.go:12:", "c.BindQuery", "second parameter", "func Load(c *tifa.Ctx, q Filter)"},
			{"filter/filter.go:12:", "c.BindQuery"},
			{"app/list/route.go:20:", "c.Bind", "request body", "second parameter"},
		}},
		{"reservedquery", [][]string{
			{"app/list/route.go:12:", `"_tifa"`, "reserved", "Load query"},
			{"app/dup/route.go:12:", `"q"`, "Page and Sort", "one field"},
		}},
		// Where the walk cannot see which function runs (an interface method, a function value, a
		// function outside the module) it stops without a word. A go statement is followed like any call.
		{"nofollow", [][]string{
			{"app/page/route.go:20:", "c.Query", "second parameter"},
			{"app/page/route.go:28:", "c.Query", "second parameter"},
			{"helpers/helpers.go:34:", "app/other does not wrap app/page"},
		}},
		{"typeerror", [][]string{
			{"app/page/route.go:5:17:", "cannot use"},
			{"app/dup/b+/route.go:1:", "app/dup/a+ and app/dup/b+", "parameter directories"},
			{"app/getpage/route.go:7:", "GET"},
		}},
		{"badoutside", [][]string{{"bad/bad.go:3:15:", "cannot use"}}},
		{"bridge", [][]string{{"app/bad/route.go:5:17:", "cannot use"}}},
		{"layoutnopage", [][]string{
			{"app/settings/layout.tsx:1:", `"/settings"`, "app/user+", "no page"},
		}},
		{"rolefiles", [][]string{
			// layout.go is an ordinary file now: every name of route.go is refused there, Layout included.
			{"app/layout.go:5:", "Layout is read from route.go only", "layout.go"},
			{"app/layout.go:7:", "Load is read from route.go only", "layout.go"},
			{"app/layout.go:9:", "POST is read from route.go only", "layout.go"},
			{"app/layout.go:11:", "SSR is read from route.go only", "layout.go"},
			{"app/layout.go:13:", "Memo is read from route.go only", "layout.go"},
			{"app/mixed/extra.go:3:", "Memo is read from route.go only", "extra.go"},
		}},
		{"replacebad", [][]string{
			{"app/layout_.tsx:1:", "layout_.tsx drops the layouts above it", "app/ has none", "rename it to layout.tsx"},
			{"app/both/layout_.tsx:1:", "layout.tsx and layout_.tsx are both in app/both", "keep layout.tsx"},
			{"app/shop/alone/route.go:8:", "tifa.Use(c, shop.Layout)", "app/shop/alone/layout_.tsx drops the layout of app/shop", "does not run for app/shop/alone", "rename"},
			{"app/shop/alone/deep/route.go:13:", "tifa.Use(c, app.Layout)", "app/shop/alone/layout_.tsx drops the layout of app,", "does not run for app/shop/alone/deep"},
			{"app/shell/layout.tsx:1:", "every page below this layout is below app/shell/inner/layout_.tsx"},
		}},
		{"sessionmismatch", [][]string{
			{"app/page/route.go:10:", "tifa.Session[page.B]", "app/page/route.go:16", "tifa.SetSession[page.A]", "one session type"},
		}},
		{"sessiongeneric", [][]string{
			{"app/page/route.go:7:", "tifa.Session", "type parameter", "generic"},
		}},
		{"sessionmissing", [][]string{
			{"app/page/route.go:8:", "tifa.Session", "no call of tifa.SetSession"},
		}},
		{"sessionbadtype", [][]string{
			{"app/page/route.go:12:", "session", "A.Ch", "chan"},
		}},
		{"sessionnotstruct", [][]string{
			{"app/page/route.go:7:", "session type int", "struct"},
		}},
		{"sessionexposedargs", [][]string{
			{"app/page/route.go:11:", "Exposed", "func() M"},
		}},
		{"sessionexposedmulti", [][]string{
			{"app/page/route.go:11:", "Exposed", "func() M"},
		}},
		{"sessionexposediface", [][]string{
			{"app/page/route.go:11:", "Exposed result", "interface"},
		}},
		{"sessionexposedchan", [][]string{
			{"app/page/route.go:12:", "Exposed result", "Public.Ch", "chan"},
		}},
		{"sessionload", [][]string{
			{"app/route.go:5:", "tifa.ClearSession", "Layout", "OnRequest"},
			{"app/page/route.go:12:", "tifa.SetSession", "Load", "method handler"},
			{"internal/auth/auth.go:5:", "tifa.ClearSession", "Load"},
		}},
		{"sessionliveclosure", [][]string{
			{"app/page/route.go:8:", "tifa.ClearSession", "Load"},
		}},
		{"sessionhidden", [][]string{
			{"app/page/route.go:8:", "tifa.SetSession", "type parameter"},
		}},
		{"cachevalue", [][]string{
			{"app/untyped/route.go:3:", "Cache must be true, false or a time.Duration constant"},
			{"app/short/route.go:5:", "Cache must be at least one second"},
			{"app/variable/route.go:5:", "Cache must be true, false or a time.Duration constant"},
			{"app/api/route.go:9:", "Cache is not allowed without page.tsx"},
		}},
		// Reported only in code that runs for pages with Cache alone: not in the root Layout, which wraps
		// pages without it too, nor in auth.Lang, which a page without Cache calls too.
		{"cacheidentity", [][]string{
			{"app/blog/route.go:13:", "c.Cookie is always empty here", "every page below app/blog has Cache", "Remove Cache"},
			{"app/news/route.go:15:", "tifa.Session is always empty here", "app/news has Cache"},
			{"internal/auth/auth.go:6:", "c.Cookie is always empty here", "app/feed has Cache"},
			{"app/flag/route.go:12:", "tifa.Session is always empty here", "app/flag has Cache"},
		}},
		{"memovalue", [][]string{
			// app/page has const Memo = true, which is the default and is taken as it is.
			{"app/other/route.go:3:", "Memo must be a bool constant"},
		}},
		// A method in another case is not a handler. One the module calls is a helper, and one without
		// a Ctx is the app's own: api.Options is called from app/page, and page.Trace takes a string.
		// HEAD, OPTIONS and TRACE take only the Ctx, and a page has no HEAD of its own. CONNECT is not
		// a method of a route in any case: it goes to tifa.SetHTTPHandler.
		{"methodnames", [][]string{
			{"app/api/route.go:13:", "Connect is not a method handler: CONNECT works on the connection, not on a route", "tifa.SetHTTPHandler", "handlers.md#connect"},
			{"app/api/route.go:15:", "Post is not a method handler", "POST"},
			{"app/api/route.go:17:", "patch is not a method handler", "PATCH"},
			{"app/api/route.go:19:", "Head is not a method handler", "HEAD"},
			{"app/page/route.go:26:", "Delete is not a method handler", "DELETE"},
			{"app/page/route.go:28:", "HEAD is not allowed next to page.tsx"},
			{"app/badsig/route.go:9:", "HEAD must have the signature func(c *tifa.Ctx) error"},
			{"app/badsig/route.go:11:", "OPTIONS must have the signature func(c *tifa.Ctx) error"},
			{"app/badsig/route.go:13:", "CONNECT is not a method handler: CONNECT works on the connection, not on a route", "tifa.SetHTTPHandler"},
			{"app/badsig/route.go:15:", "TRACE must have the signature func(c *tifa.Ctx) error"},
		}},
		{"casednames", [][]string{
			{"app/page/route.go:3:", "cache", "capital letter", "Memo = false"},
			{"app/page/route.go:5:", "memo", "capital letter", "Memo = false"},
			{"app/other/route.go:3:", "ssr", "capital letter", "SSR"},
			// helper.go has const cache = "redis", a string in another file: no error.
		}},
		{"structure", [][]string{
			// app/empty has const Path = "/empty", the app's own constant too.
			{"app/empty/route.go:7:", "Load is not allowed without page.tsx"},
			{"app/empty/route.go:1:", "no pages"},
			{"app/api/route.go:7:", "SSR is not allowed without page.tsx"},
			{"app/api/route.go:9:", "Memo is not allowed without page.tsx"},
			{"app/both/route.go:9:", "Layout", "func(c *tifa.Ctx) (T, error)"},
			{"app/_hidden/route.go:1:", "app/_hidden", "rename"},
			{"app/testdata/x/layout.tsx:1:", "app/testdata", "rename"},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.app, func(t *testing.T) {
			m, err := analyzeApp(t, tc.app)
			if err == nil {
				t.Fatalf("Analyze succeeded with manifest %+v", m)
			}
			var errs Errors
			if !errors.As(err, &errs) {
				t.Fatalf("error %T is not Errors: %v", err, err)
			}
			if len(errs) != len(tc.want) {
				t.Errorf("got %d errors, want %d:\n%v", len(errs), len(tc.want), err)
			}
			for _, parts := range tc.want {
				if !containsError(errs, parts) {
					t.Errorf("no error contains all of %q in:\n%v", parts, err)
				}
			}
		})
	}
}

func containsError(errs Errors, parts []string) bool {
	for _, e := range errs {
		msg := e.Error()
		ok := true
		for _, p := range parts {
			if !strings.Contains(msg, p) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func TestAnalyzeDoesNotRunInit(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "init-ran")
	t.Setenv("TIFA_TEST_INIT_MARKER", marker)
	m, err := analyzeApp(t, "initwrite")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if len(m.Routes) != 1 || m.Routes[0].ID != "app/page/route" {
		t.Fatalf("the package with init() was not analyzed: %+v", m.Routes)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("init() ran during analysis: stat %s: %v", marker, err)
	}
}

func TestDirSegments(t *testing.T) {
	cases := []struct{ dir, want string }{
		{"app", "/"},
		{"app/about", "/about"},
		{"app/projects/project+", "/projects/{project}"},
		{"app/projects/project+/orders/order+", "/projects/{project}/orders/{order}"},
		{"app/docs/path++", "/docs/{path...}"},
		{"app/v1.2/a-b_c~d", "/v1.2/a-b_c~d"},
		// Parameter names follow ServeMux: any Go identifier, keywords included.
		{"app/kinds/type+/range++", "/kinds/{type}/{range...}"},
	}
	for _, tc := range cases {
		segs, err := dirSegments(tc.dir)
		if err != nil {
			t.Errorf("dirSegments(%q): %v", tc.dir, err)
			continue
		}
		if got := formatPath(segs); got != tc.want {
			t.Errorf("dirSegments(%q) = %q, want %q", tc.dir, got, tc.want)
		}
	}
	bad := []struct{ dir, want string }{
		{"app/a+b", `"+"`},
		{"app/c++x", `"+"`},
		{"app/1a+", "parameter name"},
		{"app/a-b+", "parameter name"},
		{"app/+", "parameter name"},
		{"app/++", "parameter name"},
		{"app/x+++", "parameter name"},
		{"app/rest++/more", "rest of the path"},
		{"app/id+/x/id+", "twice"},
		{"app/caf\u00e9", "letters"},
		{"app/a b", `" "`},
		{"app/%61", `"%"`},
		{"app/{x}", `"{"`},
		{"app/$x", "name the folder x+"},
		{"app/$", `"$"`},
	}
	for _, tc := range bad {
		if _, err := dirSegments(tc.dir); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("dirSegments(%q) = %v, want an error containing %s", tc.dir, err, tc.want)
		}
	}
}

// net/http reads GODEBUG=httpmuxgo121 once at startup, so the check runs the badpath case in a
// child test process started with the old ServeMux semantics. The verdict must not change.
func TestConflictsIgnoreGODEBUG(t *testing.T) {
	if os.Getenv("GODEBUG") == "httpmuxgo121=1" {
		t.Skip("already the child process")
	}
	cmd := exec.Command(os.Args[0], "-test.run", "^TestViolations$/^badpath$", "-test.count=1")
	cmd.Env = append(os.Environ(), "GODEBUG=httpmuxgo121=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("badpath under httpmuxgo121=1: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "PASS") {
		t.Fatalf("child ran no test:\n%s", out)
	}
}

// comparePaths reimplements the ServeMux comparison. Under the default GODEBUG the real ServeMux
// is the reference: it panics on registering exactly the pairs related as equivalent or overlaps.
func TestConflictsMatchServeMux(t *testing.T) {
	if os.Getenv("GODEBUG") == "httpmuxgo121=1" {
		t.Skip("the reference ServeMux runs the old semantics")
	}
	paths := []string{
		"/", "/a", "/b", "/{x}", "/{x...}", "/a/b", "/a/{y}", "/{y}/b", "/a/{y...}", "/{x}/{y}",
		"/a/{x}/c", "/{y}/b/c", "/d/b/{z}", "/a/b/{z...}", "/{x}/b/{z...}", "/files/{p...}", "/files/x",
		// ServeMux unescapes literal segments before comparing them.
		"/%61", "/%2F", "/%2f/{x}", "/{x}/a", "/a%2Fb", "/%zz",
	}
	for i, p1 := range paths {
		for _, p2 := range paths[i+1:] {
			s1, err1 := parsePath(p1)
			s2, err2 := parsePath(p2)
			if err1 != nil || err2 != nil {
				t.Fatalf("parsePath: %v %v", err1, err2)
			}
			want := !muxAccepts(p1, p2)
			rel := comparePaths(muxSegments(s1), muxSegments(s2))
			if got := rel == equivalent || rel == overlaps; got != want {
				t.Errorf("conflicts(%q, %q) = %t, ServeMux says %t", p1, p2, got, want)
			}
		}
	}
}

func muxAccepts(paths ...string) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	mux := http.NewServeMux()
	for _, p := range paths {
		if p == "/" {
			p = "/{$}"
		}
		mux.Handle(p, http.NotFoundHandler())
	}
	return true
}

// The TypeScript form follows what json v2 writes, field selection and method sets included.
func TestLoadResultShape(t *testing.T) {
	m, err := analyzeApp(t, "jsonshape")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	got, problems := tsType(m.Routes[0].Load.Result)
	if len(problems) > 0 {
		t.Fatalf("problems: %+v", problems)
	}
	want := "{ id: string; note?: string; Label?: string; Kind: number; \"dash-name\": number; quoted: string | null; count: string; " +
		"bytes4: string; bytes0: string; octets: number[]; opt?: boolean | null; byNum: Record<string, string>; " +
		"byCode: Record<string, number>; byLevel: Record<string, number>; byKey: Record<string, number>; byPtr: Record<string, boolean>; " +
		"level: string; num: number; numP: number | null; raw: string; list: number[]; grid: boolean[]; empty: []; none: []; " +
		"when: string; tree: { name: string; kids: (Node | null)[] } | null; " +
		"pt: string | null; ptv: string; pts: (string | null)[]; st: string; byStatus: Record<string, number>; " +
		"tags: string[]; o1?: number; o2?: number; gone?: {} }"
	if got != want {
		t.Errorf("tsType =\n%s\nwant\n%s", got, want)
	}
}

// tifa.HTML is the type HTML of tifa/client wherever JSON writes it, and the manifest marks the
// Loads whose JSON may hold one, which a page carries with markers.
func TestHTMLInLoadResults(t *testing.T) {
	m, err := analyzeApp(t, "htmltype")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	loads := map[string]*Load{}
	for _, l := range m.Layouts {
		loads[l.ID] = l.Load
	}
	for _, r := range m.Routes {
		loads[r.ID] = r.Load
	}
	for id, want := range map[string]bool{"app/layout": false, "app/post/route": true, "app/none/route": false} {
		if got := loads[id].HTML; got != want {
			t.Errorf("%s: HTML = %v, want %v", id, got, want)
		}
	}
	got, _ := tsType(loads["app/post/route"].Result)
	if want := "{ summary: HTML; title: string; body: HTML; parts: (HTML | null)[]; byLang: Record<string, HTML> }"; got != want {
		t.Errorf("tsType =\n%s\nwant\n%s", got, want)
	}
	shapes, decls, html, err := TSShapes([]types.Type{loads["app/none/route"].Result}, TSScope{})
	if err != nil || html || shapes[0] != "Plain" || len(decls) != 1 || decls[0] != "export type Plain = {\n  title: string\n  empty: []\n}" {
		t.Errorf("TSShapes of none = %q %q, html %v, %v", shapes, decls, html, err)
	}
	var api Route
	for _, r := range m.Routes {
		if r.ID == "app/api/route" {
			api = r
		}
	}
	if len(api.Handlers) != 1 {
		t.Fatalf("api handlers: %+v", api.Handlers)
	}
	if _, _, html, err := TSShapes([]types.Type{api.Handlers[0].OutputType}, TSScope{}); err != nil || !html {
		t.Errorf("POST result: html %v, %v", html, err)
	}
}

// go.mod says go 1.26.0 while the framework needs 1.27. go list then fails for the whole module
// and packages.Load returns no packages without an error. Analyze must surface the go command's
// message instead of blaming route.go.
func TestGoListFailureIsReported(t *testing.T) {
	_, err := analyzeApp(t, "stalegomod")
	var errs Errors
	if err == nil || errors.As(err, &errs) {
		t.Fatalf("want the go command's error, got %v", err)
	}
	if !strings.Contains(err.Error(), "go mod tidy") {
		t.Errorf("error lacks the go command's advice: %v", err)
	}
}

// The matcher must reject documents that do not fit, or the shape check proves nothing.
func TestShapeMatcherRejectsMismatches(t *testing.T) {
	shape, err := parseTS("{ a: number; b?: string | null; c: (number | null)[] | null }")
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range []string{
		`{"a":"1","c":null}`, `{"c":null}`, `{"a":1,"c":null,"d":1}`, `{"a":1,"c":["x"]}`, `{"a":1,"b":2,"c":null}`,
	} {
		var v any
		if err := json.Unmarshal([]byte(doc), &v); err != nil {
			t.Fatal(err)
		}
		if shape.match(v, "$", nil) == nil {
			t.Errorf("%s matched", doc)
		}
	}
	var ok any
	json.Unmarshal([]byte(`{"a":1,"c":[1,null]}`), &ok)
	if err := shape.match(ok, "$", nil); err != nil {
		t.Errorf("valid document rejected: %v", err)
	}
}

// An app whose pages are all TSX has no Go package. Its module path still comes from go.mod, and
// tifa build names the executable after it.
func TestModuleOfAppWithoutGoPackages(t *testing.T) {
	m, err := analyzeApp(t, "tsxonly")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if m.Module != "example.com/tsxonly" {
		t.Errorf("Module = %q", m.Module)
	}
}

// The module path is the one the go command loads: a module block is a valid way to write it,
// and -modfile in GOFLAGS replaces go.mod.
func TestModuleIsWhatTheGoCommandLoads(t *testing.T) {
	m, err := analyzeApp(t, "moduleblock")
	if err != nil || m.Module != "example.com/moduleblock" {
		t.Errorf("module block: %+v, %v", m, err)
	}
	modfile, err := filepath.Abs(filepath.Join("testdata", "altmodfile", "alternate.mod"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOFLAGS", "-mod=readonly -modfile="+modfile)
	m, err = analyzeApp(t, "altmodfile")
	if err != nil || m.Module != "example.com/effective" {
		t.Errorf("-modfile: %+v, %v", m, err)
	}
}

// A directory inside a module is not an application root, even though the go command finds the
// module above it.
func TestRootMustHoldGoMod(t *testing.T) {
	_, err := Analyze(filepath.Join("testdata", "tsxonly", "app"))
	if err == nil || !strings.Contains(err.Error(), "not the root of a module") {
		t.Fatalf("got %v", err)
	}
}

// An app that the go.work in use leaves out has its go.mod in place, so the error points at go.work.
func TestModuleLeftOutOfGoWork(t *testing.T) {
	work, err := filepath.Abs(filepath.Join("testdata", "go.work.outside"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOWORK", work)
	_, err = analyzeApp(t, "tsxonly")
	if err == nil || !strings.Contains(err.Error(), "go work use") {
		t.Fatalf("got %v", err)
	}
}

// A route.go with only Layout gives the pages below it their layout data. It is no API route:
// without a method handler or a page.tsx the directory has no route. With a method handler as
// well, the directory is an API route and has a Layout.
// A layout_.tsx shows its folder and the folders below it without the Layouts above: their
// chains start at its Layout, which has no parent, and the Layouts above neither wrap those
// routes. Layouts below it nest inside it as usual, and a deeper
// layout_.tsx cuts again.
func TestReplaceLayouts(t *testing.T) {
	m, err := analyzeApp(t, "replace")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	const lang = "app/store/lang+"
	type layoutInfo struct {
		id, parent   string
		replace, tsx bool
		routes       []string
	}
	var layouts []layoutInfo
	for _, l := range m.Layouts {
		layouts = append(layouts, layoutInfo{l.ID, l.Parent, l.Replace, l.TSX, l.Routes})
	}
	wantLayouts := []layoutInfo{
		{"app/layout", "", false, true, []string{"app/route"}},
		{lang + "/layout", "", true, true, []string{lang + "/route", lang + "/account/route", lang + "/api/route", lang + "/cart/route"}},
		{lang + "/account/layout", lang + "/layout", false, true, []string{lang + "/account/route"}},
		{lang + "/account/print/layout", "", true, true, []string{lang + "/account/print/route"}},
	}
	if !reflect.DeepEqual(layouts, wantLayouts) {
		t.Errorf("Layouts =\n%+v\nwant\n%+v", layouts, wantLayouts)
	}
	type routeInfo struct {
		id      string
		ssr     bool
		layouts []string
	}
	var routes []routeInfo
	for _, r := range m.Routes {
		routes = append(routes, routeInfo{r.ID, r.SSR, r.Layouts})
	}
	wantRoutes := []routeInfo{
		{"app/route", false, []string{"app/layout"}},
		{lang + "/route", true, []string{lang + "/layout"}},
		{lang + "/account/route", true, []string{lang + "/layout", lang + "/account/layout"}},
		{lang + "/account/print/route", true, []string{lang + "/account/print/layout"}},
		{lang + "/api/route", true, []string{lang + "/layout"}},
		{lang + "/cart/route", true, []string{lang + "/layout"}},
	}
	if !reflect.DeepEqual(routes, wantRoutes) {
		t.Errorf("Routes =\n%+v\nwant\n%+v", routes, wantRoutes)
	}
}

func TestRouteGoWithLayoutOnlyAndWithHandler(t *testing.T) {
	m, err := analyzeApp(t, "layoutonly")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	type layoutInfo struct {
		id, pkg string
		load    bool
		tsx     bool
	}
	var layouts []layoutInfo
	for _, l := range m.Layouts {
		layouts = append(layouts, layoutInfo{l.ID, l.Package, l.Load != nil, l.TSX})
	}
	wantLayouts := []layoutInfo{
		{"app/desk/layout", "example.com/layoutonly/app/desk", true, true},
		{"app/team/layout", "example.com/layoutonly/app/team", true, true},
	}
	if !reflect.DeepEqual(layouts, wantLayouts) {
		t.Errorf("Layouts = %+v, want %+v", layouts, wantLayouts)
	}
	type routeInfo struct {
		id, pkg  string
		page     bool
		handlers []string
	}
	var routes []routeInfo
	for _, r := range m.Routes {
		routes = append(routes, routeInfo{r.ID, r.Package, r.Page, handlerMethods(r)})
	}
	wantRoutes := []routeInfo{
		{"app/desk/route", "example.com/layoutonly/app/desk", false, []string{"GET"}},
		{"app/desk/inbox/route", "", true, nil},
		{"app/team/members/route", "", true, nil},
	}
	if !reflect.DeepEqual(routes, wantRoutes) {
		t.Errorf("Routes = %+v, want %+v", routes, wantRoutes)
	}
}

// The files and patterns of go:embed lines are what tifa dev watches besides the sources: a
// change to one rebuilds the program. testdata/embed embeds a folder, a folder with all:, a file
// and a glob, one of them in a package outside app/.
func TestManifestKnowsTheEmbeddedFiles(t *testing.T) {
	m, err := analyzeApp(t, "embed")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	for _, rel := range []string{
		"app/notes/posts/a.md", "app/notes/posts/b.md", "app/notes/schema.json",
		"app/notes/data/x.txt", "app/notes/raw/.keep", "app/notes/raw/_x.txt",
		"internal/mail/templates/welcome.html",
	} {
		if !m.Embedded.Has(rel) {
			t.Errorf("%s is embedded and Has says it is not", rel)
		}
	}
	// The files the go command leaves out: a name that starts with . or _ below an embedded
	// folder (all: keeps them), a file no pattern names and one outside every package.
	for _, rel := range []string{
		"app/notes/posts/_draft.md", "app/notes/posts/.hidden", "app/notes/data/z.csv",
		"app/notes/route.go", "app/notes/page.tsx", "internal/mail/mail.go", "README.md",
	} {
		if m.Embedded.Has(rel) {
			t.Errorf("%s is not embedded and Has says it is", rel)
		}
	}
	// A file that does not exist yet but the patterns would take, which tifa dev learns when it
	// is created.
	for _, rel := range []string{"app/notes/posts/new.md", "app/notes/posts/2026/c.md", "app/notes/data/w.txt", "app/notes/raw/_new.txt", "internal/mail/templates/bye.html"} {
		if !m.Embedded.Has(rel) {
			t.Errorf("%s would be embedded and Has says it would not", rel)
		}
	}
	for _, rel := range []string{"app/notes/posts/2026/_c.md", "app/notes/data/sub/w.txt", "app/notes/schema2.json", "app/other/posts/a.md"} {
		if m.Embedded.Has(rel) {
			t.Errorf("%s would not be embedded and Has says it would", rel)
		}
	}
}

func TestEmbeddedIsEmptyWhenNothingIsEmbedded(t *testing.T) {
	m, err := analyzeApp(t, "valid")
	if err != nil {
		t.Fatal(err)
	}
	if m.Embedded.Has("app/projects/data.json") {
		t.Error("valid embeds nothing")
	}
}

// A folder named by a go:embed pattern holds every file below it except the names that start with
// . or _ and the folders that are another module, which the go command leaves out. Files that do
// not exist yet follow the same rules.
func TestEmbeddedStopsAtANestedModule(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"go.mod":             "module example.com/repro\n\ngo 1.27.0\n",
		"main.go":            "package repro\n\nimport \"embed\"\n\n//go:embed assets\nvar F embed.FS\n",
		"assets/a.txt":       "included",
		"assets/sub/go.mod":  "module example.com/sub\n\ngo 1.27.0\n",
		"assets/sub/b.txt":   "excluded",
		"assets/sub/in/c.go": "package in\n",
		"assets/deep/d.txt":  "included",
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pkgs, err := packages.Load(&packages.Config{Dir: root, Mode: packages.NeedName | packages.NeedFiles | packages.NeedEmbedFiles | packages.NeedEmbedPatterns}, "./...")
	if err != nil || packages.PrintErrors(pkgs) > 0 {
		t.Fatalf("load: %v", err)
	}
	e := (&analyzer{root: root}).embedded(pkgs)
	for _, rel := range []string{"assets/a.txt", "assets/deep/d.txt", "assets/new.txt", "assets/deep/more/e.txt"} {
		if !e.Has(rel) {
			t.Errorf("%s is embedded and Has says it is not", rel)
		}
	}
	for _, rel := range []string{"assets/sub/b.txt", "assets/sub/in/c.go", "assets/sub/new.txt", "assets/sub/go.mod"} {
		if e.Has(rel) {
			t.Errorf("%s is in another module and Has says it is embedded", rel)
		}
	}
}

func TestSessionInManifest(t *testing.T) {
	m, err := analyzeApp(t, "sessionok")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if m.Session == nil || m.Session.Type != "example.com/sessionok/app/page.A" || !m.Session.Exposed ||
		m.Session.ExposedType != "example.com/sessionok/app/page.Public" || m.Session.ExposedResult == nil {
		t.Errorf("Session = %+v", m.Session)
	}
	m, err = analyzeApp(t, "sessionplain")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if m.Session == nil || m.Session.Type != "example.com/sessionplain/app/page.A" || m.Session.Exposed || m.Session.ExposedResult != nil {
		t.Errorf("Session = %+v", m.Session)
	}
	m, err = analyzeApp(t, "valid")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if m.Session != nil {
		t.Errorf("an app without SetSession has Session = %+v", m.Session)
	}
}

// A closure that Load declares and never runs does not sign anyone in or out.
func TestSessionWriteInUnrunClosure(t *testing.T) {
	if _, err := analyzeApp(t, "sessiondeadclosure"); err != nil {
		t.Fatalf("Analyze: %v", err)
	}
}

func TestSettingsOfTheApp(t *testing.T) {
	m, err := analyzeApp(t, "settings")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"db.url", "feed.hosts", "jobs.workers", "shop.open", "smtp.password", "db.pool.idle", "upload.limit"}
	if !reflect.DeepEqual(m.Settings, want) {
		t.Fatalf("Settings = %q, want %q", m.Settings, want)
	}
}

// options.go is type checked without app/hooks.go and with no page importing the root package: the
// generated main imports it to define the settings, so its errors would break the build later.
func TestTypeErrorOfOptionsWithoutHooks(t *testing.T) {
	_, err := analyzeApp(t, "badconfigtype")
	if err == nil || !strings.Contains(err.Error(), "options.go:6:") {
		t.Fatalf("error %v does not name options.go:6", err)
	}
}

func TestSettingsBreakingTheRules(t *testing.T) {
	_, err := analyzeApp(t, "badsettings")
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{
		"options.go:8:", "key of tifa.String must be a string literal",
		"options.go:9:", `"name" is not a setting key`,
		"options.go:10:", "setting server.addr is defined twice, or is a setting of tifa",
		"options.go:12:", "settings a_b.c and a.b_c both have the flag --a-b-c",
		"options.go:13:", "setting a.b_c is defined twice",
		"options.go:14:", "options.go:17:", "options.go:19:",
		"options.go:21:", "settings a.b_c.d and a.b_c make a.b_c a value and a section",
		"other.go:5:", "internal/store/store.go:5:",
		"only in a package-level var of options.go in the root of the app",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}
}

// const Cache is true, false or a time.Duration: true leaves the time to cache.s_maxage.
func TestCacheConstIsABoolOrADuration(t *testing.T) {
	m, err := analyzeApp(t, "cachebool")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	type shared struct {
		cache time.Duration
		deflt bool
	}
	got := map[string]shared{}
	for _, r := range m.Routes {
		got[r.Dir] = shared{r.Cache, r.CacheDefault}
	}
	want := map[string]shared{"app/on": {0, true}, "app/off": {0, false}, "app/dur": {90 * time.Second, false}}
	for dir, w := range want {
		if got[dir] != w {
			t.Errorf("%s: Cache %+v, want %+v", dir, got[dir], w)
		}
	}
}

func TestImportCycleMessages(t *testing.T) {
	cases := []struct {
		app  string
		want []string
	}{
		{"selfimport", []string{"app/products/route.go:6:", "already in package example.com/selfimport/app/products", "Drop the import"}},
		{"rootcycle", []string{"options.go:6:", "the root package holds what the whole app shares and imports nothing of app/", "app/hooks.go", "import cycle: [example.com/rootcycle/app/products example.com/rootcycle]"}},
	}
	for _, c := range cases {
		_, err := analyzeApp(t, c.app)
		if err == nil {
			t.Fatalf("%s: no error", c.app)
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: error lacks %q:\n%v", c.app, w, err)
			}
		}
	}
}

// The fields of the query struct of a Load are its query parameters, named by their json tags or
// their Go names, with the kind of what each one reads. The manifest says the type of each.
func TestQueryStructFields(t *testing.T) {
	m, err := analyzeApp(t, "queryfields")
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	load := m.Routes[0].Load
	want := []QueryField{
		{Name: "Tags", Type: "[]string", Kind: "string", List: true},
		{Name: "levels", Type: "[]example.com/queryfields/app/list.Level", Kind: "uint8", List: true},
		{Name: "mask", Type: "[]example.com/queryfields/app/list.byte2", Kind: "uint16", List: true},
		{Name: "on", Type: "bool", Kind: "bool"},
		{Name: "page", Type: "int", Kind: "int"},
		{Name: "rate", Type: "float64", Kind: "float64"},
		{Name: "sort", Type: "example.com/queryfields/app/list.Sort", Kind: "string"},
		{Name: "wide", Type: "[]int64", Kind: "int64", List: true},
	}
	if !reflect.DeepEqual(load.Fields, want) {
		t.Errorf("Fields = %+v\nwant %+v", load.Fields, want)
	}
	if wantNames := []string{"Tags", "levels", "mask", "on", "page", "rate", "sort", "wide"}; !reflect.DeepEqual(load.Query, wantNames) {
		t.Errorf("Query = %v, want %v", load.Query, wantNames)
	}
	if load.Input != "example.com/queryfields/app/list.Filter" {
		t.Errorf("Input = %q", load.Input)
	}
}

// The Ctx goes anywhere a value can, as in an http.Handler: into an interface, a slice, a map, a
// channel, a generic function, a function value, another goroutine, a variable of the package, a
// function outside the module, c.Param and tifa.Use may be taken as values, and c.Request and
// c.Writer may be called. The build checks what its walk reaches and says nothing of the rest.
func TestCtxGoesAnywhere(t *testing.T) {
	for _, app := range []string{"ctxflow", "ifacectx", "indirect", "escape"} {
		if _, err := analyzeApp(t, app); err != nil {
			t.Errorf("%s: %v", app, err)
		}
	}
}
