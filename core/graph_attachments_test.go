package core

import (
	"context"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/require"
)

func TestGraphAttachmentDuringSync(t *testing.T) {
	e := newOAuthEnv(t, false)
	setFor(t, &oauthConfig, func(string) (auth.OAuthConfig, error) {
		cfg := e.oa.Config("openid", "email", "offline_access", auth.GraphMailReadWrite, auth.GraphMailSend)
		cfg.GraphRead, cfg.GraphSend = auth.GraphMailReadWrite, auth.GraphMailSend
		return cfg, nil
	})
	e.oa.GrantScope("Mail.ReadWrite Mail.Send offline_access")
	srv := testmail.StartGraph(t)
	srv.SetTokenValidator(e.oa.ValidAccess)
	u, err := url.Parse(srv.URL())
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	const email = "alice@outlook.com"
	e.acc, err = e.s.AddAccount(bg, AccountInput{Email: email, Provider: "outlook", OAuthFlowID: e.signIn(t, email),
		Receiving: Server{Protocol: auth.Graph, Host: u.Hostname(), Port: port, Security: SecurityNone, Path: u.Path}})
	require.NoError(t, err)
	srv.Deliver("INBOX", []byte(withAttachments("file@example.com", "file", 1)))
	e.sync(t)
	id := e.rows(t, "SELECT id FROM attachments")[0][0].(int64)
	unlock, err := e.s.lockAccount(bg, e.acc.ID)
	require.NoError(t, err)
	defer unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	path, _, err := e.s.GetAttachment(ctx, id)
	require.NoError(t, err)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "%PDF-1.4\n", string(data))
}

func newGraphAttachmentEnv(t *testing.T) (*oauthAccEnv, *testmail.Graph) {
	t.Helper()
	e := newOAuthEnv(t, false)
	setFor(t, &oauthConfig, func(string) (auth.OAuthConfig, error) {
		cfg := e.oa.Config("openid", "email", "offline_access", auth.GraphMailReadWrite, auth.GraphMailSend)
		cfg.GraphRead, cfg.GraphSend = auth.GraphMailReadWrite, auth.GraphMailSend
		return cfg, nil
	})
	e.oa.GrantScope("Mail.ReadWrite Mail.Send offline_access")
	srv := testmail.StartGraph(t)
	srv.SetTokenValidator(e.oa.ValidAccess)
	u, err := url.Parse(srv.URL())
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	const email = "alice@outlook.com"
	e.acc, err = e.s.AddAccount(bg, AccountInput{Email: email, Provider: "outlook", OAuthFlowID: e.signIn(t, email),
		Receiving: Server{Protocol: auth.Graph, Host: u.Hostname(), Port: port, Security: SecurityNone, Path: u.Path}})
	require.NoError(t, err)
	return e, srv
}

func TestGraphAttachmentSaveReusesCached(t *testing.T) {
	e, srv := newGraphAttachmentEnv(t)
	srv.Deliver("INBOX", []byte(withAttachments("race@example.com", "race", 1)))
	e.sync(t)
	id := e.rows(t, "SELECT id FROM attachments")[0][0].(int64)
	a, err := e.s.loadAttachment(bg, id)
	require.NoError(t, err)

	writeTemp := func(body string) string {
		f, err := store.CreateTemp(e.s.cacheDir(a.accountID))
		require.NoError(t, err)
		_, err = f.WriteString(body)
		require.NoError(t, err)
		require.NoError(t, f.Close())
		return f.Name()
	}
	tmp1 := writeTemp("winner")
	tmp2 := writeTemp("loser")

	p1, err := e.s.saveAttachment(bg, a, tmp1, int64(len("winner")), attachLimit)
	require.NoError(t, err)
	p2, err := e.s.saveAttachment(bg, a, tmp2, int64(len("loser")), attachLimit)
	require.NoError(t, err)
	require.Equal(t, p1, p2)

	got, err := os.ReadFile(p1)
	require.NoError(t, err)
	require.Equal(t, "winner", string(got))
	_, err = os.Stat(tmp2)
	require.True(t, os.IsNotExist(err), "losing temp file should be removed")
}

func TestGraphAttachmentFetcherReusesConn(t *testing.T) {
	e, srv := newGraphAttachmentEnv(t)
	srv.Deliver("INBOX", []byte(withAttachments("two@example.com", "two", 2)))
	e.sync(t)
	rows := e.rows(t, "SELECT id FROM attachments ORDER BY id")
	require.Len(t, rows, 2)
	id0, id1 := rows[0][0].(int64), rows[1][0].(int64)

	var dials int
	setFor(t, &afterAccountRead, func(int64) { dials++ })

	f := e.s.newAttachmentFetcher(bg)
	p0, _, err := f.get(id0)
	require.NoError(t, err)
	require.Equal(t, 1, dials)
	require.NotNil(t, f.conn)
	e.s.locksMu.Lock()
	kept := e.s.kept[e.acc.ID]
	e.s.locksMu.Unlock()
	require.Nil(t, kept, "Graph connection must not be stored in s.kept")

	p1, _, err := f.get(id1)
	require.NoError(t, err)
	require.Equal(t, 1, dials, "second Graph attachment should reuse f.conn")

	require.NoError(t, f.close())
	require.Nil(t, f.conn)

	for _, p := range []string{p0, p1} {
		data, err := os.ReadFile(p)
		require.NoError(t, err)
		require.Equal(t, "%PDF-1.4\n", string(data))
	}
}
