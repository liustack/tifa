package main

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liustack/tifa/internal/config"
)

// --ssr of tifa dev picks the server render for one run, over dev.ssr of tifa.yaml, to either
// value, and tifa dev passes it on when it starts again or goes to the background.
func TestDevSSRFlagOverridesTheFile(t *testing.T) {
	for _, tc := range []struct {
		args       []string
		file, want string
	}{
		{nil, "runner", "runner"}, {nil, "bundle", "bundle"},
		{[]string{"--ssr=bundle"}, "runner", "bundle"},
		{[]string{"--ssr", "runner"}, "bundle", "runner"},
	} {
		cmd := newDevCmd()
		if err := cmd.ParseFlags(tc.args); err != nil {
			t.Fatalf("%q: %v", tc.args, err)
		}
		if got := devSSR(cmd, config.Dev{SSR: tc.file}); got != tc.want {
			t.Errorf("%q with file %s: %s, want %s", tc.args, tc.file, got, tc.want)
		}
	}
	for _, v := range []string{"vite", "", "Runner"} {
		if err := newDevCmd().ParseFlags([]string{"--ssr=" + v}); err == nil || !strings.Contains(err.Error(), "runner or bundle") {
			t.Errorf("--ssr=%q: %v", v, err)
		}
	}
	cmd := newDevCmd()
	if err := cmd.ParseFlags([]string{"--ssr=bundle"}); err != nil {
		t.Fatal(err)
	}
	if got := restartArgs(cmd, "127.0.0.1:1"); !slices.Contains(got, "--ssr=bundle") {
		t.Errorf("restartArgs = %q, want --ssr=bundle", got)
	}
	if got := forwardArgs(cmd); !slices.Contains(got, "--ssr=bundle") {
		t.Errorf("forwardArgs = %q, want --ssr=bundle", got)
	}
}

// tifa dev picks its server render as it starts. When dev.ssr of tifa.yaml changes to the other one
// while it runs, it says to start it again, once, and lists it in tifa errors until the two agree.
// With --ssr the file does not matter.
func TestDevWarnsWhenDevSSRChanges(t *testing.T) {
	dir := apiApp(t)
	var out strings.Builder
	p := &devPipeline{root: dir, warn: &out, ssr: "runner"}
	tifaYAML := filepath.Join(dir, "tifa.yaml")
	writeFile(t, tifaYAML, "dev:\n  ssr: bundle\n")
	for range 2 {
		if err := p.checkDevSSR(); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Count(out.String(), "dev.ssr is bundle"); got != 1 || !strings.Contains(out.String(), "start tifa dev again") {
		t.Fatalf("printed %d times:\n%s", got, out.String())
	}
	if w := strings.Join(p.Warnings(), "\n"); !strings.Contains(w, "dev.ssr is bundle") {
		t.Errorf("Warnings: %q", w)
	}
	writeFile(t, tifaYAML, "dev:\n  ssr: runner\n")
	if err := p.checkDevSSR(); err != nil || len(p.Warnings()) != 0 {
		t.Errorf("back to runner: %v, %q", err, p.Warnings())
	}
	writeFile(t, tifaYAML, "dev:\n  ssr: bundle\n")
	p = &devPipeline{root: dir, warn: &out, ssr: "runner", ssrFlag: true}
	if err := p.checkDevSSR(); err != nil || len(p.Warnings()) != 0 {
		t.Errorf("with --ssr: %v, %q", err, p.Warnings())
	}
}
