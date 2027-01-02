package model

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nebari-dev/javo/internal/naming"
)

// App condition types.
const (
	ConditionScheduled  = "Scheduled"
	ConditionHomeReady  = "HomeReady"
	ConditionImageReady = "ImageReady"
	ConditionBuilt      = "Built"
	// ConditionEnvReady is the step that installs the app's environment (and
	// fetches the code it may come from) before the app starts.
	ConditionEnvReady = "EnvReady"
	ConditionStarted  = "Started"
	ConditionReady    = "Ready"
)

// Access levels for a shared app, from least to most open.
const (
	AccessPrivate    = "Private"
	AccessRestricted = "Restricted"
	AccessSignedIn   = "SignedIn"
	AccessPublic     = "Public"
)

// AccessRank orders access levels (Private < Restricted < SignedIn < Public).
// It is the one ordering the API and the proxy use. An unknown value ranks
// below Private so it never grants more than the owner alone.
func AccessRank(access string) int {
	switch access {
	case AccessPrivate:
		return 0
	case AccessRestricted:
		return 1
	case AccessSignedIn:
		return 2
	case AccessPublic:
		return 3
	}
	return -1
}

// MaxAgentPrompt is the longest first prompt a coding-agent app takes.
const MaxAgentPrompt = 4000

// API access levels of an app, from none to most.
const (
	APIAccessNone      = "None"
	APIAccessRead      = "Read"
	APIAccessReadWrite = "ReadWrite"

	// APIAccessModel is what the token of an app without API access may do
	// once its owner turned model access on: call the model. Nobody picks
	// it as API access; TokenAccessOf alone answers it.
	APIAccessModel = "Model"
)

var apiAccessLevels = []string{APIAccessNone, APIAccessRead, APIAccessReadWrite}

// APIAccessRank orders API access levels (None < Read < ReadWrite). An
// unknown value ranks as None so it never grants a token.
func APIAccessRank(access string) int {
	switch access {
	case APIAccessRead:
		return 1
	case APIAccessReadWrite:
		return 2
	}
	return 0
}

// APIAccessOf is the API access app a from template t has: its own APIAccess,
// or when empty the template's default, capped at the template's
// MaxAPIAccess. The gateway and the controller both ask it, so a lowered cap
// takes effect everywhere. An app with editors has None.
func APIAccessOf(a *App, t *Template) string {
	// Editors' code would call the API as the owner.
	if RunsOthersCode(a) {
		return APIAccessNone
	}
	// Of the apps of a channel only the one that answers there has a token,
	// and that template's app has one nowhere else.
	if (a.Channel != "") != (t.Spec.Kind == KindChannel) {
		return APIAccessNone
	}
	want := a.APIAccess
	if want == "" {
		want = DefaultAPIAccess(t)
	}
	return lowerAPIAccess(want, MaxAPIAccess(t))
}

// TokenAccessOf is what the token of app a, from template t, may do: its API
// access, or with none only call the model (APIAccessModel) while its owner
// turned model access on and t allows it. None is no token. An app made in a
// channel has no API access, so this is all its own token can ever do.
func TokenAccessOf(a *App, t *Template) string {
	access := APIAccessOf(a, t)
	if access == APIAccessNone && a.ModelAccess && t.Spec.ModelAccess && a.ParentID == "" && !RunsOthersCode(a) {
		return APIAccessModel
	}
	return access
}

// DefaultAPIAccess is the API access an app from t gets when its creator
// picks none: ReadWrite (capped) when t sets APIToken, else None.
func DefaultAPIAccess(t *Template) string {
	if t.Spec.APIToken {
		return lowerAPIAccess(APIAccessReadWrite, MaxAPIAccess(t))
	}
	return APIAccessNone
}

// MaxAPIAccess is the most API access an app from t may have; unset means
// ReadWrite and an unknown value None.
func MaxAPIAccess(t *Template) string {
	switch m := t.Spec.MaxAPIAccess; m {
	case "":
		return APIAccessReadWrite
	case APIAccessNone, APIAccessRead, APIAccessReadWrite:
		return m
	}
	return APIAccessNone
}

// NebiTokenFor reports whether app a, from template t, gets its owner's Nebi
// token (TemplateSpec.NebiToken): as with API tokens, a pull request preview
// never does, since it runs code its owner has not necessarily written. The
// controller and the gateway both ask it.
func NebiTokenFor(a *App, t *Template) bool {
	// Editors' code would act as the owner in Nebi.
	return t != nil && t.Spec.NebiToken && a.ParentID == "" && !RunsOthersCode(a)
}

// RunsOthersCode is whether a may run code someone other than its owner
// wrote: it has editors, or Tapas keeps its code, which editors may have
// changed even after they were taken away. Such an app never gets its
// owner's home, shared folders, API access, model access or Nebi sign-in.
func RunsOthersCode(a *App) bool {
	return len(a.Editors) > 0 || (a.Source != nil && a.Source.Managed)
}

// lowerAPIAccess is the lesser of a and b; an unknown value is None.
func lowerAPIAccess(a, b string) string {
	return apiAccessLevels[min(APIAccessRank(a), APIAccessRank(b))]
}

// How a locked coding agent may open a folder its owner added: read it, or
// read and change it.
const (
	FolderRead  = "read"
	FolderWrite = "write"
)

// FolderGrant is one folder or file of the owner's home a locked coding
// agent may open besides its project.
type FolderGrant struct {
	// Path is relative to the home.
	Path string `json:"path"`
	Mode string `json:"mode" enum:"read,write"`
	// Risky says the owner was warned what the path holds and allowed it:
	// a hidden file or folder at the top of the home (their keys, a tool's
	// sign-in) is opened only with it.
	Risky bool `json:"risky,omitempty"`
}

// Sharing says who besides the owner may open the app. The zero value means
// owner only.
// +kubebuilder:object:generate=true
type Sharing struct {
	Access string `json:"access,omitempty"`
	// Users are person names.
	Users []string `json:"users,omitempty"`
	// Groups are group values kept verbatim from the provider.
	Groups []string `json:"groups,omitempty"`
}

// OwnerOnly reports whether s lets in nobody besides the owner. A level it
// does not know lets others in.
func (s Sharing) OwnerOnly() bool {
	switch s.Access {
	case "", AccessPrivate:
		return true
	case AccessRestricted:
		return len(s.Users)+len(s.Groups) == 0
	}
	return false
}

// WiderThan reports whether s lets in anyone old did not: a higher access
// level, or a person or group old did not name. A name added while the level
// drops counts, so a change is either wider or it only takes away.
func (s Sharing) WiderThan(old Sharing) bool {
	rank, was := AccessRank(s.Access), AccessRank(old.Access)
	if rank <= AccessRank(AccessPrivate) {
		return false
	}
	if rank > was {
		return true
	}
	added := func(now, before []string) bool {
		return slices.ContainsFunc(now, func(n string) bool { return !slices.Contains(before, n) })
	}
	return added(s.Users, old.Users) || added(s.Groups, old.Groups)
}

// AppResources is a custom CPU and memory for the app container, set as
// both requests and limits, in place of a named size.
type AppResources struct {
	CPU    resource.Quantity
	Memory resource.Quantity
}

// Same reports whether r and o are the same amount; nil (a named size) is
// only the same as nil.
func (r *AppResources) Same(o *AppResources) bool {
	if r == nil || o == nil {
		return r == o
	}
	return r.CPU.Cmp(o.CPU) == 0 && r.Memory.Cmp(o.Memory) == 0
}

// size checks what an app or a job runs at: a size name, or a custom amount
// of at least the minimum, never both.
func (v *validator) size(name string, r *AppResources) {
	v.maxLen("spec.size", name, 63)
	if r == nil {
		return
	}
	if name != "" {
		v.add("spec", "set size or resources, not both")
	}
	if r.CPU.Cmp(MinCustomCPU) < 0 {
		v.add("spec.resources.cpu", "cpu must be at least 100m")
	}
	if r.Memory.Cmp(MinCustomMemory) < 0 {
		v.add("spec.resources.memory", "memory must be at least 256Mi")
	}
}

// The smallest custom amount an app or a job may ask for.
var (
	MinCustomCPU    = resource.MustParse("100m")
	MinCustomMemory = resource.MustParse("256Mi")
)

// MaxCommandLength is the longest command line an app may carry.
const MaxCommandLength = 2048

// AppStatus is the observed state of an app. The controller writes it; the
// gateway never does.
type AppStatus struct {
	// Phase is Pending, Starting, Running, Stopped or Failed.
	Phase string `json:"phase,omitempty"`
	URL   string `json:"url,omitempty"`
	// Commit is the commit of the repository the running pod cloned, for an
	// app with a Source.
	Commit string `json:"commit,omitempty"`
	// Files is what the running pod of an app made in a Slack channel
	// started from.
	Files AppFiles `json:"files,omitzero"`
	// Conditions use the types Scheduled, HomeReady, ImageReady, Started and Ready.
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// ObservedVersion is the Version of the spec the controller last acted on.
	// It has its own column, so it is not part of the stored JSON.
	ObservedVersion int64 `json:"-"`
	// Size is the resolved size name the app runs with. It is only read when a
	// write moves the phase to Running, to stamp the usage interval; it is not
	// stored on the row.
	Size string `json:"-"`
}

// AppFiles is what an app made in a Slack channel started from
// (internal/appfiles): its folder, as a path from the top of the channel's
// volume, and the SHA-256 of the copy of it, for an app that runs from one.
type AppFiles struct {
	Copy   string `json:"copy,omitempty"`
	Folder string `json:"folder,omitempty"`
}

// NewCopy is App.FixedFiles of an app that its owner is about to share: each
// start makes a copy of its folder and runs from that, so its owner looks at
// what others would get.
const NewCopy = "new"

// App is one person's running JupyterLab or web app: one row of the apps
// table. The zero time means "not set".
type App struct {
	ID string
	// Namespace is where the app's Pod and Service live.
	Namespace string
	// Name is the short name: the one in the app's URL and in the API.
	Name string
	// Owner is the person's name. It goes into label values and claim names,
	// so it must be a DNS-1123 label, and it never changes.
	Owner       string
	DisplayName string
	// Template is the name of the template to run.
	Template string
	// File is the file to open, for templates that take a file.
	File string
	// Sample copies the template's sample into ~/samples/<template>/ before
	// the app starts; File then points into that folder.
	Sample bool
	// Size names one of the admin-defined sizes; empty means the default.
	// Changing it restarts a running app.
	Size string
	// Resources is a custom CPU and memory instead of a named size, for
	// people the admin allows; nil runs at Size. Changing it restarts a
	// running app.
	Resources *AppResources
	// Command is the command line typed for a template that takes one
	// (userCommand). Changing it restarts a running app.
	Command string
	// Image and Port are the image an app runs and the port it serves on,
	// for templates with userImage. Changing either restarts a running app.
	Image string
	Port  int32
	// APIAccess gives the app an API token of its owner (JAVO_URL and
	// JAVO_TOKEN), so it can call the API as them: None, Read (GET only) or
	// ReadWrite. Empty means the template's default (see APIAccessOf).
	// Changing it restarts a running app.
	APIAccess string
	// AgentPrompt is the request a coding-agent app (a template with
	// agentModel) starts working on: its pod gets it as JAVO_AGENT_PROMPT,
	// and the agent runs it on the app's first start only. Empty for none.
	AgentPrompt string
	// Folders are the folders and files of the owner's home a coding agent
	// that starts locked in (workloads.landlock) may open besides its
	// project. They are checked when set and again when the app is planned
	// (workspace.LockFolders). Changing them restarts a running app.
	Folders []FolderGrant
	// MadeBy is the short name of the coding agent app, of the same owner,
	// whose token made the app or last changed what it runs (its template,
	// file, command, image, variables, repository or environment); empty
	// when a person did. Such an app reaches no more than that agent does:
	// it gets no private SSH key, and where agents start locked in
	// (workloads.landlock) it starts in that agent's lock. Only the store
	// sets it (madeBy): it stays until the owner, in the browser, changes
	// what the app runs. Changing it restarts a running app.
	MadeBy string
	// Env are the variables with a plain value the app's container gets
	// values from secrets are bindings beside the app.
	// Changing them restarts a running app.
	Env []EnvVar
	// IdleStopMinutes stops the app after that many minutes without traffic
	// through the gateway; 0 is Off. Changing it does not restart the app.
	IdleStopMinutes int32
	// StoppedIdleAfter is the timeout the idle check stopped the app at; 0
	// when it runs or a person stopped it. Starting the app clears it.
	StoppedIdleAfter int32
	// StartedOnOpenAt is when someone opening the app started it after the
	// idle check stopped it (store.Apps.StartOnOpen); zero otherwise. Any
	// other change to the app, and stopping it, clears it.
	StartedOnOpenAt time.Time
	// RestoreHold names the restore that brought the app back; while Held,
	// the controller starts nothing for it (not even its home claim, which
	// the volume restore may still bring back). Empty: never restored.
	RestoreHold string
	// ReleaseAt is when an admin let the held app go; zero: not yet.
	ReleaseAt time.Time
	// StoppedByAdmin is set when a platform admin, not the owner, stopped
	// the app, so the owner is told why. Starting the app clears it.
	StoppedByAdmin bool
	// LastActiveAt is when a gateway last saw traffic to the app, flushed at
	// most every minute; zero before any. Only Apps.NoteActivity writes it.
	LastActiveAt time.Time
	// Source is the Git repository the app runs from; nil for an app that
	// runs from the home folder. File is then relative to the repository.
	Source *Source
	// Environment is the pixi environment the app runs in; nil runs the
	// template image's own tools. It is set when the app is created.
	Environment *Environment
	Paused      bool
	// Sharing is who besides the owner may open the app.
	Sharing Sharing
	// Editors are the people (identity names) the app is shared with as "can
	// edit": besides the owner, they change its code, each in drafts of their
	// own, which the owner publishes (or they, when EditorsPublish allows).
	// They open the app as a person it is shared with does, and get nothing
	// else of the owner's: not its settings, sharing or secrets. Only an app
	// whose code Tapas keeps (Source.Managed) has them, and while it has any
	// it runs without the owner's home folder and shared folders.
	Editors []string
	// EditorsPublish lets every editor publish a draft to the live app; off,
	// only the owner publishes.
	EditorsPublish bool
	// RestartRequestedAt is set by the gateway to ask the controller to
	// restart the app.
	RestartRequestedAt time.Time
	// TokenRevoked is the id of the app's API token its owner revoked last. The
	// controller makes the app a new token when the one it holds has this id.
	TokenRevoked string
	// TrustedUntil is when the owner's trust in a coding agent ends: until then
	// its own API token acts with the owner's read-write access, without asking.
	// Zero: it asks. It is a column of its own, not the spec: setting it
	// neither raises the version nor restarts the app.
	TrustedUntil time.Time
	// ModelAccess is the owner's switch that lets the app call the
	// gateway's model endpoint with its own token, as the owner, while its
	// template allows it (TemplateSpec.ModelAccess).
	ModelAccess bool
	// Connectors is the app's approved list of connector calls, which it
	// makes as the person using it (AppConnectors); nil for none. Only
	// Apps.GrantConnectors writes it: every other write keeps the stored
	// value, and a new app starts with none.
	Connectors *AppConnectors
	// ParentID and PullNumber are set on a preview: the app it previews and
	// the pull request it follows. Empty and 0 on every ordinary app. They are
	// columns and never change.
	ParentID   string
	PullNumber int32
	// Channel is the id of the Channel the app is part of: it has that
	// one's volume where others have their owner's home, and nothing else of
	// the owner's. Empty on every other app. It never changes.
	Channel string
	// FixedFiles is the copy of its folder (AppFiles.Copy) that an app made
	// in a Slack channel starts from while others may open it: the one its
	// owner looked at. It is NewCopy while they look, and empty for an app
	// that runs in its folder, as any does that only its owner opens. Its
	// agent goes on changing the folder, which nobody else sees.
	FixedFiles string
	// Version counts spec changes; the gateway saves with the version it read.
	Version int64
	// CreatedAt orders lists newest first.
	CreatedAt time.Time
	Status    AppStatus
	// DeletedAt is set when the owner deletes the app; the controller removes
	// the app's objects and the row is then purged.
	DeletedAt time.Time
}

// ObjectName is the name of the app's Pod and Service: unique per owner and
// short name (see naming.ObjectName), also in a namespace shared by everyone.
func (a *App) ObjectName() string { return naming.ObjectName(a.Owner, a.Name) }

// MadeInChannel reports whether a, from template t, was made in a Slack
// channel by the agent that works there, and is not that agent itself.
func MadeInChannel(a *App, t *Template) bool {
	return a.Channel != "" && t.Spec.Kind != KindChannel
}

// ApplyDefaults fills what an unset field means: sharing names owner only.
func (a *App) ApplyDefaults() {
	if a.Sharing.Access == "" {
		a.Sharing.Access = AccessPrivate
	}
	// Only a stopped app can have been stopped for being idle.
	if !a.Paused {
		a.StoppedIdleAfter, a.StoppedByAdmin = 0, false
	} else {
		a.StartedOnOpenAt = time.Time{}
	}
	// Nobody is left to publish.
	if len(a.Editors) == 0 {
		a.EditorsPublish = false
	}
	if a.Source != nil && a.Source.Previews != nil && a.Source.Previews.Max == 0 {
		a.Source.Previews.Max = DefaultPreviewMax
	}
}

// Validate checks the rules every saved app satisfies. The errors are
// addressed like the old custom resource fields (spec.owner).
func (a *App) Validate() error {
	var v validator
	v.name(a.Name)
	v.owner("spec.owner", a.Owner)
	if a.Template == "" {
		v.add("spec.template", "template is required")
	}
	v.size(a.Size, a.Resources)
	v.maxLen("spec.command", a.Command, MaxCommandLength)
	v.maxLen("spec.image", a.Image, 512)
	if a.Port < 0 || a.Port > 65535 {
		v.add("spec.port", "port must be between 0 and 65535")
	}
	v.oneOf("spec.apiAccess", a.APIAccess, true, apiAccessLevels...)
	if err := a.ValidateAgentPrompt(); err != nil {
		v.add("spec.agentPrompt", err.Error())
	}
	if a.IdleStopMinutes < 0 {
		v.add("spec.idleStopMinutes", "idleStopMinutes must not be negative")
	}
	a.Sharing.validate(&v, "spec.sharing")
	a.validateEditors(&v)
	if a.Source != nil {
		a.Source.validate(&v, "spec.source")
	}
	a.Environment.validate(&v, "spec.environment")
	return v.err()
}

// PrintableText is s with only what a person can see: letters, marks,
// numbers, punctuation, symbols, line breaks and tabs. Format characters
// (zero-width, bidirectional and tag characters), private-use, unassigned
// and control characters are taken out; other spaces become plain ones.
// Text that goes to a model (an agent's first prompt, a suggestion) passes
// through it, so it cannot carry instructions the person never saw.
func PrintableText(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n', r == '\t', unicode.IsPrint(r):
			return r
		case r != '\r' && unicode.IsSpace(r):
			return ' '
		}
		return -1
	}, s)
}

// ValidateAgentPrompt checks AgentPrompt: text of at most MaxAgentPrompt
// characters, with line breaks and tabs but no other control characters.
func (a *App) ValidateAgentPrompt() error {
	if charLen(a.AgentPrompt) > MaxAgentPrompt || strings.ContainsFunc(a.AgentPrompt, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) {
		return fmt.Errorf("agentPrompt must be text of at most %d characters", MaxAgentPrompt)
	}
	return nil
}

// ValidateUpdate is Validate plus the rules for changing old into a: the
// owner, and for a preview its parent and pull request, never change.
func (a *App) ValidateUpdate(old *App) error {
	var v validator
	v.immutable("spec.owner", "owner is immutable", a.Owner, old.Owner)
	v.immutable("spec.parentId", "parentId is immutable", a.ParentID, old.ParentID)
	v.immutable("spec.channel", "channel is immutable", a.Channel, old.Channel)
	if a.PullNumber != old.PullNumber {
		v.add("spec.pullNumber", "pullNumber is immutable")
	}
	return v.merge(a.Validate())
}

// MaxEditors is the most editors one app may have.
const MaxEditors = 50

// validateEditors: only an app from a repository, never a preview, has
// editors, its owner is never one of them, and none is listed twice.
func (a *App) validateEditors(v *validator) {
	field := "spec.editors"
	if len(a.Editors) == 0 {
		return
	}
	switch {
	case a.Source == nil || !a.Source.Managed:
		v.add(field, "only an app whose code Tapas keeps has editors")
	case a.ParentID != "":
		v.add(field, "a preview has no editors")
	}
	v.maxItems(field, len(a.Editors), MaxEditors)
	seen := map[string]bool{}
	for _, c := range a.Editors {
		switch {
		case c == "" || c == a.Owner:
			v.add(field, "the owner is not an editor")
		case seen[c]:
			v.add(field, "an editor is listed twice")
		}
		seen[c] = true
	}
}

func (s Sharing) validate(v *validator, field string) {
	v.oneOf(field+".access", s.Access, true, AccessPrivate, AccessRestricted, AccessSignedIn, AccessPublic)
	if (s.Access == AccessPrivate || s.Access == "") && (len(s.Users) > 0 || len(s.Groups) > 0) {
		v.add(field, "private apps cannot list people")
	}
	v.maxItems(field+".users", len(s.Users), 200)
	v.maxItems(field+".groups", len(s.Groups), 50)
}

// Held reports whether the app is waiting, after a restore, for an admin to
// release it: it has a restore hold and its release time has not come.
func (a *App) Held(now time.Time) bool {
	return a.RestoreHold != "" && (a.ReleaseAt.IsZero() || now.Before(a.ReleaseAt))
}

// ReleaseTimes spaces n starts so that at most perMinute begin in any
// minute: the first at now, then one every minute/perMinute. A rate below
// 1 is 1, so a release is never all at once by mistake.
func ReleaseTimes(n, perMinute int, now time.Time) []time.Time {
	perMinute = max(perMinute, 1)
	step := time.Minute / time.Duration(perMinute)
	out := make([]time.Time, n)
	for i := range out {
		out[i] = now.Add(time.Duration(i) * step)
	}
	return out
}
