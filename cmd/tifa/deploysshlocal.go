package main

// What tifa deploy setup does on the machine of the developer for deploy.connect cloudflare, so the
// ssh of this machine goes through the Cloudflare Tunnel and the server needs no open ssh port
// for anyone. The steps are items of the plan, applied with the answer to the plan:
//
//   - install cloudflared, when it is not on the PATH, with brew or winget. Setup never removes it.
//   - write the file of the ssh host name, which makes ssh run cloudflared with the service token
//     of this machine (deploymachine.go), and the block of the ssh config that includes it.
//   - check that ssh reaches tifa@<ssh host> through the tunnel. Nobody has to do anything for it.
//   - once that works, point TIFA_DEPLOY_HOST at the ssh host, so deploys from this machine go
//     through the tunnel. It changes the .env of the app when the host came from there. When it
//     came from the environment or a flag, setup says what to set and leaves it.
//
// The first setup of a server reaches it by the address the developer gave, as root, since the
// tunnel does not exist yet. The switch comes last, and only after the check passed.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// cloudflaredPage is where Cloudflare lists the installers of cloudflared for every system.
const cloudflaredPage = "https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/"

// tunnelCheckTimeout is how long the check of the tunnel tries, and tunnelCheckWait how long it
// waits between tries. A route, a DNS record and an Access application that setup just made can
// take some seconds to reach every place of Cloudflare. Tests set them.
var (
	tunnelCheckTimeout = time.Minute
	tunnelCheckWait    = 5 * time.Second
)

// cloudflaredManager is the command that installs cloudflared with a package manager of this
// machine: brew on macOS, winget on Windows. It is nil elsewhere, Linux included, where the way
// depends on the distribution.
func cloudflaredManager() []string {
	has := func(name string) bool { _, err := lookProgram(name); return err == nil }
	switch {
	case toolOS == "darwin" && has("brew"):
		return []string{"brew", "install", "cloudflared"}
	case toolOS == "windows" && has("winget"):
		return []string{"winget", "install", "--id", "Cloudflare.cloudflared", "-e"}
	}
	return nil
}

// cloudflaredHow says how the developer installs cloudflared when setup does not.
func cloudflaredHow() string {
	switch toolOS {
	case "darwin":
		return "Install it with brew install cloudflared (https://brew.sh), or from " + cloudflaredPage
	case "windows":
		return "Install it with winget install --id Cloudflare.cloudflared -e, or from " + cloudflaredPage
	}
	return "Install it from " + cloudflaredPage + ", with the package of your distribution"
}

// cloudflaredNow finds cloudflared: on the PATH, or where setup just installed it.
func (r *setupRun) cloudflaredNow() (string, bool) {
	if r.cloudflaredAt != "" {
		return r.cloudflaredAt, true
	}
	p, err := lookProgram("cloudflared")
	return p, err == nil
}

// installCloudflared runs the package manager the plan found and finds the program it put in.
func (r *setupRun) installCloudflared(manager []string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		if err := r.install(ctx, manager[0], manager[1:]...); err != nil {
			return "", fmt.Errorf("%v. To install cloudflared by hand: %s", err, strings.Join(manager, " "))
		}
		// Where the package manager puts it. winget does not change the PATH of this process.
		var at string
		switch toolOS {
		case "darwin":
			if out, err := programOutput(ctx, "brew", "--prefix"); err == nil {
				at = filepath.Join(strings.TrimSpace(string(out)), "bin", "cloudflared")
			}
		case "windows":
			at = filepath.Join(os.Getenv("ProgramFiles(x86)"), "cloudflared", "cloudflared.exe")
		}
		path, err := installed("cloudflared", at)
		if err != nil {
			return "", err
		}
		r.cloudflaredAt = path
		return path, nil
	}
}

// localSSHSteps plans cloudflared and the block of the ssh config for host, and, unless switching
// is false, the check of the tunnel and the move of TIFA_DEPLOY_HOST. It returns false when the
// machine cannot be made ready by setup: the plan then holds what the developer does.
func (r *setupRun) localSSHSteps(p *setupPlan, host string, switching bool) {
	t := r.t
	path, have := r.cloudflaredNow()
	switch manager := cloudflaredManager(); {
	case have:
		p.ok("this machine: cloudflared at " + path)
	case manager != nil:
		p.steps = append(p.steps, planStep{op: opAdd, text: "this machine: install cloudflared with " + strings.Join(manager, " "),
			soft: true, do: r.installCloudflared(manager)})
	default:
		p.cannot("this machine: cloudflared, which ssh runs to reach the server through the tunnel", cloudflaredHow())
		return
	}

	cfgPath, err := sshConfigPath()
	if err != nil {
		p.cannot("this machine: the ssh config for the tunnel", err.Error())
		return
	}
	frag, err := fragmentPath(host)
	if err != nil {
		p.cannot("this machine: the ssh config for the tunnel", err.Error())
		return
	}
	text := fmt.Sprintf("this machine: a block for %s in %s that includes %s, so ssh goes through the tunnel (the other lines of the file stay)", host, cfgPath, shownPath(frag))
	op := opAdd
	same, present, err := sshBlockState(cfgPath, t.app, host, frag)
	if err != nil {
		p.cannot("this machine: the ssh config for the tunnel", err.Error())
		return
	}
	c, fragText, haveToken, err := readFragment(frag)
	if err != nil {
		p.cannot("this machine: the ssh config for the tunnel", err.Error())
		return
	}
	switch {
	case same && have && haveToken && fragText == sshFragment(host, c, path, toolOS):
		p.ok(text)
		op = opOK
	case present || haveToken:
		op = opChange
	}
	if op != opOK {
		p.steps = append(p.steps, planStep{op: op, text: text, soft: true, do: func(context.Context) (string, error) {
			path, ok := r.cloudflaredNow()
			if !ok {
				return "", skipped{"cloudflared is not installed"}
			}
			c, fragText, haveToken, err := readFragment(frag)
			if err != nil {
				return "", err
			}
			if !haveToken {
				return "", skipped{"this machine has no service token yet, see the step of Cloudflare above"}
			}
			if want := sshFragment(host, c, path, toolOS); want != fragText {
				if err := writeFragment(frag, want); err != nil {
					return "", err
				}
			}
			return "", writeSSHBlock(cfgPath, t.app, host, frag)
		}})
	}
	if !switching {
		return
	}
	r.hostSwitchSteps(p, host)
}

// hostSwitchSteps plans the check of the tunnel and the move of TIFA_DEPLOY_HOST to the ssh host,
// with the admin user in front when the host had one.
func (r *setupRun) hostSwitchSteps(p *setupPlan, host string) {
	t := r.t
	value := t.dest.withUser(host)
	if t.dest.name == host {
		p.ok("this machine: TIFA_DEPLOY_HOST is the ssh host, so deploys go through the tunnel")
		return
	}
	// The check runs whatever the source of TIFA_DEPLOY_HOST is: it says whether the tunnel works.
	checked := false
	p.steps = append(p.steps, planStep{op: opAdd, soft: true,
		text: fmt.Sprintf("this machine: check that ssh reaches %s@%s through the tunnel", deployUser, host),
		do: func(ctx context.Context) (string, error) {
			if err := r.checkTunnel(ctx, host); err != nil {
				return "", err
			}
			checked = true
			r.tunnelHost = host
			if t.dest.from != dotenvHostFrom && !t.dest.fromHome {
				// The environment and a flag are not setup's to change: tell the developer, now
				// that there is a tunnel to point at.
				r.hostAdvice = fmt.Sprintf("To deploy from this machine through the tunnel, set TIFA_DEPLOY_HOST=%s (yours comes from the %s, which setup does not change). Then the server needs no open ssh port.", value, t.dest.fromText())
			}
			return "", nil
		}})
	if t.dest.from != dotenvHostFrom {
		return
	}
	p.steps = append(p.steps, planStep{op: opChange, soft: true,
		text: fmt.Sprintf("this machine: TIFA_DEPLOY_HOST in .env, %s -> %s", t.dest.raw, value),
		do: func(context.Context) (string, error) {
			if !checked {
				return "", skipped{"ssh did not reach the server through the tunnel, so deploys keep going to " + t.dest.raw}
			}
			return "", setEnvHost(filepath.Join(t.root, ".env"), value)
		}})
}

// checkTunnel runs ssh to the ssh host through the block of the ssh config, as setup will use it
// from now on, with no terminal to ask on (BatchMode). A failure before ssh got to the server is
// tried again until tunnelCheckTimeout, since what setup just made in Cloudflare may not be
// everywhere yet. What ssh and cloudflared printed in the last try goes to the developer. A try
// that the time limit cuts short printed nothing useful, so when a try before it failed, that one
// is shown instead.
func (r *setupRun) checkTunnel(ctx context.Context, host string) error {
	fmt.Fprintf(r.stdout, "          Checking ssh to %s@%s through the tunnel, for up to %s.\n", deployUser, host, tunnelCheckTimeout)
	deadline := time.Now().Add(tunnelCheckTimeout)
	var failed error // how the last try that ran to its end failed
	var failedSaid string
	for {
		var seen strings.Builder
		try, cancel := context.WithDeadline(ctx, deadline)
		c := exec.CommandContext(try, sshProgram, "-l", deployUser, "-o", "BatchMode=yes", "--", host, "true")
		c.Stdout, c.Stderr = io.Discard, &seen
		c.WaitDelay = sshWaitDelay
		err := c.Run()
		timedOut := errors.Is(try.Err(), context.DeadlineExceeded)
		cancel()
		said := seen.String()
		switch {
		case err == nil:
			return nil
		case strings.Contains(said, "Permission denied"):
			// ssh got to authentication, so the tunnel and the token work and sshd refused the key.
			io.WriteString(r.errOut, said)
			return fmt.Errorf("ssh %s@%s through the tunnel was refused (%v), see above. The service token gets ssh through Cloudflare, and sshd still checks your ssh key: it must be in /srv/tifa/.ssh/authorized_keys. Run go tool tifa deploy setup again once it works", deployUser, host, err)
		case !timedOut && ctx.Err() == nil && time.Now().Add(tunnelCheckWait).Before(deadline):
			failed, failedSaid = err, said
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(tunnelCheckWait):
			}
			continue
		}
		if timedOut && failed != nil {
			err, said, timedOut = failed, failedSaid, false
		}
		io.WriteString(r.errOut, said)
		return r.tunnelFailed(host, err, timedOut)
	}
}

// tunnelFailed says what to look at when ssh did not get through the tunnel: cloudflared then
// prints little more than "websocket: bad handshake", which names none of it.
func (r *setupRun) tunnelFailed(host string, err error, timedOut bool) error {
	what := fmt.Sprintf("failed (%v), see above", err)
	if timedOut {
		what = "had no answer in " + tunnelCheckTimeout.String()
	}
	token := "the service token of this machine"
	frag, _ := fragmentPath(host)
	if c, _, ok, _ := readFragment(frag); ok {
		token = "the service token " + c.name
	}
	return fmt.Errorf("ssh %s@%s through the tunnel %s. Look at %s in Cloudflare Zero Trust, Access, Service credentials: it must be there, not expired, with its policy on the Access application %s. Look at the tunnel on the server: systemctl status tifa-tunnel. And look at cloudflared --version on this machine: a cloudflared release once stopped sending service tokens, and CI uses %s. Deleting %s makes setup start the token of this machine over. Run go tool tifa deploy setup again once it works",
		deployUser, host, what, token, host, cloudflaredVersion, shownPath(frag))
}

// setEnvHost sets TIFA_DEPLOY_HOST in the .env at path, keeping everything else of the file.
func setEnvHost(path, host string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(setDotenvValue(string(data), deployHostEnv, host)), 0o600)
}

// setDotenvValue changes the value of the line that sets name, the last one, which is the one the
// program reads. It touches nothing else: not an export in front, not the quotes around the value,
// not a comment after it, not the line ending of that line or of any other, and not a missing
// final newline. A name that is not set is added at the end.
func setDotenvValue(data, name, value string) string {
	lines := strings.SplitAfter(data, "\n")
	last := -1
	for i, l := range lines {
		if envLineName(strings.TrimRight(l, "\r\n")) == name {
			last = i
		}
	}
	if last < 0 {
		eol := "\n"
		if strings.Contains(data, "\r\n") {
			eol = "\r\n"
		}
		if data != "" && !strings.HasSuffix(data, "\n") {
			data += eol
		}
		return data + envLine(name, value) + eol
	}
	line := lines[last]
	body := strings.TrimRight(line, "\r\n")
	term := line[len(body):]
	lines[last] = replaceEnvValue(body, name, value) + term
	return strings.Join(lines, "")
}

// replaceEnvValue rewrites the value in one line of .env that sets name.
func replaceEnvValue(line, name, value string) string {
	i := strings.Index(line, name)
	j := i + len(name)
	for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
		j++
	}
	j++ // the =
	for j < len(line) && (line[j] == ' ' || line[j] == '\t') {
		j++
	}
	head, v := line[:j], line[j:]
	bare := envLine(name, value)[len(name)+1:]
	switch {
	case strings.HasPrefix(v, `"`):
		end := 1
		for end < len(v) && v[end] != '"' {
			if v[end] == '\\' {
				end++
			}
			end++
		}
		if end < len(v) {
			quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`, "\r", `\r`).Replace(value)
			return head + `"` + quoted + `"` + v[end+1:]
		}
	case strings.HasPrefix(v, "'"):
		if end := strings.IndexByte(v[1:], '\''); end >= 0 && !strings.ContainsAny(value, "'\n") {
			return head + "'" + value + "'" + v[end+2:]
		}
	}
	// A bare value ends at a comment: a # after a space or a tab. The spaces before it stay.
	end := len(v)
	for k := 1; k < len(v); k++ {
		if v[k] == '#' && (v[k-1] == ' ' || v[k-1] == '\t') {
			end = k
			break
		}
	}
	val := strings.TrimRight(v[:end], " \t")
	return head + bare + v[len(val):]
}

// looksLikeSSHHost says host is a name of the kind setup makes for the ssh host of domain, without
// asking Cloudflare for the zone.
func looksLikeSSHHost(host, domain string) bool {
	return domain != "" && (isSSHHost(host, domain, domain) || isSSHHost(host, domain, ""))
}

// tunnelReady says the machine has what a connection to the ssh host through the tunnel needs:
// cloudflared, the block of the ssh config, and the file it includes with a service token.
func (r *setupRun) tunnelReady() bool {
	if _, ok := r.cloudflaredNow(); !ok {
		return false
	}
	path, err := sshConfigPath()
	if err != nil {
		return false
	}
	hosts, err := sshBlocksFor(path, r.t.app, r.t.domain)
	if err != nil || len(hosts) == 0 {
		return false
	}
	frag, err := fragmentPath(r.t.dest.name)
	if err != nil {
		return false
	}
	_, _, ok, err := readFragment(frag)
	return err == nil && ok
}

// machineFirst plans, ahead of everything else, what this machine needs to reach a server that
// the developer already names by its ssh host: another person's setup, or a second run. Without
// it the first ssh of setup could not get through the tunnel. It plans nothing when the target is
// not the ssh host of Cloudflare. It reports that the plan is all there is to say for now: this
// machine cannot reach the server, and setup cannot yet make it able to.
func (r *setupRun) machineFirst(ctx context.Context, p *setupPlan) (stop bool, err error) {
	t := r.t
	if t.connectMode != connCloudflare || !looksLikeSSHHost(t.dest.name, t.domain) {
		return false, nil
	}
	if !r.useCF(ctx) {
		if r.tunnelReady() {
			return false, nil
		}
		p.cannot("this machine: a way to reach "+t.dest.name+" through the tunnel",
			cfNeed()+". Setup then makes a service token for this machine, installs cloudflared, writes the block of your ssh config, and reads the server")
		return true, nil
	}
	zone, err := findZone(ctx, t.domain)
	if err != nil {
		return false, nil
	}
	found, err := findSSHHosts(ctx, "", t.domain, zone.Name)
	if err != nil || found.host != t.dest.name {
		return false, nil
	}
	// A record in the way of the name stops everything that would point at it, this machine
	// too, as in domainSteps: the DNS check comes before the block of the ssh config.
	// The server is not read yet, so its tunnel is not known: the target is the tunnel the CNAME
	// already points at, and a CNAME to some other tunnel is found by domainSteps later.
	target, err := tunnelCNAMETarget(ctx, zone.Name, found.host)
	if err != nil {
		return false, err
	}
	if _, err := ensureDNS(ctx, zone.Name, found.host, target, t.app, false); err != nil {
		var conflict *dnsConflict
		if errors.As(err, &conflict) {
			p.cannot("cloudflare: DNS "+found.host+" CNAME the tunnel, proxied", conflict.Error())
			return true, nil
		}
		return false, err
	}
	r.sshName = found.host
	if !r.machineGetsToken(found.host) {
		return false, nil
	}
	if _, err := r.machineSteps(ctx, p, found.host); err != nil {
		return false, err
	}
	r.localSSHSteps(p, found.host, false)
	if p.todo() > 0 {
		p.then = "Setup plans the rest once this machine can reach the server through the tunnel, and asks again."
	}
	return false, nil
}

// tunnelCNAMETarget returns where a CNAME of host points when that is a Cloudflare tunnel, or "".
func tunnelCNAMETarget(ctx context.Context, zone, host string) (string, error) {
	var records []cfRecord
	if err := cfJSON(ctx, &records, "dns", "records", "list", "-z", zone, "--name", host); err != nil {
		return "", err
	}
	for _, r := range records {
		if r.Type == "CNAME" && strings.HasSuffix(strings.ToLower(r.Content), ".cfargotunnel.com") {
			return r.Content, nil
		}
	}
	return "", nil
}
