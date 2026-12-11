package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

const defaultPasswordIterations = 600000
const loginFailureThreshold = 5
const loginLockDuration = 15 * time.Minute

// AuthUser contains public account metadata, never password material.
type AuthUser struct {
	ID         string `json:"id"`
	Code       string `json:"code"`
	Role       string `json:"role"`
	LocationID string `json:"locationId"`
	Enabled    bool   `json:"enabled"`
}

type authAccount struct {
	AuthUser
	Salt       string `json:"salt"`
	Digest     string `json:"digest"`
	Iterations int    `json:"iterations"`
	Epoch      uint64 `json:"epoch"`
}

type AccountAudit struct {
	Sequence uint64 `json:"sequence"`
	ActorID  string `json:"actorId"`
	UserID   string `json:"userId"`
	Action   string `json:"action"`
	At       string `json:"at"`
}

type authFailures struct {
	Count       int       `json:"count"`
	LockedUntil time.Time `json:"lockedUntil"`
	LastAttempt time.Time `json:"lastAttempt"`
}

type authDisk struct {
	Schema   int                     `json:"schema"`
	Accounts []authAccount           `json:"accounts"`
	Failures map[string]authFailures `json:"failures"`
	Audit    []AccountAudit          `json:"audit"`
	Sequence uint64                  `json:"sequence"`
}

type AuthStore struct {
	mu         sync.Mutex
	dir        string
	filename   string
	lock       *os.File
	iterations int
	state      authDisk
	closed     bool
	failed     bool
}

var accountCodePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{2,31}$`)

func authProblem(code, message string) error {
	return DomainError{Code: code, Message: message}
}

func secureRandomToken(size int) (string, error) {
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

// passwordDigest implements the PBKDF2 F function for one SHA-256 output block.
// HMAC supplies the PRF; U1 includes the big-endian block index, then all U
// values are XORed. Salts and passwords are runtime inputs, never source defaults.
func passwordDigest(password string, salt []byte, iterations int) []byte {
	prf := hmac.New(sha256.New, []byte(password))
	prf.Write(salt)
	var block [4]byte
	binary.BigEndian.PutUint32(block[:], 1)
	prf.Write(block[:])
	u := prf.Sum(nil)
	derived := append([]byte(nil), u...)
	for i := 1; i < iterations; i++ {
		prf.Reset()
		prf.Write(u)
		u = prf.Sum(u[:0])
		for j := range derived {
			derived[j] ^= u[j]
		}
	}
	return derived
}

func passwordRecord(password string, iterations int) (string, string, error) {
	salt := make([]byte, 24)
	if _, err := rand.Read(salt); err != nil {
		return "", "", err
	}
	digest := passwordDigest(password, salt, iterations)
	return base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(digest), nil
}

func validPassword(password string) bool { return len(password) >= 12 && len(password) <= 128 }

func validRole(role string) bool {
	switch role {
	case "admin", "manager", "warehouse", "cashier", "viewer":
		return true
	}
	return false
}

func rejectSymlink(filename string) error {
	info, err := os.Lstat(filename)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return errors.New("account storage must use regular files")
	}
	return nil
}

func OpenAuthStore(dataDir string, iterations int) (*AuthStore, error) {
	if iterations == 0 {
		iterations = defaultPasswordIterations
	}
	if iterations < 1 || iterations > 10000000 {
		return nil, errors.New("invalid password work factor")
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dataDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("account data directory must be a real directory")
	}
	filename := filepath.Join(dataDir, "auth.json")
	lockname := filepath.Join(dataDir, "auth.lock")
	for _, name := range []string{filename, lockname} {
		if err := rejectSymlink(name); err != nil {
			return nil, err
		}
	}
	lock, err := os.OpenFile(lockname, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, errors.New("account data is already open in another process")
	}
	if err := lock.Chmod(0600); err != nil {
		lock.Close()
		return nil, err
	}
	store := &AuthStore{dir: dataDir, filename: filename, lock: lock, iterations: iterations}
	store.state = authDisk{Schema: 1, Accounts: []authAccount{}, Failures: map[string]authFailures{}, Audit: []AccountAudit{}}
	file, err := os.Open(filename)
	if err == nil {
		defer file.Close()
		fileInfo, statErr := file.Stat()
		if statErr != nil || fileInfo.Size() > 16<<20 {
			store.Close()
			return nil, errors.New("account storage exceeds its size limit or cannot be inspected")
		}
		decoder := json.NewDecoder(io.LimitReader(file, 16<<20))
		decoder.DisallowUnknownFields()
		err = decoder.Decode(&store.state)
		if err == nil {
			var extra any
			if decoder.Decode(&extra) != io.EOF {
				err = errors.New("trailing account storage data")
			}
		}
		if err == nil {
			err = store.validateLoaded()
		}
		if err == nil {
			err = os.Chmod(filename, 0600)
		}
	} else if os.IsNotExist(err) {
		err = nil
	}
	if err != nil {
		store.Close()
		return nil, fmt.Errorf("account storage cannot be opened: %w", err)
	}
	return store, nil
}

func (s *AuthStore) validateLoaded() error {
	if s.state.Schema != 1 || s.state.Failures == nil || len(s.state.Accounts) > 1000 || len(s.state.Audit) > 5000 || len(s.state.Failures) > 2048 {
		return errors.New("invalid account storage format")
	}
	ids, codes := map[string]bool{}, map[string]bool{}
	admins := 0
	for _, account := range s.state.Accounts {
		salt, saltErr := base64.RawStdEncoding.DecodeString(account.Salt)
		digest, digestErr := base64.RawStdEncoding.DecodeString(account.Digest)
		if account.ID == "" || ids[account.ID] || codes[account.Code] || !accountCodePattern.MatchString(account.Code) || !validRole(account.Role) || account.Epoch == 0 || account.Iterations < 1 || account.Iterations > 10000000 || saltErr != nil || digestErr != nil || len(salt) < 16 || len(digest) != sha256.Size {
			return errors.New("invalid persisted account")
		}
		if (account.Role == "cashier" && account.LocationID == "") || (account.Role != "cashier" && account.Role != "viewer" && account.LocationID != "") {
			return errors.New("persisted account has an invalid location scope")
		}
		ids[account.ID], codes[account.Code] = true, true
		if account.Enabled && account.Role == "admin" {
			admins++
		}
	}
	if len(s.state.Accounts) > 0 && admins == 0 {
		return errors.New("account storage has no active administrator")
	}
	for code, failures := range s.state.Failures {
		if !accountCodePattern.MatchString(code) || failures.Count < 0 || failures.Count > loginFailureThreshold {
			return errors.New("invalid persisted login counters")
		}
	}
	return nil
}

func (s *AuthStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.lock != nil {
		unlockErr := syscall.Flock(int(s.lock.Fd()), syscall.LOCK_UN)
		closeErr := s.lock.Close()
		if unlockErr != nil {
			return unlockErr
		}
		return closeErr
	}
	return nil
}

func (s *AuthStore) Initialized() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.state.Accounts) != 0
}

func (s *AuthStore) ready() error {
	if s.closed || s.failed {
		return authProblem("unavailable", "Account storage is unavailable. Restart after checking local storage.")
	}
	return nil
}

func (s *AuthStore) clone() authDisk {
	next := s.state
	next.Accounts = append([]authAccount{}, s.state.Accounts...)
	next.Audit = append([]AccountAudit{}, s.state.Audit...)
	next.Failures = make(map[string]authFailures, len(s.state.Failures))
	for key, value := range s.state.Failures {
		next.Failures[key] = value
	}
	return next
}

func appendAccountAudit(state *authDisk, actorID, userID, action string, now time.Time) {
	state.Sequence++
	state.Audit = append(state.Audit, AccountAudit{Sequence: state.Sequence, ActorID: actorID, UserID: userID, Action: action, At: now.UTC().Format(time.RFC3339Nano)})
	if len(state.Audit) > 5000 {
		state.Audit = append([]AccountAudit{}, state.Audit[len(state.Audit)-5000:]...)
	}
}

func (s *AuthStore) commit(next authDisk) error {
	data, err := json.Marshal(next)
	if err == nil {
		err = rejectSymlink(s.filename)
	}
	var temp *os.File
	if err == nil {
		temp, err = os.CreateTemp(s.dir, ".auth-write-*")
	}
	if temp != nil {
		defer os.Remove(temp.Name())
		if err == nil {
			err = temp.Chmod(0600)
		}
		if err == nil {
			_, err = temp.Write(data)
		}
		if err == nil {
			err = temp.Sync()
		}
		closeErr := temp.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(temp.Name(), s.filename)
		}
		if err == nil {
			var dir *os.File
			dir, err = os.Open(s.dir)
			if err == nil {
				err = dir.Sync()
				closeErr = dir.Close()
				if err == nil {
					err = closeErr
				}
			}
		}
	}
	if err != nil {
		s.failed = true
		return authProblem("unavailable", "Account changes could not be saved. Restart after checking local storage.")
	}
	s.state = next
	return nil
}

func newAccount(code, password, role, location string, iterations int) (authAccount, error) {
	if !accountCodePattern.MatchString(code) {
		return authAccount{}, authProblem("validation", "Account codes use 3–32 lowercase letters, digits, underscores or hyphens.")
	}
	if !validPassword(password) {
		return authAccount{}, authProblem("validation", "Passwords must contain 12–128 bytes.")
	}
	if !validRole(role) || (role == "cashier" && location == "") || (role != "cashier" && role != "viewer" && location != "") {
		return authAccount{}, authProblem("validation", "Choose a valid role and location scope.")
	}
	id, err := secureRandomToken(18)
	if err != nil {
		return authAccount{}, authProblem("unavailable", "Secure random generation is unavailable.")
	}
	salt, digest, err := passwordRecord(password, iterations)
	if err != nil {
		return authAccount{}, authProblem("unavailable", "Secure random generation is unavailable.")
	}
	return authAccount{AuthUser: AuthUser{ID: id, Code: code, Role: role, LocationID: location, Enabled: true}, Salt: salt, Digest: digest, Iterations: iterations, Epoch: 1}, nil
}

func (s *AuthStore) bootstrap(code, password string, now time.Time) (AuthUser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return AuthUser{}, err
	}
	if len(s.state.Accounts) != 0 {
		return AuthUser{}, authProblem("conflict", "This project already has an administrator.")
	}
	account, err := newAccount(code, password, "admin", "", s.iterations)
	if err != nil {
		return AuthUser{}, err
	}
	next := s.clone()
	next.Accounts = append(next.Accounts, account)
	appendAccountAudit(&next, account.ID, account.ID, "account.bootstrap", now)
	if err := s.commit(next); err != nil {
		return AuthUser{}, err
	}
	return account.AuthUser, nil
}

func (s *AuthStore) lookup(id string) (AuthUser, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return AuthUser{}, 0, err
	}
	for _, account := range s.state.Accounts {
		if account.ID == id && account.Enabled {
			return account.AuthUser, account.Epoch, nil
		}
	}
	return AuthUser{}, 0, authProblem("unauthorized", "Sign in to continue.")
}

func (s *AuthStore) authenticate(code, password string, now time.Time) (AuthUser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return AuthUser{}, err
	}
	invalid := authProblem("unauthorized", "Sign-in failed. Check credentials or try again later.")
	if !accountCodePattern.MatchString(code) || len(password) > 128 {
		return AuthUser{}, invalid
	}
	failure := s.state.Failures[code]
	if now.Before(failure.LockedUntil) {
		return AuthUser{}, invalid
	}
	if !failure.LockedUntil.IsZero() {
		failure = authFailures{}
	}
	index := -1
	for i, account := range s.state.Accounts {
		if account.Code == code {
			index = i
		}
	}
	matched := false
	if index >= 0 {
		account := s.state.Accounts[index]
		salt, _ := base64.RawStdEncoding.DecodeString(account.Salt)
		wanted, _ := base64.RawStdEncoding.DecodeString(account.Digest)
		actual := passwordDigest(password, salt, account.Iterations)
		matched = subtle.ConstantTimeCompare(actual, wanted) == 1 && account.Enabled
	} else {
		// Unknown codes still perform the configured KDF work.
		passwordDigest(password, []byte(code), s.iterations)
	}
	next := s.clone()
	userID := ""
	if index >= 0 {
		userID = s.state.Accounts[index].ID
	}
	if !matched {
		failure.Count++
		failure.LastAttempt = now.UTC()
		action := "login.failed"
		if failure.Count >= loginFailureThreshold {
			failure.LockedUntil = now.Add(loginLockDuration).UTC()
			action = "login.locked"
		}
		if _, exists := next.Failures[code]; !exists && len(next.Failures) >= 2048 {
			known := make(map[string]bool, len(next.Accounts))
			for _, account := range next.Accounts {
				known[account.Code] = true
			}
			var oldestCode string
			var oldest time.Time
			for key, entry := range next.Failures {
				if !known[key] && (oldestCode == "" || entry.LastAttempt.Before(oldest)) {
					oldestCode, oldest = key, entry.LastAttempt
				}
			}
			delete(next.Failures, oldestCode)
		}
		next.Failures[code] = failure
		appendAccountAudit(&next, "", userID, action, now)
		if err := s.commit(next); err != nil {
			return AuthUser{}, err
		}
		return AuthUser{}, invalid
	}
	delete(next.Failures, code)
	appendAccountAudit(&next, userID, userID, "login.success", now)
	if err := s.commit(next); err != nil {
		return AuthUser{}, err
	}
	return s.state.Accounts[index].AuthUser, nil
}

func (s *AuthStore) admin(next *authDisk, actorID string) error {
	for _, account := range next.Accounts {
		if account.ID == actorID && account.Enabled && account.Role == "admin" {
			return nil
		}
	}
	return authProblem("forbidden", "Administrator access is required.")
}

func (s *AuthStore) list(actorID string) ([]AuthUser, []AccountAudit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return nil, nil, err
	}
	if err := s.admin(&s.state, actorID); err != nil {
		return nil, nil, err
	}
	users := make([]AuthUser, 0, len(s.state.Accounts))
	for _, account := range s.state.Accounts {
		users = append(users, account.AuthUser)
	}
	sort.Slice(users, func(i, j int) bool { return users[i].Code < users[j].Code })
	return users, append([]AccountAudit{}, s.state.Audit...), nil
}

func (s *AuthStore) create(actorID, code, password, role, location string, now time.Time) (AuthUser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return AuthUser{}, err
	}
	if err := s.admin(&s.state, actorID); err != nil {
		return AuthUser{}, err
	}
	if len(s.state.Accounts) >= 1000 {
		return AuthUser{}, authProblem("validation", "The local account limit has been reached.")
	}
	for _, account := range s.state.Accounts {
		if account.Code == code {
			return AuthUser{}, authProblem("conflict", "That account code is already in use.")
		}
	}
	account, err := newAccount(code, password, role, location, s.iterations)
	if err != nil {
		return AuthUser{}, err
	}
	next := s.clone()
	next.Accounts = append(next.Accounts, account)
	delete(next.Failures, code)
	appendAccountAudit(&next, actorID, account.ID, "account.created", now)
	if err := s.commit(next); err != nil {
		return AuthUser{}, err
	}
	return account.AuthUser, nil
}

func (s *AuthStore) update(actorID, id, role, location string, enabled bool, password *string, now time.Time) (AuthUser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return AuthUser{}, err
	}
	if err := s.admin(&s.state, actorID); err != nil {
		return AuthUser{}, err
	}
	if !validRole(role) || (role == "cashier" && location == "") || (role != "cashier" && role != "viewer" && location != "") {
		return AuthUser{}, authProblem("validation", "Choose a valid role and location scope.")
	}
	next := s.clone()
	index, admins := -1, 0
	for i, account := range next.Accounts {
		if account.ID == id {
			index = i
		}
		if account.Enabled && account.Role == "admin" {
			admins++
		}
	}
	if index < 0 {
		return AuthUser{}, authProblem("not_found", "Account not found.")
	}
	account := &next.Accounts[index]
	if account.Role == "admin" && account.Enabled && admins == 1 && (!enabled || role != "admin") {
		return AuthUser{}, authProblem("conflict", "Keep at least one active administrator.")
	}
	if password != nil {
		if !validPassword(*password) {
			return AuthUser{}, authProblem("validation", "Passwords must contain 12–128 bytes.")
		}
		salt, digest, err := passwordRecord(*password, s.iterations)
		if err != nil {
			return AuthUser{}, authProblem("unavailable", "Secure random generation is unavailable.")
		}
		account.Salt, account.Digest, account.Iterations = salt, digest, s.iterations
		delete(next.Failures, account.Code)
	}
	account.Role, account.LocationID, account.Enabled = role, location, enabled
	account.Epoch++
	appendAccountAudit(&next, actorID, id, "account.updated", now)
	user := account.AuthUser
	if err := s.commit(next); err != nil {
		return AuthUser{}, err
	}
	return user, nil
}

func equalSecret(a, b string) bool {
	left, right := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(left[:], right[:]) == 1 && strings.TrimSpace(b) != ""
}
