package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
)

// needsSetupError is a deploy that cannot go on because the server is not set up for the app. Where
// the developer is at the keyboard, deploy makes the server part of the setup itself (see
// prepareServers). In CI it stops with this message, which says to run setup.
type needsSetupError struct {
	// why says what is missing, without the way out.
	why string
	// then ends the sentence that names setup: what setup does for it.
	then string
	// cause is the error of another step that says it all, instead of why.
	cause error
}

func (e *needsSetupError) Error() string {
	if e.cause != nil {
		return e.cause.Error()
	}
	return e.why + ": run go tool tifa deploy setup" + e.then
}

func (e *needsSetupError) Unwrap() error { return e.cause }

func needSetup(why, then string) error { return &needsSetupError{why: why, then: then} }

// serverNeedsSetup is the error of reading a server of ts whose login of the deploy user failed
// with no reason ssh could name: the user may not exist yet.
func serverNeedsSetup(err error) error {
	var login *sshLoginError
	if errors.As(err, &login) && login.noUser {
		return &needsSetupError{why: fmt.Sprintf("ssh %s@%s cannot log in, and the server may have no user %s yet", login.user, login.host, login.user), cause: err}
	}
	return err
}

// readTargets reads each server of ts and makes the app where it has none yet. The ports of the
// servers must agree. It returns what each server runs and its machine ID.
func readTargets(ctx context.Context, ts []deployTarget, stdout, stderr io.Writer) (states []serverState, machines []string, err error) {
	first := ts[0]
	states = make([]serverState, len(ts))
	machines = make([]string, len(ts))
	for i, t := range ts {
		s, err := t.state(ctx, stderr)
		if err != nil {
			return nil, nil, serverNeedsSetup(err)
		}
		machines[i] = s.Machine
		switch {
		case s.Port == 0 && t.several():
			// The app needs one port on every server, which setup picks with all of them in view.
			return nil, nil, needSetup(fmt.Sprintf("%s is not set up on %s", t.app, t.host), fmt.Sprintf(", which sets up every server of %s", t.app))
		case s.Port == 0:
			if s, err = t.createApp(ctx, s, stdout, stderr); err != nil {
				return nil, nil, err
			}
		case s.UnitsPending:
			// systemd still runs the units from before them, which may not fit tifa.yaml.
			return nil, nil, needSetup(fmt.Sprintf("a setup of %s on %s wrote its systemd units and stopped before systemd ran them", t.app, t.host), ", which finishes them")
		case t.fixedPort != 0 && s.Port != t.fixedPort:
			return nil, nil, needSetup(fmt.Sprintf("%s has port %d on %s, and server.addr says port %d", t.app, s.Port, t.host, t.fixedPort), ", which moves it")
		case i > 0 && s.Port != states[0].Port:
			return nil, nil, needSetup(fmt.Sprintf("%s has port %d on %s and %d on %s", t.app, states[0].Port, first.host, s.Port, t.host), ", which gives it one port on every server")
		}
		states[i] = s
	}
	return states, machines, nil
}

// visitorsGap says why visitors cannot reach the app yet, empty when they can or when the front is
// not on this server. It is what deploy prints as "visitors: none yet", and the part of setup that
// closes it is on the server.
func (t deployTarget) visitorsGap(s serverState) string {
	switch {
	case t.front == "nginx" && !slices.Contains(s.NginxSites, t.app):
		return fmt.Sprintf("%s listens on 127.0.0.1:%d, which only the server reaches, and nginx does not serve it yet", t.app, s.Port)
	case t.front == "none" && !servesVisitors(s.Port):
		return fmt.Sprintf("%s listens on 127.0.0.1:%d, which only the server reaches, and does not serve visitors on port 80 yet", t.app, s.Port)
	}
	return ""
}

// deployMaySetup says deploy may prepare the server itself: it runs on a developer machine. CI
// stops and says what to run, since what it would change is not what was committed.
func deployMaySetup() bool { return !inCI() && os.Getenv(envGitHubActions) != "true" }

// readTargetsPrepared is readServers for a deploy on a developer machine. When the server needs
// setup, or visitors cannot reach the app yet, it makes the plan setup makes for the server and the
// app, shows it, applies it with the consent setup asks for (a yes on a terminal, else --yes), and
// reads the servers again. Cloudflare, GitHub and this machine are left to tifa deploy setup: they
// need cf, gh or a token, and the release does not wait for them. Hardening is never part of it.
func readTargetsPrepared(ctx context.Context, ts []deployTarget, in io.Reader, yes bool, stdout, stderr io.Writer) ([]serverState, []string, error) {
	states, machines, err := readTargets(ctx, ts, stdout, stderr)
	if !deployMaySetup() {
		return states, machines, err
	}
	var need *needsSetupError
	switch {
	case errors.As(err, &need):
	case err == nil:
		if why := ts[0].visitorsGap(states[0]); why != "" && !ts[0].several() {
			need = &needsSetupError{why: why}
		}
	}
	if need == nil {
		return states, machines, err
	}
	why := need.why
	if need.cause != nil {
		why = need.cause.Error()
	}
	fmt.Fprintf(stdout, "The server is not ready for %s: %s.\ndeploy makes it ready with the server part of what tifa deploy setup does.\n\n", ts[0].app, why)
	f := setupFlags{yes: yes, serverOnly: true, fromDeploy: true}
	if err := deploySetupAll(ctx, ts, f, in, stdout, stderr); err != nil {
		return nil, nil, err
	}
	fmt.Fprintln(stdout)
	if ts[0].domain != "" || ts[0].github {
		fmt.Fprintln(stdout, "Cloudflare and GitHub Actions of tifa.yaml are not part of deploy: run go tool tifa deploy setup for them.")
	}
	return readTargets(ctx, ts, stdout, stderr)
}
