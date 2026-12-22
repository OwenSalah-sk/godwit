package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The Dock hears of a badge only when its label changes, and AppKit keeps the
// label while the tile is away: a returning tile needs it cleared, then set.
func TestRestoreBadge(t *testing.T) {
	for _, n := range []int{0, 1, 12} {
		label, tile := n, 0 // the tile is new and shows no badge
		restoreBadge(func(v int) {
			if v != label {
				label, tile = v, v
			}
		}, n)
		assert.Equal(t, n, tile, "the badge on the returned tile")
	}
}
