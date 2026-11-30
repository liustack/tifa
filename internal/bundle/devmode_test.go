package bundle

import "github.com/liustack/tifa/internal/config"

// testDevRunner runs the tests of tifa dev with the server render tifa dev picks by default, see
// dev.ssr.
var testDevRunner = config.Default().Dev.SSR == "runner"
