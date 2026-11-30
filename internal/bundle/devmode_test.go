package bundle

import "os"

// testDevRunner runs the tests of tifa dev with the module runner when TIFA_DEV_SSR=runner, as
// tifa dev does.
var testDevRunner = os.Getenv("TIFA_DEV_SSR") == "runner"
