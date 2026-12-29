// Package agentsmd is the standard image's generated /AGENTS.md: a link
// to Generated, which holds the image's text (Static) and, after Marker, a
// section Iwato writes (the sandbox's URLs).
package agentsmd

const (
	Static = "/etc/iwato/AGENTS.md"
	// Directly in the home: a directory on the way (a dotfiles link,
	// another owner) could keep the writers out and leave /AGENTS.md
	// dangling.
	GeneratedRel = ".iwato-agents.md"
	Generated    = "/home/dev/" + GeneratedRel
	Marker       = "<!-- iwato: generated section -->"
)
