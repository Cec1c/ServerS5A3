package fame

import (
	"strings"
	"testing"
	"time"
)

func TestTokenRoundTripAndIsolation(t *testing.T) {
	now := time.Unix(1700000000, 0)
	signer, err := NewTokenSigner("synthetic-test-key", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := signer.Sign("test-account", "77", "Test Hero", now)
	if err != nil {
		t.Fatal(err)
	}
	got, err := signer.Verify(tok, now)
	if err != nil || got.CharacterID != "77" || got.AccountID != "test-account" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err = signer.Verify(tok, now.Add(61*time.Second)); err != ErrTokenExpired {
		t.Fatal("expired token accepted", err)
	}
	other, _ := NewTokenSigner("different-key", time.Minute)
	if _, err = other.Verify(tok, now); err == nil {
		t.Fatal("foreign token accepted")
	}
	for _, bad := range []string{"", tok + ".extra", "x" + tok, strings.Replace(tok, ".", ".x", 1)} {
		if _, err = signer.Verify(bad, now); err == nil {
			t.Fatal("tampered token accepted")
		}
	}
	randomA, _ := NewTokenSigner("", 0)
	randomB, _ := NewTokenSigner("", 0)
	rt, _ := randomA.Sign("test", "1", "", now)
	if _, err = randomB.Verify(rt, now); err == nil {
		t.Fatal("random process keys reused")
	}
	if _, err = signer.Sign("", "77", "", now); err == nil {
		t.Fatal("missing identity accepted")
	}
}
