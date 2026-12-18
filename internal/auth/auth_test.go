package auth

import (
	"testing"
	"time"
)

func TestPassword(t *testing.T) {
	h, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(h, "correct horse") || CheckPassword(h, "wrong") || CheckPassword("garbage", "x") {
		t.Fatal("password check mismatch")
	}
	h2, _ := HashPassword("correct horse")
	if h == h2 {
		t.Fatal("hashes must be salted")
	}
}

func TestRoles(t *testing.T) {
	if !Allows(RoleAdmin, RoleOperator) || Allows(RoleViewer, RoleOperator) || Allows(RoleOperator, RoleAdmin) {
		t.Fatal("role ordering")
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter(3, time.Minute)
	for i := 0; i < 3; i++ {
		if l.Blocked("ip") {
			t.Fatalf("blocked after %d failures", i)
		}
		l.Fail("ip")
	}
	if !l.Blocked("ip") {
		t.Fatal("should be blocked")
	}
	l.Reset("ip")
	if l.Blocked("ip") {
		t.Fatal("reset should unblock")
	}
}

func TestValidation(t *testing.T) {
	if ValidateUsername("ok_user") != nil || ValidateUsername("bad user") == nil || ValidatePassword("short") == nil {
		t.Fatal("validation")
	}
}
