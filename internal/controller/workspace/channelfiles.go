package workspace

import (
	"path"
	"slices"
	"strings"

	"github.com/nebari-dev/javo/internal/appfiles"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/podspec"
	"github.com/nebari-dev/javo/internal/workload"
)

// A channel's volume holds the conversations of the agent that works there
// beside the apps it makes. An app it made never has that volume: one step
// of its pod, which runs only the platform's own program, copies the app's
// folder to an empty folder, and that is the app's home (internal/appfiles).

const (
	// channelVolumeDir is where that step has the channel's volume.
	channelVolumeDir = "/srv/channel"
	// noCopiesVolume is the empty folder over the saved copies in the pod
	// of the channel's agent.
	noCopiesVolume = "no-app-copies"
)

// AppFilesError is why an app made in a Slack channel has no files to start
// from, or none its owner shared (reasons.AppFilesUnavailable).
type AppFilesError struct{ Why string }

func (e *AppFilesError) Error() string { return e.Why }

// usesChannelFiles reports whether app, which was made in a channel, opens
// something on that channel's volume.
func usesChannelFiles(app *model.App) bool { return app.Source == nil && app.File != "" }

// ChannelAppProblem is why app, from template t, cannot start as what it is:
// an app made in a Slack channel, which has a folder of its own and, once
// others may open it, runs only what its owner shared. Nil for any other app.
// The gateway asks it before it makes one, or lets others open it.
func ChannelAppProblem(app *model.App, t *model.Template) error {
	if !model.MadeInChannel(app, t) || app.Source != nil {
		return nil
	}
	shared := !app.Sharing.OwnerOnly()
	switch {
	case app.File == "" && !t.Spec.UserImage:
		return &AppFilesError{Why: "it names no file, and it must be in a folder of its own, such as votes/app.py"}
	case app.File != "" && appfiles.Check(app.File) != nil:
		return &AppFilesError{Why: appfiles.Check(app.File).Error()}
	case shared && t.Spec.UserImage && !strings.Contains(app.Image, "@sha256:"):
		// Whoever can push the tag would change what others see.
		return &AppFilesError{Why: "others may open it, so its image must be named by its digest (name@sha256:...), which nobody can change"}
	case shared && usesChannelFiles(app) && app.FixedFiles == "":
		return &AppFilesError{Why: "others may open it, and there is no copy of its files that its owner shared: stop sharing it, look at it, and share it again"}
	}
	return nil
}

// appFilesStep gives the app of in, which was made in a channel, a copy of
// its folder as its home: its fixed copy while others may open it, else the
// folder as it is now.
func appFilesStep(in Inputs) workload.Unit {
	app := in.App
	argv := []string{"/" + model.ProductName, "app-files", "--volume=" + channelVolumeDir, "--home=" + homeDir, "--app=" + app.ID, "--file=" + app.File}
	if app.FixedFiles != "" {
		argv = append(argv, "--copy="+app.FixedFiles)
	} else {
		if in.Maker != nil {
			if own, ok := strings.CutPrefix(containerPlaces.lockFolder(in.Maker), homeDir+"/"); ok {
				argv = append(argv, "--never="+own)
			}
		}
		for _, f := range in.ChannelFiles {
			argv = append(argv, "--other="+f)
		}
		for _, id := range in.ChannelApps {
			argv = append(argv, "--live="+id)
		}
	}
	return workload.Unit{
		Name: model.AppFilesContainer, Image: in.Images.Runner.Ref, ReadOnlyRoot: true, Command: argv,
		Mounts: []workload.Mount{
			{Volume: homeVolume, Path: channelVolumeDir, ReadOnly: app.FixedFiles != ""},
			{Volume: podspec.HomeScratchVolume, Path: homeDir},
		},
	}
}

// hideCopies puts an empty folder over the saved copies in every unit of s,
// the pod of the channel's agent, that has the volume as its home, and
// answers the step that comes before them: it makes the folder that is
// covered, as the person, who could not write in one the platform made.
func hideCopies(s *workload.Spec, runner string) workload.Unit {
	over := workload.Mount{Volume: noCopiesVolume, Path: path.Join(homeDir, appfiles.Store), ReadOnly: true}
	hide := func(u *workload.Unit) {
		if slices.ContainsFunc(u.Mounts, func(m workload.Mount) bool { return m.Volume == homeVolume && m.Path == homeDir }) {
			u.Mounts = append(u.Mounts, over)
		}
	}
	hide(&s.Main)
	for i := range s.Steps {
		hide(&s.Steps[i])
	}
	s.Volumes = append(s.Volumes, workload.Volume{Name: noCopiesVolume})
	return workload.Unit{
		Name: model.AppFilesContainer, Image: runner, ReadOnlyRoot: true,
		Command: []string{"/" + model.ProductName, "app-files", "--store", "--volume=" + channelVolumeDir},
		Mounts:  []workload.Mount{{Volume: homeVolume, Path: channelVolumeDir}},
	}
}

// channelMark is what the layout fingerprint of an app of a channel has
// more than another's: pods made before its apps had a home of their own, or
// before its agent was kept from the copies, are replaced, and so is one
// that starts from another copy.
func channelMark(app *model.App, t *model.Template) string {
	switch {
	case app.Channel == "":
		return ""
	case model.MadeInChannel(app, t):
		return " own folder " + app.FixedFiles
	}
	return " no copies"
}
