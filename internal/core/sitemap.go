package core

// SetSitemap keeps the function of tifa.SetSitemap, a func(*tifa.Ctx) (tifa.Sitemap, error), or
// nil for none. Its type is any because this package cannot name the types of package tifa: the
// server asserts it back. It panics while a server listens, like SetHTTPHandler.
func SetSitemap(f any) {
	wiring.mu.Lock()
	defer wiring.mu.Unlock()
	if wiring.active > 0 {
		panic("tifa: SetSitemap must be called in OnStart, before the server listens")
	}
	wiring.set.sitemap = f
}

// SealedSitemap returns what SetSitemap set, nil for none. A server calls it after
// SealHTTPHandler, which is when SetSitemap starts to panic.
func SealedSitemap() any {
	wiring.mu.Lock()
	defer wiring.mu.Unlock()
	return wiring.set.sitemap
}
