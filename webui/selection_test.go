package webui

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/godwit-email/godwit/core/coretest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// selectionCase is a ⌘K case of testdata/selection.json, which the page's
// tests share: html as the editor saves it, its plain text, and selected,
// [start, end) of it in UTF-16 offsets; range is the stored HTML it maps to.
type selectionCase struct {
	Name, HTML, Text, Selected, Range string
	Start, End                        int
}

func selectionCases(t *testing.T) []selectionCase {
	t.Helper()
	b, err := os.ReadFile("testdata/selection.json")
	require.NoError(t, err)
	var cs []selectionCase
	require.NoError(t, json.Unmarshal(b, &cs))
	return cs
}

func TestComposeRewriteSelection(t *testing.T) {
	f, d, llm := witFixture(t, "<p>x</p>")
	for _, c := range selectionCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			u := utf16.Encode([]rune(c.Text))
			require.Equal(t, c.Selected, string(utf16.Decode(u[c.Start:c.End])), "the case itself")
			res, err := f.page.Save(f.ctx(1), ComposeEdit{Body: c.HTML, Revision: f.stored(t, d.ID).Revision})
			require.NoError(t, err)
			st, err := f.page.Load(f.ctx(1))
			require.NoError(t, err)
			text, lo, hi := plainText(st.Body)
			require.Equal(t, c.Text, text)
			from, to := selectionRange(st.Body, lo, hi, c.Start, c.End)
			assert.Equal(t, c.Range, st.Body[from:to])

			if !balanced(c.Range) { // across blocks: no replacement fits, the run still starts
				llm.Script(coretest.Turn{Text: []string{"ok"}})
			} else {
				llm.Script(coretest.Turn{Calls: []coretest.Call{{ID: "c1", Name: "update_selection", Args: `{"html":"Zed"}`}}})
			}
			n := len(f.events(1))
			rs, err := f.page.Rewrite(f.ctx(1), res.Revision, c.Text, c.Start, c.End, "更具体一点")
			require.NoError(t, err, "core's checkSelection")
			require.False(t, rs.Conflict)
			require.NotZero(t, rs.Run)
			if balanced(c.Range) {
				var ap int64
				require.Eventually(t, func() bool {
					for _, ev := range f.events(1)[n:] {
						if ev.Kind == "interrupted" && len(ev.Approvals) == 1 {
							ap = ev.Approvals[0].ID
							return true
						}
					}
					return false
				}, 10*time.Second, 5*time.Millisecond, "events %v", kinds(f.events(1)[n:]))
				bc, err := f.page.Decide(f.ctx(1), ap, true)
				require.NoError(t, err)
				assert.Equal(t, st.Body[:from]+"Zed"+st.Body[to:], bc.Body)
			}
			f.doneAfter(t, n, rs.Run)
		})
	}
}

func TestComposeRewriteSelectionStale(t *testing.T) {
	f, d, llm := witFixture(t, "<p>First para.</p><p>Second para.</p>")
	rev := f.stored(t, d.ID).Revision
	rs, err := f.page.Rewrite(f.ctx(1), rev, "First para.\nSecond para!", 0, 5, "更具体一点")
	require.NoError(t, err)
	assert.Equal(t, RunStart{Revision: rev, Conflict: true}, rs, "another text")
	rs, err = f.page.Rewrite(f.ctx(1), rev-1, "First para.\nSecond para.", 0, 5, "更具体一点")
	require.NoError(t, err)
	assert.True(t, rs.Conflict, "another revision")
	_, err = f.page.Rewrite(f.ctx(1), rev, "First para.\nSecond para.", 5, 5, "更具体一点")
	assert.ErrorIs(t, err, ErrBadSelection)
	_, err = f.page.Rewrite(f.ctx(1), rev, "First para.\nSecond para.", 5, 99, "更具体一点")
	assert.ErrorIs(t, err, ErrBadSelection)
	assert.Zero(t, llm.Requests(), "no run")
	cs, err := draftConversations(t.Context(), f.e.Svc, d.ID)
	require.NoError(t, err)
	assert.Empty(t, cs)
}

func TestPlainTextTableCells(t *testing.T) {
	const body = `<p>Intro</p><table><tbody><tr><th>A</th><th colspan="2">B</th></tr>` +
		`<tr><td></td><td><p>C</p><p>D</p></td><td><p></p></td></tr>` +
		`<tr><td>Tea</td></tr></tbody></table><p>End</p>`
	text, lo, hi := plainText(body)
	require.Equal(t, "Intro\nA\nB\n\nC\nD\n\nTea\nEnd", text)
	from, to := selectionRange(body, lo, hi, 16, 19)
	assert.Equal(t, "Tea", body[from:to])

	t.Run("list inside cell", func(t *testing.T) {
		const listCell = `<table><tbody><tr><td><ul><li><p>X</p></li></ul></td></tr></tbody></table>`
		text, lo, hi := plainText(listCell)
		require.Equal(t, "X", text)
		from, to := selectionRange(listCell, lo, hi, 0, 1)
		assert.Equal(t, "X", listCell[from:to])
	})
}

func TestPlainTextOffsets(t *testing.T) {
	text, lo, hi := plainText(`<p>a😀</p>`)
	assert.Equal(t, "a😀", text)
	assert.Equal(t, []int{3, 4, -1, 8}, lo, "inside the pair: no offset")
	assert.Equal(t, []int{3, 4, -1, 8}, hi)
	text, lo, hi = plainText(`<p>a<b>b</b>c</p>`)
	assert.Equal(t, "abc", text)
	assert.Equal(t, []int{3, 4, 8, 13}, lo, "after a character, before the tags closing it")
	assert.Equal(t, []int{3, 7, 12, 13}, hi, "before a character, after the tags opening it")
}

func TestComposeRewriteSelectionReviewed(t *testing.T) {
	f, d, llm := witFixture(t, "<p>First para.</p><p>Second para.</p>")
	propose := coretest.Turn{Calls: []coretest.Call{{ID: "c1", Name: "update_selection", Args: `{"html":"Second paragraph, rewritten."}`}}}
	llm.Script(propose, coretest.Turn{Text: []string{"改好了。"}})
	rs, err := f.page.Rewrite(f.ctx(1), f.stored(t, d.ID).Revision, "First para.\nSecond para.", 12, 24, "更具体一点")
	require.NoError(t, err)
	require.False(t, rs.Conflict)
	ev := f.waitKind(t, 1, "interrupted")
	assert.Equal(t, rs.Run, ev.Run)
	require.Len(t, ev.Approvals, 1)
	r, err := f.page.Review(f.ctx(1), ev.Approvals[0].ID)
	require.NoError(t, err)
	assert.Equal(t, "update_selection", r.Tool)
	n := len(f.events(1))
	bc, err := f.page.Finish(f.ctx(1), r.Approval, slices.Repeat([]int{1}, r.Changes))
	require.NoError(t, err)
	assert.Equal(t, "<p>First para.</p><p>Second paragraph, rewritten.</p>", bc.Body)
	f.doneAfter(t, n, rs.Run)
}

// Free input after a ⌘K run is Ask: it runs in the draft's Assist
// conversation, not the ⌘K run's own.
func TestComposeAskAfterRewriteRunsAssist(t *testing.T) {
	f, d, llm := witFixture(t, "<p>Hello world</p>")
	llm.Script(coretest.Turn{Text: []string{"no change"}})
	n := len(f.events(1))
	rs, err := f.page.Rewrite(f.ctx(1), f.stored(t, d.ID).Revision, "Hello world", 6, 11, "更具体一点")
	require.NoError(t, err)
	require.False(t, rs.Conflict)
	f.doneAfter(t, n, rs.Run)

	llm.Script(coretest.Turn{Text: []string{"这是 Assist 的回答。"}})
	n = len(f.events(1))
	rs, err = f.page.Ask(f.ctx(1), "更具体一点", nil, "", "", "")
	require.NoError(t, err)
	f.doneAfter(t, n, rs.Run)
	cs, err := draftConversations(t.Context(), f.e.Svc, d.ID)
	require.NoError(t, err)
	var assist, cmdk []string
	for _, c := range cs {
		full, err := f.e.Svc.GetConversation(t.Context(), c.ID)
		require.NoError(t, err)
		for _, turn := range full.Turns {
			if c.Title == "" {
				assist = append(assist, turn.Question)
			} else {
				cmdk = append(cmdk, turn.Question)
			}
		}
	}
	assert.Equal(t, []string{"更具体一点"}, assist, "the free input ran in the Assist conversation")
	assert.Len(t, cmdk, 1, "the ⌘K run kept its own conversation")
}

// ⌘K in a body showing one of the draft's images: the image is no line of
// the text (as the page's toText), the rewrite starts, and the image stays.
func TestComposeRewriteSelectionWithImage(t *testing.T) {
	f, d, llm := witFixture(t, "<p>x</p>")
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, image.NewGray(image.Rect(0, 0, 2, 2))))
	src := filepath.Join(t.TempDir(), "form.png")
	require.NoError(t, os.WriteFile(src, b.Bytes(), 0o600))
	a, err := f.e.Svc.AddAttachment(t.Context(), d.ID, src, true)
	require.NoError(t, err)
	img := `<img src="cid:` + a.ContentID + `"/>`
	res, err := f.page.Save(f.ctx(1), ComposeEdit{Body: "<p>before</p>" + img + "<p>after</p>", Revision: f.stored(t, d.ID).Revision})
	require.NoError(t, err)
	st, err := f.page.Load(f.ctx(1))
	require.NoError(t, err)
	require.Contains(t, st.Body, img)
	text, _, _ := plainText(st.Body)
	require.Equal(t, "before\nafter", text)

	llm.Script(coretest.Turn{Calls: []coretest.Call{{ID: "c1", Name: "update_selection", Args: `{"html":"later"}`}}})
	n := len(f.events(1))
	rs, err := f.page.Rewrite(f.ctx(1), res.Revision, text, 7, 12, "更具体一点")
	require.NoError(t, err)
	require.False(t, rs.Conflict, "the page's text is the stored one")
	var ap int64
	require.Eventually(t, func() bool {
		for _, ev := range f.events(1)[n:] {
			if ev.Kind == "interrupted" && len(ev.Approvals) == 1 {
				ap = ev.Approvals[0].ID
				return true
			}
		}
		return false
	}, 10*time.Second, 5*time.Millisecond, "events %v", kinds(f.events(1)[n:]))
	bc, err := f.page.Decide(f.ctx(1), ap, true)
	require.NoError(t, err)
	assert.Equal(t, "<p>before</p>"+img+"<p>later</p>", bc.Body)
	f.doneAfter(t, n, rs.Run)
}
