package ssr

import (
	"context"
	"sync"
	"testing"
)

// tifa dev restarts the app after each edit of its Go code, and loads one VM before the app
// answers, where a built program loads startVMs. The others load when renders need them, so the
// restart does not wait for VMs a page edit rarely uses.
func TestDevPoolLoadsOneVMBeforeItServes(t *testing.T) {
	defer captureLogs(func(string) {})()
	for _, tc := range []struct {
		dev  bool
		want int
	}{{false, 4}, {true, 1}} {
		p, err := NewPool(readBundle, readMap(), testConfig(4), tc.dev)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		if got := p.stats().created; got != tc.want {
			t.Errorf("dev %t: %d VMs loaded, want %d", tc.dev, got, tc.want)
		}
		// Renders at the same time load the others, and none fails.
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				if _, err := p.Render(context.Background(), Input{URL: "/"}); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
	}
}
