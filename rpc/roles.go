package rpc

import "encoding/json"

// Roles a connection declares in hello.
const (
	RoleUI   = "ui"   // every exposed method plus UI-only methods (rpcbind/testdata/ui_methods.txt), for Godwit's own interface
	RoleFull = "full" // every method exposed to external programs (rpcbind/testdata/full_methods.txt), for the user's own programs
	RoleMCP  = "mcp"  // read, draft and request a send, for godwit mcp
)

// mcpMethods is the mcp role's allowlist: reads that touch only stored data
// (including SearchContacts over local mail and cached address-book contacts,
// with no binary avatars or network requests, and the views: their stored
// definitions, conversations and why each is there, marking nothing read),
// drafts (SetDraftFrom picks the account and 发件身份 a draft is sent as,
// as NewDraft picks the account; ListIdentities reads the stored ones),
// and RequestMCPSend, whose outcome core decides by the user's 通过 MCP 发送 setting. Nothing else
// sends, and nothing here deletes, changes accounts, address books, settings,
// extensions or model services, decides approvals or downloads attachments.
// AddAttachmentAt only with inline: it reads the file at a path the program
// names into a draft as an image for its body, and only a png, jpeg, gif or
// webp (sniffed, stored without its metadata); never any other file, and
// nothing is fetched from a URL.
// SetThreadDeadline sets or clears one conversation's 期限 on this device
// only, as the program source: it sends nothing, changes no mail, and cannot
// replace or clear one the user set (core checks the message it cites).
// SetDraftOpenPGP turns a draft's OpenPGP signing or encryption on or up,
// never off or down (core refuses a program's downgrade); it sends nothing.
// FindMessagesByMessageID is a read of stored data. OpenDraft and OpenMessage
// put a draft or a message the user already has on the user's screen in
// Godwit (starting its window if none is open) for the user to review: they
// return nothing of it and send nothing. OpenMessage marks the message read
// and loads remote images only as the user's settings allow; automatic AI
// summaries and quick replies do not run on initial open.
// Each returns only data inside the access scope the user gave the mcp role
// (ADR 0045, core/scope.go), what is outside it answering as missing; they
// behave as described otherwise.
// ListSimpleLoginAliases reads the cached SimpleLogin aliases, asking
// SimpleLogin nothing; SetDraftSimpleLoginAlias picks the alias a draft is
// sent from, a draft write like SetDraftFrom: it sends nothing and asks
// SimpleLogin nothing (the send that follows makes the reverse aliases,
// under RequestMCPSend's rules).
var mcpMethods = map[string]bool{
	"ListAccounts": true, "ListFolders": true, "ListThreads": true, "GetThread": true,
	"ListMessages": true, "GetMessageText": true, "Search": true, "SearchContacts": true, "FindMessagesByMessageID": true,
	"ListDrafts": true, "ListDraftsPage": true, "GetDraft": true, "NewDraft": true, "SaveDraft": true, "OpenDraft": true, "OpenMessage": true,
	"ListIdentities": true, "SetDraftFrom": true,
	"SavedViews": true, "ViewContents": true, "ViewGroupPage": true,
	"RequestMCPSend": true, "SetThreadDeadline": true, "AddAttachmentAt": true,
	"SetDraftOpenPGP": true, "ListSimpleLoginAliases": true, "SetDraftSimpleLoginAlias": true,
}

// mcpDraftModes are the NewDraft modes the mcp role may use; forward is not
// one, since it copies (and may download) the source's attachments. A reply
// copies the quoted mail's inline images only when they are already on this
// device: for the mcp role core never downloads them.
var mcpDraftModes = map[string]bool{"new": true, "reply": true, "reply_all": true}

// MCPAllowed reports whether the mcp role may call method with params.
func MCPAllowed(method string, params []json.RawMessage) bool {
	if !mcpMethods[method] {
		return false
	}
	if method == "NewDraft" {
		var mode string
		return len(params) >= 2 && json.Unmarshal(params[1], &mode) == nil && mcpDraftModes[mode]
	}
	if method == "AddAttachmentAt" { // draftID, revision, srcPath, inline
		var inline bool
		return len(params) == 4 && json.Unmarshal(params[3], &inline) == nil && inline
	}
	return true
}
