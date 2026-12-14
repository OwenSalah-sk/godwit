package app

import (
	"slices"
	"strconv"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/core/simplelogin/simplelogintest"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/stretchr/testify/require"
)

func TestSidebarOverlappingAliases(test *testing.T) {
	for _, source := range []string{"SimpleLogin", "AppleRelay"} {
		test.Run(source, func(test *testing.T) {
			tester, accounts := mailHarness(test, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com", "carol@example.com")
			recipient := accounts[1]
			view, label := core.SimpleLoginView, "mail.simplelogin.label"
			first, second := "shop@sl.example", "work@sl.example"
			from := "bob_at_example_org_x@" + simplelogintest.ReverseDomain
			if source == "AppleRelay" {
				view, label = core.AppleRelayView, "mail.applerelay.label"
				first, second = "shop@icloud.com", "work@icloud.com"
				from = "bob_at_example_org_k3v9q2xw7p_a1b2c3d4@privaterelay.appleid.com"
			} else {
				server := simplelogintest.Start(test, "sl-key-0123456789", accounts[0].Email)
				server.AddAlias(first, "", accounts[0].Email)
				server.AddAlias(second, "", accounts[0].Email)
				_, err := tester.env.Svc.SetSimpleLogin(test.Context(), core.SimpleLoginSetup{Enabled: true, BaseURL: server.URL, APIKey: server.Key})
				require.NoError(test, err)
			}
			put := func(alias, subject string, options ...coretest.MsgOption) {
				headers := "X-SimpleLogin-Type: Forward\r\nX-SimpleLogin-Envelope-To: " + alias + "\r\n"
				if source == "AppleRelay" {
					headers = "Authentication-Results: mx.receiver.test; dmarc=pass header.from=privaterelay.appleid.com\r\n"
				}
				tester.put(recipient, "INBOX", append([]byte(headers), coretest.Msg(from, alias, subject, "body", options...)...))
			}
			put(first, "Order", coretest.MessageID("order@x"))
			put(second, "Re: Order", coretest.InReplyTo("order@x"))
			put(second, "Separate")
			tester.syncNow(accounts[0])
			tester.syncNow(recipient)
			page := tester.app.mail
			whole := view(recipient.ID, "")
			tester.waitMail("the forwarding mailbox under its receiving account", func() bool {
				return slices.Contains(page.sideStops(), whole) && page.inboxUnread() == 3
			})
			require.NotContains(test, page.sideStops(), view(accounts[0].ID, ""))
			tester.click(i18n.Tf(label, recipient.Email))
			tester.waitMail("the two aliases and their conversations", func() bool {
				return tester.app.route.View == whole && len(tester.items()) == 2 && tester.tt.HasText("shop@") && tester.tt.HasText("work@")
			})
			check := func(total, shop, work int) {
				test.Helper()
				for alias, want := range map[string]int{"": total, first: shop, second: work} {
					got, found := page.viewUnread(view(recipient.ID, alias))
					require.True(test, found, alias)
					require.Equal(test, want, got, alias)
				}
				_, subtitle := page.Title()
				require.Equal(test, unreadSub(total), subtitle)
				texts := tester.tt.Texts()
				for name, want := range map[string]int{"shop@": shop, "work@": work} {
					index := slices.Index(texts, name)
					require.NotEqual(test, -1, index)
					require.Less(test, index+1, len(texts))
					badge, err := strconv.Atoi(texts[index+1])
					if want == 0 {
						require.Error(test, err, "no unread badge for %s", name)
					} else {
						require.NoError(test, err, name)
						require.Equal(test, want, badge, name)
					}
				}
			}
			check(3, 2, 3)
			require.NoError(test, tester.tt.RightClick(i18n.Tf("mail.mailbox.label", first)))
			require.NoError(test, tester.tt.ChooseMenuItem(i18n.T("mail.mark_all_read")))
			tester.waitMail("only the separate message unread", func() bool { return page.inboxUnread() == 1 })
			check(1, 0, 1)
		})
	}
}
