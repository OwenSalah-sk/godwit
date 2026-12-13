package core

import (
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

// BenchmarkSyncExternalIdle is one check of the external folder that finds
// nothing new, as the poll makes while no gateway writes: in the state most
// installs are in, with no gateway ever connected.
func BenchmarkSyncExternalIdle(b *testing.B) {
	keyring.MockInit()
	old := externalSyncEvery
	externalSyncEvery = time.Hour // the benchmark checks by hand
	defer func() { externalSyncEvery = old }()
	ctx := b.Context()
	s, err := New(ctx, Options{DataDir: b.TempDir(), ExternalDir: b.TempDir()})
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	s.syncExternal(ctx)
	b.ReportAllocs()
	for b.Loop() {
		s.syncExternal(ctx)
	}
}
