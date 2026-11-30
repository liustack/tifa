package main

// testDevRunner runs the tests of tifa dev with the module runner when TIFA_DEV_SSR=runner, as
// tifa dev does.
var testDevRunner = func() bool {
	runner, err := devSSRRunner()
	if err != nil {
		panic(err)
	}
	return runner
}()
