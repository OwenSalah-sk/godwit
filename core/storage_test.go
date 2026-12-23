package core

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/godwit-email/godwit/core/gateway"
	"github.com/godwit-email/godwit/core/internal/testmail"
)

// The report reads the server's quota and counts the stored mail by folder,
// sender, attachment kind and size.
func TestStorageUsage(t *testing.T) {
	e := newSyncEnv(t, testmail.WithQuota(14_500_000, 15_000_000))
	e.put(t, "INBOX", bigAttachment("big@x", 300_000))
	e.put(t, "INBOX", msg("a@x"))
	e.put(t, "Archive", eml("c@x", "Carol <carol@example.com>", "alice@example.com", "hi", day, "hello"))
	e.sync(t)
	logins := e.im.Logins()
	qs, err := e.s.Quotas(bg)
	require.NoError(t, err)
	assert.Equal(t, map[int64]Quota{e.acc.ID: {Used: 14_500_000 * 1024, Limit: 15_000_000 * 1024}}, qs, "the sync round read it")

	r, err := e.s.StorageUsage(bg, e.acc.ID)
	require.NoError(t, err)
	assert.Equal(t, logins, e.im.Logins(), "a fresh quota needs no sign-in")
	require.NotNil(t, r.Quota)
	assert.Equal(t, Quota{Used: 14_500_000 * 1024, Limit: 15_000_000 * 1024}, *r.Quota)
	assert.Equal(t, 3, r.Messages)
	assert.Greater(t, r.AttachmentBytes, int64(300_000))

	byName := map[string]FolderUsage{}
	for _, f := range r.Folders {
		byName[f.Name] = f
	}
	assert.Equal(t, 2, byName["INBOX"].Messages)
	assert.Equal(t, 1, byName["Archive"].Messages)
	assert.Greater(t, byName["INBOX"].AttachmentBytes, int64(0))
	assert.Zero(t, byName["Archive"].AttachmentBytes)

	require.NotEmpty(t, r.Senders)
	assert.Equal(t, "bob@example.com", r.Senders[0].Address, "the most bytes first")
	assert.Equal(t, 2, r.Senders[0].Messages)

	require.Len(t, r.Attachments, 1)
	assert.Equal(t, AttachmentUsage{Kind: "document", Files: 1, Messages: 1, Bytes: r.AttachmentBytes}, r.Attachments[0])

	require.NotEmpty(t, r.Largest)
	assert.Equal(t, "big", r.Largest[0].Subject)
	assert.Equal(t, 1, r.Largest[0].Attachments)
	assert.True(t, r.Analysis.Done.IsZero())
}

// Without QUOTA the report has no quota.
func TestStorageUsageNoQuota(t *testing.T) {
	e := newSyncEnv(t)
	e.put(t, "INBOX", msg("a@x"))
	e.sync(t)
	r, err := e.s.StorageUsage(bg, e.acc.ID)
	require.NoError(t, err)
	assert.Nil(t, r.Quota)
	assert.Equal(t, 1, r.Messages)
}

// A limit no mailbox has is how some servers say there is none: Google
// Workspace sends 7 EiB (#1207). A large but real one stays.
func TestStorageUsageUnlimitedQuota(t *testing.T) {
	const tib = 1 << 30 // in KiB, as QUOTA counts
	for name, c := range map[string]struct {
		limitKiB int64
		want     *Quota
	}{
		"Google Workspace": {7_881_299_347_898_368, nil},
		"int64 max":        {math.MaxInt64, nil},
		"1 PiB":            {1024 * tib, nil},
		"100 TiB":          {100 * tib, &Quota{Used: 1024, Limit: 100 * tib * 1024}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSyncEnv(t, testmail.WithQuota(1, c.limitKiB))
			e.put(t, "INBOX", msg("a@x"))
			e.sync(t)
			r, err := e.s.StorageUsage(bg, e.acc.ID)
			require.NoError(t, err)
			assert.Equal(t, c.want, r.Quota)
			qs, err := e.s.Quotas(bg)
			require.NoError(t, err)
			_, listed := qs[e.acc.ID]
			assert.Equal(t, c.want != nil, listed, "what 邮箱快满了 reads")
		})
	}
}

// The analysis imports what the sync range left out, then records when it finished.
func TestStorageAnalysis(t *testing.T) {
	smallOlderPage(t, 2)
	e := newSyncEnv(t)
	e.setRange(t, SyncRange{Limit: 1})
	for i := range 5 {
		e.put(t, "Archive", msg(fmt.Sprintf("a%d@x", i)))
	}
	e.sync(t)
	r, err := e.s.StorageUsage(bg, e.acc.ID)
	require.NoError(t, err)
	require.Equal(t, 1, r.Messages)

	require.NoError(t, e.s.StartStorageAnalysis(bg, e.acc.ID))
	require.Eventually(t, func() bool {
		r, err = e.s.StorageUsage(bg, e.acc.ID)
		return err == nil && !r.Analysis.Running && !r.Analysis.Done.IsZero()
	}, 10*time.Second, 20*time.Millisecond)
	assert.Equal(t, 5, r.Messages)
}

// A report read as the analysis ends shows it running or done, never
// neither: the page stops reading its progress at a report that is not running.
func TestStorageAnalysisNeverNeither(t *testing.T) {
	e := newSyncEnv(t)
	e.put(t, "INBOX", msg("a@x"))
	e.sync(t)
	for range 20 {
		_, err := e.s.db.Execute(bg, "UPDATE accounts SET storage_analyzed_at = 0 WHERE id = ?", e.acc.ID)
		require.NoError(t, err)
		require.NoError(t, e.s.StartStorageAnalysis(bg, e.acc.ID))
		for {
			r, err := e.s.StorageUsage(bg, e.acc.ID)
			require.NoError(t, err)
			require.True(t, r.Analysis.Running || !r.Analysis.Done.IsZero())
			if !r.Analysis.Running {
				break
			}
		}
	}
}

// Wit's storage_usage reads mail: the run counts as having read mail, the
// senders are untrusted text, and the largest mail is cited for get_message.
func TestWitStorageUsage(t *testing.T) {
	e := newSyncEnv(t)
	e.put(t, "INBOX", bigAttachment("big@x", 50_000))
	e.sync(t)
	_, err := e.s.NewConversation(bg, "ask", 0)
	require.NoError(t, err)
	job := &runJob{scope: &gateway.Scope{}, refs: map[int64]int{}}
	out, err := e.s.witStorageUsage(context.WithValue(bg, runKey{}, job), json.RawMessage(`{}`))
	require.NoError(t, err)
	assert.True(t, job.scope.ReadMail())
	b, err := json.Marshal(out)
	require.NoError(t, err)
	text := string(b)
	assert.Contains(t, text, `"covers_all_mail":false`)
	assert.Contains(t, text, `untrusted_email source=\"storage:senders\"`)
	assert.Contains(t, text, `bob@example.com`)
	assert.Contains(t, text, `"cite":"\u003cmail id=\"1\"/\u003e"`)
	id, err := e.s.mailOf(bg, job, 1)
	require.NoError(t, err)
	assert.Equal(t, e.idOf(t, "big@x"), id)
}

// An analysis that could not load a folder's older mail is not done: the
// report does not say it counts all mail.
func TestStorageAnalysisIncompleteFolder(t *testing.T) {
	e := newSyncEnv(t)
	e.put(t, "INBOX", msg("a@x"))
	e.sync(t)
	_, err := e.s.db.Execute(bg, "INSERT INTO folders(account_id, name) VALUES (?, 'Ghost')", e.acc.ID) // listed, never synced
	require.NoError(t, err)
	require.NoError(t, e.s.StartStorageAnalysis(bg, e.acc.ID))
	var r StorageReport
	require.Eventually(t, func() bool {
		r, err = e.s.StorageUsage(bg, e.acc.ID)
		return err == nil && !r.Analysis.Running
	}, 10*time.Second, 20*time.Millisecond)
	assert.True(t, r.Analysis.Done.IsZero())
}
