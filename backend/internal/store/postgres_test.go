package store

import (
	"strings"
	"testing"

	"github.com/dynolabs-io/cinova/backend/internal/models"
)

func TestChatOwnerFilter(t *testing.T) {
	// Signed-in users all have an empty session ID, so the session must not be used for them.
	cond, arg := chatOwnerFilter(models.ChatOwner{UserID: "u1"})
	if cond != "user_id = $1" || arg != "u1" {
		t.Fatalf("user: %q %q", cond, arg)
	}
	// Anonymous callers must not see rows that belong to an account.
	cond, arg = chatOwnerFilter(models.ChatOwner{SessionID: "s1"})
	if !strings.Contains(cond, "user_id IS NULL") || !strings.Contains(cond, "session_id = $1") || arg != "s1" {
		t.Fatalf("anonymous: %q %q", cond, arg)
	}
}
