package main

import (
	"bytes"
	"context"
	"testing"
)

func TestPasswordVerifier(t *testing.T) {
	const password = "a-long-test-password"
	first, err := newPasswordVerifier(password)
	if err != nil {
		t.Fatal(err)
	}
	second, err := newPasswordVerifier(password)
	if err != nil {
		t.Fatal(err)
	}
	if first.salt == second.salt || bytes.Equal(first.digest, second.digest) {
		t.Fatal("identical passwords must have distinct salted verifiers")
	}
	if !first.matches(context.Background(), password) || !second.matches(context.Background(), password) {
		t.Fatal("valid password rejected")
	}
	if first.matches(context.Background(), "a-long-test-passworD") || first.matches(context.Background(), "") {
		t.Fatal("wrong password accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if first.matches(ctx, password) {
		t.Fatal("cancelled request accepted")
	}
	if (*passwordVerifier)(nil).matches(context.Background(), password) {
		t.Fatal("unconfigured verifier accepted a password")
	}
}
