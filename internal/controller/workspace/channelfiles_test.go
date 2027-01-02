package workspace

import (
	"errors"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/naming"
	"github.com/nebari-dev/javo/internal/podspec"
	"github.com/nebari-dev/javo/internal/reasons"
)

const testCopy = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// inChannelApp is an app that the agent work made in a channel, on the
// shipped template name.
func inChannelApp(t *testing.T, name, file string) Inputs {
	t.Helper()
	tpl := shippedTemplate(t, name)
	tpl.Spec.ApplyDefaults()
	app := &model.App{ID: "app-1", Namespace: "javo-apps", Name: "votes", Owner: "alice", Template: name, File: file, Channel: "c-1", MadeBy: "work"}
	if tpl.Spec.UserImage {
		app.Image = "example.com/web:1"
	}
	if tpl.Spec.UserCommand == model.UserCommandRequired {
		app.Command = "python app.py"
	}
	return Inputs{App: app, Template: tpl, Images: testImages, APIInternalURL: "http://gateway.example",
		Maker:        &model.App{ID: "app-0", Name: "work", Owner: "alice", Channel: "c-1"},
		ChannelFiles: []string{"projects/work/other/app.py"}, ChannelApps: []string{"app-0", "app-1", "app-2"},
		ChannelFolders: []string{"projects", "samples", "votes"}, WorkClaim: "channel-c-1"}
}

// mountsOf are where c has the volume called volume.
func mountsOf(c corev1.Container, volume string) (at []corev1.VolumeMount) {
	for _, m := range c.VolumeMounts {
		if m.Name == volume {
			at = append(at, m)
		}
	}
	return at
}

// What runs of an app has its own folder of the channel's work volume, as it
// is there, and only while nobody but its owner opens it. Run from a copy, it
// has nothing of the volume: only the platform's own step does.
func TestAnAppMadeInAChannelHasOnlyItsFolder(t *testing.T) {
	t.Parallel()
	for name, file := range map[string]string{
		"streamlit": "projects/work/votes/app.py", "custom": "projects/work/votes/app.py", "static-site": "projects/work/votes/index.html",
		"container": "projects/work/votes", "jupyterlab": "votes",
	} {
		folder := strings.TrimSuffix(strings.TrimSuffix(file, "/app.py"), "/index.html")
		for _, from := range []string{"", model.NewCopy, testCopy} {
			t.Run(name+" "+from, func(t *testing.T) {
				in := inChannelApp(t, name, file)
				in.App.Image = strings.Replace(in.App.Image, ":1", "@sha256:"+testCopy, 1)
				in.App.FixedFiles = from
				if from == testCopy {
					in.App.Sharing.Access = model.AccessPublic
				}
				usesFile := func(c corev1.Container) bool {
					return c.Name == "app" && name != "static-site" || c.Name == "site-copy"
				}
				pod := madePod(t, in)
				for _, c := range slices.Concat(pod.Spec.InitContainers, pod.Spec.Containers) {
					m := mountsOf(c, homeVolume)
					if c.Name != model.AppFilesContainer {
						if usesFile(c) && from == "" {
							if len(m) != 1 || m[0].SubPath != folder || m[0].MountPath != "/home/user/"+folder || m[0].ReadOnly != (c.Name == "site-copy") {
								t.Errorf("%s has its folder as %+v", c.Name, m)
							}
						} else if len(m) > 0 {
							t.Errorf("%s has of the channel's volume: %+v", c.Name, m)
						}
						continue
					}
					want := []string{"/javo", "app-files", "--volume=/srv/channel", "--home=/home/user", "--scratch=/scratch", "--app=app-1", "--file=" + file}
					if name != "container" && name != "static-site" {
						want = append(want, "--pixi")
					}
					if from == testCopy {
						want = append(want, "--copy="+testCopy)
					} else {
						if from == model.NewCopy {
							want = append(want, "--save")
						}
						want = append(want, "--never=projects/work", "--other=projects/work/other/app.py", "--live=app-0", "--live=app-1", "--live=app-2")
					}
					if c.Image != testImages.Runner.Ref || !slices.Equal(c.Command, want) {
						t.Errorf("the step runs %s %q, want %q", c.Image, c.Command, want)
					}
					if len(m) != 1 || m[0].MountPath != "/srv/channel" || m[0].ReadOnly != (from == testCopy) {
						t.Errorf("the step has the volume as %+v", m)
					}
					if mountAtPath(&c, "/scratch") == nil {
						t.Error("the step has no scratch folder")
					}
				}
				step := slices.Index(initNames(pod), model.AppFilesContainer)
				if step < 1 {
					t.Fatalf("steps %v", initNames(pod))
				}
				if site := slices.Index(initNames(pod), "site-copy"); site >= 0 && site < step {
					t.Errorf("the site is copied before the app's files: %v", initNames(pod))
				}
				home := mountAtPath(&pod.Spec.Containers[0], homeDir)
				if home == nil || home.ReadOnly || home.SubPath != "" {
					t.Fatalf("its home is %+v", home)
				}
				if v := volumeNamed(pod, home.Name); v == nil || v.EmptyDir == nil {
					t.Errorf("its home is the volume %+v", v)
				}
				if volumeNamed(pod, workVolume) != nil {
					t.Error("it has the agent's volume")
				}
			})
		}
	}
}

// A copy is made without the environment beside the app's file, which is made
// again from its lock file as the last step before the app: with no more
// memory than the app, and in the same lock. In its own folder it is there.
func TestACopysEnvironmentIsMadeAgainBeforeItStarts(t *testing.T) {
	t.Parallel()
	in := inChannelApp(t, "custom", "projects/votes/app.py")
	in.Images.LockAgents = true
	if names := initNames(madePod(t, in)); slices.Contains(names, model.AppEnvContainer) {
		t.Errorf("one that runs in its folder: %v", names)
	}
	in.App.FixedFiles = model.NewCopy
	pod := madePod(t, in)
	i, step := initContainer(pod, model.AppEnvContainer)
	if i != len(pod.Spec.InitContainers)-1 {
		t.Fatalf("steps %v", initNames(pod))
	}
	app := pod.Spec.Containers[0]
	if step.Image != app.Image || step.WorkingDir != app.WorkingDir || !strings.Contains(step.Command[len(step.Command)-1], "pixi install --frozen") {
		t.Errorf("the step is %s in %s: %q", step.Image, step.WorkingDir, step.Command)
	}
	if limit := app.Resources.Limits.Memory(); limit.IsZero() || !reflect.DeepEqual(step.Resources, app.Resources) {
		t.Errorf("the step may use %+v, the app %+v", step.Resources, app.Resources)
	}
	if n := slices.Index(app.Command, "--"); n < 1 || len(step.Command) <= n || !slices.Equal(step.Command[:n+1], app.Command[:n+1]) {
		t.Errorf("the step runs as %q, the app as %q", step.Command, app.Command)
	}
	other := inChannelApp(t, "streamlit", "projects/votes/app.py")
	other.App.FixedFiles = model.NewCopy
	if names := initNames(madePod(t, other)); slices.Contains(names, model.AppEnvContainer) {
		t.Errorf("one without a command: %v", names)
	}
}

// A template's sample is put on the volume before the app's folder is looked
// at. A copy has what became of it.
func TestASampleMadeInAChannelIsPutInItsFolder(t *testing.T) {
	t.Parallel()
	in := inChannelApp(t, "streamlit", "samples/streamlit/app.py")
	in.App.Sample = true
	names := initNames(madePod(t, in))
	if a, b := slices.Index(names, model.SampleCopyContainer), slices.Index(names, model.AppFilesContainer); a < 0 || b < a {
		t.Errorf("steps %v", names)
	}
	in.App.FixedFiles = model.NewCopy
	if names := initNames(madePod(t, in)); !slices.Contains(names, model.AppFilesContainer) || slices.Contains(names, model.SampleCopyContainer) {
		t.Errorf("steps %v", names)
	}
	in.App.Sharing.Access, in.App.FixedFiles = model.AccessPublic, testCopy
	if names := initNames(madePod(t, in)); slices.Contains(names, model.SampleCopyContainer) {
		t.Errorf("steps %v", names)
	}
}

func TestAnAppMadeInAChannelThatHasNoFolderOfItsOwnIsNotPlanned(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		tpl, file string
		change    func(*model.App)
		says      string
	}{
		"no file":                        {"custom", "", nil, "folder of its own"},
		"saved conversations":            {"streamlit", ".pi/agent/app.py", nil, "folder of its own"},
		"a folder that is not the apps'": {"streamlit", "work/votes/app.py", nil, "under projects"},
		"uploads":                        {"streamlit", "chat-uploads/x/app.py", nil, "folder of its own"},
		"shared before the copy":         {"streamlit", "votes/app.py", func(a *model.App) { a.Sharing.Access = model.AccessPublic }, "shared no copy"},
		"shared while they look":         {"streamlit", "votes/app.py", func(a *model.App) { a.Sharing.Access, a.FixedFiles = model.AccessPublic, model.NewCopy }, "shared no copy"},
		"shared with one person": {"streamlit", "votes/app.py", func(a *model.App) {
			a.Sharing = model.Sharing{Access: model.AccessRestricted, Users: []string{"bob"}}
		}, "shared no copy"},
		"an image by a tag, shared": {"container", "", func(a *model.App) { a.Sharing.Access = model.AccessPublic }, "@sha256:"},
	} {
		t.Run(name, func(t *testing.T) {
			in := inChannelApp(t, tc.tpl, tc.file)
			if tc.change != nil {
				tc.change(in.App)
			}
			in.Layout = testLayout(FixedUID)
			_, err := Plan(in)
			var problem *AppFilesError
			if err == nil || !strings.Contains(err.Error(), tc.says) || !errors.As(err, &problem) {
				t.Errorf("error %v, want %q", err, tc.says)
			}
		})
	}
	// An image of its own needs none of the channel's files, and gets none.
	pod := madePod(t, inChannelApp(t, "container", ""))
	if v := volumeNamed(pod, homeVolume); v != nil {
		t.Errorf("the pod has %+v", v)
	}
}

// The agent that works in the channel has its private volume as its home, with
// the folders of the apps in their places, and not the top of their volume,
// where the saved copies are.
func TestTheChannelsAgentHasBothVolumes(t *testing.T) {
	t.Parallel()
	in := inChannelApp(t, "channel", "")
	in.App.MadeBy, in.Maker = "", nil
	pod := madePod(t, in)
	if v := volumeNamed(pod, workVolume); v == nil || v.PersistentVolumeClaim == nil || v.PersistentVolumeClaim.ClaimName != "channel-c-1" {
		t.Fatalf("the work volume is %+v", v)
	}
	homes := 0
	for _, c := range slices.Concat(pod.Spec.InitContainers, pod.Spec.Containers) {
		home, work := mountsOf(c, homeVolume), mountsOf(c, workVolume)
		if len(home) == 0 {
			if len(work) > 0 {
				t.Errorf("%s has %+v", c.Name, work)
			}
			continue
		}
		homes++
		var got []string
		for _, m := range work {
			if m.MountPath != path.Join(homeDir, m.SubPath) || m.ReadOnly {
				t.Errorf("%s has %+v", c.Name, m)
			}
			got = append(got, m.SubPath)
		}
		if !slices.Equal(got, in.ChannelFolders) {
			t.Errorf("%s has the folders %v", c.Name, got)
		}
	}
	if homes < 2 {
		t.Errorf("%d containers have the home, want the agent and its environment's install step", homes)
	}
}

// A pod that an earlier version made has the whole volume, so it is
// replaced. A person's own apps, and what they mount, stay as they are.
func TestEarlierPodsOfAChannelAreReplacedAndOthersAreNot(t *testing.T) {
	t.Parallel()
	r := &Reconciler{}
	in := inChannelApp(t, "streamlit", "votes/app.py")
	layout := testLayout(FixedUID)
	// What the version before hashed for an app its agent made.
	before := func(app *model.App, tpl *model.Template) string {
		own := *app
		own.Channel = ""
		return r.layoutFingerprint(&own, tpl, layout, in.Maker)
	}
	private := r.layoutFingerprint(in.App, in.Template, layout, in.Maker)
	if private == before(in.App, in.Template) {
		t.Error("the pod with the whole volume goes on running")
	}
	agent := inChannelApp(t, "channel", "")
	agent.App.MadeBy = ""
	if r.layoutFingerprint(agent.App, agent.Template, layout, nil) == before(agent.App, agent.Template) {
		t.Error("the agent with one volume goes on running")
	}
	in.App.FixedFiles = testCopy
	if r.layoutFingerprint(in.App, in.Template, layout, in.Maker) == private {
		t.Error("an app that was shared goes on in the files it could change")
	}
}

// The files of a channel of an earlier version move once no pod has them, so
// a pod of that version goes while the channel is not ready, and none comes
// in its place before it is.
func TestAnEarlierPodGoesBeforeItsChannelsFilesMove(t *testing.T) {
	fx := newEnv(t, func(r *Reconciler) {
		r.RunnerImage, r.APIInternalURL = podspec.Image{Ref: "example.com/runner:1"}, "http://gateway.example"
	})
	app := fx.channelApp(t, fx.signedIn(t, "ivy"))
	fx.channelClaims(t, app.Channel)
	fx.openChannel(t, app.Channel)
	pod := &corev1.Pod{}
	eventually(t, "its pod", func() bool { return fx.exists(pod, app.ObjectName()) })
	if err := fx.db.Channels().SetStatus(bg, app.Channel, model.HomeStatus{Mode: model.HomeModePerUser, ClaimName: naming.ChannelClaimName(app.Channel), Prepared: true, Conditions: readyNow()}); err != nil {
		t.Fatal(err)
	}
	pod.Annotations[model.AnnotationLayout] = "of an earlier version"
	if err := k8s.Update(bg, pod); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the pod to go", func() bool {
		reconcileNow(t, fx.rec, app.ID)
		return !fx.exists(&corev1.Pod{}, app.ObjectName())
	})
	reconcileNow(t, fx.rec, app.ID)
	if fx.exists(&corev1.Pod{}, app.ObjectName()) {
		t.Fatal("it started before the files moved")
	}
	fx.openChannel(t, app.Channel)
	eventually(t, "its new pod", func() bool { return fx.exists(&corev1.Pod{}, app.ObjectName()) })
}

// A public app of a private channel, end to end: a private one starts in its
// folder, and once its owner shared it from the copy they shared.
func TestASharedChannelAppHasNoneOfTheChannelsConversations(t *testing.T) {
	fx := newEnv(t, func(r *Reconciler) {
		r.RunnerImage, r.APIInternalURL = podspec.Image{Ref: "example.com/runner:1"}, "http://gateway.example"
	})
	gina := fx.signedIn(t, "gina")
	primeHome(t, fx.db, gina, fx.ns)
	c, err := fx.db.Channels().Ensure(bg, fx.ns, gina, "T1/G1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	fx.newTemplate(t, "tpl-page", func(s *model.TemplateSpec) { s.Kind, s.PodFiles = "streamlit", true })
	fx.channelClaims(t, c.ID)
	fx.openChannel(t, c.ID)
	there := model.Actor{Person: gina, Channel: c.ID}
	other, err := fx.db.Apps().Create(bg, there, &model.App{Namespace: fx.ns, Name: "other", Owner: gina, Template: "tpl-page", File: "projects/page/other/app.py", Paused: true})
	if err != nil {
		t.Fatal(err)
	}
	page, err := fx.db.Apps().Create(bg, there, &model.App{Namespace: fx.ns, Name: "page", Owner: gina, Template: "tpl-page", File: "projects/page/app.py"})
	if err != nil {
		t.Fatal(err)
	}
	command := func(want string) func() bool {
		return func() bool {
			pod := &corev1.Pod{}
			if !fx.exists(pod, page.ObjectName()) || pod.DeletionTimestamp != nil {
				return false
			}
			i, step := initContainer(pod, model.AppFilesContainer)
			for _, m := range mountsOf(pod.Spec.Containers[0], homeVolume) {
				if m.SubPath != "projects/page" {
					t.Fatalf("the app has of the volume: %+v", m)
				}
			}
			for _, v := range pod.Spec.Volumes {
				if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName != naming.ChannelClaimName(c.ID) {
					t.Fatalf("the app's pod has the claim %s", v.PersistentVolumeClaim.ClaimName)
				}
			}
			return i >= 0 && slices.Contains(step.Command, want)
		}
	}
	eventually(t, "a pod that has its folder", command("--other="+other.File))
	pod := &corev1.Pod{}
	fx.exists(pod, page.ObjectName())
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: model.AppFilesContainer,
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Message: `{"copy":"` + testCopy + `","folder":"projects/page"}`}}}}
	if err := k8s.Status().Update(bg, pod); err != nil {
		t.Fatal(err)
	}
	eventually(t, "what it started from", func() bool {
		return fx.getApp(t, page.ID).Status.Files == model.AppFiles{Copy: testCopy, Folder: "projects/page"}
	})

	// Made open past the gateway, as an earlier version left it: not run.
	share := func(copy string) {
		t.Helper()
		now := fx.getApp(t, page.ID)
		if _, err := fx.db.Apps().UpdateSpec(bg, model.Actor{Person: gina}, page.ID, now.Version, func(a *model.App) error {
			a.Sharing.Access, a.FixedFiles = model.AccessPublic, copy
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	share("")
	eventually(t, "an app that is not started", func() bool {
		c := condition(fx.getApp(t, page.ID), model.ConditionScheduled)
		return c != nil && c.Reason == string(reasons.AppNeedsSharingAgain) && !fx.exists(&corev1.Pod{}, page.ObjectName())
	})
	share(testCopy)
	eventually(t, "a pod from the copy", command("--copy="+testCopy))
}
