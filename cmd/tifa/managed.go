package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// inCI reports whether a CI service runs the command. GitHub Actions, GitLab CI, CircleCI,
// Buildkite and most others set CI. There a command changes no file of the app and installs
// nothing: CI checks what was committed, and what it would change is lost when the job ends.
func inCI() bool {
	v := os.Getenv("CI")
	return v != "" && v != "false" && v != "0"
}

// bringAlong brings what Tifa manages in the app at root to the Tifa of go.mod, which is the tifa
// that runs: the pinned packages of package.json, installed after a change, and the skill and the
// managed block of AGENTS.md when the app has either. It prints each change. In CI it changes
// nothing and fails with what is behind and how to bring it along.
func bringAlong(root string, out, errOut io.Writer) error {
	if err := bringPins(root, out, errOut); err != nil {
		return err
	}
	return bringAgentFiles(root, out)
}

// bringPins sets the versions of package.json that are behind the pins of this Tifa (see setPins)
// and installs. An app without package.json has no pages and nothing to do.
func bringPins(root string, out, errOut io.Writer) error {
	file := filepath.Join(root, "package.json")
	data, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	pins, err := pinnedPackages()
	if err != nil {
		return err
	}
	updated, changes, _, err := setPins(data, pins, tifaChecksVersionOf)
	if err != nil || len(changes) == 0 {
		return err
	}
	if inCI() {
		var list []string
		for _, c := range changes {
			list = append(list, fmt.Sprintf("%s %s (Tifa: %s)", c.Name, c.From, c.To))
		}
		return fmt.Errorf("package.json has other versions than the Tifa in go.mod is tested with: %s. On your machine go tool tifa check or go tool tifa dev sets them and installs. Commit package.json and the lock file", strings.Join(list, ", "))
	}
	if err := os.WriteFile(file, updated, 0o644); err != nil {
		return err
	}
	for _, c := range changes {
		fmt.Fprintf(out, "package.json: %s %s -> %s, the version this Tifa is tested with\n", c.Name, c.From, c.To)
	}
	install, _, _ := installCommand(root, nil)
	fmt.Fprintf(out, "==> %s\n", install)
	fields := strings.Fields(install)
	if err := runIn(root, out, errOut, nil, fields[0], fields[1:]...); err != nil {
		return fmt.Errorf("%s failed after package.json was set to the versions of this Tifa: %w", install, err)
	}
	return nil
}

// bringAgentFiles writes the skill and the managed block of AGENTS.md again when they are out of
// date and the app has either. An app that has neither chose not to, and is left alone. A block
// that cannot be read, such as one with a marker missing, gets a note: tifa agents says what is
// wrong.
func bringAgentFiles(root string, out io.Writer) error {
	if !hasAgentFiles(root) {
		return nil
	}
	plan, err := planAgents(root, defaultSkillsDir)
	if err != nil {
		fmt.Fprintf(out, "note: the agent files were not checked: %v. Run: go tool tifa agents\n", err)
		return nil
	}
	if len(plan.files) == 0 {
		return nil
	}
	if inCI() {
		var list []string
		for _, c := range plan.files {
			list = append(list, c.rel)
		}
		return fmt.Errorf("the agent files are out of date for the Tifa in go.mod: %s. On your machine go tool tifa check or go tool tifa dev writes them again (or go tool tifa agents). Commit them", strings.Join(list, ", "))
	}
	for _, c := range plan.files {
		if err := c.apply(root); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s: %s for this Tifa\n", c.rel, c.what)
	}
	return nil
}

// hasAgentFiles reports whether the app at root has the skill or the managed block of AGENTS.md.
func hasAgentFiles(root string) bool {
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(defaultSkillsDir))); err == nil {
		return true
	}
	text, err := os.ReadFile(filepath.Join(root, "AGENTS.md"))
	return err == nil && strings.Contains(string(text), beginMarker)
}
