package workspace

import (
	"path"
	"slices"
	"strings"

	"github.com/nebari-dev/javo/internal/appfiles"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/podfiles"
	"github.com/nebari-dev/javo/internal/podspec"
	"github.com/nebari-dev/javo/internal/source"
	"github.com/nebari-dev/javo/internal/storage/podstorage"
	"github.com/nebari-dev/javo/internal/workload"
)

// A channel's volume holds the conversations of the agent that works there
// beside the apps it makes. An app it made never has that volume, nor the
// folder the agent works in: one step of its pod, which runs only the
// platform's own program, brings the files of that folder to a folder of the
// app's (internal/appfiles, which says why the agent's own is not mounted).
// While only its owner opens the app that is a folder on the volume, its kept
// folder, so what it writes stays. Once others may, it is the copy its owner
// shared, in an empty home, and nothing it writes reaches the volume: what
// strangers write could fill it.

const (
	// channelVolumeDir is where that step has the channel's volume.
	channelVolumeDir = "/srv/channel"
	// noCopiesVolume is the empty folder over the saved copies in the pod
	// of the channel's agent.
	noCopiesVolume = "no-app-copies"
)

// AppFilesError is why an app made in a Slack channel has no files to start
// from, or none its owner shared (reasons.AppFilesUnavailable).
type AppFilesError struct {
	Why string
	// ShareAgain is set when all it lacks is a copy its owner shared
	// (reasons.AppNeedsSharingAgain).
	ShareAgain bool
}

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
		return &AppFilesError{Why: "others may open it, and its owner has shared no copy of its files", ShareAgain: true}
	}
	return nil
}

// appFilesStep makes the files of the app of in, which was made in a channel,
// ready: its kept folder, or while others may open it its fixed copy. pixi
// says that it runs where pixi is.
func appFilesStep(in Inputs, pixi bool) workload.Unit {
	app := in.App
	argv := []string{"/" + model.ProductName, "app-files", "--volume=" + channelVolumeDir, "--home=" + homeDir, "--scratch=" + podstorage.ScratchDir, "--app=" + app.ID, "--file=" + app.File}
	if pixi {
		argv = append(argv, "--pixi")
	}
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
		argv = append(argv, liveApps(in)...)
	}
	return workload.Unit{
		Name: model.AppFilesContainer, Image: in.Images.Runner.Ref, ReadOnlyRoot: true, Command: argv,
		Mounts: []workload.Mount{
			{Volume: homeVolume, Path: channelVolumeDir, ReadOnly: app.FixedFiles != ""},
			{Volume: podspec.HomeScratchVolume, Path: homeDir},
			{Volume: podstorage.ScratchVolume, Path: podstorage.ScratchDir},
		},
	}
}

func liveApps(in Inputs) (args []string) {
	for _, id := range in.ChannelApps {
		args = append(args, "--live="+id)
	}
	return args
}

// addKept mounts the kept folder of app in the units of s that use its files.
// Every part of its path on the volume is the platform's: no agent can put a
// link there for the kubelet to follow, and the app cannot from inside it.
func addKept(s *workload.Spec, app *model.App, t *model.Template) {
	m := workload.Mount{Volume: homeVolume, SubPath: appfiles.KeptAt(app.ID, app.File), Path: path.Join(homeDir, appfiles.Kept(app.File))}
	if t.Spec.Build == nil { // else it serves what the site copy took
		s.Main.Mounts = append(s.Main.Mounts, m)
	}
	m.ReadOnly = true
	if site := s.Step(source.SiteCopyContainer); site != nil {
		site.Mounts = append(site.Mounts, m)
	}
}

// appEnvStep makes the environment beside the app's file again from its lock
// file, where there is one, for the command to run from. It has what the app
// has and runs as the app does.
func appEnvStep(app workload.Unit) workload.Unit {
	return workload.Unit{
		Name: model.AppEnvContainer, Image: app.Image, Env: app.Env, Dir: app.Dir, Mounts: app.Mounts,
		Command: []string{path.Join(podfiles.Dir, "pod-user.sh"), "bash", "-c", "[ -L .pixi/envs ] || exit 0; exec pixi install --frozen"},
	}
}

// hideCopies puts an empty folder over the saved copies in every unit of s,
// the pod of the channel's agent, that has the volume as its home, and
// answers the step that comes before them: it makes the folder that is
// covered, as the person, who could not write in one the platform made.
func hideCopies(s *workload.Spec, in Inputs) workload.Unit {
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
		Name: model.AppFilesContainer, Image: in.Images.Runner.Ref, ReadOnlyRoot: true,
		Command: append([]string{"/" + model.ProductName, "app-files", "--store", "--volume=" + channelVolumeDir}, liveApps(in)...),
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

// runsPixi reports whether image, which the app of in runs, is the platform's
// with pixi in it.
func runsPixi(in Inputs, image string) bool { return in.Images.Pixi != "" && image == in.Images.Pixi }
