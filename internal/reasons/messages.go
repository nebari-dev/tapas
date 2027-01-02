package reasons

import (
	"fmt"
	"maps"
	"strconv"
)

// MessageCode names a short request or form message: a problem title or
// the text shown next to one form field. Status and failure explanations
// for apps are Reasons; these are the second group of the one catalog.
type MessageCode string

const (
	MsgSignInRequired     MessageCode = "SignInRequired"
	MsgSessionEnded       MessageCode = "SessionEnded"
	MsgWrongCredentials   MessageCode = "WrongCredentials"
	MsgCredentialsMissing MessageCode = "CredentialsMissing"
	MsgTooManyAttempts    MessageCode = "TooManyAttempts"
	MsgTooManyWrongLogins MessageCode = "TooManyWrongLogins" // arg: minutes until the account can be tried again
	MsgTooManyAppOpens    MessageCode = "TooManyAppOpens"
	MsgTooManySearches    MessageCode = "TooManySearches"
	MsgNotAllowedFromApp  MessageCode = "NotAllowedFromApp"
	// The proxy while apps share an origin: with the UI (one host) or with
	// each other (path mode with an apps host). These, MsgTooManyAppOpens
	// and MsgTicketExpired are shown only as pages: their copy is in
	// pages.go (PageFor).
	MsgAdminOpenNeedsAppsHost MessageCode = "AdminOpenNeedsAppsHost"
	MsgPreviewNeedsAppsHost   MessageCode = "PreviewNeedsAppsHost"
	MsgSharedNeedsAppsHost    MessageCode = "SharedNeedsAppsHost"
	// A shared app that is stopped, or that opening it started: page only.
	MsgAppStarting        MessageCode = "AppStarting"
	MsgAppAsleep          MessageCode = "AppAsleep"
	MsgAppAsleepStart     MessageCode = "AppAsleepStart"
	MsgAppStoppedByPerson MessageCode = "AppStoppedByPerson"
	MsgAppStartsLimited   MessageCode = "AppStartsLimited"
	MsgAppCannotStart     MessageCode = "AppCannotStart"
	MsgAppStartFailed     MessageCode = "AppStartFailed"
	MsgAppStartSlow       MessageCode = "AppStartSlow"
	// A platform admin and someone else's app that runs code as its owner.
	MsgOwnerOnlyOpens        MessageCode = "OwnerOnlyOpens"
	MsgOpenedFromAnotherApp  MessageCode = "OpenedFromAnotherApp"
	MsgWorkerOutsideApp      MessageCode = "WorkerOutsideApp"
	MsgAppNotFound           MessageCode = "AppNotFound"
	MsgAppChanged            MessageCode = "AppChanged"
	MsgTemplateChanged       MessageCode = "TemplateChanged"
	MsgTemplateManagedByHelm MessageCode = "TemplateManagedByHelm"
	MsgTemplateNameInvalid   MessageCode = "TemplateNameInvalid"
	MsgNameNeedsLetter       MessageCode = "NameNeedsLetter"
	MsgNameInvalid           MessageCode = "NameInvalid"
	MsgNameTaken             MessageCode = "NameTaken"
	MsgNameTakenByYou        MessageCode = "NameTakenByYou" // arg: existing display name
	MsgTemplateUnavailable   MessageCode = "TemplateUnavailable"
	MsgSizeUnavailable       MessageCode = "SizeUnavailable"
	MsgSizeTooBig            MessageCode = "SizeTooBig" // args: the largest machine's CPU and memory in words
	MsgSizeTooBigShort       MessageCode = "SizeTooBigShort"
	MsgSizeNoMachine         MessageCode = "SizeNoMachine" // arg: what the size needs in words, with its GPUs and labels
	// Custom CPU and memory (authz.ActCustomSize and the request checks).
	MsgCustomSizeNotAllowed MessageCode = "CustomSizeNotAllowed"
	MsgCustomSizeOverLimit  MessageCode = "CustomSizeOverLimit" // arg: the limit in words, "4 CPU and 16 GB"
	MsgCustomSizeTooSmall   MessageCode = "CustomSizeTooSmall"  // args: the smallest CPU and memory in words
	MsgSizeOrCustom         MessageCode = "SizeOrCustom"
	MsgAPIAccessInvalid     MessageCode = "APIAccessInvalid"
	MsgAPIAccessTooHigh     MessageCode = "APIAccessTooHigh" // arg: highest allowed level in plain words
	// MsgAPIAccessActsAsOwner explains what API access means for sharing.
	MsgAPIAccessActsAsOwner MessageCode = "APIAccessActsAsOwner"
	// MsgModelAccessActsAsOwner is that for an app that can only call the
	// model.
	MsgModelAccessActsAsOwner MessageCode = "ModelAccessActsAsOwner"
	// MsgModelAccessEndsChannel is what turning model access on does to an
	// app made in a Slack channel, told before its owner does so.
	MsgModelAccessEndsChannel MessageCode = "ModelAccessEndsChannel"
	MsgAPIAccessNone          MessageCode = "APIAccessNone" // the words for each level, used inside MsgAPIAccessTooHigh
	MsgAPIAccessRead          MessageCode = "APIAccessRead"
	MsgAPIAccessReadWrite     MessageCode = "APIAccessReadWrite"
	// Model access of a regular app (PUT /api/workspaces/{name}/model-access).
	MsgModelAccessPlatformOff    MessageCode = "ModelAccessPlatformOff"
	MsgModelAccessTemplate       MessageCode = "ModelAccessTemplate"
	MsgModelAccessOthersCode     MessageCode = "ModelAccessOthersCode"
	MsgModelAccessPublic         MessageCode = "ModelAccessPublic"
	MsgModelAccessOwnerOnly      MessageCode = "ModelAccessOwnerOnly"
	MsgModelAccessShareOwnerOnly MessageCode = "ModelAccessShareOwnerOnly"
	// Stop when idle (authz.ActIdleStop and the stopped app's status).
	MsgIdleStopOutOfRange    MessageCode = "IdleStopOutOfRange" // args: the shortest and longest timeout in words
	MsgIdleStopOffNotAllowed MessageCode = "IdleStopOffNotAllowed"
	MsgStoppedIdle           MessageCode = "StoppedIdle" // arg: the timeout in words
	MsgFileInvalid           MessageCode = "FileInvalid"
	MsgFileWrongType         MessageCode = "FileWrongType" // arg: comma-separated extensions
	MsgFolderOutsideHome     MessageCode = "FolderOutsideHome"
	MsgPathTooDeep           MessageCode = "PathTooDeep" // arg: the most folders a path may have
	MsgFolderNotFound        MessageCode = "FolderNotFound"
	MsgFolderListFailed      MessageCode = "FolderListFailed"
	MsgFolderTopLevel        MessageCode = "FolderTopLevel"
	MsgFolderPlatform        MessageCode = "FolderPlatform"
	MsgFileNotFound          MessageCode = "FileNotFound"
	MsgHomeLayoutInvalid     MessageCode = "HomeLayoutInvalid"
	// Saving a file from the editor (PUT /api/files/raw).
	MsgFileChanged        MessageCode = "FileChanged"
	MsgFileExists         MessageCode = "FileExists"
	MsgFileNotText        MessageCode = "FileNotText"
	MsgFileTooLargeToEdit MessageCode = "FileTooLargeToEdit"
	MsgFileVersionNeeded  MessageCode = "FileVersionNeeded"
	// Uploading a folder as a tar.gz (PUT /api/files/archive).
	MsgUploadNeedsFolder   MessageCode = "UploadNeedsFolder"
	MsgFolderExists        MessageCode = "FolderExists"
	MsgUploadTooLarge      MessageCode = "UploadTooLarge" // arg: the limit, as "100 MiB"
	MsgArchiveInvalid      MessageCode = "ArchiveInvalid"
	MsgArchiveEntryRefused MessageCode = "ArchiveEntryRefused" // arg: the entry's path in the archive
	MsgArchiveEmpty        MessageCode = "ArchiveEmpty"
	MsgUploadTooManyFiles  MessageCode = "UploadTooManyFiles" // arg: the limit
	MsgRequestTooLarge     MessageCode = "RequestTooLarge"    // arg: the limit, as "4 MiB"
	MsgNoSample            MessageCode = "NoSample"           // arg: template display name
	MsgSampleNameTaken     MessageCode = "SampleNameTaken"
	MsgInvalidRequest      MessageCode = "InvalidRequest"
	MsgNoSuchAddress       MessageCode = "NoSuchAddress"
	MsgMethodNotAllowed    MessageCode = "MethodNotAllowed"
	MsgServerError         MessageCode = "ServerError"
	MsgNotAvailableHere    MessageCode = "NotAvailableHere"

	MsgJobNotFound                MessageCode = "JobNotFound"
	MsgRunNotFound                MessageCode = "RunNotFound"
	MsgJobRunsRange               MessageCode = "JobRunsRange"
	MsgCronInvalid                MessageCode = "CronInvalid"     // arg: sanitized field detail
	MsgTimeZoneInvalid            MessageCode = "TimeZoneInvalid" // arg: zone
	MsgTimeZoneRequired           MessageCode = "TimeZoneRequired"
	MsgEngineNotInTemplate        MessageCode = "EngineNotInTemplate" // args: template, engine
	MsgKernelNotInTemplate        MessageCode = "KernelNotInTemplate" // args: template, kernel
	MsgJobsNotOnTemplate          MessageCode = "JobsNotOnTemplate"
	MsgTimeoutTooLong             MessageCode = "TimeoutTooLong"  // arg: max
	MsgParamInvalid               MessageCode = "ParamInvalid"    // args: name, type
	MsgFileWrongEngine            MessageCode = "FileWrongEngine" // arg: comma-separated extensions
	MsgAppLoginNeedsNetworkPolicy MessageCode = "AppLoginNeedsNetworkPolicy"
	MsgResumeStartsMissedRun      MessageCode = "ResumeStartsMissedRun"
	MsgDSTSkipped                 MessageCode = "DSTSkipped"  // args: day in words, the runs (MsgDSTOneRun or MsgDSTRuns)
	MsgDSTRepeated                MessageCode = "DSTRepeated" // args: day in words, the runs (MsgDSTOneRun or MsgDSTRuns)
	MsgDSTOneRun                  MessageCode = "DSTOneRun"   // arg: wall time
	MsgDSTRuns                    MessageCode = "DSTRuns"     // args: first and last wall time
	MsgLogsGone                   MessageCode = "LogsGone"
	MsgOutputTooLarge             MessageCode = "OutputTooLarge"
	MsgToolAnswerTooLarge         MessageCode = "ToolAnswerTooLarge" // arg: the cap in MiB
	MsgTooManyStreams             MessageCode = "TooManyStreams"     // arg: how many logs one person may follow at once
	MsgThumbnailBusy              MessageCode = "ThumbnailBusy"
	MsgRunStillActive             MessageCode = "RunStillActive"
	MsgNotAMember                 MessageCode = "NotAMember"
	MsgShareNotAllowed            MessageCode = "ShareNotAllowed"
	MsgShareTooOpen               MessageCode = "ShareTooOpen"       // arg: highest allowed level in plain words
	MsgShareTargetUnknown         MessageCode = "ShareTargetUnknown" // arg: the name that matched nobody
	MsgShareNeedsAppsHost         MessageCode = "ShareNeedsAppsHost"
	MsgShareExposesChannelApp     MessageCode = "ShareExposesChannelApp"
	MsgShareExposesChannelImage   MessageCode = "ShareExposesChannelImage"
	MsgShareChannelLookFirst      MessageCode = "ShareChannelLookFirst"
	MsgShareNoLook                MessageCode = "ShareNoLook"
	MsgShareChannelSessionOnly    MessageCode = "ShareChannelSessionOnly"
	MsgShareChannelTakeBack       MessageCode = "ShareChannelTakeBack"
	MsgShareChannelNotRunning     MessageCode = "ShareChannelNotRunning"
	MsgShareChannelChanged        MessageCode = "ShareChannelChanged"
	MsgChannelAppShared           MessageCode = "ChannelAppShared"
	MsgChannelAppRefused          MessageCode = "ChannelAppRefused" // arg: why (workspace.AppFilesError)
	MsgEditorsOnly                MessageCode = "EditorsOnly"
	MsgEditorsOwnerOnly           MessageCode = "EditorsOwnerOnly"
	MsgPublishNeedsOwner          MessageCode = "PublishNeedsOwner"
	MsgEditingOff                 MessageCode = "EditingOff"
	MsgEditingNeedsTapasCode      MessageCode = "EditingNeedsTapasCode"
	MsgEditingOutsideRepo         MessageCode = "EditingOutsideRepo"
	MsgEditingTemplate            MessageCode = "EditingTemplate"
	MsgEditingAPIAccess           MessageCode = "EditingAPIAccess"
	MsgEditingModelAccess         MessageCode = "EditingModelAccess"
	MsgEditorIsOwner              MessageCode = "EditorIsOwner"
	MsgEditorsAddOwner            MessageCode = "EditorsAddOwner"
	MsgEditorsTooMany             MessageCode = "EditorsTooMany" // arg: the most allowed
	MsgEditorsPublishRisk         MessageCode = "EditorsPublishRisk"
	MsgEditorsNoHome              MessageCode = "EditorsNoHome"
	MsgEditingNebi                MessageCode = "EditingNebi"
	MsgEditingOwnOrigin           MessageCode = "EditingOwnOrigin"
	MsgEditedNeedsAppsHost        MessageCode = "EditedNeedsAppsHost"
	MsgEditingNeedsFolder         MessageCode = "EditingNeedsFolder"
	MsgEditingOutsideCode         MessageCode = "EditingOutsideCode"
	MsgAlreadyEditable            MessageCode = "AlreadyEditable"
	MsgEditingTooLarge            MessageCode = "EditingTooLarge"
	MsgEditingEmpty               MessageCode = "EditingEmpty"
	MsgEditingNoHomeAccess        MessageCode = "EditingNoHomeAccess"
	MsgEditingHomeStarting        MessageCode = "EditingHomeStarting"
	MsgDraftNotFound              MessageCode = "DraftNotFound"
	MsgDraftMoved                 MessageCode = "DraftMoved"
	MsgDraftConflicts             MessageCode = "DraftConflicts" // args: whose draft, the files
	MsgNothingToPublish           MessageCode = "NothingToPublish"
	MsgVersionNotFound            MessageCode = "VersionNotFound"
	MsgRestoreNeedsOwner          MessageCode = "RestoreNeedsOwner"
	MsgActionPublish              MessageCode = "ActionPublish" // args: whose draft, its title
	MsgDraftAuthorLeft            MessageCode = "DraftAuthorLeft"
	MsgOwnerQueueFull             MessageCode = "OwnerQueueFull"
	MsgShareExposesCode           MessageCode = "ShareExposesCode" // what sharing an app that runs any code hands its viewers
	MsgShareExposesApp            MessageCode = "ShareExposesApp"  // ... an app that runs its own code
	MsgShareExposesSite           MessageCode = "ShareExposesSite" // ... a static site
	MsgTicketExpired              MessageCode = "TicketExpired"
	MsgAccessPrivate              MessageCode = "AccessPrivate" // the words for each level, used inside MsgShareTooOpen
	MsgAccessRestricted           MessageCode = "AccessRestricted"
	MsgAccessSignedIn             MessageCode = "AccessSignedIn"
	MsgAccessPublic               MessageCode = "AccessPublic"
	MsgAccessLabelRestricted      MessageCode = "AccessLabelRestricted" // the General access buttons
	MsgAccessLabelSignedIn        MessageCode = "AccessLabelSignedIn"
	MsgAccessLabelPublic          MessageCode = "AccessLabelPublic"
	MsgNothingShared              MessageCode = "NothingShared"
	MsgPersonInactive             MessageCode = "PersonInactive"
	MsgIdpOutageBanner            MessageCode = "IdpOutageBanner" // arg: the time the grace period ends
	MsgTemplateAdminOnly          MessageCode = "TemplateAdminOnly"
	MsgLocalSignInLabel           MessageCode = "LocalSignInLabel"
	MsgOIDCSignInLabel            MessageCode = "OIDCSignInLabel"
	MsgPickTeam                   MessageCode = "PickTeam"
	MsgNoTeam                     MessageCode = "NoTeam"
	MsgTeamNotYours               MessageCode = "TeamNotYours"
	MsgRunNotStarted              MessageCode = "RunNotStarted"
	MsgJobChanged                 MessageCode = "JobChanged"

	MsgCommandRequired         MessageCode = "CommandRequired"
	MsgCommandTooLong          MessageCode = "CommandTooLong"
	MsgCommandInvalid          MessageCode = "CommandInvalid" // arg: the parser's description with line:column
	MsgCommandVariable         MessageCode = "CommandVariable"
	MsgCommandPlaceholder      MessageCode = "CommandPlaceholder"
	MsgCommandNotTaken         MessageCode = "CommandNotTaken"
	MsgJobCommandRequired      MessageCode = "JobCommandRequired"
	MsgJobCommandVariable      MessageCode = "JobCommandVariable"
	MsgJobCommandPlaceholder   MessageCode = "JobCommandPlaceholder"
	MsgJobCommandNotTaken      MessageCode = "JobCommandNotTaken"
	MsgImageRequired           MessageCode = "ImageRequired"
	MsgImageInvalid            MessageCode = "ImageInvalid"
	MsgImageRegistryNotAllowed MessageCode = "ImageRegistryNotAllowed" // args: the image's registry, the allowed list
	MsgImageNotTaken           MessageCode = "ImageNotTaken"
	MsgPortInvalid             MessageCode = "PortInvalid"
	MsgPortNotTaken            MessageCode = "PortNotTaken"

	MsgTokenInvalid            MessageCode = "TokenInvalid"
	MsgTokenReadOnly           MessageCode = "TokenReadOnly"
	MsgTokenSignInAgain        MessageCode = "TokenSignInAgain"
	MsgTokenConnectorsOnly     MessageCode = "TokenConnectorsOnly"
	MsgTokenChannelOnly        MessageCode = "TokenChannelOnly"
	MsgTokenModelOnly          MessageCode = "TokenModelOnly"
	MsgAppModelTooMany         MessageCode = "AppModelTooMany"
	MsgTokenCannotManageTokens MessageCode = "TokenCannotManageTokens"
	MsgTokenNotFound           MessageCode = "TokenNotFound"
	MsgTokenNameInvalid        MessageCode = "TokenNameInvalid"
	MsgTokenScopeInvalid       MessageCode = "TokenScopeInvalid"
	MsgTokenExpiryInvalid      MessageCode = "TokenExpiryInvalid"
	MsgTokenExpiryTooLong      MessageCode = "TokenExpiryTooLong" // arg: the most days allowed
	MsgTokenAdminNotAllowed    MessageCode = "TokenAdminNotAllowed"
	MsgSignInBusy              MessageCode = "SignInBusy"
	// Agent-facing text of the built-in Frames connector (internal/gateway/frames_connector.go).
	MsgFramesSignInAgain MessageCode = "FramesSignInAgain"
	MsgModeWordsPerUser  MessageCode = "ModeWordsPerUser" // where files are, inside a sentence
	MsgModeWordsShared   MessageCode = "ModeWordsShared"
	MsgHomeLabelPerUser  MessageCode = "HomeLabelPerUser" // the sidebar line
	MsgHomeLabelShared   MessageCode = "HomeLabelShared"
	MsgPlaceInvalid      MessageCode = "PlaceInvalid"
	MsgNotFound          MessageCode = "NotFound"
	MsgHomesPerNode      MessageCode = "HomesPerNode" // args: count, CSI driver
	// The first line of the admin storage page: where files are.
	MsgStorageSummaryOneMachine MessageCode = "StorageSummaryOneMachine"
	MsgStorageSummaryPerUser    MessageCode = "StorageSummaryPerUser"
	MsgStorageSummaryShared     MessageCode = "StorageSummaryShared"
	MsgStorageNothingNeeded     MessageCode = "StorageNothingNeeded"

	// Actions and plans: what a proposed change does, and the plan's states.
	MsgActionStart      MessageCode = "ActionStart"      // arg: app display name
	MsgActionStop       MessageCode = "ActionStop"       // arg: app display name
	MsgActionRestart    MessageCode = "ActionRestart"    // arg: app display name
	MsgActionDelete     MessageCode = "ActionDelete"     // arg: app display name
	MsgActionResize     MessageCode = "ActionResize"     // args: app display name, size display name
	MsgActionNotNeeded  MessageCode = "ActionNotNeeded"  // arg: app display name
	MsgActionNotAllowed MessageCode = "ActionNotAllowed" // a proposal outside what may be asked here
	MsgPlanNotFound     MessageCode = "PlanNotFound"
	MsgPlanDone         MessageCode = "PlanDone" // arg: the state in words (MsgPlanState*)
	MsgPlanStateApplied MessageCode = "PlanStateApplied"
	MsgPlanStateReject  MessageCode = "PlanStateRejected"
	MsgPlanStateFailed  MessageCode = "PlanStateFailed"
	MsgPlanSessionOnly  MessageCode = "PlanSessionOnly"
	// Giving an app a secret, or taking it off, by plan.
	MsgActionAttachSecret     MessageCode = "ActionAttachSecret"     // args: app display name, secret name, variable name
	MsgActionAttachSecretInfo MessageCode = "ActionAttachSecretInfo" // what the action does, for an agent
	MsgActionDetachSecret     MessageCode = "ActionDetachSecret"     // args: secret name, variable name, app display name
	MsgActionDetachSecretInfo MessageCode = "ActionDetachSecretInfo" // what the action does, for an agent
	MsgAgentOwnAppSecret      MessageCode = "AgentOwnAppSecret"
	MsgEnvNoSecret            MessageCode = "EnvNoSecret" // args: app display name, variable name
	MsgPlansListPersonOnly    MessageCode = "PlansListPersonOnly"
	// Creating an app by plan (create-app).
	MsgActionCreateApp     MessageCode = "ActionCreateApp"     // args: app display name, template display name
	MsgActionCreateAppInfo MessageCode = "ActionCreateAppInfo" // what the action does, for an agent
	MsgCreateAppOwnOnly    MessageCode = "CreateAppOwnOnly"
	// MsgAppPlanAgentToken: a coding agent proposed an app that would get
	// a token acting as its owner.
	MsgAppPlanAgentToken MessageCode = "AppPlanAgentToken" // arg: the template
	// What a create-app plan's app gets that acts as the person.
	MsgCreateAppAPIToken  MessageCode = "CreateAppAPIToken" // arg: the access in words
	MsgCreateAppNebiToken MessageCode = "CreateAppNebiToken"
	MsgCreateAppModelKey  MessageCode = "CreateAppModelKey"
	// A create-app plan approved after what it pinned changed.
	MsgCreateAppTemplateChanged MessageCode = "CreateAppTemplateChanged" // arg: the template
	MsgCreateAppAgentChanged    MessageCode = "CreateAppAgentChanged"    // arg: the agent's short name
	// The files a create-app plan carries (params files and filesBase64).
	MsgCreateAppFilesInvalid     MessageCode = "CreateAppFilesInvalid"
	MsgCreateAppFilePath         MessageCode = "CreateAppFilePath"      // arg: the path as given
	MsgCreateAppFileNotBase64    MessageCode = "CreateAppFileNotBase64" // arg: the path
	MsgCreateAppFolderTaken      MessageCode = "CreateAppFolderTaken"   // arg: the folder of the home
	MsgCreateAppEntryNeeded      MessageCode = "CreateAppEntryNeeded"
	MsgCreateAppEntryUnknown     MessageCode = "CreateAppEntryUnknown" // arg: the file as given
	MsgCreateAppFilesChanged     MessageCode = "CreateAppFilesChanged"
	MsgCreateAppFilesKept        MessageCode = "CreateAppFilesKept" // args: the folder, why the app was not created
	MsgCreateAppFilesLockedAgent MessageCode = "CreateAppFilesLockedAgent"
	// MsgAgentAppCannotLock: a locked coding agent asked for an app that
	// could not start in its lock (workspace.AppCannotLock).
	MsgAgentAppCannotLock MessageCode = "AgentAppCannotLock" // arg: why, in words that follow "it cannot:"

	// Business approval requests from apps (internal/approvals).
	MsgApprovalNotFound      MessageCode = "ApprovalNotFound"
	MsgApprovalDone          MessageCode = "ApprovalDone" // arg: the state in words (MsgApprovalState*)
	MsgApprovalStateApproved MessageCode = "ApprovalStateApproved"
	MsgApprovalStateDeclined MessageCode = "ApprovalStateDeclined"
	MsgApprovalStateExpired  MessageCode = "ApprovalStateExpired"
	MsgApprovalStateCancel   MessageCode = "ApprovalStateCancelled"
	MsgApprovalNotYourTurn   MessageCode = "ApprovalNotYourTurn"
	MsgApprovalStepDecided   MessageCode = "ApprovalStepDecided" // args: the step now waiting, how many steps
	MsgApprovalOwnRequest    MessageCode = "ApprovalOwnRequest"
	MsgApprovalTooMany       MessageCode = "ApprovalTooMany"
	MsgApprovalDecidedAStep  MessageCode = "ApprovalDecidedAStep"
	MsgApprovalAppTokenOnly  MessageCode = "ApprovalAppTokenOnly"
	MsgApprovalNotForAgents  MessageCode = "ApprovalNotForAgents"
	MsgApprovalSessionOnly   MessageCode = "ApprovalSessionOnly"
	MsgApprovalPersonOnly    MessageCode = "ApprovalPersonOnly"
	MsgApprovalTitle         MessageCode = "ApprovalTitle"   // arg: max characters
	MsgApprovalDetails       MessageCode = "ApprovalDetails" // arg: max characters
	MsgApprovalRef           MessageCode = "ApprovalRef"     // arg: max characters
	MsgApprovalExpiry        MessageCode = "ApprovalExpiry"  // args: min and max seconds
	MsgApprovalCallbackPath  MessageCode = "ApprovalCallbackPath"
	MsgApprovalSteps         MessageCode = "ApprovalSteps" // args: max steps, max approvers per step
	MsgApprovalApprover      MessageCode = "ApprovalApprover"
	MsgApprovalUnknownPerson MessageCode = "ApprovalUnknownPerson" // arg: the id given
	MsgApprovalComment       MessageCode = "ApprovalComment"       // arg: max characters

	// AI features: their states, shown in place of an answer.
	MsgAIOff            MessageCode = "AIOff"
	MsgAISelfTestFailed MessageCode = "AISelfTestFailed"
	MsgAIUnavailable    MessageCode = "AIUnavailable"
	MsgAIBusy           MessageCode = "AIBusy" // arg: seconds to wait
	MsgAIInvalidAnswer  MessageCode = "AIInvalidAnswer"
	MsgAIBudgetUsed     MessageCode = "AIBudgetUsed" // arg: reset time in words
	MsgAIRedacted       MessageCode = "AIRedacted"   // arg: count
	MsgAIWithheld       MessageCode = "AIWithheld"   // arg: count
	MsgAITrimmed        MessageCode = "AITrimmed"    // args: used, total
	MsgAIOwnerOnly      MessageCode = "AIOwnerOnly"
	MsgAILinkRemoved    MessageCode = "AILinkRemoved"
	MsgAINothingToTell  MessageCode = "AINothingToTell"
	MsgAITooManyAsks    MessageCode = "AITooManyAsks"
	MsgAdminOnly        MessageCode = "AdminOnly"
	MsgRestoreHeld      MessageCode = "RestoreHeldStart"
	MsgRestoreNotFound  MessageCode = "RestoreNotFound"

	// Person mode: the person's AI access and spend limit.
	MsgAIAccessOff     MessageCode = "AIAccessOff"
	MsgAIAccessBlocked MessageCode = "AIAccessBlocked"
	MsgAISpendLimit    MessageCode = "AISpendLimit"
	MsgModelNotAllowed MessageCode = "ModelNotAllowed"

	// The model proxy could not check the person's access or read their
	// model list; neither is an answer about the person.
	MsgAIAccessUnavailable  MessageCode = "AIAccessUnavailable"
	MsgModelListUnavailable MessageCode = "ModelListUnavailable"

	// Person mode: the person's spend and limit, and the admin's limits,
	// read and changed in the LLM serving pack.
	MsgAILimitUnavailable     MessageCode = "AILimitUnavailable"
	MsgAILimitNoCaller        MessageCode = "AILimitNoCaller"
	MsgAILimitsSessionOnly    MessageCode = "AILimitsSessionOnly"
	MsgAILimitsPersonModeOnly MessageCode = "AILimitsPersonModeOnly"
	MsgAILimitsOff            MessageCode = "AILimitsOff"
	MsgAILimitsForbidden      MessageCode = "AILimitsForbidden"
	MsgAILimitsInvalid        MessageCode = "AILimitsInvalid"
	MsgAILimitsUnavailable    MessageCode = "AILimitsUnavailable"

	MsgBackupNotFound      MessageCode = "BackupNotFound"
	MsgBackupNotHere       MessageCode = "BackupNotHere"
	MsgBackupUnreadable    MessageCode = "BackupUnreadable"
	MsgNoBackupBucket      MessageCode = "NoBackupBucket"
	MsgHomeNotFound        MessageCode = "HomeNotFound"
	MsgSnapshotNotFound    MessageCode = "SnapshotNotFound"
	MsgHomeRestoreRunning  MessageCode = "HomeRestoreRunning"
	MsgNoBackupJob         MessageCode = "NoBackupJob"
	MsgBackupRunUnknown    MessageCode = "BackupRunUnknown"
	MsgRestoreOwnerGone    MessageCode = "RestoreOwnerGone"    // arg: the owner's identity name
	MsgRestoreTemplateGone MessageCode = "RestoreTemplateGone" // arg: the template name
	MsgRestoreExists       MessageCode = "RestoreExists"
	MsgRestoreCreate       MessageCode = "RestoreCreate"
	MsgRestoreCreated      MessageCode = "RestoreCreated"

	MsgImportTooLarge   MessageCode = "ImportTooLarge"
	MsgImportTooMany    MessageCode = "ImportTooMany" // arg: the most apps a file may hold
	MsgImportUnreadable MessageCode = "ImportUnreadable"
	MsgImportNotAnApp   MessageCode = "ImportNotAnApp" // arg: the decoder's description
	MsgImportExists     MessageCode = "ImportExists"   // arg: the display name

	MsgThumbnailNotImage MessageCode = "ThumbnailNotImage"
	MsgThumbnailTooLarge MessageCode = "ThumbnailTooLarge"
	MsgThumbnailNone     MessageCode = "ThumbnailNone"
	MsgImportCreate      MessageCode = "ImportCreate"
	MsgImportCreated     MessageCode = "ImportCreated"
	MsgImportSkipped     MessageCode = "ImportSkipped"

	// Apps from a Git repository and their previews.
	MsgGitURLInvalid        MessageCode = "GitURLInvalid"
	MsgGitURLNotHTTPS       MessageCode = "GitURLNotHTTPS"
	MsgGitURLHasCredentials MessageCode = "GitURLHasCredentials"
	MsgSourcePathInvalid    MessageCode = "SourcePathInvalid"
	MsgPreviewsNeedGitHub   MessageCode = "PreviewsNeedGitHub"
	MsgPreviewsTooMany      MessageCode = "PreviewsTooMany" // arg: the most previews allowed
	MsgPreviewForksWarning  MessageCode = "PreviewForksWarning"
	MsgTemplateNeedsRepo    MessageCode = "TemplateNeedsRepo"
	MsgTemplateNoRepo       MessageCode = "TemplateNoRepo"
	MsgWebhookSecretOnce    MessageCode = "WebhookSecretOnce"
	MsgPreviewManaged       MessageCode = "PreviewManaged"
	MsgNothingToRedeploy    MessageCode = "NothingToRedeploy"
	MsgWebhookSignature     MessageCode = "WebhookSignature"
	MsgWebhookTooLarge      MessageCode = "WebhookTooLarge"
	MsgWebhookRateLimited   MessageCode = "WebhookRateLimited"

	// Memories.
	MsgMemoryOff         MessageCode = "MemoryOff"
	MsgMemoryUnreachable MessageCode = "MemoryUnreachable"
	MsgMemoryNotFound    MessageCode = "MemoryNotFound"

	MsgMemoryDeleteSessionOnly MessageCode = "MemoryDeleteSessionOnly"

	// Report a gap (gapReports).
	MsgGapReportsOff           MessageCode = "GapReportsOff"
	MsgGapReportNotFound       MessageCode = "GapReportNotFound"
	MsgGapReportSessionOnly    MessageCode = "GapReportSessionOnly"
	MsgGapReportTooMany        MessageCode = "GapReportTooMany" // arg: the most reports one person may send in a day
	MsgGapKindInvalid          MessageCode = "GapKindInvalid"
	MsgGapTitleInvalid         MessageCode = "GapTitleInvalid" // arg: the most characters a title may have
	MsgGapFieldMissing         MessageCode = "GapFieldMissing"
	MsgGapFieldNotForKind      MessageCode = "GapFieldNotForKind"
	MsgGapFieldTooLong         MessageCode = "GapFieldTooLong" // arg: the most characters the field may have
	MsgGapFileTooLarge         MessageCode = "GapFileTooLarge"
	MsgGapFilesWaiting         MessageCode = "GapFilesWaiting" // arg: the most pictures that may wait for a report
	MsgGapFileUnknown          MessageCode = "GapFileUnknown"
	MsgGapFilesTooMany         MessageCode = "GapFilesTooMany" // arg: the most pictures one report may have
	MsgGapFileNotFound         MessageCode = "GapFileNotFound"
	MsgGapChatMessageGone      MessageCode = "GapChatMessageGone"
	MsgGapChatTooLarge         MessageCode = "GapChatTooLarge" // arg: the most a chat's copy may be, in MB
	MsgGapChatNotFound         MessageCode = "GapChatNotFound"
	MsgGapChatsTooMany         MessageCode = "GapChatsTooMany" // arg: the most chats one report may have
	MsgGapChatsNotJSON         MessageCode = "GapChatsNotJSON"
	MsgGapListAllReviewersOnly MessageCode = "GapListAllReviewersOnly"
	MsgGapNotForAppTokens      MessageCode = "GapNotForAppTokens"

	// Secrets.
	MsgSecretNotFound         MessageCode = "SecretNotFound"
	MsgSecretNameInvalid      MessageCode = "SecretNameInvalid"
	MsgSecretNameTaken        MessageCode = "SecretNameTaken"
	MsgSecretValueInvalid     MessageCode = "SecretValueInvalid"
	MsgSecretNoteTooLong      MessageCode = "SecretNoteTooLong"
	MsgSecretInUse            MessageCode = "SecretInUse" // arg: the apps and jobs that use it
	MsgSecretsTooMany         MessageCode = "SecretsTooMany"
	MsgSecretsUnavailable     MessageCode = "SecretsUnavailable"
	MsgSecretUnknown          MessageCode = "SecretUnknown" // arg: the secret name
	MsgEnvNameInvalid         MessageCode = "EnvNameInvalid"
	MsgEnvNameReserved        MessageCode = "EnvNameReserved" // arg: the name
	MsgEnvNameRepeated        MessageCode = "EnvNameRepeated" // arg: the name
	MsgEnvTooMany             MessageCode = "EnvTooMany"
	MsgSecretsNotOnPreviews   MessageCode = "SecretsNotOnPreviews"
	MsgSecretsOwnerOnly       MessageCode = "SecretsOwnerOnly"
	MsgSecretsNotForAppTokens MessageCode = "SecretsNotForAppTokens"
	MsgSecretsHeldOwnerOnly   MessageCode = "SecretsHeldOwnerOnly"
	MsgWorkloadTokenReadOnly  MessageCode = "WorkloadTokenReadOnly"
	MsgFilesNotForAppTokens   MessageCode = "FilesNotForAppTokens"
	MsgAgentAppChatOnly       MessageCode = "AgentAppChatOnly"
	MsgAgentAppRefused        MessageCode = "AgentAppRefused"
	MsgAgentAppStopped        MessageCode = "AgentAppStopped"
	MsgAgentAppNoAnswer       MessageCode = "AgentAppNoAnswer"
	MsgAgentAppNoUpgrade      MessageCode = "AgentAppNoUpgrade"
	MsgAgentAppTooMany        MessageCode = "AgentAppTooMany"
	MsgChatNotForAppTokens    MessageCode = "ChatNotForAppTokens"
	MsgChatOff                MessageCode = "ChatOff"
	MsgChatNoApp              MessageCode = "ChatNoApp"
	MsgChatNotRunning         MessageCode = "ChatNotRunning"
	MsgChannelUnavailable     MessageCode = "ChannelUnavailable"
	MsgChannelNoNetworkPolicy MessageCode = "ChannelNoNetworkPolicy"
	MsgChannelOwnKey          MessageCode = "ChannelOwnKey"
	MsgChannelClosed          MessageCode = "ChannelClosed"
	MsgChannelSlow            MessageCode = "ChannelSlow"
	MsgChatUnavailable        MessageCode = "ChatUnavailable"
	MsgChatAppOutdated        MessageCode = "ChatAppOutdated"
	MsgChatOwnSignInOnly      MessageCode = "ChatOwnSignInOnly"
	MsgChatNotFound           MessageCode = "ChatNotFound"
	MsgChatBusy               MessageCode = "ChatBusy"
	MsgChatTooMany            MessageCode = "ChatTooMany"
	MsgChatMessageInvalid     MessageCode = "ChatMessageInvalid" // arg: the most characters a message may have
	MsgChatAppExists          MessageCode = "ChatAppExists"      // arg: the display name of the person's chat app
	MsgChatModelNotAllowed    MessageCode = "ChatModelNotAllowed"
	MsgChatModelUnavailable   MessageCode = "ChatModelUnavailable"
	MsgChatUploadTooLarge     MessageCode = "ChatUploadTooLarge" // arg: the limit, as "25 MiB"
	MsgChatUploadHomeFull     MessageCode = "ChatUploadHomeFull"
	MsgChatUploadNoLength     MessageCode = "ChatUploadNoLength"
	MsgChatUploadFolderBad    MessageCode = "ChatUploadFolderBad"
	MsgChatFileInvalid        MessageCode = "ChatFileInvalid"
	MsgChatImageInvalid       MessageCode = "ChatImageInvalid"
	MsgChatTextNotRead        MessageCode = "ChatTextNotRead"
	MsgAIModelsNoAgents       MessageCode = "AIModelsNoAgents"
	MsgAIModelsModel          MessageCode = "AIModelsModel"
	MsgAIModelsTooMany        MessageCode = "AIModelsTooMany"
	MsgAIModelsImages         MessageCode = "AIModelsImages"
	MsgAIModelsNoList         MessageCode = "AIModelsNoList"
	MsgChatTextAppOutdated    MessageCode = "ChatTextAppOutdated"
	MsgChatImageTooLarge      MessageCode = "ChatImageTooLarge"
	MsgChatImagesNoRoom       MessageCode = "ChatImagesNoRoom"
	MsgChatNoImages           MessageCode = "ChatNoImages"
	MsgChatCommandReserved    MessageCode = "ChatCommandReserved"
	MsgChatTitleInvalid       MessageCode = "ChatTitleInvalid" // arg: the most characters a title may have
	MsgChatFramesOff          MessageCode = "ChatFramesOff"
	MsgAgentNeedsPerson       MessageCode = "AgentNeedsPerson"
	MsgAgentMustAsk           MessageCode = "AgentMustAsk"
	MsgAgentBrowserOnly       MessageCode = "AgentBrowserOnly"
	MsgAgentBaseURLInvalid    MessageCode = "AgentBaseURLInvalid"
	MsgAgentModelInvalid      MessageCode = "AgentModelInvalid"
	MsgAgentKeyRequired       MessageCode = "AgentKeyRequired"
	MsgKeyForNewAddress       MessageCode = "KeyForNewAddress"
	MsgAgentRequestInvalid    MessageCode = "AgentRequestInvalid"
	MsgAgentUnavailable       MessageCode = "AgentUnavailable"
	MsgAgentPromptNotTaken    MessageCode = "AgentPromptNotTaken"
	MsgAISettingsBaseURL      MessageCode = "AISettingsBaseURL"
	MsgAISettingsBaseURLHost  MessageCode = "AISettingsBaseURLHost"
	MsgAISettingsModel        MessageCode = "AISettingsModel"
	MsgAISettingsKey          MessageCode = "AISettingsKey"
	MsgAISettingsKeyOrRemove  MessageCode = "AISettingsKeyOrRemove"
	// ai.identity person: Admin > Models changes the model only.
	MsgAISettingsModelOnly MessageCode = "AISettingsModelOnly"
	// Letting a coding agent act without asking (model.App.TrustedUntil).
	// What a locked coding agent can open besides its project.
	MsgFoldersOwnerOnly MessageCode = "FoldersOwnerOnly"
	MsgFoldersNotLocked MessageCode = "FoldersNotLocked"
	MsgFolderRefused    MessageCode = "FolderRefused" // arg: why, a sentence without its full stop
	MsgTrustSessionOnly MessageCode = "TrustSessionOnly"
	MsgTrustOwnerOnly   MessageCode = "TrustOwnerOnly"
	MsgTrustNotAgent    MessageCode = "TrustNotAgent"
	MsgTrustHours       MessageCode = "TrustHours"
	MsgTrustTurnedOff   MessageCode = "TrustTurnedOff"
	// A coding agent's device login (RFC 8628 shape), approved in the browser.
	MsgDeviceTooManyStarts MessageCode = "DeviceTooManyStarts"
	MsgDevicePending       MessageCode = "DevicePending"
	MsgDeviceSlowDown      MessageCode = "DeviceSlowDown"
	MsgDeviceDenied        MessageCode = "DeviceDenied"
	MsgDeviceExpired       MessageCode = "DeviceExpired"
	MsgDeviceUnknown       MessageCode = "DeviceUnknown"
	MsgDeviceDecided       MessageCode = "DeviceDecided"
	MsgDeviceSessionOnly   MessageCode = "DeviceSessionOnly"
	MsgDeviceNameInvalid   MessageCode = "DeviceNameInvalid"
	MsgAISettingsOff       MessageCode = "AISettingsOff"
	MsgRewriteOwnerOnly    MessageCode = "RewriteOwnerOnly"
	MsgEnvValueInvalid     MessageCode = "EnvValueInvalid"
	MsgEnvValueOrSecret    MessageCode = "EnvValueOrSecret"
	MsgWebhookUnknown      MessageCode = "WebhookUnknown"

	// Agent access (agentTokens): a person turning it off, and an admin's
	// look-up, revoke and allow, all in the browser only.
	MsgAgentAccessSessionOnly MessageCode = "AgentAccessSessionOnly"
	// Connectors: MCP servers an admin adds and people connect their own
	// accounts to (internal/connectors and its routes).
	MsgConnectorNotFound            MessageCode = "ConnectorNotFound"
	MsgConnectorsOff                MessageCode = "ConnectorsOff"
	MsgConnectorSlugTaken           MessageCode = "ConnectorSlugTaken" // arg: the slug
	MsgConnectorURLNotAllowed       MessageCode = "ConnectorURLNotAllowed"
	MsgConnectorSecretForNewAddress MessageCode = "ConnectorSecretForNewAddress"
	MsgConnectorNotConnected        MessageCode = "ConnectorNotConnected" // args: the connector's name, where to connect it
	MsgConnectorSignInFailed        MessageCode = "ConnectorSignInFailed" // arg: the OAuth error code the vendor answered
	MsgConnectorSignInExpired       MessageCode = "ConnectorSignInExpired"
	MsgConnectorNeedsOAuthClient    MessageCode = "ConnectorNeedsOAuthClient"
	MsgConnectorServerMoved         MessageCode = "ConnectorServerMoved"
	MsgConnectorClientRejected      MessageCode = "ConnectorClientRejected"
	MsgConnectorToolNotFound        MessageCode = "ConnectorToolNotFound"
	MsgConnectorCallChanged         MessageCode = "ConnectorCallChanged"
	MsgConnectorForAgents           MessageCode = "ConnectorForAgents"
	MsgConnectorDeniedByPolicy      MessageCode = "ConnectorDeniedByPolicy" // arg: the policy's reason, a sentence without its full stop
	MsgConnectorNotForAppTokens     MessageCode = "ConnectorNotForAppTokens"
	MsgConnectorSessionOnly         MessageCode = "ConnectorSessionOnly"
	MsgConnectorChangeSessionOnly   MessageCode = "ConnectorChangeSessionOnly"
	MsgConnectorChanged             MessageCode = "ConnectorChanged"
	MsgConnectorSlugInvalid         MessageCode = "ConnectorSlugInvalid"
	MsgConnectorNameInvalid         MessageCode = "ConnectorNameInvalid"
	MsgConnectorScopesInvalid       MessageCode = "ConnectorScopesInvalid"
	MsgConnectorGroupsInvalid       MessageCode = "ConnectorGroupsInvalid"
	MsgConnectorToolModesInvalid    MessageCode = "ConnectorToolModesInvalid"
	MsgConnectorEndpointsPaired     MessageCode = "ConnectorEndpointsPaired"
	MsgConnectorCatalogUnknown      MessageCode = "ConnectorCatalogUnknown"
	MsgConnectorArgumentsInvalid    MessageCode = "ConnectorArgumentsInvalid"
	MsgConnectorNoAnswer            MessageCode = "ConnectorNoAnswer"
	MsgConnectorCallFailed          MessageCode = "ConnectorCallFailed"
	MsgConnectorSaid                MessageCode = "ConnectorSaid"
	// Why a connection does not work now, from the last exchange with the
	// vendor (vault), for people and their agents.
	MsgConnectorSettingsChanged MessageCode = "ConnectorSettingsChanged" // args: the connector's name, where to connect it
	MsgConnectorUnavailable     MessageCode = "ConnectorUnavailable"     // arg: the connector's name
	MsgConnectorCheckTooSoon    MessageCode = "ConnectorCheckTooSoon"
	// A connector's shared connections: accounts an admin connected for
	// some groups (vault, the connector routes).
	MsgConnectorKeyHeaderNotAllowed MessageCode = "ConnectorKeyHeaderNotAllowed"
	MsgConnectorKeyInvalid          MessageCode = "ConnectorKeyInvalid"
	MsgConnectorSharedNotFound      MessageCode = "ConnectorSharedNotFound"
	MsgConnectorSharedName          MessageCode = "ConnectorSharedName"
	MsgConnectorSharedNameTaken     MessageCode = "ConnectorSharedNameTaken"
	MsgConnectorSharedSameAccount   MessageCode = "ConnectorSharedSameAccount"
	MsgConnectorSharedOtherAccount  MessageCode = "ConnectorSharedOtherAccount"
	MsgConnectorSharedGone          MessageCode = "ConnectorSharedGone"   // args: the connector's name, where to choose
	MsgConnectorSharedLapsed        MessageCode = "ConnectorSharedLapsed" // args: the account, the connector's name
	// MsgConnectorViaShared ends a plan's summary when the call goes
	// through a shared connection, MsgConnectorToolShared starts what an
	// agent reads of such a tool, and MsgConnectorAnswerShared ends its
	// answer.
	MsgConnectorViaShared       MessageCode = "ConnectorViaShared"    // arg: the account
	MsgConnectorToolShared      MessageCode = "ConnectorToolShared"   // args: the connector's name, the account
	MsgConnectorAnswerShared    MessageCode = "ConnectorAnswerShared" // args: the connector's name, the account
	MsgConnectorConnectionMoved MessageCode = "ConnectorConnectionMoved"
	MsgConnectorAnswerWithheld  MessageCode = "ConnectorAnswerWithheld"
	// What an agent reads when a calendar listing that a Workspace policy
	// refused was asked again in parts (broker, narrow.go), or could not be.
	MsgConnectorEventsWithheld   MessageCode = "ConnectorEventsWithheld" // arg: the windows left out, "start to end; ..."
	MsgConnectorEventsNotAsked   MessageCode = "ConnectorEventsNotAsked" // arg: the windows not asked for, "start to end; ..."
	MsgConnectorRangeNotNarrowed MessageCode = "ConnectorRangeNotNarrowed"
	// What an agent that waited on a held call (broker, hold.go) reads
	// once the person decided, or nobody did.
	MsgConnectorCallDeclined  MessageCode = "ConnectorCallDeclined"
	MsgConnectorCallApproved  MessageCode = "ConnectorCallApproved"
	MsgConnectorCallWithdrawn MessageCode = "ConnectorCallWithdrawn"
	MsgPlanAnsweredInstead    MessageCode = "PlanAnsweredInstead"
	// What Home reads about the person's calendar (gateway/calendar).
	MsgCalendarSessionOnly  MessageCode = "CalendarSessionOnly"
	MsgCalendarRange        MessageCode = "CalendarRange"
	MsgCalendarOff          MessageCode = "CalendarOff"
	MsgCalendarNone         MessageCode = "CalendarNone"
	MsgCalendarNotConnected MessageCode = "CalendarNotConnected" // arg: the connector's name
	MsgCalendarDenied       MessageCode = "CalendarDenied"       // arg: the connector's name
	MsgCalendarFailed       MessageCode = "CalendarFailed"

	// Knowledge's Frames, read for the person in their browser.
	MsgFramesPageSessionOnly MessageCode = "FramesPageSessionOnly"
	MsgFramesPageOff         MessageCode = "FramesPageOff"
	MsgFramesPageSignIn      MessageCode = "FramesPageSignIn"
	MsgFramesPageDenied      MessageCode = "FramesPageDenied"
	MsgFramesPageFailed      MessageCode = "FramesPageFailed"
	MsgFrameName             MessageCode = "FrameName"
	MsgFrameNotFound         MessageCode = "FrameNotFound" // arg: the Frame's name

	// Reading the audit log (gateway/audit).
	MsgAuditPageOff       MessageCode = "AuditPageOff"
	MsgAuditNotAllowed    MessageCode = "AuditNotAllowed"
	MsgAuditFilterInvalid MessageCode = "AuditFilterInvalid" // arg: the filter's name, never its value
	MsgAuditQueryInvalid  MessageCode = "AuditQueryInvalid"
	MsgAuditRangeInvalid  MessageCode = "AuditRangeInvalid"
	MsgAuditCursorInvalid MessageCode = "AuditCursorInvalid"
	// Why every application's events could not be read.
	MsgAuditSignInAgain         MessageCode = "AuditSignInAgain"
	MsgAuditPlatformSessionOnly MessageCode = "AuditPlatformSessionOnly"
	MsgAuditRouteTimeout        MessageCode = "AuditRouteTimeout"
	MsgAuditRouteFailed         MessageCode = "AuditRouteFailed"
	// Why the broker refused a job's connector call, kept as the run's
	// refusal (job_run_refusals). Each takes the tool first.
	MsgJobCallNotListed              MessageCode = "JobCallNotListed"
	MsgJobCallGrantJobChanged        MessageCode = "JobCallGrantJobChanged"
	MsgJobCallGrantToolModeChanged   MessageCode = "JobCallGrantToolModeChanged"
	MsgJobCallGrantOwnerEmailChanged MessageCode = "JobCallGrantOwnerEmailChanged"
	MsgJobCallGrantEnded             MessageCode = "JobCallGrantEnded"      // args: the tool, when the approval ended
	MsgJobCallDeniedByJobRule        MessageCode = "JobCallDeniedByJobRule" // args: the tool, the rules' descriptions, without a full stop
	MsgJobCallDeniedByOrgRule        MessageCode = "JobCallDeniedByOrgRule" // args: the tool, the policy's reason, without a full stop
	MsgJobCallNeedsApproval          MessageCode = "JobCallNeedsApproval"   // args: the tool, the policy's reason, without a full stop
	// The same three for a rule that gave no reason; each takes the tool.
	MsgJobCallDeniedByJobRuleNoReason MessageCode = "JobCallDeniedByJobRuleNoReason"
	MsgJobCallDeniedByOrgRuleNoReason MessageCode = "JobCallDeniedByOrgRuleNoReason"
	MsgJobCallNeedsApprovalNoReason   MessageCode = "JobCallNeedsApprovalNoReason"
	MsgJobCallConnectorChanged        MessageCode = "JobCallConnectorChanged"
	MsgJobCallConnectionChanged       MessageCode = "JobCallConnectionChanged" // arg: the tool, slug__tool
	MsgJobCallSharedLapsed            MessageCode = "JobCallSharedLapsed"      // args: the tool, the account, the connector's name
	MsgJobCallNotConnected            MessageCode = "JobCallNotConnected"      // args: the tool, the connector's name, where to connect it
	MsgJobCallSignInNeeded            MessageCode = "JobCallSignInNeeded"
	MsgJobCallSettingsChanged         MessageCode = "JobCallSettingsChanged" // args: the tool, the connector's name, where to connect it
	MsgJobCallUnavailable             MessageCode = "JobCallUnavailable"     // args: the tool, the connector's name
	MsgJobCallToolUnavailable         MessageCode = "JobCallToolUnavailable"
	// Why the job-connectors plan action refused a proposal (broker,
	// jobaction.go), and what its plan does.
	MsgJobPlanUnsupported  MessageCode = "JobPlanUnsupported"
	MsgJobPlansOff         MessageCode = "JobPlansOff"
	MsgJobPlanTokenRefused MessageCode = "JobPlanTokenRefused"
	MsgJobPlanOwnerOnly    MessageCode = "JobPlanOwnerOnly"
	// MsgJobPlanBodyInvalid says what param job is, with an example. It
	// follows each MsgJobPlanBody* and MsgJobPlanRuleField, which say what
	// is wrong with the one sent.
	MsgJobPlanBodyInvalid         MessageCode = "JobPlanBodyInvalid"
	MsgJobPlanBodyMissing         MessageCode = "JobPlanBodyMissing"
	MsgJobPlanBodyNotJSON         MessageCode = "JobPlanBodyNotJSON"
	MsgJobPlanBodyTwice           MessageCode = "JobPlanBodyTwice"
	MsgJobPlanBodyField           MessageCode = "JobPlanBodyField" // arg: the field
	MsgJobPlanRuleField           MessageCode = "JobPlanRuleField" // arg: the field
	MsgJobPlanBodyJobNotObject    MessageCode = "JobPlanBodyJobNotObject"
	MsgJobPlanWords               MessageCode = "JobPlanWords" // arg: the most characters
	MsgJobPlanNoCalls             MessageCode = "JobPlanNoCalls"
	MsgJobPlanTooManyCalls        MessageCode = "JobPlanTooManyCalls" // arg: the most calls a job may list
	MsgJobPlanTooManyRules        MessageCode = "JobPlanTooManyRules" // arg: the most rules a job may have
	MsgJobPlanCallTwice           MessageCode = "JobPlanCallTwice"    // arg: the tool
	MsgJobPlanUntilPassed         MessageCode = "JobPlanUntilPassed"
	MsgJobPlanFramesTool          MessageCode = "JobPlanFramesTool"          // arg: the tool
	MsgJobPlanCallRefused         MessageCode = "JobPlanCallRefused"         // args: the tool, why, a sentence with its full stop
	MsgJobPlanRulesRefused        MessageCode = "JobPlanRulesRefused"        // arg: why, without a full stop
	MsgJobPlanExampleDenied       MessageCode = "JobPlanExampleDenied"       // args: the example's title, its tool, the policy's reason without a full stop
	MsgJobPlanExampleHeld         MessageCode = "JobPlanExampleHeld"         // args: the example's title, its tool, the policy's reason without a full stop
	MsgJobPlanExampleHeldNoReason MessageCode = "JobPlanExampleHeldNoReason" // args: the example's title, its tool
	// The same three for a scheduled job's run on demand, the one the
	// policy refuses.
	MsgJobPlanExampleDeniedOnDemand       MessageCode = "JobPlanExampleDeniedOnDemand"       // args: the example's title, its tool, the policy's reason without a full stop
	MsgJobPlanExampleHeldOnDemand         MessageCode = "JobPlanExampleHeldOnDemand"         // args: the example's title, its tool, the policy's reason without a full stop
	MsgJobPlanExampleHeldOnDemandNoReason MessageCode = "JobPlanExampleHeldOnDemandNoReason" // args: the example's title, its tool
	MsgActionJobCreate                    MessageCode = "ActionJobCreate"                    // arg: the job's name
	MsgActionJobChange                    MessageCode = "ActionJobChange"                    // arg: the job's name
	// A plan that creates a job names it by the short name its display
	// name gives.
	MsgJobPlanTargetName MessageCode = "JobPlanTargetName" // args: the plan's target, the short name the display name gives
	// MsgJobPlanAgentAPIToken: a coding agent that is not trusted proposed
	// a job whose template gives its runs an API token (Q48).
	MsgJobPlanAgentAPIToken MessageCode = "JobPlanAgentAPIToken" // arg: the template
	// MsgJobPlanTooOften: one person proposed more job-connectors plans
	// than the rate limit lets through (Q43, Q56).
	MsgJobPlanTooOften MessageCode = "JobPlanTooOften"
	// Removing a job's call list (DELETE /api/jobs/{name}/connectors, Q49):
	// only its owner, and only in a browser session.
	MsgJobConnectorsSessionOnly MessageCode = "JobConnectorsSessionOnly"
	// Sharing workflows (workflows.enabled, #319).
	MsgWorkflowsOff                 MessageCode = "WorkflowsOff"
	MsgWorkflowSessionOnly          MessageCode = "WorkflowSessionOnly"
	MsgWorkflowNotFound             MessageCode = "WorkflowNotFound"
	MsgWorkflowNoRegistry           MessageCode = "WorkflowNoRegistry"
	MsgWorkflowNotAFolder           MessageCode = "WorkflowNotAFolder"
	MsgWorkflowAgentMade            MessageCode = "WorkflowAgentMade"
	MsgWorkflowBackup               MessageCode = "WorkflowBackup"
	MsgWorkflowFolderInvalid        MessageCode = "WorkflowFolderInvalid"  // arg: what is wrong
	MsgWorkflowCredentialFile       MessageCode = "WorkflowCredentialFile" // arg: the file's path
	MsgWorkflowUnchanged            MessageCode = "WorkflowUnchanged"
	MsgWorkflowNotebook             MessageCode = "WorkflowNotebook" // arg: the file's path
	MsgWorkflowPushFailed           MessageCode = "WorkflowPushFailed"
	MsgWorkflowPublishing           MessageCode = "WorkflowPublishing"
	MsgWorkflowChangedSincePreview  MessageCode = "WorkflowChangedSincePreview"
	MsgWorkflowJobChanged           MessageCode = "WorkflowJobChanged"
	MsgWorkflowScriptElsewhere      MessageCode = "WorkflowScriptElsewhere"
	MsgWorkflowNoEnvironment        MessageCode = "WorkflowNoEnvironment"
	MsgWorkflowHoldsSecret          MessageCode = "WorkflowHoldsSecret"
	MsgWorkflowFolderSlow           MessageCode = "WorkflowFolderSlow"
	MsgWorkflowBusy                 MessageCode = "WorkflowBusy"
	MsgWorkflowBundleUnreadable     MessageCode = "WorkflowBundleUnreadable"
	MsgWorkflowNoTemplate           MessageCode = "WorkflowNoTemplate"
	MsgWorkflowAPIToken             MessageCode = "WorkflowAPIToken"    // arg: the template
	MsgWorkflowInstalledAt          MessageCode = "WorkflowInstalledAt" // arg: the folder
	MsgWorkflowNoSpace              MessageCode = "WorkflowNoSpace"
	MsgWorkflowInputUnknown         MessageCode = "WorkflowInputUnknown"  // arg: the input's name
	MsgWorkflowInputRequired        MessageCode = "WorkflowInputRequired" // arg: the input's name
	MsgWorkflowDigestChanged        MessageCode = "WorkflowDigestChanged"
	MsgWorkflowRulesOff             MessageCode = "WorkflowRulesOff"
	MsgWorkflowRuleConnectorMissing MessageCode = "WorkflowRuleConnectorMissing" // arg: the call
	// Importing a workflow from a Git repository or an OCI registry.
	MsgWorkflowImportSource      MessageCode = "WorkflowImportSource"
	MsgWorkflowImportInvalid     MessageCode = "WorkflowImportInvalid"  // arg: what is wrong
	MsgWorkflowImportNotFound    MessageCode = "WorkflowImportNotFound" // arg: what was not found
	MsgWorkflowImportAuth        MessageCode = "WorkflowImportAuth"
	MsgWorkflowImportTag         MessageCode = "WorkflowImportTag"
	MsgWorkflowImportTooLarge    MessageCode = "WorkflowImportTooLarge"
	MsgWorkflowImportUnreachable MessageCode = "WorkflowImportUnreachable"
	MsgWorkflowImportTask        MessageCode = "WorkflowImportTask" // arg: the tasks
	MsgWorkflowOtherSource       MessageCode = "WorkflowOtherSource"
	MsgActionImportWorkflow      MessageCode = "ActionImportWorkflow" // arg: the source
	MsgJobNotInstalled           MessageCode = "JobNotInstalled"
	// Starting an installed copy when an event is delivered to its signed
	// web address (workflows.events.enabled, #547).
	MsgWorkflowEventsOff       MessageCode = "WorkflowEventsOff"
	MsgWorkflowNoEventTrigger  MessageCode = "WorkflowNoEventTrigger"
	MsgEventAddressNone        MessageCode = "EventAddressNone"
	MsgEventAddressSessionOnly MessageCode = "EventAddressSessionOnly"
	MsgEventAddressWaiting     MessageCode = "EventAddressWaiting"
	MsgEventAddressLive        MessageCode = "EventAddressLive"
	MsgEventSecretChanged      MessageCode = "EventSecretChanged" // arg: hours the old one works
	MsgEventOldSecrets         MessageCode = "EventOldSecrets"    // arg: how many old ones may work
	MsgEventsTooOften          MessageCode = "EventsTooOften"
	MsgEventsWaiting           MessageCode = "EventsWaiting"
	MsgEventsPaused            MessageCode = "EventsPaused"
	MsgEventInvalid            MessageCode = "EventInvalid" // arg: what is wrong
	MsgEventTooLarge           MessageCode = "EventTooLarge"
	// MsgJobRunValuesOwnerSession: a run with other parameter values of a
	// job with a connector grant, by anyone but its owner in the browser
	// (Q89).
	MsgJobRunValuesOwnerSession MessageCode = "JobRunValuesOwnerSession"
	MsgJobConnectorsOwnerOnly   MessageCode = "JobConnectorsOwnerOnly"

	// Environments picked from an environment manager (internal/ext/envsource).
	MsgEnvironmentsOff        MessageCode = "EnvironmentsOff"
	MsgEnvironmentUnknown     MessageCode = "EnvironmentUnknown"
	MsgEnvironmentSignIn      MessageCode = "EnvironmentSignIn"
	MsgEnvironmentRefused     MessageCode = "EnvironmentRefused"
	MsgEnvironmentUnreachable MessageCode = "EnvironmentUnreachable"
	MsgEnvironmentTooLarge    MessageCode = "EnvironmentTooLarge" // arg: what does not fit

	// The admin's per-person caps (limits in the platform config); each
	// takes the cap.
	MsgLimitApps          MessageCode = "LimitApps"
	MsgLimitRunningApps   MessageCode = "LimitRunningApps"
	MsgLimitPreviews      MessageCode = "LimitPreviews"
	MsgLimitJobs          MessageCode = "LimitJobs"
	MsgLimitRunsPerJob    MessageCode = "LimitRunsPerJob"
	MsgLimitRunsPerPerson MessageCode = "LimitRunsPerPerson"
	MsgLimitAPITokens     MessageCode = "LimitAPITokens"
	MsgLimitPendingPlans  MessageCode = "LimitPendingPlans"
	// A workflow run's own routes (/api/run): asking people, its state and
	// what started it; and the questions people answer (/api/questions).
	MsgRunTokenOnly          MessageCode = "RunTokenOnly"
	MsgRunNotOfJob           MessageCode = "RunNotOfJob"
	MsgQuestionsSessionOnly  MessageCode = "QuestionsSessionOnly"
	MsgQuestionPersonUnknown MessageCode = "QuestionPersonUnknown"
	MsgQuestionPersonTwice   MessageCode = "QuestionPersonTwice"
	MsgQuestionInvalid       MessageCode = "QuestionInvalid" // arg: what is wrong
	MsgQuestionDueInvalid    MessageCode = "QuestionDueInvalid"
	MsgQuestionsTooMany      MessageCode = "QuestionsTooMany" // args: the cap for the workflow, for one person from it, for one person in all
	MsgQuestionOwnerOnly     MessageCode = "QuestionOwnerOnly"
	MsgJobStateSessionOnly   MessageCode = "JobStateSessionOnly"
	MsgQuestionsTooOften     MessageCode = "QuestionsTooOften"
	MsgQuestionNotFound      MessageCode = "QuestionNotFound"
	MsgQuestionClosed        MessageCode = "QuestionClosed"
	MsgAnswerInvalid         MessageCode = "AnswerInvalid" // arg: the most characters
	MsgStateKeyInvalid       MessageCode = "StateKeyInvalid"
	MsgStateValueInvalid     MessageCode = "StateValueInvalid" // arg: the most bytes
	MsgStateTooMuch          MessageCode = "StateTooMuch"      // args: the most keys, the most bytes in all
	MsgStateChanged          MessageCode = "StateChanged"
	MsgStateNotFound         MessageCode = "StateNotFound"
	MsgNoticeInvalid         MessageCode = "NoticeInvalid" // arg: what is wrong
	MsgNoticesSessionOnly    MessageCode = "NoticesSessionOnly"
	MsgRunResultNoRun        MessageCode = "RunResultNoRun"
	MsgRunResultInvalid      MessageCode = "RunResultInvalid" // arg: what is wrong
)

var messages = map[MessageCode]string{
	MsgSignInRequired:            "Sign in required",
	MsgSessionEnded:              "Your session ended. Sign in again.",
	MsgWrongCredentials:          "Wrong username or password",
	MsgCredentialsMissing:        "Enter your username and password.",
	MsgTooManyAttempts:           "Too many sign-in attempts. Wait a minute, then try again.",
	MsgTooManyWrongLogins:        "Too many wrong passwords for this account. Try again in %d minutes.",
	MsgTooManySearches:           "Too many searches in a short time. Wait a moment, then try again.",
	MsgNotAllowedFromApp:         "Changes cannot be made from inside an app or from another site. Use the web UI, or an API token from Settings.",
	MsgOwnerOnlyOpens:            "Only its owner opens this app: it runs code as its owner, with their files and secrets. You can still start, stop, delete it and see its logs. Ask the owner to show you.",
	MsgOpenedFromAnotherApp:      "This app cannot be opened from inside another app. Open it from its own address or from your list of apps.",
	MsgWorkerOutsideApp:          "An app loads a service worker or a shared worker only from inside its own address, not from the top of the site.",
	MsgAppNotFound:               "No app with that name.",
	MsgAppChanged:                "The app changed while you were working on it. Reload and try again.",
	MsgTemplateChanged:           "The template changed while you were working on it. Reload and try again.",
	MsgTemplateManagedByHelm:     "This template comes with the installation. Change it in the Helm values, not here.",
	MsgTemplateNameInvalid:       "Use a template name of up to 253 lowercase letters, numbers, dots and hyphens that starts and ends with a letter or number.",
	MsgNameNeedsLetter:           "Use at least one letter or number in the name",
	MsgNameInvalid:               "Use a name of up to 63 letters, numbers and spaces.",
	MsgNameTaken:                 "That name is taken. Pick another name.",
	MsgNameTakenByYou:            "You already have an app called %q.",
	MsgTemplateUnavailable:       "Pick one of the templates on the list.",
	MsgSizeUnavailable:           "Pick one of the sizes on the list.",
	MsgSizeTooBig:                "Bigger than any machine here: the largest has %s CPU and %s.",
	MsgSizeTooBigShort:           "Too big",
	MsgSizeNoMachine:             "No machine here has what this size needs: %s.",
	MsgCustomSizeNotAllowed:      "Custom CPU and memory are not open to you. Pick one of the sizes on the list.",
	MsgCustomSizeOverLimit:       "You can ask for up to %s.",
	MsgCustomSizeTooSmall:        "Ask for at least %s CPU and %s.",
	MsgSizeOrCustom:              "Pick a size or a custom amount, not both.",
	MsgAPIAccessInvalid:          "Pick None, Read or Read and write.",
	MsgAPIAccessTooHigh:          "This kind of app can have %s API access at most.",
	MsgModelAccessActsAsOwner:    "This app can call the model as you. Anyone you share it with can make it spend as you.",
	MsgModelAccessEndsChannel:    "The agent in a Slack channel made this app. Once you turn on model access, that agent can no longer change this app, or any other app it made there.",
	MsgAPIAccessActsAsOwner:      "This app can call the API as you. Anyone you share it with can make it act as you.",
	MsgAPIAccessNone:             "no",
	MsgAPIAccessRead:             "read",
	MsgAPIAccessReadWrite:        "read and write",
	MsgModelAccessPlatformOff:    "Your admin has not turned on model access for apps.",
	MsgModelAccessTemplate:       "Apps of this kind cannot call the model. Your admin can allow it on the app's template.",
	MsgModelAccessOthersCode:     "An app others can edit cannot call the model as you: their changes would spend as you.",
	MsgModelAccessPublic:         "A public app cannot call the model. Share it with fewer people to turn it on.",
	MsgModelAccessOwnerOnly:      "Only the app's owner can turn its model access on, in the browser or with a personal token: its model calls count as theirs.",
	MsgModelAccessShareOwnerOnly: "Only the app's owner can share it with more people while it can call the model, in the browser or with a personal token: its model calls count as theirs.",
	MsgIdleStopOutOfRange:        "Pick between %s and %s.",
	MsgIdleStopOffNotAllowed:     "Apps here must stop when idle. Pick how long they may sit unused.",
	MsgStoppedIdle:               "Stopped after %s without use",
	MsgFileInvalid:               "Pick a file inside your home folder.",
	MsgFileWrongType:             "This template opens %s files. Pick one of those.",
	MsgFolderOutsideHome:         "That folder is outside your home folder",
	MsgPathTooDeep:               "That path has too many folders. Paths may have at most %d.",
	MsgFolderNotFound:            "That folder does not exist",
	MsgFolderListFailed:          "Your home folder could not be listed",
	MsgFolderTopLevel:            "Folders at the top of your home folder cannot be deleted here, because apps and workflows keep their files in them. Delete what is inside instead.",
	MsgFolderPlatform:            "This folder belongs to the platform, so it cannot be deleted here.",
	MsgFileNotFound:              "That file does not exist",
	MsgHomeLayoutInvalid:         "This layout cannot be saved: two pages or two blocks share a name, a block reaches past the last column, or a block's settings are too long.",
	MsgFileChanged:               "This file changed since you opened it. Reload it to see the new version, then make your edit again.",
	MsgFileExists:                "A file or folder of that name is already here. Pick another name.",
	MsgFileNotText:               "Only text files can be edited here.",
	MsgFileTooLargeToEdit:        "This file is too large to edit here (2 MiB at most). Open it in an app.",
	MsgFileVersionNeeded:         "Say which version of the file this replaces (If-Match), or that it is new (If-None-Match: *).",
	MsgUploadNeedsFolder:         "Name a folder inside your home folder to upload into.",
	MsgFolderExists:              "Something is already at that path. Send replace=true to replace a folder's files, or pick another path.",
	MsgUploadTooLarge:            "This upload is larger than %s, the most allowed here. Leave out what the app does not need to run.",
	MsgArchiveInvalid:            "This is not a gzipped tar file. Send the folder as tar czf makes it.",
	MsgArchiveEntryRefused:       "The archive holds %q, which is refused: only plain files and folders inside the folder, with no absolute paths, no .., no links and no devices.",
	MsgArchiveEmpty:              "The archive holds no files.",
	MsgUploadTooManyFiles:        "This upload holds more than %d files and folders, the most allowed here. Leave out what the app does not need to run.",
	MsgRequestTooLarge:           "This request is larger than %s, the most this route takes. Send less in one request.",
	MsgNoSample:                  "%s has no sample to start.",
	MsgSampleNameTaken:           "You already have many samples of this kind. Delete one, then try again.",
	MsgInvalidRequest:            "Something in this form is not valid. Check it and try again.",
	MsgNoSuchAddress:             "There is nothing at this address.",
	MsgMethodNotAllowed:          "This address does not accept that kind of request.",
	MsgServerError:               "Something went wrong on our side. Try again in a moment.",
	MsgNotAvailableHere:          "This is not available with this executor: the install runs its apps without Kubernetes.",

	MsgJobNotFound:                "No job with that name.",
	MsgRunNotFound:                "No run with that id.",
	MsgJobRunsRange:               "Give from and to as RFC 3339 times, with to after from and at most 7 days after it.",
	MsgCronInvalid:                "This schedule is not valid: %s",
	MsgTimeZoneInvalid:            "%s is not a time zone. Use a name like Europe/Berlin.",
	MsgTimeZoneRequired:           "Pick a time zone for this schedule.",
	MsgEngineNotInTemplate:        "Template %s has no %s, so these files cannot run on it.",
	MsgKernelNotInTemplate:        "Template %s has no %s kernel.",
	MsgJobsNotOnTemplate:          "This template does not allow jobs.",
	MsgTimeoutTooLong:             "The time limit is longer than this template allows (%s at most).",
	MsgParamInvalid:               "Parameter %s must be a %s.",
	MsgFileWrongEngine:            "This engine runs %s files. Pick one of those.",
	MsgAppLoginNeedsNetworkPolicy: "This cluster does not enforce NetworkPolicy, so this template would be reachable without a login. Pick another template.",
	MsgResumeStartsMissedRun:      "Resuming starts one missed run now.",
	MsgDSTSkipped:                 "Daylight saving on %s skips %s.",
	MsgDSTRepeated:                "Daylight saving on %s repeats %s.",
	MsgDSTOneRun:                  "the %s run",
	MsgDSTRuns:                    "the runs from %s to %s",
	MsgLogsGone:                   "This run's log is gone. The run may have ended before it printed anything, or its log file was deleted from your home folder.",
	MsgOutputTooLarge:             "This output is too large to show. Download it from your home folder.",
	MsgToolAnswerTooLarge:         "This answer is larger than %d MiB, too large for an agent tool. Ask for less, or call the API directly.",
	MsgTooManyStreams:             "You are following %d logs at once, the most allowed. Close a log you no longer watch, then try again.",
	MsgThumbnailBusy:              "Too many pictures are being processed right now. Try again in a moment.",
	MsgRunStillActive:             "This run is still going. Cancel it first.",
	MsgNotAMember:                 "Your account can open apps shared with you, but cannot create apps. Ask an admin to add you to a member group.",
	MsgShareNotAllowed:            "Only the owner can change who an app is shared with.",
	MsgShareTooOpen:               "This kind of app can be shared with %s at most.",
	MsgShareExposesCode:           "People you share with can run any code or command as you. They can read, change and delete every file in your home folder and your shared folders, including any keys or tokens kept there.",
	MsgShareExposesApp:            "People you share with use this app as it runs. It runs as you, with your home folder and shared folders, so they see whatever it shows and can make it do whatever its code allows, such as reading or changing your files.",
	MsgShareExposesSite:           "People you share with can see every page and file of this site. The site cannot see your home folder.",
	MsgShareTargetUnknown:         "Nobody is called %q. Check the spelling.",
	MsgShareExposesChannelApp:     "An agent made this app in a Slack channel, and people who are not in that channel can see what it shows. It has only the files of %s, but the agent can have put there what people wrote in the channel, so look at it first. Others get a copy as you looked at it, data included: the agent cannot change it, but what it loads from the internet can change. What people type into it is gone when it restarts, and the channel's agent can read its log.",
	MsgShareExposesChannelImage:   "An agent made this app in a Slack channel, and people who are not in that channel can see what it shows. It has no files of the channel, but the agent chose its image and settings, so look at it first. Others get it as you looked at it: the agent cannot change it, but what it loads from the internet can change. What people type into it is gone when it restarts, and the channel's agent can read its log.",
	MsgChannelAppRefused:          "An app made in a Slack channel runs from its own files alone, and this one cannot: %s.",
	MsgShareChannelLookFirst:      "An agent made this app in a Slack channel, so others get it only as you looked at it. On its page, under Sharing, first start it from a copy of its files, open it, and share it then.",
	MsgShareNoLook:                "This app needs no copy made before it is shared.",
	MsgShareChannelSessionOnly:    "An agent made this app in a Slack channel. Only the person who owns it, signed in in the browser, can look at it there and let others open it. No API token or agent can.",
	MsgShareChannelTakeBack:       "This app was shared before an update, and others now get such an app only as you looked at it. First remove everyone and choose \"Only people added\", so that only you can open it. Then start a copy to look at, open it, and share it again.",
	MsgShareChannelNotRunning:     "An agent made this app in a Slack channel, so others get it as you looked at it, and it does not run now. Start it, open it once it runs, and share it then.",
	MsgShareChannelChanged:        "This app started again since you opened it, so others would get something you have not looked at. Open it again, look at it, and share it then.",
	MsgChannelAppShared:           "Others can open this app, so you cannot change it: only the person who owns it can. Changes you make to its files are not shown. Ask them to stop sharing it on its page, then make the change here, and they can look at it and share it again.",
	MsgShareNeedsAppsHost:         "Sharing needs apps served on a separate host from this page, so a shared app cannot act as you here. Ask an admin to set one up.",
	MsgEditorsOnly:                "Only the app's owner and the people who can edit it can change it.",
	MsgEditorsOwnerOnly:           "Only the owner can change who can edit an app.",
	MsgPublishNeedsOwner:          "The owner publishes changes to this app. Your request to publish waits for them.",
	MsgEditingOff:                 "Editing apps together is not turned on for this platform.",
	MsgEditingNeedsTapasCode:      "To share this app for editing, its files must first move into the platform, where everyone's changes are kept as drafts and versions.",
	MsgEditingOutsideRepo:         "This app runs from a Git repository outside this platform, so changes to it are made there, not here. Only an app made from files in your home folder can be edited together here.",
	MsgEditingTemplate:            "Apps of this kind cannot be shared for editing: whoever opens them could run anything as you.",
	MsgEditingAPIAccess:           "An app others can edit cannot use the platform's API as you: their changes would act as you. Set API access to None first.",
	MsgEditingModelAccess:         "An app others can edit cannot use AI models as you: their changes would spend as you. Turn model access off first.",
	MsgEditorIsOwner:              "You own this app; you already can edit it.",
	MsgEditorsAddOwner:            "Only the owner lets people edit the app or lets editors publish.",
	MsgEditorsTooMany:             "At most %d people can edit one app.",
	MsgEditorsPublishRisk:         "A published change runs as this app, with its secrets. Letting editors publish lets their changes reach those secrets without you looking at them first.",
	MsgEditorsNoHome:              "While others can edit an app, it runs without your home folder and shared folders: their changes never see your files.",
	MsgEditingNebi:                "Apps of this kind sign in to Nebi as you, which other people's changes would use, so they cannot be shared for editing.",
	MsgEditingOwnOrigin:           "Editing together needs every app served at an address of its own (subdomains): elsewhere a change could act as whoever opens the app. Ask an admin to set one up.",
	MsgEditedNeedsAppsHost:        "Other people can edit this app, so it opens only where every app has an address of its own: here it could act as you. Ask an admin to serve apps on subdomains.",
	MsgEditingNeedsFolder:         "Keep the app's files in a folder of their own in your home first: that folder is what the platform keeps.",
	MsgEditingOutsideCode:         "This app runs from code kept elsewhere, so it cannot be shared for editing here.",
	MsgAlreadyEditable:            "The platform already keeps this app's files.",
	MsgEditingTooLarge:            "The app's folder is too large for the platform to keep: at most 10 MB a file, 100 MB and 5000 files in all. Move data out of it first.",
	MsgEditingEmpty:               "The app's folder holds no files to keep.",
	MsgEditingNoHomeAccess:        "Your home folder cannot be read right now. Try again in a moment.",
	MsgEditingHomeStarting:        "Your home folder is still opening, so the app's files could not be copied yet. Nothing changed. Try again in a minute.",
	MsgDraftNotFound:              "No such draft of this app.",
	MsgDraftMoved:                 "The draft has changed since you looked at it. Look at it again, then publish.",
	MsgDraftConflicts:             "%s and the live app both changed %s since the draft began, so publishing it would undo one of the two. Ask the draft's author to bring it up to date first: their chat will ask them which to keep.",
	MsgNothingToPublish:           "This draft has nothing the live app does not have already.",
	MsgVersionNotFound:            "No such version of this app.",
	MsgRestoreNeedsOwner:          "Only the owner, or editors the owner lets publish, can bring back an earlier version.",
	MsgActionPublish:              "Publish %s: %s",
	MsgDraftAuthorLeft:            "This draft's author no longer edits the app, so it cannot be published.",
	MsgOwnerQueueFull:             "The owner has too many requests waiting. Ask them to look at their approvals.",
	MsgAccessPrivate:              "no one but you",
	MsgAccessRestricted:           "chosen people and groups",
	MsgAccessSignedIn:             "everyone who signs in",
	MsgAccessPublic:               "anyone with the link",
	MsgAccessLabelRestricted:      "Only people added",
	MsgAccessLabelSignedIn:        "Anyone signed in",
	MsgAccessLabelPublic:          "Anyone with the link",
	MsgNothingShared:              "Nothing has been shared with you yet.",
	MsgPersonInactive:             "Account no longer active",
	MsgIdpOutageBanner:            "Sign-in service unreachable. You stay signed in until %s.",
	MsgTemplateAdminOnly:          "Only template admins can change templates.",
	MsgOIDCSignInLabel:            "Sign in with single sign-on",
	MsgLocalSignInLabel:           "Username and password",
	MsgPickTeam:                   "You are in more than one team. Pick the team this app belongs to.",
	MsgNoTeam:                     "You are not in a team that can have apps. Ask an admin to add you to one.",
	MsgTeamNotYours:               "You are not in that team. Pick one of your teams.",
	MsgRunNotStarted:              "This run has not started yet. Try again in a few seconds.",
	MsgJobChanged:                 "The job changed while you were working on it. Reload and try again.",

	MsgCommandRequired:         "Type the command that starts your app.",
	MsgCommandTooLong:          "Keep the command to 2048 characters or fewer.",
	MsgCommandInvalid:          "This command cannot be read (%s). It runs without a shell, so pipes, redirects, ; and $(...) do not work.",
	MsgCommandVariable:         "Variables such as $PORT and ~ are not filled in. Use {{.Port}}, {{.BaseURL}} or {{.Home}}, or put the text in single quotes.",
	MsgCommandPlaceholder:      "The command has a placeholder that does not exist. Use {{.Port}}, {{.BaseURL}}, {{.Home}} or {{.File}}.",
	MsgCommandNotTaken:         "This template starts its own command. Leave the command empty.",
	MsgJobCommandRequired:      "Type the command to run.",
	MsgJobCommandVariable:      "Variables such as $JAVO_PARAM_NAME and ~ are not filled in: the command runs without a shell. Read parameters from the environment in your script, use {{.Home}} for the home folder, or put the text in single quotes.",
	MsgJobCommandPlaceholder:   "The command has a placeholder that does not exist. A job's command can use {{.Home}}.",
	MsgJobCommandNotTaken:      "Only a command job takes a command. Leave the command empty.",
	MsgImageRequired:           "Type the image to run, such as registry.example.com/team/app:1.0.",
	MsgImageInvalid:            "This is not an image name. Use a name such as registry.example.com/team/app:1.0.",
	MsgImageRegistryNotAllowed: "Images from %s are not allowed here. Use an image from %s.",
	MsgImageNotTaken:           "This template runs its own image. Leave the image empty.",
	MsgPortInvalid:             "Use a port from 1 to 65535.",
	MsgPortNotTaken:            "This template sets its own port. Leave the port empty.",

	MsgTokenInvalid:            "This API token is not valid. It may have been revoked or have expired.",
	MsgTokenReadOnly:           "This API token can only read. Use a token that can read and write to make changes.",
	MsgTokenSignInAgain:        "Your API tokens are paused because you have not signed in for a long time. Sign in again to use them.",
	MsgTokenChannelOnly:        "You work for a Slack channel, so you have nothing of the person's here: only the apps you made in this channel. For anything else, call answer_privately.",
	MsgTokenModelOnly:          "This app's token can only call the model. To let the app use the rest of the API as you, give it API access on its page.",
	MsgAppModelTooMany:         "This app is calling the model too often. Try again in %d seconds.",
	MsgTokenConnectorsOnly:     "This token is a job's run token. It can only make the connector calls approved for its job, through the MCP endpoint, and use its run's own routes under /api/run.",
	MsgTokenCannotManageTokens: "API tokens cannot create, list or revoke tokens. Use Settings in the browser.",
	MsgTokenNotFound:           "No token with that id.",
	MsgTokenNameInvalid:        "Give the token a name of up to 64 characters.",
	MsgTokenScopeInvalid:       "Pick read, propose, read and write, or admin.",
	MsgTokenAdminNotAllowed:    "Only an admin can make an admin token.",
	MsgSignInBusy:              "Too many sign-ins are being checked right now. Try again in a moment.",
	MsgFramesSignInAgain:       "Frames needs the person to sign in again. Ask them to sign in, then retry.",
	MsgTokenExpiryInvalid:      "Pick an expiry of 1 day or more.",
	MsgTokenExpiryTooLong:      "Tokens here expire within %d days. Pick a shorter expiry.",
	MsgModeWordsPerUser:        "a private disk",
	MsgModeWordsShared:         "shared storage",
	MsgHomeLabelPerUser:        "Files on one machine",
	MsgHomeLabelShared:         "Files on shared storage",
	MsgPlaceInvalid:            "Pick your home folder or one of your group folders.",
	MsgNotFound:                "Not found.",
	MsgHomesPerNode:            "Up to %d user homes per node (CSINode allocatable count for %s).",

	MsgStorageSummaryOneMachine: "Files are stored on this machine's disk.",
	MsgStorageSummaryPerUser:    "Each person's files are on the disk of one machine, so their apps run there.",
	MsgStorageSummaryShared:     "Files are on shared storage that every machine can use.",
	MsgStorageNothingNeeded:     "Nothing needs attention.",

	MsgActionStart:      "Start %s",
	MsgActionStop:       "Stop %s",
	MsgActionRestart:    "Restart %s",
	MsgActionDelete:     "Delete %s. Its home folder is kept.",
	MsgActionResize:     "Run %s at size %s (it restarts)",
	MsgActionNotNeeded:  "%s is already like that, so there is nothing to change.",
	MsgActionNotAllowed: "That change cannot be asked for here.",
	MsgPlanNotFound:     "No change with that id.",
	MsgPlanDone:         "This change was already %s.",
	MsgPlanStateApplied: "applied",
	MsgPlanStateReject:  "turned down",
	MsgPlanStateFailed:  "tried and failed",
	MsgPlanSessionOnly:  "Changes can only be approved in the browser, signed in. API tokens and agents cannot approve them.",

	MsgActionAttachSecret:        "Give %s your secret %s as %s (it restarts)",
	MsgActionAttachSecretInfo:    "Give one of your apps one of your secrets as an environment variable, by the secret's name; nobody sees the value",
	MsgActionDetachSecret:        "Stop giving your secret %s as %s to %s (it restarts)",
	MsgActionDetachSecretInfo:    "Take one of your secrets off one of your apps, by the variable name the app gets it as",
	MsgAgentOwnAppSecret:         "A coding agent cannot ask for a secret for its own app: it would see the value. Ask for it for the app it deploys.",
	MsgEnvNoSecret:               "%s gets no secret as %s.",
	MsgPlansListPersonOnly:       "An app's or job's own token cannot list the changes waiting for approval. Print the approve link the proposal returned.",
	MsgActionCreateApp:           "Create the app %s from %s",
	MsgActionCreateAppInfo:       "Create a new app for the person from one of the templates; nothing is made until they approve it",
	MsgCreateAppOwnOnly:          "A new app can only be proposed for yourself.",
	MsgAppPlanAgentToken:         "A coding agent cannot propose an app on template %q: it would get an API token, a Nebi token or a model key that acts as you. Make the app yourself in the browser, or use a template whose apps get none.",
	MsgCreateAppAPIToken:         "An API token that acts as you (%s)",
	MsgCreateAppNebiToken:        "Your Nebi token",
	MsgCreateAppModelKey:         "A model key, whose use counts as yours",
	MsgCreateAppTemplateChanged:  "The template %q changed since this app was proposed. Ask for the app to be proposed again.",
	MsgCreateAppAgentChanged:     "The coding agent %s that proposed this app is gone or was replaced since. Ask for the app to be proposed again.",
	MsgCreateAppFilesInvalid:     "Give files as a JSON object of at least one path to its text, and filesBase64 as one of paths to base64 content.",
	MsgCreateAppFilePath:         "%q is not a file path inside the app's folder: give a relative path of plain names, with no .., no . and no empty parts, that is not also a folder of another file.",
	MsgCreateAppFileNotBase64:    "The content of %q in filesBase64 is not base64.",
	MsgCreateAppFolderTaken:      "Your home already has %s, where this app's files would go. Pick another name for the app.",
	MsgCreateAppEntryNeeded:      "Say in file which of the files the app opens.",
	MsgCreateAppEntryUnknown:     "%q is not one of the app's files.",
	MsgCreateAppFilesChanged:     "The app's files are not the ones shown when it was proposed. Ask for the app to be proposed again.",
	MsgCreateAppFilesKept:        "The app's files were written to %s in your home, but the app was not created: %s",
	MsgCreateAppFilesLockedAgent: "You are locked in to your folders, so the app's files cannot be written elsewhere, and its app could not read them. Write the files in your folder and name the one the app opens in file.",
	MsgAgentAppCannotLock:        "An app you make starts locked in as you are, and this one cannot: %s. Make it on a template that runs in the platform's environment, with no image, repository or environment of its own. For one HTML page, serve it from a small server on custom.",

	MsgApprovalNotFound:      "No approval request with that id.",
	MsgApprovalDone:          "This request was already %s.",
	MsgApprovalStateApproved: "approved",
	MsgApprovalStateDeclined: "turned down",
	MsgApprovalStateExpired:  "left to expire",
	MsgApprovalStateCancel:   "withdrawn by its app",
	MsgApprovalNotYourTurn:   "This request is not waiting for your decision now.",
	MsgApprovalStepDecided:   "Another approver decided this step first. The request is still pending, now at step %d of %d.",
	MsgApprovalOwnRequest:    "You asked for this, so someone else decides it.",
	MsgApprovalTooMany:       "Too many requests from this app, or from its owner's apps, wait for decisions. Withdraw some or wait for decisions.",
	MsgApprovalDecidedAStep:  "You decided an earlier step of this request, so someone else decides this one.",
	MsgApprovalAppTokenOnly:  "Only an app's own token can ask people for approval or withdraw a request.",
	MsgApprovalNotForAgents:  "A coding agent cannot ask people for approval. Propose a change instead.",
	MsgApprovalSessionOnly:   "Requests are decided in the browser, signed in. Apps and API tokens cannot decide them.",
	MsgApprovalPersonOnly:    "An app's or job's own token cannot list the requests waiting for people. Read the request by its id.",
	MsgApprovalTitle:         "A title is one line of 1 to %d characters.",
	MsgApprovalDetails:       "Details are text of at most %d characters.",
	MsgApprovalRef:           "externalRef is one line of at most %d characters.",
	MsgApprovalExpiry:        "expiresInSeconds is from %d to %d.",
	MsgApprovalCallbackPath:  "callbackPath is a path on the app, such as /approvals/callback.",
	MsgApprovalSteps:         "A request has 1 to %d steps, and each step names 1 to %d approvers.",
	MsgApprovalApprover:      "Each approver names one person or one group.",
	MsgApprovalUnknownPerson: "No person has the id %q.",
	MsgApprovalComment:       "A comment is text of at most %d characters.",

	MsgAIOff:               "AI features are off on this installation.",
	MsgAISelfTestFailed:    "The model did not pass its check. A platform admin can see why.",
	MsgAIUnavailable:       "The AI service cannot be reached right now. The cause and fix above do not depend on it.",
	MsgAIBusy:              "The AI service is busy. Trying again in %d seconds.",
	MsgAIInvalidAnswer:     "The AI answer could not be checked against the evidence, so it is not shown.",
	MsgAIBudgetUsed:        "You used today's AI allowance. It resets at %s.",
	MsgAIRedacted:          "%d values that were or looked like secrets were hidden.",
	MsgAIWithheld:          "%d log lines were not sent: they could not be checked for secrets.",
	MsgAITrimmed:           "Only the newest %d of %d log lines fit.",
	MsgAILinkRemoved:       "(link removed)",
	MsgAIOwnerOnly:         "What is sent is shown only to the app's owner. Secret values are hidden without their names.",
	MsgAINothingToTell:     "This app is not failing, so there is nothing to explain.",
	MsgAITooManyAsks:       "Too many requests to explain a failure. Wait a minute, then try again.",
	MsgAIAccessOff:         "Your AI access is off. Sign in again to turn it back on.",
	MsgAIAccessBlocked:     "An admin turned your AI access off. Ask a platform admin to turn it back on.",
	MsgAISpendLimit:        "You reached your AI spending limit for this month. It starts again on the first of next month (UTC), or a platform admin can raise it.",
	MsgModelNotAllowed:     "That model is not one you may use. List your models and choose one of them, or ask a platform admin for access.",
	MsgAdminOnly:           "Only platform admins can do this.",
	MsgBackupNotFound:      "No database backup with that name.",
	MsgBackupNotHere:       "This install keeps its data in Postgres. Restore a pg_dump backup with pg_restore, as the Backups page of the admin guide shows.",
	MsgBackupUnreadable:    "This backup cannot be read. It may be damaged; try an older one.",
	MsgNoBackupBucket:      "This install has no backup bucket. Set backupTarget in the Helm values, as the Backups page of the admin guide shows.",
	MsgHomeNotFound:        "There is no such home folder.",
	MsgSnapshotNotFound:    "That backup is not in the bucket. Pick a date from the list.",
	MsgHomeRestoreRunning:  "A restore of this home folder is under way. Wait until it ends, then restore again.",
	MsgNoBackupJob:         "There is no backup job yet. Set up backups on Admin, Backups first.",
	MsgBackupRunUnknown:    "There is no backup of that date in the bucket. Pick a date from the list.",
	MsgRestoreOwnerGone:    "Its owner %s has no account here. They must sign in once before their apps can come back.",
	MsgRestoreTemplateGone: "Its template %s does not exist here. Add the template first.",
	MsgRestoreExists:       "An app with this name and owner exists now. It is left as it is.",
	MsgRestoreCreate:       "Will come back and wait for you to start the restored apps.",
	MsgRestoreCreated:      "Back, waiting for you to start the restored apps.",
	MsgImportTooLarge:      "The file is larger than 1 MiB. Split it and import the parts.",
	MsgImportTooMany:       "The file holds more than %d apps. Split it and import the parts.",
	MsgImportUnreadable:    "This is not a YAML file of apps. Export your apps to see the format.",
	MsgImportNotAnApp:      "This entry is not an app this install can read: %s",
	MsgImportExists:        "You already have an app called %s.",
	MsgThumbnailNotImage:   "This is not a PNG or JPEG image. Upload a screenshot saved as PNG or JPEG.",
	MsgThumbnailTooLarge:   "The image is too large. Upload one under 4 MB and at most 16 megapixels.",
	MsgThumbnailNone:       "This app has no picture.",
	MsgImportCreate:        "Will be added, stopped.",
	MsgImportCreated:       "Added, stopped. Start it when you need it.",
	MsgImportSkipped:       "Skipped: you already have an app with this name.",
	MsgRestoreNotFound:     "No restored apps are waiting under that name.",
	MsgRestoreHeld:         "This app was restored from a backup and waits for an admin to start the restored apps.",

	MsgGitURLInvalid:        "Use the address of a Git repository, such as https://github.com/example-org/site.",
	MsgGitURLNotHTTPS:       "Only https addresses work. Use an address that starts with https://.",
	MsgGitURLHasCredentials: "Take the user name and password out of the address. A private repository takes a token instead.",
	MsgSourcePathInvalid:    "Use a folder inside the repository, such as web or docs/site. It cannot start with / or contain ..",
	MsgPreviewsNeedGitHub:   "Previews work with repositories on github.com only.",
	MsgPreviewsTooMany:      "Pick a number of previews from 1 to %d.",
	MsgPreviewForksWarning:  "A pull request from a fork runs code you have not reviewed. It gets no home folder and no token, but it can still use the network. Turn this on only if you trust everyone who can open pull requests.",
	MsgTemplateNeedsRepo:    "This kind of app runs from a Git repository. Add the repository address.",
	MsgTemplateNoRepo:       "This kind of app runs from your home folder, not from a Git repository. Leave the repository empty.",
	MsgWebhookSecretOnce:    "Copy the secret now. It is shown once and cannot be shown again.",
	MsgPreviewManaged:       "This is the preview of a pull request. Change the app it belongs to, or close the pull request.",
	MsgNothingToRedeploy:    "This app does not run from a Git repository, so there is nothing to redeploy. Use Restart instead.",
	MsgWebhookSignature:     "The delivery is not signed with this app's webhook secret.",
	MsgWebhookTooLarge:      "The delivery is larger than 1 MiB.",
	MsgWebhookRateLimited:   "Too many deliveries from this address. Wait a minute, then try again.",

	MsgMemoryOff:         "Memory is off on this platform.",
	MsgMemoryUnreachable: "Memory could not be reached; try again later.",
	MsgMemoryNotFound:    "No memory with that id.",

	MsgMemoryDeleteSessionOnly: "Only you, signed in in the browser, can delete a memory. No API token can, not even an agent's own.",

	MsgGapReportsOff:           "Reporting a gap is off on this platform. A platform admin turns it on with the chart value gapReports.enabled.",
	MsgGapReportNotFound:       "No report with that id.",
	MsgGapReportSessionOnly:    "Only you, signed in in the browser, can send a report. No API token can.",
	MsgGapReportTooMany:        "You sent %d reports in the last day. Send this one tomorrow.",
	MsgGapKindInvalid:          "Choose Bug or Feature request.",
	MsgGapTitleInvalid:         "Give the report a title of at most %d characters.",
	MsgGapFieldMissing:         "Fill this in.",
	MsgGapFieldNotForKind:      "This is not part of this kind of report.",
	MsgGapFieldTooLong:         "At most %d characters.",
	MsgGapFileTooLarge:         "The image is too large. Upload one under 8 MB and at most 16 megapixels.",
	MsgGapFilesWaiting:         "You have %d pictures waiting for a report. Send the report, or wait a day for them to be dropped.",
	MsgGapFileUnknown:          "A picture is not one you uploaded, or it went with another report. Upload it again.",
	MsgGapFilesTooMany:         "A report may have at most %d pictures.",
	MsgGapFileNotFound:         "This report has no such picture.",
	MsgGapChatMessageGone:      "A message you chose is no longer in that conversation. Choose the messages again.",
	MsgGapChatTooLarge:         "A chat you chose is too long to attach (over %d MB). Choose fewer messages.",
	MsgGapChatNotFound:         "This report has no such chat.",
	MsgGapChatsTooMany:         "A report may have at most %d chats.",
	MsgGapChatsNotJSON:         "Give chats as a JSON array of {conversation, title, messages}.",
	MsgGapListAllReviewersOnly: "Only the team that works on reports, and platform admins, list every report.",
	MsgGapNotForAppTokens:      "Reports are read in the browser or with your own API token. An app's or job's token cannot read them, not even a trusted agent's.",

	MsgSecretNotFound:         "No secret with that name.",
	MsgSecretNameInvalid:      "Use a name of up to 100 letters, digits and underscores that does not start with a digit, such as OPENAI_API_KEY.",
	MsgSecretNameTaken:        "You already have a secret with this name. Pick another name, or change that secret's value.",
	MsgSecretValueInvalid:     "Paste a value of up to 16 KiB of text.",
	MsgSecretNoteTooLong:      "Keep the note under 200 characters.",
	MsgSecretInUse:            "In use by %s. Take the secret off them first.",
	MsgSecretsTooMany:         "You have 200 secrets, the most allowed. Delete one you no longer need.",
	MsgSecretsUnavailable:     "Secrets are not set up on this server yet. Ask an admin.",
	MsgSecretUnknown:          "You have no secret called %s.",
	MsgEnvNameInvalid:         "Use letters, digits and underscores, not starting with a digit, such as API_KEY.",
	MsgEnvNameReserved:        "%s is set by the platform. Pick another name.",
	MsgEnvNameRepeated:        "%s is used twice. Give each secret its own name.",
	MsgEnvTooMany:             "An app or a job can have at most 50 environment variables.",
	MsgSecretsNotOnPreviews:   "Previews of pull requests never get secrets.",
	MsgSecretsOwnerOnly:       "Only the owner can change its environment variables, with their own secrets.",
	MsgEnvValueInvalid:        "Use a value of up to 4 KiB of text.",
	MsgEnvValueOrSecret:       "Type a value or pick a secret, not both.",
	MsgSecretsNotForAppTokens: "An app's or job's own API token cannot use secrets. Use the browser, or a personal token from Settings.",
	MsgSecretsHeldOwnerOnly:   "This uses its owner's secrets, so only its owner can change what it runs, and not with an app's or job's own API token. Ask the owner, or have them remove its secrets first.",
	MsgAgentBrowserOnly:       "Only you can do this, in the browser or with a personal token; an app's or job's own token cannot.",
	MsgAgentBaseURLInvalid:    "Give the https address of an OpenAI-compatible API, such as https://openrouter.ai/api/v1.",
	MsgAgentModelInvalid:      "Name the model in up to 200 characters, such as anthropic/claude-sonnet-5.5.",
	MsgAgentKeyRequired:       "Paste the API key.",
	MsgKeyForNewAddress:       "This address is on another server, so paste the API key again. A stored key is only sent to the server it was saved for.",
	MsgAgentRequestInvalid:    "Say what to build in up to 4000 characters of text.",
	MsgAgentUnavailable:       "The coding agent is not available to you. Ask your admin to turn it on.",
	MsgAISettingsBaseURL:      "Give the https address of the provider's API, such as https://openrouter.ai/api/v1, or leave it empty for the provider's own.",
	MsgAISettingsBaseURLHost:  "That address is a link-local or cloud metadata address; the key is never sent there.",
	MsgAISettingsModel:        "Name the model in up to 200 characters, such as claude-opus-5-5.",
	MsgAISettingsKey:          "Paste the key as it is, at most 4096 characters, with no spaces or line breaks.",
	MsgAISettingsKeyOrRemove:  "Paste a new key or remove the stored one, not both.",
	// ai.identity person.
	MsgAISettingsModelOnly:    "Each person calls the model with their own access here, so only the model can be changed. The address is the platform config's, and no key is used.",
	MsgFoldersOwnerOnly:       "Only the owner, signed in in the browser, can change what an agent can open. No API token can, not even the agent's own.",
	MsgFoldersNotLocked:       "Only a coding agent that starts locked to its project has a list of what it can open.",
	MsgFolderRefused:          "Not added. %s.",
	MsgTrustSessionOnly:       "Only the owner, signed in in the browser, can let an agent act without asking. No API token can, not even the agent's own.",
	MsgTrustOwnerOnly:         "Only the app's owner can let its agent act without asking: the agent would act as them.",
	MsgTrustNotAgent:          "Only a coding agent that can read and change your apps through the API can act without asking.",
	MsgTrustHours:             "Choose between 1 and 24 hours.",
	MsgTrustTurnedOff:         "Letting agents act without asking is turned off on this platform. Ask your admin.",
	MsgDeviceTooManyStarts:    "Too many sign-ins were started. Wait a minute and try again.",
	MsgDevicePending:          "Waiting for the person to approve this sign-in in the browser.",
	MsgDeviceSlowDown:         "Polling too fast. Wait the interval between polls.",
	MsgDeviceDenied:           "The person denied this sign-in.",
	MsgDeviceExpired:          "This sign-in code has expired or was already used. Start a new sign-in.",
	MsgDeviceUnknown:          "No sign-in has this code. Check the code your agent showed.",
	MsgDeviceDecided:          "This sign-in was already approved or denied.",
	MsgDeviceNameInvalid:      "Use a name of letters, numbers, punctuation and plain spaces, with no line breaks or hidden characters.",
	MsgDeviceSessionOnly:      "Only a person signed in in the browser can approve or deny an agent's sign-in. No API token can.",
	MsgAgentAccessSessionOnly: "Agent access can only be seen or changed in the browser, signed in. No API token can, not even an admin's.",
	MsgAISettingsOff:          "AI is off in the platform config (ai.enabled), so there is nothing to set here.",
	MsgAgentPromptNotTaken:    "This kind of app takes no first prompt.",
	MsgAgentMustAsk:           "A coding agent asks the person before it deletes an app, or stops one other people can open. Propose it as a plan (POST /api/plans) for them to approve.",
	MsgAgentNeedsPerson:       "A coding agent cannot do this itself: the app or job holds a secret, an API token or a Nebi token, belongs to someone else, or the change would give it one. Ask the person to do it in the browser, or propose it as a plan (POST /api/plans) for them to approve.",
	MsgFilesNotForAppTokens:   "An app's or job's own API token cannot read or change files through the API. The app or job reads and writes its owner's home folder directly, as far as it is let into it.",
	MsgAgentAppChatOnly:       "Only the chat's own agent, with full API access, can use apps through this address. In the browser, open the app itself.",
	MsgAgentAppRefused:        "The chat cannot use this app: terminals, notebooks, code editors, coding agents and previews of pull requests are for the person alone. Ask them to open it.",
	MsgAgentAppStopped:        "This app is stopped. Start it with POST /api/workspaces/NAME/start, wait until its phase is Running, then try again.",
	MsgAgentAppNoAnswer:       "The app did not answer. Check its phase and its logs.",
	MsgAgentAppNoUpgrade:      "Only plain HTTP requests reach an app through this address, not websockets.",
	MsgAgentAppTooMany:        "Too many requests to apps, in a short time or at once. Wait as many seconds as the Retry-After header says, then try again.",
	MsgChatNotForAppTokens:    "An app's or job's own API token cannot use chat. Chat is for the person, in the browser or with a personal API token.",
	MsgChatOff:                "Chat is turned off on this platform.",
	MsgChatNoApp:              "You have no chat app. Open Home to create one, then try again.",
	MsgChannelUnavailable:     "This install cannot run a computer for a Slack channel.",
	MsgChannelNoNetworkPolicy: "This cluster does not enforce NetworkPolicy, so nothing would keep a computer for a Slack channel from your other apps.",
	MsgChannelOwnKey:          "Your agent uses your own model key, which a computer for a Slack channel never gets.",
	MsgChannelClosed:          "Something private may have got into this channel's computer, so its answers are not shown there any more. The next request there starts a new one.",
	MsgChannelSlow:            "The channel's computer did not start in time.",
	MsgChatNotRunning:         "Your chat app is not running. Start it, then try again.",
	MsgChatUnavailable:        "Your chat app did not answer. Try again in a moment.",
	MsgChatOwnSignInOnly:      "Your agent has only a model that you signed in to yourself, and that is never used in a channel.",
	MsgChatAppOutdated:        "Your chat app started before the platform was updated and cannot do this yet. Stop and start it in Apps, then try again.",
	MsgChatNotFound:           "There is no such conversation.",
	MsgChatBusy:               "A reply is still streaming. Wait for it to finish, or stop it.",
	MsgChatTooMany:            "Too many conversations are replying at once. Wait for one to finish, then try again.",
	MsgChatMessageInvalid:     "Write a message of at most %d characters.",
	MsgChatAppExists:          "You already have a chat app, %q. Chat uses it. To make a new one, delete it in Apps first.",
	MsgChatModelNotAllowed:    "Choose one of the models your admin allows.",
	MsgChatModelUnavailable:   "Your chat app does not have this model yet. Stop and start it in Apps, then try again.",
	MsgChatUploadTooLarge:     "This file is larger than %s, the most one file may be. Upload a smaller copy, or put it in your home folder in Files and add it from there.",
	MsgChatUploadHomeFull:     "Your home folder has no room for this file. Delete files you no longer need in Files, then try again.",
	MsgChatUploadNoLength:     "Send the file's size in Content-Length with the upload.",
	MsgChatUploadFolderBad:    "chat-uploads in your home folder is not a folder the platform can write to. Rename it in Files, then try again.",
	MsgChatFileInvalid:        "Name each file by its path in your home folder, such as data/sales.csv, on one line.",
	MsgChatImageInvalid:       "Send at most 4 images, each one of the message's files and a PNG, JPEG, GIF or WebP image.",
	MsgChatTextNotRead:        "The text was not read now. The chat can still open the file.",
	MsgAIModelsNoAgents:       "The coding agents and the chat have no models here: they need an OpenAI-compatible provider with ai.agent on.",
	MsgAIModelsModel:          "Give a model id of at most 200 characters, without spaces at either end or line breaks.",
	MsgAIModelsTooMany:        "Allow at most 50 models.",
	MsgAIModelsImages:         "A model that takes images must be one of the models allowed.",
	MsgAIModelsNoList:         "The provider did not list its models. Type a model id instead.",
	MsgChatTextAppOutdated:    "The text was not read: restart the chat app so it reads documents. The chat can still open the file.",
	MsgChatCommandReserved:    "Commands that start with /javo- are the platform's own and cannot be typed.",
	MsgChatTitleInvalid:       "Give the conversation a title after /name, of at most %d characters.",
	MsgChatFramesOff:          "Frames are not available in your chat.",
	MsgChatImageTooLarge:      "This image is larger than 5 MiB, the most the model can see. Send it without showing it to the model, and the chat can still open it as a file.",
	MsgChatImagesNoRoom:       "This conversation has no room for more images: the model gets the whole conversation, images too, with each message. Start a new chat to send them, or send them without showing them to the model.",
	MsgChatNoImages:           "This conversation's model takes text only. Choose a model that takes images, or send the files without showing them to the model. If your admin allowed images for this model since your chat app started, stop and start it in Apps.",
	MsgWorkloadTokenReadOnly:  "An app's or job's own API token can read, start, stop and run, but cannot change files or create or change apps and jobs. Use the browser, or a personal token from Settings.",
	MsgRewriteOwnerOnly:       "Only its owner can change what it runs: its command, image, port, file, engine or template. It runs in their home folder, so a change could read or rewrite their files. Ask the owner.",
	MsgWebhookUnknown:         "This webhook was not made here. Set up the webhook again and paste the new address and secret into GitHub.",

	MsgConnectorNotFound:            "No such connector, or you may not use it.",
	MsgConnectorsOff:                "Connectors are off on this platform (connectors.enabled in the platform config).",
	MsgConnectorSlugTaken:           "A connector called %s already exists. Pick another short name.",
	MsgConnectorURLNotAllowed:       "Give an https address, such as https://mcp.example.org/mcp, without a user name, password or #fragment. Plain http only works for a host listed in connectors.internalHosts.",
	MsgConnectorSecretForNewAddress: "The address, the OAuth endpoints, the client or the server's authorization server changed, so paste the client secret again. A stored secret is only sent where it was saved for.",
	MsgConnectorNotConnected:        "You have not connected %s yet, or it needs connecting again. Connect it at %s.",
	MsgConnectorSignInFailed:        "The sign-in at the vendor did not complete (%s). Try connecting again; if it keeps failing, ask your admin to check the connector's OAuth client.",
	MsgConnectorSignInExpired:       "This sign-in has expired or was already used. Start connecting again.",
	MsgConnectorNeedsOAuthClient:    "This connector needs an OAuth client: create one at the vendor with the redirect address shown here, then paste its client id and secret.",
	MsgConnectorServerMoved:         "This connector's server now sends sign-ins to another authorization server, so nobody can connect it until an admin checks it and saves the connector again.",
	MsgConnectorClientRejected:      "The vendor rejected this OAuth client id and secret (invalid_client): they do not belong together. Copy both again from the same OAuth client at the vendor.",
	MsgConnectorToolNotFound:        "No such tool.",
	MsgConnectorCallChanged:         "The connector was changed after this was asked, so the call was not made. Ask again.",
	MsgConnectorForAgents:           "Connector tools are called by agents, through the platform's MCP endpoint, not from the browser.",
	MsgConnectorDeniedByPolicy:      "Not allowed by the platform's policy: %s.",
	MsgConnectorNotForAppTokens:     "An app's or job's own API token cannot use connectors, unless the app is your own coding agent. Use a personal token from Settings.",
	MsgConnectorSessionOnly:         "Only a person signed in in the browser can connect or disconnect an account. No API token can.",
	MsgConnectorChangeSessionOnly:   "Only a person signed in in the browser can add, change or remove a connector. No API token can.",
	MsgConnectorChanged:             "Someone else saved this connector in the meantime. Reload it and make your change again.",
	MsgConnectorSlugInvalid:         "Use 2 to 31 lowercase letters and digits, starting with a letter, such as slack.",
	MsgConnectorNameInvalid:         "Name it in 1 to 100 characters.",
	MsgConnectorScopesInvalid:       "List up to 50 scopes, each up to 200 characters without spaces.",
	MsgConnectorGroupsInvalid:       "List up to 100 group names, or * for everyone, without empty entries.",
	MsgConnectorToolModesInvalid:    "Set each tool to read, write or off, for up to 500 tools with names up to 128 characters.",
	MsgConnectorEndpointsPaired:     "Give the authorize and token addresses together, or neither to discover them from the MCP server.",
	MsgConnectorCatalogUnknown:      "There is no such entry in the catalogue.",
	MsgConnectorArgumentsInvalid:    "Give the arguments as a JSON object of at most 64 KiB, each name once.",
	MsgConnectorNoAnswer:            "The connector gave no answer.",
	MsgConnectorCallFailed:          "The connector answered that the call failed.",
	MsgConnectorSaid:                "%s It said: %s",
	MsgConnectorSettingsChanged:     "%s no longer accepts this connection: it was made with connector settings that have changed since. Connect it again at %s.",
	MsgConnectorUnavailable:         "%s is not answering right now, so the call was not made. Try again in a few minutes.",
	MsgConnectorCheckTooSoon:        "This connection was checked a moment ago. Try again in a minute.",
	MsgConnectorKeyHeaderNotAllowed: "Name a header of up to 64 letters, digits and dashes, such as X-Api-Key, or leave it empty to send the key as a bearer token. Headers that carry sign-in, the host or the connection itself cannot be used.",
	MsgConnectorKeyInvalid:          "Paste the key as one line of up to 4096 printable characters.",
	MsgConnectorSharedNotFound:      "This shared account is no longer there, or it is not open to you. Reload the page.",
	MsgConnectorSharedName:          "Give the shared account a name of one line, up to 60 characters.",
	MsgConnectorSharedNameTaken:     "This connector already has a shared account with this name. Choose another name.",
	MsgConnectorSharedSameAccount:   "Say that the new key is for the same account. For another account, add a new shared account: people who use this one chose this account.",
	MsgConnectorSharedOtherAccount:  "This is not the account that is shared here, or the service did not say which account it is, so nothing was changed. Add it as a new shared account instead.",
	MsgConnectorSharedGone:          "The shared account chosen for %s was removed or is no longer open to this person, so the call was not made. Choose another account at %s.",
	MsgConnectorSharedLapsed:        "The shared account %s for %s has stopped working, so the call was not made. An admin must connect it again.",
	MsgConnectorViaShared:           "through the shared account %s",
	MsgConnectorToolShared:          "%s, through the shared account %s (not the person's own account)",
	MsgConnectorAnswerShared:        "This is from the shared %s account %s, not the person's own account.",
	MsgConnectorConnectionMoved:     "The account this was asked for is no longer connected for you, so the call was not made. Ask again.",
	MsgConnectorAnswerWithheld:      "The connector's answer repeated the shared connection's key in a way that could not be hidden, so it is not shown.",
	MsgConnectorEventsWithheld:      "This list is incomplete. A Google Workspace policy restricts at least one event at each of these times, so they were left out: %s. Each is a short time around a restricted event. No events are shown for these times, and asking again will not show them. Tell the person the calendar is incomplete for those times.",
	MsgConnectorEventsNotAsked:      "This list is incomplete. The range was asked for in parts and did not get to these times, because the call ran out of requests or the connector stopped answering: %s. No events are shown for these times. Ask again for each of them, one call at a time and a day or less per call, before you report on them.",
	MsgConnectorRangeNotNarrowed:    "A Google Workspace policy restricts at least one event in this range. Restricted events can be left out only when the call gives startTime and no pageToken. Ask again that way to get the other events.",
	MsgConnectorCallDeclined:        "The person declined this change, so it was not made. Do not try to make it another way.",
	MsgConnectorCallApproved:        "The person approved this change and it was made. Its result is not available here.",
	MsgConnectorCallWithdrawn:       "The agent stopped waiting before this change was decided, so it was not made.",
	MsgPlanAnsweredInstead:          "The person wrote a new message instead of deciding this change, so it was not made. Their message comes next.",
	MsgCalendarSessionOnly:          "Your calendar is read here for your browser only. An agent reads it through the platform's MCP endpoint.",
	MsgCalendarRange:                "Give from and to as RFC 3339 times, with to after from and at most 7 days after it.",
	MsgCalendarOff:                  "Connectors are off on this platform, so your calendar cannot be read.",
	MsgCalendarNone:                 "There is no Google Calendar connector for you here, so your calendar cannot be read.",
	MsgCalendarNotConnected:         "Connect %s to see your meetings here.",
	MsgCalendarDenied:               "The platform's policy does not let Home read %s.",
	MsgCalendarFailed:               "Google Calendar could not be read just now. Try again in a few minutes.",
	MsgFramesPageSessionOnly:        "Frames are read here for your browser only. An agent reads them through the platform's MCP endpoint.",
	MsgFramesPageOff:                "Frames is not set up on this platform.",
	MsgFramesPageSignIn:             "Sign out and sign in again to read your organization's Frames.",
	MsgFramesPageDenied:             "The platform's policy does not let Knowledge read Frames.",
	MsgFramesPageFailed:             "Frames could not be read just now. Try again in a few minutes.",
	MsgFrameName:                    "A Frame's name is lowercase letters, digits and dashes, at most 100 characters.",
	MsgFrameNotFound:                "There is no Frame named %s that you can read.",
	MsgAuditPageOff:                 "The Audit page is off on this platform. An operator turns it on with audit.page.enabled.",
	MsgAuditNotAllowed:              "You do not have access to these audit events.",
	MsgAuditFilterInvalid:           "The filter %s is too long or has a character that is not allowed there.",
	MsgAuditQueryInvalid:            "The filters could not be read: one is given twice or without a value, or the address has a character that is not encoded correctly.",
	MsgAuditRangeInvalid:            "Give from and to as RFC 3339 times, with from no later than to.",
	MsgAuditCursorInvalid:           "This place in the list of audit events could not be read. Start again from the newest events.",
	MsgAuditSignInAgain:             "You need to sign in again before the audit log can be read for you. Sign out, sign in, and open Admin > Audit again.",
	MsgAuditPlatformSessionOnly:     "An API token cannot read every application's audit events. Open Admin > Audit in the browser, or leave scope out to read this platform's own events with an admin token.",
	MsgAuditRouteTimeout:            "The audit log did not answer in time. Try again, or choose a shorter time range.",
	MsgAuditRouteFailed:             "The audit log cannot be read right now. Try again in a few minutes. If it keeps failing, tell the person who runs this platform.",

	MsgJobCallNotListed:               "The call to %s was not made: it is not on the list of calls approved for this job.",
	MsgJobCallGrantJobChanged:         "The call to %s was not made: what the job runs or its schedule changed after its calls were approved. Approve a new plan for the job to make its calls again.",
	MsgJobCallGrantToolModeChanged:    "The call to %s was not made: an admin changed the mode of a tool on this job's list, or removed or moved its connector, after its calls were approved. Approve a new plan for the job to make its calls again.",
	MsgJobCallGrantOwnerEmailChanged:  "The call to %s was not made: the owner's email address changed after the job's calls were approved. Approve a new plan for the job to make its calls again.",
	MsgJobCallGrantEnded:              "The call to %s was not made: the approval of this job's calls ended on %s. To let the job make them again, ask an agent to propose the job again, and approve it.",
	MsgJobCallDeniedByJobRule:         "The call to %s was not made: the job's own rules do not allow it: %s.",
	MsgJobCallDeniedByOrgRule:         "The call to %s was not made: the platform's policy does not allow it: %s.",
	MsgJobCallNeedsApproval:           "The call to %s was not made: the platform's policy asks a person to approve it (%s), and nobody is there to approve a job's call.",
	MsgJobCallDeniedByJobRuleNoReason: "The call to %s was not made: the job's own rules do not allow it.",
	MsgJobCallDeniedByOrgRuleNoReason: "The call to %s was not made: the platform's policy does not allow it.",
	MsgJobCallNeedsApprovalNoReason:   "The call to %s was not made: the platform's policy asks a person to approve it, and nobody is there to approve a job's call.",
	MsgJobCallConnectorChanged:        "The call to %s was not made: its connector was changed after the job's calls were approved. Approve a new plan for the job to make its calls again.",
	MsgJobCallConnectionChanged:       "The call to %s was not made: the shared account its calls were approved for was removed or is no longer open to the job's owner. Approve a new plan for the job to make its calls again.",
	MsgJobCallSharedLapsed:            "The call to %s was not made: the shared account %s for %s has stopped working. An admin must connect it again.",
	MsgJobCallNotConnected:            "The call to %s was not made: the owner has not connected %s, or it needs connecting again. Connect it at %s.",
	MsgJobCallSignInNeeded:            "The call to %s was not made: the job's owner has not signed in for too long. Sign in, then run the job again.",
	MsgJobCallSettingsChanged:         "The call to %s was not made: the owner's connection to %s was made with connector settings that have changed since. Connect it again at %s.",
	MsgJobCallUnavailable:             "The call to %s was not made: %s did not answer. Run the job again later.",
	MsgJobCallToolUnavailable:         "The call to %s was not made: its connector no longer offers it to the job's owner, or an admin turned the tool off.",

	MsgJobPlanUnsupported:                 "Jobs that call connectors need jobs to run on Kubernetes, and this platform runs them another way.",
	MsgJobPlansOff:                        "Plans for jobs that call connectors are not turned on on this install (connectors.jobs.enabled in the platform config). Jobs whose calls were already approved keep running.",
	MsgJobPlanTokenRefused:                "Only a person's own token, or their coding agent's, can propose a job that calls connectors. An app's or a job's own token cannot.",
	MsgJobPlanOwnerOnly:                   "Only the job's owner can propose connector calls for it.",
	MsgJobPlanBodyInvalid:                 "Give param job as a string: the text of one JSON object with exactly the fields job (the jobs form), calls (a list of connector__tool names) and rules (a list of objects with template and params), each named once, in lower case, and optionally until (when the approval ends, an RFC 3339 time). Send no examples field: the platform makes the examples itself. Like this, with your own job and the tool names the connectors list: {\"job\":{\"displayName\":\"Nightly sync\",\"template\":\"jobs-python\",\"engine\":\"command\",\"command\":\"python sync.py\"},\"calls\":[\"github__list_issues\"],\"rules\":[]}",
	MsgJobPlanBodyMissing:                 "Param job is missing.",
	MsgJobPlanBodyNotJSON:                 "Param job is not the text of one JSON object.",
	MsgJobPlanBodyTwice:                   "Param job names a field twice, or one with a character that does not show.",
	MsgJobPlanBodyField:                   "Param job has the field %q, which is not one of job, calls, rules and until. The job's own fields go inside job.",
	MsgJobPlanRuleField:                   "A rule in param job has the field %q, which is not one of template and params.",
	MsgJobPlanBodyJobNotObject:            "In param job, the field job is not an object: it is the jobs form, not text.",
	MsgJobPlanWords:                       "Say what the job does in param words, beside param job: the person who approves it decides from this text, in Slack for example. Write one to three sentences for someone who does not code, at most %d characters: what it does, with what, and who gets the result.",
	MsgJobPlanNoCalls:                     "List at least one connector call. A job that calls no connector is made on the jobs page or through the jobs API.",
	MsgJobPlanTooManyCalls:                "A job may list at most %d connector calls.",
	MsgJobPlanTooManyRules:                "A job may have at most %d job rules.",
	MsgJobPlanCallTwice:                   "%s is on the call list more than once. List each tool once.",
	MsgJobPlanUntilPassed:                 "The approval's end date (until) is not in the future. Give a later one, as an RFC 3339 time such as 2027-01-31T18:00:00Z, or leave it out.",
	MsgJobPlanFramesTool:                  "%s is a Frames tool. Jobs cannot read or change Frames, so leave it off the call list.",
	MsgJobPlanCallRefused:                 "%s cannot go on the job's call list: %s",
	MsgJobPlanRulesRefused:                "The job's rules cannot be approved: %s.",
	MsgJobPlanExampleDenied:               "The example %q on %s, which the job's rules allow, would be refused when the job runs: the platform's policy does not allow it: %s. Change the calls or the rules, or ask an admin about the policy.",
	MsgJobPlanExampleHeld:                 "The example %q on %s, which the job's rules allow, would be refused when the job runs: the platform's policy asks a person to approve it (%s), and nobody is there to approve a job's call. Ask an admin to let a job make this call under its one approval.",
	MsgJobPlanExampleHeldNoReason:         "The example %q on %s, which the job's rules allow, would be refused when the job runs: the platform's policy asks a person to approve it, and nobody is there to approve a job's call. Ask an admin to let a job make this call under its one approval.",
	MsgJobPlanExampleDeniedOnDemand:       "The example %q on %s, which the job's rules allow, would be refused when the job is run on demand: the platform's policy does not allow it: %s. Change the calls or the rules, or ask an admin about the policy.",
	MsgJobPlanExampleHeldOnDemand:         "The example %q on %s, which the job's rules allow, would be refused when the job is run on demand: the platform's policy asks a person to approve it (%s), and nobody is there to approve a job's call. Ask an admin to let a job make this call under its one approval.",
	MsgJobPlanExampleHeldOnDemandNoReason: "The example %q on %s, which the job's rules allow, would be refused when the job is run on demand: the platform's policy asks a person to approve it, and nobody is there to approve a job's call. Ask an admin to let a job make this call under its one approval.",
	MsgActionJobCreate:                    "Create job %s with the connector calls it may make",
	MsgActionJobChange:                    "Change job %s and the connector calls it may make",
	MsgJobPlanTargetName:                  "The plan's target %q is not the name %q this display name gives the new job. Use that name as the target, or another display name.",
	MsgJobPlanAgentAPIToken:               "A coding agent cannot propose a job on template %q: its runs get an API token that acts as you. Make the job yourself, in the browser or with your own token, or use a template whose runs get none.",
	MsgJobPlanTooOften:                    "Too many jobs that call connectors were proposed in a short time. Wait a few seconds, then try again.",
	MsgJobConnectorsSessionOnly:           "Only the job's owner, signed in in the browser, can remove its connector calls. No API token can, not even an agent's own.",
	MsgWorkflowsOff:                       "Sharing workflows is not turned on on this install (workflows.enabled in the platform config).",
	MsgWorkflowSessionOnly:                "Only a person signed in in the browser can publish, import, install, move or withdraw a workflow. No API token can, not even an agent's own.",
	MsgWorkflowNotFound:                   "No workflow or version with that id.",
	MsgWorkflowNoRegistry:                 "No registry is set up for workflows on this install (workflows.registry in the platform config). Ask an admin.",
	MsgWorkflowNotAFolder:                 "No script of this job was found in a folder of your home. Choose the folder to publish.",
	MsgWorkflowScriptElsewhere:            "The job runs %s, which is not in %s. Choose the folder that holds it.",
	MsgWorkflowFolderSlow:                 "Reading the folder took longer than 20 seconds, so it was stopped. A folder with many files is slow to read: leave large folders out with .gitignore or [tool.nebi.bundle] exclude in pixi.toml, or choose a smaller folder.",
	MsgWorkflowHoldsSecret:                "%s, written from the job, holds the value of your secret %s, so nothing was published. Give the job the secret as a variable and read it there instead of writing the value in the job's command, then publish.",
	MsgWorkflowNoEnvironment:              "The job runs in no pixi environment that can be published with it. Choose a folder that has a pixi.toml and pixi.lock.",
	MsgWorkflowAgentMade:                  "A coding agent made or last changed this job. Check what it runs, then publish it saying you checked.",
	MsgWorkflowBackup:                     "The backup job cannot be published.",
	MsgWorkflowFolderInvalid:              "The folder is not a workflow folder: %s",
	MsgWorkflowCredentialFile:             "The folder holds %s, a file that usually holds credentials, so it is not published. Move it out of the folder, or list it in .gitignore, then publish again.",
	MsgWorkflowUnchanged:                  "Nothing changed since the latest version: its files are the same.",
	MsgWorkflowNotebook:                   "The notebook %s could not be read as a notebook, so its outputs cannot be left out. Fix or remove it, then publish again.",
	MsgWorkflowBusy:                       "Other workflows are being fetched right now. Try again in a few seconds.",
	MsgWorkflowBundleUnreadable:           "This version could not be read from the workflows registry. Try again in a moment; if it keeps failing, ask an admin to check the registry.",
	MsgJobNotInstalled:                    "This job was not installed from a shared workflow, so it has no versions to move between.",
	MsgWorkflowEventsOff:                  "Starting workflows from events is not turned on on this install (workflows.events.enabled in the platform config).",
	MsgWorkflowNoEventTrigger:             "This version of the workflow does not start on events. Move to a version with the event trigger first.",
	MsgEventAddressNone:                   "This copy has no event address waiting, or it was replaced. Reload the page.",
	MsgEventAddressSessionOnly:            "Only the copy's owner, signed in in the browser, can turn on its event address or end its old secrets.",
	MsgEventAddressWaiting:                "Copy the secret now. It is shown once. The address works once the copy's owner turns it on on the workflow's page.",
	MsgEventAddressLive:                   "This copy takes events at its address already. Only its owner, signed in in the browser, can make it a new secret or remove it.",
	MsgEventSecretChanged:                 "Copy the secret now. It is shown once. The old secret works for %d more hours: give the new one to the sender before then.",
	MsgEventOldSecrets:                    "This address has %d old secrets that still work, as many as it may. End them, or wait until the first one stops working.",
	MsgEventsWaiting:                      "As many events as may wait for this copy are waiting to start. Send this one again later.",
	MsgEventsPaused:                       "This copy is paused. Send the event again later.",
	MsgEventsTooOften:                     "This copy has started as many runs from events as it may for now. Try again later.",
	MsgEventInvalid:                       "The event was not taken: %s",
	MsgEventTooLarge:                      "The event is larger than 64 KiB.",
	MsgWorkflowNoTemplate:                 "No template you may use runs workflows (engine workflow) without giving runs an API token. Ask an admin.",
	MsgWorkflowAPIToken:                   "The template %q gives each run an API token that acts as you, so someone else's code would act as you everywhere you can reach. Pick a template whose runs get none.",
	MsgWorkflowInstalledAt:                "This version is already in your home folder at %s. Run or change the workflow installed there, or delete that folder to install it again.",
	MsgWorkflowNoSpace:                    "Your home folder has no room for the workflow's files. Free some space, then try again.",
	MsgWorkflowInputUnknown:               "The workflow has no input %q.",
	MsgWorkflowInputRequired:              "The input %q has no default: give it a value.",
	MsgWorkflowRulesOff:                   "Job rules are not set up on this install, so this rule cannot be shown or checked.",
	MsgWorkflowRuleConnectorMissing:       "This install has no connector for %s, so the rule on it cannot be shown or checked.",
	MsgWorkflowImportSource:               "Name either a Git repository (git, with its https address) or a bundle in a registry (oci, with its reference), not both.",
	MsgWorkflowImportInvalid:              "That cannot be imported: %s.",
	MsgWorkflowImportNotFound:             "Nothing to import there: %s. Check the address, the branch or tag and the folder.",
	MsgWorkflowImportAuth:                 "The repository needs a sign-in to read: it is private, or its address is wrong. For a private GitHub repository, connect your GitHub account in Settings, Connections, then try again.",
	MsgWorkflowImportTag:                  "Pin the bundle to its digest: name it as registry/repository@sha256:..., not by a tag, so what you review is what is imported.",
	MsgWorkflowImportTooLarge:             "The folder is too large to import: at most 2000 files, 50 MiB in one file and 128 MiB in all.",
	MsgWorkflowImportUnreachable:          "The repository or registry could not be reached, or refused the request. Check the address and try again; an address inside your network needs an admin to allow it (workflows.imports.allowHosts).",
	MsgWorkflowImportTask:                 "The folder has no workflow.yaml and pixi.toml has several tasks. Pick the one a run starts: %s.",
	MsgWorkflowOtherSource:                "You already have a workflow of this name from elsewhere, and every version of a workflow comes from one place. Withdraw that one first, or give this one another name in its SKILL.md.",
	MsgActionImportWorkflow:               "Import a workflow from %s",
	MsgWorkflowDigestChanged:              "This version is not the one you reviewed: its digest differs. Review it again, then try again.",
	MsgWorkflowPublishing:                 "Another version of this workflow was being published at the same time. Look at its versions, then publish again if yours is still new.",
	MsgWorkflowChangedSincePreview:        "The folder changed since you reviewed it, so nothing was published. Review it again, then publish.",
	MsgWorkflowJobChanged:                 "The job changed since you checked it, so nothing was published. Check it again, then publish.",
	MsgJobConnectorsOwnerOnly:             "Only the job's owner can remove its connector calls.",
	MsgJobRunValuesOwnerSession:           "Only the job's owner, signed in in the browser, can run a job that calls connectors with other parameter values. No API token can, not even an agent's own. Run it with its saved values, or ask the owner.",

	MsgEnvironmentsOff:        "Environments are not set up on this platform.",
	MsgEnvironmentUnknown:     "That environment was not found: it is not yours or shared with you, or it has no version yet.",
	MsgEnvironmentSignIn:      "Environments need a sign-in with your organization's account; this session has none.",
	MsgEnvironmentRefused:     "The environment manager did not accept your sign-in. Sign out and in again; if that does not help, ask your admin.",
	MsgEnvironmentUnreachable: "The environment manager could not be reached. Try again in a moment.",
	MsgEnvironmentTooLarge:    "That environment cannot run here: %s.",

	MsgLimitApps:          "You have %d apps, the most allowed. Delete one you no longer need to make another.",
	MsgLimitRunningApps:   "You have %d apps running, the most allowed at once. Stop one to start another.",
	MsgLimitPreviews:      "Your apps have %d previews, the most allowed. Close a pull request or turn previews off on an app to free one.",
	MsgLimitJobs:          "You have %d jobs, the most allowed. Delete one you no longer need to make another.",
	MsgLimitRunsPerJob:    "This job has %d runs going, the most allowed at once. Wait for one to finish, or cancel one.",
	MsgLimitRunsPerPerson: "You have %d job runs going, the most allowed at once. Wait for one to finish, or cancel one.",
	MsgLimitAPITokens:     "You have %d API tokens, the most allowed. Revoke one you no longer use.",
	MsgLimitPendingPlans:  "%d proposed changes are waiting for your approval, the most allowed. Approve or reject some first.",

	// The model proxy, person mode.
	MsgAIAccessUnavailable:  "Your AI access cannot be checked right now. Try again in a minute.",
	MsgModelListUnavailable: "Your model list cannot be read right now. Try again in a minute.",

	// Spend limits, person mode.
	MsgAILimitUnavailable:     "Your AI spending cannot be read right now. Try again in a minute.",
	MsgAILimitNoCaller:        "This token does not call models as you, so it has no AI spending limit to read.",
	MsgAILimitsSessionOnly:    "AI spending limits can only be seen or changed in the browser, signed in. No API token can, not even an admin's.",
	MsgAILimitsPersonModeOnly: "AI spending limits are kept in the LLM serving pack, and the platform reaches them only when AI runs as each person (ai.identity person).",
	MsgAILimitsOff:            "Spending limits are off in the LLM serving pack. Turn on limits.enabled in its Helm values to set them.",
	MsgAILimitsForbidden:      "The LLM serving pack did not let you manage spending limits. Ask to be added to one of its limits admin groups.",
	MsgAILimitsInvalid:        "The LLM serving pack refused that limit. Give an amount in US dollars, such as 10 or 10.50, or no limit.",
	MsgAILimitsUnavailable:    "The LLM serving pack's spending limits cannot be reached right now. Try again in a minute.",

	MsgRunTokenOnly:          "Only a workflow's run calls this, through the helper beside it (http://127.0.0.1:7690). No person's token can.",
	MsgRunNotOfJob:           "The run named is not a run of this workflow.",
	MsgQuestionsSessionOnly:  "Questions asked of you are read and answered by you only, in your browser or on their card in Slack. No API token can, not even your own.",
	MsgQuestionPersonUnknown: "Nobody who may use this platform has that username. Ask by their username, or ask \"owner\".",
	MsgQuestionPersonTwice:   "That name is more than one person's. Ask by their username.",
	MsgQuestionInvalid:       "This question cannot be asked: %s.",
	MsgQuestionDueInvalid:    "A due date must be in the future and within a year.",
	MsgQuestionsTooMany:      "This workflow already waits on too many answers: at most %d open questions in all and %d to one person, and a person has at most %d waiting from all workflows. Wait for answers, or let questions pass their due date, before asking more.",
	MsgQuestionOwnerOnly:     "This installed workflow asks only its owner: its workflow.yaml does not declare access.askPeople, so its owner never agreed to it asking others in their name.",
	MsgJobStateSessionOnly:   "What a workflow keeps between its runs is read in your browser only: it may hold other people's answers, which are never fed to your agents.",
	MsgQuestionsTooOften:     "This workflow asks too often. Wait a minute before asking again.",
	MsgQuestionNotFound:      "No such question.",
	MsgQuestionClosed:        "This question is no longer open: it was answered, declined, passed its due date or was withdrawn.",
	MsgAnswerInvalid:         "An answer is plain text of 1 to %d characters, with no hidden characters.",
	MsgStateKeyInvalid:       "A state key is 1 to 128 letters, digits and . _ : - characters.",
	MsgStateValueInvalid:     "A state value is a JSON value of at most %d bytes.",
	MsgStateTooMuch:          "This workflow's state is full: at most %d keys and %d bytes in all. Delete keys it no longer needs.",
	MsgStateChanged:          "This key changed since you read it. Read it again and write it from what it holds now.",
	MsgStateNotFound:         "No such state key.",
	MsgNoticeInvalid:         "This notice cannot be sent: %s.",
	MsgNoticesSessionOnly:    "What workflows told you is read in your browser only. No API token can, not even your own.",
	MsgRunResultNoRun:        "This request names no run: a run sets its result through the helper beside it, which names the run.",
	MsgRunResultInvalid:      "This result cannot be set: %s.",
}

// Bytes is n bytes for a message: whole MiB when it is, bytes otherwise.
func Bytes(n int64) string {
	if n >= 1<<20 && n%(1<<20) == 0 {
		return strconv.FormatInt(n>>20, 10) + " MiB"
	}
	return strconv.FormatInt(n, 10) + " bytes"
}

// Msg returns the text for code, formatted with args. An unknown code
// returns the generic MsgInvalidRequest text, never the code itself.
func Msg(code MessageCode, args ...any) string {
	t, ok := messages[code]
	if !ok {
		return messages[MsgInvalidRequest]
	}
	if len(args) == 0 {
		return t
	}
	return fmt.Sprintf(t, args...)
}

// AllMessages returns a copy of every message, keyed by code.
func AllMessages() map[MessageCode]string { return maps.Clone(messages) }

// Minutes is a timeout in plain words: "1 minute", "90 minutes", "2 hours",
// "7 days". Whole days and whole hours from two up read as such.
func Minutes(m int32) string {
	unit, n := "minute", m
	switch {
	case m >= 1440 && m%1440 == 0:
		unit, n = "day", m/1440
	case m >= 120 && m%60 == 0:
		unit, n = "hour", m/60
	}
	if n == 1 {
		return fmt.Sprintf("1 %s", unit)
	}
	return fmt.Sprintf("%d %ss", n, unit)
}
