package model

import "time"

// How a version of an app's code became live.
const (
	// VersionImport is the first version: the app's folder, copied from its
	// owner's home when the app was shared for editing.
	VersionImport = "import"
	// VersionPublish is a draft published to the live app.
	VersionPublish = "publish"
	// VersionRestore is an earlier version brought back.
	VersionRestore = "restore"
)

// AppVersion is one version the live app ran, in its history: the commit,
// how it became live, who did that (By) and, for a published draft, whose
// draft it was (Author) and its name and title.
type AppVersion struct {
	ID     string
	AppID  string
	Commit string
	Kind   string
	By     string
	Author string
	Draft  string
	Title  string
	// RestoredFrom is the commit a restore brought back.
	RestoredFrom string
	At           time.Time
}
