package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

const maxWALRecord = 1024 * 1024

type walRecord struct {
	Sequence uint64  `json:"sequence"`
	At       string  `json:"at"`
	Actor    Actor   `json:"actor"`
	Command  Command `json:"command"`
	Result   Result  `json:"result"`
}

type snapshotEnvelope struct {
	Format   int             `json:"format"`
	Checksum string          `json:"checksum"`
	State    json.RawMessage `json:"state"`
}

type engineStore struct {
	dir  string
	lock *os.File
	wal  *os.File
}

func coreStorageFile(filename string) error {
	info, err := os.Lstat(filename)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("engine storage files must be regular files, not symbolic links")
	}
	return nil
}

func OpenEngine(dataDir string) (*Engine, error) {
	if dataDir == "" {
		return nil, errors.New("engine data directory is required")
	}
	if info, err := os.Lstat(dataDir); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("engine data directory must be a real directory, not a symbolic link")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, fmt.Errorf("create engine directory: %w", err)
	}
	info, err := os.Lstat(dataDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("engine data directory must be a real directory")
	}
	for _, name := range []string{"engine.lock", "engine.wal", "engine.snapshot"} {
		if err := coreStorageFile(filepath.Join(dataDir, name)); err != nil {
			return nil, err
		}
	}
	if err := os.Chmod(dataDir, 0700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dataDir, "engine.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, errors.New("another process owns this engine directory")
	}
	store := &engineStore{dir: dataDir, lock: lock}
	failed := true
	defer func() {
		if failed {
			store.close()
		}
	}()
	state, err := store.readSnapshot()
	if err != nil {
		return nil, err
	}
	store.wal, err = os.OpenFile(filepath.Join(dataDir, "engine.wal"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := store.recover(state); err != nil {
		return nil, err
	}
	if err := validateRecoveredState(state); err != nil {
		return nil, err
	}
	if err := validateBusinessState(state); err != nil {
		return nil, fmt.Errorf("invalid recovered totals: %w", err)
	}
	// Persist newly created directory entries before acknowledging later commits.
	directory, err := os.Open(dataDir)
	if err != nil {
		return nil, err
	}
	err = directory.Sync()
	directory.Close()
	if err != nil {
		return nil, err
	}
	failed = false
	return &Engine{state: state, store: store}, nil
}

func decodeStored(data []byte, target interface{}) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		return err
	}
	var tail interface{}
	if d.Decode(&tail) != io.EOF {
		return errors.New("unexpected data after stored record")
	}
	return nil
}

func (s *engineStore) readSnapshot() (*coreState, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, "engine.snapshot"))
	if errors.Is(err, os.ErrNotExist) {
		return emptyCoreState(), nil
	}
	if err != nil {
		return nil, fmt.Errorf("read snapshot: %w", err)
	}
	var envelope snapshotEnvelope
	if err := decodeStored(data, &envelope); err != nil || envelope.Format != 1 {
		return nil, errors.New("engine snapshot format is corrupt or unsupported")
	}
	sum := sha256.Sum256(envelope.State)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return nil, errors.New("engine snapshot checksum failed")
	}
	state := &coreState{}
	if err := decodeStored(envelope.State, state); err != nil {
		return nil, errors.New("engine snapshot state is corrupt")
	}
	initializeSupplyState(state)
	return state, nil
}

func (s *engineStore) recover(state *coreState) error {
	if _, err := s.wal.Seek(0, io.SeekStart); err != nil {
		return err
	}
	snapshotRevision := state.Revision
	var previous uint64
	first := true
	var offset int64
	for {
		var length [4]byte
		n, err := io.ReadFull(s.wal, length[:])
		if err == io.EOF && n == 0 {
			break
		}
		if err == io.ErrUnexpectedEOF {
			return s.truncateTail(offset)
		}
		if err != nil {
			return err
		}
		size := binary.BigEndian.Uint32(length[:])
		if size == 0 || size > maxWALRecord {
			return fmt.Errorf("invalid WAL frame length at offset %d", offset)
		}
		frame := make([]byte, 32+int(size))
		if _, err := io.ReadFull(s.wal, frame); err == io.EOF || err == io.ErrUnexpectedEOF {
			return s.truncateTail(offset)
		} else if err != nil {
			return err
		}
		sum := sha256.Sum256(frame[32:])
		if !bytes.Equal(sum[:], frame[:32]) {
			return fmt.Errorf("WAL checksum failed at offset %d", offset)
		}
		var record walRecord
		if err := decodeStored(frame[32:], &record); err != nil {
			return fmt.Errorf("invalid committed WAL record at offset %d", offset)
		}
		if first {
			if record.Sequence == snapshotRevision+1 {
				previous = snapshotRevision
			} else if record.Sequence != 1 {
				return errors.New("WAL does not continue the snapshot")
			}
			first = false
		}
		if record.Sequence != previous+1 {
			return errors.New("WAL sequence has a gap or duplicate")
		}
		previous = record.Sequence
		if record.Sequence > snapshotRevision {
			if err := replayRecord(state, record); err != nil {
				return fmt.Errorf("WAL replay failed at revision %d: %w", record.Sequence, err)
			}
		}
		offset += 4 + int64(len(frame))
	}
	_, err := s.wal.Seek(0, io.SeekEnd)
	return err
}

func (s *engineStore) truncateTail(offset int64) error {
	// Only a physically incomplete final frame reaches this branch. Complete
	// checksum failures, invalid lengths and malformed records always fail closed.
	if err := s.wal.Truncate(offset); err != nil {
		return err
	}
	if err := s.wal.Sync(); err != nil {
		return err
	}
	_, err := s.wal.Seek(offset, io.SeekStart)
	return err
}

func replayRecord(s *coreState, record walRecord) error {
	if record.Sequence != s.Revision+1 || record.At == "" || !requestCode.MatchString(record.Command.RequestID) {
		return errors.New("invalid committed command metadata")
	}
	if err := authorize(s, record.Actor, record.Command.Action); err != nil {
		return err
	}
	fingerprint, err := commandFingerprint(record.Actor, record.Command)
	if err != nil {
		return err
	}
	if _, exists := s.Requests[record.Command.RequestID]; exists {
		return errors.New("duplicate committed request identifier")
	}
	result, err := applyCommand(s, record.Actor, record.Command, record.At)
	if err != nil {
		return err
	}
	s.Revision++
	result.Revision = s.Revision
	if result != record.Result {
		return errors.New("committed command result does not match deterministic replay")
	}
	s.Requests[record.Command.RequestID] = requestRecord{record.Actor.ID, fingerprint, result}
	return nil
}

func validateRecoveredState(s *coreState) error {
	if s.Locations == nil || s.Products == nil || s.Suppliers == nil || s.Purchases == nil || s.Transfers == nil || s.Sales == nil || s.Balances == nil || s.Requests == nil || s.AuditScopes == nil {
		return errors.New("recovered state is incomplete")
	}
	if uint64(len(s.Requests)) != s.Revision {
		return errors.New("recovered request history does not match revision")
	}
	ledger := map[string]int64{}
	var last uint64
	for _, m := range s.Movements {
		if m.Sequence <= last || s.Locations[m.LocationID] == nil || s.Products[m.ProductID] == nil {
			return errors.New("recovered movement references are invalid")
		}
		last = m.Sequence
		key := StockKey(m.LocationID, m.ProductID)
		quantity, err := checkedAdd(ledger[key], m.Quantity)
		if err != nil || quantity < 0 {
			return errors.New("recovered stock ledger is invalid")
		}
		ledger[key] = quantity
	}
	for key, quantity := range s.Balances {
		if quantity < 0 || ledger[key] != quantity {
			return errors.New("recovered balances disagree with the stock ledger")
		}
	}
	for key, quantity := range ledger {
		if s.Balances[key] != quantity {
			return errors.New("recovered ledger balance is missing")
		}
	}
	for _, request := range s.Requests {
		if request.Result.Revision == 0 || request.Result.Revision > s.Revision {
			return errors.New("recovered request revision is invalid")
		}
	}
	return nil
}

func (s *engineStore) append(record walRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(data) > maxWALRecord {
		return errors.New("WAL record exceeds limit")
	}
	frame := make([]byte, 36+len(data))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(data)))
	sum := sha256.Sum256(data)
	copy(frame[4:36], sum[:])
	copy(frame[36:], data)
	n, err := s.wal.Write(frame)
	if err != nil {
		return err
	}
	if n != len(frame) {
		return io.ErrShortWrite
	}
	return s.wal.Sync()
}

func (s *engineStore) checkpoint(state *coreState) error {
	if err := coreStorageFile(filepath.Join(s.dir, "engine.snapshot")); err != nil {
		return err
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	encoded, err := json.Marshal(snapshotEnvelope{1, hex.EncodeToString(sum[:]), data})
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".engine-snapshot-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(encoded); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, filepath.Join(s.dir, "engine.snapshot")); err != nil {
		return err
	}
	dir, err := os.Open(s.dir)
	if err != nil {
		return err
	}
	err = dir.Sync()
	dir.Close()
	if err != nil {
		return err
	}
	if err := s.wal.Truncate(0); err != nil {
		return err
	}
	if _, err := s.wal.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return s.wal.Sync()
}

func (s *engineStore) close() error {
	var first error
	if s.wal != nil {
		first = s.wal.Close()
	}
	if s.lock != nil {
		if err := syscall.Flock(int(s.lock.Fd()), syscall.LOCK_UN); first == nil {
			first = err
		}
		if err := s.lock.Close(); first == nil {
			first = err
		}
	}
	return first
}

func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	e.closed = true
	if e.store == nil {
		return nil
	}
	err := e.failure
	if err == nil {
		err = e.store.checkpoint(e.state)
	}
	if closeErr := e.store.close(); err == nil {
		err = closeErr
	}
	return err
}
