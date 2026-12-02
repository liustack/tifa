package memodisk

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// TestWriteCurve prints how fast write() goes through the page cache for each size of write, as
// the store writes its segments: new files of 64 MiB, appended to, never synced. It runs only with
// MEMODISK_CURVE=1, in MEMODISK_CURVE_DIR or a temporary folder.
func TestWriteCurve(t *testing.T) {
	if os.Getenv("MEMODISK_CURVE") == "" {
		t.Skip("set MEMODISK_CURVE=1 to measure")
	}
	dir := os.Getenv("MEMODISK_CURVE_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	const segment, segments, rounds = 64 << 20, 4, 5
	data := make([]byte, 4<<20)
	for i := range data {
		data[i] = byte(i * 7)
	}
	t.Logf("write size, MB/s (median of %d rounds of %d MiB), min, max", rounds, segment*segments>>20)
	for _, size := range []int{4 << 10, 16 << 10, 64 << 10, 256 << 10, 1 << 20, 4 << 20} {
		var rates []float64
		for r := range rounds {
			var took time.Duration
			for n := range segments {
				path := filepath.Join(dir, fmt.Sprintf("curve-%d-%d.seg", r, n))
				f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
				if err != nil {
					t.Fatal(err)
				}
				start := time.Now()
				for off := 0; off < segment; off += size {
					if _, err := f.Write(data[:size]); err != nil {
						t.Fatal(err)
					}
				}
				took += time.Since(start)
				f.Close()
			}
			rates = append(rates, float64(segment*segments)/took.Seconds()/1e6)
			for n := range segments {
				os.Remove(filepath.Join(dir, fmt.Sprintf("curve-%d-%d.seg", r, n)))
			}
		}
		slices.Sort(rates)
		t.Logf("%7d KiB  %6.0f  %6.0f  %6.0f", size>>10, rates[len(rates)/2], rates[0], rates[len(rates)-1])
	}
}
