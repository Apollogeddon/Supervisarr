package supervisor

import (
	"sync"
	"sync/atomic"
)

// readsAtOnce is how many reads an app gets at a time, as it may run on something small.
const readsAtOnce = 4

// together runs do for 0 to n-1, a few at a time. Once one fails it starts no more, and returns the first error.
func together(n int, do func(i int) error) error {
	errs, slots := make([]error, n), make(chan struct{}, readsAtOnce)
	var failed atomic.Bool
	var all sync.WaitGroup
	for i := range n {
		slots <- struct{}{}
		if failed.Load() {
			break
		}
		all.Go(func() {
			defer func() { <-slots }()
			if errs[i] = do(i); errs[i] != nil {
				failed.Store(true)
			}
		})
	}
	all.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
