package core

import (
	"fmt"
	"testing"

	"github.com/godwit-email/godwit/core/simplelogin/simplelogintest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mailboxForward(id, alias, subject string, headers ...string) string {
	headers = append(headers, "X-SimpleLogin-Type: Forward", "X-SimpleLogin-Envelope-To: "+alias)
	return eml(id, slForward, alias, subject, day, "forward", headers...)
}

func TestMailboxOverlappingAliases(t *testing.T) {
	for _, source := range []string{"SimpleLogin", "AppleRelay"} {
		t.Run(source, func(t *testing.T) {
			env, server, _ := simpleLoginEnv(t)
			first, second := "shop.cat@sl.example", "work@sl.example"
			forward, view := mailboxForward, SimpleLoginView
			if source == "AppleRelay" {
				first, second = arAlias, "work@icloud.com"
				view = AppleRelayView
				forward = func(id, alias, subject string, headers ...string) string {
					return arSigned + eml(id, arFrom, alias, subject, day, "forward", headers...)
				}
			} else {
				server.AddAlias(second, "Work", "alice@example.com")
				env.enableSimpleLogin(t, server)
			}
			env.put(t, "INBOX", forward("first@x", first, "Order"))
			env.put(t, "INBOX", forward("second@x", second, "Re: Order", "In-Reply-To: <first@x>", "References: <first@x>"))
			env.sync(t)
			account := env.acc.ID
			shared := env.threadOf(t, "first@x")
			require.Equal(t, shared, env.threadOf(t, "second@x"))
			check := func(total, firstUnread, secondUnread int) {
				t.Helper()
				if source == "AppleRelay" {
					boxes, err := env.s.AppleRelayMailboxes(bg)
					require.NoError(t, err)
					assert.Equal(t, []AppleRelayBox{
						{AccountID: account, Unread: total},
						{AccountID: account, Alias: first, Unread: firstUnread},
						{AccountID: account, Alias: second, Unread: secondUnread},
					}, boxes)
				} else {
					boxes, err := env.s.SimpleLoginMailboxes(bg)
					require.NoError(t, err)
					assert.Equal(t, []SimpleLoginBox{
						{AccountID: account, Unread: total},
						{AccountID: account, Alias: first, Name: "Shop", Unread: firstUnread},
						{AccountID: account, Alias: second, Name: "Work", Unread: secondUnread},
					}, boxes)
				}
				for alias, want := range map[string]int{"": total, first: firstUnread, second: secondUnread} {
					page, err := env.s.ListThreads(bg, view(account, alias), "", 10)
					require.NoError(t, err)
					assert.Contains(t, threadIDs(t, page), shared)
					unread := 0
					for _, thread := range page.Items {
						unread += thread.Unread
					}
					assert.Equal(t, want, unread, alias)
				}
			}
			check(2, 2, 2)
			firstID := []int64{env.idOf(t, "first@x")}
			require.NoError(t, env.s.SetFlags(bg, firstID, []string{`\Seen`}, nil))
			check(1, 1, 1)
			require.NoError(t, env.s.SetFlags(bg, firstID, nil, []string{`\Seen`}))
			env.put(t, "INBOX", forward("separate@x", second, "Separate"))
			env.sync(t)
			check(3, 2, 3)
			marked, err := env.s.MarkAllAsRead(bg, view(account, first))
			require.NoError(t, err)
			assert.Equal(t, 2, marked)
			check(1, 0, 1)
			env.sync(t)
			assert.Equal(t, []string{`first@x \Seen`, `second@x \Seen`, "separate@x"}, env.onServer(t, "INBOX"))
			other := env.second(t)
			other.put(t, "INBOX", forward("separate@x", second, "Separate"))
			other.put(t, "INBOX", forward("reply@x", first, "Re: Separate", "In-Reply-To: <separate@x>"))
			other.sync(t)
			if source == "AppleRelay" {
				boxes, err := env.s.AppleRelayMailboxes(bg)
				require.NoError(t, err)
				require.Len(t, boxes, 6)
				assert.Equal(t, []AppleRelayBox{
					{AccountID: other.acc.ID, Unread: 2},
					{AccountID: other.acc.ID, Alias: first, Unread: 2},
					{AccountID: other.acc.ID, Alias: second, Unread: 2},
				}, boxes[3:])
			} else {
				boxes, err := env.s.SimpleLoginMailboxes(bg)
				require.NoError(t, err)
				require.Len(t, boxes, 6)
				assert.Equal(t, []SimpleLoginBox{
					{AccountID: other.acc.ID, Unread: 2},
					{AccountID: other.acc.ID, Alias: first, Name: "Shop", Unread: 2},
					{AccountID: other.acc.ID, Alias: second, Name: "Work", Unread: 2},
				}, boxes[3:])
			}
			marked, err = env.s.MarkAllAsRead(bg, view(other.acc.ID, ""))
			require.NoError(t, err)
			assert.Equal(t, 2, marked)
			marked, err = env.s.MarkAllAsRead(bg, view(account, second))
			require.NoError(t, err)
			assert.Equal(t, 1, marked)
		})
	}
}

func TestMailboxReceivingAccountAndUnknownRelay(t *testing.T) {
	env, server, _ := simpleLoginEnv(t)
	env.enableSimpleLogin(t, server)
	other := env.second(t)
	env.put(t, "INBOX", arSigned+eml("unknown@x", arFrom, env.acc.Email, "Order", day, "first"))
	env.put(t, "INBOX", arSigned+eml("known@x", arFrom, arAlias, "Re: Order", day, "second", "In-Reply-To: <unknown@x>"))
	env.sync(t)
	other.put(t, "INBOX", arSigned+eml("alone@x", arFrom, other.acc.Email, "Other", day, "separate"))
	other.put(t, "INBOX", mailboxForward("shop@x", "shop.cat@sl.example", "Shop"))
	other.sync(t)
	require.NoError(t, env.s.SetFlags(bg, []int64{env.idOf(t, "known@x")}, []string{`\Seen`}, nil))

	relay, err := env.s.AppleRelayMailboxes(bg)
	require.NoError(t, err)
	assert.Equal(t, []AppleRelayBox{
		{AccountID: env.acc.ID, Unread: 1},
		{AccountID: env.acc.ID, Alias: arAlias, Unread: 1},
		{AccountID: other.acc.ID, Unread: 1},
	}, relay)
	forward, err := env.s.GetAppleRelayForward(bg, env.idOf(t, "unknown@x"))
	require.NoError(t, err)
	assert.True(t, forward.Verified)
	assert.Empty(t, forward.Alias)
	boxes, err := env.s.SimpleLoginMailboxes(bg)
	require.NoError(t, err)
	assert.Equal(t, []SimpleLoginBox{
		{AccountID: other.acc.ID, Unread: 1},
		{AccountID: other.acc.ID, Alias: "shop.cat@sl.example", Name: "Shop", Unread: 1},
	}, boxes)
	marked, err := env.s.MarkAllAsRead(bg, AppleRelayView(env.acc.ID, arAlias))
	require.NoError(t, err)
	assert.Equal(t, 1, marked)
	_, err = env.s.SetAppleRelayMailbox(bg, MailboxOnly)
	require.NoError(t, err)
	inbox := other.inboxView(t)
	folders, err := env.s.ListFolders(bg, other.acc.ID)
	require.NoError(t, err)
	for _, folder := range folders {
		if folder.ID == inbox.FolderID {
			assert.Equal(t, 1, folder.Unread)
			assert.Equal(t, 1, folder.MailboxUnread)
		}
	}
	marked, err = env.s.MarkAllAsRead(bg, inbox)
	require.NoError(t, err)
	assert.Equal(t, 1, marked)
	other.sync(t)
	assert.Equal(t, []string{"alone@x", `shop@x \Seen`}, other.onServer(t, "INBOX"))
	marked, err = env.s.MarkAllAsRead(bg, View{Unified: "inbox"})
	require.NoError(t, err)
	assert.Equal(t, 1, marked)
}

func TestMailboxKeepInInboxWins(t *testing.T) {
	env, server, _ := simpleLoginEnv(t)
	env.enableSimpleLogin(t, server)
	contact, err := env.s.AddIdentity(bg, env.acc.ID, IdentityInput{Email: "contact@example.org", Mailbox: MailboxOnly})
	require.NoError(t, err)
	env.put(t, "INBOX", eml("contact@x", "sender@example.org", contact.Email, "Order", day, "first"))
	env.put(t, "INBOX", mailboxForward("shop@x", "shop.cat@sl.example", "Re: Order", "In-Reply-To: <contact@x>"))
	env.put(t, "INBOX", arSigned+eml("relay@x", arFrom, arAlias, "Re: Order", day, "third", "In-Reply-To: <contact@x>"))
	env.put(t, "INBOX", eml("plain@x", "sender@example.org", env.acc.Email, "Re: Order", day, "fourth", "In-Reply-To: <contact@x>"))
	env.sync(t)
	require.NoError(t, env.s.SetFlags(bg, []int64{env.idOf(t, "contact@x"), env.idOf(t, "shop@x")}, []string{`\Seen`}, nil))
	inbox := env.inboxView(t)
	for _, test := range []struct {
		identity, simpleLogin, apple string
		keep                         bool
	}{
		{MailboxOnly, MailboxAlso, MailboxOff, true},
		{MailboxOnly, MailboxOff, MailboxAlso, true},
		{MailboxAlso, MailboxOnly, MailboxOnly, true},
		{MailboxOff, MailboxOnly, MailboxAlso, true},
		{MailboxOff, MailboxAlso, MailboxOnly, true},
		{MailboxOnly, MailboxOnly, MailboxOnly, false},
		{MailboxOff, MailboxOnly, MailboxOff, false},
		{MailboxOff, MailboxOff, MailboxOff, true},
	} {
		t.Run(test.identity+"-"+test.simpleLogin+"-"+test.apple, func(t *testing.T) {
			_, err := env.s.UpdateIdentity(bg, contact.ID, IdentityPatch{Mailbox: &test.identity})
			require.NoError(t, err)
			_, err = env.s.SetSimpleLoginMailbox(bg, test.simpleLogin)
			require.NoError(t, err)
			_, err = env.s.SetAppleRelayMailbox(bg, test.apple)
			require.NoError(t, err)
			visible := 0
			if test.keep {
				visible = 2
			}
			folders, err := env.s.ListFolders(bg, env.acc.ID)
			require.NoError(t, err)
			for _, folder := range folders {
				if folder.ID == inbox.FolderID {
					assert.Equal(t, visible, folder.Unread)
					assert.Equal(t, 2-visible, folder.MailboxUnread)
				}
			}
			for _, view := range []View{inbox, {Unified: "inbox"}} {
				shown := test.keep || view.Unified == "inbox"
				threads, err := env.s.ListThreads(bg, view, "", 10)
				require.NoError(t, err)
				messages, err := env.s.ListMessages(bg, view, "", 10)
				require.NoError(t, err)
				if shown {
					require.Len(t, threads.Items, 1)
					assert.Equal(t, 2, threads.Items[0].Unread)
					assert.Len(t, messages.Items, 4)
				} else {
					assert.Empty(t, threads.Items)
					assert.Empty(t, messages.Items)
				}
			}
			marked, err := env.s.MarkAllAsRead(bg, inbox)
			require.NoError(t, err)
			assert.Equal(t, visible, marked)
			marked, err = env.s.MarkAllAsRead(bg, View{Unified: "inbox"})
			require.NoError(t, err)
			assert.Equal(t, 2-visible, marked)
			require.NoError(t, env.s.SetFlags(bg, []int64{env.idOf(t, "relay@x"), env.idOf(t, "plain@x")}, nil, []string{`\Seen`}))
		})
	}
}

func TestMailboxUntrustedForwardsCannotKeepInInbox(t *testing.T) {
	env, server, _ := simpleLoginEnv(t)
	env.enableSimpleLogin(t, server)
	contact, err := env.s.AddIdentity(bg, env.acc.ID, IdentityInput{Email: "contact@example.org", Mailbox: MailboxOnly})
	require.NoError(t, err)
	auth := "Authentication-Results: mx.receiver.test; dmarc=fail header.from=" + simplelogintest.ReverseDomain + "\r\n" +
		"Received: from attacker.invalid by mx.receiver.test; Thu, 29 Oct 2026 00:00:00 +0000\r\n"
	env.put(t, "INBOX", eml("contact@x", "sender@example.org", contact.Email, "Order", day, "first"))
	env.put(t, "INBOX", auth+mailboxForward("failed@x", "shop.cat@sl.example", "Re: Order", "In-Reply-To: <contact@x>"))
	env.put(t, "INBOX", mailboxForward("unlisted@x", "other@sl.example", "Re: Order", "In-Reply-To: <contact@x>"))
	env.put(t, "INBOX", eml("domain@x", "someone@other.example", "shop.cat@sl.example", "Re: Order", day, "wrong domain",
		"In-Reply-To: <contact@x>", "X-SimpleLogin-Type: Forward", "X-SimpleLogin-Envelope-To: shop.cat@sl.example"))
	env.put(t, "INBOX", eml("unsigned@x", arFrom, arAlias, "Re: Order", day, "unsigned", "In-Reply-To: <contact@x>"))
	env.sync(t)
	boxes, err := env.s.SimpleLoginMailboxes(bg)
	require.NoError(t, err)
	assert.Empty(t, boxes)
	relay, err := env.s.AppleRelayMailboxes(bg)
	require.NoError(t, err)
	assert.Empty(t, relay)
	counts, err := env.s.MailboxUnread(bg)
	require.NoError(t, err)
	assert.Equal(t, 5, counts[contact.ID])
	marked, err := env.s.MarkAllAsRead(bg, env.inboxView(t))
	require.NoError(t, err)
	assert.Zero(t, marked)
}

func TestMailboxKeptByIdentity(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		address string
		extra   int
	}{
		{"quoted local part", `"a b"@example.org`, 0},
		{"many identities", "last@example.org", 130},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			env := newSendEnv(t, false)
			add := func(email, mode string) int64 {
				t.Helper()
				identity, err := env.s.AddIdentity(bg, env.acc.ID, IdentityInput{Email: email, Mailbox: mode})
				require.NoError(t, err)
				return identity.ID
			}
			add("hide@example.org", MailboxOnly)
			for index := range scenario.extra {
				add(fmt.Sprintf("keep%d@example.org", index), MailboxAlso)
			}
			keep := add(scenario.address, MailboxAlso)
			env.put(t, "INBOX", eml("overlap@x", "sender@example.org", "hide@example.org", "Order", day, "first", "Cc: "+scenario.address))
			env.sync(t)
			unread, err := env.s.MailboxUnread(bg)
			require.NoError(t, err)
			assert.Equal(t, 1, unread[keep])
			for _, view := range []View{env.inboxView(t), IdentityView(keep)} {
				threads, err := env.s.ListThreads(bg, view, "", 10)
				require.NoError(t, err)
				assert.Len(t, threads.Items, 1, view)
				messages, err := env.s.ListMessages(bg, view, "", 10)
				require.NoError(t, err)
				assert.Len(t, messages.Items, 1, view)
			}
			marked, err := env.s.MarkAllAsRead(bg, IdentityView(keep))
			require.NoError(t, err)
			assert.Equal(t, 1, marked)
		})
	}
}

func TestMailboxCountsManyAliases(t *testing.T) {
	service := newLabelService(t, "", "en")
	require.NoError(t, service.exec(bg, simpleLoginRowStmt(simpleLoginRow{Enabled: true})))
	for _, query := range []string{
		`WITH RECURSIVE ids(id) AS (SELECT 1 UNION ALL SELECT id + 1 FROM ids WHERE id < 512)
			INSERT INTO simplelogin_aliases(id, email, reverse_domain) SELECT id, id || '@sl.example', 'reverse.example' FROM ids`,
		`INSERT INTO threads(id, account_id) VALUES (1, 1)`,
		`INSERT INTO messages(id, account_id, thread_id, flags)
			SELECT id, 1, 1, CASE WHEN id = 1 THEN '' ELSE '\Seen' END FROM simplelogin_aliases`,
		`INSERT INTO simplelogin_mail(message_id, alias, reverse_alias) SELECT id, email, 'sender@reverse.example' FROM simplelogin_aliases`,
		`INSERT INTO messages(id, account_id, thread_id) VALUES (513, 1, 1), (514, 1, NULL), (515, 1, NULL)`,
		`INSERT INTO simplelogin_mail(message_id, alias, reverse_alias) VALUES
			(513, '1@sl.example', 'sender@reverse.example'), (514, '2@sl.example', 'sender@reverse.example')`,
		`INSERT INTO message_locations(message_id, folder_id, shown, entered_at) SELECT id, 1, 1, 0 FROM messages`,
	} {
		_, err := service.db.Execute(bg, query)
		require.NoError(t, err, query)
	}
	boxes, err := service.SimpleLoginMailboxes(bg)
	require.NoError(t, err)
	require.Len(t, boxes, 513)
	assert.Equal(t, SimpleLoginBox{AccountID: 1, Unread: 3}, boxes[0])
	for _, box := range boxes[1:] {
		want := 2
		if box.Alias == "2@sl.example" {
			want++
		}
		require.Equal(t, want, box.Unread, box.Alias)
	}
}

func TestMailboxOnlyVisibleInboxMailDecidesMembership(t *testing.T) {
	service := newLabelService(t, "", "en")
	require.NoError(t, service.exec(bg, simpleLoginRowStmt(simpleLoginRow{Enabled: true})))
	for _, query := range []string{
		`INSERT INTO identities(id, account_id, email, mailbox) VALUES (1, 1, 'hide@x', 'only'), (2, 1, 'keep@x', 'also')`,
		`INSERT INTO folders(id, account_id, name, role) VALUES (2, 1, 'Archive', 'archive')`,
		`INSERT INTO threads(id, account_id, last_date) VALUES (1, 1, 1)`,
		`INSERT INTO messages(id, account_id, thread_id, to_addrs, flags) VALUES
			(1, 1, 1, '["hide@x"]', ''), (2, 1, 1, '["keep@x"]', '\Seen'),
			(3, 1, 1, '["keep@x"]', ''), (4, 1, 1, '["keep@x"]', '\Seen')`,
		`INSERT INTO message_locations(message_id, folder_id, shown, entered_at) VALUES (1, 1, 1, 0), (2, 1, 1, 0), (3, 2, 1, 0), (4, 1, 0, 0)`,
		`INSERT INTO ops(account_id, message_id, kind, state) VALUES (1, 2, 'purge', 'pending')`,
		`INSERT INTO simplelogin_aliases(email, reverse_domain) VALUES ('shop@sl.example', 'reverse.example')`,
		`INSERT INTO simplelogin_mail(message_id, alias, reverse_alias) VALUES (2, 'shop@sl.example', 'sender@reverse.example')`,
		`INSERT INTO apple_relay_mail(message_id, relay, alias, verified) VALUES (2, 'sender', 'work@icloud.com', 1)`,
	} {
		_, err := service.db.Execute(bg, query)
		require.NoError(t, err, query)
	}
	for _, view := range []View{{FolderID: 1}, IdentityView(2), SimpleLoginView(1, ""), AppleRelayView(1, "")} {
		threads, err := service.ListThreads(bg, view, "", 10)
		require.NoError(t, err)
		assert.Empty(t, threads.Items, view)
		messages, err := service.ListMessages(bg, view, "", 10)
		require.NoError(t, err)
		assert.Empty(t, messages.Items, view)
		marked, err := service.MarkAllAsRead(bg, view)
		require.NoError(t, err)
		assert.Zero(t, marked, view)
	}
	unread, err := service.MailboxUnread(bg)
	require.NoError(t, err)
	assert.Equal(t, map[int64]int{1: 1, 2: 0}, unread)
	folders, err := service.ListFolders(bg, 1)
	require.NoError(t, err)
	require.Equal(t, int64(1), folders[0].ID)
	assert.Equal(t, 1, folders[0].MailboxUnread)
	_, err = service.db.Execute(bg, `UPDATE message_locations SET shown = 1 WHERE message_id = 4`)
	require.NoError(t, err)
	folders, err = service.ListFolders(bg, 1)
	require.NoError(t, err)
	assert.Equal(t, 1, folders[0].Unread)
	assert.Zero(t, folders[0].MailboxUnread)
	messages, err := service.ListMessages(bg, View{FolderID: 1}, "", 10)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{1, 4}, msgIDs(messages.Items))
}
