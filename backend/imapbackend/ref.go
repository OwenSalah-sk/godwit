// Package imapbackend is the IMAP protocol backend (ADR 0037): it speaks IMAP,
// with Gmail's extensions, and hands over change sets.
//
// Its 服务器位置 (backend.MessageRef) is UIDVALIDITY:UID, each zero-padded to
// 10 digits, so the refs of one UIDVALIDITY sort as text by UID. Folder
// cursors use UIDVALIDITY:UID, or UIDVALIDITY:UID:HIGHESTMODSEQ:UIDNEXT:EXISTS
// when the server supports CONDSTORE. A folder's backend.FolderRef is its name.
package imapbackend

import (
	"fmt"
	"strconv"
	"strings"
)

// Encode is the server_ref of UID n under validity, or a folder cursor whose
// last seen UID is n.
func Encode(validity, n uint32) string { return fmt.Sprintf("%010d:%010d", validity, n) }

// Decode is Encode's inverse; "" (NULL) and anything malformed decode to 0, 0,
// as the NULL UIDVALIDITY and last_uid of a folder never synced did.
func Decode(ref string) (validity, n uint32) {
	v, u, ok := strings.Cut(ref, ":")
	if !ok {
		return 0, 0
	}
	vv, err1 := strconv.ParseUint(v, 10, 32)
	uu, err2 := strconv.ParseUint(u, 10, 32)
	if err1 != nil || err2 != nil {
		return 0, 0
	}
	return uint32(vv), uint32(uu)
}

// folderCursor is a folder's opaque sync cursor: UIDVALIDITY and highest seen
// UID, plus the CONDSTORE snapshot state (HIGHESTMODSEQ, UIDNEXT, EXISTS) when
// the server supports CONDSTORE and returned a non-zero HIGHESTMODSEQ.
type folderCursor struct {
	validity uint32
	last     uint32
	modseq   uint64
	uidnext  uint32
	count    uint32
}

func encodeFolderCursor(c folderCursor) string {
	base := Encode(c.validity, c.last)
	if c.modseq == 0 {
		return base
	}
	return fmt.Sprintf("%s:%d:%d:%d", base, c.modseq, c.uidnext, c.count)
}

func decodeFolderCursor(ref string) folderCursor {
	parts := strings.Split(ref, ":")
	if len(parts) == 2 {
		v, n := Decode(ref)
		return folderCursor{validity: v, last: n}
	}
	if len(parts) != 5 {
		return folderCursor{}
	}
	v, n := Decode(parts[0] + ":" + parts[1])
	if v == 0 && n == 0 && parts[0] != "0000000000" {
		return folderCursor{}
	}
	m, err1 := strconv.ParseUint(parts[2], 10, 64)
	un, err2 := strconv.ParseUint(parts[3], 10, 32)
	cnt, err3 := strconv.ParseUint(parts[4], 10, 32)
	if err1 != nil || err2 != nil || err3 != nil {
		return folderCursor{validity: v, last: n}
	}
	return folderCursor{validity: v, last: n, modseq: m, uidnext: uint32(un), count: uint32(cnt)}
}

// GmailFeature is the capability of a server with Gmail's IMAP extensions.
const GmailFeature = "X-GM-EXT-1"
