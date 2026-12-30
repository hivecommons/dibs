// Package reqid generates the short random identifiers that tie a failed
// request's log line to the error body its caller saw
// (hivecommons/dibs#873).
//
// An ID is pure randomness — never derived from the path, the body or the
// user — so the privacy posture of hivecommons/dibs#762 (no private idea
// IDs in logs) is unchanged: a random handle leaks nothing.
package reqid

import (
	"crypto/rand"
	"encoding/hex"
)

// rawBytes is the entropy behind an ID: 6 random bytes, hex-encoded to the
// 12 characters New returns. That is short enough to read out of a log line
// or a user report, and random enough that concurrent failures on the same
// route never share an ID.
const rawBytes = 6

// New returns a fresh request identifier: 12 lowercase hex characters from
// crypto/rand. It is minted where a request fails and used for both the
// error log line (`req_id`) and the response body (`request_id`), so one
// user report maps to exactly one log line.
func New() string {
	var b [rawBytes]byte
	// crypto/rand.Read never fails and always fills b (Go 1.24+).
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
