//go:build !personal

package features

// The public release: mods and the launcher API are in it, each behind a
// setting (mod support is off by default, see app.modsOn); signing in to
// Google needs an OAuth client only the personal build is made with.
const (
	Mods         = true
	GoogleSignIn = false
	Launchers    = true
	Personal     = false
)
