package rpcbind_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/rpc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Drafts too big together for one Local API result are all listed a page at
// a time, in ListDrafts' order, none twice and none left out (#1088).
func TestListDraftsPageOverLocalAPI(t *testing.T) {
	e := coretest.New(t, coretest.WithoutAutoSync())
	ctx := t.Context()
	acc := e.AddAccount(t, "alice@example.com")
	ui := dial(t, listen(t, e.Svc), rpc.RoleUI)
	body := "<p>" + strings.Repeat("a", 1<<20) + "</p>"
	for i := range 17 {
		var d core.Draft
		require.NoError(t, ui.Call(ctx, "NewDraft", &d, acc.ID, "new", 0))
		d.Subject, d.HTML = fmt.Sprint("draft ", i), body
		require.NoError(t, ui.Call(ctx, "SaveDraft", &d, d))
	}
	var counts map[int64]int
	require.NoError(t, ui.Call(ctx, "DraftCounts", &counts))
	require.Equal(t, 17, counts[acc.ID])
	var we *rpc.WireError
	require.ErrorAs(t, ui.Call(ctx, "ListDrafts", nil, acc.ID), &we, "the whole list is one result too large")

	want, err := e.Svc.ListDrafts(core.WithUISession(ctx, e.Svc), acc.ID)
	require.NoError(t, err)
	var got []core.Draft
	pages := 0
	for cursor := ""; ; {
		var page core.DraftPage
		require.NoError(t, ui.Call(ctx, "ListDraftsPage", &page, acc.ID, cursor, 0))
		require.NotEmpty(t, page.Drafts)
		got, pages = append(got, page.Drafts...), pages+1
		if cursor = page.NextCursor; cursor == "" {
			break
		}
	}
	assert.Greater(t, pages, 1)
	require.Len(t, got, 17)
	for i := range want {
		assert.Equal(t, want[i].ID, got[i].ID, "#%d in ListDrafts' order", i)
		assert.Equal(t, body, got[i].HTML, "#%d whole", i)
	}

	var d core.Draft
	require.NoError(t, ui.Call(ctx, "GetDraft", &d, got[16].ID))
	assert.Equal(t, body, d.HTML)
}
