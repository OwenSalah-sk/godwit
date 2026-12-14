package app

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/live"
)

func starredMailPair(test *testing.T) (*harness, []core.Account) {
	test.Helper()
	tester, accounts := mailHarness(test, []coretest.Option{coretest.WithoutAutoSync()}, "alice@example.com", "carol@example.com")
	base := tester.clock.Now()
	for index, subject := range []string{"Flight", "Hotel"} {
		account := accounts[index]
		raw := coretest.Msg("travel@example.com", account.Email, subject, "Booking", at(base, index+1))
		if _, err := tester.env.IMAP(account.ID).User.Append("INBOX", bytes.NewReader(raw), &imap.AppendOptions{Flags: []imap.Flag{imap.FlagFlagged, imap.FlagSeen}}); err != nil {
			test.Fatal(err)
		}
		tester.syncNow(account)
	}
	tester.waitMail("two starred threads", func() bool {
		rows := tester.items()
		return len(rows) == 2 && rows[0].Subject == "Flight" && rows[1].Subject == "Hotel" && rows[0].Flagged == 1 && rows[1].Flagged == 1
	})
	return tester, accounts
}

func (tester *harness) waitMailWrites() {
	tester.t.Helper()
	idle := false
	tester.app.writes.Idle(func() { idle = true })
	tester.until("mail write callbacks", func() bool { return idle })
}

func (tester *harness) checkMailSelected(subject string, want bool) {
	tester.t.Helper()
	tester.tt.Frame()
	for _, row := range tester.tt.AccessAll() {
		if row.Role == ui.RoleListItem && strings.Contains(row.Name, subject) {
			if row.Selected != want {
				tester.t.Errorf("%s selected = %t, want %t", subject, row.Selected, want)
			}
			return
		}
	}
	tester.t.Fatalf("%s missing from list", subject)
}

func TestArchiveKeepsNewSelection(test *testing.T) {
	for _, source := range []string{"inbox", "starred", "saved"} {
		for _, timing := range []string{"before_select_all", "after_select_all"} {
			test.Run(source+"/"+timing, func(test *testing.T) {
				tester, accounts := starredMailPair(test)
				page := tester.app.mail
				switch source {
				case "saved":
					_, err := tester.env.Svc.SaveView(test.Context(), core.SavedView{Name: "Trips", Icon: "team", Doc: core.SavedViewDoc{
						Match: core.MatchAll, Conditions: []core.RuleCondition{{Field: core.FieldFrom, Op: core.OpContains, Value: "travel"}},
					}})
					if err != nil {
						test.Fatal(err)
					}
					tester.savedViewNamed("Trips")
					tester.click("Trips")
				default:
					tester.click(i18n.T("mail.unified." + source))
				}
				tester.waitMail("source list", func() bool { return len(page.shown()) == 2 })
				rows := slices.Clone(page.shown())
				tester.click("Flight")
				var pending gate
				pending.close()
				defer pending.open()
				tester.app.writes.Chain("mail:expand", pending.wait, nil)
				tester.tt.Key(0, ui.KeyE)
				if source == "inbox" {
					tester.click(i18n.T("mail.unified.starred"))
					tester.waitMail("both still starred", func() bool { return page.view.Unified == "starred" && len(page.shown()) == 2 })
				}
				tester.click("Hotel")
				if timing == "before_select_all" {
					pending.open()
					tester.waitMailWrites()
				}
				tester.tt.Key(ui.Cmd, ui.KeyA)
				tester.checkMailSelected("Flight", true)
				tester.checkMailSelected("Hotel", true)
				pending.open()
				tester.waitMailWrites()
				tester.checkMailSelected("Flight", true)
				tester.checkMailSelected("Hotel", true)
				tester.tt.Key(0, ui.KeyS)
				tester.waitMailWrites()
				for index, row := range rows {
					message := tester.messages(row.ID)[0]
					if archived := message.FolderID == tester.folderOf(accounts[index], "archive").ID; archived != (row.Subject == "Flight") {
						test.Errorf("%s archived = %t, want only Flight archived", row.Subject, archived)
					}
					if slices.Contains(message.Flags, `\Flagged`) {
						test.Errorf("S left %s starred", row.Subject)
					}
				}
			})
		}
	}
}

func TestArchiveFailureDoesNotReselect(test *testing.T) {
	tester, accounts := starredMailPair(test)
	page := tester.app.mail
	hotel := tester.items()[1]
	hotelID := tester.messages(hotel.ID)[0].ID
	exec := page.exec
	page.exec = func(ctx context.Context, op string, ids []int64, from, folder int64) (core.ArchiveUndo, error) {
		if op == "archive" && slices.Contains(ids, hotelID) {
			return core.ArchiveUndo{}, fmt.Errorf("archive failed")
		}
		return exec(ctx, op, ids, from, folder)
	}
	tester.click("Hotel")
	tester.tt.Key(ui.Cmd, ui.KeyA)
	tester.tt.Key(0, ui.KeyE)
	if len(page.shown()) != 0 {
		test.Fatal("both rows should be hidden during archive")
	}
	tester.waitMailWrites()
	tester.hoverOn(i18n.T("compose.undo"))
	tester.see(i18n.Tf("mail.failed", 1))
	tester.waitMail("only Hotel restored", func() bool {
		return len(tester.items()) == 1 && tester.items()[0].ID == hotel.ID
	})
	tester.checkMailSelected("Hotel", false)
	tester.tt.Key(0, ui.KeyS)
	tester.waitMailWrites()
	if !slices.Contains(tester.messages(hotel.ID)[0].Flags, `\Flagged`) {
		test.Fatal("S unstarred Hotel despite no selection")
	}
	if tester.countIn(tester.folderOf(accounts[0], "archive")) != 1 {
		test.Fatal("Flight should be archived")
	}
}

type failingArchiveLabels struct {
	Service
	err error
}

func (svc failingArchiveLabels) MessageLabels(ctx context.Context, ids []int64) (map[int64][]core.AppliedLabel, error) {
	if len(ids) != 0 {
		return nil, svc.err
	}
	return svc.Service.MessageLabels(ctx, ids)
}

func TestLabelViewArchiveLookupFailure(test *testing.T) {
	failure := fmt.Errorf("label lookup failed")
	tester, _, accounts := bootHarness(test, func(svc *bootSvc) {
		svc.Service = failingArchiveLabels{Service: svc.Service, err: failure}
	}, "alice@example.com")
	tester.until("inbox thread", func() bool { return len(tester.items()) == 1 && tester.items()[0].Thread })
	message := tester.messages(tester.items()[0].ID)[0]
	tester.autoLabel(message.ID, "otp")
	tester.navigate(Route{Page: PageMail, View: core.View{LabelID: tester.labelID("otp")}})
	tester.waitMail("labeled thread", func() bool { return len(tester.items()) == 1 })
	tester.click(message.Subject)
	tester.tt.Key(0, ui.KeyE)
	tester.waitMailWrites()
	tester.checkMailSelected(message.Subject, false)
	tester.see(humanize(failure))
	if tester.countIn(tester.folderOf(accounts[0], "inbox")) != 1 {
		test.Error("mail left the inbox despite label lookup failure")
	}
}

func TestStarredArchiveReader(test *testing.T) {
	for _, action := range []string{"key", "button", "menu", "drag"} {
		test.Run(action, func(test *testing.T) {
			tester, accounts := starredMailPair(test)
			tester.click(i18n.T("mail.unified.starred"))
			tester.waitMail("starred list", func() bool { return len(tester.items()) == 2 })
			flight, hotel := tester.items()[0], tester.items()[1]
			target := tester.findSidebar(i18n.T("mail.folder.archive")).Center()
			tester.click("Flight")
			tester.until("Flight open", func() bool {
				return tester.app.route.ThreadID == flight.ID && tester.app.mail.reader.loaded
			})
			switch action {
			case "key":
				tester.tt.Key(0, ui.KeyE)
			case "button":
				tester.app.sidebarHidden = true
				live.Bump()
				tester.click(i18n.T("mail.action.archive"))
			case "menu":
				if err := tester.tt.RightClick("Flight"); err != nil {
					test.Fatal(err)
				}
				if err := tester.tt.ChooseMenuItem(i18n.T("mail.action.archive")); err != nil {
					test.Fatal(err)
				}
			case "drag":
				tester.startDragMail("Flight")
				tester.tt.MoveTo(target)
				tester.tt.Frame()
				tester.tt.Release(target)
				tester.tt.Frame()
			}
			tester.waitMailWrites()
			if tester.countIn(tester.folderOf(accounts[0], "archive")) != 1 {
				test.Fatalf("expected Flight archived, target %v", target)
			}
			want := hotel
			if action == "drag" {
				want = flight
			}
			if got := tester.app.route.ThreadID; got != want.ID {
				test.Errorf("reader shows thread %d, want %s", got, want.Subject)
			}
			tester.checkMailSelected("Flight", action == "drag")
			tester.checkMailSelected("Hotel", action != "drag")
		})
	}
}
