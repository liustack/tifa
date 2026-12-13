package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"
)

// runDeployIn runs tifa deploy with the given terminal state and input.
func runDeployIn(t *testing.T, root string, terminal bool, input string, args ...string) (string, string, error) {
	t.Helper()
	old := stdinIsTerminal
	t.Cleanup(func() { stdinIsTerminal = old })
	stdinIsTerminal = func(io.Reader) bool { return terminal }
	oldBuild := buildForServer
	t.Cleanup(func() { buildForServer = oldBuild })
	buildForServer = func(_ context.Context, _, _, _, out string, _, _ io.Writer) error {
		return os.WriteFile(out, []byte("#!/bin/sh\n"), 0o755)
	}
	var out, errOut bytes.Buffer
	cmd := newRootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(input))
	cmd.SetArgs(append([]string{"deploy", "--dir", root}, args...))
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

// On this machine, a server without the user tifa is prepared by deploy: it shows the plan of setup,
// applies it with the consent setup asks for, and goes on with the release.
func TestDeployPreparesTheServer(t *testing.T) {
	t.Setenv("CI", "")
	root := setupApp(t, "deploy:\n", nil)
	srv := newSetupServer(t, "", freshFacts)
	srv.deny(t)

	out, _, err := runDeployIn(t, root, false, "", "--yes")
	if err != nil && strings.Contains(err.Error(), "tifa deploy setup") {
		t.Fatalf("deploy sent the developer to setup: %v\n%s", err, out)
	}
	for _, want := range []string{"Plan for shop on vps", "add     server: the user tifa", "add     app: /srv/tifa/shop", "deploying shop to vps (linux/amd64"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(srv.calls(), "server root\nprobe tifa\napp tifa") {
		t.Errorf("order of calls:\n%s", srv.calls())
	}
}

// Setup asks on a terminal and needs --yes without one: deploy uses the same rules.
func TestDeployPreparesTheServerAsks(t *testing.T) {
	t.Setenv("CI", "")
	root := setupApp(t, "deploy:\n", nil)
	srv := newSetupServer(t, "", freshFacts)
	srv.deny(t)

	out, _, err := runDeployIn(t, root, false, "")
	if err == nil || !strings.Contains(err.Error(), "--yes") || strings.Contains(err.Error(), "--plan") {
		t.Fatalf("no terminal and no --yes: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Plan for shop on vps") || strings.Contains(srv.calls(), "server root") {
		t.Errorf("the plan must show and nothing run:\n%s\n%s", out, srv.calls())
	}

	out, _, err = runDeployIn(t, root, true, "n\n")
	if err == nil || !strings.Contains(out, "Apply this plan? [y/N]") || strings.Contains(srv.calls(), "server root") {
		t.Fatalf("n: %v\n%s\n%s", err, out, srv.calls())
	}

	out, _, _ = runDeployIn(t, root, true, "y\n")
	if !strings.Contains(srv.calls(), "server root") || !strings.Contains(out, "deploying shop to vps") {
		t.Errorf("y:\n%s\n%s", out, srv.calls())
	}
}

// In CI nothing is prepared: deploy stops and says what to run.
func TestDeployInCIStillStopsForSetup(t *testing.T) {
	t.Setenv("CI", "true")
	root := setupApp(t, "deploy:\n", nil)
	srv := newSetupServer(t, "", freshFacts)
	srv.deny(t)

	_, _, err := runDeployIn(t, root, false, "", "--yes")
	if err == nil || !strings.Contains(err.Error(), "If the server has no user tifa yet, run go tool tifa deploy setup first") {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(srv.calls(), "server root") {
		t.Errorf("CI changed the server:\n%s", srv.calls())
	}
}

// Deploy prepares the server only. The Cloudflare part of setup, which needs cf, is left to setup.
func TestDeployPreparesTheServerNotCloudflare(t *testing.T) {
	t.Setenv("CI", "")
	root := setupApp(t, "site:\n  url: https://shop.example.com\ndeploy:\n  front: cloudflare\n", nil)
	srv := newSetupServer(t, "", freshFacts)
	srv.deny(t)

	out, _, _ := runDeployIn(t, root, false, "", "--yes")
	if strings.Contains(out, "cloudflare: ") || strings.Contains(srv.calls(), "tunnel root") {
		t.Errorf("deploy went to Cloudflare:\n%s\n%s", out, srv.calls())
	}
	if !strings.Contains(out, "go tool tifa deploy setup") || !strings.Contains(out, "Cloudflare") {
		t.Errorf("deploy does not say Cloudflare is left to setup:\n%s", out)
	}
	if !strings.Contains(srv.calls(), "server root") {
		t.Errorf("the server was not prepared:\n%s", srv.calls())
	}
}

// An app on a prepared server that no front serves yet is offered setup before the release goes up.
func TestDeployOffersSetupForVisitors(t *testing.T) {
	t.Setenv("CI", "")
	root := setupApp(t, "deploy:\n  front: nginx\n", nil)
	srv := newSetupServer(t, "", factsOf("shop", 9531, ""))
	srv.nginx(t, "apt yes\n")

	out, _, err := runDeployIn(t, root, false, "")
	if err == nil || !strings.Contains(err.Error(), "--yes") || !strings.Contains(out, "install nginx with apt") {
		t.Fatalf("got %v\n%s", err, out)
	}
	if strings.Contains(srv.calls(), "nginxinstall") {
		t.Errorf("installed nginx without consent:\n%s", srv.calls())
	}
}

// A setup cut off after it wrote the units of the app and before systemd ran them leaves systemd on
// the old ones. A deploy would put the release on them: in CI it stops and says to run setup.
func TestDeployInCIStopsOnUnitsLeftHalfDone(t *testing.T) {
	t.Setenv("CI", "true")
	root := setupApp(t, "deploy:\n", nil)
	srv := newSetupServer(t, "", factsOf("shop", 80, "units-pending yes\n"))

	_, _, err := runDeployIn(t, root, false, "", "--yes")
	if want := "a setup of shop on vps wrote its systemd units and stopped before systemd ran them: run go tool tifa deploy setup, which finishes them"; err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
	if strings.Contains(srv.calls(), "app tifa") || strings.Contains(srv.calls(), "upload") {
		t.Errorf("CI changed the server:\n%s", srv.calls())
	}
}

// On this machine, deploy finishes the units with the server part of setup and then deploys.
func TestDeployFinishesUnitsLeftHalfDone(t *testing.T) {
	t.Setenv("CI", "")
	root := setupApp(t, "deploy:\n", nil)
	srv := newSetupServer(t, "", factsOf("shop", 80, "units-pending yes\n"))

	out, _, err := runDeployIn(t, root, false, "", "--yes")
	if err != nil && strings.Contains(err.Error(), "tifa deploy setup") {
		t.Fatalf("deploy sent the developer to setup: %v\n%s", err, out)
	}
	for _, want := range []string{"The server is not ready for shop: a setup of shop on vps wrote its systemd units and stopped before systemd ran them.", "change  app: finish the systemd units of shop", "deploying shop to vps"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(srv.argv(), `move='\''1'\''`) {
		t.Errorf("the units were not written again:\n%s", srv.argv())
	}
}
