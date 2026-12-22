package core

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// toPreBackendSchema rewrites a synced database as the schema before protocol
// backends (ADR 0037) held it: what the migration upgrades.
var toPreBackendSchema = []string{
	`CREATE TABLE ml_old (
		message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
		folder_id INTEGER NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
		shown INTEGER NOT NULL, uidvalidity INTEGER, uid INTEGER, entered_at INTEGER NOT NULL, date INTEGER,
		PRIMARY KEY(message_id, folder_id), UNIQUE(folder_id, uid))`,
	`INSERT INTO ml_old SELECT message_id, folder_id, shown, CAST(substr(server_ref, 1, 10) AS INTEGER), CAST(substr(server_ref, 12) AS INTEGER),
		entered_at, date FROM message_locations`,
	`DROP TABLE message_locations`,
	`ALTER TABLE ml_old RENAME TO message_locations`,
	`CREATE INDEX message_locations_list ON message_locations(folder_id, shown, date DESC, message_id DESC)`,
	`ALTER TABLE folders ADD COLUMN uidvalidity INTEGER`,
	`ALTER TABLE folders ADD COLUMN last_uid INTEGER DEFAULT 0`,
	`UPDATE folders SET uidvalidity = CAST(substr(cursor, 1, 10) AS INTEGER), last_uid = CAST(substr(cursor, 12) AS INTEGER) WHERE cursor IS NOT NULL`,
	`DROP INDEX folders_server_ref`,
	`ALTER TABLE folders DROP COLUMN server_ref`,
	`ALTER TABLE folders DROP COLUMN cursor`,
	`DROP INDEX messages_server_id`,
	`ALTER TABLE messages RENAME COLUMN server_id TO gmail_msgid`,
	`CREATE INDEX messages_gmail ON messages(account_id, gmail_msgid) WHERE gmail_msgid IS NOT NULL`,
	`ALTER TABLE accounts ADD COLUMN imap_gmail INTEGER`,
	`UPDATE accounts SET imap_gmail = (json_extract(features, '$.Identity') = 'stable')`,
	`ALTER TABLE accounts RENAME COLUMN recv_host TO imap_host`,
	`ALTER TABLE accounts RENAME COLUMN recv_port TO imap_port`,
	`ALTER TABLE accounts RENAME COLUMN recv_security TO imap_security`,
	`ALTER TABLE accounts RENAME COLUMN recv_auth TO auth_type`,
	`ALTER TABLE accounts RENAME COLUMN send_host TO smtp_host`,
	`ALTER TABLE accounts RENAME COLUMN send_port TO smtp_port`,
	`ALTER TABLE accounts RENAME COLUMN send_security TO smtp_security`,
	`ALTER TABLE accounts DROP COLUMN recv_protocol`,
	`ALTER TABLE accounts DROP COLUMN send_protocol`,
	`ALTER TABLE accounts DROP COLUMN send_auth`,
	`ALTER TABLE accounts DROP COLUMN cursor`,
	`ALTER TABLE accounts DROP COLUMN features`,
	`ALTER TABLE accounts DROP COLUMN recv_path`,
	`DROP INDEX messages_account_date`,
	`ALTER TABLE ops DROP COLUMN refusals`,
	`DROP TABLE address_book_emails`,
	`DROP TABLE address_book_cards`,
	`DROP TABLE address_book_collections`,
	`DROP TABLE address_books`,
	`ALTER TABLE model_services DROP COLUMN managed_by`,
	`ALTER TABLE model_services DROP COLUMN managed_hash`,
	`ALTER TABLE model_services DROP COLUMN file_model`,
	`ALTER TABLE model_services DROP COLUMN model_info`,
	`ALTER TABLE mcp_servers DROP COLUMN managed_by`,
	`ALTER TABLE mcp_servers DROP COLUMN managed_hash`,
	`ALTER TABLE outbox DROP COLUMN send_at`,
	`ALTER TABLE drafts DROP COLUMN from_program`,
	`ALTER TABLE drafts DROP COLUMN scheduled_for`,
	`DROP TABLE thread_deadlines`,
	`ALTER TABLE archive_marks DROP COLUMN archived_at`,
	`ALTER TABLE archive_marks DROP COLUMN archived_version`,
	`DROP TABLE summary_checks`,
	`ALTER TABLE draft_attachments DROP COLUMN cid`,
	`DROP TABLE mcp_scope`,
	`DROP TABLE account_openpgp`,
	`ALTER TABLE drafts DROP COLUMN openpgp_sign`,
	`ALTER TABLE drafts DROP COLUMN openpgp_encrypt`,
	`ALTER TABLE accounts DROP COLUMN storage_analyzed_at`,
	`DROP TABLE cleanup_list_items`,
	`DROP TABLE cleanup_lists`,
	`DROP TABLE cleanup_items`,
	`DROP TABLE cleanup_batches`,
	`DROP TABLE server_drafts`,
	`ALTER TABLE accounts DROP COLUMN server_drafts`,
	`DROP INDEX messages_deleted`,
	`ALTER TABLE accounts DROP COLUMN compose_format`,
	`ALTER TABLE drafts DROP COLUMN format`,
	`ALTER TABLE messages DROP COLUMN sent_at`,
	`ALTER TABLE accounts DROP COLUMN parent_id`,
	`DROP INDEX ops_pending_flags`,
	`ALTER TABLE folders DROP COLUMN snapshot_needed`,
	`ALTER TABLE accounts DROP COLUMN imap_poll_minutes`,
	`DROP TABLE apple_relay_drafts`,
	`DROP TABLE apple_relay_mail`,
	`ALTER TABLE accounts DROP COLUMN send_username`,
	`DROP TABLE simplelogin_sent`,
	`DROP TABLE simplelogin_drafts`,
	`DROP TABLE simplelogin_mail`,
	`DROP TABLE simplelogin_contacts`,
	`DROP TABLE simplelogin_aliases`,
	`DROP TABLE simplelogin_mailboxes`,
	`ALTER TABLE drafts DROP COLUMN group_cc`,
	`ALTER TABLE drafts DROP COLUMN identity_id`,
	`DROP TABLE identities`,
	`DROP TABLE message_bodies_plain`,
	// Bodies back inline, the first migration's full-text triggers back.
	`DROP TRIGGER messages_body_move`,
	`DROP TRIGGER messages_body_move_au`,
	`UPDATE messages SET body_text = b.body_text, body_html = b.body_html FROM message_bodies b WHERE b.message_id = messages.id`,
	`DROP TRIGGER messages_bodies_ad`,
	`DROP TABLE message_bodies`,
	`DROP TRIGGER messages_ai`,
	`CREATE TRIGGER messages_ai AFTER INSERT ON messages BEGIN
		INSERT INTO messages_fts(rowid, subject, from_addr, body)
		VALUES (new.id, new.subject, new.from_addr, new.body_text);
	END`,
	`DROP TRIGGER messages_au`,
	`CREATE TRIGGER messages_au AFTER UPDATE OF subject, from_addr, body_text ON messages BEGIN
		UPDATE messages_fts SET subject = new.subject, from_addr = new.from_addr, body = new.body_text
		WHERE rowid = old.id;
	END`,
	`DELETE FROM meta WHERE key LIKE 'bodies%'`,
	`DROP INDEX messages_unseen`,
	`DROP INDEX messages_flagged`,
	`DROP INDEX threads_last_date`,
	`DROP INDEX messages_from`,
	`DROP INDEX messages_from_list`,
	`DROP INDEX signature_images_cid`,
	fmt.Sprintf("PRAGMA user_version = %d", slices.IndexFunc(store.Migrations, func(m []string) bool {
		return strings.Contains(strings.Join(m, "\n"), "ADD COLUMN server_ref")
	})),
}

// Upgrading a synced account to protocol backends re-imports nothing: its
// first round finds every message where it was, and only new mail arrives.
func TestBackendMigrationFirstSyncImportsNothingAgain(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts []testmail.Option
	}{{"imap", nil}, {"gmail", []testmail.Option{testmail.Gmail()}}} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSyncEnv(t, tc.opts...)
			gmail := len(tc.opts) > 0
			for _, id := range []string{"a", "b", "c"} {
				if gmail {
					e.im.AddGmail(msg(id), nil, "INBOX", testmail.GmailAllMail)
				} else {
					e.put(t, "INBOX", msg(id))
				}
			}
			e.sync(t)
			const all = "SELECT id, message_id FROM messages ORDER BY id"
			before := e.rows(t, all)
			require.Len(t, before, 3)
			locations := e.count(t, "SELECT count(*) FROM message_locations")
			received := e.count(t, "SELECT count(*) FROM events_log WHERE type = 'message.received'")
			require.NoError(t, e.s.Close())

			db, err := store.Open(bg, filepath.Join(e.dir, "godwit.db"))
			require.NoError(t, err)
			var stmts []sqlite.Statement
			for _, q := range toPreBackendSchema {
				stmts = append(stmts, sqlite.Statement{SQL: q})
			}
			_, err = db.Transaction(bg, stmts)
			require.NoError(t, err)
			require.NoError(t, db.Close())

			e.s, err = New(bg, Options{DataDir: e.dir, ImageClient: loopbackImageClient()})
			require.NoError(t, err)
			t.Cleanup(func() { e.s.Close() })
			e.sync(t)
			assert.Equal(t, before, e.rows(t, all), "the same messages, none imported again")
			assert.Equal(t, locations, e.count(t, "SELECT count(*) FROM message_locations"))
			assert.Equal(t, received, e.count(t, "SELECT count(*) FROM events_log WHERE type = 'message.received'"))
			for _, r := range before { // each message is still found where the server has it
				raw, err := e.s.GetRawMessage(bg, store.Int(r[0]))
				require.NoError(t, err)
				assert.Contains(t, string(raw), store.Str(r[1]))
			}

			if gmail {
				e.im.AddGmail(msg("d"), nil, "INBOX", testmail.GmailAllMail)
			} else {
				e.put(t, "INBOX", msg("d"))
			}
			e.sync(t)
			assert.Len(t, e.rows(t, all), 4, "new mail still arrives")
			assert.Equal(t, received+1, e.count(t, "SELECT count(*) FROM events_log WHERE type = 'message.received'"))
		})
	}
}
