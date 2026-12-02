package main

// tifa deploy env edits the .env of the app on the server: the file the app reads from the folder
// it runs in, /srv/tifa/<app>/shared/.env. It is read as configuration by the app and by nothing
// else: it is not put into the environment of the process or of systemd, so each app keeps its
// own settings. Values come in on the standard input or a hidden prompt, never as an argument, and
// no command prints one.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// bareEnvValue matches a value that needs no quotes in .env.
var bareEnvValue = regexp.MustCompile(`^[A-Za-z0-9_./:@+,=-]*$`)

// envLineName returns the name a line of .env sets, or "" for a blank line, a comment or a line
// that sets nothing.
func envLineName(line string) string {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return ""
	}
	if rest, ok := strings.CutPrefix(line, "export "); ok {
		line = strings.TrimSpace(rest)
	}
	name, _, ok := strings.Cut(line, "=")
	name = strings.TrimSpace(name)
	if !ok || !envName.MatchString(name) {
		return ""
	}
	return name
}

// envLine writes name=value the way the program reads it back: bare when that is safe, else in
// double quotes with \\, \", \n and \t.
func envLine(name, value string) string {
	if bareEnvValue.MatchString(value) && !strings.HasPrefix(value, "=") {
		return name + "=" + value
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`, "\r", `\r`)
	return name + `="` + r.Replace(value) + `"`
}

// withEnv returns the file with name set: the first line of the name is replaced, later lines of
// the same name go, and every other line and comment stays as it is. A new name is appended.
func withEnv(data, name, value string) string {
	lines := splitEnv(data)
	var out []string
	done := false
	for _, l := range lines {
		if envLineName(l) == name {
			if !done {
				out = append(out, envLine(name, value))
				done = true
			}
			continue
		}
		out = append(out, l)
	}
	if !done {
		out = append(out, envLine(name, value))
	}
	return strings.Join(out, "\n") + "\n"
}

// withoutEnv returns the file without the lines that set name, and whether there were any.
func withoutEnv(data, name string) (string, bool) {
	var out []string
	found := false
	for _, l := range splitEnv(data) {
		if envLineName(l) == name {
			found = true
			continue
		}
		out = append(out, l)
	}
	if len(out) == 0 {
		return "", found
	}
	return strings.Join(out, "\n") + "\n", found
}

func splitEnv(data string) []string {
	data = strings.TrimSuffix(strings.ReplaceAll(data, "\r\n", "\n"), "\n")
	if data == "" {
		return nil
	}
	return strings.Split(data, "\n")
}

// envNames lists the names a file sets, in order, once each.
func envNames(data string) []string {
	var names []string
	seen := map[string]bool{}
	for _, l := range splitEnv(data) {
		if n := envLineName(l); n != "" && !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	return names
}

// readEnvBody prints the file, or nothing when it is not there.
const readEnvBody = `f="$HOME/$app/shared/.env"
if [ -f "$f" ]; then cat "$f"; fi
`

// writeEnvBody replaces the file with its input, keeping mode 600, through a temporary file in the
// same folder so the app never reads half a file.
const writeEnvBody = `set -eu
umask 077
d="$HOME/$app/shared"
tmp=$(mktemp "$d/.env.XXXXXX")
trap 'rm -f "$tmp"' EXIT
cat > "$tmp"
chmod 600 "$tmp"
mv "$tmp" "$d/.env"
trap - EXIT
`

// restartBody restarts the app through its socket, as a deploy does, and asks it for healthPath.
// It exits with restartFailed when the check fails.
const restartBody = `set -u
trap '' HUP PIPE
d="$HOME/$app"
unit="tifa-$app"
export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
cd "$d" || exit 1
exec 9>"$d/.lock"
if ! flock -n 9; then echo "tifa: a deploy of $app runs on the server" >&2; exit 1; fi
` + healthCheckFunc + `systemctl --user reset-failed "$unit.socket" "$unit.service" >/dev/null 2>&1
systemctl --user start "$unit.socket" && systemctl --user restart "$unit.service" || exit 1
if check; then exit 0; fi
echo "--- last lines of the log of $app ---"
journalctl --user -u "$unit.service" -n 30 --no-pager -o cat 2>/dev/null
echo "---"
exit 3
`

const restartFailed = 3

// promptSecret reads a value on a terminal without showing it. Tests replace it.
var promptSecret = func(in io.Reader, prompt io.Writer, label string) (string, error) {
	f, ok := in.(*os.File)
	if !ok {
		return "", errors.New("no terminal to ask on")
	}
	flushInput(f)
	fmt.Fprintf(prompt, "%s (hidden): ", label)
	b, err := term.ReadPassword(int(f.Fd()))
	fmt.Fprintln(prompt)
	return string(b), err
}

// stdinReadable says the standard input is a pipe or a file, which a script fills, empty or not.
// A character device such as /dev/null, which coding agents give, is not. On Windows Stat reads
// the kind with GetFileType: a pipe or a disk file is readable, a character device is not. Tests
// replace it.
var stdinReadable = func(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return true
	}
	st, err := f.Stat()
	if err != nil {
		return false
	}
	return st.Mode().IsRegular() || st.Mode()&os.ModeNamedPipe != 0
}

// readEnvValue takes the value from a hidden prompt on a terminal, else from a pipe or a file on
// the standard input, minus one final newline, else from the page.
func readEnvValue(ctx context.Context, in io.Reader, out io.Writer, name string, t deployTarget) (string, error) {
	ask := secretAsk{
		Title:  "Value of " + name,
		For:    t.app + " on " + t.host,
		Why:    fmt.Sprintf("Tifa sets %s in the .env of %s on the server %s, then restarts the app, which reads it as a setting.", name, t.app, t.host),
		Fields: []string{name},
	}
	if !stdinIsTerminal(in) && stdinReadable(in) {
		data, err := io.ReadAll(in)
		if err != nil {
			return "", err
		}
		v := strings.TrimSuffix(string(data), "\n")
		return strings.TrimSuffix(v, "\r"), nil
	}
	values, err := askSecrets(ctx, in, out, ask)
	if err != nil {
		return "", err
	}
	return values[0], nil
}

func (t deployTarget) readEnv(ctx context.Context, stderr io.Writer) (string, error) {
	var out bytes.Buffer
	if err := t.ssh(ctx, deployUser, script(readEnvBody, "app", t.app), nil, &out, stderr); err != nil {
		return "", err
	}
	return out.String(), nil
}

func (t deployTarget) writeEnv(ctx context.Context, content string, stderr io.Writer) error {
	return t.ssh(ctx, deployUser, script(writeEnvBody, "app", t.app), strings.NewReader(content), io.Discard, stderr)
}

// changeEnv applies next in place of old, restarts the app and checks it. When the check fails, the
// old file comes back and the app restarts again.
func changeEnv(ctx context.Context, t deployTarget, s serverState, old, next, summary string, stdout, stderr io.Writer) error {
	if old == next {
		fmt.Fprintf(stdout, "%s: nothing to change\n", summary)
		return nil
	}
	if err := t.writeEnv(ctx, next, stderr); err != nil {
		return err
	}
	if s.Current == "" {
		fmt.Fprintf(stdout, "%s on %s. The app has no release yet, so nothing was restarted.\n", summary, t.host)
		return nil
	}
	restart := func() error {
		err := t.ssh(ctx, deployUser, script(restartBody, "app", t.app, "port", fmt.Sprint(s.Port),
			"health", healthPath, "wait", fmt.Sprint(t.healthWait())), nil, stdout, stderr)
		var exit interface{ ExitCode() int }
		if errors.As(err, &exit) && exit.ExitCode() == restartFailed {
			return errRestartFailed
		}
		return err
	}
	err := restart()
	if err == nil {
		fmt.Fprintf(stdout, "%s on %s, %s restarted and passed its health check\n", summary, t.host, t.app)
		return nil
	}
	if !errors.Is(err, errRestartFailed) {
		return err
	}
	if werr := t.writeEnv(ctx, old, stderr); werr != nil {
		return fmt.Errorf("%s failed its health check, and the old .env could not be put back: %w", t.app, werr)
	}
	if rerr := restart(); rerr != nil {
		return &exitError{code: 1, err: fmt.Errorf("%s failed its health check with the new .env. The old .env is back, and the app fails its check with it too", t.app)}
	}
	return &exitError{code: 1, err: fmt.Errorf("%s failed its health check with the new .env. The old .env is back and the app runs again", t.app)}
}

var errRestartFailed = errors.New("the app failed its health check")

// unitSets refuses name when the units of the app on the server s set it: a variable of the unit
// wins over .env, so the line would change nothing. It says what to change instead. Every unit
// of an app listens on server.addr, the socket of port 80 of an app that serves HTTPS itself on
// server.http_addr, and the service unit sets the names the probe read from it.
func (s serverState) unitSets(app, name string) error {
	switch {
	case name == "SERVER_ADDR" && s.SocketSum != "":
		return fmt.Errorf("the systemd socket of %[1]s sets where it listens, and wins over .env: where %[1]s listens comes from deploy.front in tifa.yaml, and server.addr with front external. Change it there, then run go tool tifa deploy setup", app)
	case name == "SERVER_HTTP_ADDR" && s.HTTPSum != "", strings.HasPrefix(name, "SERVER_TLS_") && slices.Contains(s.UnitEnv, name):
		return fmt.Errorf("the service unit of %s sets %s for the HTTPS it serves itself, and wins over .env: HTTPS comes from site.url in tifa.yaml, and your own certificate from %s and %s on your machine. Change those, then run go tool tifa deploy setup", app, name, ownCertEnv, ownKeyEnv)
	case name == "SERVER_DEBUG_SOCKET" && s.UnitDebugSocket:
		return fmt.Errorf("the service unit of %s sets SERVER_DEBUG_SOCKET, as an older tifa deploy setup wrote it, and wins over .env: run go tool tifa deploy setup once, which moves it into .env, then set it", app)
	case slices.Contains(s.UnitEnv, name):
		return fmt.Errorf("the service unit of %s sets %s, and wins over .env: run go tool tifa deploy setup, which writes the unit as tifa.yaml says", app, name)
	}
	return nil
}

func newDeployEnvCmd(dir *string, host *[]string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "env",
		Short: "Set, remove and list the names in the .env of the app on the server",
		Long: `env edits /srv/tifa/<app>/shared/.env on the server over ssh, the file the app reads from the
folder it runs in. The file is read as configuration by the app only: it is not put into the
environment of the process or of systemd. A value is never an argument and never printed. After a
change the app restarts through its socket and must pass the same health check as a deploy, or the
old file comes back.`,
	}
	load := func(cmd *cobra.Command) ([]deployTarget, error) {
		return loadDeployTargets(*dir, *host, cmd.ErrOrStderr())
	}
	state := func(ctx context.Context, t deployTarget, stderr io.Writer) (serverState, string, error) {
		s, err := t.state(ctx, stderr)
		if err != nil {
			return s, "", err
		}
		if s.Port == 0 {
			return s, "", fmt.Errorf("%s is not on %s yet: run go tool tifa deploy first", t.app, t.host)
		}
		old, err := t.readEnv(ctx, stderr)
		return s, old, err
	}
	// each changes the .env of every server in turn, with change. It stops at a server where that
	// fails, and says which servers have the change already.
	each := func(cmd *cobra.Command, ts []deployTarget, change func(t deployTarget, s serverState, old string) error) error {
		for i, t := range ts {
			s, old, err := state(cmd.Context(), t, cmd.ErrOrStderr())
			if err == nil {
				err = change(t, s, old)
			}
			if err != nil && i > 0 {
				return fmt.Errorf("%s: %w. %s %s the change already", t.host, err, hostNames(ts[:i]), pick(i > 1, "have", "has"))
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	checkName := func(name string) error {
		if strings.Contains(name, "=") {
			return errors.New("give the name only: the value is read from the standard input, a hidden prompt or a page in your browser, so it stays out of your shell history and the process list")
		}
		if !envName.MatchString(name) {
			return fmt.Errorf("%q is not a name .env can hold: letters, digits and underscores, not starting with a digit", name)
		}
		return nil
	}
	set := &cobra.Command{
		Use:   "set NAME",
		Short: "Set NAME in .env to a value read from the standard input, a hidden prompt or a page",
		Long: `set reads the value from a hidden prompt on a terminal, else from a pipe or a file on the
standard input, empty or not. With neither, such as /dev/null, which is what an agent gives, it
opens a page on 127.0.0.1 in the browser and prints its URL: the value is typed there and never
passes through the agent. An app on several servers gets the value on each, one at a time.

An empty input sets an empty value, which turns off a setting that tifa.yaml turns on. set refuses,
before it asks for the value, the names the units of the app on each server set, which would win
over .env: SERVER_ADDR, and with HTTPS served by the app itself SERVER_HTTP_ADDR and the
SERVER_TLS_ names its service unit sets.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkName(args[0]); err != nil {
				return err
			}
			ts, err := load(cmd)
			if err != nil {
				return err
			}
			// Each server first, before a value is asked for: a name its units set is refused.
			for _, t := range ts {
				s, _, err := state(cmd.Context(), t, cmd.ErrOrStderr())
				if err == nil {
					err = s.unitSets(t.app, args[0])
				}
				if err != nil {
					return pickErr(t.several(), fmt.Errorf("%s: %w", t.host, err), err)
				}
			}
			page := ts[0]
			page.host = hostNames(ts)
			value, err := readEnvValue(cmd.Context(), cmd.InOrStdin(), cmd.ErrOrStderr(), args[0], page)
			if err != nil {
				return err
			}
			return each(cmd, ts, func(t deployTarget, s serverState, old string) error {
				return changeEnv(cmd.Context(), t, s, old, withEnv(old, args[0], value), "set "+args[0], cmd.OutOrStdout(), cmd.ErrOrStderr())
			})
		},
	}
	unset := &cobra.Command{
		Use:   "unset NAME",
		Short: "Remove NAME from .env",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkName(args[0]); err != nil {
				return err
			}
			ts, err := load(cmd)
			if err != nil {
				return err
			}
			return each(cmd, ts, func(t deployTarget, s serverState, old string) error {
				next, found := withoutEnv(old, args[0])
				if !found {
					fmt.Fprintf(cmd.OutOrStdout(), "%s is not set in the .env of %s%s\n", args[0], t.app, pick(t.several(), " on "+t.host, ""))
					return nil
				}
				return changeEnv(cmd.Context(), t, s, old, next, "removed "+args[0], cmd.OutOrStdout(), cmd.ErrOrStderr())
			})
		},
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "Print the names set in .env, never the values",
		Long:  "list prints the names set in .env, never the values. For an app on several servers it prints them once, and when the servers differ, the names of each and an error.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ts, err := load(cmd)
			if err != nil {
				return err
			}
			all := make([][]string, len(ts))
			for i, t := range ts {
				_, old, err := state(cmd.Context(), t, cmd.ErrOrStderr())
				if err != nil {
					return pickErr(t.several(), fmt.Errorf("%s: %w", t.host, err), err)
				}
				all[i] = envNames(old)
			}
			for _, names := range all[1:] {
				if !slices.Equal(names, all[0]) {
					for i, t := range ts {
						fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", t.host, strings.Join(all[i], " "))
					}
					return fmt.Errorf("the .env of the servers of %s set different names: set or unset them with tifa deploy env, which changes every server", ts[0].app)
				}
			}
			names := all[0]
			if len(names) == 0 {
				// On stderr: a script that reads the names gets none.
				fmt.Fprintf(cmd.ErrOrStderr(), "no names are set in the .env of %s. To add one: tifa deploy env set NAME\n", ts[0].app)
			}
			for _, n := range names {
				fmt.Fprintln(cmd.OutOrStdout(), n)
			}
			return nil
		},
	}
	cmd.AddCommand(set, unset, list)
	return cmd
}
