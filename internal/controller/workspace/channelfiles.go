package workspace

import (
	"fmt"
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

// A channel has two volumes (model.Channel). The private one holds the
// conversations of the agent that works there, and only that agent's pod has
// it. The work volume holds the folders the agent makes apps in.
//
// While only its owner opens an app it has its own folder of the work volume,
// as it is there. When a container restarts in its pod, the kubelet follows a
// link that an agent put in the folder's place since, but not out of the
// volume: at worst the app has all of the work volume, which is the folders
// that the same agent made and the saved copies. Before others may open the app it runs from
// a copy of the folder, in an empty home, with nothing of either volume: what
// they get stays as its owner looked at it, and what they write fills nothing.

const (
	// workVolume is the work volume in the pod of the channel's agent. The
	// pod of an app made there has it where others have their owner's home.
	workVolume = "work"
	// channelVolumeDir is where the step that sees to an app's files has it.
	channelVolumeDir = "/srv/channel"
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
// others may open it, runs only what its owner shared. folders are the
// channel's (model.Channel.Folders). Nil for any other app. The gateway asks
// it before it makes one, or lets others open it.
func ChannelAppProblem(app *model.App, t *model.Template, folders []string) error {
	if !model.MadeInChannel(app, t) || app.Source != nil {
		return nil
	}
	shared := !app.Sharing.OwnerOnly()
	switch {
	case app.File == "" && !t.Spec.UserImage:
		return &AppFilesError{Why: "it names no file, and it must be in a folder of its own, such as projects/votes/app.py"}
	case app.File != "" && appfiles.Check(app.File) != nil:
		return &AppFilesError{Why: appfiles.Check(app.File).Error()}
	case app.File != "" && !slices.Contains(folders, strings.Split(app.File, "/")[0]):
		return &AppFilesError{Why: fmt.Sprintf("%q must be in a folder of its own under projects, such as projects/votes/app.py: apps get nothing else of the channel", app.File)}
	case shared && t.Spec.UserImage && !strings.Contains(app.Image, "@sha256:"):
		// Whoever can push the tag would change what others see.
		return &AppFilesError{Why: "others may open it, so its image must be named by its digest (name@sha256:...), which nobody can change"}
	case shared && usesChannelFiles(app) && (app.FixedFiles == "" || app.FixedFiles == model.NewCopy):
		return &AppFilesError{Why: "others may open it, and its owner has shared no copy of its files", ShareAgain: true}
	}
	return nil
}

// appFilesStep sees to the files of the app of in, which was made in a
// channel, and says which they are. An app that runs in its folder needs it
// too: where there is none, or a link, the app must not start, as the kubelet
// would make an empty one or follow it. pixi says that the app runs where
// pixi is.
func appFilesStep(in Inputs, pixi bool) workload.Unit {
	app := in.App
	argv := []string{"/" + model.ProductName, "app-files", "--volume=" + channelVolumeDir, "--home=" + homeDir, "--scratch=" + podstorage.ScratchDir, "--app=" + app.ID, "--file=" + app.File}
	if pixi {
		argv = append(argv, "--pixi")
	}
	fixed := app.FixedFiles != "" && app.FixedFiles != model.NewCopy
	if fixed {
		argv = append(argv, "--copy="+app.FixedFiles)
	} else {
		if app.FixedFiles == model.NewCopy {
			argv = append(argv, "--save")
		}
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
			{Volume: homeVolume, Path: channelVolumeDir, ReadOnly: fixed},
			{Volume: podspec.HomeScratchVolume, Path: homeDir},
			{Volume: podstorage.ScratchVolume, Path: podstorage.ScratchDir},
		},
	}
}

// addOwnFolder mounts app's folder of the work volume in the units of s that
// use its files. It stays the same folder while the pod runs, also when the
// agent renames it.
func addOwnFolder(s *workload.Spec, app *model.App, t *model.Template) {
	folder := appfiles.Folder(app.File)
	m := workload.Mount{Volume: homeVolume, SubPath: folder, Path: path.Join(homeDir, folder)}
	if t.Spec.Build == nil { // else it serves what the site copy took
		s.Main.Mounts = append(s.Main.Mounts, m)
	}
	m.ReadOnly = true
	if site := s.Step(source.SiteCopyContainer); site != nil {
		site.Mounts = append(site.Mounts, m)
	}
}

// appEnvStep makes the environment beside the app's file again from its lock
// file, where a copy was made without it, for the command to run from. The
// agent chose what that installs, so the step has what the app has, is as
// large and runs as locked down (lock).
func appEnvStep(app workload.Unit, lock func([]string) []string) workload.Unit {
	return workload.Unit{
		Name: model.AppEnvContainer, Image: app.Image, Env: app.Env, Dir: app.Dir, Mounts: app.Mounts, Sized: true,
		Command: lock([]string{path.Join(podfiles.Dir, "pod-user.sh"), "bash", "-c", "[ -L .pixi/envs ] || exit 0; exec pixi install --frozen"}),
	}
}

// addWork puts the folders of the work volume in their places in every unit
// of s, the pod of the channel's agent, that has its home.
func addWork(s *workload.Spec, in Inputs) {
	add := func(u *workload.Unit) {
		if !slices.ContainsFunc(u.Mounts, func(m workload.Mount) bool { return m.Volume == homeVolume && m.Path == homeDir }) {
			return
		}
		for _, f := range in.ChannelFolders {
			u.Mounts = append(u.Mounts, workload.Mount{Volume: workVolume, SubPath: f, Path: path.Join(homeDir, f)})
		}
	}
	add(&s.Main)
	for i := range s.Steps {
		add(&s.Steps[i])
	}
	s.Volumes = append(s.Volumes, workload.Volume{Name: workVolume, Source: in.WorkClaim})
}

// channelMark is what the layout fingerprint of an app of a channel has more
// than another's: pods made when a channel had one volume are replaced, and so
// is one that starts from another copy.
func channelMark(app *model.App, t *model.Template) string {
	switch {
	case app.Channel == "":
		return ""
	case model.MadeInChannel(app, t):
		return " its folder of the work volume " + app.FixedFiles
	}
	return " two volumes"
}

// runsPixi reports whether image, which the app of in runs, is the platform's
// with pixi in it.
func runsPixi(in Inputs, image string) bool { return in.Images.Pixi != "" && image == in.Images.Pixi }
