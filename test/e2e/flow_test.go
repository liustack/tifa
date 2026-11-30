package e2e

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// flowFiles extend a copy of test/apps/pages with the failures the error flow must handle in
// the real beastjs VM: a page component that throws, one whose Error throws too, a root Error
// that never returns for a 404, a Layout Load that refuses, a middleware that redirects and one
// that refuses on any error of next.
var flowFiles = map[string]string{
	"tifa.yaml": "ssr:\n  timeout: 1s\n",
	"app/hooks.go": `package app

import (
	"fmt"
	"strings"

	"github.com/liustack/tifa"
)

func OnRequest(c *tifa.Ctx, next func(*tifa.Ctx) error) error {
	if c.Request().URL.Path == "/members" {
		if _, err := c.Cookie("session"); err != nil {
			return tifa.Redirect("/", 302)
		}
	}
	err := next(c)
	if err != nil && c.Query("strict") != "" && strings.Contains(err.Error(), "permission denied") {
		return tifa.Error{Status: 403, Message: "refused by the middleware"}
	}
	return err
}

func OnError(c *tifa.Ctx, err error) tifa.Error {
	fmt.Println("pagestest: OnError:", strings.ReplaceAll(err.Error(), "\n", " "))
	return tifa.Error{Status: 500, Message: "reported"}
}
`,
	"app/throws/page.tsx": "export default function Throws(): never {\n  throw new Error('PAGE_THROWS')\n}\n",
	"app/fails/page.tsx": "export default function Fails(): never {\n  throw new globalThis.Error('PAGE_FAILS')\n}\n\n" +
		"export function ErrorBoundary(): never {\n  throw new globalThis.Error('ERROR_FAILS')\n}\n",
	"app/legacy/legacy.cjs": "module.exports = function (name) {\n  return require(name)\n}\n",
	"app/legacy/page.tsx":   "import load from './legacy.cjs'\n\nexport default function Legacy() {\n  return <p>{String(load('node:os'))}</p>\n}\n",
	// A component that suspends on a promise that never settles, and a lazy one whose import
	// settles in a job and whose component then fails.
	"app/suspends/page.tsx": "import { Suspense } from 'react'\n\nconst pending = new Promise(() => {})\n\n" +
		"function Pending(): never {\n  throw pending\n}\n\n" +
		"export default function Suspends() {\n  return <Suspense fallback=\"pending\"><Pending /></Suspense>\n}\n",
	"app/lazy/page.tsx": "import { lazy, Suspense } from 'react'\nimport load from '../legacy/legacy.cjs'\n\n" +
		"const Lazy = lazy(() => Promise.resolve().then(() => ({ default: () => <p>{String(load('node:os'))}</p> })))\n\n" +
		"export default function LazyPage() {\n  return <Suspense fallback=\"loading\"><Lazy /></Suspense>\n}\n",
	// Lazy components of modules in the bundle, one outside any Suspense boundary, one made of
	// lazy ones, and use of a promise a job settles: the page waits for them.
	"app/waits/panel.tsx": "export default function Panel() {\n  return <p>PANEL_LOADED</p>\n}\n",
	"app/waits/page.tsx": "import { lazy, Suspense, use } from 'react'\n\n" +
		"const Panel = lazy(() => import('./panel'))\n" +
		"const Nested = lazy(() => Promise.resolve().then(() => ({ default: () => <Suspense fallback=\"inner\"><Panel /></Suspense> })))\n" +
		"const ready = Promise.resolve().then(() => 'USE_READY')\n\n" +
		"function Uses() {\n  return <b>{use(ready)}</b>\n}\n\n" +
		"export default function Waits() {\n  return <main><Panel /><Suspense fallback=\"FALLBACK\"><Nested /><Uses /></Suspense></main>\n}\n",
	// A render inside the render of the page, whose error React handles, before the require.
	"app/nested/page.tsx": "import { Suspense } from 'react'\nimport { renderToString } from 'react-dom/server.edge'\n" +
		"import load from '../legacy/legacy.cjs'\n\n" +
		"function Ignored(): never {\n  throw new Error('HANDLED_INNER_ERROR')\n}\n\n" +
		"function Real() {\n  return <p>{String(load('node:os'))}</p>\n}\n\n" +
		"export default function Nested() {\n  renderToString(<Suspense fallback=\"inner\"><Ignored /></Suspense>)\n" +
		"  return <Suspense fallback=\"outer\"><Real /></Suspense>\n}\n",
	"app/ssr/page.tsx":     "export default function Page() {\n  return <p>PAGE_SSR</p>\n}\n",
	"app/members/page.tsx": "export default function Members() {\n  return <p>MEMBERS</p>\n}\n",
	"app/secret/route.go": `package secret

import (
	"errors"

	"github.com/liustack/tifa"
)

type Deny struct {
	Deny string ` + "`json:\"deny\"`" + `
}

func Layout(c *tifa.Ctx, q Deny) (string, error) {
	if q.Deny != "" {
		return "", errors.New("permission denied")
	}
	return "allowed", nil
}

func Load(c *tifa.Ctx) (string, error) { return "PRIVATE_SECRET", nil }
`,
	"app/secret/page.tsx": "import { page } from './route.gen'\n\nexport default function Secret() {\n  return <p>{page.useLoaderData()}</p>\n}\n",
	"app/forbidden/route.go": `package forbidden

import "github.com/liustack/tifa"

func Load(c *tifa.Ctx) (string, error) { return "", tifa.Error{Status: 403, Message: "no entry"} }
`,
	"app/forbidden/page.tsx": `import { TifaError } from 'tifa/client'
import { page } from './route.gen'

export default function Forbidden() {
  return <p>{page.useLoaderData()}</p>
}

export function ErrorBoundary({ error }: { error: unknown }) {
  return <p>{error instanceof TifaError ? 'FORBIDDEN_' + error.status : 'OTHER'}</p>
}
`,
}

func TestErrorFlowInTheVM(t *testing.T) {
	skipUnlessEnabled(t)
	dir := devApp(t)
	for name, content := range flowFiles {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The root Error never returns for a 404, so the 404 page times out in the VM.
	layout := filepath.Join(dir, "app", "layout.tsx")
	data, err := os.ReadFile(layout)
	if err != nil {
		t.Fatal(err)
	}
	start404 := "export function ErrorBoundary({ error }: { error: unknown }) {\n"
	looping := strings.Replace(string(data), start404, start404+"  if (error instanceof TifaError && error.status === 404) for (;;) {}\n", 1)
	if looping == string(data) {
		t.Fatal("app/layout.tsx has no Error to change")
	}
	if err := os.WriteFile(layout, []byte(looping), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := buildAt(t, dir)
	base, _, output := start(t, exe)
	var b struct {
		BuildID string `json:"buildId"`
	}
	readJSON(t, filepath.Join(dir, ".tifa", "dist", "build.json"), &b)
	onErrors := func() int { return strings.Count(output.String(), "pagestest: OnError:") }

	t.Run("a component that throws is an unexpected error, kept by no cache and remembered for a few seconds", func(t *testing.T) {
		before := onErrors()
		for i, how := range []string{"vm", "memo"} {
			code, header, body := get(t, base+"/throws")
			if code != 500 || header.Get("X-Tifa-Render") != how || header.Get("Cache-Control") != "no-store" || strings.Contains(body, "PAGE_THROWS") {
				t.Errorf("request %d: %d %v %s", i, code, header, body)
			}
			// The page shows the root Layout's Error with the public message of OnError, and
			// the browser hydrates that error.
			if !strings.Contains(body, `<p role="alert">reported</p>`) || !strings.Contains(body, `"tifa.TifaError"`) {
				t.Errorf("request %d shows no Error: %s", i, body)
			}
		}
		output.waitFor(t, func(string) bool { return onErrors()-before >= 2 })
		if got := onErrors() - before; got != 2 {
			t.Errorf("OnError ran %d times:\n%s", got, output)
		}
		// React leaves the route's Suspense boundary to the browser, the server still learns why.
		// The bundle names the component as the minifier likes, $ included.
		if !regexp.MustCompile(`Error: PAGE_THROWS +at [\w$]+ \(app/throws/page\.tsx:2:`).MatchString(output.String()) {
			t.Errorf("OnError did not see the error and its place:\n%s", output)
		}
	})

	t.Run("an Error that throws too gives way to the Error a level up", func(t *testing.T) {
		before := onErrors()
		code, _, body := get(t, base+"/fails")
		if code != 500 || !strings.Contains(body, "Something went wrong") || !strings.Contains(body, "reported") ||
			strings.Contains(body, "PAGE_FAILS") || strings.Contains(body, "ERROR_FAILS") {
			t.Errorf("%d %s", code, body)
		}
		output.waitFor(t, func(string) bool { return onErrors()-before >= 1 })
		if got := onErrors() - before; got != 1 || !strings.Contains(output.String(), "PAGE_FAILS") {
			t.Errorf("OnError ran %d times:\n%s", got, output)
		}
	})

	t.Run("a require in the render names its place and what to do", func(t *testing.T) {
		before := onErrors()
		if code, _, body := get(t, base+"/legacy"); code != 500 {
			t.Errorf("%d %s", code, body)
		}
		output.waitFor(t, func(string) bool { return onErrors()-before >= 1 })
		want := "The code at app/legacy/legacy.cjs:2:10 calls require. SSR runs in beastjs, which has no require"
		if !strings.Contains(output.String(), want) {
			t.Errorf("OnError:\n%s\nwant %s", output, want)
		}
	})

	t.Run("a page waits for the lazy components and promises jobs settle", func(t *testing.T) {
		code, _, body := get(t, base+"/waits")
		if code != 200 || strings.Count(body, "<p>PANEL_LOADED</p>") != 2 || !strings.Contains(body, "<b>USE_READY</b>") ||
			strings.Contains(body, "FALLBACK") || strings.Contains(body, "inner") || strings.Contains(body, "<!--$!-->") ||
			strings.Contains(body, "$RC") {
			t.Errorf("%d %s", code, body)
		}
	})

	t.Run("a lazy component that loads and fails names its error", func(t *testing.T) {
		before, from := onErrors(), len(output.String())
		if code, _, body := get(t, base+"/lazy"); code != 500 {
			t.Errorf("%d %s", code, body)
		}
		output.waitFor(t, func(string) bool { return onErrors()-before >= 1 })
		got := output.String()[from:]
		if !strings.Contains(got, "The code at app/legacy/legacy.cjs:2:10 calls require") || strings.Contains(got, "a component suspended") {
			t.Errorf("OnError:\n%s\nwant the require", got)
		}
	})

	t.Run("a component that suspends gets the advice of tifa", func(t *testing.T) {
		for _, page := range []string{"/suspends"} {
			before, from := onErrors(), len(output.String())
			if code, _, body := get(t, base+page); code != 500 {
				t.Errorf("%s: %d %s", page, code, body)
			}
			output.waitFor(t, func(string) bool { return onErrors()-before >= 1 })
			got := output.String()[from:]
			if !strings.Contains(got, "a component suspended during the server render") || !strings.Contains(got, "set SSR = false on the page") ||
				strings.Contains(got, "renderToReadableStream") {
				t.Errorf("%s: OnError:\n%s", page, got)
			}
		}
	})

	t.Run("an error a render inside the page handled is not why the page failed", func(t *testing.T) {
		before, from := onErrors(), len(output.String())
		if code, _, body := get(t, base+"/nested"); code != 500 {
			t.Errorf("%d %s", code, body)
		}
		output.waitFor(t, func(string) bool { return onErrors()-before >= 1 })
		got := output.String()[from:]
		if !strings.Contains(got, "The code at app/legacy/legacy.cjs:2:10 calls require") || strings.Contains(got, "HANDLED_INNER_ERROR") {
			t.Errorf("OnError:\n%s\nwant the require", got)
		}
	})

	t.Run("a failed error page goes to OnError", func(t *testing.T) {
		before := onErrors()
		start := time.Now()
		code, _, body := get(t, base+"/nowhere")
		if code != 500 || !strings.Contains(body, "reported") {
			t.Errorf("%d %s", code, body)
		}
		output.waitFor(t, func(out string) bool { return onErrors()-before >= 1 && strings.Contains(out, "render the 404 page") })
		if onErrors()-before != 1 {
			t.Errorf("OnError:\n%s", output)
		}
		if time.Since(start) > 10*time.Second {
			t.Errorf("the 404 took %s", time.Since(start))
		}
	})

	t.Run("a router redirect carries no ETag", func(t *testing.T) {
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		etag := ""
		for i := range 2 {
			req, err := http.NewRequest("GET", base+"/%73sr", nil)
			if err != nil {
				t.Fatal(err)
			}
			if etag != "" {
				req.Header.Set("If-None-Match", etag)
			}
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != 308 || res.Header.Get("Location") != "/ssr" || res.Header.Get("ETag") != "" {
				t.Errorf("request %d: %d %v", i, res.StatusCode, res.Header)
			}
			_, header, _ := get(t, base+"/ssr")
			etag = header.Get("ETag")
		}
	})

	secretData := func(path string) string { return dataURL(base+path, b.BuildID, "111") }
	t.Run("a middleware refuses the data request as it refuses the page", func(t *testing.T) {
		code, _, body := get(t, base+"/secret?deny=1&strict=1")
		if code != 403 || strings.Contains(body, "PRIVATE_SECRET") {
			t.Errorf("page: %d %s", code, body)
		}
		code, _, body = get(t, secretData("/secret?deny=1&strict=1"))
		if code != 403 || strings.Contains(body, "PRIVATE_SECRET") || !strings.Contains(body, "refused by the middleware") {
			t.Errorf("data: %d %s", code, body)
		}
		// Passed through unchanged, the data request is answered by route, and the page below the
		// failed Layout gets the Layout's result, not its data.
		code, _, body = get(t, secretData("/secret?deny=1"))
		var answer struct {
			Routes map[string]struct{ Status int }
		}
		got := &answer.Routes
		if err := json.Unmarshal([]byte(body), &answer); err != nil || code != 200 || (*got)["app/secret/layout"].Status != 500 || (*got)["app/secret/route"].Status != 500 || strings.Contains(body, "PRIVATE_SECRET") {
			t.Errorf("passed through: %d %s", code, body)
		}
	})

	t.Run("a middleware redirect reaches a data request as JSON", func(t *testing.T) {
		code, header, body := get(t, dataURL(base+"/members", b.BuildID, "1"))
		if code != 200 || header.Get("Location") != "" || strings.TrimSpace(body) != `{"redirect":"/","status":302}` {
			t.Errorf("%d %v %s", code, header, body)
		}
	})

	t.Run("a TifaError is dehydrated with its status", func(t *testing.T) {
		code, _, body := get(t, base+"/forbidden")
		if code != 403 || !strings.Contains(body, "FORBIDDEN_403") || !strings.Contains(body, `"tifa.TifaError"`) {
			t.Errorf("%d %s", code, body)
		}
	})
}
