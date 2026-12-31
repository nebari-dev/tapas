package workspace

import (
	"errors"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nebari-dev/javo/internal/appfiles"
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
		ChannelFiles: []string{"projects/work/other/app.py"}, ChannelApps: []string{"app-0", "app-1", "app-2"}}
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

// Only the platform's own step has the channel's volume. The app, its
// environment's install and the site it serves have a home of the app's own,
// where that step put a copy of its folder.
func TestAnAppMadeInAChannelNeverHasTheChannelsVolume(t *testing.T) {
	t.Parallel()
	for name, file := range map[string]string{
		"streamlit": "projects/work/votes/app.py", "custom": "projects/work/votes/app.py", "static-site": "projects/work/votes/index.html",
		"container": "projects/work/votes", "jupyterlab": "projects/work/votes",
	} {
		for _, access := range []string{model.AccessPrivate, model.AccessPublic} {
			t.Run(name+" "+access, func(t *testing.T) {
				in := inChannelApp(t, name, file)
				in.App.Sharing.Access = access
				in.App.Image = strings.Replace(in.App.Image, ":1", "@sha256:"+testCopy, 1)
				if access != model.AccessPrivate {
					in.App.FixedFiles = testCopy
				}
				pod := madePod(t, in)
				for _, c := range slices.Concat(pod.Spec.InitContainers, pod.Spec.Containers) {
					if c.Name != model.AppFilesContainer {
						if m := mountsOf(c, homeVolume); len(m) > 0 {
							t.Errorf("%s has the channel's volume: %+v", c.Name, m)
						}
						continue
					}
					want := []string{"/javo", "app-files", "--volume=/srv/channel", "--home=/home/user", "--app=app-1", "--file=" + file}
					if access != model.AccessPrivate {
						want = append(want, "--copy="+testCopy)
					} else {
						want = append(want, "--never=projects/work", "--other=projects/work/other/app.py", "--live=app-0", "--live=app-1", "--live=app-2")
					}
					if c.Image != testImages.Runner.Ref || !slices.Equal(c.Command, want) {
						t.Errorf("the step runs %s %q, want %q", c.Image, c.Command, want)
					}
					if m := mountsOf(c, homeVolume); len(m) != 1 || m[0].MountPath != "/srv/channel" || m[0].ReadOnly != (access != model.AccessPrivate) {
						t.Errorf("the step has the volume as %+v", m)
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
			})
		}
	}
}

// A template's sample is put on the volume first, and copied from there as
// any folder is. An app others may open starts from its fixed copy alone.
func TestASampleMadeInAChannelIsCopiedToo(t *testing.T) {
	t.Parallel()
	in := inChannelApp(t, "streamlit", "samples/streamlit/app.py")
	in.App.Sample = true
	names := initNames(madePod(t, in))
	if a, b := slices.Index(names, model.SampleCopyContainer), slices.Index(names, model.AppFilesContainer); a < 0 || b < a {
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
		"no file":                {"custom", "", nil, "folder of its own"},
		"saved conversations":    {"streamlit", ".pi/agent/app.py", nil, "folder of its own"},
		"uploads":                {"streamlit", "chat-uploads/x/app.py", nil, "folder of its own"},
		"shared before the copy": {"streamlit", "votes/app.py", func(a *model.App) { a.Sharing.Access = model.AccessPublic }, "share it again"},
		"shared with one person": {"streamlit", "votes/app.py", func(a *model.App) {
			a.Sharing = model.Sharing{Access: model.AccessRestricted, Users: []string{"bob"}}
		}, "share it again"},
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

// The agent that works in the channel has the volume, less the saved copies:
// an empty folder is in their place in everything that sees its home.
func TestTheChannelsAgentCannotReachTheSavedCopies(t *testing.T) {
	t.Parallel()
	in := inChannelApp(t, "channel", "")
	in.App.MadeBy, in.Maker = "", nil
	pod := madePod(t, in)
	names := initNames(pod)
	if len(names) < 2 || names[0] != model.NetworkPolicyContainer || names[1] != model.AppFilesContainer {
		t.Fatalf("steps %v", names)
	}
	homes := 0
	for _, c := range slices.Concat(pod.Spec.InitContainers, pod.Spec.Containers) {
		if len(mountsOf(c, homeVolume)) == 0 {
			continue
		}
		over := mountAtPath(&c, path.Join(homeDir, appfiles.Store))
		if c.Name == model.AppFilesContainer {
			if over != nil || !slices.Equal(c.Command, []string{"/javo", "app-files", "--store", "--volume=/srv/channel"}) {
				t.Errorf("the step runs %q with %+v over the copies", c.Command, over)
			}
			continue
		}
		homes++
		if over == nil || !over.ReadOnly {
			t.Errorf("%s sees the copies: %+v", c.Name, c.VolumeMounts)
		} else if v := volumeNamed(pod, over.Name); v == nil || v.EmptyDir == nil {
			t.Errorf("%s: over the copies is %+v", c.Name, v)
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
		t.Error("the agent that sees the copies goes on running")
	}
	in.App.FixedFiles = testCopy
	if r.layoutFingerprint(in.App, in.Template, layout, in.Maker) == private {
		t.Error("an app that was shared goes on in the files it could change")
	}
}

// A public app of a private channel, end to end: a private one starts from
// its folder, and once its owner shared it from the copy they shared.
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
	claim := naming.ChannelClaimName(c.ID)
	if err := k8s.Create(bg, &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: fx.ns, Name: claim}, Spec: corev1.PersistentVolumeClaimSpec{
		AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
		Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("5Gi")}},
	}}); err != nil {
		t.Fatal(err)
	}
	fx.openChannel(t, c.ID)
	there := model.Actor{Person: gina, Channel: c.ID}
	other, err := fx.db.Apps().Create(bg, there, &model.App{Namespace: fx.ns, Name: "other", Owner: gina, Template: "tpl-page", File: "page/other/app.py", Paused: true})
	if err != nil {
		t.Fatal(err)
	}
	page, err := fx.db.Apps().Create(bg, there, &model.App{Namespace: fx.ns, Name: "page", Owner: gina, Template: "tpl-page", File: "page/app.py"})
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
			if len(mountsOf(pod.Spec.Containers[0], homeVolume)) != 0 {
				t.Fatalf("the app has the volume: %+v", pod.Spec.Containers[0].VolumeMounts)
			}
			return i >= 0 && slices.Contains(step.Command, want)
		}
	}
	eventually(t, "a pod that copies its folder", command("--other="+other.File))
	pod := &corev1.Pod{}
	fx.exists(pod, page.ObjectName())
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: model.AppFilesContainer,
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Message: "copy=" + testCopy + " folder=page"}}}}
	if err := k8s.Status().Update(bg, pod); err != nil {
		t.Fatal(err)
	}
	eventually(t, "what it started from", func() bool {
		return fx.getApp(t, page.ID).Status.Files == model.AppFiles{Copy: testCopy, Folder: "page"}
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
		return c != nil && c.Reason == string(reasons.AppFilesUnavailable) && strings.Contains(c.Message, "share it again") && !fx.exists(&corev1.Pod{}, page.ObjectName())
	})
	share(testCopy)
	eventually(t, "a pod from the copy", command("--copy="+testCopy))
}
