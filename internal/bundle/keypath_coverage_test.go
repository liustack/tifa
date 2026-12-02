package bundle

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/liustack/tifa/internal/ssr"
)

// keyPathKinds is the page parts every key path case shares: a component with two forms made by
// useActionState, one with useId, and the helpers that give a page's HTML or what went wrong.
const keyPathKinds = "import './host'\n" +
	"import { renderToString, prerenderToString } from 'react-dom/server.edge'\n" +
	"import { Activity, Fragment, Suspense, ViewTransition, lazy, use, useActionState, useId } from 'react'\n" +
	"import { makeAction } from './action'\n" +
	"const never = new Promise(() => {})\n" +
	"const Never = lazy(() => new Promise<never>(() => {}))\n" +
	"function Suspends() {\n  use(never)\n  return null\n}\n" +
	"function Throws(): null {\n  throw new Error('boom')\n}\n" +
	"function Field({ label }: { label: string }) {\n  const id = useId()\n  return <label htmlFor={id}>{label}<input id={id} /></label>\n}\n" +
	"function Counter({ tag }: { tag: string }) {\n" +
	"  const [count, increment] = useActionState(makeAction(), 0)\n" +
	"  const [other, bump] = useActionState(makeAction(), 5)\n" +
	"  return <form action={increment}><output>{tag}{count}{other}</output><Field label={tag} /><button formAction={bump}>+</button></form>\n" +
	"}\n"

// keyPathPages are the pages whose HTML (or error) must not depend on whether React makes its key
// paths. Each run gives a promise of a string.
var keyPathPages = []struct {
	name, run string
	want      []string // what the HTML has, so a page that renders nothing does not pass
}{
	{"activity", "async () => renderToString(<main>\n" +
		"  <Activity mode=\"visible\"><Counter tag=\"v1\" /><div><Counter tag=\"v2\" /></div></Activity>\n" +
		"  <Activity mode=\"hidden\"><Counter tag=\"h1\" /><Field label=\"h2\" /></Activity>\n" +
		"  <Activity><Counter tag=\"d1\" /></Activity>\n" +
		"  <Activity mode=\"visible\"><Activity mode=\"hidden\"><Counter tag=\"n1\" /></Activity><Counter tag=\"n2\" /></Activity>\n" +
		"  {['a', 'b'].map((k) => <Fragment key={k}><Activity mode={k === 'a' ? 'visible' : 'hidden'}><Counter tag={k} /></Activity></Fragment>)}\n" +
		"  <Suspense fallback={<Activity mode=\"visible\"><Counter tag=\"f1\" /></Activity>}><Suspends /></Suspense>\n" +
		"</main>)", []string{"<output>v1", "<output>v2", "<output>d1", "<output>n2", "<output>f1"}},
	{"view transition", "async () => renderToString(<main>\n" +
		"  <ViewTransition><Counter tag=\"t1\" /></ViewTransition>\n" +
		"  <ViewTransition name=\"card\" enter=\"slide\" exit=\"fade\" share=\"morph\"><div><Counter tag=\"t2\" /></div></ViewTransition>\n" +
		"  {[1, 2].map((n) => <ViewTransition key={n}><Counter tag={'k' + n} /></ViewTransition>)}\n" +
		"  <Suspense fallback={<ViewTransition><Counter tag=\"t3\" /></ViewTransition>}><ViewTransition><Suspends /></ViewTransition></Suspense>\n" +
		"</main>)", []string{"<output>t1", "<output>t2", "<output>k1", "<output>k2", "<output>t3"}},
	// An error inside a boundary leaves the boundary to the browser and the rest renders. An error
	// outside one fails the whole render.
	{"an error inside a boundary", "async () => {\n" +
		"  const errors: string[] = []\n" +
		"  const html = await prerenderToString(<main><Counter tag=\"a\" />\n" +
		"    <Suspense fallback={<Counter tag=\"b\" />}><Counter tag=\"c\" /><Throws /></Suspense>\n" +
		"    <Activity mode=\"visible\"><Suspense fallback={<Counter tag=\"d\" />}><Throws /></Suspense></Activity>\n" +
		"    <Counter tag=\"e\" /></main>, { onError: (e: any) => errors.push(String(e.message)) } as any)\n" +
		"  return errors.join('|') + '\\n' + html\n}", []string{"boom|boom", "<output>a", "<output>b", "<output>d", "<output>e", "<!--$!-->"}},
	// The root task failed, so nothing ends the render but the signal, as in the server.
	{"an error outside a boundary", "async () => {\n" +
		"  const errors: string[] = []\n" +
		"  const controller = new AbortController()\n" +
		"  const html = prerenderToString(<main><Counter tag=\"a\" /><Suspense fallback=\"x\"><Counter tag=\"b\" /></Suspense><Throws /></main>,\n" +
		"    { signal: controller.signal, onError: (e: any) => errors.push(String(e.message)) } as any)\n" +
		"  controller.abort()\n" +
		"  try {\n    return await html\n  } catch (e: any) {\n    return 'threw ' + e.message + ' ' + errors.join('|')\n  }\n}", []string{"threw boom boom"}},
	{"an error outside a boundary with renderToString", "async () => {\n" +
		"  try {\n    return renderToString(<main><Counter tag=\"a\" /><Activity mode=\"hidden\"><Counter tag=\"h\" /></Activity><Throws /></main>)\n" +
		"  } catch (e: any) {\n    return 'threw ' + e.message\n  }\n}", []string{"threw boom"}},
	// The signal of prerenderToString is the abort path of the string renderer: the boundaries
	// still waiting are left to the browser with their fallbacks, with forms in them.
	{"an aborted render", "async () => {\n" +
		"  const errors: string[] = []\n" +
		"  const controller = new AbortController()\n" +
		"  const html = prerenderToString(<main><Counter tag=\"a\" />\n" +
		"    <Suspense fallback={<Counter tag=\"b\" />}><Never /></Suspense>\n" +
		"    <Activity mode=\"visible\"><Suspense fallback={<ViewTransition><Counter tag=\"c\" /></ViewTransition>}><Never /></Suspense></Activity>\n" +
		"    <Suspense fallback={<Counter tag=\"d\" />}><Suspense fallback={<Counter tag=\"e\" />}><Never /></Suspense></Suspense></main>,\n" +
		"    { signal: controller.signal, onError: (e: any) => errors.push(String(e).slice(0, 24)) } as any)\n" +
		"  controller.abort()\n" +
		"  return errors.join('|') + '\\n' + (await html)\n}", []string{"<output>a", "<output>b", "<output>c", "<!--$!-->"}},
	{"a render aborted before it starts", "async () => {\n" +
		"  const errors: string[] = []\n" +
		"  const controller = new AbortController()\n" +
		"  controller.abort()\n" +
		"  const html = await prerenderToString(<main><Counter tag=\"a\" /><Suspense fallback={<Counter tag=\"b\" />}><Never /></Suspense></main>,\n" +
		"    { signal: controller.signal, onError: (e: any) => errors.push(String(e).slice(0, 24)) } as any)\n" +
		"  return errors.join('|') + '\\n' + html\n}", []string{"<output>a", "<output>b"}},
}

// keyPathValue is the key of a form state that React writes, which names of components change.
var keyPathValue = regexp.MustCompile(`value="k\d+"`)

// Pages with Activity, ViewTransition, errors and aborted renders give the same HTML with the key
// paths left out as with all of them, the renderer as React DOM has it, both when no module has
// $$FORM_ACTION (the bundle makes none) and when one has (it makes them all). With the key paths
// made, the keys of the forms differ only where React hashes the names of components into them,
// which the test makes the same before it compares.
func TestSSRKeyPathPagesRenderTheSameWithoutKeyPaths(t *testing.T) {
	for _, c := range []struct {
		name, module string
		flagged      bool
	}{
		{"plain actions", plainActionModule, false},
		{"actions with $$FORM_ACTION", formActionModule, true},
	} {
		for _, page := range keyPathPages {
			t.Run(c.name+"/"+page.name, func(t *testing.T) {
				source := keyPathKinds + "const run = " + page.run + "\n" +
					"run().then((html) => { globalThis.result = html }, (e: any) => { globalThis.result = 'rejected ' + e.message })\n"
				files := map[string]string{"page.tsx": source, "action.ts": c.module}
				root := copyTestdata(t, "ssr", true)
				writeTree(t, root, files)
				code, printed := buildPrinting(t, root, "page.tsx")
				if got := strings.HasPrefix(code, "globalThis.tifaFormActions = true;\n"); got != c.flagged {
					t.Errorf("the bundle sets tifaFormActions: %v, want %v", got, c.flagged)
				}
				if !keyPathCondition.MatchString(code) {
					t.Error("the bundle has no conditional key path")
				}
				if strings.Contains(printed, notRecognized) {
					t.Errorf("the build prints:\n%s", printed)
				}
				html := evalResult(t, code)
				for _, want := range page.want {
					if !strings.Contains(html, want) {
						t.Errorf("the result has no %q:\n%s", want, html)
					}
				}
				forms := keyPathValue.FindAllString(html, -1)
				if c.flagged && strings.Contains(html, "<output>a") && len(forms) == 0 {
					t.Errorf("the page has no keys of form state:\n%s", html)
				}
				if !c.flagged && len(forms) != 0 {
					t.Errorf("plain actions write %d keys", len(forms))
				}
				// The renderer as React DOM has it: every key path made.
				changed := withChangedReactDOM(t, changeKeyPathReader)
				writeTree(t, changed, files)
				oldCode, _ := buildPrinting(t, changed, "page.tsx")
				if keyPathCondition.MatchString(oldCode) {
					t.Error("the bundle of the unreviewed renderer has a conditional key path")
				}
				old := evalResult(t, oldCode)
				if c.flagged {
					// The names of components, which the keys are hashed from, differ between the two.
					old, html = keyPathValue.ReplaceAllString(old, `value="k"`), keyPathValue.ReplaceAllString(html, `value="k"`)
				}
				if old != html {
					t.Errorf("the page renders otherwise without key paths:\n%s\nwant:\n%s", html, old)
				}
			})
		}
	}
}

// The places of the stack traces of render errors stay right with the key path markers in the
// bundle, as they do without them: a module with $$FORM_ACTION makes the plugin add its marker at
// the top of the bundle and keep the key paths, and no line of React DOM moves.
func TestSSRGivesThePlacesWithKeyPathMarkersInTheBundle(t *testing.T) {
	root := devApp(t)
	writeTree(t, root, map[string]string{
		// The import is the last line, so the lines of the entry stay where placesEntry has them.
		filepath.Join(".tifa", "server.ts"): placesEntry + "import './action'\n",
		filepath.Join(".tifa", "action.ts"): formActionModule,
	})
	buildApp(t, root)
	bundle, err := os.ReadFile(filepath.Join(root, ".tifa", "dist", "ssr.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(bundle), "globalThis.tifaFormActions = true;\n") {
		t.Fatalf("the bundle does not start by setting tifaFormActions:\n%.80s", bundle)
	}
	pool := appPool(t, root)
	_, err = pool.Render(context.Background(), ssr.Input{URL: "app"})
	// Line 10, column 13 is the Error of throw new Error('APP').
	if err == nil || !regexp.MustCompile(`Error: APP\n    at \S+ \(\.tifa/server\.ts:10:13\)\n`).MatchString(err.Error()) {
		t.Errorf("the error does not name the place of the throw in the application:\n%v", err)
	}
	renderer, err := os.ReadFile(filepath.Join(testModules(t), "react-dom", "cjs", "react-dom-server-legacy.browser.production.js"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(renderer), "\n")
	for page, want := range map[string]string{
		"style":  "throw Error(formatProdErrorMessage(62));",
		"use":    "throw Error(formatProdErrorMessage(438, String(usable)));",
		"object": "throw Error(",
	} {
		_, err := pool.Render(context.Background(), ssr.Input{URL: page})
		if err == nil {
			t.Errorf("%s: the render does not fail", page)
			continue
		}
		m := rendererPlace.FindStringSubmatch(err.Error())
		if m == nil {
			t.Errorf("%s: the error names no place in React DOM:\n%v", page, err)
			continue
		}
		line, _ := strconv.Atoi(m[1])
		if line < 1 || line > len(lines) || !strings.Contains(lines[line-1], want) {
			t.Errorf("%s: the error names line %d of React DOM, which does not have %q:\n%v", page, line, want, err)
		}
	}
	_, err = pool.Render(context.Background(), ssr.Input{URL: "nested"})
	if err == nil {
		t.Fatal("the render of nested does not fail")
	}
	places := rendererPlace.FindAllStringSubmatch(err.Error(), -1)
	if len(places) < 5 {
		t.Fatalf("the error names %d places in React DOM, want at least 5:\n%v", len(places), err)
	}
	for _, m := range places {
		line, _ := strconv.Atoi(m[1])
		column, _ := strconv.Atoi(m[2])
		if line > len(lines) {
			continue // the code the tifa plugin adds after React DOM
		}
		if column > len(lines[line-1]) && strings.Contains(lines[line-1], "renderNodeDestructive(") {
			continue
		}
		if column < 1 || column > len(lines[line-1]) || !call.MatchString(lines[line-1][column-1:]) {
			t.Errorf("the error names %s:%s of React DOM, which is no call: %q\n%v", m[1], m[2], lines[line-1], err)
		}
	}
}
