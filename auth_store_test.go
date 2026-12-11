package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func authTestSecret(t *testing.T) string {
	t.Helper()
	data := make([]byte, 32)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(data)
}

func authTestStore(t *testing.T) *AuthStore {
	t.Helper()
	store, err := OpenAuthStore(t.TempDir(), 8)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func authTestCode(err error) string {
	var value DomainError
	if errors.As(err, &value) {
		return value.Code
	}
	var pointer *DomainError
	if errors.As(err, &pointer) {
		return pointer.Code
	}
	return ""
}

func TestAuthPBKDF2BlockConstruction(t *testing.T) {
	password := authTestSecret(t)
	salt := []byte(authTestSecret(t))
	for _, iterations := range []int{1, 2, 9} {
		var index [4]byte
		binary.BigEndian.PutUint32(index[:], 1)
		message := append(append([]byte{}, salt...), index[:]...)
		var expected []byte
		for round := 0; round < iterations; round++ {
			mac := hmac.New(sha256.New, []byte(password))
			mac.Write(message)
			message = mac.Sum(nil)
			if round == 0 {
				expected = append([]byte{}, message...)
			} else {
				for i := range expected {
					expected[i] ^= message[i]
				}
			}
		}
		if !bytes.Equal(passwordDigest(password, salt, iterations), expected) {
			t.Fatalf("PBKDF2 mismatch for %d rounds", iterations)
		}
	}
	firstSalt, firstHash, err := passwordRecord(password, 8)
	if err != nil {
		t.Fatal(err)
	}
	secondSalt, secondHash, err := passwordRecord(password, 8)
	if err != nil || firstSalt == secondSalt || firstHash == secondHash {
		t.Fatal("independent password records must have fresh salts and digests")
	}
	store, err := OpenAuthStore(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if store.iterations != 600000 {
		t.Fatal("default password work factor changed")
	}
}

func TestAuthPersistenceProcessLockAndPersistentLoginLock(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenAuthStore(dir, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if other, err := OpenAuthStore(dir, 8); err == nil {
		other.Close()
		t.Fatal("two stores acquired the same process lock")
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	password, wrong := authTestSecret(t), authTestSecret(t)
	owner, err := store.bootstrap("owner-local", password, now)
	if err != nil || !store.Initialized() {
		t.Fatal("bootstrap did not persist an owner", err)
	}
	for i := 0; i < loginFailureThreshold; i++ {
		if _, err := store.authenticate(owner.Code, wrong, now); authTestCode(err) != "unauthorized" {
			t.Fatal("invalid credentials unexpectedly succeeded", err)
		}
	}
	contents, err := os.ReadFile(filepath.Join(dir, "auth.json"))
	if err != nil || bytes.Contains(contents, []byte(password)) || bytes.Contains(contents, []byte(wrong)) {
		t.Fatal("plaintext password material found in account storage")
	}
	info, err := os.Stat(filepath.Join(dir, "auth.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("account storage must be private")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenAuthStore(dir, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if _, err := reopened.authenticate(owner.Code, password, now.Add(time.Minute)); authTestCode(err) != "unauthorized" {
		t.Fatal("restart bypassed persisted login lock", err)
	}
	if user, err := reopened.authenticate(owner.Code, password, now.Add(loginLockDuration+time.Second)); err != nil || user.ID != owner.ID {
		t.Fatal("expired lock did not permit valid credentials", err)
	}
	users, audit, err := reopened.list(owner.ID)
	if err != nil || len(users) != 1 || len(audit) != 7 {
		t.Fatal("account or audit did not survive restart", err)
	}
}

func TestAuthLastAdministratorAndAccountEpoch(t *testing.T) {
	store := authTestStore(t)
	now := time.Now()
	owner, err := store.bootstrap("owner-local", authTestSecret(t), now)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []struct {
		role    string
		enabled bool
	}{{"viewer", true}, {"admin", false}} {
		if _, err := store.update(owner.ID, owner.ID, change.role, "", change.enabled, nil, now); authTestCode(err) != "conflict" {
			t.Fatal("last administrator protection failed", err)
		}
	}
	viewer, err := store.create(owner.ID, "viewer-local", authTestSecret(t), "viewer", "", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.create(viewer.ID, "denied-local", authTestSecret(t), "admin", "", now); authTestCode(err) != "forbidden" {
		t.Fatal("non-admin created an account")
	}
	_, before, _ := store.lookup(viewer.ID)
	if _, err := store.update(owner.ID, viewer.ID, "admin", "", true, nil, now); err != nil {
		t.Fatal(err)
	}
	_, after, _ := store.lookup(viewer.ID)
	if after <= before {
		t.Fatal("role change did not invalidate session epoch")
	}
	if _, err := store.update(owner.ID, owner.ID, "viewer", "", true, nil, now); err != nil {
		t.Fatal("demotion should work with a second active administrator", err)
	}
	if _, err := store.update(viewer.ID, viewer.ID, "admin", "", false, nil, now); authTestCode(err) != "conflict" {
		t.Fatal("second administrator became unprotected after first demotion", err)
	}
}

func TestAuthWriteFailureClosesAccessUntilReopen(t *testing.T) {
	store := authTestStore(t)
	password := authTestSecret(t)
	owner, err := store.bootstrap("owner-local", password, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	store.dir = filepath.Join(store.dir, "missing-directory")
	if _, err := store.authenticate(owner.Code, password, time.Now()); authTestCode(err) != "unavailable" {
		t.Fatal("write failure did not fail authentication closed", err)
	}
	if _, _, err := store.lookup(owner.ID); authTestCode(err) != "unavailable" {
		t.Fatal("store remained usable after uncertain persistence", err)
	}
}

func TestAuthConcurrentBootstrapCreatesExactlyOneOwner(t *testing.T) {
	store := authTestStore(t)
	password := authTestSecret(t)
	var wait sync.WaitGroup
	var mu sync.Mutex
	success := 0
	for i := 0; i < 8; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if _, err := store.bootstrap("owner-local", password, time.Now()); err == nil {
				mu.Lock()
				success++
				mu.Unlock()
			}
		}()
	}
	wait.Wait()
	if success != 1 || len(store.state.Accounts) != 1 {
		t.Fatal("bootstrap is not one-use and atomic")
	}
}

func TestAuthRejectsCorruptStorageAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(`{"schema":1,"accounts":[],"failures":null,"audit":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if store, err := OpenAuthStore(dir, 8); err == nil {
		store.Close()
		t.Fatal("corrupt storage was accepted")
	}
	if err := os.Remove(filepath.Join(dir, "auth.json")); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "account-target")
	if err := os.WriteFile(target, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "auth.json")); err != nil {
		t.Fatal(err)
	}
	if store, err := OpenAuthStore(dir, 8); err == nil {
		store.Close()
		t.Fatal("symlinked account storage was accepted")
	}
}

func TestAuthUnknownAccountAttemptsCannotEvictExistingAccountLock(t *testing.T) {
	store := authTestStore(t)
	now := time.Now().UTC()
	owner, err := store.bootstrap("owner-local", authTestSecret(t), now)
	if err != nil {
		t.Fatal(err)
	}
	store.state.Failures[owner.Code] = authFailures{Count: loginFailureThreshold, LockedUntil: now.Add(loginLockDuration), LastAttempt: now.Add(-time.Hour)}
	for i := 0; i < 2047; i++ {
		store.state.Failures[fmt.Sprintf("unknown-%04d", i)] = authFailures{Count: 1, LastAttempt: now}
	}
	if _, err := store.authenticate("another-unknown", authTestSecret(t), now); authTestCode(err) != "unauthorized" {
		t.Fatal(err)
	}
	if len(store.state.Failures) > 2048 || store.state.Failures[owner.Code].Count != loginFailureThreshold || !now.Before(store.state.Failures[owner.Code].LockedUntil) {
		t.Fatal("unknown-account counter pressure evicted an existing account lock")
	}
}
