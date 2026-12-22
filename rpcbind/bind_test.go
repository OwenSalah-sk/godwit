package rpcbind_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/ai"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/plugins"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/rpc"
	"github.com/godwit-email/godwit/rpcbind"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

// sentinels are the table's rows that cross the Local API.
func sentinels() []rpcbind.Error {
	var out []rpcbind.Error
	for _, e := range rpcbind.All() {
		if e.Code != "" {
			out = append(out, e)
		}
	}
	return out
}

func wire(t *testing.T, c *rpc.Codec, err error, redact func(string) string) (*rpc.WireError, string, error) {
	t.Helper()
	we := c.Encode(err, redact)
	b, merr := json.Marshal(we)
	require.NoError(t, merr)
	var back rpc.WireError
	require.NoError(t, json.Unmarshal(b, &back))
	return we, string(b), c.Decode(&back)
}

func TestErrorRoundTrip(t *testing.T) {
	c := rpcbind.NewCodec()
	for _, e := range sentinels() {
		for _, err := range []error{e.Err, fmt.Errorf("op with private text: %w", e.Err)} {
			we, raw, got := wire(t, c, err, nil)
			assert.True(t, got == e.Err, e.Code)               // the same value
			assert.Equal(t, e.Err.Error(), we.Message, e.Code) // the fixed message
			assert.Equal(t, e.Code, we.Data.Code)
			assert.NotContains(t, raw, "private text", e.Code)
		}
	}
	for wantKey, err := range map[string]error{
		"error.plugin_exited":             fmt.Errorf("native: %w: secret stderr", plugins.ErrNativeExited),
		"error.plugin_timeout":            fmt.Errorf("native: %w (translate after 1m)", plugins.ErrTimeout),
		"error.plugin_abi":                fmt.Errorf("native: %w: bad envelope", plugins.ErrNativeABI),
		"settings.models.login.port_busy": fmt.Errorf("oauth: %w: 1455", auth.ErrRedirectPortBusy),
	} {
		_, raw, got := wire(t, c, err, nil)
		assert.Equal(t, wantKey, rpcbind.Key(got), wantKey)
		assert.NotContains(t, raw, "secret stderr")
	}
	assert.Equal(t, "canceled", c.Encode(context.Canceled, nil).Data.Code)
	assert.Equal(t, "deadline", c.Encode(context.DeadlineExceeded, nil).Data.Code)

	// A real CheckError: its first failing step's error stays on the server.
	var orig *core.CheckError
	require.ErrorAs(t, newService(t).TestAccount(context.Background(), core.AccountInput{Email: "a@b.example"}), &orig)
	require.NotNil(t, orig.Unwrap())
	_, _, got := wire(t, c, fmt.Errorf("x: %w", orig), nil)
	var ce *core.CheckError
	require.ErrorAs(t, got, &ce)
	assert.Equal(t, orig.Report, ce.Report)
	assert.Nil(t, ce.Unwrap())
	assert.Equal(t, orig.Error(), ce.Error())

	check := core.SendCheck{DraftID: 7, Revision: 3, Plugins: []string{"p@h@1"}, Warnings: []core.SendWarning{{Plugin: "p", Code: core.WarningPlugin, Message: "m"}}, Digest: "d1"}
	_, _, got = wire(t, c, &core.SendWarningsError{Check: check}, nil)
	var sw *core.SendWarningsError
	require.ErrorAs(t, got, &sw)
	assert.Equal(t, check, sw.Check)

	_, _, got = wire(t, c, &core.SendBlockedError{Plugin: "p", Message: "no"}, nil)
	var sb *core.SendBlockedError
	require.ErrorAs(t, got, &sb)
	assert.Equal(t, core.SendBlockedError{Plugin: "p", Message: "no"}, *sb)

	_, _, got = wire(t, c, &core.ErrNoRoleFolder{Role: "junk"}, nil)
	var nf *core.ErrNoRoleFolder
	require.ErrorAs(t, got, &nf)
	assert.Equal(t, "junk", nf.Role)

	_, _, got = wire(t, c, &core.EgressApprovalRequired{Plugin: "p", Hosts: []string{"a.example", "b.example"}}, nil)
	var ea *core.EgressApprovalRequired
	require.ErrorAs(t, got, &ea)
	assert.Equal(t, core.EgressApprovalRequired{Plugin: "p", Hosts: []string{"a.example", "b.example"}}, *ea)

	for _, code := range []ai.Code{ai.CodeCanceled, ai.CodeRateLimited} {
		_, _, got = wire(t, c, fmt.Errorf("run: %w", &ai.Error{Code: code, Msg: "stopped"}), nil)
		var ae *ai.Error
		require.ErrorAs(t, got, &ae, code)
		assert.Equal(t, ai.Error{Code: code, Msg: "stopped"}, *ae)
		assert.Equal(t, code == ai.CodeCanceled, errors.Is(got, context.Canceled))
	}
}

func TestUnknownErrorIsGeneric(t *testing.T) {
	c := rpcbind.NewCodec()
	we, raw, got := wire(t, c, fmt.Errorf("sync: %w", errors.New("Subject: Quarterly layoffs, From: ceo@corp.example")), nil)
	assert.Equal(t, "internal error", we.Message)
	assert.Equal(t, "internal", we.Data.Code)
	assert.NotContains(t, raw, "layoffs")
	var re *rpc.RemoteError
	require.ErrorAs(t, got, &re)
	assert.Equal(t, "internal error", re.Message)
}

func TestErrorsCarryNoSecrets(t *testing.T) {
	svc := newService(t)
	const secret = "sk-live-0123456789abcdef"
	_, err := svc.AddModelService(context.Background(), core.ModelServiceInput{Name: "m", Kind: "openai", BaseURL: "https://example.com/v1", APIKey: secret, Models: []string{"x"}})
	require.NoError(t, err)
	require.Contains(t, svc.Redact("k="+secret), "[redacted]")

	c := rpcbind.NewCodec()
	for _, e := range []error{
		&core.SendWarningsError{Check: core.SendCheck{Plugins: []string{secret}, Warnings: []core.SendWarning{{Plugin: "p", Code: core.WarningPlugin, Message: "your key is " + secret}}, Digest: "d"}},
		&core.SendBlockedError{Plugin: "p", Message: "leaked " + secret},
		&core.EgressApprovalRequired{Plugin: secret, Hosts: []string{secret + ".example"}},
		&ai.Error{Code: ai.CodeUnauthorized, Msg: "bad key " + secret},
		&core.CheckError{Report: core.CheckReport{Steps: []core.CheckStep{{Name: "imap", Detail: secret}}}},
	} {
		_, raw, _ := wire(t, c, e, svc.Redact)
		assert.NotContains(t, raw, secret, "%T", e)
		assert.Contains(t, raw, "[redacted]", "%T", e)
	}
}

// Every exported error variable of package core is a row of the table with a
// code, so TestErrorRoundTrip proves it is registered.
func TestAllCoreErrorsRegistered(t *testing.T) {
	files, err := filepath.Glob("../core/*.go")
	require.NoError(t, err)
	var names []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		require.NoError(t, err)
		for _, d := range af.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.VAR {
				continue
			}
			for _, s := range g.Specs {
				for _, n := range s.(*ast.ValueSpec).Names {
					if n.IsExported() && strings.HasPrefix(n.Name, "Err") {
						names = append(names, n.Name)
					}
				}
			}
		}
	}
	require.NotEmpty(t, names)
	src, err := os.ReadFile("bind.go")
	require.NoError(t, err)
	for _, n := range names {
		assert.Regexp(t, `\{Code: "\w+", Err: core\.`+n+`[,}]`, string(src), "core.%s is not in the table", n)
	}
	t.Logf("%d core sentinels", len(names))
}

// One row per error and per code, and every key a row names has a message.
func TestErrorTable(t *testing.T) {
	codes, errs := map[string]bool{}, map[error]bool{}
	for _, e := range rpcbind.All() {
		assert.False(t, errs[e.Err], "%v twice", e.Err)
		errs[e.Err] = true
		if e.Code != "" {
			assert.False(t, codes[e.Code], "%s twice", e.Code)
			codes[e.Code] = true
		} else {
			assert.NotEmpty(t, e.Key, "%v: a row without a code needs a key", e.Err)
		}
		if e.Key != "" {
			assert.NotEqual(t, e.Key, i18n.T(e.Key), "%v: no message", e.Err)
		}
	}
	assert.Equal(t, "error.stale_draft", rpcbind.Key(fmt.Errorf("save: %w", core.ErrStaleDraft)), "error.<code> by default")
	assert.Equal(t, "error.keychain", rpcbind.Key(core.ErrKeychainUnavailable))
	assert.Equal(t, "error.plugin_timeout", rpcbind.Key(plugins.ErrTimeout))
	assert.Equal(t, "", rpcbind.Key(errors.New("boom")))
}

func newService(t *testing.T) *core.Service {
	t.Helper()
	keyring.MockInit()
	svc, err := core.New(context.Background(), core.Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { svc.Close() })
	return svc
}

// fullSurface is testdata/full_methods.txt: the methods full may call.
func fullSurface(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "full_methods.txt"))
	require.NoError(t, err)
	var out []string
	for line := range strings.Lines(string(b)) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out
}

// A new exported *core.Service method reaches full by default; this makes
// that a reviewed line in testdata/full_methods.txt (or an entry in hidden).
func TestFullSurfacePinned(t *testing.T) {
	_, err := rpc.NewDispatcher(newService(t), rpcbind.Expose)
	require.NoError(t, err)
	var exposed []string
	for m := range reflect.TypeFor[*core.Service]().Methods() {
		if rpcbind.Expose(m.Name) {
			exposed = append(exposed, m.Name)
		}
	}
	assert.Equal(t, fullSurface(t), exposed, "update rpcbind/testdata/full_methods.txt, or hide the method in bind.go")
	for _, m := range []string{"Close", "Redact", "SetPluginNetForTest", "SenderAvatar", "ModelServiceAvatar", "InstallPluginFromRegistryWithProgress"} {
		assert.False(t, rpcbind.Expose(m), m)
	}
}

// uiSurface is testdata/ui_methods.txt: the methods only ui may call.
func uiSurface(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "ui_methods.txt"))
	require.NoError(t, err)
	var out []string
	for line := range strings.Lines(string(b)) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out
}

func TestUISurfacePinned(t *testing.T) {
	_, err := rpc.NewDispatcher(newService(t), rpcbind.ExposeUI)
	require.NoError(t, err)
	full := fullSurface(t)
	uiOnly := uiSurface(t)
	assert.NotEmpty(t, full)
	for _, m := range uiOnly {
		assert.False(t, slices.Contains(full, m), "%s is in both full and ui_methods.txt", m)
	}
	wantAll := slices.Concat(full, uiOnly)
	slices.Sort(wantAll)

	var gotAll, gotUIOnly []string
	for m := range reflect.TypeFor[*core.Service]().Methods() {
		if rpcbind.ExposeUI(m.Name) {
			gotAll = append(gotAll, m.Name)
			if !rpcbind.Expose(m.Name) {
				gotUIOnly = append(gotUIOnly, m.Name)
			}
		}
	}
	assert.Equal(t, uiOnly, gotUIOnly, "update rpcbind/testdata/ui_methods.txt")
	assert.Equal(t, wantAll, gotAll)

	for _, m := range []string{
		"Close", "Publish", "Redact", "Proxy", "FollowConversation",
		"UIConnected", "UIForeground", "IsComposeOpen",
		"InlineImages", "FetchAttachments",
		"InstallPluginFromRegistryWithProgress", "PrepareModelWithProgress", "DownloadRecognitionModel",
		"SetPluginNetForTest",
	} {
		assert.False(t, rpcbind.ExposeUI(m), "%s must stay off the wire", m)
	}
}

// Wire codes are API: renaming one must break this test.
func TestWireCodesPinned(t *testing.T) {
	c := rpcbind.NewCodec()
	pinned := map[string]error{
		"plugin_exited": plugins.ErrNativeExited, "plugin_timeout": plugins.ErrTimeout, "plugin_abi": plugins.ErrNativeABI,
		"redirect_port_busy": auth.ErrRedirectPortBusy,
		"use_assist":         core.ErrUseAssist, "stale_approval": core.ErrStaleApproval, "too_large": core.ErrTooLarge, "link_ref": core.ErrLinkRef, "placeholder": core.ErrPlaceholder,
		"mask_kind": core.ErrMaskKind, "mask_reserved_kind": core.ErrMaskReservedKind, "mask_empty_match": core.ErrMaskEmptyMatch, "mask_too_many_rules": core.ErrMaskTooManyRules, "mask_too_many_allow": core.ErrMaskTooManyAllow,
		"not_on_server_yet": core.ErrNotOnServerYet, "stale_draft": core.ErrStaleDraft, "not_program_draft": core.ErrNotProgramDraft, "not_server_draft": core.ErrNotServerDraft, "run_active": core.ErrRunActive, "security_scan_busy": core.ErrSecurityScanBusy, "security_scan_disabled": core.ErrSecurityScanDisabled, "not_synced": core.ErrNotSynced,
		"compacting": core.ErrCompacting, "nothing_to_compact": core.ErrNothingToCompact, "draft_gone": core.ErrDraftGone,
		"keychain_unavailable": core.ErrKeychainUnavailable, "wrong_account": core.ErrWrongAccount, "graph_consent": core.ErrGraphConsent,
		"account_not_found": core.ErrAccountNotFound, "account_exists": core.ErrAccountExists, "account_parent": core.ErrAccountParent, "bad_account_export": core.ErrBadAccountExport, "unsupported_export_version": core.ErrUnsupportedExportVersion, "address_book_not_found": core.ErrAddressBookNotFound, "no_address_books": core.ErrNoAddressBooks, "local_archive": core.ErrLocalArchive, "not_local_archive": core.ErrNotLocalArchive, "receive_only": core.ErrReceiveOnly, "jmap_off": core.ErrJMAPOff, "ews_off": core.ErrEWSOff, "role_folder": core.ErrRoleFolder, "folder_not_empty": core.ErrFolderNotEmpty,
		"folder_name_empty": core.ErrFolderNameEmpty, "folder_exists": core.ErrFolderExists,
		"provider_mismatch": core.ErrProviderMismatch, "needs_grant": core.ErrNeedsGrant,
		"plugin_not_found": core.ErrPluginNotFound, "mcp_not_found": core.ErrMCPNotFound,
		"mcp_managed": core.ErrMCPManaged, "model_service_managed": core.ErrModelServiceManaged,
		"registry_off": core.ErrRegistryOff, "registry_signature": core.ErrRegistrySignature,
		"translator_unavailable": core.ErrTranslatorUnavailable, "model_unavailable": core.ErrModelUnavailable,
		"system_language_not_installed": core.ErrSystemLanguageNotInstalled, "system_language_unsupported": core.ErrSystemLanguageUnsupported,
		"registry_stale": core.ErrRegistryStale, "registry_mismatch": core.ErrRegistryMismatch,
		"recognition_model_missing": core.ErrRecognitionModelMissing, "recognition_model_mismatch": core.ErrRecognitionModelMismatch,
		"ai_not_configured": core.ErrAINotConfigured, "model_service_not_found": core.ErrModelServiceNotFound,
		"model_not_found": core.ErrModelNotFound, "model_auth": core.ErrModelAuth,
		"model_login": core.ErrModelLogin, "model_reauth": core.ErrModelReauth, "label_exists": core.ErrLabelExists,
		"base_url_invalid": core.ErrBaseURLInvalid, "base_url_scheme": core.ErrBaseURLScheme,
		"no_model_list": ai.ErrNoModelList, "model_forbidden": ai.ErrModelForbidden, "key_needs_confirm": core.ErrKeyNeedsConfirm,
		"unknown_flow": core.ErrUnknownFlow, "invalid_state": core.ErrInvalidState,
		"skill_disabled": core.ErrSkillDisabled, "skill_not_found": core.ErrSkillNotFound, "closed": core.ErrClosed,
		"signature_image": core.ErrSignatureImage, "signature_image_count": core.ErrSignatureImageCount, "inline_image": core.ErrInlineImage,
		"signature_not_found": core.ErrSignatureNotFound, "signature_name": core.ErrSignatureName,
		"identity_not_found": core.ErrIdentityNotFound, "identity_exists": core.ErrIdentityExists, "identity_invalid": core.ErrIdentityInvalid,
		"simplelogin_off": core.ErrSimpleLoginOff, "simplelogin_auth": core.ErrSimpleLoginAuth, "simplelogin_base_url": core.ErrSimpleLoginBaseURL,
		"simplelogin_alias_not_found": core.ErrSimpleLoginAliasNotFound, "simplelogin_mailbox": core.ErrSimpleLoginMailbox,
		"simplelogin_recipient": core.ErrSimpleLoginRecipient,
		"apple_relay_account":   core.ErrAppleRelayAccount, "apple_relay_recipient": core.ErrAppleRelayRecipient,
		"secret_not_found": core.ErrSecretNotFound,
		"invalid_rule":     core.ErrInvalidRule,
		"invalid_view":     core.ErrInvalidView,
		"deadline_invalid": core.ErrDeadlineInvalid, "deadline_message": core.ErrDeadlineMessage, "deadline_not_waiting": core.ErrDeadlineNotWaiting,
		"deadline_quote": core.ErrDeadlineQuote, "deadline_outranked": core.ErrDeadlineOutranked,
		"recipient_unconfirmed": core.ErrRecipientUnconfirmed,
		"account_icon":          core.ErrAccountIcon,
		"not_grantable":         core.ErrNotGrantable,
		"needs_answer":          core.ErrNeedsAnswer,
		"canceled":              context.Canceled, "deadline": context.DeadlineExceeded,
		"mcp_send_off": core.ErrMCPSendOff, "mcp_send_no_ui": core.ErrMCPSendNoUI, "mcp_send_composing": core.ErrMCPSendComposing, "mcp_send_busy": core.ErrMCPSendBusy, "no_ui": core.ErrNoUI, "no_window": core.ErrNoWindow,
		"message_too_large": rpc.ErrTooLarge,
		"no_outbox_draft":   core.ErrNoOutboxDraft,
		"no_unsubscribe":    core.ErrNoUnsubscribe, "unsubscribe_web": core.ErrUnsubscribeWeb, "unsubscribing": core.ErrUnsubscribing, "purge_too_late": core.ErrPurgeTooLate,
		"ai_delete_off": core.ErrAIDeleteOff, "cleanup_not_found": core.ErrCleanupNotFound, "cleanup_expired": core.ErrCleanupExpired, "cleanup_needs_user": core.ErrCleanupNeedsUser,
		"gpg_not_found": core.ErrGPGNotFound, "openpgp_no_key": core.ErrOpenPGPNoKey, "openpgp_downgrade": core.ErrOpenPGPDowngrade,
		"auth_failed": backend.ErrAuthFailed, "oauth_not_configured": auth.ErrOAuthNotConfigured,
		"flow_expired": auth.ErrFlowExpired, "invalid_grant": auth.ErrInvalidGrant, "access_denied": auth.ErrAccessDenied,
		"scope_missing":            auth.ErrScopeMissing,
		"check_failed":             &core.CheckError{},
		"send_warnings":            &core.SendWarningsError{},
		"send_blocked":             &core.SendBlockedError{},
		"egress_approval_required": &core.EgressApprovalRequired{},
		"ai_error":                 &ai.Error{Code: ai.CodeCanceled},
		"no_role_folder":           &core.ErrNoRoleFolder{Role: "junk"},
		"model_error":              &core.ModelError{Code: "model_not_ready"},
		"openpgp_failed":           &core.OpenPGPError{Op: "signing", Message: "Operation cancelled"},
		"openpgp_keys_missing":     &core.OpenPGPKeysMissingError{Addresses: []string{"carol@example.com"}},
		"simplelogin_error":        &core.SimpleLoginError{Status: 403, Message: "Please upgrade to create a reverse-alias"},
	}
	assert.Len(t, pinned, len(sentinels())+10, "every registration is pinned")
	for code, err := range pinned {
		we := c.Encode(err, nil)
		assert.Equal(t, rpc.CodeApp, we.Code, code)
		assert.Equal(t, code, we.Data.Code)
	}
}

// Malformed detail for any registered type is a protocol error, never a zero
// or partial business error.
func TestBadErrorData(t *testing.T) {
	c := rpcbind.NewCodec()
	for _, code := range []string{"check_failed", "send_warnings", "send_blocked", "egress_approval_required", "ai_error", "no_role_folder", "model_error", "openpgp_failed", "openpgp_keys_missing"} {
		for name, detail := range map[string]string{"missing": ``, "wrong type": `{"Plugin":1,"Steps":1,"Code":1}`, "partial": `{}`} {
			got := c.Decode(&rpc.WireError{Code: rpc.CodeApp, Message: "m", Data: &rpc.WireErrorData{Code: code, Detail: json.RawMessage(detail)}})
			assert.ErrorIs(t, got, rpc.ErrBadErrorData, "%s %s", code, name)
		}
	}
}
