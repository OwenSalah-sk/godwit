package store_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/require"
)

// Accounts stored before attached accounts existed read as top-level ones;
// removing a parent account makes its children top-level again (ADR 0066).
func TestMigrationAttachedAccounts(t *testing.T) {
	all := store.Migrations
	i := slices.IndexFunc(all, func(m []string) bool { return strings.Contains(strings.Join(m, "\n"), "parent_id") })
	require.Positive(t, i)
	store.Migrations = all[:i]
	defer func() { store.Migrations = all }()
	path := filepath.Join(t.TempDir(), "attached.db")
	db, err := store.Open(t.Context(), path)
	require.NoError(t, err)
	_, err = db.Execute(t.Context(), "INSERT INTO accounts(id,email) VALUES (1,'me@example.com'), (2,'shared@example.com')")
	require.NoError(t, err)
	require.NoError(t, db.Close())

	store.Migrations = all
	db, err = store.Open(t.Context(), path)
	require.NoError(t, err)
	defer db.Close()
	rows, err := db.Query(t.Context(), "SELECT parent_id FROM accounts ORDER BY id")
	require.NoError(t, err)
	require.Len(t, rows.Values, 2)
	require.Nil(t, rows.Values[0][0])
	require.Nil(t, rows.Values[1][0])

	_, err = db.Execute(t.Context(), "UPDATE accounts SET parent_id = 1 WHERE id = 2")
	require.NoError(t, err)
	_, err = db.Execute(t.Context(), "DELETE FROM accounts WHERE id = 1")
	require.NoError(t, err)
	rows, err = db.Query(t.Context(), "SELECT parent_id FROM accounts WHERE id = 2")
	require.NoError(t, err)
	require.Nil(t, rows.Values[0][0], "ON DELETE SET NULL")
}
