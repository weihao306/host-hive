package storage

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"
)

func TestInitializeAuthIsOneTimeAndUsesRequiredCredentialFormat(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	username, password, initialized, err := store.InitializeAuth(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !initialized {
		t.Fatal("first initialization did not create credentials")
	}
	if !regexp.MustCompile(`^[A-Za-z0-9]{8}$`).MatchString(username) {
		t.Errorf("username format invalid: %q", username)
	}
	if !regexp.MustCompile(`^[A-Za-z0-9]{16}$`).MatchString(password) {
		t.Errorf("password format invalid")
	}
	if err := store.Authenticate(context.Background(), username, password); err != nil {
		t.Fatalf("authenticate initial credentials: %v", err)
	}
	if _, _, initialized, err := store.InitializeAuth(context.Background()); err != nil || initialized {
		t.Fatalf("second initialization = %v, %v; want false, nil", initialized, err)
	}
}

func TestResetAuthInvalidatesSessions(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, _, _, err := store.InitializeAuth(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateSession(context.Background(), "session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	username, password, err := store.ResetAuth(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if store.ValidSession(context.Background(), "session") {
		t.Fatal("session should have been revoked")
	}
	if err := store.Authenticate(context.Background(), username, password); err != nil {
		t.Fatalf("authenticate reset credentials: %v", err)
	}
}

func TestResetAuthRequiresInitializedCredentials(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	_, _, err = store.ResetAuth(context.Background())
	if !errors.Is(err, ErrAuthNotInitialized) {
		t.Fatalf("reset error = %v, want %v", err, ErrAuthNotInitialized)
	}
}
