package main

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
)

const (
	passwordIterations = 600_000 // PBKDF2-HMAC-SHA256 work factor.
	passwordKeySize    = 32
	passwordWorkers    = 4 // Limit the CPU cost of concurrent Basic Auth requests.
)

// passwordVerifier holds a randomly salted, slow password verifier, not the
// original configured password. Its salt and digest are immutable after startup.
type passwordVerifier struct {
	salt   [16]byte
	digest []byte
	slots  chan struct{}
}

func newPasswordVerifier(password string) (*passwordVerifier, error) {
	v := &passwordVerifier{slots: make(chan struct{}, passwordWorkers)}
	if _, err := rand.Read(v.salt[:]); err != nil {
		return nil, err
	}
	digest, err := pbkdf2.Key(sha256.New, password, v.salt[:], passwordIterations, passwordKeySize)
	if err != nil {
		return nil, err
	}
	v.digest = digest
	return v, nil
}

func (v *passwordVerifier) matches(ctx context.Context, password string) bool {
	if v == nil || ctx.Err() != nil {
		return false
	}
	// Bound concurrent expensive work; disconnected requests need not wait for a slot.
	select {
	case v.slots <- struct{}{}:
		defer func() { <-v.slots }()
	case <-ctx.Done():
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	candidate, err := pbkdf2.Key(sha256.New, password, v.salt[:], passwordIterations, passwordKeySize)
	if err != nil {
		return false
	}
	defer clear(candidate)
	return subtle.ConstantTimeCompare(candidate, v.digest) == 1
}
