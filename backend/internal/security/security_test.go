package security

import "testing"

func TestPasswordRoundTrip(t *testing.T) {
	hash, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(hash, "correct horse battery staple") {
		t.Fatal("valid password rejected")
	}
	if VerifyPassword(hash, "wrong password") {
		t.Fatal("invalid password accepted")
	}
}

func TestVaultAuthenticatedContext(t *testing.T) {
	key := make([]byte, 32)
	v := NewVault(key)
	value, err := v.Encrypt("secret", "account:a")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := v.Decrypt(value, "account:a")
	if err != nil || plain != "secret" {
		t.Fatalf("round trip failed: %q %v", plain, err)
	}
	if _, err := v.Decrypt(value, "account:b"); err == nil {
		t.Fatal("wrong context must fail authentication")
	}
}
