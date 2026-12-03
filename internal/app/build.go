package app

import (
	"errors"

	"github.com/ApolloF/syncer/internal/features"
	"github.com/ApolloF/syncer/internal/store"
)

// errNotInBuild is what a feature this build doesn't have answers with (see
// internal/features). Its methods stay bound in every build so the generated
// frontend bindings are the same; the UI hides the feature, so a user only
// meets this text if something else calls it.
var errNotInBuild = errors.New("This feature isn't part of this version of Syncer.")

// FeatureFlags tells the UI which optional parts this build has.
type FeatureFlags struct {
	Mods         bool `json:"mods"`
	GoogleSignIn bool `json:"googleSignIn"`
	Launchers    bool `json:"launchers"`
	Personal     bool `json:"personal"`
}

func buildFeatures() FeatureFlags {
	return FeatureFlags{Mods: features.Mods, GoogleSignIn: features.GoogleSignIn,
		Launchers: features.Launchers, Personal: features.Personal}
}

// errModsOff is what a mod method answers while mod support is off.
var errModsOff = errors.New("Turn on mod support in Settings first.")

// modsOn reports whether mod support is on: the build has it and the user
// turned it on (Settings → Mods, "Find installed mods"; off by default and
// the same on every PC, see meta.ModSettings). While it is off, mod folders
// are paused and left alone, as in a build without mods (see freezeMods).
func modsOn(s store.Settings) bool { return features.Mods && s.FindMods }

// modsErr is the error a mod method answers with when it can't run now.
func modsErr() error {
	if !features.Mods {
		return errNotInBuild
	}
	if !store.LoadSettings().FindMods {
		return errModsOff
	}
	return nil
}

// launcherAPIOn reports whether game launchers may use Syncer's local API
// (Settings → Launchers; on by default).
func launcherAPIOn(s store.Settings) bool { return features.Launchers && !s.NoLauncherAPI }

// hiddenFolder reports whether a synced folder belongs to a feature that is
// off (a mod folder while mod support is off, a launcher's data in a build
// without launchers). Such a folder stays in Syncthing as it is, but isn't
// listed or counted here.
func hiddenFolder(s store.Settings, id string) bool {
	return !modsOn(s) && isMod(s, id) || !features.Launchers && isLauncherData(s, id)
}
