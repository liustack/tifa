package e2e

import (
	"os/exec"
	"strings"
	"testing"
)

// checkClientOnlyKeepsItsComponent drives a page with a clientOnly component in a browser. The
// server writes the placeholder and the page hydrates with it, without errors. The module loads
// once, and a later mount of the page (away and back by client navigation) shows the component in
// its first commit: the placeholder never comes back and load is not called again.
func checkClientOnlyKeepsItsComponent(t *testing.T, base string) {
	t.Helper()
	if _, err := exec.LookPath("playwright-cli"); err != nil {
		t.Log("playwright-cli is not installed: clientOnly is not driven in a browser")
		return
	}
	_, _, html := get(t, base+"/shops/north/items/apple")
	if !strings.Contains(html, "Loading basket") || strings.Contains(html, "Add (") {
		t.Errorf("server HTML of the item page should hold the placeholder only:\n%s", html)
	}
	pw, _ := openBrowser(t, "e2e-clientonly")
	pw("open", base+"/shops/north/items/apple")
	waitFor(t, "the page to hydrate", func() bool {
		return strings.Contains(pw("eval", `() => document.readyState === "complete" && window.__TSR_ROUTER__?.stores.matches.get().length > 0`), "true")
	})
	waitFor(t, "the component to replace the placeholder", func() bool {
		return strings.Contains(pw("eval", `() => !!document.querySelector("article button") && !document.body.textContent.includes("Loading basket")`), "true")
	})
	if out := pw("console", "warning"); strings.Contains(strings.ToLower(out), "hydrat") || strings.Contains(out, "did not match") || strings.Contains(out, "Minified React error") {
		t.Errorf("console: %s", out)
	}
	// The observer records every node that holds the placeholder text from now on.
	pw("eval", `() => {
		window.placeholderSeen = 0
		new MutationObserver((records) => {
			for (const r of records) for (const n of r.addedNodes) if (n.textContent.includes("Loading basket")) window.placeholderSeen++
		}).observe(document.body, { childList: true, subtree: true })
		return true
	}`)
	pw("eval", `async () => { await window.__TSR_ROUTER__.navigate({ to: "/shops/north" }); return true }`)
	waitFor(t, "the shop page", func() bool {
		return strings.Contains(pw("eval", `() => !document.querySelector("article button") && location.pathname === "/shops/north"`), "true")
	})
	pw("eval", `async () => { await window.__TSR_ROUTER__.navigate({ to: "/shops/north/items/apple" }); return true }`)
	waitFor(t, "the item page again", func() bool {
		return strings.Contains(pw("eval", `() => !!document.querySelector("article button")`), "true")
	})
	if out := pw("eval", `() => window.placeholderSeen`); !strings.Contains(out, "### Result\n0") {
		t.Errorf("the placeholder showed again on a later mount: %s", out)
	}
	if out := pw("eval", `() => window.basketLoads`); !strings.Contains(out, "### Result\n1") {
		t.Errorf("load ran more than once: %s", out)
	}
}
