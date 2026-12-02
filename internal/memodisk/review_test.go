package memodisk

import (
	"sync"
	"testing"
)

// Two Close calls at once close the store once.
func TestCloseTwiceAtOnce(t *testing.T) {
	for range 200 {
		s, err := Open(testOptions(memoDir(t)))
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		for range 2 {
			wg.Go(func() {
				<-start
				s.Close()
			})
		}
		close(start)
		wg.Wait()
	}
}
