// Package owner finds who acts: an account or an anonymous session. The packages store and graph
// both store what an owner does, and must agree on this.
package owner

import "errors"

// ErrGone is the error of an action whose account was deleted, or whose session was deleted or
// merged into an account. The person must not see an action as done that is not stored.
var ErrGone = errors.New("the account does not exist, or the session was merged into one")

// Lock has for each type of owner a query for the account or the open session with the ID $1. It
// holds the row until the action is stored. A merge or a deletion that begins meanwhile waits,
// and then sees the action. An action that has to wait for one of them finds nobody afterwards.
// For a session this needs FOR SHARE: a merge does not change its key, so it would not stop FOR
// KEY SHARE.
var Lock = map[string]string{
	"User":    `SELECT id FROM users WHERE id = $1 FOR KEY SHARE`,
	"Session": `SELECT uuid AS id FROM anonymous_sessions WHERE uuid = $1 AND merged_at IS NULL FOR SHARE`,
}
