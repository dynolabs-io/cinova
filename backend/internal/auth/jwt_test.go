package auth

import "testing"

func TestTokensIssuedTogetherDiffer(t *testing.T) {
	s := NewJWTService("secret", 900, 3600)
	first, err := s.GenerateRefreshToken(userID, "", false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.GenerateRefreshToken(userID, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("equal refresh tokens: storing the second one would fail")
	}
	if c, err := s.ValidateToken(second); err != nil || c.UserID != userID || c.Kind != TokenKindRefresh {
		t.Fatalf("claims = %+v, %v", c, err)
	}
}
