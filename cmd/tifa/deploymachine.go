package main

// With deploy.connect cloudflare, each machine that deploys reaches the ssh of the server through
// the Cloudflare Tunnel with an Access service token of its own, as CI does with the token of the
// repository. Nothing waits for a person: no login in the browser, no code by email.
//
// tifa deploy setup makes the token with the cf of the person, named for the ssh host name and
// the machine, tifa-machine-<ssh host>-<machine>-<random>, and a policy of the same name that lets
// in that token and nothing else, attached to the Access application of the ssh host name. The
// random part keeps two machines with the same host name apart. The tokens of other machines and
// of CI are not touched.
//
// cloudflared takes a service token only as flags or environment variables, never from a file, so
// the secret is in the ProxyCommand of a Host block. That block lives in a file of its own,
// ~/.tifa/ssh/<ssh host>.conf with mode 0600, and ~/.ssh/config only includes it: the secret
// stays out of a file that people share and keep in dotfiles repositories. The file also names
// the token and its ID, which is how setup finds the token again.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// machinePrefix starts the names of the service tokens and policies of the machines that reach the
// ssh host name host.
func machinePrefix(host string) string { return "tifa-machine-" + host + "-" }

// machineHostname is the name of this machine. Tests replace it.
var machineHostname = os.Hostname

// machineRandom is how many characters the random part of a token name has: 6 of 32 symbols.
const machineRandom = 6

// machineLabel is the short host name of this machine, in the characters of a DNS label, so a
// person who reads the list of tokens in Cloudflare knows which machine one is.
func machineLabel() string {
	name, _ := machineHostname()
	name, _, _ = strings.Cut(strings.ToLower(name), ".")
	label := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, name)
	label = strings.Trim(label, "-")
	if len(label) > 24 {
		label = strings.TrimRight(label[:24], "-")
	}
	if label == "" {
		return "machine"
	}
	return label
}

// newMachineName names a new token of this machine for host.
func newMachineName(host string) (string, error) {
	random := make([]byte, machineRandom)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	for i, b := range random {
		random[i] = sshHostAlphabet[b%32]
	}
	return machinePrefix(host) + machineLabel() + "-" + string(random), nil
}

// shownMachineName is the name of a token that a plan is yet to make: its random part is drawn
// again by every run.
func shownMachineName(host string) string {
	return machinePrefix(host) + machineLabel() + "-<random>"
}

// machineCreds is what the file of this machine holds of its token.
type machineCreds struct {
	// name and tokenID name the token in Cloudflare, and clientID and secret are what cloudflared
	// presents.
	name, tokenID, clientID, secret string
}

// fragmentPath is the file that holds the Host block of host with the secret of this machine.
func fragmentPath(host string) (string, error) {
	dir, err := tifaHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "ssh", host+".conf"), nil
}

// fragmentTokenLine starts the line of the file that names the token and its ID.
const fragmentTokenLine = "# tifa-token "

// sshFragment is the text of the file of host, with the line endings of the system.
func sshFragment(host string, c machineCreds, cloudflared, goos string) string {
	lines := []string{
		"# Written by tifa deploy setup: ssh to " + host + " goes through the Cloudflare tunnel with the",
		"# Access service token of this machine. This file holds its secret: keep it to yourself.",
		fragmentTokenLine + c.name + " " + c.tokenID,
		"Host " + host,
		"  ProxyCommand " + proxyProgram(cloudflared, goos) + " access ssh --hostname %h --service-token-id " + c.clientID + " --service-token-secret " + c.secret,
		"  StrictHostKeyChecking accept-new",
	}
	eol := fileEOL("", goos)
	return strings.Join(lines, eol) + eol
}

// parseFragment reads the token back from the text of a file. A file without all four is not one
// setup can use.
func parseFragment(text string) (machineCreds, bool) {
	var c machineCreds
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(line, fragmentTokenLine); ok {
			if f := strings.Fields(rest); len(f) == 2 {
				c.name, c.tokenID = f[0], f[1]
			}
		}
		if _, flags, ok := strings.Cut(line, " --service-token-id "); ok && strings.HasPrefix(line, "ProxyCommand ") {
			if f := strings.Fields(flags); len(f) == 3 && f[1] == "--service-token-secret" {
				c.clientID, c.secret = f[0], f[2]
			}
		}
	}
	return c, c.name != "" && c.tokenID != "" && c.clientID != "" && c.secret != ""
}

// readFragment reads the file at path: its token, its text, and whether it holds a token.
func readFragment(path string) (machineCreds, string, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return machineCreds{}, "", false, nil
	}
	if err != nil {
		return machineCreds{}, "", false, err
	}
	c, ok := parseFragment(string(data))
	return c, string(data), ok, nil
}

// writeFragment writes the file with mode 0600, in a folder that is made with 0700. A file that was
// there with another mode gets 0600 too: it holds a secret.
func writeFragment(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// credChars are the characters cf gives in a client ID and a secret, and the only ones that go
// into a ProxyCommand without quoting: ssh would read a % or a space there.
var credChars = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// cfToken is a service token as cf lists it. The list never has the secret.
type cfToken struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ClientID  string `json:"client_id"`
	ExpiresAt string `json:"expires_at"`
}

// serviceTokensNamed lists the service tokens called name.
func serviceTokensNamed(ctx context.Context, name string) ([]cfToken, error) {
	listed, err := cfPages[cfToken](ctx, "zero-trust", "access", "service-tokens", "list", "--name", name)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(listed, func(t cfToken) bool { return t.Name != name }), nil
}

// machineRenewBefore is how long before it expires a token is renewed.
const machineRenewBefore = 30 * 24 * time.Hour

// expiresSoon says the token ends within machineRenewBefore. A token that does not expire has no
// date, or one far ahead.
func (t cfToken) expiresSoon(now time.Time) (bool, error) {
	if t.ExpiresAt == "" {
		return false, nil
	}
	at, err := time.Parse(time.RFC3339, t.ExpiresAt)
	if err != nil {
		return false, fmt.Errorf("cf gave the service token %s an end date tifa cannot read, %q", t.Name, t.ExpiresAt)
	}
	return at.Before(now.Add(machineRenewBefore)), nil
}

// machineGetsToken decides whether setup gives this machine a service token of its own for the ssh
// host name host, with the file and the block of the ssh config that use it. It is the one place
// that decides it: today every machine that runs setup with deploy.connect cloudflare gets one.
func (r *setupRun) machineGetsToken(host string) bool {
	return r.t.connectMode == connCloudflare && host != ""
}

// machineState is what Cloudflare and the file of this machine hold of its token for host.
type machineState struct {
	creds machineCreds
	// have says the file holds a token, and text is the file as it is.
	have bool
	text string
	// token is the token of the file in Cloudflare, with the same client ID. Nil when there is
	// none, and then the token is made or gets a new secret.
	token *cfToken
	// soon says the token expires within machineRenewBefore.
	soon bool
	// attached says the policy of the token lets in that token and is on the application.
	attached bool
}

// readMachineState reads it, and changes nothing.
func readMachineState(ctx context.Context, host, path string) (machineState, error) {
	var s machineState
	var err error
	if s.creds, s.text, s.have, err = readFragment(path); err != nil || !s.have {
		return s, err
	}
	tokens, err := serviceTokensNamed(ctx, s.creds.name)
	if err != nil {
		return s, err
	}
	for i, t := range tokens {
		if t.ID == s.creds.tokenID && t.ClientID == s.creds.clientID {
			s.token = &tokens[i]
		}
	}
	if s.token == nil {
		return s, nil
	}
	if s.soon, err = s.token.expiresSoon(time.Now()); err != nil {
		return s, err
	}
	if _, how, err := ensureTokenPolicy(ctx, s.creds.name, s.token.ID, false); err != nil || how != "already there" {
		return s, err
	}
	pol, err := policyByName(ctx, s.creds.name)
	if err != nil || pol == nil {
		return s, err
	}
	how, err := ensureSSHApp(ctx, host, pol.ID, false)
	s.attached = how == "already there"
	return s, err
}

// machineSteps plans the service token of this machine for host: right when the file of this
// machine names a token Cloudflare has, with the same client ID, that does not expire within 30
// days and whose policy is on the Access application of host. Otherwise the step makes the token,
// or gives it a new secret, renews it, and attaches its policy, and writes the file. It reports
// whether the step lets this machine in, so the route may be published.
func (r *setupRun) machineSteps(ctx context.Context, p *setupPlan, host string) (bool, error) {
	path, err := fragmentPath(host)
	if err != nil {
		p.cannot("cloudflare: the service token of this machine for "+host, err.Error())
		return false, nil
	}
	s, err := readMachineState(ctx, host, path)
	if err != nil {
		return false, err
	}
	shown := shownPath(path)
	if s.have && s.token != nil && !s.soon && s.attached {
		p.ok(fmt.Sprintf("cloudflare: the Access application of %s admits this machine, with its service token %s", host, s.creds.name))
		return true, nil
	}
	name := s.creds.name
	if !s.have {
		if name, err = newMachineName(host); err != nil {
			return false, err
		}
		text := fmt.Sprintf("cloudflare: a service token for this machine, %s, which the Access application of %s admits. Its secret goes into %s and nowhere else", shownMachineName(host), host, shown)
		done := strings.Replace(text, shownMachineName(host), name, 1)
		p.steps = append(p.steps, planStep{op: opAdd, text: text, done: func() string { return done },
			do: func(ctx context.Context) (string, error) { return r.applyMachineToken(ctx, host, path, name) }})
		return true, nil
	}
	var why string
	switch {
	case s.token == nil:
		why = "Cloudflare has no token with the ID and client ID of " + shown + ", so it gets a new secret, or is made again"
	case s.soon:
		why = "it expires on " + s.token.ExpiresAt + ", so it is renewed"
	default:
		why = "its policy is attached"
	}
	p.add(opChange, fmt.Sprintf("cloudflare: the Access application of %s admits this machine, with its service token %s: %s", host, name, why),
		func(ctx context.Context) (string, error) { return r.applyMachineToken(ctx, host, path, name) })
	return true, nil
}

// applyMachineToken makes the token called name right and writes the file at path. A new secret is
// written to the file before anything else, so a failure after it does not lose it.
func (r *setupRun) applyMachineToken(ctx context.Context, host, path, name string) (string, error) {
	c, _, have, err := readFragment(path)
	if err != nil {
		return "", err
	}
	tokens, err := serviceTokensNamed(ctx, name)
	if err != nil {
		return "", err
	}
	var token *cfToken
	for i, t := range tokens {
		if have && c.name == name && t.ID == c.tokenID && t.ClientID == c.clientID {
			token = &tokens[i]
		}
	}
	var did []string
	cloudflared, ok := r.cloudflaredNow()
	if !ok {
		cloudflared = "cloudflared" // the step that installs it writes the file again with its path
	}
	if token == nil {
		clientID, secret, tokenID, how, err := renewServiceToken(ctx, name)
		if err != nil {
			return "", err
		}
		if !credChars.MatchString(clientID) || !credChars.MatchString(secret) || !credChars.MatchString(tokenID) {
			return "", errors.New("cf gave a client ID or secret of the service token with characters ssh would read in a ProxyCommand")
		}
		c = machineCreds{name: name, tokenID: tokenID, clientID: clientID, secret: secret}
		if err := writeFragment(path, sshFragment(host, c, cloudflared, toolOS)); err != nil {
			return "", err
		}
		did = append(did, how+" "+name)
		if i := slices.IndexFunc(tokens, func(t cfToken) bool { return t.ID == tokenID }); i >= 0 {
			token = &tokens[i] // a token that got a new secret keeps its end date
		}
	}
	if token != nil {
		soon, err := token.expiresSoon(time.Now())
		if err != nil {
			return "", err
		}
		if soon {
			if _, err := runCF(ctx, "zero-trust", "access", "service-tokens", "refresh", token.ID); err != nil {
				return "", err
			}
			did = append(did, "renewed")
		}
	}
	policyID, _, err := ensureTokenPolicy(ctx, name, c.tokenID, true)
	if err != nil {
		return "", err
	}
	if how, err := ensureSSHApp(ctx, host, policyID, true); err != nil {
		return "", err
	} else if how != "already there" {
		did = append(did, "policy attached")
	}
	if text := sshFragment(host, c, cloudflared, toolOS); !have || text != sshFragmentOf(path) {
		if err := writeFragment(path, text); err != nil {
			return "", err
		}
	}
	return strings.Join(did, ", "), nil
}

// sshFragmentOf is the text of the file at path, or "".
func sshFragmentOf(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

// shownPath is a path for a sentence: under the home folder it starts with ~/.
func shownPath(path string) string {
	if home, err := os.UserHomeDir(); err == nil {
		if rel, err := filepath.Rel(home, path); err == nil && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
			return "~/" + filepath.ToSlash(rel)
		}
	}
	return path
}

// machineFragments lists the files of this machine for the ssh host names of domain.
func machineFragments(domain string) ([]string, error) {
	dir, err := tifaHome()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(dir, "ssh"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if host, ok := strings.CutSuffix(e.Name(), ".conf"); ok && !e.IsDir() && looksLikeSSHHost(host, domain) {
			out = append(out, filepath.Join(dir, "ssh", e.Name()))
		}
	}
	return out, nil
}

// localSSHFor lists what this machine holds for the ssh host names of domain: the hosts of the
// blocks of app in the ssh config at cfgPath, and the files of the tokens.
func localSSHFor(cfgPath, app, domain string) (hosts, files []string, err error) {
	if hosts, err = sshBlocksFor(cfgPath, app, domain); err != nil {
		return nil, nil, err
	}
	files, err = machineFragments(domain)
	return hosts, files, err
}

// localSSHText names them for a step that removes them.
func localSSHText(cfgPath, app string, hosts, files []string) string {
	var parts []string
	if len(hosts) > 0 {
		parts = append(parts, "the block of tifa "+app+" in "+cfgPath)
	}
	for _, f := range files {
		parts = append(parts, shownPath(f)+" with the secret of the service token of this machine")
	}
	return "this machine: " + strings.Join(parts, ", and ") + ", which tifa wrote"
}

// removeLocalSSH deletes the blocks of app for domain from the ssh config, and the files of the
// tokens. The token in Cloudflare goes with the Access application, in removeSSHAccess.
func removeLocalSSH(cfgPath, app, domain string) error {
	if _, err := removeSSHBlocks(cfgPath, app, domain); err != nil {
		return err
	}
	files, err := machineFragments(domain)
	if err != nil {
		return err
	}
	for _, f := range files {
		if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
