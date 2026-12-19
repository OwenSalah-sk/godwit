package core

import (
	"testing"

	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An account is attached to a top-level mail account, one level deep, and
// becomes top-level again when its parent goes (ADR 0066).
func TestAccountParent(t *testing.T) {
	e := newSendEnv(t, false)
	add := func(email string) Account { // another account, on servers of its own
		im := testmail.StartIMAP(t)
		smtpAddr, _ := testmail.StartSMTP(t)
		acc, err := e.s.AddAccount(bg, internalInput(t, im.Addr, smtpAddr, email, false))
		require.NoError(t, err)
		return acc
	}
	parent := e.acc
	admin := add("admin@example.com")
	contact := add("contact@example.com")
	other := add("other@example.com")
	attach := func(acc Account, to int64) (Account, error) {
		return e.s.UpdateAccount(bg, acc.ID, AccountPatch{ParentID: &to})
	}

	got, err := attach(admin, parent.ID)
	require.NoError(t, err)
	assert.Equal(t, parent.ID, got.ParentID)
	_, err = attach(contact, parent.ID)
	require.NoError(t, err, "a parent has several children")

	_, err = attach(other, other.ID)
	assert.ErrorIs(t, err, ErrAccountParent, "not to itself")
	_, err = attach(other, admin.ID)
	assert.ErrorIs(t, err, ErrAccountParent, "not to an attached account")
	_, err = attach(parent, other.ID)
	assert.ErrorIs(t, err, ErrAccountParent, "an account with children stays top-level")
	_, err = attach(other, 999)
	assert.ErrorIs(t, err, ErrAccountNotFound)
	arch, err := e.s.AddLocalArchive(bg, "Old mail")
	require.NoError(t, err)
	_, err = attach(other, arch.ID)
	assert.ErrorIs(t, err, ErrAccountParent, "not to a local archive")
	_, err = attach(arch, parent.ID)
	assert.ErrorIs(t, err, ErrAccountParent, "a local archive stays on its own")

	// Other changes leave the parent as it is.
	name := "Admin"
	got, err = e.s.UpdateAccount(bg, admin.ID, AccountPatch{Alias: &name})
	require.NoError(t, err)
	assert.Equal(t, parent.ID, got.ParentID)

	got, err = attach(contact, 0)
	require.NoError(t, err)
	assert.Zero(t, got.ParentID, "0 detaches it")

	accs, err := e.s.ListAccounts(bg)
	require.NoError(t, err)
	parents := map[int64]int64{}
	for _, a := range accs {
		parents[a.ID] = a.ParentID
	}
	assert.Equal(t, map[int64]int64{parent.ID: 0, admin.ID: parent.ID, contact.ID: 0, other.ID: 0, arch.ID: 0}, parents)

	require.NoError(t, e.s.RemoveAccount(bg, parent.ID))
	got, err = e.s.account(bg, admin.ID)
	require.NoError(t, err)
	assert.Zero(t, got.ParentID, "its parent removed, it is top-level")
}
