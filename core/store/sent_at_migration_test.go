package store_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/require"
)

// Mail stored before sent_at keeps its place in lists, and has none: its
// date is its Date header's (#1161).
func TestMigrationSentAt(t *testing.T) {
	all := store.Migrations
	i := slices.IndexFunc(all, func(m []string) bool { return strings.Contains(strings.Join(m, "\n"), "ADD COLUMN sent_at") })
	require.Positive(t, i)
	store.Migrations = all[:i]
	defer func() { store.Migrations = all }()
	path := filepath.Join(t.TempDir(), "sent.db")
	db, err := store.Open(t.Context(), path)
	require.NoError(t, err)
	_, err = db.Execute(t.Context(), "INSERT INTO accounts(id,email) VALUES (1,'me@example.com')")
	require.NoError(t, err)
	_, err = db.Execute(t.Context(), "INSERT INTO messages(id,account_id,date) VALUES (1,1,1000)")
	require.NoError(t, err)
	require.NoError(t, db.Close())

	store.Migrations = all
	db, err = store.Open(t.Context(), path)
	require.NoError(t, err)
	defer db.Close()
	rows, err := db.Query(t.Context(), "SELECT date, sent_at FROM messages WHERE id = 1")
	require.NoError(t, err)
	require.Equal(t, int64(1000), store.Int(rows.Values[0][0]))
	require.Nil(t, rows.Values[0][1])
}
