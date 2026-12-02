package toolenv

import (
	"slices"
	"testing"
)

func TestToolDropsTheTargetAndKeepsTheRest(t *testing.T) {
	in := []string{"PATH=/bin", "GOOS=linux", "GOARCH=amd64", "GOARM64=v8.0", "GOWASM=satconv", "GOFLAGS=-mod=mod", "HOME=/h", "GOOSX=1"}
	want := []string{"PATH=/bin", "GOFLAGS=-mod=mod", "HOME=/h", "GOOSX=1"}
	if got := Tool(in); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if len(in) != 8 || in[1] != "GOOS=linux" {
		t.Errorf("the input changed: %q", in)
	}
}
