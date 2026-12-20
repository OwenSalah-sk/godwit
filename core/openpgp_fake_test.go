package core

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/simplelogin/simplelogintest"
	"github.com/godwit-email/godwit/internal/gpg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Fingerprints of the fake gpg's keys.
const (
	fakeAliceFpr = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	fakeBobFpr   = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
	// Mallory's key: the user certified her own user ID, and she added
	// one with her boss's address that no one vouches for.
	fakeMalloryFpr = "CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"
)

// fakeGPG puts on PATH a gpg that answers as a keyring with Alice's secret
// key and Bob's valid public key (bob@example.org), and returns the file
// each run's arguments are written to. It tests what Godwit asks of gpg on
// machines without one; gpgtest covers what a real gpg does.
func fakeGPG(t *testing.T) (log string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake gpg is a shell script")
	}
	dir := t.TempDir()
	log = filepath.Join(dir, "args")
	script := `#!/bin/sh
echo "$@" >> '` + log + `'
case "$*" in
*--version*) echo "gpg (GnuPG) 2.4.0" ;;
*--list-secret-keys*)
	echo "sec:u:255:22:AAAAAAAAAAAAAAAA:1700000000:::u:::scESC:::+:::ed25519:::0:"
	echo "fpr:::::::::` + fakeAliceFpr + `:"
	echo "uid:u::::1700000000::A::Alice <alice@example.com>::::::::::0:" ;;
*--list-keys*)
	case "$*" in *` + fakeMalloryFpr + `*)
		echo "pub:f:255:22:CCCCCCCCCCCCCCCC:1700000000:::-:::scESC::::::ed25519:::0:"
		echo "fpr:::::::::` + fakeMalloryFpr + `:"
		echo "uid:-::::1700000000::C::Boss <boss@example.org>::::::::::0:"
		echo "uid:f::::1700000000::D::Mallory <mallory@example.org>::::::::::0:"
		exit 0 ;;
	esac
	case "$*" in *bob@example.org*)
		echo "pub:f:255:22:BBBBBBBBBBBBBBBB:1700000000:::f:::scESC::::::ed25519:::0:"
		echo "fpr:::::::::` + fakeBobFpr + `:"
		echo "uid:f::::1700000000::B::Bob <bob@example.org>::::::::::0:"
		exit 0 ;;
	esac
	exit 2 ;;
*--encrypt*)
	cat > /dev/null
	echo "-----BEGIN PGP MESSAGE-----"; echo; echo "ZmFrZQ=="; echo "-----END PGP MESSAGE-----" ;;
*--detach-sign*)
	cat > /dev/null
	echo "[GNUPG:] SIG_CREATED D 22 8 00 1700000000 ` + fakeAliceFpr + `" >&2
	echo "-----BEGIN PGP SIGNATURE-----"; echo; echo "ZmFrZQ=="; echo "-----END PGP SIGNATURE-----" ;;
*) exit 2 ;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "gpg"), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH")) // its own gpg first
	return log
}

// A new mail from a SimpleLogin alias is encrypted to the keys of the
// recipients the user wrote to, as the composer checked them, not looked up
// for the reverse aliases it leaves to, which have none: auto would
// otherwise send it unencrypted while the composer said it would encrypt.
func TestOpenPGPEncryptsFromSimpleLoginAlias(t *testing.T) {
	log := fakeGPG(t)
	e, sl, shop := simpleLoginEnv(t)
	e.enableSimpleLogin(t, sl)
	_, err := e.s.SetAccountOpenPGP(bg, e.acc.ID, AccountOpenPGP{Key: fakeAliceFpr, EncryptWhenPossible: true})
	require.NoError(t, err)

	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Subject, d.HTML = []string{"Bob <bob@example.org>"}, "hello", "<p>the secret</p>"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	d, err = e.s.SetDraftSimpleLoginAlias(bg, d.ID, shop, d.Revision)
	require.NoError(t, err)
	require.Equal(t, OpenPGPEncryptAuto, d.OpenPGP.Encrypt)
	keys, err := e.s.OpenPGPRecipientKeys(bg, d.To)
	require.NoError(t, err)
	require.Equal(t, fakeBobFpr, keys[0].Key, "the composer shows it encrypted")

	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	e.sync(t)
	got := e.smtp.Messages()
	require.Len(t, got, 1)
	assert.Equal(t, []string{simplelogintest.ReverseAlias(shop, "bob@example.org")}, got[0].To)
	assert.Contains(t, string(got[0].Data), "multipart/encrypted")
	assert.NotContains(t, string(got[0].Data), "the secret")
	args, err := os.ReadFile(log)
	require.NoError(t, err)
	assert.Contains(t, string(args), "--recipient "+fakeBobFpr)
}

// A good signature by a key the user's trust model vouches for through one
// user ID does not verify mail from the address of another, unvouched one:
// anyone can add a user ID with any address to their own key.
func TestOpenPGPVerifiedNeedsTheSendersUserID(t *testing.T) {
	log := fakeGPG(t)
	g := &gpg.GPG{Path: filepath.Join(filepath.Dir(log), "gpg")}
	r := gpg.Result{Signatures: []gpg.Signature{{Status: gpg.SigGood, KeyID: "CCCCCCCCCCCCCCCC", UserID: "Boss <boss@example.org>",
		Fingerprint: fakeMalloryFpr, PrimaryFingerprint: fakeMalloryFpr, Trust: gpg.TrustFully, TrustModel: "pgp"}}}
	s := &Service{}
	v := s.signatureView(context.Background(), g, r, nil, "boss@example.org")
	assert.Equal(t, OpenPGPUnverified, v.Status)
	assert.True(t, v.MatchesSender, "the key has the address, unvouched")
	v = s.signatureView(context.Background(), g, r, nil, "mallory@example.org")
	assert.Equal(t, OpenPGPVerified, v.Status, "the user ID the user certified")
}

// signatureView inspects every signature in the result (reporting the worst)
// and refuses to mark weak digests (MD5, SHA-1) as verified.
func TestOpenPGPSignatureViewWorstAndWeakHash(t *testing.T) {
	log := fakeGPG(t)
	g := &gpg.GPG{Path: filepath.Join(filepath.Dir(log), "gpg")}
	s := &Service{}
	good := func(hashAlgo int) gpg.Signature {
		return gpg.Signature{Status: gpg.SigGood, KeyID: "CCCCCCCCCCCCCCCC", UserID: "Mallory <mallory@example.org>",
			Fingerprint: fakeMalloryFpr, PrimaryFingerprint: fakeMalloryFpr, Trust: gpg.TrustFully, TrustModel: "pgp", HashAlgo: hashAlgo}
	}
	v := s.signatureView(context.Background(), g, gpg.Result{Signatures: []gpg.Signature{
		good(8),
		{Status: gpg.SigBad, KeyID: "BBBBBBBBBBBBBBBB"},
	}}, nil, "mallory@example.org")
	assert.Equal(t, OpenPGPBad, v.Status, "a bad signature beats an earlier good one")

	v = s.signatureView(context.Background(), g, gpg.Result{Signatures: []gpg.Signature{
		good(8),
		{Status: gpg.SigNoPublicKey, KeyID: "BBBBBBBBBBBBBBBB"},
	}}, nil, "mallory@example.org")
	assert.Equal(t, OpenPGPUnknownKey, v.Status, "an unknown key beats an earlier good one")

	for _, algo := range []int{1, 2} { // MD5, SHA-1
		v = s.signatureView(context.Background(), g, gpg.Result{Signatures: []gpg.Signature{good(algo)}}, nil, "mallory@example.org")
		assert.Equal(t, OpenPGPUnverified, v.Status, "weak hash algo %d must not verify", algo)
		assert.Equal(t, "weak_hash", v.Detail)
	}
	v = s.signatureView(context.Background(), g, gpg.Result{Signatures: []gpg.Signature{good(8)}}, nil, "mallory@example.org")
	assert.Equal(t, OpenPGPVerified, v.Status, "SHA-256 verifies")
}

// A non-full program caller must not move a draft via SetDraftFrom to another
// account whose OpenPGP defaults or missing key lower its protection.
func TestSetDraftFromProgramCannotDowngradeOpenPGP(t *testing.T) {
	fakeGPG(t)
	e := newSendEnv(t, false)
	other := e.addAccount(t, "other@example.com")
	lower := e.addAccount(t, "lower@example.com")
	_, err := e.s.SetAccountOpenPGP(bg, e.acc.ID, AccountOpenPGP{Key: fakeAliceFpr, SignByDefault: true, EncryptWhenPossible: true})
	require.NoError(t, err)
	_, err = e.s.SetAccountOpenPGP(bg, lower.ID, AccountOpenPGP{Key: fakeAliceFpr, SignByDefault: false, EncryptWhenPossible: false})
	require.NoError(t, err)

	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	require.Equal(t, DraftOpenPGP{Sign: true, Encrypt: OpenPGPEncryptAuto}, d.OpenPGP)

	// Moving to an account with no key fails for MCP and plugin/Wit.
	mcp := WithExternalSource(bg, AuditMCP)
	_, err = e.s.SetDraftFrom(mcp, d.ID, other.ID, 0, d.Revision)
	assert.ErrorIs(t, err, ErrOpenPGPDowngrade)
	_, err = e.s.SetDraftFrom(withProgram(bg), d.ID, lower.ID, 0, d.Revision)
	assert.ErrorIs(t, err, ErrOpenPGPDowngrade)

	// Explicitly pinned protection still fails when the target account has no key.
	pinned, err := e.s.SetDraftOpenPGP(bg, d.ID, d.Revision, DraftOpenPGP{Sign: true, Encrypt: OpenPGPEncryptOn})
	require.NoError(t, err)
	_, err = e.s.SetDraftFrom(mcp, pinned.ID, other.ID, 0, pinned.Revision)
	assert.ErrorIs(t, err, ErrOpenPGPDowngrade)
	// Moving a pinned draft to an account that has a key keeps its protection and succeeds.
	moved, err := e.s.SetDraftFrom(mcp, pinned.ID, lower.ID, 0, pinned.Revision)
	require.NoError(t, err)
	assert.Equal(t, DraftOpenPGP{Sign: true, Encrypt: OpenPGPEncryptOn}, moved.OpenPGP)

	// The user's own program over full role may move even to an account with no key.
	full := WithExternalSource(bg, AuditLocalAPI)
	_, err = e.s.SetDraftFrom(full, moved.ID, other.ID, 0, moved.Revision)
	require.NoError(t, err)
}

// enqueue checks ReceiveOnly and attachLimit before invoking gpg, and runs
// gpg sealing outside editMu/pluginsMu/runLedger.hold so other edits proceed.
func TestOpenPGPEnqueueChecksBeforeGPGAndOutsideLocks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake gpg is a shell script")
	}
	log := fakeGPG(t)
	e := newSendEnv(t, false)
	_, err := e.s.SetAccountOpenPGP(bg, e.acc.ID, AccountOpenPGP{Key: fakeAliceFpr, SignByDefault: true})
	require.NoError(t, err)
	// Clear the args log written by SetAccountOpenPGP.
	require.NoError(t, os.WriteFile(log, nil, 0o600))

	d, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	d.To, d.Subject, d.HTML = []string{"bob@example.org"}, "hi", "<p>hello</p>"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)

	// ReceiveOnly fails before gpg is called.
	_, err = e.s.db.Execute(bg, "UPDATE accounts SET receive_only = 1 WHERE id = ?", e.acc.ID)
	require.NoError(t, err)
	err = e.s.Send(bg, d.ID)
	assert.ErrorIs(t, err, ErrReceiveOnly)
	args, _ := os.ReadFile(log)
	assert.Empty(t, string(args), "gpg must not run for ReceiveOnly account")
	_, err = e.s.db.Execute(bg, "UPDATE accounts SET receive_only = 0 WHERE id = ?", e.acc.ID)
	require.NoError(t, err)

	// Over-limit total (attachment == attachLimit plus non-empty HTML) fails before gpg is called.
	big := filepath.Join(t.TempDir(), "big.bin")
	require.NoError(t, os.WriteFile(big, make([]byte, attachLimit), 0o600))
	att, err := e.s.AddAttachment(bg, d.ID, big, false)
	require.NoError(t, err)
	err = e.s.Send(bg, d.ID)
	assert.ErrorIs(t, err, ErrTooLarge)
	args, _ = os.ReadFile(log)
	assert.Empty(t, string(args), "gpg must not run for over-limit message")
	require.NoError(t, e.s.RemoveAttachment(bg, d.ID, att.ID))

	// Replace gpg with one that blocks during --detach-sign until release exists.
	dir := filepath.Dir(log)
	started := filepath.Join(dir, "started")
	release := filepath.Join(dir, "release")
	slow := `#!/bin/sh
case "$*" in
*--version*) echo "gpg (GnuPG) 2.4.0" ;;
*--detach-sign*)
	cat > /dev/null
	echo ok > '` + started + `'
	while [ ! -f '` + release + `' ]; do sleep 0.01; done
	echo "[GNUPG:] SIG_CREATED D 22 8 00 1700000000 ` + fakeAliceFpr + `" >&2
	echo "-----BEGIN PGP SIGNATURE-----"; echo; echo "ZmFrZQ=="; echo "-----END PGP SIGNATURE-----" ;;
*) exit 2 ;;
esac
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "gpg"), []byte(slow), 0o755))

	d2, err := e.s.NewDraft(bg, e.acc.ID, "new", 0)
	require.NoError(t, err)
	sendDone := make(chan error, 1)
	go func() { sendDone <- e.s.Send(bg, d.ID) }()

	require.Eventually(t, func() bool {
		_, err := os.Stat(started)
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)

	// While gpg waits for a passphrase, editing another draft must not block.
	saved := make(chan error, 1)
	go func() {
		d2.Subject = "edited while signing"
		_, err := e.s.SaveDraft(bg, d2)
		saved <- err
	}()
	select {
	case err := <-saved:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		_ = os.WriteFile(release, []byte("go"), 0o600)
		t.Fatal("SaveDraft blocked while gpg was signing")
	}

	require.NoError(t, os.WriteFile(release, []byte("go"), 0o600))
	require.NoError(t, <-sendDone)
}
