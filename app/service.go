package app

import (
	"context"
	"encoding/json"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/events"
)

// Service is the subset of the mail engine the native UI calls.
type Service interface {
	AccountIcon(ctx context.Context, id int64) (core.AccountIcon, error)
	// OpenPGP through the user's gpg (ADR 0046).
	AccountOpenPGP(ctx context.Context, accountID int64) (core.AccountOpenPGP, error)
	OpenPGPKeys(ctx context.Context) ([]core.OpenPGPKey, error)
	OpenPGPMessage(ctx context.Context, messageID int64) (core.OpenPGPView, error)
	OpenPGPStatus(ctx context.Context) (core.GPGInfo, error)
	SetAccountOpenPGP(ctx context.Context, accountID int64, o core.AccountOpenPGP) (core.AccountOpenPGP, error)
	SetGPGPath(ctx context.Context, path string) (core.GPGInfo, error)
	AddAccount(ctx context.Context, in core.AccountInput) (core.Account, error)
	AddIdentity(ctx context.Context, accountID int64, in core.IdentityInput) (core.Identity, error)
	AddLocalArchive(ctx context.Context, name string) (core.Account, error)
	AddMCPServer(ctx context.Context, in core.MCPServerInput) (core.MCPServer, error)
	AddModelService(ctx context.Context, in core.ModelServiceInput) (core.ModelService, error)
	AllAccountLabels(ctx context.Context) (map[int64][]core.Label, error)
	ArchiveMessages(ctx context.Context, ids []int64, folderID int64) (core.ArchiveUndo, error)
	ArchiveSender(ctx context.Context, addr string) (core.SenderArchive, error)
	ArchiveThreads(ctx context.Context, threadIDs []int64) (core.ArchiveUndo, error)
	ArchiveUsage(ctx context.Context, accountID int64) (int64, error)
	AttachmentCacheUsage(ctx context.Context, accountID int64) (int64, error)
	AwaitOAuth(ctx context.Context, flowID string) (email string, err error)
	BeginOAuth(ctx context.Context, providerID, loginHint string, client core.OAuthClient) (flowID, authURL string, err error)
	BeginPluginLogin(ctx context.Context, name string) (string, error)
	BlockSender(ctx context.Context, from string) error
	BlockedSenders(ctx context.Context) ([]string, error)
	CachedAttachments(ctx context.Context, attachmentIDs []int64) (map[int64]string, error)
	DraftAttachmentFiles(ctx context.Context, draftID int64, attachmentIDs []int64) ([]core.DraftFile, error)
	CancelOAuth(flowID string)
	CancelOutbox(ctx context.Context, id int64) error
	CancelPluginLogin(ctx context.Context, name, flow string) error
	CheckAccount(ctx context.Context, in core.AccountInput) (core.CheckReport, error)
	CheckModelService(ctx context.Context, id int64, in core.ModelServiceInput) (core.ServiceCheck, error)
	ClearAttachmentCache(ctx context.Context, accountID int64) error
	ClearImageCache() error
	ClearMaskingLog(ctx context.Context) error
	ContactDetail(ctx context.Context, addr string) (core.ContactDetail, error)
	ContactMail(ctx context.Context, addr, cursor string, limit int) (core.MessagePage, error)
	Contacts(ctx context.Context) ([]core.Contact, error)
	CountAppAndWitDeadlines(ctx context.Context) (int, error)
	CreateLabel(ctx context.Context, in core.LabelInput) (core.Label, error)
	CreateLocalFolder(ctx context.Context, accountID int64, name string) (core.Folder, error)
	CreateSignature(ctx context.Context, name string) (core.Signature, error)
	Delete(ctx context.Context, ids []int64) error
	DeleteConversation(ctx context.Context, id int64) error
	DeleteDraft(ctx context.Context, id int64) error
	DeleteForever(ctx context.Context, ids []int64) error
	DeleteLabel(ctx context.Context, id int64) error
	DeleteLocalFolder(ctx context.Context, folderID int64) error
	DeleteRule(ctx context.Context, id int64) error
	DeleteSignature(ctx context.Context, id int64) error
	DeleteView(ctx context.Context, id int64) error
	DetectProvider(ctx context.Context, email string) (auth.Provider, auth.Source, error)
	DownloadRecognitionModel(ctx context.Context, progress func(got, total int64)) error
	DraftCounts(ctx context.Context) (map[int64]int, error)
	DraftFromQuickReply(ctx context.Context, messageID int64, r core.QuickReply) (core.Draft, error)
	EmptyFolder(ctx context.Context, folderID int64) ([]int64, error)
	ExportAccountsFile(ctx context.Context) (string, error)
	FetchAttachments(ctx context.Context, attachmentIDs []int64, fn func(path string, info core.AttachmentInfo) error) (err error)
	Find(ctx context.Context, q core.FindQuery) (core.FindResult, error)
	FindMessagesByMessageID(ctx context.Context, messageID string) ([]core.MessageRef, error)
	FirstTimeRecipients(ctx context.Context, addrs []string) ([]string, error)
	GetDraft(ctx context.Context, id int64) (core.Draft, error)
	GetMessage(ctx context.Context, id int64, loadRemoteImages bool) (core.Message, error)
	GetMessageLazyImages(ctx context.Context, id int64, loadRemoteImages bool) (core.Message, error)
	GetMessageText(ctx context.Context, id int64) (core.MessageText, error)
	GetPluginConfig(ctx context.Context, name string) ([]core.ConfigValue, error)
	RawMessageFile(ctx context.Context, messageID int64) (string, error)
	GetSettings(ctx context.Context) (core.Settings, error)
	GetThread(ctx context.Context, id int64) (core.Thread, error)
	GrantMCPServer(ctx context.Context, id int64) error
	GrantPermission(ctx context.Context, name string) error
	ImageCacheSize() int64
	ImagesAllowed(ctx context.Context, message int64) (bool, error)
	ImportAccountsFile(ctx context.Context, path, digest string) (core.AccountImportResult, error)
	ImportEML(ctx context.Context, accountID, folderID int64, paths []string) (core.ImportSummary, error)
	InlineSignatureImages(ctx context.Context, html string) (string, error)
	InstallPlugin(ctx context.Context, srcDir string) (core.PluginInfo, error)
	InstallPluginFromRegistryWithProgress(ctx context.Context, name string, progress func(core.PluginInstallProgress)) (core.PluginInfo, error)
	KeychainStatus(ctx context.Context) error
	LabelModelReady(ctx context.Context) bool
	ListAccounts(ctx context.Context) ([]core.Account, error)
	ListActions(ctx context.Context, kind string) ([]core.ActionInfo, error)
	ListConversations(ctx context.Context, kind string) ([]core.Conversation, error)
	ListIdentities(ctx context.Context, accountID int64) ([]core.Identity, error)
	ListDraftsPage(ctx context.Context, accountID int64, cursor string, limit int) (core.DraftPage, error)
	ListFolders(ctx context.Context, accountID int64) ([]core.Folder, error)
	ListLabels(ctx context.Context) ([]core.Label, error)
	ListMCPServers(ctx context.Context) ([]core.MCPServer, error)
	ListMessages(ctx context.Context, v core.View, cursor string, limit int) (core.MessagePage, error)
	ListModelServices(ctx context.Context) ([]core.ModelService, error)
	ListOutbox(ctx context.Context, accountID int64) ([]core.OutboxItem, error)
	ListPluginModels(ctx context.Context) ([]core.PluginModels, error)
	ListPluginRegistry(ctx context.Context) (core.RegistryView, error)
	ListPlugins(ctx context.Context) ([]core.PluginInfo, error)
	ListProviders() []auth.Provider
	ListSignatures(ctx context.Context) ([]core.Signature, error)
	ListSkills(ctx context.Context) ([]core.SkillInfo, error)
	ListThreads(ctx context.Context, v core.View, cursor string, limit int) (core.ThreadPage, error)
	ListTranslators(ctx context.Context) ([]core.TranslatorInfo, error)
	LoadOlder(ctx context.Context, folderID int64) (more bool, err error)
	MailboxUnread(ctx context.Context) (map[int64]int, error)
	// SimpleLogin (ADR 0053).
	SimpleLogin(ctx context.Context) (core.SimpleLoginState, error)
	SetSimpleLogin(ctx context.Context, in core.SimpleLoginSetup) (core.SimpleLoginState, error)
	SetSimpleLoginMailbox(ctx context.Context, mode string) (core.SimpleLoginState, error)
	RefreshSimpleLogin(ctx context.Context) (core.SimpleLoginState, error)
	ListSimpleLoginAliases(ctx context.Context, accountID int64) ([]core.SimpleLoginAlias, error)
	ToggleSimpleLoginAlias(ctx context.Context, aliasID int64, enabled bool) (core.SimpleLoginAlias, error)
	SimpleLoginMailboxes(ctx context.Context) ([]core.SimpleLoginBox, error)
	// Apple's private relay (ADR 0058).
	AppleRelay(ctx context.Context) (core.AppleRelayState, error)
	SetAppleRelayMailbox(ctx context.Context, mode string) (core.AppleRelayState, error)
	AppleRelayMailboxes(ctx context.Context) ([]core.AppleRelayBox, error)
	MarkAllAsRead(ctx context.Context, v core.View) (int, error)
	MarkViewRead(ctx context.Context, id int64) (int, error)
	MaskingLog(ctx context.Context) ([]core.MaskRecord, error)
	MCPHTTPStatus(ctx context.Context) (core.MCPHTTPStatus, error)
	MCPHTTPToken(ctx context.Context) (string, error)
	MCPScope(ctx context.Context) (core.MCPScope, error)
	MessageGist(ctx context.Context, messageID int64) (string, error)
	MessageLabels(ctx context.Context, ids []int64) (map[int64][]core.AppliedLabel, error)
	ModelServiceAvatar(ctx context.Context, id int64) (core.Avatar, error)
	MoveFrom(ctx context.Context, ids []int64, from, folderID int64) error
	MoveToRole(ctx context.Context, ids []int64, role string) error
	NewDraft(ctx context.Context, accountID int64, mode string, sourceMessageID int64) (core.Draft, error)
	NewMailtoDraft(ctx context.Context, accountID int64, link string) (core.Draft, error)
	NewProgramDraft(ctx context.Context, accountID int64, mode string, sourceMessageID int64) (core.Draft, error)
	NewProgramMailtoDraft(ctx context.Context, accountID int64, link string) (core.Draft, error)
	OpenServerDraft(ctx context.Context, messageID int64) (int64, error)
	PendingLabels(ctx context.Context) (int, error)
	PendingMCPSends(ctx context.Context) ([]core.MCPSend, error)
	PluginCards(ctx context.Context, messageID int64) ([]core.Card, error)
	PluginLoginStatus(ctx context.Context, name string) (core.PluginLogin, error)
	PluginLogout(ctx context.Context, name string) error
	PluginReadme(ctx context.Context, name, lang string) (string, error)
	PluginTags(ctx context.Context, messageID int64) ([]core.Tag, error)
	PollPluginLogin(ctx context.Context, name, flow string) (core.PluginLoginState, error)
	PrepareModelWithProgress(ctx context.Context, ref string, progress func(core.ModelStatus)) (core.ModelStatus, error)
	PreviewAccountImportFile(ctx context.Context, path string) (core.AccountImportPreview, error)
	PreviewMasking(ctx context.Context, st core.Settings, text string) (string, error)
	PreviewRule(ctx context.Context, d core.RuleDoc, limit int) (core.RulePreview, error)
	PreviewView(ctx context.Context, d core.SavedViewDoc, viewID int64, limit int) (core.ViewContents, error)
	ProposedRuleSaved(ctx context.Context, id int64, r core.Rule) error
	Purges(ctx context.Context, accountID int64) (map[string]core.Purge, error)
	QuickReplies(ctx context.Context, messageID int64) ([]core.QuickReply, error)
	Reauthorize(ctx context.Context, id int64, flowID string) error
	RecentLog() string
	RecheckSending(ctx context.Context, id int64) (core.CheckReport, error)
	RecognitionModelBackend(ctx context.Context) (*core.RecognitionModelBackend, error)
	RecognitionModelError() error
	RecognitionModelInstalled() bool
	RecordCapStatus(ctx context.Context, id, version int64, c string, st core.CapStatus) error
	RefreshMCPTools(ctx context.Context, id int64) error
	RefreshPluginRegistry(ctx context.Context) error
	RemoveAccount(ctx context.Context, id int64) error
	RemoveIdentity(ctx context.Context, id int64) error
	RemoveAppAndWitDeadlines(ctx context.Context) ([]core.RemovedDeadline, error)
	RemoveMCPServer(ctx context.Context, id int64) error
	RemoveModelFiles(ctx context.Context, ref string) error
	RemoveModelService(ctx context.Context, id int64) error
	RenameLocalFolder(ctx context.Context, folderID int64, name string) error
	ReorderLabels(ctx context.Context, ids []int64) error
	ReorderRules(ctx context.Context, ids []int64) error
	RescanLabels(ctx context.Context, days int, all bool) (int, error)
	RescanSecurity(ctx context.Context, days int, all bool) (int, error)
	ResolveMCPSend(ctx context.Context, id int64, accept bool) error
	ResolveMCPSendAcknowledged(ctx context.Context, id int64, digest string, send bool) error
	ResolveOutbox(ctx context.Context, id int64, action string) error
	RetryRuleRun(ctx context.Context, runID int64) error
	RuleHitCounts(ctx context.Context) (map[int64]int, error)
	RuleHits(ctx context.Context, ruleID int64) ([]core.RuleHit, error)
	Rules(ctx context.Context) ([]core.Rule, error)
	RulesInBackground(ctx context.Context) (bool, error)
	TrayShown(ctx context.Context) (bool, error)
	RunAction(ctx context.Context, id string, t core.Target, opts core.RunActionOptions) (core.ActionResult, error)
	RunRuleOnExisting(ctx context.Context, ruleID int64) (int, error)
	RunSkill(ctx context.Context, name string, t core.Target) (<-chan ai.Event, error)
	SaveDraft(ctx context.Context, d core.Draft) (core.Draft, error)
	SaveRule(ctx context.Context, r core.Rule) (int64, error)
	SaveView(ctx context.Context, b core.SavedView) (int64, error)
	SavedViews(ctx context.Context) ([]core.SavedView, error)
	SearchWith(ctx context.Context, q core.SearchQuery, limit int) ([]core.MessageSummary, error)
	SecurityProgress(ctx context.Context) (core.SecurityScanProgress, error)
	SendAcknowledgedRevision(ctx context.Context, draftID, revision int64, digest string) error
	SendRevision(ctx context.Context, draftID, revision int64) error
	ApproveDraft(ctx context.Context, draftID, revision int64) error
	SenderAvatar(ctx context.Context, messageID int64, allowRemote bool) (core.Avatar, error)
	SetFlags(ctx context.Context, ids []int64, add, remove []string) error
	SetLabel(ctx context.Context, messageIDs []int64, labelID int64, on bool) error
	SetMCPServerEnabled(ctx context.Context, id int64, enabled bool) error
	SetMCPToolTrusted(ctx context.Context, id int64, tool string, trusted bool) error
	SetMessageSecurity(ctx context.Context, messageIDs []int64, reason string) error
	SetPluginConfig(ctx context.Context, name string, values map[string]json.RawMessage) error
	SetPluginEnabled(ctx context.Context, name string, enabled bool) error
	SetPurge(ctx context.Context, accountID int64, role string, days int) error
	SetRoleFolder(ctx context.Context, accountID int64, role string, folderID int64) error
	SetRuleEnabled(ctx context.Context, id int64, on bool) error
	SetMCPScope(ctx context.Context, sc core.MCPScope) error
	SetSettings(ctx context.Context, st core.Settings) (core.Settings, error)
	SetSkillEnabled(ctx context.Context, name string, enabled bool) error
	SetUIForeground(ctx context.Context, on bool) error
	SetViewException(ctx context.Context, id, threadID int64, kind string) error
	SignatureCode(ctx context.Context, id int64) (string, error)
	SignatureEditor(ctx context.Context, id int64) (string, error)
	StarredCounts(ctx context.Context) (map[int64]int, int, error)
	// 空间占用 (ADR 0071).
	StorageUsage(ctx context.Context, accountID int64) (core.StorageReport, error)
	Quotas(ctx context.Context) (map[int64]core.Quota, error)
	StartStorageAnalysis(ctx context.Context, accountID int64) error
	// The cleanup lists and record (ADR 0071).
	GetCleanupList(ctx context.Context, id int64) (core.CleanupList, error)
	ConfirmCleanup(ctx context.Context, id int64, ids []int64) (core.DeleteReceipt, error)
	CleanupBatches(ctx context.Context) ([]core.CleanupBatch, error)
	CleanupRecord(ctx context.Context, id int64) (core.CleanupBatch, error)
	UndoCleanup(ctx context.Context, id int64, ids []int64) (core.UndoReceipt, error)
	FinalizeDelete(ctx context.Context, id int64) error
	StopStorageAnalysis(ctx context.Context, accountID int64) error
	StopRescan(ctx context.Context) error
	StopSecurityRescan(ctx context.Context) error
	StoredHTML(ctx context.Context, id int64) (string, error)
	Subscribe() (<-chan events.Event, func())
	SyncNow(ctx context.Context, accountID int64) error
	TaskModel(ctx context.Context, skill string) (string, error)
	SummaryArrivalState(ctx context.Context) (core.SummaryArrival, error)
	ConfirmSummaryService(ctx context.Context) error
	CountUnrepliedToSummarize(ctx context.Context) (int, error)
	SummarizeUnreplied(ctx context.Context) (int, error)
	TestCapability(ctx context.Context, id int64, in core.ModelServiceInput, c string) (core.CapStatus, error)
	TestPluginModel(ctx context.Context, ref string) (core.CapStatus, error)
	ThreadLabels(ctx context.Context, threadIDs []int64) (map[int64][]core.AppliedLabel, error)
	OpenThread(ctx context.Context, threadID, messageID int64) (core.OpenedThread, error)
	TrustImageSender(ctx context.Context, from string) error
	TrustedImageSenders(ctx context.Context) ([]string, error)
	UnblockSender(ctx context.Context, addr string) error
	UndoArchive(ctx context.Context, a core.SenderArchive) error
	UndoArchiveThreads(ctx context.Context, u core.ArchiveUndo) error
	UndoRemoveAppAndWitDeadlines(ctx context.Context, removed []core.RemovedDeadline) error
	UndoPurge(ctx context.Context, ids []int64) (gone int, err error)
	UndoRuleRun(ctx context.Context, runID int64) (kept int, err error)
	UninstallPlugin(ctx context.Context, name string) error
	Unsubscribe(ctx context.Context, messageID int64) (core.UnsubscribeResult, error)
	UnsubscribeMethod(ctx context.Context, messageID int64) (core.Unsubscribe, error)
	UntrustImageSender(ctx context.Context, addr string) error
	UpdateAccount(ctx context.Context, id int64, p core.AccountPatch) (core.Account, error)
	SwitchToGraph(ctx context.Context, id int64) (core.Account, error)
	UpdateIdentity(ctx context.Context, id int64, p core.IdentityPatch) (core.Identity, error)
	UpdateLabel(ctx context.Context, id int64, in core.LabelInput) (core.Label, error)
	UpdateMCPServer(ctx context.Context, id int64, in core.MCPServerInput) (core.MCPServer, error)
	UpdateModelService(ctx context.Context, id int64, in core.ModelServiceInput) (core.ModelService, error)
	UpdatePassword(ctx context.Context, id int64, password string) error
	UpdateSignature(ctx context.Context, id int64, p core.SignaturePatch) (core.Signature, error)
	ViewContents(ctx context.Context, id int64, limit int) (core.ViewContents, error)
	ViewExceptions(ctx context.Context, id int64) ([]core.ViewException, error)
	ViewGroupPage(ctx context.Context, id int64, groupID, cursor string, limit int) (core.ViewGroupPage, error)
	ViewTemplates(ctx context.Context) ([]core.ViewTemplate, error)
	ViewWhy(ctx context.Context, id, threadID int64) (core.ViewReason, error)
	ThreadDeadline(ctx context.Context, threadID int64) (core.ReaderDeadline, error)
	SetThreadDeadline(ctx context.Context, threadID int64, d core.Deadline) (core.RemovedDeadline, error)
	UndoSetThreadDeadline(ctx context.Context, before core.RemovedDeadline) error
	AddAddressBook(ctx context.Context, in core.AddressBookInput) (core.AddressBook, error)
	ContactAvatars(ctx context.Context, addrs []string) ([]core.Avatar, error)
	ListAddressBookPresets() []core.AddressBookPreset
	ListAddressBooks(ctx context.Context) ([]core.AddressBook, error)
	RemoveAddressBook(ctx context.Context, id int64) error
	RenameAddressBook(ctx context.Context, id int64, name string) error
	ReorderAccountEntries(ctx context.Context, entries []core.AccountEntry) error
	RotateMCPHTTPToken(ctx context.Context) (string, error)
	SetAddressBookCollectionEnabled(ctx context.Context, collectionID int64, enabled bool) error
	SyncAddressBook(ctx context.Context, id int64) error
	UpdateAddressBookAuth(ctx context.Context, id int64, password, oauthFlowID string, client core.OAuthClient) (core.AddressBook, error)
	CancelTrayQuit(ctx context.Context) error
	DevPreviewSignInCode(ctx context.Context, messageID int64, link bool) error
}

var _ Service = (*core.Service)(nil)
