package xray

import "strings"

// CustomVersion is the panel-facing name of the patched Xray build. The
// installed binary reports CustomVersion with its release suffix (for example
// Go26.6.27-1), while the version picker groups them under this name.
const CustomVersion = "Go26.6.27"

// DefaultVersion ships with the installer and is the fallback when the
// release list cannot be fetched; other versions can be switched in the panel.
const DefaultVersion = CustomVersion

func IsCustomVersion(version string) bool {
	return version == CustomVersion || strings.HasPrefix(version, CustomVersion+"-")
}
