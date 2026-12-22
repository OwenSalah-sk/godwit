package store

// Migrations[i] holds the statements of schema version i+1, one statement each.
var Migrations = [][]string{{
	`CREATE TABLE accounts (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		email TEXT NOT NULL UNIQUE,
		name TEXT, alias TEXT, signature TEXT,
		is_default INTEGER DEFAULT 0,
		sync_limit INTEGER DEFAULT 2000,
		auth_type TEXT DEFAULT 'password',
		status TEXT DEFAULT 'ok',
		username TEXT,
		imap_host TEXT, imap_port INTEGER, imap_security TEXT,
		smtp_host TEXT, smtp_port INTEGER, smtp_security TEXT,
		created_at INTEGER)`,
	`CREATE TABLE folders (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
		name TEXT,
		role TEXT NOT NULL DEFAULT '',
		uidvalidity INTEGER,
		last_uid INTEGER DEFAULT 0,
		UNIQUE(account_id, name))`,
	`CREATE TABLE threads (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
		subject TEXT,
		last_date INTEGER)`,
	`CREATE INDEX threads_account_date ON threads(account_id, last_date DESC)`,
	`CREATE TABLE messages (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
		folder_id INTEGER NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
		server_folder_id INTEGER REFERENCES folders(id) ON DELETE SET NULL,
		server_uidvalidity INTEGER,
		server_uid INTEGER,
		thread_id INTEGER REFERENCES threads(id) ON DELETE CASCADE,
		message_id TEXT, in_reply_to TEXT, refs TEXT,
		subject TEXT, from_addr TEXT, to_addrs TEXT, cc_addrs TEXT, reply_to TEXT,
		date INTEGER,
		flags TEXT NOT NULL DEFAULT '',
		size INTEGER,
		snippet TEXT, body_text TEXT, body_html TEXT,
		body_truncated INTEGER DEFAULT 0,
		has_attachments INTEGER,
		UNIQUE(server_folder_id, server_uid))`,
	`CREATE INDEX messages_folder_date ON messages(folder_id, date DESC, id DESC)`,
	`CREATE INDEX messages_thread ON messages(thread_id)`,
	`CREATE INDEX messages_account_mid ON messages(account_id, message_id)`,
	`CREATE TABLE attachments (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
		part TEXT, encoding TEXT, charset TEXT, filename TEXT, content_type TEXT,
		size INTEGER, content_id TEXT, inline INTEGER, cache_path TEXT, last_used INTEGER)`,
	`CREATE TABLE thread_refs (
		account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
		message_id_hdr TEXT NOT NULL,
		thread_id INTEGER NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
		PRIMARY KEY(account_id, message_id_hdr))`,
	`CREATE TABLE events_log (
		seq INTEGER PRIMARY KEY AUTOINCREMENT,
		type TEXT, account_id INTEGER, message_id INTEGER, created_at INTEGER)`,
	`CREATE VIRTUAL TABLE messages_fts USING fts5(subject, from_addr, body, tokenize='trigram')`,
	`CREATE TRIGGER messages_ai AFTER INSERT ON messages BEGIN
		INSERT INTO messages_fts(rowid, subject, from_addr, body)
		VALUES (new.id, new.subject, new.from_addr, new.body_text);
	END`,
	`CREATE TRIGGER messages_ai_event AFTER INSERT ON messages BEGIN
		INSERT INTO events_log(type, account_id, message_id, created_at)
		VALUES ('message.received', new.account_id, new.id, unixepoch());
	END`,
	`CREATE TRIGGER messages_au AFTER UPDATE OF subject, from_addr, body_text ON messages BEGIN
		UPDATE messages_fts SET subject = new.subject, from_addr = new.from_addr, body = new.body_text
		WHERE rowid = old.id;
	END`,
	`CREATE TRIGGER messages_ad AFTER DELETE ON messages BEGIN
		DELETE FROM messages_fts WHERE rowid = old.id;
	END`,
	`CREATE TABLE drafts (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
		mode TEXT,
		source_message_id INTEGER REFERENCES messages(id) ON DELETE SET NULL,
		to_addrs TEXT, cc_addrs TEXT, bcc_addrs TEXT, reply_to TEXT,
		subject TEXT, body_html TEXT, body_text TEXT, updated_at INTEGER)`,
	`CREATE TABLE draft_attachments (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		draft_id INTEGER NOT NULL REFERENCES drafts(id) ON DELETE CASCADE,
		filename TEXT, content_type TEXT, size INTEGER, path TEXT)`,
	`CREATE TABLE ops (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
		message_id INTEGER REFERENCES messages(id) ON DELETE SET NULL,
		kind TEXT,
		dst_folder_id INTEGER,
		payload TEXT,
		depends_on INTEGER,
		state TEXT DEFAULT 'pending',
		attempts INTEGER DEFAULT 0,
		last_error TEXT,
		created_at INTEGER)`,
	`CREATE TABLE outbox (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
		message_id_hdr TEXT, raw_path TEXT, rcpts TEXT,
		state TEXT,
		attempts INTEGER DEFAULT 0,
		last_error TEXT,
		created_at INTEGER)`,
}, {
	`ALTER TABLE outbox ADD COLUMN subject TEXT`,
}, {
	`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
}, {
	// 1 while SMTP refuses the password: the outbox pauses (IMAP sync goes on)
	// until an SMTP login on an explicit SyncNow succeeds. status is IMAP's.
	`ALTER TABLE accounts ADD COLUMN smtp_reauth INTEGER NOT NULL DEFAULT 0`,
}, {
	`ALTER TABLE accounts ADD COLUMN provider TEXT NOT NULL DEFAULT ''`,
	// Why status is not ok: credentials_missing, keychain_unavailable, auth_rejected, token_revoked or client_rejected.
	`ALTER TABLE accounts ADD COLUMN status_detail TEXT NOT NULL DEFAULT ''`,
}, {
	`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
	`CREATE TABLE model_services (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE, kind TEXT NOT NULL,
		base_url TEXT NOT NULL, models TEXT NOT NULL DEFAULT '[]', version INTEGER NOT NULL DEFAULT 1, created_at INTEGER)`,
	`CREATE TABLE ai_cache (key TEXT PRIMARY KEY, account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
		output TEXT NOT NULL, created_at INTEGER)`,
	`CREATE TABLE conversations (id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT NOT NULL,
		draft_id INTEGER REFERENCES drafts(id) ON DELETE CASCADE, title TEXT, model TEXT, state BLOB,
		created_at INTEGER, updated_at INTEGER)`,
	`CREATE TABLE runs (id INTEGER PRIMARY KEY AUTOINCREMENT,
		conversation_id INTEGER NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
		state TEXT NOT NULL, model TEXT NOT NULL, tools TEXT NOT NULL, snapshot BLOB, created_at INTEGER, updated_at INTEGER)`,
	`CREATE UNIQUE INDEX runs_one_active ON runs(conversation_id) WHERE state IN ('running','interrupted','resuming')`,
	`CREATE TABLE approvals (id INTEGER PRIMARY KEY AUTOINCREMENT, run_id INTEGER NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
		seq INTEGER NOT NULL, call_id TEXT NOT NULL, tool TEXT NOT NULL, args TEXT NOT NULL, summary TEXT,
		target_kind TEXT, target_id INTEGER, target_version INTEGER, state TEXT NOT NULL, result TEXT, undo TEXT,
		created_at INTEGER, updated_at INTEGER, UNIQUE(run_id, seq))`,
	`CREATE TABLE audit_log (id INTEGER PRIMARY KEY AUTOINCREMENT, at INTEGER, source TEXT, tool TEXT,
		target_kind TEXT, target_id INTEGER, decision TEXT)`,
	`ALTER TABLE drafts ADD COLUMN revision INTEGER NOT NULL DEFAULT 1`,
	`ALTER TABLE drafts ADD COLUMN ai_approval_id INTEGER`,
}, {
	`CREATE TABLE plugins (name TEXT PRIMARY KEY, version TEXT NOT NULL, manifest TEXT NOT NULL, source_hash TEXT NOT NULL,
		permission_hash TEXT NOT NULL, config_version INTEGER NOT NULL DEFAULT 1, enabled INTEGER NOT NULL DEFAULT 0, granted_hash TEXT,
		failures INTEGER NOT NULL DEFAULT 0, disabled_reason TEXT NOT NULL DEFAULT '', installed_at INTEGER)`,
	`CREATE TABLE plugin_config (plugin TEXT NOT NULL REFERENCES plugins(name) ON DELETE CASCADE, key TEXT NOT NULL,
		value TEXT NOT NULL, PRIMARY KEY(plugin, key))`,
	`CREATE TABLE plugin_kv (plugin TEXT NOT NULL REFERENCES plugins(name) ON DELETE CASCADE, key TEXT NOT NULL,
		value TEXT NOT NULL, PRIMARY KEY(plugin, key))`,
	// It logged every insert, first syncs and rebuild imports included; sync writes message.received itself.
	`DROP TRIGGER messages_ai_event`,
	`ALTER TABLE events_log ADD COLUMN subject TEXT`,
	`ALTER TABLE events_log ADD COLUMN from_addr TEXT`,
	`ALTER TABLE events_log ADD COLUMN msg_date INTEGER`,
	`CREATE TABLE plugin_cursors (plugin TEXT PRIMARY KEY REFERENCES plugins(name) ON DELETE CASCADE, seq INTEGER NOT NULL)`,
	`CREATE TABLE mcp_servers (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE, transport TEXT NOT NULL,
		command TEXT, args TEXT NOT NULL DEFAULT '[]', env_keys TEXT NOT NULL DEFAULT '[]', url TEXT,
		header_keys TEXT NOT NULL DEFAULT '[]', version INTEGER NOT NULL DEFAULT 1, enabled INTEGER NOT NULL DEFAULT 0,
		granted_version INTEGER NOT NULL DEFAULT 0, created_at INTEGER)`,
	`CREATE TABLE mcp_tool_trust (server_id INTEGER NOT NULL REFERENCES mcp_servers(id) ON DELETE CASCADE, tool TEXT NOT NULL,
		definition_hash TEXT NOT NULL, PRIMARY KEY(server_id, tool))`,
	`ALTER TABLE audit_log ADD COLUMN extension TEXT`,
	`ALTER TABLE audit_log ADD COLUMN call_id TEXT`,
	`ALTER TABLE audit_log ADD COLUMN destination TEXT`,
	`ALTER TABLE audit_log ADD COLUMN reason TEXT`,
	`ALTER TABLE approvals ADD COLUMN exec_mode TEXT NOT NULL DEFAULT 'tx'`, // tx or external
}, {
	// The active version's directory under DataDir/plugins/<name>/ (written once per install).
	`ALTER TABLE plugins ADD COLUMN install_dir TEXT NOT NULL DEFAULT ''`,
	// JSON list of the config keys that may have a keychain entry (deleted by uninstall).
	`ALTER TABLE plugins ADD COLUMN secret_keys TEXT NOT NULL DEFAULT '[]'`,
	// An approval's egress destinations (JSON list of host[:port]), shown on its card.
	`ALTER TABLE approvals ADD COLUMN destinations TEXT NOT NULL DEFAULT '[]'`,
	// What an external approval was bound to when proposed (plugin or MCP versions); a change makes it stale.
	`ALTER TABLE approvals ADD COLUMN binding TEXT NOT NULL DEFAULT ''`,
	// The proposing tool's source and extension, for the audit rows of its decision.
	`ALTER TABLE approvals ADD COLUMN source TEXT NOT NULL DEFAULT 'wit'`,
	`ALTER TABLE approvals ADD COLUMN extension TEXT NOT NULL DEFAULT ''`,
}, {
	// 1 once a first sync of the folder (at its current UIDVALIDITY) completed:
	// from then on what sync imports above last_uid is new mail (message.received).
	`ALTER TABLE folders ADD COLUMN synced INTEGER NOT NULL DEFAULT 0`,
	`UPDATE folders SET synced = 1 WHERE last_uid > 0`,
}, {
	// 1 once mail content entered the conversation (a run's scope read mail):
	// every later run of it starts as having read mail.
	`ALTER TABLE conversations ADD COLUMN read_mail INTEGER NOT NULL DEFAULT 0`,
	// 1 once the plugin was handed mail content: its storage may hold mail, so
	// its action and tool egress needs approval until it is uninstalled.
	`ALTER TABLE plugins ADD COLUMN holds_mail INTEGER NOT NULL DEFAULT 0`,
}, {
	// The mail each run's events cited, in the order they came (Conversation.Citations).
	// call_id is the tool call that showed it; '' for the run's context.
	`CREATE TABLE run_citations (id INTEGER PRIMARY KEY AUTOINCREMENT, run_id INTEGER NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
		call_id TEXT NOT NULL DEFAULT '', message_id INTEGER NOT NULL, subject TEXT NOT NULL, from_addr TEXT NOT NULL, date INTEGER, suspect INTEGER NOT NULL DEFAULT 0)`,
	`CREATE INDEX run_citations_run ON run_citations(run_id)`,
	// The part of the conversation's history the run added: messages [hist_from, hist_to) (Conversation.Runs).
	`ALTER TABLE runs ADD COLUMN hist_from INTEGER`,
	`ALTER TABLE runs ADD COLUMN hist_to INTEGER`,
}, {
	// The service's reference name in "slug/model" refs; it never changes on rename.
	// Rows from before are filled in at startup (Service.backfillSlugs). NULLs do not collide.
	`ALTER TABLE model_services ADD COLUMN slug TEXT`,
	`CREATE UNIQUE INDEX model_services_slug ON model_services(slug)`,
}, {
	// The names services had when slugs came (Service.backfillSlugs): skill references
	// in the "name/model" form keep resolving to that service, and only to it.
	`CREATE TABLE model_service_aliases (name TEXT PRIMARY KEY, service_id INTEGER NOT NULL REFERENCES model_services(id) ON DELETE CASCADE)`,
	// The keychain entry holding the service's key: 0 none, 1 the unversioned entry
	// older Godwits wrote, n the entry "…:v<n>". A new key goes to a new entry first,
	// then one UPDATE switches address and entry together (UpdateModelService).
	`ALTER TABLE model_services ADD COLUMN key_version INTEGER NOT NULL DEFAULT 1`,
	// Key entries that may exist but no row uses (any more): deleted at once, and again
	// at startup when that failed or the process stopped first. No foreign key: a
	// removed service's entry stays listed until it is gone.
	`CREATE TABLE model_key_trash (service_id INTEGER NOT NULL, key_version INTEGER NOT NULL, PRIMARY KEY(service_id, key_version))`,
}, {
	// Citation.Quote: a suspect message's text from where the suspicion starts.
	`ALTER TABLE run_citations ADD COLUMN quote TEXT NOT NULL DEFAULT ''`,
}, {
	// Model capabilities: kind stays the generate format ('' = generate off). provider is
	// the add dialog's tile, inferred for older rows from the address; judge starts off.
	`ALTER TABLE model_services ADD COLUMN provider TEXT NOT NULL DEFAULT 'other'`,
	`UPDATE model_services SET provider = 'openai' WHERE kind IN ('openai', 'openai-responses')
		AND (base_url = 'https://api.openai.com' OR base_url LIKE 'https://api.openai.com/%')`,
	`UPDATE model_services SET provider = 'anthropic' WHERE kind = 'anthropic'
		AND (base_url = 'https://api.anthropic.com' OR base_url LIKE 'https://api.anthropic.com/%')`,
	`ALTER TABLE model_services ADD COLUMN judge_format TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE model_services ADD COLUMN judge_model TEXT NOT NULL DEFAULT ''`,
	// The last test of each capability ('gen', 'judge') as codes, never error text. Kept
	// apart from model_services so writing it never bumps a service's version.
	`CREATE TABLE model_service_status (service_id INTEGER NOT NULL REFERENCES model_services(id) ON DELETE CASCADE,
		cap TEXT NOT NULL, state TEXT NOT NULL, latency_ms INTEGER NOT NULL DEFAULT 0, http_status INTEGER NOT NULL DEFAULT 0,
		code TEXT NOT NULL DEFAULT '', at INTEGER NOT NULL, PRIMARY KEY(service_id, cap))`,
}, {
	// With sync_limit 0, the months a sync fetches; both 0 is all mail.
	`ALTER TABLE accounts ADD COLUMN sync_since_months INTEGER NOT NULL DEFAULT 0`,
	// The SINCE cutoff (unix; 0 for all) a range backfill last completed down to; NULL for none.
	`ALTER TABLE folders ADD COLUMN filled_since INTEGER`,
}, {
	// When Godwit first saw the message in its folder (unix): what a purge measures,
	// never the Date header. Every write of folder_id sets it; existing rows start now.
	`ALTER TABLE messages ADD COLUMN entered_at INTEGER NOT NULL DEFAULT 0`,
	`UPDATE messages SET entered_at = unixepoch()`,
	// The user's role for the folder (drafts, sent, junk, trash, archive), or 'none'
	// for no role; '' follows detection (role). Sync never writes it.
	`ALTER TABLE folders ADD COLUMN role_override TEXT NOT NULL DEFAULT ''`,
	// When role or role_override last changed: a purge counts from it too.
	`ALTER TABLE folders ADD COLUMN role_since INTEGER NOT NULL DEFAULT 0`,
	`UPDATE folders SET role_since = unixepoch()`,
	`CREATE TRIGGER folders_role_since AFTER UPDATE OF role, role_override ON folders
		WHEN old.role IS NOT new.role OR old.role_override IS NOT new.role_override BEGIN
		UPDATE folders SET role_since = unixepoch() WHERE id = new.id;
	END`,
	// When a purge last ran on the folder: at most once a day.
	`ALTER TABLE folders ADD COLUMN purged_at INTEGER NOT NULL DEFAULT 0`,
	// The junk and trash purges: days 0 is never. since starts the clock (turning it on,
	// or the role's folder changing); folder_id is the folder the clock runs for.
	// blocked is 1 while the server lacks UIDPLUS, so the purge is skipped.
	`CREATE TABLE purge_policies (account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
		role TEXT NOT NULL, days INTEGER NOT NULL DEFAULT 0, since INTEGER NOT NULL, folder_id INTEGER,
		blocked INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(account_id, role))`,
}, {
	// Signature images, content-addressed per account: cid is sig-<hash>@godwit,
	// as the signature and drafts refer to it (cid:<cid>).
	`CREATE TABLE signature_images (account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
		cid TEXT NOT NULL, content_type TEXT NOT NULL, data BLOB NOT NULL, PRIMARY KEY(account_id, cid))`,
}, {
	// Mail labels (ADR 0014): slug never changes, so a later sync can use it as
	// an IMAP keyword. A message_labels row set by hand (source manual) wins over the
	// classifier; active 0 is a label the user took off. labeled_at: NULL new mail
	// waiting for the classifier, 0 a rescan's target, else when it was classified
	// (or let go: older mail a sync imports, a rescan stopped).
	`CREATE TABLE labels (id INTEGER PRIMARY KEY AUTOINCREMENT, slug TEXT NOT NULL UNIQUE, name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '', color TEXT NOT NULL, icon TEXT NOT NULL,
		builtin INTEGER NOT NULL DEFAULT 0, position INTEGER NOT NULL)`,
	`CREATE TABLE message_labels (message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
		label_id INTEGER NOT NULL REFERENCES labels(id) ON DELETE CASCADE,
		source TEXT NOT NULL, active INTEGER NOT NULL, PRIMARY KEY(message_id, label_id))`,
	`CREATE INDEX message_labels_label ON message_labels(label_id, active)`,
	`ALTER TABLE messages ADD COLUMN labeled_at INTEGER`,
	`CREATE INDEX messages_labeled ON messages(folder_id, labeled_at)`,
}, {
	// Labels set by hand outlive the cached rows they are on (a UIDVALIDITY reset,
	// a move the server did not report): a row dropped stashes them by account
	// and label_fp, and hands them to the other copies; a copy inserted later
	// takes the stash back. SetLabel keeps the stash at the user's last choice.
	// label_fp is a SHA-256 the import computes (of the Message-ID, else the
	// headers and the whole text), so the stash holds no mail content.
	`ALTER TABLE messages ADD COLUMN label_fp TEXT`,
	`CREATE INDEX messages_label_fp ON messages(account_id, label_fp)`,
	`CREATE TABLE label_keep (account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE, fp TEXT NOT NULL,
		label_id INTEGER NOT NULL REFERENCES labels(id) ON DELETE CASCADE, active INTEGER NOT NULL, PRIMARY KEY(account_id, fp, label_id))`,
	`CREATE TRIGGER messages_label_stash BEFORE DELETE ON messages
		WHEN old.label_fp IS NOT NULL AND EXISTS (SELECT 1 FROM message_labels WHERE message_id = old.id AND source = 'manual')
			AND EXISTS (SELECT 1 FROM accounts WHERE id = old.account_id) BEGIN
		INSERT OR REPLACE INTO label_keep(account_id, fp, label_id, active)
			SELECT old.account_id, old.label_fp, label_id, active FROM message_labels WHERE message_id = old.id AND source = 'manual';
		INSERT OR REPLACE INTO message_labels(message_id, label_id, source, active)
			SELECT m.id, ml.label_id, 'manual', ml.active FROM messages m JOIN message_labels ml ON ml.message_id = old.id AND ml.source = 'manual'
			WHERE m.account_id = old.account_id AND m.label_fp = old.label_fp AND m.id != old.id;
	END`,
	`CREATE TRIGGER messages_label_keep AFTER INSERT ON messages
		WHEN new.label_fp IS NOT NULL AND EXISTS (SELECT 1 FROM label_keep WHERE account_id = new.account_id AND fp = new.label_fp) BEGIN
		INSERT OR REPLACE INTO message_labels(message_id, label_id, source, active)
			SELECT new.id, label_id, 'manual', active FROM label_keep WHERE account_id = new.account_id AND fp = new.label_fp;
	END`,
}, {
	// Subscription model services (ChatGPT, Grok) signed in with OAuth:
	// oauth_email is shown in the UI and sent as login_hint on re-login;
	// oauth_client_id is the dynamic client_id ChatGPT issued at sign-in.
	`ALTER TABLE model_services ADD COLUMN oauth_email TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE model_services ADD COLUMN oauth_client_id TEXT NOT NULL DEFAULT ''`,
}, {
	// Native plugins (docs/adr/0016-signed-plugin-registry.md):
	// trust is how the current file came to be allowed ('' not allowed, 'user'
	// the user allowed it); library_hash is the SHA-256 of its shared library.
	`ALTER TABLE plugins ADD COLUMN trust TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE plugins ADD COLUMN library_hash TEXT NOT NULL DEFAULT ''`,
}, {
	// The hierarchy delimiter LIST gives a folder's name ('' when flat), which
	// the sidebar splits user folders on into a tree.
	`ALTER TABLE folders ADD COLUMN delim TEXT NOT NULL DEFAULT ''`,
}, {
	// Registry-hosted assets (docs/adr/0020-plugin-models-host-sdk.md):
	// the digest of the installed release's asset descriptions on this
	// platform ('' none). A registry that changes any of them revokes the plugin.
	`ALTER TABLE plugins ADD COLUMN assets_digest TEXT NOT NULL DEFAULT ''`,
}, {
	// The tokens a run's model calls took (summed over its resumes), and the
	// input of its last call: how much history the model was last shown.
	`ALTER TABLE runs ADD COLUMN input_tokens INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE runs ADD COLUMN output_tokens INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE runs ADD COLUMN context_tokens INTEGER NOT NULL DEFAULT 0`,
	// The tokens of the runs a rewind dropped (RewindConversation): the
	// conversation took them all the same.
	`ALTER TABLE conversations ADD COLUMN spent_input INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE conversations ADD COLUMN spent_output INTEGER NOT NULL DEFAULT 0`,
}, {
	// The reasoning effort a conversation's runs ask for: '' asks for none.
	`ALTER TABLE conversations ADD COLUMN effort TEXT NOT NULL DEFAULT ''`,
}, {
	// Signatures accounts share (one each by default, signature_id). An
	// account's signature becomes one of its own, named as the sidebar names
	// the account, with the account's id. html is as accounts.signature was:
	// marked editor HTML, or plain text.
	`CREATE TABLE signatures (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, html TEXT NOT NULL DEFAULT '')`,
	// Named as core.accountLabel names one: trimmed, the first not empty, at
	// most 64 characters (core.MaxSignatureName).
	`INSERT INTO signatures(id, name, html) SELECT id, substr(COALESCE(NULLIF(trim(alias, ' '||char(9, 10, 13)), ''),
		NULLIF(trim(name, ' '||char(9, 10, 13)), ''), trim(email)), 1, 64), signature
		FROM accounts WHERE COALESCE(signature, '') <> ''`,
	`ALTER TABLE accounts ADD COLUMN signature_id INTEGER REFERENCES signatures(id) ON DELETE SET NULL`,
	`UPDATE accounts SET signature_id = id WHERE id IN (SELECT id FROM signatures)`,
	`ALTER TABLE accounts DROP COLUMN signature`,
	// Signature images belong to a signature now (by id; no foreign key: an
	// image a draft shows outlives its signature). The images move with their
	// account's id, and go once neither that signature nor a draft shows them.
	`CREATE TABLE signature_images_by_sig (signature_id INTEGER NOT NULL, cid TEXT NOT NULL, content_type TEXT NOT NULL,
		data BLOB NOT NULL, PRIMARY KEY(signature_id, cid))`,
	`INSERT INTO signature_images_by_sig SELECT account_id, cid, content_type, data FROM signature_images`,
	`DROP TABLE signature_images`,
	`ALTER TABLE signature_images_by_sig RENAME TO signature_images`,
}, {
	// An account's icon: '' its provider's mark, 'label:<name>' (core.LabelIcons),
	// 'brand:<provider id>', or 'image:<n>' for its account_icons row, n bumped per upload.
	`ALTER TABLE accounts ADD COLUMN icon TEXT NOT NULL DEFAULT ''`,
	`CREATE TABLE account_icons (account_id INTEGER PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
		content_type TEXT NOT NULL, data BLOB NOT NULL)`,
}, {
	// The accounts' order in the sidebars, set by dragging; ties (every account
	// before this) go by id, the creation order.
	`ALTER TABLE accounts ADD COLUMN position INTEGER NOT NULL DEFAULT 0`,
}, {
	// A conversation's compaction (core.compactLater): summary stands in for
	// its state's messages after the first through summary_upto. A rewind
	// clears it and bumps summary_epoch, so one begun before is not saved.
	`ALTER TABLE conversations ADD COLUMN summary TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE conversations ADD COLUMN summary_upto INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE conversations ADD COLUMN summary_epoch INTEGER NOT NULL DEFAULT 0`,
}, {
	// How long a run worked, in milliseconds: each of its drives adds its
	// time (core.drive), not the time waiting on the user's decisions.
	`ALTER TABLE runs ADD COLUMN active_ms INTEGER NOT NULL DEFAULT 0`,
}, {
	// A conversation's messages one row each (ADR 0021), by seq: a seq is
	// never reused, next_seq is the next one. core.backfillHistories moves
	// conversations.state, the old one-array history, into it; a state it
	// cannot read stays for the next start to try again.
	`CREATE TABLE conversation_messages (conversation_id INTEGER NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
		seq INTEGER NOT NULL, data BLOB NOT NULL, PRIMARY KEY (conversation_id, seq))`,
	`ALTER TABLE conversations ADD COLUMN next_seq INTEGER NOT NULL DEFAULT 1`,
	// A question asked again (core.AskAgain) hides the messages [rewind_from,
	// rewind_to) while its run is active and drops them once it is done; a
	// run that ends otherwise drops what it added instead. rewind_summary: the
	// summary goes with them.
	`ALTER TABLE runs ADD COLUMN rewind_from INTEGER`,
	`ALTER TABLE runs ADD COLUMN rewind_to INTEGER`,
	`ALTER TABLE runs ADD COLUMN rewind_summary INTEGER NOT NULL DEFAULT 0`,
	// What a citation with no call is: mail the user quoted, or an assist
	// run's context ('' for a tool call's). An ask run had no context; an
	// assist run's saved before could be either: 'unknown' counts as both.
	`ALTER TABLE run_citations ADD COLUMN source TEXT NOT NULL DEFAULT ''`,
	`UPDATE run_citations SET source = CASE WHEN (SELECT c.kind FROM runs r JOIN conversations c ON c.id = r.conversation_id
		WHERE r.id = run_citations.run_id) = 'assist' THEN 'unknown' ELSE 'quote' END WHERE call_id = ''`,
	// A resumed assist run saved its context's citations again.
	`DELETE FROM run_citations WHERE call_id = '' AND id NOT IN (SELECT MIN(id) FROM run_citations WHERE call_id = '' GROUP BY run_id, message_id)`,
}, {
	// An MCP call's question for the user (core.mcpInput, JSON): the server's
	// form and state, and once answered the answer it is called again with.
	`ALTER TABLE approvals ADD COLUMN input TEXT`,
}, {
	// ai_cache.created_at is an output's last use: core.cleanAICache deletes
	// by it every janitor tick.
	`CREATE INDEX ai_cache_created ON ai_cache(created_at)`,
}, {
	// A message's List-Unsubscribe, List-Unsubscribe-Post and List-Id as sent
	// (core.UnsubscribeMethod reads them): '' the sync found none, NULL the
	// message was synced before these were fetched (fetched when it is shown).
	`ALTER TABLE messages ADD COLUMN list_unsubscribe TEXT`,
	`ALTER TABLE messages ADD COLUMN list_unsubscribe_post TEXT`,
	`ALTER TABLE messages ADD COLUMN list_id TEXT`,
}, {
	// Undo send: the draft an item was sent from, read-only while the item
	// holds it and deleted once the message may have gone out (NULL: none to
	// bring back, as for items queued before). send_after is the earliest
	// send (the undo window's end), next_attempt_at the next retry, both unix
	// milliseconds, NULL meaning now. failure is why it failed (JSON).
	`ALTER TABLE outbox ADD COLUMN draft_id INTEGER REFERENCES drafts(id) ON DELETE SET NULL`,
	`ALTER TABLE outbox ADD COLUMN send_after INTEGER`,
	`ALTER TABLE outbox ADD COLUMN next_attempt_at INTEGER`,
	`ALTER TABLE outbox ADD COLUMN failure TEXT`,
}, {
	// None: core.backfillPi converts the conversations saved as Genkit
	// messages to pi messages (#234); the version backs the database up first.
}, {
	// What Wit knows about the account's sender for drafting (core.MaxAIInstructions).
	`ALTER TABLE accounts ADD COLUMN ai_instructions TEXT NOT NULL DEFAULT ''`,
}, {
	// The part of a run's input tokens the service read from its prompt
	// cache, and of a rewind's dropped runs (spent_input's).
	`ALTER TABLE runs ADD COLUMN cached_tokens INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE conversations ADD COLUMN spent_cached INTEGER NOT NULL DEFAULT 0`,
}, {
	// 脱敏记录 (docs/adr/0025-mask-at-cloud-egress.md): each value a request
	// to a service off this device held, by its first character and length,
	// never the value; kept 30 days. A run keeps how many values its
	// requests masked and sent as they are (仅警告), for its turn.
	`CREATE TABLE mask_log (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		at INTEGER NOT NULL,
		feature TEXT NOT NULL, kind TEXT NOT NULL, category TEXT NOT NULL,
		first TEXT NOT NULL, len INTEGER NOT NULL, action TEXT NOT NULL)`,
	`CREATE INDEX mask_log_at ON mask_log(at)`,
	`ALTER TABLE runs ADD COLUMN masked INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE runs ADD COLUMN mask_warned INTEGER NOT NULL DEFAULT 0`,
}, {
	// A question whose run answered nothing (refused, or failed before any
	// reply): kept as the conversation's last turn with why (core.FailQuestion)
	// until its next run is claimed.
	`ALTER TABLE conversations ADD COLUMN failed_question TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE conversations ADD COLUMN failed_reason TEXT NOT NULL DEFAULT ''`,
}, {
	// The mail that question quoted (message IDs, JSON): a retry quotes it again.
	`ALTER TABLE conversations ADD COLUMN failed_quoted TEXT NOT NULL DEFAULT '[]'`,
}, {
	// The lists core.Settings no longer holds get a settings row each (a
	// JSON array: senders.trusted, senders.blocked, builtins.disabled), and
	// the run-once markers and the masking key, which are not settings, move
	// to meta.
	`INSERT OR IGNORE INTO settings(key, value) SELECT 'senders.trusted', json_extract(value, '$.TrustedImageSenders')
		FROM (SELECT value FROM settings WHERE key = 'app' AND json_valid(value)) WHERE json_type(value, '$.TrustedImageSenders') = 'array'`,
	`INSERT OR IGNORE INTO settings(key, value) SELECT 'senders.blocked', json_extract(value, '$.BlockedSenders')
		FROM (SELECT value FROM settings WHERE key = 'app' AND json_valid(value)) WHERE json_type(value, '$.BlockedSenders') = 'array'`,
	`INSERT OR IGNORE INTO settings(key, value) SELECT 'builtins.disabled', json_extract(value, '$.DisabledBuiltins')
		FROM (SELECT value FROM settings WHERE key = 'app' AND json_valid(value)) WHERE json_type(value, '$.DisabledBuiltins') = 'array'`,
	`UPDATE settings SET value = json_remove(value, '$.TrustedImageSenders', '$.BlockedSenders', '$.DisabledBuiltins', '$.NotifyViewOnly')
		WHERE key = 'app' AND json_valid(value)`,
	`INSERT OR IGNORE INTO meta(key, value) SELECT key, value FROM settings WHERE key IN ('labels_seeded', 'model_aliases_v1', 'mask_key')`,
	`DELETE FROM settings WHERE key IN ('labels_seeded', 'model_aliases_v1', 'mask_key')`,
}, {
	// Which request a masking record's value was in (core.MaskRecord.Request):
	// the log lists requests, each with its values. 0 for the records before.
	// Indexed: each record looks up the newest request (MAX(request)).
	`ALTER TABLE mask_log ADD COLUMN request INTEGER NOT NULL DEFAULT 0`,
	`CREATE INDEX mask_log_request ON mask_log(request)`,
}, {
	// ops only grows, and every sync round looks up each message's pending
	// flags op; deleting a message looks up its ops and attachments for the
	// foreign keys. Without these, each is a scan of the whole table.
	`CREATE INDEX ops_message ON ops(message_id)`,
	`CREATE INDEX attachments_message ON attachments(message_id)`,
}, {
	// What found a masking record's value (core.MaskRecord.Source): a rule,
	// or 识别模型 (docs/adr/0028-recognition-model-for-masking.md). The records
	// before were all the rules'.
	`ALTER TABLE mask_log ADD COLUMN source TEXT NOT NULL DEFAULT 'rule'`,
}, {
	// A message's Authentication-Results header as sent (core.SecurityReport reads it):
	// '' the sync found none, NULL the message was synced before it was fetched.
	`ALTER TABLE messages ADD COLUMN auth_results TEXT`,
}, {
	// Evaluated security verdict and timestamp: security_status ('warning',
	// 'verified_domain', 'certified_brand', 'neutral'), security_reason
	// (e.g. 'spoofing', 'auth_failed', 'ai_fraud', 'dmarc_pass', 'bimi_pass'),
	// and security_scanned_at (0 queued for rescan, NULL unscanned, timestamp completed).
	`ALTER TABLE messages ADD COLUMN security_status TEXT`,
	`ALTER TABLE messages ADD COLUMN security_reason TEXT`,
	`ALTER TABLE messages ADD COLUMN security_scanned_at INTEGER`,
	`CREATE INDEX IF NOT EXISTS idx_messages_security ON messages(security_scanned_at, date DESC)`,
}, {
	`UPDATE messages SET security_status = NULL, security_reason = NULL, security_scanned_at = 0
 WHERE security_status IN ('verified_domain', 'certified_brand') OR security_reason = 'auth_failed'`,
}, {
	// Old previews kept arbitrary individual headers. Refetch the reception trace
	// through the existing IMAP connection before relying on those results again.
	`UPDATE messages SET auth_results = NULL,
 security_status = CASE WHEN security_status IN ('verified_domain','certified_brand') OR security_reason = 'auth_failed' THEN NULL ELSE security_status END,
 security_reason = CASE WHEN security_status IN ('verified_domain','certified_brand') OR security_reason = 'auth_failed' THEN NULL ELSE security_reason END,
 security_scanned_at = CASE WHEN security_status IN ('verified_domain','certified_brand') OR security_reason = 'auth_failed' THEN 0 ELSE security_scanned_at END`,
}, {
	`ALTER TABLE messages ADD COLUMN security_verify_dkim INTEGER NOT NULL DEFAULT 0`,
	`UPDATE messages SET auth_results = NULL,
 security_status = CASE WHEN security_status IN ('verified_domain','certified_brand') OR security_reason = 'auth_failed' THEN NULL ELSE security_status END,
 security_reason = CASE WHEN security_status IN ('verified_domain','certified_brand') OR security_reason = 'auth_failed' THEN NULL ELSE security_reason END,
 security_scanned_at = CASE WHEN security_status IN ('verified_domain','certified_brand') OR security_reason = 'auth_failed' THEN 0 ELSE security_scanned_at END`,
}, {
	// The user's own OAuth client an account signed in with ('' the provider's);
	// its secret is in the keychain (oauthClientUser).
	`ALTER TABLE accounts ADD COLUMN oauth_client_id TEXT NOT NULL DEFAULT ''`,
}, {
	// Built-in consumers' events_log cursors, apart from plugin_cursors so no plugin name collides.
	`CREATE TABLE event_cursors (consumer TEXT PRIMARY KEY, seq INTEGER NOT NULL)`,
}, {
	// Mail rules (docs/adr/0030-mail-rules.md): doc is the versioned rule JSON.
	// A run is written once per (rule, message) before its actions, each
	// action's result next to it with the prior state undo needs.
	`CREATE TABLE rules (id INTEGER PRIMARY KEY AUTOINCREMENT, position INTEGER NOT NULL, enabled INTEGER NOT NULL,
		doc TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL)`,
	`CREATE TABLE rule_runs (id INTEGER PRIMARY KEY AUTOINCREMENT, rule_id INTEGER NOT NULL REFERENCES rules(id) ON DELETE CASCADE,
		message_id INTEGER REFERENCES messages(id) ON DELETE SET NULL, trigger TEXT NOT NULL, state TEXT NOT NULL,
		at INTEGER NOT NULL, UNIQUE(rule_id, message_id))`,
	`CREATE TABLE rule_action_results (run_id INTEGER NOT NULL REFERENCES rule_runs(id) ON DELETE CASCADE, idx INTEGER NOT NULL,
		kind TEXT NOT NULL, state TEXT NOT NULL, prior TEXT, result TEXT, at INTEGER NOT NULL, PRIMARY KEY(run_id, idx))`,
	// Labels a rule set (source 'rule') outlive re-imports as hand-set ones do,
	// keeping their source; a hand-set row or stash is never replaced by a rule's.
	`ALTER TABLE label_keep ADD COLUMN source TEXT NOT NULL DEFAULT 'manual'`,
	`DROP TRIGGER messages_label_stash`,
	`DROP TRIGGER messages_label_keep`,
	`CREATE TRIGGER messages_label_stash BEFORE DELETE ON messages
		WHEN old.label_fp IS NOT NULL AND EXISTS (SELECT 1 FROM message_labels WHERE message_id = old.id AND source IN ('manual', 'rule'))
			AND EXISTS (SELECT 1 FROM accounts WHERE id = old.account_id) BEGIN
		INSERT INTO label_keep(account_id, fp, label_id, active, source)
			SELECT old.account_id, old.label_fp, label_id, active, source FROM message_labels WHERE message_id = old.id AND source IN ('manual', 'rule')
			ON CONFLICT(account_id, fp, label_id) DO UPDATE SET active = excluded.active, source = excluded.source
			WHERE excluded.source = 'manual' OR label_keep.source != 'manual';
		INSERT INTO message_labels(message_id, label_id, source, active)
			SELECT m.id, ml.label_id, ml.source, ml.active FROM messages m JOIN message_labels ml ON ml.message_id = old.id AND ml.source IN ('manual', 'rule')
			WHERE m.account_id = old.account_id AND m.label_fp = old.label_fp AND m.id != old.id
			ON CONFLICT(message_id, label_id) DO UPDATE SET source = excluded.source, active = excluded.active
			WHERE excluded.source = 'manual' OR message_labels.source != 'manual';
	END`,
	`CREATE TRIGGER messages_label_keep AFTER INSERT ON messages
		WHEN new.label_fp IS NOT NULL AND EXISTS (SELECT 1 FROM label_keep WHERE account_id = new.account_id AND fp = new.label_fp) BEGIN
		INSERT OR REPLACE INTO message_labels(message_id, label_id, source, active)
			SELECT new.id, label_id, source, active FROM label_keep WHERE account_id = new.account_id AND fp = new.label_fp;
	END`,
}, {
	// Rule triggers besides new mail are logged too: detail is the label's
	// slug (label.applied) or the verdict (security.verdict). A background
	// rule keeps Godwit running after the window closes.
	`ALTER TABLE events_log ADD COLUMN detail TEXT`,
	`ALTER TABLE rules ADD COLUMN background INTEGER NOT NULL DEFAULT 0`,
}, {
	// A rule forwards only to recipients the user confirmed in Godwit
	// (JSON list), never to one only the rule document names. rule_sent
	// marks mail a rule forwarded (mail.RuleHeader), which no rule forwards.
	`ALTER TABLE rules ADD COLUMN confirmed_rcpts TEXT NOT NULL DEFAULT '[]'`,
	`ALTER TABLE messages ADD COLUMN rule_sent INTEGER NOT NULL DEFAULT 0`,
}, {
	// The subfolder a run's file actions write to, by destination, kept
	// before it is made so a retry or a resumed run writes into it again.
	`ALTER TABLE rule_runs ADD COLUMN dirs TEXT NOT NULL DEFAULT '{}'`,
}, {
	// The rule document as the run started, so a resumed or retried run
	// goes on with its actions though the rule was edited since (NULL: a
	// run from before, which goes on with the rule as it is).
	`ALTER TABLE rule_runs ADD COLUMN doc TEXT`,
}, {
	// The events_log seq a rule was saved or turned on at: a new run starts
	// only on a later event, so mail that came before, still in the
	// consumer's backlog, is not forwarded (0: every event).
	`ALTER TABLE rules ADD COLUMN since_seq INTEGER NOT NULL DEFAULT 0`,
}, {
	// 视图 (ADR 0031). A view's doc holds its conditions and groups; an
	// exception is a conversation added to or removed from it by hand.
	`CREATE TABLE saved_views (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		icon TEXT NOT NULL,
		position INTEGER NOT NULL DEFAULT 0,
		doc TEXT NOT NULL,
		revision INTEGER NOT NULL DEFAULT 1)`,
	`CREATE TABLE saved_view_exceptions (
		view_id INTEGER NOT NULL REFERENCES saved_views(id) ON DELETE CASCADE,
		thread_id INTEGER NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
		kind TEXT NOT NULL,
		PRIMARY KEY (view_id, thread_id))`,
	`CREATE INDEX saved_view_exceptions_thread ON saved_view_exceptions(thread_id)`,
	// What the conversation's newest message was when it was archived in
	// Godwit: 回复状态 reads it, and mail newer than it brings the status back.
	`CREATE TABLE archive_marks (
		thread_id INTEGER PRIMARY KEY REFERENCES threads(id) ON DELETE CASCADE,
		message_id_hdr TEXT NOT NULL DEFAULT '',
		date INTEGER NOT NULL)`,
	// A reply queued against a message of the conversation, kept apart from
	// the outbox item, which forgets its draft, and from Sent, which may be
	// missing or late. outbox_id is no reference: a done item may go.
	`CREATE TABLE reply_records (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		thread_id INTEGER NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
		outbox_id INTEGER NOT NULL,
		at INTEGER NOT NULL)`,
	`CREATE INDEX reply_records_thread ON reply_records(thread_id)`,
	`CREATE INDEX reply_records_outbox ON reply_records(outbox_id)`,
	// Whether mail is automated: 回复状态 leaves it out. Older mail stays empty.
	`ALTER TABLE messages ADD COLUMN auto_submitted TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE messages ADD COLUMN precedence TEXT NOT NULL DEFAULT ''`,
}, {
	// A message's folders are its locations (ADR 0034), one row per folder:
	// shown is the 期望位置 there (the user sees it in the folder), uidvalidity
	// and uid the 服务器位置 (NULL until the server confirms it). A move not
	// yet pushed shows at its destination, unconfirmed, and stays hidden where
	// the server has it. entered_at is when the message entered the folder,
	// what a purge measures; date copies the message's, for folder lists.
	`CREATE TABLE message_locations (
		message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
		folder_id INTEGER NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
		shown INTEGER NOT NULL,
		uidvalidity INTEGER,
		uid INTEGER,
		entered_at INTEGER NOT NULL,
		date INTEGER,
		PRIMARY KEY(message_id, folder_id),
		UNIQUE(folder_id, uid))`,
	`CREATE INDEX message_locations_list ON message_locations(folder_id, shown, date DESC, message_id DESC)`,
	`INSERT INTO message_locations(message_id, folder_id, shown, uidvalidity, uid, entered_at, date)
		SELECT id, folder_id, 1, iif(server_folder_id = folder_id, server_uidvalidity, NULL), iif(server_folder_id = folder_id, server_uid, NULL), entered_at, date
		FROM messages`,
	`INSERT INTO message_locations(message_id, folder_id, shown, uidvalidity, uid, entered_at, date)
		SELECT id, server_folder_id, 0, server_uidvalidity, server_uid, entered_at, date FROM messages WHERE server_folder_id != folder_id`,
	// The folder a move or purge takes the message from, set when it is
	// queued: where the server has it, or the destination of the move before.
	`ALTER TABLE ops ADD COLUMN src_folder_id INTEGER`,
	`UPDATE ops SET src_folder_id = coalesce(
		(SELECT p.dst_folder_id FROM ops p WHERE p.message_id = ops.message_id AND p.kind = 'move' AND p.state IN ('pending', 'awaiting_claim') AND p.id < ops.id ORDER BY p.id DESC LIMIT 1),
		(SELECT server_folder_id FROM messages WHERE id = ops.message_id))
		WHERE kind IN ('move', 'purge') AND state = 'pending'`,
	`DROP INDEX messages_folder_date`,
	`DROP INDEX messages_labeled`,
	`CREATE INDEX messages_labeled ON messages(labeled_at)`,
	`ALTER TABLE messages DROP COLUMN folder_id`,
	`ALTER TABLE messages DROP COLUMN server_uidvalidity`,
	`ALTER TABLE messages DROP COLUMN entered_at`,
	// SQLite cannot drop a column of a UNIQUE constraint without rebuilding
	// messages, which under foreign keys would cascade to its labels and
	// attachments: these two are renamed out of the way and never read.
	`ALTER TABLE messages RENAME COLUMN server_folder_id TO dropped_server_folder_id`,
	`ALTER TABLE messages RENAME COLUMN server_uid TO dropped_server_uid`,
}, {
	// A Gmail message's X-GM-MSGID, an unsigned 64-bit number kept as
	// decimal text (ADR 0034); NULL on other servers and rows synced before.
	`ALTER TABLE messages ADD COLUMN gmail_msgid TEXT`,
}, {
	// Sync finds a Gmail message it stores by X-GM-MSGID, to add a folder to it.
	`CREATE INDEX messages_gmail ON messages(account_id, gmail_msgid) WHERE gmail_msgid IS NOT NULL`,
}, {
	// A message merged into another (ADR 0034) leaves its ID here, naming the
	// message kept, so an ID held from before the merge still resolves.
	`CREATE TABLE message_aliases (id INTEGER PRIMARY KEY, message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE)`,
	`CREATE INDEX message_aliases_message ON message_aliases(message_id)`,
}, {
	// Imported mail waits here, durably, until a complete folder round can
	// publish its receive event with all memberships known (ADR 0034).
	`CREATE TABLE message_imports (
  message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
  arrival INTEGER NOT NULL,
  verdict TEXT NOT NULL DEFAULT '')`,
}, {
	// NULL is an old account whose authenticated IMAP capabilities are unknown.
	`ALTER TABLE accounts ADD COLUMN imap_gmail INTEGER`,
	`UPDATE accounts SET imap_gmail = 1 WHERE provider = 'gmail' AND lower(imap_host) IN ('imap.gmail.com', 'imap.googlemail.com')
		AND imap_port = 993 AND imap_security = 'tls'`,
}, {
	// 1: the account's labels and the server's IMAP keywords follow each other (ADR 0035).
	`ALTER TABLE accounts ADD COLUMN label_keywords INTEGER NOT NULL DEFAULT 0`,
}, {
	// '' a mail account; local_archive one with no servers, only local folders (ADR 0036).
	`ALTER TABLE accounts ADD COLUMN kind TEXT NOT NULL DEFAULT ''`,
}, {
	// A local archive's message is its original file, archive/<account>/<content_hash>.eml;
	// the hash is its identity there (ADR 0036). NULL for synced mail.
	`ALTER TABLE messages ADD COLUMN content_hash TEXT`,
	`CREATE UNIQUE INDEX messages_content_hash ON messages(account_id, content_hash) WHERE content_hash IS NOT NULL`,
}, {
	// A local archive has no server to push to: every write path's op is dropped (ADR 0036).
	`CREATE TRIGGER ops_local_archive BEFORE INSERT ON ops
		WHEN (SELECT kind FROM accounts WHERE id = NEW.account_id) = 'local_archive'
		BEGIN SELECT RAISE(IGNORE); END`,
}, {
	// Auto-labeling classifies new mail only: older mail a sync imported (a
	// first sync, a backfill) waiting with labeled_at NULL is let go, as sync
	// now does when it imports it. New mail is what logged message.received,
	// or still waits in message_imports for its round.
	`UPDATE messages SET labeled_at = unixepoch() WHERE labeled_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM message_imports i WHERE i.message_id = messages.id)
		AND id NOT IN (SELECT message_id FROM events_log WHERE type = 'message.received' AND message_id IS NOT NULL)`, // one pass: events_log has no index on message_id
}, {
	// 1: added though its SMTP check failed; the account only receives mail
	// until a server change passes the SMTP check (GLOSSARY 只收信).
	`ALTER TABLE accounts ADD COLUMN receive_only INTEGER NOT NULL DEFAULT 0`,
}, {
	// Protocol backends (ADR 0037): servers, positions and identity are
	// opaque, the backend's to encode. IMAP's encoding (backend/imapbackend):
	// a 服务器位置 is UIDVALIDITY:UID, a folder's cursor UIDVALIDITY:last UID,
	// each zero-padded to 10 digits so one UIDVALIDITY's sort by UID; a
	// folder's server_ref is its name. server_id is the message's identity
	// on servers whose identity is stable in the account (Gmail's X-GM-MSGID).
	`CREATE TABLE message_locations_new (
		message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
		folder_id INTEGER NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
		shown INTEGER NOT NULL,
		server_ref TEXT,
		entered_at INTEGER NOT NULL,
		date INTEGER,
		PRIMARY KEY(message_id, folder_id),
		UNIQUE(folder_id, server_ref))`,
	`INSERT INTO message_locations_new(message_id, folder_id, shown, server_ref, entered_at, date)
		SELECT message_id, folder_id, shown, iif(uid IS NULL, NULL, printf('%010d:%010d', coalesce(uidvalidity, 0), uid)), entered_at, date FROM message_locations`,
	`DROP TABLE message_locations`,
	`ALTER TABLE message_locations_new RENAME TO message_locations`,
	`CREATE INDEX message_locations_list ON message_locations(folder_id, shown, date DESC, message_id DESC)`,
	// cursor: the backend's sync position in the folder (NULL: none yet).
	`ALTER TABLE folders ADD COLUMN server_ref TEXT`,
	`ALTER TABLE folders ADD COLUMN cursor TEXT`,
	`UPDATE folders SET server_ref = name, cursor = iif(uidvalidity IS NULL, NULL, printf('%010d:%010d', uidvalidity, coalesce(last_uid, 0)))
		WHERE account_id NOT IN (SELECT id FROM accounts WHERE kind = 'local_archive')`,
	`CREATE UNIQUE INDEX folders_server_ref ON folders(account_id, server_ref)`,
	`ALTER TABLE folders DROP COLUMN uidvalidity`,
	`ALTER TABLE folders DROP COLUMN last_uid`,
	`DROP INDEX messages_gmail`,
	`ALTER TABLE messages RENAME COLUMN gmail_msgid TO server_id`,
	`CREATE INDEX messages_server_id ON messages(account_id, server_id) WHERE server_id IS NOT NULL`,
	// An account's receiving and sending server slots, each a protocol, an
	// endpoint and a sign-in ('' protocol: none, a local archive's). cursor
	// is an account-wide sync position, for backends that keep one.
	`ALTER TABLE accounts RENAME COLUMN imap_host TO recv_host`,
	`ALTER TABLE accounts RENAME COLUMN imap_port TO recv_port`,
	`ALTER TABLE accounts RENAME COLUMN imap_security TO recv_security`,
	`ALTER TABLE accounts RENAME COLUMN auth_type TO recv_auth`,
	`ALTER TABLE accounts RENAME COLUMN smtp_host TO send_host`,
	`ALTER TABLE accounts RENAME COLUMN smtp_port TO send_port`,
	`ALTER TABLE accounts RENAME COLUMN smtp_security TO send_security`,
	`ALTER TABLE accounts ADD COLUMN recv_protocol TEXT NOT NULL DEFAULT 'imap'`,
	`ALTER TABLE accounts ADD COLUMN send_protocol TEXT NOT NULL DEFAULT 'smtp'`,
	`ALTER TABLE accounts ADD COLUMN send_auth TEXT`,
	`UPDATE accounts SET send_auth = recv_auth`,
	`UPDATE accounts SET recv_protocol = '', send_protocol = '' WHERE kind = 'local_archive'`,
	`ALTER TABLE accounts ADD COLUMN cursor TEXT`,
	// What the receiving backend declared once signed in, its
	// backend.Description as JSON (NULL: not seen yet). An IMAP account keeps
	// its identity; the next sign-in records the rest.
	`ALTER TABLE accounts ADD COLUMN features TEXT`,
	`UPDATE accounts SET features = CASE imap_gmail WHEN 1 THEN '{"Identity":"stable"}' WHEN 0 THEN '{"Identity":"location"}' END`,
	`ALTER TABLE accounts DROP COLUMN imap_gmail`,
	// A JMAP receiving slot's session resource path, as a session URL typed
	// in gives it; '' discovers it at /.well-known/jmap.
	`ALTER TABLE accounts ADD COLUMN recv_path TEXT NOT NULL DEFAULT ''`,
}, {
	// subjectThread looks up an account's messages in a date window, and
	// account-scoped search orders by (date DESC, id DESC).
	`CREATE INDEX messages_account_date ON messages(account_id, date DESC, id DESC)`,
}, {
	// Server refusals of an op; attempts counts every send that may have
	// reached the server, and only MaxAttempts refusals give the op up.
	`ALTER TABLE ops ADD COLUMN refusals INTEGER NOT NULL DEFAULT 0`,
}, {
	// Read-only CardDAV address books (ADR 0040): collections cascade from
	// address_books, cards from collections, and emails from cards.
	`CREATE TABLE IF NOT EXISTS address_books (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		preset TEXT NOT NULL DEFAULT '',
		name TEXT NOT NULL DEFAULT '',
		url TEXT NOT NULL,
		auth_type TEXT NOT NULL DEFAULT 'password',
		username TEXT NOT NULL DEFAULT '',
		oauth_client_id TEXT NOT NULL DEFAULT '',
		sort_order INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'ok',
		status_detail TEXT NOT NULL DEFAULT '',
		last_synced_at INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL DEFAULT 0
	)`,
	`CREATE TABLE IF NOT EXISTS address_book_collections (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		address_book_id INTEGER NOT NULL REFERENCES address_books(id) ON DELETE CASCADE,
		href TEXT NOT NULL,
		name TEXT NOT NULL DEFAULT '',
		enabled INTEGER NOT NULL DEFAULT 1,
		sync_token TEXT NOT NULL DEFAULT '',
		sync_gen INTEGER NOT NULL DEFAULT 0,
		card_count INTEGER NOT NULL DEFAULT 0,
		UNIQUE(address_book_id, href)
	)`,
	`CREATE TABLE IF NOT EXISTS address_book_cards (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		collection_id INTEGER NOT NULL REFERENCES address_book_collections(id) ON DELETE CASCADE,
		href TEXT NOT NULL,
		etag TEXT NOT NULL DEFAULT '',
		fn TEXT NOT NULL DEFAULT '',
		org TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '',
		photo BLOB,
		photo_format TEXT NOT NULL DEFAULT '',
		photo_width INTEGER NOT NULL DEFAULT 0,
		photo_height INTEGER NOT NULL DEFAULT 0,
		photo_pending_url TEXT NOT NULL DEFAULT '',
		UNIQUE(collection_id, href)
	)`,
	`CREATE TABLE IF NOT EXISTS address_book_emails (
		card_id INTEGER NOT NULL REFERENCES address_book_cards(id) ON DELETE CASCADE,
		pos INTEGER NOT NULL,
		addr_key TEXT NOT NULL,
		pref INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY(card_id, addr_key)
	)`,
	`CREATE INDEX IF NOT EXISTS address_book_emails_addr ON address_book_emails(addr_key)`,
}, {
	// An address book linked to a mail account goes with it and takes its
	// place in the accounts list (ADR 0040); NULL is a standalone one.
	`ALTER TABLE address_books ADD COLUMN account_id INTEGER REFERENCES accounts(id) ON DELETE CASCADE`,
	`CREATE UNIQUE INDEX address_books_account ON address_books(account_id) WHERE account_id IS NOT NULL`,
}, {
	// Services and MCP servers an agent gateway writes into Options.ExternalDir
	// (ADR 0041): managed_by names it, managed_hash is the entry last applied;
	// file_model is the model the file chooses, read as the default model
	// while it is set; model_info is what the gateway says of each model (its
	// name, its context window).
	`ALTER TABLE model_services ADD COLUMN managed_by TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE model_services ADD COLUMN managed_hash TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE model_services ADD COLUMN file_model TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE mcp_servers ADD COLUMN managed_by TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE mcp_servers ADD COLUMN managed_hash TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE model_services ADD COLUMN model_info TEXT NOT NULL DEFAULT '{}'`,
}, {
	// Send later (ADR 0042): the time the user scheduled the item for, unix
	// milliseconds; NULL for a send of now. send_after holds it too.
	`ALTER TABLE outbox ADD COLUMN send_at INTEGER`,
}, {
	// A draft a program (the Local API, godwit mcp, a plugin or Wit) created or
	// changed; local only, never an IMAP keyword (ADR 0043).
	`ALTER TABLE drafts ADD COLUMN from_program INTEGER NOT NULL DEFAULT 0`,
}, {
	// Taking back a scheduled message copies send_at (Unix milliseconds) to
	// its draft. Queuing the draft again clears it.
	`ALTER TABLE drafts ADD COLUMN scheduled_for INTEGER`,
}, {
	// 期限 (GLOSSARY): the date the sender wants the user's reply by, one per
	// conversation, read as in effect or not like 回复状态 and never cleaned
	// up. due_date is a local calendar day, NULL for a user's "removed" marker;
	// due_time '' is the end of that day. Local only: no IMAP keyword, no
	// cross-device sync, no events_log row.
	`CREATE TABLE thread_deadlines (
		thread_id INTEGER PRIMARY KEY REFERENCES threads(id) ON DELETE CASCADE,
		due_date TEXT,
		due_time TEXT NOT NULL DEFAULT '',
		source TEXT NOT NULL,
		message_id INTEGER REFERENCES messages(id) ON DELETE SET NULL,
		quote TEXT NOT NULL DEFAULT '',
		set_at INTEGER NOT NULL)`,
}, {
	// When a conversation was archived in Godwit: it ends a 期限 the user set
	// before then. Older marks read 0, as archived before any.
	`ALTER TABLE archive_marks ADD COLUMN archived_at INTEGER NOT NULL DEFAULT 0`,
}, {
	// 收到就总结 summarizes a conversation once per newest message: a row says
	// that message was done (outcome done, blocked by 脱敏, or failed for good)
	// or, queued, that the user asked for it among the last 30 days' mail.
	`CREATE TABLE summary_checks (
		message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
		at INTEGER NOT NULL,
		outcome TEXT NOT NULL)`,
}, {
	// Queued also holds mail received while 收到就总结 is chosen; attempts
	// counts the tries that failed in a way that may pass, up to 3.
	`ALTER TABLE summary_checks ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0`,
}, {
	// The meta reply_dates_version a 期限 write or an archive in Godwit moved
	// to: their order, which Unix seconds lose within a second. 0 on rows from
	// before, which compare by set_at and archived_at.
	`ALTER TABLE thread_deadlines ADD COLUMN set_version INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE archive_marks ADD COLUMN archived_version INTEGER NOT NULL DEFAULT 0`,
}, {
	// An image in the draft's body (#812): its Content-ID, shown as
	// cid:<cid> and sent inline in multipart/related. NULL for a file attached.
	`ALTER TABLE draft_attachments ADD COLUMN cid TEXT`,
}, {
	// The mcp role's access scope (ADR 0045), kept on this device: (a, NULL,
	// NULL) is the whole account a, (a, f, NULL) and (a, NULL, l) its chosen
	// folders and labels. Deleting an account, folder or label drops its rows,
	// so the scope only narrows; meta mcp_scoped says it is limited at all.
	`CREATE TABLE mcp_scope (
		account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
		folder_id INTEGER REFERENCES folders(id) ON DELETE CASCADE,
		label_id INTEGER REFERENCES labels(id) ON DELETE CASCADE,
		CHECK (folder_id IS NULL OR label_id IS NULL))`,
	`CREATE UNIQUE INDEX mcp_scope_row ON mcp_scope(account_id, COALESCE(folder_id, 0), COALESCE(label_id, 0))`,
	`CREATE TRIGGER mcp_scope_own_folder BEFORE INSERT ON mcp_scope
		WHEN NEW.folder_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM folders WHERE id = NEW.folder_id AND account_id = NEW.account_id)
		BEGIN SELECT RAISE(ABORT, 'folder of another account'); END`,
}, {
	// Indexes for the counts, lists and scans that read every message row.
	// A partial index serves a query only when its WHERE holds the index's
	// term as written, so the queries spell these terms the same way.
	//
	// Unread mail only: the folder counts read their rows through it, so
	// they scale with unread mail, not all mail.
	`CREATE INDEX messages_unseen ON messages(account_id, thread_id) WHERE instr(flags, '\Seen') = 0`,
	// Starred mail only: the starred thread lists read the threads of their
	// mail from it, and StarredCounts counts its unread part from it. It
	// holds what notPurgedCond reads (id is the rowid) and flags, so neither
	// reads a message row. account_id leads, so one account's starred list
	// reads that account's entries only.
	`CREATE INDEX messages_flagged ON messages(account_id, thread_id, message_id, flags) WHERE instr(flags, '\Flagged') > 0`,
	// Newest threads first across accounts: a unified list walks it and
	// stops at its page instead of sorting every thread.
	`CREATE INDEX threads_last_date ON threads(last_date DESC, id DESC)`,
	// Every message by sender: the contacts gathering, a sender's From
	// headers (a LIKE on from_addr, which no index range serves: it scans
	// this instead of the table) and a contact's newest mail read it alone,
	// not the message rows that inline bodies spread over the file. id after
	// date keeps a sender's mail of one date in id order, as a scan of the
	// table gave it, so a bare column beside max(m.date) keeps the same row.
	`CREATE INDEX messages_from ON messages(from_addr, date, id, account_id, flags)`,
	// The same for mail with a List-Unsubscribe header: a contact's newest
	// list mail. octet_length is answered from the row's header without
	// reading the value, which sits after the bodies, so building this
	// reads no more than messages_from. The last column lets a query answer
	// the term from the index.
	`CREATE INDEX messages_from_list ON messages(from_addr, date, id, account_id, octet_length(list_unsubscribe)) WHERE octet_length(list_unsubscribe) > 0`,
	// Content-ID first: a lookup by Content-ID and GROUP BY cid read the
	// index, not every image.
	`CREATE INDEX signature_images_cid ON signature_images(cid, content_type)`,
}, {
	// Mail bodies in their own table (ADR 0055): scans of messages no
	// longer walk the bodies' pages. messages.body_text and body_html stay
	// and are NULL once a body moved; readers take store.BodyTextSQL and
	// BodyHTMLSQL. No foreign key: the sync writers store the body before
	// its message (store.InsertBodyFirst); messages_bodies_ad deletes it.
	`CREATE TABLE message_bodies (
		message_id INTEGER PRIMARY KEY,
		body_text TEXT,
		body_html TEXT)`,
	// The full-text body comes from the body row that store.InsertBodyFirst
	// stored before the message, else the inline text.
	`DROP TRIGGER messages_ai`,
	`CREATE TRIGGER messages_ai AFTER INSERT ON messages BEGIN
		INSERT INTO messages_fts(rowid, subject, from_addr, body)
		VALUES (new.id, new.subject, new.from_addr, COALESCE((SELECT body_text FROM message_bodies WHERE message_id = new.id), new.body_text));
	END`,
	// It no longer fires on body_text: the move NULLs the inline body and
	// must not empty the index. A body change re-indexes through
	// message_bodies_au.
	`DROP TRIGGER messages_au`,
	`CREATE TRIGGER messages_au AFTER UPDATE OF subject, from_addr ON messages BEGIN
		UPDATE messages_fts SET subject = new.subject, from_addr = new.from_addr,
			body = COALESCE((SELECT body_text FROM message_bodies WHERE message_id = new.id), new.body_text)
		WHERE rowid = old.id;
	END`,
	`CREATE TRIGGER messages_bodies_ad AFTER DELETE ON messages BEGIN
		DELETE FROM message_bodies WHERE message_id = old.id;
	END`,
	// A body stored for a message that exists without an inline text, so
	// messages_ai indexed none. Skipped: a body stored before its message
	// (messages_ai indexes it), and the rows the move and the triggers below
	// insert while the inline body is still set, which the index has.
	`CREATE TRIGGER message_bodies_ai AFTER INSERT ON message_bodies
		WHEN new.body_text <> '' AND (SELECT body_text IS NULL FROM messages WHERE id = new.message_id) BEGIN
		UPDATE messages_fts SET body = new.body_text WHERE rowid = new.message_id;
	END`,
	`CREATE TRIGGER message_bodies_au AFTER UPDATE OF body_text ON message_bodies
		WHEN old.body_text IS NOT new.body_text BEGIN
		UPDATE messages_fts SET body = new.body_text WHERE rowid = new.message_id;
	END`,
	// A body written inline (an older code path, a test) ends in
	// message_bodies at once; a column left NULL keeps the stored value. So
	// no row the move has passed holds a body inline again. It costs a
	// second write of the body, so the sync writers never take this path.
	`CREATE TRIGGER messages_body_move AFTER INSERT ON messages
		WHEN new.body_text IS NOT NULL OR new.body_html IS NOT NULL BEGIN
		INSERT INTO message_bodies(message_id, body_text, body_html) VALUES (new.id, new.body_text, new.body_html)
			ON CONFLICT(message_id) DO UPDATE SET body_text = COALESCE(excluded.body_text, body_text), body_html = COALESCE(excluded.body_html, body_html);
		UPDATE messages SET body_text = NULL, body_html = NULL WHERE id = new.id;
	END`,
	`CREATE TRIGGER messages_body_move_au AFTER UPDATE OF body_text, body_html ON messages
		WHEN new.body_text IS NOT NULL OR new.body_html IS NOT NULL BEGIN
		INSERT INTO message_bodies(message_id, body_text, body_html) VALUES (new.id, new.body_text, new.body_html)
			ON CONFLICT(message_id) DO UPDATE SET body_text = COALESCE(excluded.body_text, body_text), body_html = COALESCE(excluded.body_html, body_html);
		UPDATE messages SET body_text = NULL, body_html = NULL WHERE id = new.id;
		UPDATE messages_fts SET body = (SELECT body_text FROM message_bodies WHERE message_id = new.id)
			WHERE rowid = new.id AND old.body_text IS NOT new.body_text;
	END`,
	// The bodies already stored inline move in the background, in short
	// batches (store.Backfills, core/backfill.go): rewriting them here
	// would hold the first start for minutes on a large mailbox. A
	// database with no mail has nothing to move.
	`INSERT INTO meta(key, value) SELECT 'bodies_move', CASE WHEN EXISTS (SELECT 1 FROM messages) THEN 'pending' ELSE 'done' END`,
}, {
	// HTML bodies stored as zstd frames (ADR 0056). Every plain HTML body
	// written to message_bodies, by any writer, is queued here; the
	// bodies_zstd backfill and then Reclaim compress the queue. seq counts
	// the writes, so a body written while a batch compresses it stays
	// queued.
	`CREATE TABLE message_bodies_plain (
		message_id INTEGER PRIMARY KEY,
		seq INTEGER NOT NULL DEFAULT 0)`,
	// 128: store.zstdMin. The compression's own writes store BLOBs and do
	// not fire them; an upsert's DO UPDATE fires the update trigger.
	`CREATE TRIGGER message_bodies_zstd_ai AFTER INSERT ON message_bodies
		WHEN typeof(new.body_html) = 'text' AND octet_length(new.body_html) >= 128 BEGIN
		INSERT INTO message_bodies_plain(message_id) VALUES (new.message_id)
			ON CONFLICT(message_id) DO UPDATE SET seq = seq + 1;
	END`,
	`CREATE TRIGGER message_bodies_zstd_au AFTER UPDATE OF body_html ON message_bodies
		WHEN typeof(new.body_html) = 'text' AND octet_length(new.body_html) >= 128 BEGIN
		INSERT INTO message_bodies_plain(message_id) VALUES (new.message_id)
			ON CONFLICT(message_id) DO UPDATE SET seq = seq + 1;
	END`,
	// The plain bodies already in message_bodies are fed to the queue in
	// the background, up to the last one the triggers did not see. A
	// database with no mail has nothing to compress.
	`INSERT INTO meta(key, value) SELECT 'bodies_zstd', CASE WHEN EXISTS (SELECT 1 FROM message_bodies) OR EXISTS (SELECT 1 FROM messages) THEN 'pending' ELSE 'done' END`,
	`INSERT INTO meta(key, value) SELECT 'bodies_zstd_end', COALESCE(max(message_id), 0) FROM message_bodies`,
}, {
	// 发件身份 (ADR 0047): the other names and addresses an account sends as
	// (a Gmail send-as address, a shared mailbox, a second name on the same
	// address). signature_id NULL writes with the account's signature;
	// is_default marks the one new mail starts from, none the account's own.
	// A draft's identity_id NULL sends as the account itself.
	`CREATE TABLE identities (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
		name TEXT NOT NULL DEFAULT '',
		email TEXT NOT NULL,
		reply_to TEXT NOT NULL DEFAULT '',
		signature_id INTEGER REFERENCES signatures(id) ON DELETE SET NULL,
		is_default INTEGER NOT NULL DEFAULT 0,
		UNIQUE(account_id, email, name))`,
	`ALTER TABLE drafts ADD COLUMN identity_id INTEGER REFERENCES identities(id) ON DELETE SET NULL`,
}, {
	// An identity shown as a mailbox (ADR 0052): 'off', 'also' (a row of its
	// own besides the inbox) or 'only' (its mail leaves the inbox).
	`ALTER TABLE identities ADD COLUMN mailbox TEXT NOT NULL DEFAULT 'off'`,
	// The Cc address a draft's From choice added for an identity shown as a
	// mailbox ('' none), so switching From takes out only that one.
	`ALTER TABLE drafts ADD COLUMN group_cc TEXT NOT NULL DEFAULT ''`,
}, {
	// The SimpleLogin integration (ADR 0053). simplelogin_mailboxes and
	// simplelogin_aliases cache the user's mailboxes and aliases by
	// SimpleLogin's own ids, replaced at each refresh; an alias's mailboxes
	// are a JSON array of {"ID","Email"}, and reverse_domain is the domain of
	// the reverse alias in its latest activity ('' none): the domains mail
	// from a reverse alias of the user's comes from. last_reply_at is when
	// SimpleLogin last reported a reply through it (Unix seconds; 0 none).
	`CREATE TABLE simplelogin_mailboxes (
		id INTEGER PRIMARY KEY,
		email TEXT NOT NULL,
		is_default INTEGER NOT NULL DEFAULT 0,
		verified INTEGER NOT NULL DEFAULT 0)`,
	`CREATE TABLE simplelogin_aliases (
		id INTEGER PRIMARY KEY,
		email TEXT NOT NULL,
		name TEXT NOT NULL DEFAULT '',
		note TEXT NOT NULL DEFAULT '',
		enabled INTEGER NOT NULL DEFAULT 1,
		pinned INTEGER NOT NULL DEFAULT 0,
		mailboxes TEXT NOT NULL DEFAULT '[]',
		created_at INTEGER NOT NULL DEFAULT 0,
		forwards INTEGER NOT NULL DEFAULT 0,
		replies INTEGER NOT NULL DEFAULT 0,
		blocks INTEGER NOT NULL DEFAULT 0,
		reverse_domain TEXT NOT NULL DEFAULT '',
		last_reply_at INTEGER NOT NULL DEFAULT 0)`,
	`CREATE INDEX simplelogin_aliases_email ON simplelogin_aliases(email)`,
	// The contacts Godwit made or looked up for an alias, by the contact's
	// address (lower case): mail from the alias to contact goes to
	// reverse_alias_address.
	`CREATE TABLE simplelogin_contacts (
		alias_id INTEGER NOT NULL,
		contact TEXT NOT NULL,
		name TEXT NOT NULL DEFAULT '',
		reverse_alias TEXT NOT NULL,
		reverse_alias_address TEXT NOT NULL,
		PRIMARY KEY(alias_id, contact))`,
	// Mail SimpleLogin forwarded, by its headers (or, for mail synced before
	// they were fetched, by its From and To), whether or not the integration
	// is on: the alias it was sent to (lower case), the sender SimpleLogin
	// claims ('' unknown) and the reverse alias it came from. auth_failed:
	// the receiver's authentication failed for its From, so SimpleLogin did
	// not send it; kept here, as the message's security verdict is the
	// user's to change.
	`CREATE TABLE simplelogin_mail (
		message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
		alias TEXT NOT NULL,
		sender_name TEXT NOT NULL DEFAULT '',
		sender_email TEXT NOT NULL DEFAULT '',
		reverse_alias TEXT NOT NULL DEFAULT '',
		auth_failed INTEGER NOT NULL DEFAULT 0)`,
	`CREATE INDEX simplelogin_mail_alias ON simplelogin_mail(alias)`,
	`CREATE INDEX simplelogin_mail_reverse ON simplelogin_mail(reverse_alias)`,
	// A draft sent from an alias (its address, lower case): it leaves from
	// the account's own address, a mailbox of the alias, to the recipients'
	// reverse aliases.
	`CREATE TABLE simplelogin_drafts (
		draft_id INTEGER PRIMARY KEY REFERENCES drafts(id) ON DELETE CASCADE,
		alias TEXT NOT NULL)`,
	// When an alias last sent through Godwit, kept across refreshes: the
	// From menu lists the aliases used last.
	`CREATE TABLE simplelogin_sent (alias TEXT PRIMARY KEY, at INTEGER NOT NULL)`,
}, {
	// The sending server's own username; '' signs in with username.
	`ALTER TABLE accounts ADD COLUMN send_username TEXT NOT NULL DEFAULT ''`,
}, {
	// Mail Apple's private relay forwarded (ADR 0058), by its From: the
	// relay address it came from (replies go there), the sender that
	// address spells out, the sender's display name, the user's alias it
	// was sent to ('' when no To or Cc names one) and whether the
	// receiver's authentication results show Apple's signature (1) or
	// not, or not yet (0). Only verified rows are believed.
	`CREATE TABLE apple_relay_mail (
		message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
		relay TEXT NOT NULL,
		alias TEXT NOT NULL DEFAULT '',
		sender_name TEXT NOT NULL DEFAULT '',
		sender_email TEXT NOT NULL DEFAULT '',
		verified INTEGER NOT NULL DEFAULT 0)`,
	`CREATE INDEX apple_relay_mail_relay ON apple_relay_mail(relay)`,
	`CREATE INDEX apple_relay_mail_alias ON apple_relay_mail(alias)`,
	// A reply sent through a relay alias (its address, lower case; ''
	// when the mail it answers named none): it leaves from the account's
	// own address, the one the alias forwards to, to relay addresses only.
	`CREATE TABLE apple_relay_drafts (
		draft_id INTEGER PRIMARY KEY REFERENCES drafts(id) ON DELETE CASCADE,
		alias TEXT NOT NULL DEFAULT '')`,
}, {
	`ALTER TABLE accounts ADD COLUMN imap_poll_minutes INTEGER NOT NULL DEFAULT 0 CHECK (imap_poll_minutes IN (0, 1, 5, 15))`,
}, {
	// 1: the next sync of this folder must run a full snapshot instead of
	// skipping via CONDSTORE/STATUS or CHANGEDSINCE (after a flags op is given
	// up or a lost Gmail message is re-located in All Mail). Bumping
	// user_version also stops an older release from misreading extended IMAP
	// CONDSTORE folder cursors.
	`ALTER TABLE folders ADD COLUMN snapshot_needed INTEGER NOT NULL DEFAULT 0`,
	// A cursor commit checks for flags hidden by pending writes. Keep this
	// proportional to the queue still to push, independent of op history.
	`CREATE INDEX ops_pending_flags ON ops(account_id, message_id) WHERE kind = 'flags' AND state = 'pending'`,
}, {
	// An attached account (ADR 0066): the account it is shown under in the
	// sidebar, one level deep. NULL: a top-level account; removing the parent
	// makes its children top-level again.
	`ALTER TABLE accounts ADD COLUMN parent_id INTEGER REFERENCES accounts(id) ON DELETE SET NULL`,
}, {
	// messages.date, which every list sorts by, is when the message arrived;
	// sent_at is its Date header. NULL for mail stored before: its date is the
	// Date header's.
	`ALTER TABLE messages ADD COLUMN sent_at INTEGER`,
}, {
	// A draft's format: 'html' (multipart/alternative) or 'plain' (text/plain,
	// format=flowed). An account's compose_format is what its new drafts
	// start in: '' follows Settings.ComposeFormat.
	`ALTER TABLE drafts ADD COLUMN format TEXT NOT NULL DEFAULT 'html'`,
	`ALTER TABLE accounts ADD COLUMN compose_format TEXT NOT NULL DEFAULT ''`,
}, {
	// Unexpunged \Deleted mail (marked by another IMAP client without EXPUNGE):
	// folderTotals checks this partial index so counting a folder still reads
	// no message row when no mail is marked \Deleted.
	`CREATE INDEX IF NOT EXISTS messages_deleted ON messages(account_id, id) WHERE instr(flags, '\Deleted') > 0`,
}, {
	// Server drafts (ADR 0050): 1 keeps the account's drafts in its Drafts
	// folder as well as here.
	`ALTER TABLE accounts ADD COLUMN server_drafts INTEGER NOT NULL DEFAULT 0`,
	// One row per copy of a draft in a Drafts folder that Godwit stored or
	// took over. draft_id NULL: its draft was sent or deleted, so the copy
	// goes. token is the draft's X-Godwit-Draft-ID, message_id_hdr the copy's
	// own Message-ID ('' if it has none) and message_id the local message of a
	// copy taken over from another app; either hides the copy from the mail
	// lists. state: appending (the APPEND may have gone through), stored,
	// failed (refused; tried again at the next revision), gone (another app
	// removed it; pushed again at the next revision) or removed (Godwit
	// deleted it; the row goes once the sync drops the local message). seen:
	// a sync stored the copy here once, so its absence means another app
	// removed it.
	`CREATE TABLE server_drafts (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
		draft_id INTEGER REFERENCES drafts(id) ON DELETE SET NULL,
		token TEXT NOT NULL,
		message_id_hdr TEXT NOT NULL DEFAULT '',
		message_id INTEGER REFERENCES messages(id) ON DELETE SET NULL,
		revision INTEGER NOT NULL,
		folder TEXT NOT NULL,
		server_ref TEXT,
		state TEXT NOT NULL,
		seen INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL)`,
	`CREATE INDEX server_drafts_draft ON server_drafts(draft_id)`,
	`CREATE INDEX server_drafts_account ON server_drafts(account_id, message_id_hdr)`,
}, {
	// OpenPGP through the user's GnuPG (ADR 0046): the secret key an account
	// signs with (its fingerprint; '' none) and its defaults for new drafts,
	// and a draft's own choices, NULL while it follows its account's.
	// openpgp_encrypt is off, auto or on.
	`CREATE TABLE account_openpgp (
		account_id INTEGER PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
		key_fpr TEXT NOT NULL DEFAULT '',
		sign INTEGER NOT NULL DEFAULT 0,
		encrypt INTEGER NOT NULL DEFAULT 0)`,
	`ALTER TABLE drafts ADD COLUMN openpgp_sign INTEGER`,
	`ALTER TABLE drafts ADD COLUMN openpgp_encrypt TEXT`,
}, {
	// When a storage analysis (ADR 0071) last imported all of an account's
	// mail, in Unix seconds; 0 never.
	`ALTER TABLE accounts ADD COLUMN storage_analyzed_at INTEGER NOT NULL DEFAULT 0`,
}, {
	// The cleanup record (ADR 0071): what a delete by AI or a program, a
	// cleanup list the user confirmed, or a Wit triage change did, for
	// UndoCleanup. A batch outlives its mail by 30 days; an item's message
	// may be gone, so it carries what the record shows of it.
	`CREATE TABLE cleanup_batches (
		id INTEGER PRIMARY KEY,
		source TEXT NOT NULL,
		client TEXT NOT NULL DEFAULT '',
		confirmed INTEGER NOT NULL DEFAULT 0,
		action TEXT NOT NULL,
		reason TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL,
		due_at INTEGER NOT NULL DEFAULT 0
	)`,
	`CREATE TABLE cleanup_items (
		batch_id INTEGER NOT NULL REFERENCES cleanup_batches(id) ON DELETE CASCADE,
		message_id INTEGER NOT NULL,
		account_id INTEGER NOT NULL,
		from_addr TEXT NOT NULL DEFAULT '',
		subject TEXT NOT NULL DEFAULT '',
		date INTEGER NOT NULL DEFAULT 0,
		size INTEGER NOT NULL DEFAULT 0,
		folder_id INTEGER NOT NULL DEFAULT 0,
		flags TEXT NOT NULL DEFAULT '',
		after_folder_id INTEGER NOT NULL DEFAULT 0,
		after_flags TEXT NOT NULL DEFAULT '',
		undone INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (batch_id, message_id)
	)`,
	`CREATE INDEX cleanup_items_message ON cleanup_items(message_id)`,
	// Cleanup lists AI proposed for the user to confirm; picked is the ids
	// the MCP card checked (JSON), NULL for as suggested.
	`CREATE TABLE cleanup_lists (
		id INTEGER PRIMARY KEY,
		source TEXT NOT NULL,
		client TEXT NOT NULL DEFAULT '',
		reason TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL,
		batch_id INTEGER NOT NULL DEFAULT 0,
		picked TEXT
	)`,
	`CREATE TABLE cleanup_list_items (
		list_id INTEGER NOT NULL REFERENCES cleanup_lists(id) ON DELETE CASCADE,
		message_id INTEGER NOT NULL,
		suggested INTEGER NOT NULL,
		protected TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (list_id, message_id)
	)`,
}, {
	// A local archive's mail held to be deleted (ADR 0071) waits as a purge
	// of role local, which hides it; no worker claims it, core deletes it at
	// its due_at. Every other op there is still dropped (ADR 0036).
	`DROP TRIGGER ops_local_archive`,
	`CREATE TRIGGER ops_local_archive BEFORE INSERT ON ops
		WHEN (SELECT kind FROM accounts WHERE id = NEW.account_id) = 'local_archive'
			AND NOT (NEW.kind = 'purge' AND json_extract(NEW.payload, '$.role') = 'local')
		BEGIN SELECT RAISE(IGNORE); END`,
}}

// HistoryRowsVersion is the schema version that keeps a conversation's
// messages one row each, PiMessagesVersion the one that keeps them as pi
// messages; Open backs the database up before migrating to either.
const (
	HistoryRowsVersion = 32
	PiMessagesVersion  = 37
)
