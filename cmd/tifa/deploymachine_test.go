package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var testCreds = machineCreds{name: "tifa-machine-" + testHost + "-dev-mac-abc234", tokenID: "tok-1", clientID: "client-id-tok-1.access", secret: "s3cret"}

// The file of the host holds the Host block with the token of this machine, and names the token so
// setup finds it again.
func TestSSHFragment(t *testing.T) {
	got := sshFragment(testHost, testCreds, "/opt/homebrew/bin/cloudflared", "darwin")
	want := "# Written by tifa deploy setup: ssh to " + testHost + " goes through the Cloudflare tunnel with the\n" +
		"# Access service token of this machine. This file holds its secret: keep it to yourself.\n" +
		"# tifa-token tifa-machine-" + testHost + "-dev-mac-abc234 tok-1\n" +
		"Host " + testHost + "\n" +
		"  ProxyCommand /opt/homebrew/bin/cloudflared access ssh --hostname %h --service-token-id client-id-tok-1.access --service-token-secret s3cret\n" +
		"  StrictHostKeyChecking accept-new\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if c, ok := parseFragment(got); !ok || c != testCreds {
		t.Errorf("read back %+v %v", c, ok)
	}
	// Windows: CRLF, and the program in quotes with forward slashes.
	win := sshFragment(testHost, testCreds, `C:\Program Files (x86)\cloudflared\cloudflared.exe`, "windows")
	if strings.Count(win, "\r\n") != 6 || !strings.Contains(win, `  ProxyCommand "C:/Program Files (x86)/cloudflared/cloudflared.exe" access ssh --hostname %h --service-token-id client-id-tok-1.access --service-token-secret s3cret`+"\r\n") {
		t.Errorf("windows:\n%q", win)
	}
	if c, ok := parseFragment(win); !ok || c != testCreds {
		t.Errorf("read back from CRLF %+v %v", c, ok)
	}
	// A file without the token line, or with a ProxyCommand without the flags, has no token.
	for _, text := range []string{
		strings.Replace(want, "# tifa-token ", "# token ", 1),
		strings.Replace(want, " --service-token-secret s3cret", "", 1),
		"",
	} {
		if _, ok := parseFragment(text); ok {
			t.Errorf("a token in %q", text)
		}
	}
}

// The file is written with mode 0600 in a folder with 0700, and keeps 0600 when it was there with
// another mode.
func TestWriteFragmentMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix modes")
	}
	path := filepath.Join(t.TempDir(), ".tifa", "ssh", testHost+".conf")
	if err := writeFragment(path, "x\n"); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		if info, err := os.Stat(p); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v %v", p, info, err)
		}
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeFragment(path, "y\n"); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v after a rewrite", info.Mode())
	}
}

// The name of a token says which machine it is in a few characters a person reads, with a random
// part that keeps two machines with one name apart.
func TestMachineName(t *testing.T) {
	old := machineHostname
	t.Cleanup(func() { machineHostname = old })
	for host, want := range map[string]string{
		"Dev-Mac.local":                "dev-mac",
		"Ana's MacBook Pro":            "ana-s-macbook-pro",
		"build_box_with_a_long_name_1": "build-box-with-a-long-na",
		"":                             "machine",
		"---":                          "machine",
	} {
		machineHostname = func() (string, error) { return host, nil }
		if got := machineLabel(); got != want {
			t.Errorf("%q: got %q, want %q", host, got, want)
		}
	}
	machineHostname = func() (string, error) { return "Dev-Mac.local", nil }
	a, _ := newMachineName(testHost)
	b, _ := newMachineName(testHost)
	prefix := "tifa-machine-" + testHost + "-dev-mac-"
	if a == b || !strings.HasPrefix(a, prefix) || len(a) != len(prefix)+machineRandom {
		t.Errorf("names %s and %s", a, b)
	}
}

// ssh itself reads the block as meant: the host of the block gets the ProxyCommand with the token
// from the included file, another host does not, and the lines of the person after the block are
// global again. The path of the file has a space, so it is quoted.
func TestSSHReadsTheInclude(t *testing.T) {
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("no ssh on this machine")
	}
	dir := filepath.Join(t.TempDir(), "my home")
	frag := filepath.Join(dir, ".tifa", "ssh", testHost+".conf")
	if err := writeFragment(frag, sshFragment(testHost, testCreds, "/usr/local/bin/cloudflared", runtime.GOOS)); err != nil {
		t.Fatal(err)
	}
	mine := "ServerAliveInterval 77\nHost other\n  Port 2222\n"
	cfg, err := withSSHBlock(mine, "shop", testHost, frag, runtime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config")
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	resolve := func(host string) map[string]string {
		out, err := exec.Command(ssh, "-F", cfgPath, "-G", host).Output()
		if err != nil {
			t.Fatalf("ssh -G %s: %v\n%s", host, err, cfg)
		}
		got := map[string]string{}
		for _, line := range strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") {
			k, v, _ := strings.Cut(line, " ")
			got[k] = v
		}
		return got
	}
	got := resolve(testHost)
	if want := "/usr/local/bin/cloudflared access ssh --hostname %h --service-token-id client-id-tok-1.access --service-token-secret s3cret"; got["proxycommand"] != want {
		t.Errorf("proxycommand %q, want %q", got["proxycommand"], want)
	}
	if got["stricthostkeychecking"] != "accept-new" || got["serveraliveinterval"] != "77" {
		t.Errorf("%s: %v", testHost, got)
	}
	for _, host := range []string{"other", "box.example.com"} {
		got := resolve(host)
		if p := got["proxycommand"]; p != "" && p != "none" {
			t.Errorf("%s has the ProxyCommand of the block: %s", host, p)
		}
		if got["serveraliveinterval"] != "77" {
			t.Errorf("%s lost the global line after the block: %v", host, got)
		}
	}
	if resolve("other")["port"] != "2222" {
		t.Error("the Host of the person after the block does not apply")
	}
}
