package secure

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
)

func TestPasswordHashAndVerify(t *testing.T) {
	t.Parallel()
	hash, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$") {
		t.Fatalf("unexpected hash format: %s", hash)
	}
	if strings.Contains(hash, "correct horse") {
		t.Fatal("hash contains plaintext password")
	}
	if !VerifyPassword("correct horse battery staple", hash) {
		t.Fatal("correct password rejected")
	}
	if VerifyPassword("wrong password", hash) {
		t.Fatal("wrong password accepted")
	}
	// Two hashes of the same password must differ (random salt).
	h2, _ := HashPassword("correct horse battery staple")
	if h2 == hash {
		t.Fatal("password hashes are not salted")
	}
}

func TestPasswordHashRejectsShort(t *testing.T) {
	t.Parallel()
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("short password accepted")
	}
}

func TestTokens(t *testing.T) {
	t.Parallel()
	a, err := SourceKey()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := SourceKey()
	if len(a) != 32 || a == b {
		t.Fatalf("source key not 32 chars or not unique: %q %q", a, b)
	}
	token, prefix, err := APIKey()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(token, "h6n_") || !strings.HasPrefix(token, prefix) || len(prefix) != 12 {
		t.Fatalf("unexpected API key shape: %q %q", token, prefix)
	}
	if bytes.Equal(HashToken(token), HashToken(prefix)) {
		t.Fatal("token and prefix hashes collided")
	}
}

func TestSecretBox(t *testing.T) {
	t.Parallel()
	key := bytes.Repeat([]byte{7}, 32)
	box, err := NewSecretBox(key)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := box.Encrypt("bot-token-123")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(enc, "bot-token") {
		t.Fatal("ciphertext contains plaintext")
	}
	plain, err := box.Decrypt(enc)
	if err != nil || plain != "bot-token-123" {
		t.Fatalf("roundtrip failed: %q %v", plain, err)
	}
	// Tampering with an authenticated ciphertext must fail.
	raw, _ := base64.RawURLEncoding.DecodeString(enc)
	raw[len(raw)-1] ^= 0xff
	if _, err := box.Decrypt(base64.RawURLEncoding.EncodeToString(raw)); err == nil {
		t.Fatal("tampered ciphertext decrypted")
	}
	other, _ := NewSecretBox(bytes.Repeat([]byte{8}, 32))
	if _, err := other.Decrypt(enc); err == nil {
		t.Fatal("wrong key decrypted ciphertext")
	}
	if empty, err := box.Encrypt(""); err != nil || empty != "" {
		t.Fatalf("empty secret should encode to empty string: %q %v", empty, err)
	}
	if plain, err := box.Decrypt(""); err != nil || plain != "" {
		t.Fatalf("empty ciphertext should decode to empty string: %q %v", plain, err)
	}
}
