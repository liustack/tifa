package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeGH stands in for gh: one repository, its secrets and variables.
type fakeGH struct {
	loggedIn bool
	// staleOther is a second account whose token is no longer valid: gh auth status fails unless
	// it checks only the active account. noActive is a gh too old to know --active.
	staleOther, noActive bool
	repo                 string
	branch               string // empty: no default branch yet
	calls                []string
	secrets              map[string]string
	vars                 map[string]string
	// files are the files on the default branch, by path.
	files map[string]string
}

func newFakeGH() *fakeGH {
	return &fakeGH{loggedIn: true, repo: "acme/shop", branch: "main", secrets: map[string]string{}, vars: map[string]string{}}
}

func (g *fakeGH) install(t *testing.T) {
	oldRun, oldHave := runGH, haveGH
	t.Cleanup(func() { runGH, haveGH = oldRun, oldHave })
	haveGH = func() bool { return true }
	runGH = func(_ context.Context, _ string, stdin io.Reader, args ...string) ([]byte, error) {
		fakeMu.Lock()
		defer fakeMu.Unlock()
		g.calls = append(g.calls, strings.Join(args, " "))
		switch {
		case len(args) >= 2 && args[0] == "auth" && args[1] == "status":
			active := slices.Contains(args, "--active")
			switch {
			case active && g.noActive:
				return nil, errors.New("gh auth status: unknown flag: --active")
			case !g.loggedIn:
				return nil, errors.New("gh auth status: You are not logged into any GitHub hosts")
			case g.staleOther && !active:
				return nil, errors.New("gh auth status: The token in keyring for other-account is invalid")
			}
			return nil, nil
		case args[0] == "repo" && args[1] == "view":
			ref := "null"
			if g.branch != "" {
				ref = fmt.Sprintf(`{"name":%q}`, g.branch)
			}
			return []byte(fmt.Sprintf(`{"nameWithOwner":%q,"defaultBranchRef":%s}`, g.repo, ref)), nil
		case args[0] == "secret" && args[1] == "list":
			var out []map[string]string
			for n := range g.secrets {
				out = append(out, map[string]string{"name": n})
			}
			return json.Marshal(out)
		case args[0] == "variable" && args[1] == "list":
			var out []map[string]string
			for n, v := range g.vars {
				out = append(out, map[string]string{"name": n, "value": v})
			}
			return json.Marshal(out)
		case args[0] == "secret" && args[1] == "set", args[0] == "variable" && args[1] == "set":
			if stdin == nil || len(args) != 5 || args[3] != "--repo" || args[4] != g.repo {
				return nil, fmt.Errorf("fake gh: bad set %v", args)
			}
			data, _ := io.ReadAll(stdin)
			if args[0] == "secret" {
				g.secrets[args[2]] = string(data)
			} else {
				g.vars[args[2]] = string(data)
			}
			return nil, nil
		case args[0] == "api":
			p := args[len(args)-1]
			for name, text := range g.files {
				if p == "repos/"+g.repo+"/contents/"+name+"?ref="+g.branch {
					return []byte(text), nil
				}
			}
			return nil, errors.New("gh api: Not Found (HTTP 404)")
		case args[0] == "secret" && args[1] == "delete":
			delete(g.secrets, args[2])
			return nil, nil
		case args[0] == "variable" && args[1] == "delete":
			delete(g.vars, args[2])
			return nil, nil
		}
		return nil, fmt.Errorf("fake gh does not know %v", args)
	}
}

// setupServer is a fake ssh. Facts is what the probe of the deploy user prints. A script that
// changes the server is logged by name with the user, and its input is kept.
type setupServer struct {
	dir string
}

func newSetupServer(t *testing.T, cfg, facts string) *setupServer {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake ssh is a shell script")
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "cfg"), cfg)
	writeFile(t, filepath.Join(dir, "facts"), facts)
	prog := filepath.Join(dir, "ssh")
	writeFile(t, prog, `#!/bin/sh
d=`+shellQuote(dir)+`
if [ "$1" = -G ]; then if [ -f "$d/host-$3/cfg" ]; then cat "$d/host-$3/cfg"; else cat "$d/cfg"; fi; exit 0; fi
printf '%s\n' "$*" >> "$d/argv"
if [ -f "$d/sshcfg" ]; then if [ -f "$(cat "$d/sshcfg")" ]; then echo present >> "$d/cfgseen"; else echo missing >> "$d/cfgseen"; fi; fi
user=$2
while [ "$1" != "--" ]; do shift; done
script=$3
# A server that addHost made has a folder of its own.
if [ -d "$d/host-$2" ]; then d="$d/host-$2"; fi
# An admin user without passwordless sudo: the command runs, and sudo wants a password.
if [ "$user" != root ] && [ "$user" != tifa ] && [ -f "$d/nosudo" ]; then PATH="$d/bin:$PATH" exec sh -c "$script"; fi
case "$script" in
*"tifa: check sudo"*) echo "sudocheck $user" >> "$d/calls" ;;
*"tifa: tls upload"*) case "$script" in *cert.pem*) n=cert.pem ;; *) n=key.pem ;; esac; echo "tlsupload $n $user" >> "$d/calls"; cat > "$d/tls-$n"; echo "wrote $n" ;;
*"tifa: tls read"*) echo "tlsread $user" >> "$d/calls"; cat "$d/tls-cert.pem" 2>/dev/null; true ;;
*"tifa: tls delete"*) echo "tlsdelete $user" >> "$d/calls"; echo "deleted" ;;
true) echo "check $user" >> "$d/calls"; [ -f "$d/checkhang" ] && [ "$(grep -c '^check ' "$d/calls")" -gt 1 ] && exec sleep 30; [ -f "$d/checkclosed" ] && { printf 'EOF\nConnection closed by UNKNOWN port 65535\n' >&2; exit 255; }; [ -f "$d/checkfail" ] && { echo "Permission denied (publickey)." >&2; exit 255; }; true ;;
*"tifa: read nginx"*) echo "nginxread $user" >> "$d/calls"; cat "$d/nginxfacts" 2>/dev/null; true ;;
*"tifa: install nginx"*) echo "nginxinstall $user" >> "$d/calls"; echo "installed" ;;
*"tifa: nginx site"*) echo "nginxsite $user" >> "$d/calls"; [ -f "$d/nginxfail" ] && { echo "tifa: nginx did not accept the site of shop, so the file before it is back. nginx said:" >&2; echo "nginx: [emerg] unknown directive" >&2; exit 1; }; echo "wrote the site, and nginx reloaded" ;;
*"tifa: nginx start"*) echo "nginxstart $user" >> "$d/calls"; echo "nginx started" ;;
*"tifa: nginx certificate"*) echo "nginxcert $user" >> "$d/calls"; echo "certificate" ;;
*"tifa: nginx remove site"*) echo "nginxremovesite $user" >> "$d/calls"; [ -f "$d/removesitefail" ] && { echo "tifa: nginx did not accept the configuration without the site of shop, so the site is back. nginx said:" >&2; echo "nginx: [emerg] boom" >&2; exit 1; }; echo "deleted the site" ;;
*"tifa: nginx remove certificate"*) echo "nginxremovecert $user" >> "$d/calls"; echo "deleted the certificate" ;;
*"tifa: nginx uninstall"*) echo "nginxuninstall $user" >> "$d/calls"; [ -f "$d/uninstallkept" ] && { echo "kept nginx: /etc/nginx/conf.d/tifa-blog.conf is there"; exit 0; }; echo "uninstalled nginx" ;;
*ssh_host_*) [ "$user" = tifa ] && [ -f "$d/denied" ] && { echo "tifa@vps: Permission denied (publickey)." >&2; exit 255; }; echo "probe $user" >> "$d/calls"; cat "$d/facts" ;;
*"deploy setup needs root"*) echo "probe $user" >> "$d/calls"; [ "$user" = root ] && [ -f "$d/rootdenied" ] && { echo "root@vps: Permission denied (publickey)." >&2; exit 255; }; printf 'os Linux\narch x86_64\nmachine vps-1234\n'; cat "$d/rootfacts" 2>/dev/null; true ;;
*"tifa: who listens"*) echo "listeners $user" >> "$d/calls"; [ "$user" = root ] && [ -f "$d/rootdenied" ] && { echo "root@vps: Permission denied (publickey)." >&2; exit 255; }; cat "$d/rootfacts" 2>/dev/null; true ;;
*"tifa: open ports"*) echo "ports $user" >> "$d/calls"; echo "net.ipv4.ip_unprivileged_port_start was 1024, now 80" ;;
*"tifa: close ports"*) echo "unports $user" >> "$d/calls"; echo "net.ipv4.ip_unprivileged_port_start is 1024 again" ;;
*"tifa: read ufw"*) echo "ufwread $user" >> "$d/calls"; [ "$user" = root ] && [ -f "$d/rootdenied" ] && { echo "root@vps: Permission denied (publickey)." >&2; exit 255; }; cat "$d/ufw" ;;
*"tifa: allow in ufw"*) echo "ufwallow $user" >> "$d/calls"; echo "Rule added" ;;
*"tifa: delete from ufw"*) echo "ufwdelete $user" >> "$d/calls"; echo "Rule deleted" ;;
*'apt-get purge'*) echo "untunnel $user" >> "$d/calls"; echo "stopped tifa-tunnel" ;;
*'disable --quiet $units'*) [ -f "$d/removefail" ] && { echo "tifa: cannot stop the units" >&2; exit 1; }; echo "removeapp $user" >> "$d/calls" ;;
*useradd*) echo "server $user" >> "$d/calls"; rm -f "$d/denied"; printf 'bus yes\nlinger yes\n' >> "$d/facts" ;;
*'tifa-$app.socket'*) echo "app $user" >> "$d/calls"; grep -v '^units-pending ' "$d/facts" > "$d/facts.new" || true; mv "$d/facts.new" "$d/facts" ;;
*'line=$(cat)'*cloudflare-purge*) echo "purgestore $user" >> "$d/calls"; line=$(cat); [ -f "$d/storefail" ] && { echo "tifa: disk full" >&2; exit 1; }; z=${line%%	*}; touch "$d/purge"; grep -v "^$z	" "$d/purge" > "$d/purge.new" || true; printf '%s\n' "$line" >> "$d/purge.new"; mv "$d/purge.new" "$d/purge"; printf 'purge-file yes\npurge-zone %s\n' "$z" >> "$d/facts" ;;
*'cat "$f"'*) echo "purgeread $user" >> "$d/calls"; cat "$d/purge" 2>/dev/null; true ;;
*'rmdir "$d"'*) echo "purgeforget $user" >> "$d/calls"; echo deleted ;;
*'line=$(cat)'*) echo "authorize $user" >> "$d/calls"; cat >> "$d/stdin" ;;
*authorized_keys.XXXXXX*) echo "revoke $user" >> "$d/calls" ;;
*tunnel*) echo "tunnel $user" >> "$d/calls"; cat > /dev/null; echo "started tifa-tunnel.service" ;;
*) echo "other $user" >> "$d/calls" ;;
esac
`)
	if err := os.Chmod(prog, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "bin", "sudo"), "#!/bin/sh\necho 'sudo: a password is required' >&2\nexit 1\n")
	if err := os.Chmod(filepath.Join(dir, "bin", "sudo"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := sshProgram
	sshProgram = prog
	t.Cleanup(func() { sshProgram = old })
	return &setupServer{dir: dir}
}

// addHost makes ssh to host reach a second fake server, with its own facts and calls, and ssh -G
// answer cfg for it.
func (s *setupServer) addHost(t *testing.T, host, cfg, facts string) *setupServer {
	t.Helper()
	dir := filepath.Join(s.dir, "host-"+host)
	writeFile(t, filepath.Join(dir, "facts"), facts)
	writeFile(t, filepath.Join(dir, "cfg"), cfg)
	return &setupServer{dir: dir}
}

func (s *setupServer) deny(t *testing.T) { writeFile(t, filepath.Join(s.dir, "denied"), "") }

// noSudo makes sudo of an admin user ask for a password.
func (s *setupServer) noSudo(t *testing.T) { writeFile(t, filepath.Join(s.dir, "nosudo"), "") }

// failRemoveApp makes the step that removes the app on the server fail.
func (s *setupServer) failRemoveApp(t *testing.T) {
	writeFile(t, filepath.Join(s.dir, "removefail"), "")
}

// failCheck makes the ssh to the ssh host through the tunnel fail, as a key the server does not know.
func (s *setupServer) failCheck(t *testing.T) { writeFile(t, filepath.Join(s.dir, "checkfail"), "") }

// closeCheck makes the ssh to the ssh host through the tunnel end before it gets to the server, so
// that it prints nothing about keys. Setup tries it again for a second.
func (s *setupServer) closeCheck(t *testing.T) {
	writeFile(t, filepath.Join(s.dir, "checkclosed"), "")
	tunnelCheckTimeout = time.Second
}

// hangCheck makes every ssh through the tunnel after the first one hang, as cloudflared can, until
// the check gives up after a second.
func (s *setupServer) hangCheck(t *testing.T) {
	writeFile(t, filepath.Join(s.dir, "checkhang"), "")
	tunnelCheckTimeout = time.Second
}

// watchSSHConfig makes the fake ssh note, at each call, whether the file at path was there.
func (s *setupServer) watchSSHConfig(t *testing.T, path string) {
	writeFile(t, filepath.Join(s.dir, "sshcfg"), path)
}

// configSeen says what the file of the ssh config looked like at each ssh call: present or missing.
func (s *setupServer) configSeen() []string {
	data, _ := os.ReadFile(filepath.Join(s.dir, "cfgseen"))
	return strings.Fields(string(data))
}
func (s *setupServer) calls() string {
	data, _ := os.ReadFile(filepath.Join(s.dir, "calls"))
	return string(data)
}

// purge is every line the file of purge tokens on the server got.
func (s *setupServer) purge() string {
	data, _ := os.ReadFile(filepath.Join(s.dir, "purge"))
	return string(data)
}

// havePurge puts the line of example.com with token on the server, as setup writes it.
func (s *setupServer) havePurge(t *testing.T, token string) {
	t.Helper()
	writeFile(t, filepath.Join(s.dir, "purge"), "example.com\tz\t"+token+"\n")
}

// argv is every command line ssh got.
func (s *setupServer) argv() string {
	data, _ := os.ReadFile(filepath.Join(s.dir, "argv"))
	return string(data)
}

func (s *setupServer) stdin() string {
	data, _ := os.ReadFile(filepath.Join(s.dir, "stdin"))
	return string(data)
}

// fakeCloudflared is where the cloudflared of the tests is.
const fakeCloudflared = "/usr/local/bin/cloudflared"

const hostKeysFact = "hostkey ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA\nhostkey ssh-rsa AAAAB3NzaC1yc2E=\n"

// factsOf is the probe output of a prepared server with the app set up on port: 80 serves
// visitors itself over plain HTTP, others are loopback ports behind the tunnel.
func factsOf(app string, port int, extra string) string {
	u := unitsOf(app, port, "", false, false)
	return fmt.Sprintf("os Linux\narch x86_64\nhome /srv/tifa\nbus yes\nlinger yes\nport %d\nunit-socket %s\nunit-service %s\nmachine vps-1234\napt yes\n%s%s",
		port, sha(u.socket), sha(u.service), hostKeysFact, extra)
}

// factsHTTPS is the probe output of a prepared server with the app serving HTTPS for domain itself.
func factsHTTPS(app, domain, extra string) string {
	u := unitsOf(app, httpsPort, domain, false, false)
	return fmt.Sprintf("os Linux\narch x86_64\nhome /srv/tifa\nbus yes\nlinger yes\nport 443\nhttps %s\nunit-socket %s\nunit-http %s\nunit-service %s\nmachine vps-1234\napt yes\n%s%s",
		domain, sha(u.socket), sha(u.http), sha(u.service), hostKeysFact, extra)
}

const freshFacts = "os Linux\narch x86_64\nhome /srv/tifa\nmachine vps-1234\napt yes\n" + hostKeysFact

// testCI is the workflow setupApp gives an app: named CI, run on a push to main, the branch of fakeGH.
const (
	testCIPath = ".github/workflows/ci.yml"
	testCIName = "CI"
	testCI     = "name: CI\non:\n  push:\n    branches: [main]\n"
)

func setupApp(t *testing.T, tifaYAML string, files map[string]string) string {
	t.Helper()
	tifaYAML = withFront(tifaYAML)
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/shop\n\ngo 1.27.0\n")
	writeFile(t, filepath.Join(root, "tifa.yaml"), tifaYAML)
	for name, content := range files {
		writeFile(t, filepath.Join(root, name), content)
	}
	// The check workflow that deploy.auto waits for unless a test says another or needs: none.
	if _, ok := files[testCIPath]; !ok {
		writeFile(t, filepath.Join(root, testCIPath), testCI)
	}
	t.Setenv(deployHostEnv, "vps")
	// No cf unless the test installs one: the real cf is never run. Neither is any program of the
	// machine setup could install or log in with: a test that wants them installs a fakeMachine.
	// cloudflared is there, and the home of the developer is a temporary folder: the real ssh
	// config is never read or written.
	oldHave, oldLook, oldRun, oldOut, oldHome := haveCF, lookProgram, runAttached, programOutput, sshHome
	oldName, oldTimeout, oldWait := machineHostname, tunnelCheckTimeout, tunnelCheckWait
	t.Cleanup(func() {
		haveCF, lookProgram, runAttached, programOutput, sshHome = oldHave, oldLook, oldRun, oldOut, oldHome
		machineHostname, tunnelCheckTimeout, tunnelCheckWait = oldName, oldTimeout, oldWait
	})
	// The machine is Dev-Mac. A check of the tunnel ends as soon as ssh gets through, so the
	// time it may take is long enough for a busy machine to start the fake ssh: closeCheck and
	// hangCheck, whose checks never pass, cut it to a second.
	machineHostname = func() (string, error) { return "Dev-Mac.local", nil }
	tunnelCheckTimeout, tunnelCheckWait = 30*time.Second, 300*time.Millisecond
	haveCF = func() bool { return false }
	lookProgram = func(name string) (string, error) {
		if name == "cloudflared" {
			return fakeCloudflared, nil
		}
		return "", exec.ErrNotFound
	}
	home := t.TempDir()
	sshHome = func() (string, error) { return home, nil }
	runAttached = func(_ context.Context, _ io.Reader, _, _ io.Writer, name string, args ...string) error {
		t.Errorf("ran %s %v on the terminal", name, args)
		return errors.New("not in a test")
	}
	programOutput = func(_ context.Context, name string, args ...string) ([]byte, error) {
		t.Errorf("ran %s %v", name, args)
		return nil, errors.New("not in a test")
	}
	return root
}

// runSetup runs deploy setup with the given terminal state and answers.
func runSetup(t *testing.T, root string, terminal bool, input string, args ...string) (string, error) {
	t.Helper()
	out, _, err := runSetupIO(t, root, terminal, input, args...)
	return out, err
}

// runSetupIO is runSetup that also returns what went to stderr.
func runSetupIO(t *testing.T, root string, terminal bool, input string, args ...string) (string, string, error) {
	t.Helper()
	return runSetupIn(t, root, terminal, strings.NewReader(input), args...)
}

// runSetupIn is runSetupIO with the input as a reader.
func runSetupIn(t *testing.T, root string, terminal bool, in io.Reader, args ...string) (string, string, error) {
	t.Helper()
	old := stdinIsTerminal
	t.Cleanup(func() { stdinIsTerminal = old })
	stdinIsTerminal = func(io.Reader) bool { return terminal }
	var out, errOut bytes.Buffer
	cmd := newRootCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(in)
	cmd.SetArgs(append([]string{"deploy", "setup", "--dir", root}, args...))
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

// An unprepared server: tifa cannot log in, so the plan adds the server as root and then the app as
// tifa. Without a terminal and without --yes the plan is printed and nothing runs.
func TestSetupFreshServer(t *testing.T) {
	root := setupApp(t, "deploy:\n", nil)
	srv := newSetupServer(t, "", freshFacts)
	srv.deny(t)

	out, err := runSetup(t, root, false, "")
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("got %v", err)
	}
	for _, want := range []string{"Plan for shop on vps", "add     server: the user tifa", "add     app: /srv/tifa/shop with SERVER_DEBUG_SOCKET=/run/user/<uid of tifa>/tifa-shop/debug.sock, SSR_MEMO_DISK=/srv/tifa/shop/memo and SSR_MEMO_DISK_SIZE (a fifth of the free disk, at most 1GiB, the disk tier stays off below 128MiB) in shared/.env, serving visitors itself on port 80, over plain HTTP since site.url names no domain, the systemd socket and service tifa-shop", "Visitors need port 80 of the server open. Tifa does not change your provider's firewall or security groups"} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(srv.calls(), "server root") || strings.Contains(srv.calls(), "app tifa") {
		t.Errorf("something ran:\n%s", srv.calls())
	}

	out, err = runSetup(t, root, false, "", "--yes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(srv.calls(), "server root\nprobe tifa\napp tifa") {
		t.Errorf("order of calls:\n%s", srv.calls())
	}
	if strings.Count(out, "  done    ") != 2 {
		t.Errorf("one line per step:\n%s", out)
	}
}

// With a terminal setup asks: n changes nothing, y applies.
func TestSetupAsks(t *testing.T) {
	root := setupApp(t, "deploy:\n", nil)
	srv := newSetupServer(t, "", "os Linux\narch x86_64\nhome /srv/tifa\nbus yes\nlinger yes\nmachine m\n"+hostKeysFact)
	out, err := runSetup(t, root, true, "n\n")
	if err == nil || strings.Contains(srv.calls(), "app tifa") || !strings.Contains(out, "Apply this plan? [y/N]") {
		t.Fatalf("n: %v\n%s\n%s", err, out, srv.calls())
	}
	if _, err := runSetup(t, root, true, "y\n"); err != nil || !strings.Contains(srv.calls(), "app tifa") {
		t.Fatalf("y: %v\n%s", err, srv.calls())
	}
}

// A prepared server with the app in place: every line is ok and nothing runs, with no terminal and
// no --yes. The server may be an address: it is not in a committed file, so it needs no note.
func TestSetupNothingToChange(t *testing.T) {
	root := setupApp(t, "deploy:\n", nil)
	t.Setenv(deployHostEnv, "ssh://203.0.113.7:2222")
	srv := newSetupServer(t, "", factsOf("shop", 80, ""))
	out, err := runSetup(t, root, false, "", "--all")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"ok      server:", "ok      app: /srv/tifa/shop, port 80, systemd units", "shop serves visitors itself on port 80 of the server. If the firewall or a security group of your provider blocks it, open it there"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(srv.calls(), "app ") {
		t.Errorf("calls:\n%s", srv.calls())
	}
	if strings.Contains(out, "alias") || strings.Contains(out, "You need to do") {
		t.Errorf("a note about the address:\n%s", out)
	}
	// Units that differ are written again.
	root = setupApp(t, "deploy:\n", nil)
	newSetupServer(t, "", strings.Replace(factsOf("shop", 80, ""), "unit-service "+sha(unitsOf("shop", 80, "", false, false).service), "unit-service 00", 1))
	out, _ = runSetup(t, root, false, "")
	if strings.Contains(out, "alias") || !strings.Contains(out, "change  app: write the systemd units of shop again") {
		t.Errorf("out:\n%s", out)
	}
}

// A setup cut off after it wrote the units of the app and before systemd ran them leaves the
// units on the server as tifa.yaml wants them, while systemd still runs the old ones. The next
// setup stops the app, writes them again and starts it on them, as for a move.
func TestSetupFinishesUnitsLeftHalfDone(t *testing.T) {
	root := setupApp(t, "deploy:\n", nil)
	srv := newSetupServer(t, "", factsOf("shop", 80, "units-pending yes\n"))
	out, err := runSetup(t, root, false, "", "--yes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if want := "change  app: finish the systemd units of shop: an earlier setup wrote them and stopped before systemd ran them. They are written again, and the app restarts on them"; !strings.Contains(out, want) {
		t.Errorf("lacks %q:\n%s", want, out)
	}
	if !strings.Contains(srv.calls(), "app tifa") || !strings.Contains(srv.argv(), `move='\''1'\''`) || !strings.Contains(srv.argv(), `restart='\''1'\''`) {
		t.Errorf("calls:\n%s\n%s", srv.calls(), srv.argv())
	}
}

// cfEverything adds to fakeAccess what setup needs besides: the deletes.
type cfEverything struct {
	*fakeAccess
	deleted []string
}

func (c *cfEverything) install(t *testing.T) {
	c.fakeAccess.install(t)
	inner := runCF
	runCF = func(ctx context.Context, args ...string) ([]byte, error) {
		if strings.Contains(" "+strings.Join(args[:min(5, len(args))], " ")+" ", " delete ") {
			fakeMu.Lock()
			defer fakeMu.Unlock()
			c.calls = append(c.calls, strings.Join(args, " "))
			c.deleted = append(c.deleted, strings.Join(args, " "))
			c.applyDelete(args)
			return []byte(`{}`), nil
		}
		return inner(ctx, args...)
	}
}

func (c *cfEverything) applyDelete(args []string) {
	switch strings.Join(args[:min(3, len(args))], " ") {
	case "dns records delete":
		z := flag(args, "-z")
		c.records[z] = slices.DeleteFunc(c.records[z], func(r map[string]any) bool { return r["id"] == args[3] })
	case "rulesets rules delete":
		for _, rs := range c.rulesets {
			rs["rules"] = slices.DeleteFunc(rs["rules"].([]any), func(r any) bool { return r.(map[string]any)["id"] == args[3] })
		}
	case "zero-trust access service-tokens":
		c.tokens = slices.DeleteFunc(c.tokens, func(r map[string]any) bool { return r["id"] == args[4] })
	case "zero-trust access policies":
		c.policies = slices.DeleteFunc(c.policies, func(r map[string]any) bool { return r["id"] == args[4] })
	}
	if args[0] == "tunnels" && args[1] == "delete" {
		delete(c.tunnels, args[2])
		delete(c.configs, args[2])
	}
	if len(args) > 4 && args[2] == "applications" {
		c.apps = slices.DeleteFunc(c.apps, func(r map[string]any) bool { return r["id"] == args[4] })
	}
}

func setFacts(t *testing.T, srv *setupServer, facts string) {
	t.Helper()
	writeFile(t, filepath.Join(srv.dir, "facts"), facts)
}

// Everything of GitHub: with github true the plan adds the key, the connection and the workflow,
// secrets reach gh on its input and nowhere else, and a second run has nothing to do. With github
// false the plan removes what Tifa made and only that.
func TestSetupGitHub(t *testing.T) {
	eachBackend(t, func(t *testing.T, rest bool) {
		root := setupApp(t, "deploy:\n  auto: {}\n", nil)
		srv := newSetupServer(t, "hostname 203.0.113.7\nport 2222\n", factsOf("shop", 80, ""))
		gh := newFakeGH()
		gh.installBackend(t, rest)

		out, err := runSetup(t, root, false, "", "--yes")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		for _, want := range []string{
			"add     github: a key for acme/shop that may log in as tifa",
			"add     github: where CI logs in (direct)",
			"add     github: .github/workflows/tifa-deploy.yml",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("lacks %q:\n%s", want, out)
			}
		}
		if !strings.HasPrefix(gh.secrets[secretSSHKey], "-----BEGIN OPENSSH PRIVATE KEY-----") ||
			gh.secrets[secretHost] != "ssh://203.0.113.7:2222" ||
			gh.secrets[secretKnownHosts] != "[203.0.113.7]:2222 ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA\n[203.0.113.7]:2222 ssh-rsa AAAAB3NzaC1yc2E=" ||
			gh.vars[varMarker] == "" {
			t.Errorf("secrets %v, vars %v", gh.secrets, gh.vars)
		}
		if !strings.Contains(srv.stdin(), "restrict ssh-ed25519 ") || !strings.Contains(srv.stdin(), " tifa-github acme/shop") {
			t.Errorf("authorized line: %q", srv.stdin())
		}
		for _, v := range gh.secrets {
			if strings.Contains(out, v) || strings.Contains(strings.Join(gh.calls, "\n"), v) {
				t.Errorf("a secret value is in the output or on a command line")
			}
		}
		text, err := os.ReadFile(filepath.Join(root, githubWorkflowPath))
		if err != nil || !strings.HasPrefix(string(text), workflowMarker) || !strings.Contains(string(text), "workflow_run:") {
			t.Errorf("workflow %v:\n%s", err, text)
		}
		// Where the server is stays in the secret: the workflow has neither the address nor the port.
		for _, not := range []string{"Port ", "203.0.113.7", "2222"} {
			if strings.Contains(string(text), not) {
				t.Errorf("the workflow shows %q:\n%s", not, text)
			}
		}

		// Again: nothing to do.
		setFacts(t, srv, factsOf("shop", 80, "ghkey acme/shop\n"))
		gh.calls = nil
		out, err = runSetup(t, root, false, "")
		if err != nil || !strings.Contains(out, "matches tifa.yaml") {
			t.Fatalf("second run: %v\n%s", err, out)
		}
		for _, c := range gh.calls {
			if isWriteCall(c) {
				t.Errorf("a second run set %s", c)
			}
		}
		// The same workflow with CRLF line ends, as git on Windows checks it out without a
		// .gitattributes, is right too.
		writeFile(t, filepath.Join(root, githubWorkflowPath), strings.ReplaceAll(string(text), "\n", "\r\n"))
		if out, err = runSetup(t, root, false, ""); err != nil || !strings.Contains(out, "matches tifa.yaml") {
			t.Fatalf("a run with CRLF line ends: %v\n%s", err, out)
		}

		// A host that moved: the connection changes, the key stays.
		newSetupServer(t, "hostname 198.51.100.9\nport 22\n", factsOf("shop", 80, "ghkey acme/shop\n"))
		out, _ = runSetup(t, root, false, "")
		if !strings.Contains(out, "change  github: where CI logs in") || !strings.Contains(out, "Already right: server 1, app 1, GitHub 2") {
			t.Errorf("moved host:\n%s", out)
		}

		// github: false takes it away.
		writeFile(t, filepath.Join(root, "tifa.yaml"), withFront("deploy:\n"))
		srv = newSetupServer(t, "hostname 203.0.113.7\nport 2222\n", factsOf("shop", 80, "ghkey acme/shop\nghkey acme/other\n"))
		out, err = runSetup(t, root, false, "", "--yes")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		for _, want := range []string{"remove  github: .github/workflows/tifa-deploy.yml", "remove  server: the key of acme/shop", "remove  github: the secrets"} {
			if !strings.Contains(out, want) {
				t.Errorf("lacks %q:\n%s", want, out)
			}
		}
		if len(gh.secrets) != 0 || len(gh.vars) != 0 || !strings.Contains(srv.calls(), "revoke tifa") {
			t.Errorf("left: %v %v\n%s", gh.secrets, gh.vars, srv.calls())
		}
		if _, err := os.Stat(filepath.Join(root, githubWorkflowPath)); err == nil {
			t.Error("the workflow is still there")
		}
	})
}

// Only what Tifa made and marked goes: a workflow without the line of tifa, and secrets while the
// variable of tifa is missing, stay.
func TestSetupRemovesOnlyMarkedThings(t *testing.T) {
	root := setupApp(t, "deploy:\n", map[string]string{githubWorkflowPath: "name: mine\non: push\n"})
	newSetupServer(t, "hostname 203.0.113.7\n", factsOf("shop", 80, "ghkey acme/other\n"))
	gh := newFakeGH()
	gh.secrets = map[string]string{secretHost: "mine", secretSSHKey: "mine"}
	gh.install(t)
	out, err := runSetup(t, root, false, "")
	if err != nil || !strings.Contains(out, "matches tifa.yaml") {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(root, githubWorkflowPath)); err != nil || len(gh.secrets) != 2 {
		t.Errorf("removed something: %v %v", err, gh.secrets)
	}
	// A workflow of the developer's own stays with github: true too.
	writeFile(t, filepath.Join(root, "tifa.yaml"), withFront("deploy:\n  auto: {}\n"))
	out, _ = runSetup(t, root, false, "", "--all")
	if !strings.Contains(out, "has no Tifa line at the top, so it is yours and stays") {
		t.Errorf("out:\n%s", out)
	}
}

// Without gh logged in the GitHub items cannot be done, and the plan says what is missing.
func TestSetupGitHubCannot(t *testing.T) {
	// gh is not logged in, or not installed, and there is no token: both ways are named.
	for name, why := range map[string]string{"not logged in": "gh is not logged in: run gh auth login", "not installed": "gh, the GitHub CLI, is not installed"} {
		t.Run(name, func(t *testing.T) {
			root := setupApp(t, "deploy:\n  auto: {}\n", nil)
			newSetupServer(t, "hostname 203.0.113.7\n", factsOf("shop", 80, ""))
			gh := newFakeGH()
			gh.loggedIn = false
			gh.install(t)
			if name == "not installed" {
				haveGH = func() bool { return false }
			}
			t.Setenv(githubTokenEnv, "")
			out, err := runSetup(t, root, false, "")
			if err == nil || !strings.Contains(out, "1. github: deploys from GitHub Actions") || !strings.Contains(out, why) || !strings.Contains(out, githubTokenEnv+"=<token>") || !strings.Contains(err.Error(), "1 thing needs you") {
				t.Fatalf("%v\n%s", err, out)
			}
		})
	}
}

func cfSetup(t *testing.T, zones ...string) *cfEverything {
	c := &cfEverything{fakeAccess: &fakeAccess{fakeCF: newFakeCF(zones...)}}
	c.install(t)
	return c
}

const tunnelFacts = "tunnel tunnel-1\ncloudflared /usr/bin/cloudflared\ntunnel-active yes\n"

// deploy.domain: the plan adds the tunnel, cloudflared, the route, the record and the rules, the
// token goes to the server and to nobody else, a second run has nothing to do, and removing the
// domain removes what was added for it.
func TestSetupDomain(t *testing.T) {
	root := setupApp(t, "site:\n  url: https://shop.example.com\ndeploy:\n  front: cloudflare\n", nil)
	srv := newSetupServer(t, "", factsOf("shop", 9531, ""))
	cf := cfSetup(t, "example.com")

	out, err := runSetup(t, root, false, "", "--yes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{
		"add     cloudflare: the tunnel of the server, tifa-vps-1234",
		"add     server: install cloudflared when missing and run the tunnel as the service tifa-tunnel, as root",
		"add     cloudflare: route shop.example.com -> http://127.0.0.1:9531",
		"add     cloudflare: DNS shop.example.com CNAME the tunnel, proxied",
		"add     cloudflare: cache rules for shop.example.com",
		"add     cloudflare: HTML rewriting off for shop.example.com",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "secret-of") || !strings.Contains(srv.calls(), "tunnel root") {
		t.Errorf("token in the output, or no tunnel script:\n%s\n%s", out, srv.calls())
	}
	wantWrites := []string{
		"tunnels create --name tifa-vps-1234 --config-source cloudflare",
		"tunnels config update tunnel-1",
		"dns records create -z example.com",
		"rulesets entrypoint replace http_request_cache_settings -z example.com",
		"rulesets entrypoint replace http_config_settings -z example.com",
	}
	if got := cf.writes(); strings.Join(got, "\n") != strings.Join(wantWrites, "\n") {
		t.Errorf("writes:\n%s", strings.Join(got, "\n"))
	}

	setFacts(t, srv, factsOf("shop", 9531, tunnelFacts))
	cf.calls = nil
	out, err = runSetup(t, root, false, "")
	if err != nil || !strings.Contains(out, "matches tifa.yaml") || len(cf.writes()) != 0 {
		t.Fatalf("second run: %v\n%s\n%v", err, out, cf.writes())
	}
	// A tunnel script cut off before systemd ran what it wrote runs again.
	setFacts(t, srv, factsOf("shop", 9531, tunnelFacts+"tunnel-pending yes\n"))
	out, _ = runSetup(t, root, false, "")
	if want := "change  server: finish running the tunnel as the service tifa-tunnel, which an earlier setup stopped partway, as root"; !strings.Contains(out, want) {
		t.Errorf("lacks %q:\n%s", want, out)
	}
	setFacts(t, srv, factsOf("shop", 9531, tunnelFacts))

	// A rule changed by hand is put back, and only it.
	cache := cf.rulesets["example.com http_request_cache_settings"]["rules"].([]any)[0].(map[string]any)
	cache["action_parameters"] = map[string]any{"cache": true}
	out, _ = runSetup(t, root, false, "")
	if !strings.Contains(out, "change  cloudflare: cache rules for shop.example.com") {
		t.Errorf("out:\n%s", out)
	}

	// Another domain for the app: the old one is removed, the other app's route stays.
	cf.configs["tunnel-1"]["ingress"] = []any{
		map[string]any{"hostname": "shop.example.com", "service": "http://127.0.0.1:9531"},
		map[string]any{"hostname": "notes.example.com", "service": "http://127.0.0.1:9600"},
		map[string]any{"service": "http_status:404"},
	}
	writeFile(t, filepath.Join(root, "tifa.yaml"), withFront("deploy:\n"))
	cf.calls = nil
	out, err = runSetup(t, root, false, "", "--yes")
	if err != nil || !strings.Contains(out, "remove  domain: shop.example.com, its route, DNS record and rules, which tifa made") {
		t.Fatalf("%v\n%s", err, out)
	}
	ingress, _ := json.Marshal(cf.configs["tunnel-1"]["ingress"])
	if strings.Contains(string(ingress), "shop.example.com") || !strings.Contains(string(ingress), "notes.example.com") || len(cf.records["example.com"]) != 0 {
		t.Errorf("ingress %s, records %v", ingress, cf.records)
	}
	for _, rs := range cf.rulesets {
		if n := len(rs["rules"].([]any)); n != 0 {
			t.Errorf("%d rules left", n)
		}
	}
}

// A record of the domain that tifa did not make is not removed, and nothing is removed for a
// route of another app.
func TestSetupLeavesForeignDNS(t *testing.T) {
	root := setupApp(t, "deploy:\n", nil)
	newSetupServer(t, "hostname 203.0.113.7\n", factsOf("shop", 9531, tunnelFacts))
	cf := cfSetup(t, "example.com")
	cf.tunnels["tunnel-1"] = "tifa-vps-1234"
	cf.configs["tunnel-1"] = map[string]any{"ingress": []any{
		map[string]any{"hostname": "shop.example.com", "service": "http://127.0.0.1:9531"},
		map[string]any{"service": "http_status:404"},
	}}
	cf.records["example.com"] = []map[string]any{{"id": "r1", "name": "shop.example.com", "type": "CNAME", "content": "tunnel-1.cfargotunnel.com"}}
	if _, err := runSetup(t, root, false, "", "--yes"); err != nil {
		t.Fatal(err)
	}
	if len(cf.records["example.com"]) != 1 {
		t.Error("a record without the mark of tifa was deleted")
	}
}

// Without cf the domain cannot be done, and the plan says so.
func TestSetupDomainNeedsCF(t *testing.T) {
	root := setupApp(t, "site:\n  url: https://shop.example.com\ndeploy:\n  front: cloudflare\n", nil)
	newSetupServer(t, "", factsOf("shop", 9531, ""))
	oldHave := haveCF
	t.Cleanup(func() { haveCF = oldHave })
	haveCF = func() bool { return false }
	out, err := runSetup(t, root, false, "")
	if err == nil || !strings.Contains(out, "1. domain: shop.example.com through the Cloudflare Tunnel") || !strings.Contains(out, "cf is not installed: pnpm add --global cf, then cf auth login") {
		t.Fatalf("%v\n%s", err, out)
	}
}

// With cf installed but not logged in, the plan asks for the login only.
func TestSetupDomainNeedsCFLogin(t *testing.T) {
	root := setupApp(t, "site:\n  url: https://shop.example.com\ndeploy:\n  front: cloudflare\n", nil)
	newSetupServer(t, "", factsOf("shop", 9531, ""))
	oldRun, oldHave := runCF, haveCF
	t.Cleanup(func() { runCF, haveCF = oldRun, oldHave })
	haveCF = func() bool { return true }
	runCF = func(_ context.Context, args ...string) ([]byte, error) {
		return nil, &cfError{args: args, stderr: "not logged in", err: errors.New("exit status 1")}
	}
	out, err := runSetup(t, root, false, "")
	if err == nil || !strings.Contains(out, "needs cf logged in: cf auth login") || strings.Contains(out, "not installed") {
		t.Fatalf("%v\n%s", err, out)
	}
}

// purgeSetup is a setup with front cloudflare and ci github on a prepared server. Tokens are what
// the hidden prompt returns one after the other, and tried is what it was asked. The Cloudflare
// API accepts the token tok-good and answers 403 to any other.
type purgeSetup struct {
	root   string
	srv    *setupServer
	cf     *cfEverything
	gh     *fakeGH
	prompt []string
	asked  int
	checks []string // Bearer headers and bodies the API got
}

func newPurgeSetup(t *testing.T, tokens ...string) *purgeSetup {
	s := &purgeSetup{prompt: tokens}
	s.root = setupApp(t, "site:\n  url: https://shop.example.com\ndeploy:\n  front: cloudflare\n  auto: {}\n", nil)
	s.srv = newSetupServer(t, "hostname 203.0.113.7\n", factsOf("shop", 9531, tunnelFacts))
	s.cf = cfSetup(t, "example.com")
	s.cf.tunnels["tunnel-1"] = "tifa-vps-1234"
	s.gh = newFakeGH()
	s.gh.install(t)
	oldPrompt := promptSecret
	t.Cleanup(func() { promptSecret = oldPrompt })
	promptSecret = func(io.Reader, io.Writer, string) (string, error) {
		if s.asked >= len(s.prompt) {
			t.Fatalf("asked for a token %d times, the test has %d", s.asked+1, len(s.prompt))
		}
		s.asked++
		return s.prompt[s.asked-1], nil
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		s.checks = append(s.checks, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(data))
		if r.Header.Get("Authorization") != "Bearer tok-good" {
			w.WriteHeader(403)
			io.WriteString(w, `{"success":false,"errors":[{"code":10000,"message":"Authentication error"}]}`)
			return
		}
		io.WriteString(w, `{"success":true,"errors":[]}`)
	}))
	oldAPI := cloudflareAPI
	t.Cleanup(func() { api.Close(); cloudflareAPI = oldAPI })
	cloudflareAPI = api.URL
	return s
}

const purgeCheckBody = `{"files":["https://shop.example.com/.well-known/tifa-purge-check"]}`

// The line of the plan that keeps the token on the server, and the line once it is there.
const (
	purgeItem = "server: a token that can only clear the cache of example.com, pasted by you and kept in /srv/tifa/.config/tifa/cloudflare-purge, which only tifa can read"
	purgeOK   = "server: the token that clears the cache of example.com, in /srv/tifa/.config/tifa/cloudflare-purge"
)

// noSecretIn fails when a token is in the output, in an argument of gh or ssh, or in GitHub.
func (s *purgeSetup) noSecretIn(t *testing.T, out string) {
	t.Helper()
	for what, text := range map[string]string{"output": out, "gh calls": strings.Join(s.gh.calls, "\n"), "ssh command lines": s.srv.argv()} {
		if strings.Contains(text, "tok-") {
			t.Errorf("a token is in the %s:\n%s", what, text)
		}
	}
	for n, v := range s.gh.secrets {
		if strings.HasPrefix(v, "tok-") {
			t.Errorf("a token went to GitHub as %s", n)
		}
	}
}

// With a terminal, setup prints the link of the Cloudflare form, reads the token hidden, checks it
// against the zone, and writes it with the zone to the server, on the input of ssh as tifa. A token
// that fails the check is asked again. GitHub gets neither, and the workflow hands neither to Tifa.
// A second run finds the zone on the server: no item, no question.
func TestSetupPurgeTokenTerminal(t *testing.T) {
	s := newPurgeSetup(t, "tok-bad", "tok-good")
	out, err := runSetup(t, s.root, true, "", "--yes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{
		"add     " + purgeItem,
		"https://dash.cloudflare.com/?to=/:account/api-tokens&permissionGroupKeys=%5B%7B%22key%22%3A%22cache%22%2C%22type%22%3A%22purge%22%7D%5D&name=tifa%20cache%20purge%20example.com",
		"Zone Resources",
		"Tifa keeps this token on your server vps, readable only by the user tifa, and every deploy to the zone example.com uses it.",
		"the token was refused",
		"done    " + purgeItem,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	if got := s.srv.purge(); got != "example.com\tz\ttok-good\n" {
		t.Errorf("the server got %q", got)
	}
	if !strings.Contains(s.srv.calls(), "purgestore tifa") {
		t.Errorf("calls:\n%s", s.srv.calls())
	}
	want := []string{"POST /zones/z/purge_cache Bearer tok-bad " + purgeCheckBody, "POST /zones/z/purge_cache Bearer tok-good " + purgeCheckBody}
	if !slices.Equal(s.checks, want) {
		t.Errorf("checks %q", s.checks)
	}
	s.noSecretIn(t, out)
	if _, ok := s.gh.secrets[envPurgeToken]; ok {
		t.Error("the token went to GitHub")
	}
	if _, ok := s.gh.secrets[envZoneID]; ok {
		t.Error("the zone ID went to GitHub")
	}
	text, _ := os.ReadFile(filepath.Join(s.root, githubWorkflowPath))
	if strings.Contains(string(text), envPurgeToken) || strings.Contains(string(text), envZoneID) {
		t.Errorf("the workflow hands the token or the zone:\n%s", text)
	}
	// The zone is on the server now, so a second run only says ok and asks nothing.
	s.asked = len(s.prompt) // one more ask would fail the test
	out, err = runSetup(t, s.root, true, "", "--yes", "--all")
	if err != nil || !strings.Contains(out, "ok      "+purgeOK) || strings.Contains(out, "pasted by you") {
		t.Errorf("second run: %v\n%s", err, out)
	}
	setFacts(t, s.srv, factsOf("shop", 9531, tunnelFacts+"ghkey acme/shop\npurge-file yes\npurge-zone example.com\n"))
	if out, err = runSetup(t, s.root, true, ""); err != nil || !strings.Contains(out, "matches tifa.yaml") {
		t.Errorf("third run: %v\n%s", err, out)
	}
}

// A second app on the same server and zone finds the token there: no item, no question, and its
// repository gets no purge secret either.
func TestSetupPurgeTokenSecondApp(t *testing.T) {
	s := newPurgeSetup(t)
	setFacts(t, s.srv, factsOf("shop", 9531, tunnelFacts+"other notes\ntaken 9600\npurge-file yes\npurge-zone example.com\n"))
	s.srv.havePurge(t, "tok-good")
	out, err := runSetup(t, s.root, true, "", "--yes", "--all")
	if err != nil || !strings.Contains(out, "ok      "+purgeOK) || strings.Contains(out, "pasted by you") || s.asked != 0 {
		t.Fatalf("%v, asked %d\n%s", err, s.asked, out)
	}
	if _, ok := s.gh.secrets[envPurgeToken]; ok || strings.Contains(s.srv.calls(), "purgestore") {
		t.Errorf("secrets %v, calls\n%s", s.gh.secrets, s.srv.calls())
	}
}

// An empty line skips the token: the token is optional, so the run still succeeds and says what
// skipping costs. Three refused tokens give up with a warning, since the developer wanted one.
// Either way the way by hand is printed, nothing is stored, and the steps after it still run.
func TestSetupPurgeTokenSkippedOrRefused(t *testing.T) {
	for name, tokens := range map[string][]string{"empty": {""}, "refused three times": {"tok-1", "tok-2", "tok-3"}} {
		s := newPurgeSetup(t, tokens...)
		out, err := runSetup(t, s.root, true, "", "--yes")
		if name == "empty" {
			if err != nil || !strings.Contains(out, "skipped "+purgeItem) || !strings.Contains(out, "Cache time") {
				t.Fatalf("%s: %v\n%s", name, err, out)
			}
		} else if err == nil || !strings.Contains(err.Error(), "1 thing needs you") || !strings.Contains(out, "warning "+purgeItem) {
			t.Fatalf("%s: a refused token must fail the run: %v\n%s", name, err, out)
		}
		if !strings.Contains(out, "tifa deploy setup --cache-purge-token") {
			t.Errorf("%s:\n%s", name, out)
		}
		if s.srv.purge() != "" || s.asked != len(tokens) {
			t.Errorf("%s: stored %q, asked %d", name, s.srv.purge(), s.asked)
		}
		if s.gh.secrets[secretSSHKey] == "" {
			t.Errorf("%s: the steps after the token did not run", name)
		}
		if name == "empty" && len(s.checks) != 0 {
			t.Errorf("an empty line was checked: %q", s.checks)
		}
		s.noSecretIn(t, out)
		// Setup asks on the first setup only. Run again, it notes the command that adds the
		// token, asks nothing and succeeds.
		out, err = runSetup(t, s.root, true, "", "--yes")
		if err != nil || s.asked != len(tokens) || !strings.Contains(out, "(optional)") || !strings.Contains(out, "tifa deploy setup --cache-purge-token") {
			t.Errorf("%s: second run: %v, asked %d\n%s", name, err, s.asked, out)
		}
		if strings.Contains(out, "gh secret") {
			t.Errorf("%s: setup tells to run gh:\n%s", name, out)
		}
	}
}

// --cache-purge-token asks for the token even when the server has it, and replaces it, on a
// terminal or, without one, on the page. It needs deploy.front cloudflare, and works without
// deploy.ci.
func TestSetupCachePurgeTokenFlag(t *testing.T) {
	s := newPurgeSetup(t, "tok-good", "tok-good")
	setFacts(t, s.srv, factsOf("shop", 9531, tunnelFacts+"purge-file yes\npurge-zone example.com\n"))
	s.srv.havePurge(t, "tok-old")
	out, err := runSetup(t, s.root, true, "", "--yes", "--cache-purge-token")
	if err != nil || !strings.Contains(out, "change  "+purgeItem) || s.srv.purge() != "example.com\tz\ttok-good\n" {
		t.Fatalf("%v, stored %q\n%s", err, s.srv.purge(), out)
	}
	s.noSecretIn(t, out)
	// Without a terminal the flag asks on the page, with --yes too.
	s.srv.havePurge(t, "tok-old")
	submitValues(t, "tok-good")
	if out, err := runSetup(t, s.root, false, "", "--yes", "--cache-purge-token"); err != nil || s.srv.purge() != "example.com\tz\ttok-good\n" {
		t.Errorf("no terminal: %v, stored %q\n%s", err, s.srv.purge(), out)
	}
	writeFile(t, filepath.Join(s.root, "tifa.yaml"), "site:\n  url: https://shop.example.com\ndeploy:\n  auto: {}\n")
	if _, err := runSetup(t, s.root, true, "", "--yes", "--cache-purge-token"); err == nil || !strings.Contains(err.Error(), "deploy.front") {
		t.Errorf("front none: %v", err)
	}
	// Without CI: a deploy from a machine without a cf login uses it too.
	writeFile(t, filepath.Join(s.root, "tifa.yaml"), "site:\n  url: https://shop.example.com\ndeploy:\n  front: cloudflare\n")
	out, err = runSetup(t, s.root, true, "", "--yes", "--cache-purge-token")
	if err != nil || !strings.Contains(out, "change  "+purgeItem) || s.asked != 2 {
		t.Errorf("ci none: %v, asked %d\n%s", err, s.asked, out)
	}
}

// Without CI, the first setup of the domain asks too, and later runs ask nothing and note nothing:
// a deploy from this machine clears the cache with cf.
func TestSetupPurgeTokenWithoutCI(t *testing.T) {
	s := newPurgeSetup(t, "tok-good")
	writeFile(t, filepath.Join(s.root, "tifa.yaml"), "site:\n  url: https://shop.example.com\ndeploy:\n  front: cloudflare\n")
	out, err := runSetup(t, s.root, true, "", "--yes")
	if err != nil || !strings.Contains(out, "add     "+purgeItem) || s.srv.purge() != "example.com\tz\ttok-good\n" {
		t.Fatalf("%v, stored %q\n%s", err, s.srv.purge(), out)
	}
	s.noSecretIn(t, out)
	// Skipped on the first run: later runs leave it alone.
	s = newPurgeSetup(t, "")
	writeFile(t, filepath.Join(s.root, "tifa.yaml"), "site:\n  url: https://shop.example.com\ndeploy:\n  front: cloudflare\n")
	if _, err := runSetup(t, s.root, true, "", "--yes"); err != nil {
		t.Fatal(err)
	}
	out, err = runSetup(t, s.root, true, "", "--yes")
	if err != nil || !strings.Contains(out, "matches tifa.yaml") || s.asked != 1 {
		t.Errorf("second run: %v, asked %d\n%s", err, s.asked, out)
	}
}

// Without a terminal there is nobody to paste a token: the plan notes, as optional, how to make it
// and set it and what going without costs. The run succeeds.
func TestSetupPurgeTokenNoTerminal(t *testing.T) {
	s := newPurgeSetup(t)
	out, err := runSetup(t, s.root, false, "", "--yes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "gh secret") {
		t.Errorf("setup tells to run gh:\n%s", out)
	}
	for _, want := range []string{"1. " + purgeItem, "(optional)", "Cache time", "tifa deploy setup --cache-purge-token", "go tool tifa deploy setup --yes --cache-purge-token", "opens a page in your browser"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	if s.asked != 0 || len(s.checks) != 0 || s.srv.purge() != "" {
		t.Errorf("asked %d, checks %q, stored %q", s.asked, s.checks, s.srv.purge())
	}
}

// Without a terminal, --cache-purge-token asks on the page, with --yes: it shows the link of the
// Cloudflare form, what to set there and that the token stays on the server. A refused token opens
// a new page that says why. No output shows a token.
func TestSetupPurgeTokenPage(t *testing.T) {
	s := newPurgeSetup(t)
	pages := submitPages(t, []string{"tok-bad"}, []string{"tok-good"})
	out, errOut, err := runSetupIO(t, s.root, false, "", "--yes", "--cache-purge-token")
	if err != nil || s.srv.purge() != "example.com\tz\ttok-good\n" || s.asked != 0 {
		t.Fatalf("%v, stored %q, asked %d\n%s", err, s.srv.purge(), s.asked, out)
	}
	forms := pages.forms()
	for _, want := range []string{"Zone Resources", "on your server vps, readable only by the user tifa, and every deploy to the zone example.com uses it", "The token was refused", "api-tokens&amp;permissionGroupKeys="} {
		if !strings.Contains(forms, want) {
			t.Errorf("the pages lack %q:\n%s", want, forms)
		}
	}
	if strings.Contains(forms, "GitHub secret") {
		t.Errorf("the page says the token is a GitHub secret:\n%s", forms)
	}
	if !strings.Contains(errOut, "http://127.0.0.1:") || strings.Contains(forms, "tok-") {
		t.Errorf("out:\n%s\n%s", out, errOut)
	}
	s.noSecretIn(t, out+errOut)
}

// Setup checks the token the server has for the zone before it trusts it, as it checks a pasted
// one. One that Cloudflare refuses is asked for again.
func TestSetupChecksTheTokenOnTheServer(t *testing.T) {
	s := newPurgeSetup(t, "tok-good")
	if out, err := runSetup(t, s.root, false, "", "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	s.srv.havePurge(t, "tok-dead")
	setFacts(t, s.srv, factsOf("shop", 9531, tunnelFacts+"ghkey acme/shop\npurge-file yes\npurge-zone example.com\n"))
	out, err := runSetup(t, s.root, false, "", "--yes")
	if err != nil || !strings.Contains(out, "1. "+purgeItem) || !strings.Contains(out, "the token the server has for example.com does not work") || strings.Contains(out, "Authentication error") == false {
		t.Fatalf("no terminal: %v\n%s", err, out)
	}
	if !slices.Contains(s.checks, "POST /zones/z/purge_cache Bearer tok-dead "+purgeCheckBody) {
		t.Errorf("checks %q", s.checks)
	}
	out, err = runSetup(t, s.root, true, "", "--yes")
	if err != nil || !strings.Contains(out, "change  "+purgeItem) || s.srv.purge() != "example.com\tz\ttok-good\n" {
		t.Fatalf("terminal: %v, stored %q\n%s", err, s.srv.purge(), out)
	}
	s.noSecretIn(t, out)
}

var sshHostName = regexp.MustCompile(`^deploy-a-ssh-[a-z2-7]{12}\.example\.com$`)

// deploy.connect cloudflare: the ssh host name goes on the tunnel with an Access application that
// admits the token of the repository. Back to direct, the Access objects go.
func TestSetupCloudflareSSH(t *testing.T) {
	homeOf(t)
	root := setupApp(t, "site:\n  url: https://deploy-a.example.com\ndeploy:\n  front: cloudflare\n  connect: cloudflare\n  auto: {}\n", nil)
	srv := newSetupServer(t, "", factsOf("shop", 9531, tunnelFacts))
	cf := cfSetup(t, "example.com")
	cf.tunnels["tunnel-1"] = "tifa-vps-1234"
	gh := newFakeGH()
	gh.install(t)
	// The cache token needs a terminal to paste on. It is optional, so setup only notes it.
	out, err := runSetup(t, root, false, "", "--yes")
	if err != nil || !strings.Contains(out, "(optional)") {
		t.Fatalf("%v\n%s", err, out)
	}
	host := gh.secrets[secretHost]
	if !sshHostName.MatchString(host) || gh.secrets[secretCFID] == "" || gh.secrets[secretCFSecret] == "" {
		t.Errorf("secrets %v", gh.secrets)
	}
	// ~/.tifa keeps the host that works from here: the tunnel, once the check passed.
	if known, err := readServers(); err != nil || len(known) != 1 || known[0].ID != "vps-1234" || known[0].Host != host {
		t.Errorf("recorded %+v, %v, want the ssh host %s", known, err, host)
	}
	if !strings.Contains(gh.secrets[secretKnownHosts], host+" ssh-ed25519") {
		t.Errorf("known hosts %q", gh.secrets[secretKnownHosts])
	}
	if len(cf.apps) != 1 || cf.apps[0]["domain"] != host {
		t.Errorf("apps %v", cf.apps)
	}
	// The Access application admits the token of the repository and the token of this machine.
	if got := policyIDs(cf.apps[0]); len(got) != 2 || len(machinePolicies(cf.fakeAccess, host)) != 1 || !slices.Contains(got, policyNamed(t, cf.fakeAccess, accessName("acme/shop"))) {
		t.Errorf("policies of the application: %v", cf.apps[0]["policies"])
	}
	text, _ := os.ReadFile(filepath.Join(root, githubWorkflowPath))
	if !strings.Contains(string(text), "ProxyCommand cloudflared access ssh") || strings.Contains(string(text), host) {
		t.Errorf("workflow:\n%s", text)
	}

	// A second run: nothing, no new token, and the same name.
	setFacts(t, srv, factsOf("shop", 9531, tunnelFacts+"ghkey acme/shop\n"))
	cf.calls = nil
	secret := gh.secrets[secretCFSecret]
	out, _ = runSetup(t, root, false, "", "--yes")
	if gh.secrets[secretCFSecret] != secret || gh.secrets[secretHost] != host || !strings.Contains(out, "Already right: server 2, app 1, Cloudflare 9, this machine 2, GitHub 3") {
		t.Errorf("a second run changed the token or the name:\n%s", out)
	}

	// The marker and the secret of the host are gone, as when a run stopped halfway: setup reads
	// the name back from the tunnel and the Access application, and does not make another.
	delete(gh.vars, varMarker)
	delete(gh.secrets, secretHost)
	out, err = runSetup(t, root, false, "", "--yes")
	if err != nil || gh.secrets[secretHost] != host || len(cf.apps) != 1 || strings.Contains(out, "remove ") {
		t.Errorf("the name changed to %q from %q: %v\n%s", gh.secrets[secretHost], host, err, out)
	}
	// Only the Access application is left of it: the name is read from there.
	cf.configs["tunnel-1"]["ingress"] = []any{map[string]any{"service": "http_status:404"}}
	out, err = runSetup(t, root, false, "", "--yes")
	if err != nil || gh.secrets[secretHost] != host || len(cf.apps) != 1 || !strings.Contains(out, "add     cloudflare: route "+host) {
		t.Errorf("the name was not read from the application: %v\n%s", err, out)
	}

	// Back to direct.
	writeFile(t, filepath.Join(root, "tifa.yaml"), "site:\n  url: https://deploy-a.example.com\ndeploy:\n  front: cloudflare\n  auto: {}\n")
	newSetupServer(t, "hostname 203.0.113.7\n", factsOf("shop", 9531, tunnelFacts+"ghkey acme/shop\n"))
	out, err = runSetup(t, root, false, "", "--yes")
	if err != nil || !strings.Contains(out, "remove  cloudflare: the Access service token, policy and application of acme/shop") {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(cf.apps) != 0 || len(cf.tokens) != 0 || len(cf.policies) != 0 || gh.secrets[secretCFID] != "" {
		t.Errorf("left: apps %v tokens %v policies %v secrets %v", cf.apps, cf.tokens, cf.policies, gh.secrets)
	}
	// Back to the address that works without the tunnel.
	if known, _ := readServers(); len(known) != 1 || known[0].Host != "vps" {
		t.Errorf("recorded %+v, want the direct host vps", known)
	}
	ingress, _ := json.Marshal(cf.configs["tunnel-1"]["ingress"])
	if strings.Contains(string(ingress), "-ssh-") {
		t.Errorf("the ssh route is still there: %s", ingress)
	}
}

// While it plans, setup says which part it is reading, on stderr, one line each.
func TestSetupProgressOnStderr(t *testing.T) {
	root := setupApp(t, "site:\n  url: https://deploy-a.example.com\ndeploy:\n  front: cloudflare\n  connect: cloudflare\n  auto: {}\n", nil)
	newSetupServer(t, "", factsOf("shop", 9531, tunnelFacts))
	cfSetup(t, "example.com")
	newFakeGH().install(t)
	out, errOut, err := runSetupIO(t, root, false, "")
	if err == nil {
		t.Fatalf("no --yes and no terminal, but no error:\n%s", out)
	}
	want := "Reading the server...\nReading Cloudflare...\nReading GitHub...\n"
	if errOut != want {
		t.Errorf("stderr:\n%q\nwant\n%q", errOut, want)
	}
	if strings.Contains(out, "Reading") {
		t.Errorf("progress went to stdout:\n%s", out)
	}

	// Nothing of Cloudflare or GitHub is asked for here, so nothing is said about them.
	root = setupApp(t, "deploy:\n", nil)
	_, errOut, _ = runSetupIO(t, root, false, "")
	if errOut != "Reading the server...\n" {
		t.Errorf("stderr: %q", errOut)
	}
}

// One plan reads each thing once, however many steps look at it.
func TestSetupPlanReadsOnce(t *testing.T) {
	root := setupApp(t, "site:\n  url: https://deploy-a.example.com\ndeploy:\n  front: cloudflare\n  connect: cloudflare\n  auto: {}\n", nil)
	newSetupServer(t, "", factsOf("shop", 9531, tunnelFacts))
	cf := cfSetup(t, "example.com")
	cf.tunnels["tunnel-1"] = "tifa-vps-1234"
	gh := newFakeGH()
	gh.install(t)
	if _, err := runSetup(t, root, false, ""); err == nil {
		t.Fatal("no --yes and no terminal, but no error")
	}
	seen := map[string]int{}
	for _, c := range append(slices.Clone(cf.calls), gh.calls...) {
		seen[c]++
	}
	if len(seen) < 10 {
		t.Fatalf("too few calls, did the plan run?\n%v", seen)
	}
	for c, n := range seen {
		if n != 1 {
			t.Errorf("%q ran %d times in one plan", c, n)
		}
	}
}

// The reads that do not depend on each other run together. A call counts the calls in flight and
// waits a little, until enough of them are in flight at once. That proves the
// overlap without a clock: a plan that runs its calls one after the other never gets there, and a
// busy machine only makes the calls take longer.
func TestSetupPlanReadsTogether(t *testing.T) {
	root := setupApp(t, "site:\n  url: https://deploy-a.example.com\ndeploy:\n  front: cloudflare\n  connect: cloudflare\n  auto: {}\n", nil)
	newSetupServer(t, "", factsOf("shop", 9531, tunnelFacts))
	cf := cfSetup(t, "example.com")
	cf.tunnels["tunnel-1"] = "tifa-vps-1234"
	gh := newFakeGH()
	gh.install(t)
	const together = 4
	var inFlight, most atomic.Int32
	arrived := make(chan struct{})
	var once sync.Once
	meet := func() {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			m := most.Load()
			if n <= m || most.CompareAndSwap(m, n) {
				break
			}
		}
		if n >= together {
			once.Do(func() { close(arrived) })
		}
		select {
		case <-arrived:
		case <-time.After(300 * time.Millisecond):
		}
	}
	innerCF, innerGH := runCF, runGH
	runCF = func(ctx context.Context, args ...string) ([]byte, error) {
		meet()
		return innerCF(ctx, args...)
	}
	runGH = func(ctx context.Context, dir string, in io.Reader, args ...string) ([]byte, error) {
		meet()
		return innerGH(ctx, dir, in, args...)
	}
	if _, err := runSetup(t, root, false, ""); err == nil {
		t.Fatal("no --yes and no terminal, but no error")
	}
	t.Logf("%d calls, %d in flight at most", len(cf.calls)+len(gh.calls), most.Load())
	if most.Load() < together {
		t.Errorf("at most %d calls ran at once, want %d: the plan ran its reads one after the other", most.Load(), together)
	}
}

// Hidden ok lines: only the changes show, and one line counts what is right, by area.
func TestSetupHidesOKLines(t *testing.T) {
	root := setupApp(t, "deploy:\n", nil)
	newSetupServer(t, "", "os Linux\narch x86_64\nhome /srv/tifa\nbus yes\nlinger yes\nmachine m\n"+hostKeysFact)
	out, err := runSetup(t, root, false, "")
	if err == nil {
		t.Fatalf("no --yes and no terminal, but no error:\n%s", out)
	}
	for _, want := range []string{"Plan for shop on vps", "add     app:", "Already right: server 1 (--all lists them)"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "ok      ") {
		t.Errorf("an ok line shows:\n%s", out)
	}
	if strings.Index(out, "add     app:") > strings.Index(out, "Already right") {
		t.Errorf("order:\n%s", out)
	}
}

// --all lists the ok lines and drops the summary.
func TestSetupAllListsOKLines(t *testing.T) {
	root := setupApp(t, "deploy:\n", nil)
	newSetupServer(t, "", "os Linux\narch x86_64\nhome /srv/tifa\nbus yes\nlinger yes\nmachine m\n"+hostKeysFact)
	out, _ := runSetup(t, root, false, "", "--all")
	if !strings.Contains(out, "ok      server:") || strings.Contains(out, "Already right") {
		t.Errorf("out:\n%s", out)
	}
}

// Everything is right and nobody has to do anything: one line, no plan, no question.
func TestSetupAllInOrderOneLine(t *testing.T) {
	root := setupApp(t, "deploy:\n", nil)
	homeOf(t)
	if _, err := rememberServer("vps-1234", "vps", at(root, "shop")); err != nil {
		t.Fatal(err)
	}
	newSetupServer(t, "", factsOf("shop", 80, ""))
	out, err := runSetup(t, root, true, "")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out != "shop on vps matches tifa.yaml: 2 things checked (--all lists them).\nshop serves visitors itself on port 80 of the server. If the firewall or a security group of your provider blocks it, open it there: Tifa does not change those.\n" {
		t.Errorf("out: %q", out)
	}
}

// What setup cannot do comes last, numbered, with the reason below each item. It makes the exit
// non-zero, after everything else was done.
func TestSetupCannotListedLast(t *testing.T) {
	root := setupApp(t, "deploy:\n  auto: {}\n", nil)
	homeOf(t)
	if _, err := rememberServer("vps-1234", "vps", at(root, "shop")); err != nil {
		t.Fatal(err)
	}
	newSetupServer(t, "hostname 203.0.113.7\n", factsOf("shop", 80, ""))
	gh := newFakeGH()
	gh.loggedIn = false
	gh.install(t)
	out, err := runSetup(t, root, false, "")
	if err == nil || !strings.Contains(err.Error(), "1 thing needs you, see above") {
		t.Fatalf("err %v\n%s", err, out)
	}
	want := "Plan for shop on vps\n\nAlready right: server 1, app 1 (--all lists them)\n\nYou need to do 1 thing that setup cannot:\n  1. github: deploys from GitHub Actions\n     gh is not logged in: run gh auth login (gh auth status: You are not logged into any GitHub hosts).\n     Or without gh: make a fine-grained personal access token.\n     Open https://github.com/settings/personal-access-tokens/new?"
	if !strings.HasPrefix(out, want) || !strings.HasSuffix(out, "in the .env at the root of the app (git ignores it, and tifa only reads it)\n\nshop serves visitors itself on port 80 of the server. If the firewall or a security group of your provider blocks it, open it there: Tifa does not change those.\n") || strings.Contains(out, "cannot  ") || strings.Contains(out, "Apply this plan") {
		t.Errorf("out:\n%s", out)
	}
}

// With changes and a cannot item, setup asks, applies, and then fails.
func TestSetupCannotAfterApply(t *testing.T) {
	root := setupApp(t, "deploy:\n  auto: {}\n", nil)
	srv := newSetupServer(t, "hostname 203.0.113.7\n", "os Linux\narch x86_64\nhome /srv/tifa\nbus yes\nlinger yes\nmachine m\n"+hostKeysFact)
	gh := newFakeGH()
	gh.loggedIn = false
	gh.install(t)
	out, err := runSetup(t, root, false, "", "--yes")
	if err == nil || !strings.Contains(err.Error(), "needs you") || !strings.Contains(srv.calls(), "app tifa") {
		t.Fatalf("err %v\n%s\n%s", err, out, srv.calls())
	}
	if strings.Index(out, "  done    app:") < strings.Index(out, "You need to do") || strings.Contains(out, "could not be done") {
		t.Errorf("out:\n%s", out)
	}
}

// TIFA_DEPLOY_HOST holds the whole target, so the port is written even when it is 22. The zone ID
// is no secret of the connection.
func TestSetupConnectionSecrets(t *testing.T) {
	s := newPurgeSetup(t, "tok-good")
	s.srv = newSetupServer(t, "hostname 203.0.113.7\nport 22\n", factsOf("shop", 9531, tunnelFacts))
	if out, err := runSetup(t, s.root, true, "", "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := s.gh.secrets[secretHost]; got != "ssh://203.0.113.7:22" {
		t.Errorf("TIFA_DEPLOY_HOST %q", got)
	}
	if got := s.gh.secrets[secretKnownHosts]; !strings.HasPrefix(got, "203.0.113.7 ssh-ed25519 ") {
		t.Errorf("known hosts %q", got)
	}
	setFacts(t, s.srv, factsOf("shop", 9531, tunnelFacts+"ghkey acme/shop\npurge-file yes\npurge-zone example.com\n"))
	if out, err := runSetup(t, s.root, true, "", "--yes"); err != nil || !strings.Contains(out, "matches tifa.yaml") {
		t.Fatalf("second run: %v\n%s", err, out)
	}
	delete(s.gh.vars, varMarker)
	if out, err := runSetup(t, s.root, true, "", "--yes"); err != nil || !strings.Contains(out, "change  github: where CI logs in (direct)") {
		t.Errorf("no marker: %v\n%s", err, out)
	}
}

// Setup gives the ssh host name a random part, so that nobody can guess it from the domain: the
// name gets its route, record and Access application, and the repository gets the name. Remove
// finds the name through the Access application.
func TestSetupMakesTheSSHHost(t *testing.T) {
	root := setupApp(t, "site:\n  url: https://deploy-a.example.com\ndeploy:\n  front: cloudflare\n  connect: cloudflare\n  auto: {}\n", nil)
	srv := newSetupServer(t, "", factsOf("shop", 9531, tunnelFacts+"ghkey acme/shop\n"))
	cf := cfSetup(t, "example.com")
	cf.tunnels["tunnel-1"] = "tifa-vps-1234"
	cf.configs["tunnel-1"] = map[string]any{"ingress": []any{
		map[string]any{"service": "http_status:404"},
	}}
	gh := newFakeGH()
	gh.install(t)

	out, err := runSetup(t, root, false, "", "--yes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	host := gh.secrets[secretHost]
	if !sshHostName.MatchString(host) {
		t.Fatalf("TIFA_DEPLOY_HOST %q\n%s", host, out)
	}
	for _, want := range []string{"add     cloudflare: route deploy-a-ssh-<random>.example.com -> ssh://localhost:22", "done    cloudflare: route " + host + " -> ssh://localhost:22", "add     cloudflare: DNS deploy-a-ssh-<random>.example.com"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	ingress, _ := json.Marshal(cf.configs["tunnel-1"]["ingress"])
	if !strings.Contains(string(ingress), host) {
		t.Errorf("ingress %s", ingress)
	}
	if len(cf.apps) != 1 || cf.apps[0]["domain"] != host {
		t.Errorf("apps %v", cf.apps)
	}
	if !strings.Contains(gh.secrets[secretKnownHosts], host+" ssh-ed25519") {
		t.Errorf("known hosts %q", gh.secrets[secretKnownHosts])
	}
	// Run again: nothing to do, and the same name.
	setFacts(t, srv, factsOf("shop", 9531, tunnelFacts+"ghkey acme/shop\n"))
	out, err = runSetup(t, root, false, "", "--yes")
	if plain := withoutTunnelCheck(out); err != nil || strings.Contains(plain, "  add     ") || strings.Contains(plain, "  change  ") || strings.Contains(plain, "  remove  ") || gh.secrets[secretHost] != host {
		t.Fatalf("second run: %v\n%s", err, out)
	}
	// ci none: remove finds the name through the application and takes the route and record too.
	writeFile(t, filepath.Join(root, "tifa.yaml"), "site:\n  url: https://deploy-a.example.com\ndeploy:\n  front: cloudflare\n")
	out, err = runSetup(t, root, false, "", "--yes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	ingress, _ = json.Marshal(cf.configs["tunnel-1"]["ingress"])
	if len(cf.apps) != 0 || strings.Contains(string(ingress), "-ssh") {
		t.Errorf("left: apps %v, ingress %s", cf.apps, ingress)
	}
}

// Without the user tifa, ssh says Permission denied and the plan says why in its own words: the
// user does not exist yet and setup creates it. The raw line of ssh stays out of the output.
func TestSetupNoDeployUserYet(t *testing.T) {
	root := setupApp(t, "deploy:\n", nil)
	srv := newSetupServer(t, "", freshFacts)
	srv.deny(t)
	out, errOut, _ := runSetupIO(t, root, false, "")
	if strings.Contains(out+errOut, "Permission denied") {
		t.Errorf("the plan shows what ssh said:\n%s\n%s", out, errOut)
	}
	if want := "add     server: the user tifa does not exist yet (ssh cannot log in as it), so setup creates it"; !strings.Contains(out, want) {
		t.Errorf("plan lacks %q:\n%s", want, out)
	}
}

// The tunnel is named after the machine ID of the server. On a server without the user tifa,
// root reads it, and the plan shows the whole name, not a cut one.
func TestSetupTunnelNameBeforeTheServerIsRead(t *testing.T) {
	root := setupApp(t, "site:\n  url: https://shop.example.com\ndeploy:\n  front: cloudflare\n", nil)
	srv := newSetupServer(t, "", freshFacts)
	srv.deny(t)
	cfSetup(t, "example.com")
	out, _ := runSetup(t, root, false, "")
	if want := "add     cloudflare: the tunnel of the server, tifa-vps-1234"; !strings.Contains(out, want) {
		t.Errorf("plan lacks %q:\n%s", want, out)
	}
	if strings.Contains(out, "server, tifa-\n") {
		t.Errorf("a cut name:\n%s", out)
	}
}

// The ssh host name is drawn when setup applies, so the plan of a run that applies nothing says
// that the random part is new, and the run that applies shows the name it made.
func TestSetupPlanSaysTheSSHNameIsNew(t *testing.T) {
	root := setupApp(t, "site:\n  url: https://deploy-a.example.com\ndeploy:\n  front: cloudflare\n  connect: cloudflare\n  auto: {}\n", nil)
	newSetupServer(t, "", factsOf("shop", 9531, tunnelFacts))
	cf := cfSetup(t, "example.com")
	cf.tunnels["tunnel-1"] = "tifa-vps-1234"
	gh := newFakeGH()
	gh.install(t)
	random := regexp.MustCompile(`deploy-a-ssh-[a-z2-7]{12}`)

	out, _ := runSetup(t, root, false, "")
	for _, want := range []string{"add     cloudflare: route deploy-a-ssh-<random>.example.com -> ssh://localhost:22", "add     cloudflare: DNS deploy-a-ssh-<random>.example.com", "the Access application of deploy-a-ssh-<random>.example.com"} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	}
	if random.MatchString(out) {
		t.Errorf("the plan shows a name that the next run does not make:\n%s", out)
	}

	out, err := runSetup(t, root, false, "", "--yes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	host := gh.secrets[secretHost]
	if !strings.Contains(out, "done    cloudflare: route "+host+" -> ssh://localhost:22") {
		t.Errorf("the done line lacks the name %s:\n%s", host, out)
	}
}

// policyIDs lists the IDs of the policies an Access application has, in order.
func policyIDs(app map[string]any) []string {
	var ids []string
	for _, p := range app["policies"].([]any) {
		ids = append(ids, p.(map[string]any)["id"].(string))
	}
	return ids
}

// policyNamed returns the ID of the policy with the name, or fails the test.
func policyNamed(t *testing.T, cf *fakeAccess, name string) string {
	t.Helper()
	for _, p := range cf.policies {
		if p["name"] == name {
			return p["id"].(string)
		}
	}
	t.Fatalf("no policy %s in %v", name, cf.policies)
	return ""
}

// machinePolicies lists the policies of the machines of host, in the order they were made.
func machinePolicies(cf *fakeAccess, host string) []map[string]any {
	var out []map[string]any
	for _, p := range cf.policies {
		if strings.HasPrefix(p["name"].(string), machinePrefix(host)) {
			out = append(out, p)
		}
	}
	return out
}

// tokenOfPolicy is the ID of the service token a policy lets in.
func tokenOfPolicy(p map[string]any) string {
	return p["include"].([]any)[0].(map[string]any)["service_token"].(map[string]any)["token_id"].(string)
}

// fragmentOf reads the file of this machine for host, which must hold a token.
func fragmentOf(t *testing.T, host string) (machineCreds, string) {
	t.Helper()
	path, err := fragmentPath(host)
	if err != nil {
		t.Fatal(err)
	}
	c, text, ok, err := readFragment(path)
	if err != nil || !ok {
		t.Fatalf("no token in %s: %v\n%s", path, err, text)
	}
	return c, text
}

func policyByNameIn(cf *fakeAccess, name string) map[string]any {
	for _, p := range cf.policies {
		if p["name"] == name {
			return p
		}
	}
	return nil
}

const sshCloudflareNoCI = "site:\n  url: https://deploy-a.example.com\ndeploy:\n  front: cloudflare\n  connect: cloudflare\n"

// deploy.connect cloudflare needs no CI: the ssh host name, its route and record and its Access
// application are made for the machines that deploy, and the application admits a service token
// of this machine, whose secret goes into a file of mode 0600 under ~/.tifa and nowhere else. A
// second run changes nothing, and another machine gets a token of its own next to the first.
func TestSetupCloudflareSSHWithoutCI(t *testing.T) {
	homeOf(t)
	root := setupApp(t, sshCloudflareNoCI, nil)
	srv := newSetupServer(t, "", factsOf("shop", 9531, tunnelFacts))
	cf := cfSetup(t, "example.com")
	cf.tunnels["tunnel-1"] = "tifa-vps-1234"
	out, err := runSetup(t, root, false, "", "--yes")
	if err != nil || !strings.Contains(out, "(optional)") {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(cf.apps) != 1 || !sshHostName.MatchString(cf.apps[0]["domain"].(string)) {
		t.Fatalf("apps %v", cf.apps)
	}
	host := cf.apps[0]["domain"].(string)
	frag, _ := fragmentPath(host)
	for _, want := range []string{
		"add     cloudflare: a service token for this machine, tifa-machine-deploy-a-ssh-<random>.example.com-dev-mac-<random>, which the Access application of deploy-a-ssh-<random>.example.com admits. Its secret goes into " + strings.ReplaceAll(frag, host, "deploy-a-ssh-<random>.example.com") + " and nowhere else",
		"add     cloudflare: route deploy-a-ssh-<random>.example.com -> ssh://localhost:22",
		"add     cloudflare: DNS deploy-a-ssh-<random>.example.com CNAME the tunnel, proxied",
		"done    cloudflare: a service token for this machine, tifa-machine-" + host + "-dev-mac-",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
	if a, r := strings.Index(out, "add     cloudflare: a service token"), strings.Index(out, "add     cloudflare: route deploy-a-ssh"); a < 0 || a > r {
		t.Errorf("the token comes after the route:\n%s", out)
	}
	c, text := fragmentOf(t, host)
	if len(cf.tokens) != 1 || cf.tokens[0]["id"] != c.tokenID || cf.tokens[0]["name"] != c.name || !strings.HasPrefix(c.name, machinePrefix(host)+"dev-mac-") {
		t.Fatalf("tokens %v, file %+v", cf.tokens, c)
	}
	if len(cf.secrets) != 1 || c.secret != cf.secrets[0] || strings.Contains(out, c.secret) {
		t.Errorf("the secret is not in the file, or is in the output:\n%s", out)
	}
	if !strings.Contains(text, "ProxyCommand "+fakeCloudflared+" access ssh --hostname %h --service-token-id "+c.clientID+" --service-token-secret "+c.secret) {
		t.Errorf("file:\n%s", text)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(frag); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("mode of %s: %v %v", frag, info, err)
		}
	}
	cfg, _ := sshConfigPath()
	if data, _ := os.ReadFile(cfg); strings.Contains(string(data), c.secret) || !strings.Contains(string(data), "Include "+filepath.ToSlash(frag)) {
		t.Errorf("ssh config:\n%s", data)
	}
	pols := machinePolicies(cf.fakeAccess, host)
	if len(pols) != 1 || pols[0]["name"] != c.name || pols[0]["decision"] != "non_identity" || tokenOfPolicy(pols[0]) != c.tokenID {
		t.Fatalf("machine policies %v", pols)
	}
	if got := policyIDs(cf.apps[0]); len(got) != 1 || got[0] != pols[0]["id"] {
		t.Errorf("the application has %v", cf.apps[0]["policies"])
	}

	// A second run changes nothing in Cloudflare or in the file, and says the token is right.
	cf.calls = nil
	out, err = runSetup(t, root, false, "", "--yes", "--all")
	if err != nil && !strings.Contains(err.Error(), "needs you") {
		t.Fatal(err)
	}
	if plain := withoutTunnelCheck(out); len(cf.writes()) != 0 || strings.Contains(plain, "  add     ") || strings.Contains(plain, "  change  ") {
		t.Errorf("a second run wrote %v:\n%s", cf.writes(), out)
	}
	if want := "ok      cloudflare: the Access application of " + host + " admits this machine, with its service token " + c.name; !strings.Contains(out, want) {
		t.Errorf("lacks %q:\n%s", want, out)
	}
	if _, again := fragmentOf(t, host); again != text {
		t.Error("the file changed")
	}

	// Another machine, with a home of its own: a token and a policy of its own, and the first
	// machine's stay as they were.
	homeOf(t)
	machineHostname = func() (string, error) { return "build-box", nil }
	out, _ = runSetup(t, root, false, "", "--yes")
	other, _ := fragmentOf(t, host)
	if other.name == c.name || !strings.HasPrefix(other.name, machinePrefix(host)+"build-box-") || len(cf.tokens) != 2 {
		t.Errorf("second machine %+v, tokens %v\n%s", other, cf.tokens, out)
	}
	if got := policyIDs(cf.apps[0]); len(got) != 2 || len(machinePolicies(cf.fakeAccess, host)) != 2 {
		t.Errorf("the application has %v", cf.apps[0]["policies"])
	}
	for _, w := range cf.writes() {
		if strings.Contains(w, "rotate") || strings.Contains(w, c.tokenID) {
			t.Errorf("the first machine's token was touched: %s", w)
		}
	}
	_ = srv

	// Back to direct: the Access application, the policies and tokens of both machines, the route
	// and the record go, and the file of this machine with the block.
	writeFile(t, filepath.Join(root, "tifa.yaml"), "site:\n  url: https://deploy-a.example.com\ndeploy:\n  front: cloudflare\n")
	newSetupServer(t, "hostname 203.0.113.7\n", factsOf("shop", 9531, tunnelFacts))
	out, err = runSetup(t, root, false, "", "--yes")
	if err != nil && !strings.Contains(err.Error(), "needs you") {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "remove  cloudflare: the Access application of the ssh host name of deploy-a.example.com") {
		t.Errorf("no removal in:\n%s", out)
	}
	ingress, _ := json.Marshal(cf.configs["tunnel-1"]["ingress"])
	if len(cf.apps) != 0 || len(cf.policies) != 0 || len(cf.tokens) != 0 || strings.Contains(string(ingress), "-ssh-") {
		t.Errorf("left: apps %v policies %v tokens %v ingress %s", cf.apps, cf.policies, cf.tokens, ingress)
	}
	if frag, _ := fragmentPath(host); exists(frag) {
		t.Errorf("%s is still there:\n%s", frag, out)
	}
}

// The token of this machine is put right by the next run, and only what is wrong changes: a token
// deleted in Cloudflare is made again, a file with another client ID gets a new secret, a policy
// taken off the application goes back. --plan changes nothing and makes no token.
func TestSetupMachineTokenRepaired(t *testing.T) {
	homeOf(t)
	root := setupApp(t, sshCloudflareNoCI, nil)
	srv := newSetupServer(t, "", factsOf("shop", 9531, tunnelFacts))
	cf := cfSetup(t, "example.com")
	cf.tunnels["tunnel-1"] = "tifa-vps-1234"

	// --plan before anything: no token, no file.
	out, err := runSetup(t, root, false, "", "--plan")
	if err == nil || len(cf.tokens) != 0 || len(cf.policies) != 0 || !strings.Contains(out, "add     cloudflare: a service token for this machine") {
		t.Fatalf("--plan: %v, tokens %v\n%s", err, cf.tokens, out)
	}
	if out, err := runSetup(t, root, false, "", "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	host := cf.apps[0]["domain"].(string)
	frag, _ := fragmentPath(host)
	c, _ := fragmentOf(t, host)
	setFacts(t, srv, factsOf("shop", 9531, tunnelFacts))
	rerun := func(name string) string {
		t.Helper()
		cf.calls = nil
		out, err := runSetup(t, root, false, "", "--yes")
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		return out
	}

	// The file has another client ID: the token keeps its ID and gets a new secret.
	_, text, _, _ := readFragment(frag)
	writeFile(t, frag, strings.Replace(text, c.clientID, "someone-else.access", 1))
	out = rerun("client ID")
	now, _ := fragmentOf(t, host)
	if !slices.Contains(cf.writes(), "zero-trust access service-tokens rotate "+c.tokenID) || now.tokenID != c.tokenID || now.secret == c.secret || now.clientID != c.clientID {
		t.Errorf("client ID: %v %+v\n%s", cf.writes(), now, out)
	}
	c = now

	// The policy was taken off the application: it goes back, without a new secret.
	cf.apps[0]["policies"] = []any{}
	out = rerun("detached")
	if got := policyIDs(cf.apps[0]); len(got) != 1 || strings.Contains(strings.Join(cf.writes(), "\n"), "service-tokens") || !strings.Contains(out, "its policy is attached") {
		t.Errorf("detached: %v %v\n%s", got, cf.writes(), out)
	}

	// The token was deleted in Cloudflare: made again with the same name, and the policy names it.
	cf.tokens = nil
	out = rerun("deleted")
	now, _ = fragmentOf(t, host)
	pols := machinePolicies(cf.fakeAccess, host)
	if len(cf.tokens) != 1 || now.name != c.name || now.tokenID == c.tokenID || len(pols) != 1 || tokenOfPolicy(pols[0]) != now.tokenID {
		t.Errorf("deleted: tokens %v, file %+v, policies %v\n%s", cf.tokens, now, pols, out)
	}

	// The file is gone: a new token with a new name. The old one stays, as setup cannot know it.
	os.Remove(frag)
	out = rerun("no file")
	if now, _ := fragmentOf(t, host); now.name == c.name || len(cf.tokens) != 2 {
		t.Errorf("no file: %+v %v\n%s", now, cf.tokens, out)
	}
}

// This machine through the tunnel, CI direct: setup refuses before it reads or changes anything,
// since TIFA_DEPLOY_HOST would become the ssh host name, which CI cannot reach.
func TestSetupMachineTunnelCIDirect(t *testing.T) {
	homeOf(t)
	root := setupApp(t, "site:\n  url: https://deploy-a.example.com\ndeploy:\n  front: cloudflare\n  connect: cloudflare\n  auto:\n    connect: direct\n", nil)
	srv := newSetupServer(t, "hostname 203.0.113.7\n", factsOf("shop", 9531, tunnelFacts))
	cf := cfSetup(t, "example.com")
	gh := newFakeGH()
	gh.install(t)
	out, err := runSetup(t, root, false, "", "--yes")
	if err == nil || !strings.Contains(err.Error(), "write auto.connect: cloudflare or connect: direct") {
		t.Fatalf("got %v\n%s", err, out)
	}
	if srv.calls() != "" || len(cf.calls) != 0 || len(gh.secrets) != 0 {
		t.Errorf("setup went on: ssh %q, cf %v, secrets %v", srv.calls(), cf.calls, gh.secrets)
	}
}

// This machine direct, CI through the tunnel: CI gets its token, and this machine keeps reaching the
// server as TIFA_DEPLOY_HOST names it, with no token, no file and no block of its own.
func TestSetupMachineDirectCITunnel(t *testing.T) {
	homeOf(t)
	root := setupApp(t, "site:\n  url: https://deploy-a.example.com\ndeploy:\n  front: cloudflare\n  auto:\n    connect: cloudflare\n", map[string]string{".env": "TIFA_DEPLOY_HOST=vps\n"})
	t.Setenv(deployHostEnv, "")
	srv := newSetupServer(t, "", factsOf("shop", 9531, tunnelFacts))
	cf := cfSetup(t, "example.com")
	cf.tunnels["tunnel-1"] = "tifa-vps-1234"
	gh := newFakeGH()
	gh.install(t)
	out, err := runSetup(t, root, false, "", "--yes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	host := gh.secrets[secretHost]
	if !sshHostName.MatchString(host) || gh.secrets[secretCFID] == "" || len(cf.tokens) != 1 || cf.tokens[0]["name"] != accessName("acme/shop") {
		t.Errorf("host %q, tokens %v", host, cf.tokens)
	}
	if frag, _ := fragmentPath(host); exists(frag) || strings.Contains(out, "this machine: a block for") || strings.Contains(out, "a service token for this machine") || strings.Contains(srv.calls(), "check tifa") {
		t.Errorf("this machine was set up for the tunnel:\n%s", out)
	}
	if data, _ := os.ReadFile(filepath.Join(root, ".env")); string(data) != "TIFA_DEPLOY_HOST=vps\n" {
		t.Errorf(".env: %q", data)
	}
	text, _ := os.ReadFile(filepath.Join(root, githubWorkflowPath))
	if !strings.Contains(string(text), "ProxyCommand cloudflared access ssh") {
		t.Errorf("workflow:\n%s", text)
	}
	// A second run has nothing to do, and keeps the ssh host name of CI.
	setFacts(t, srv, factsOf("shop", 9531, tunnelFacts+"ghkey acme/shop\n"))
	cf.calls = nil
	out, _ = runSetup(t, root, false, "", "--yes")
	if len(cf.writes()) != 0 || strings.Contains(out, "  add     ") || strings.Contains(out, "  change  ") || strings.Contains(out, "  remove  ") || gh.secrets[secretHost] != host {
		t.Errorf("a second run wrote %v:\n%s", cf.writes(), out)
	}
}

// A cf logged in with an API token gives no email, which the token of the machine does not need.
func TestSetupCloudflareSSHWithAnAPIToken(t *testing.T) {
	homeOf(t)
	root := setupApp(t, sshCloudflareNoCI, nil)
	newSetupServer(t, "", factsOf("shop", 9531, tunnelFacts))
	cf := cfSetup(t, "example.com")
	cf.tunnels["tunnel-1"] = "tifa-vps-1234"
	cf.email = ""
	out, err := runSetup(t, root, false, "", "--yes")
	if err != nil || len(cf.tokens) != 1 || len(cf.apps) != 1 {
		t.Errorf("%v, tokens %v\n%s", err, cf.tokens, out)
	}
}

// withoutTunnelCheck drops the lines of the check of the tunnel, which a setup whose
// TIFA_DEPLOY_HOST comes from the environment runs each time.
func withoutTunnelCheck(out string) string {
	var keep []string
	for _, l := range strings.Split(out, "\n") {
		if !strings.Contains(l, "this machine: check that ssh reaches") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

// A host with an admin user: the steps of root log in as that user and run through sudo, the
// steps of tifa log in as tifa, ssh gets the host without the user, the plan names whose keys
// tifa gets, and ~/.tifa remembers the host with the user.
func TestSetupAdminUser(t *testing.T) {
	root := setupApp(t, "deploy:\n", nil)
	t.Setenv(deployHostEnv, "ubuntu@vps")
	t.Setenv(tifaHomeEnv, t.TempDir())
	srv := newSetupServer(t, "", freshFacts)
	srv.deny(t)
	out, err := runSetup(t, root, false, "", "--yes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "so setup creates it (home /srv/tifa) with the keys of ubuntu") {
		t.Errorf("plan:\n%s", out)
	}
	if !strings.Contains(srv.calls(), "probe ubuntu\nserver ubuntu\nprobe tifa\napp tifa") {
		t.Errorf("order of calls:\n%s", srv.calls())
	}
	// Each call of ssh is logged with its script, over several lines.
	for _, call := range strings.Split(strings.TrimPrefix(srv.argv(), "-l "), "\n-l ") {
		call = strings.Replace(call, " -o BatchMode=yes", "", 1)
		switch {
		case strings.HasPrefix(call, "ubuntu -- vps sh -c "):
			if !strings.Contains(call, "sudo -n -H sh -c") {
				t.Errorf("a step of root without sudo: %.200s", call)
			}
		case strings.HasPrefix(call, "tifa -- vps sh -c "):
			if strings.Contains(call, "sudo -n") {
				t.Errorf("a step of tifa through sudo: %.200s", call)
			}
		default:
			t.Errorf("ssh got -l %.200s", call)
		}
	}
	servers, err := readServers()
	if err != nil || len(servers) != 1 || servers[0].Host != "ubuntu@vps" || servers[0].Apps[0].Host != "ubuntu@vps" {
		t.Errorf("remembered %+v, %v", servers, err)
	}
}

// root@ is root as before: no sudo, no check of it.
func TestSetupRootUserAsBefore(t *testing.T) {
	root := setupApp(t, "deploy:\n", nil)
	t.Setenv(deployHostEnv, "root@vps")
	srv := newSetupServer(t, "", freshFacts)
	srv.deny(t)
	if out, err := runSetup(t, root, false, "", "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(srv.calls(), "probe root\nserver root\nprobe tifa\napp tifa") || strings.Contains(srv.argv(), "sudo") {
		t.Errorf("calls:\n%s\n%s", srv.calls(), srv.argv())
	}
}

// An admin user without passwordless sudo stops setup at its first look at the server, before
// anything changed, on a new server and on one tifa already logs in to, and the error says what
// is needed.
// A server where neither tifa nor root can log in, as on the images of most clouds, gets an error
// that says to name the user that can log in in front of the host.
func TestSetupRootDeniedNamesAdminUser(t *testing.T) {
	root := setupApp(t, "deploy:\n", nil)
	t.Setenv(deployHostEnv, "vps")
	srv := newSetupServer(t, "", freshFacts)
	srv.deny(t)
	writeFile(t, filepath.Join(srv.dir, "rootdenied"), "")
	out, err := runSetup(t, root, false, "", "--yes")
	if err == nil || !strings.Contains(err.Error(), "When root cannot log in to this server, put the user you log in with in front of the host, such as ubuntu@vps") {
		t.Errorf("got %v\n%s", err, out)
	}
}

func TestSetupAdminWithoutSudo(t *testing.T) {
	for name, facts := range map[string]string{"new": freshFacts, "prepared": factsOf("shop", 80, "")} {
		root := setupApp(t, "deploy:\n", nil)
		t.Setenv(deployHostEnv, "ubuntu@vps")
		srv := newSetupServer(t, "", facts)
		if facts == freshFacts {
			srv.deny(t)
		}
		srv.noSudo(t)
		out, err := runSetup(t, root, false, "", "--yes")
		if err == nil || !strings.Contains(err.Error(), "passwordless sudo") || !strings.Contains(err.Error(), "ubuntu") {
			t.Errorf("%s: got %v\n%s", name, err, out)
		}
		if c := srv.calls(); strings.Contains(c, "server ") || strings.Contains(c, "app ") || strings.Contains(c, "ports ") {
			t.Errorf("%s: something changed:\n%s", name, c)
		}
	}
	// With sudo the check passes, and the prepared server needs nothing more.
	root := setupApp(t, "deploy:\n", nil)
	t.Setenv(deployHostEnv, "ubuntu@vps")
	srv := newSetupServer(t, "", factsOf("shop", 80, ""))
	if out, err := runSetup(t, root, false, "", "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(srv.calls(), "sudocheck ubuntu") {
		t.Errorf("no check of sudo:\n%s", srv.calls())
	}
}

// frontLeftOut starts the tifa.yaml of a test that wants deploy.front left out: every other test
// gets front: none, what a tifa.yaml without it meant before it was needed.
const frontLeftOut = "# front left out\n"

// withFront gives a tifa.yaml of a test front: none when it names no front, and front external
// the port 9527 when it sets no server.addr, which the first port setup picked.
func withFront(yaml string) string {
	if strings.HasPrefix(yaml, frontLeftOut) {
		return strings.TrimPrefix(yaml, frontLeftOut)
	}
	if strings.Contains(yaml, "front: external") && !strings.Contains(yaml, "addr:") {
		if strings.Contains(yaml, "server:\n") {
			yaml = strings.Replace(yaml, "server:\n", "server:\n  addr: \":9527\"\n", 1)
		} else {
			yaml = "server:\n  addr: \":9527\"\n" + yaml
		}
	}
	switch {
	case strings.HasPrefix(yaml, frontLeftOut):
		return strings.TrimPrefix(yaml, frontLeftOut)
	case strings.Contains(yaml, "front:"):
		return yaml
	case strings.Contains(yaml, "deploy:\n"):
		return strings.Replace(yaml, "deploy:\n", "deploy:\n  front: none\n", 1)
	}
	return yaml + "deploy:\n  front: none\n"
}

// writeShopApp writes the go.mod of a test app named shop, and a tifa.yaml with front: none when
// the folder has none: a test of a deploy command needs a front, and most of them do not care which.
func writeShopApp(t *testing.T, root string) {
	t.Helper()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/shop\n\ngo 1.27.0\n")
	if _, err := os.Stat(filepath.Join(root, "tifa.yaml")); err != nil {
		writeFile(t, filepath.Join(root, "tifa.yaml"), "deploy:\n  front: none\n")
	}
}

// A record in the way of the CNAME of the ssh host name stops what needs that name to reach this
// server: the block of the ssh config, the check of the tunnel and the connection secrets of CI.
func TestSetupSSHHostDNSConflict(t *testing.T) {
	homeOf(t)
	root := setupApp(t, "site:\n  url: https://deploy-a.example.com\ndeploy:\n  front: cloudflare\n  connect: cloudflare\n  auto: {}\n", nil)
	srv := newSetupServer(t, "", factsOf("shop", 9531, tunnelFacts))
	cf := cfSetup(t, "example.com")
	cf.tunnels["tunnel-1"] = "tifa-vps-1234"
	gh := newFakeGH()
	gh.install(t)
	if out, err := runSetup(t, root, false, "", "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	host := gh.secrets[secretHost]
	setFacts(t, srv, factsOf("shop", 9531, tunnelFacts+"ghkey acme/shop\n"))
	records := cf.records["example.com"]
	for i, r := range records {
		if r["name"] == host {
			records[i] = map[string]any{"id": "a1", "name": host, "type": "A", "content": "192.0.2.9", "proxied": false}
		}
	}
	delete(gh.vars, varMarker)
	delete(gh.secrets, secretHost)
	delete(gh.secrets, secretKnownHosts)
	cfgPath, _ := sshConfigPath()
	if err := os.Remove(cfgPath); err != nil {
		t.Fatal(err)
	}
	out, err := runSetup(t, root, false, "", "--yes")
	if err == nil || !strings.Contains(out, ". cloudflare: DNS "+host+" CNAME the tunnel, proxied\n     "+host+" has the record A 192.0.2.9") {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "this machine: a block for") || strings.Contains(out, "where CI logs in") {
		t.Errorf("planned what needs the name:\n%s", out)
	}
	if gh.secrets[secretHost] != "" || gh.secrets[secretKnownHosts] != "" {
		t.Errorf("secrets %v", gh.secrets)
	}
	if _, err := os.Stat(cfgPath); err == nil {
		t.Error("the ssh config was written")
	}
}

// While the ssh host name of CI has a record in the way, CI stays as it was: the workflow, the
// secrets and the variables that a working CI over another connection uses are not touched, no
// token or key is made for it, and the plan says why.
func TestSetupSSHHostDNSConflictLeavesCI(t *testing.T) {
	homeOf(t)
	root := setupApp(t, "site:\n  url: https://deploy-a.example.com\ndeploy:\n  front: cloudflare\n  connect: cloudflare\n  auto: {}\n", nil)
	srv := newSetupServer(t, "", factsOf("shop", 9531, tunnelFacts))
	cf := cfSetup(t, "example.com")
	cf.tunnels["tunnel-1"] = "tifa-vps-1234"
	gh := newFakeGH()
	gh.install(t)
	if out, err := runSetup(t, root, false, "", "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	host := gh.secrets[secretHost]
	setFacts(t, srv, factsOf("shop", 9531, tunnelFacts+"ghkey acme/shop\n"))
	for i, r := range cf.records["example.com"] {
		if r["name"] == host {
			cf.records["example.com"][i] = map[string]any{"id": "a1", "name": host, "type": "A", "content": "192.0.2.9", "proxied": false}
		}
	}
	// CI as it works now over another connection: its workflow, secrets and variables.
	workflow := filepath.Join(root, githubWorkflowPath)
	old, _ := os.ReadFile(workflow)
	writeFile(t, workflow, strings.Replace(string(old), "ProxyCommand", "# before\n          ProxyCommand", 1))
	before, _ := os.ReadFile(workflow)
	gh.vars[varTSClient], gh.vars[varTSAudience] = "client", "audience"
	gh.secrets[secretHost], gh.secrets[secretKnownHosts] = "ssh://203.0.113.7:22", "203.0.113.7 ssh-ed25519 AAAA"
	delete(gh.secrets, secretCFID)
	delete(gh.secrets, secretCFSecret)
	delete(gh.secrets, secretSSHKey)
	secrets, vars := maps.Clone(gh.secrets), maps.Clone(gh.vars)
	cf.calls = nil

	out, err := runSetup(t, root, false, "", "--yes")
	if err == nil || !strings.Contains(out, ". github: deploys from GitHub Actions through the tunnel\n     CI stays as it was") {
		t.Fatalf("%v\n%s", err, out)
	}
	after, _ := os.ReadFile(workflow)
	if string(after) != string(before) || !maps.Equal(gh.secrets, secrets) || !maps.Equal(gh.vars, vars) {
		t.Errorf("CI changed: workflow %v, secrets %v, vars %v\n%s", string(after) != string(before), gh.secrets, gh.vars, out)
	}
	for _, w := range cf.writes() {
		if strings.Contains(w, "service-tokens") || strings.Contains(w, "policies") {
			t.Errorf("a token or policy for CI: %s", w)
		}
	}
}

// The app script marks the units of the app as pending from before it writes them until systemd
// runs them, so that a script cut off in between leaves the mark for the next setup to see.
func TestAppScriptMarksUnitsUntilSystemdRunsThem(t *testing.T) {
	root, home, _ := envApp(t, "200")
	prepareFakeServer(t, home)
	tg, err := loadDeployTarget(root, nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	apply := func(move, restart bool) error {
		var out strings.Builder
		if err := tg.ssh(ctx, deployUser, appScript("shop", 9531, "", "", false, false, move, restart, 1, nil), nil, &out, &out); err != nil {
			return fmt.Errorf("%w: %s", err, out.String())
		}
		return nil
	}
	pending := func() bool {
		t.Helper()
		s, err := tg.state(ctx, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		return s.UnitsPending
	}
	if pending() {
		t.Fatal("pending before any script")
	}
	// The ssh drops between the units and the reload.
	writeFile(t, filepath.Join(home, ".run", "reload-fail"), "")
	if err := apply(false, true); err == nil {
		t.Fatal("the script went on without the reload")
	}
	if !pending() {
		t.Error("a script cut off before the reload left no mark")
	}
	if err := os.Remove(filepath.Join(home, ".run", "reload-fail")); err != nil {
		t.Fatal(err)
	}
	// The app restarts and passes its check.
	if err := apply(true, true); err != nil {
		t.Fatal(err)
	}
	if pending() {
		t.Error("the mark stayed after the restart")
	}
	// Nothing to restart: the mark goes once the sockets run.
	writeFile(t, filepath.Join(home, ".run", "reload-fail"), "")
	_ = apply(false, false)
	os.Remove(filepath.Join(home, ".run", "reload-fail"))
	if err := apply(false, false); err != nil {
		t.Fatal(err)
	}
	if pending() {
		t.Error("the mark stayed without a restart")
	}
}
