package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func coreCrash(t *testing.T, e *Engine) {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.store.close(); err != nil {
		t.Fatal(err)
	}
	e.closed = true
}

func TestCoreWALRestartPreservesReplayAndSnapshots(t *testing.T) {
	dir := t.TempDir()
	e, err := OpenEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := coreSetup(t, e)
	c := coreMakeCommand(t, "stock.adjust", map[string]interface{}{"locationId": f.store, "productId": f.product, "quantity": 8, "reason": "Restart test"}, 0)
	result, err := e.Execute(coreAdmin, c)
	if err != nil {
		t.Fatal(err)
	}
	before := coreView(t, e)
	coreCrash(t, e)
	e, err = OpenEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, coreView(t, e)) {
		t.Fatal("WAL restart changed state, timestamps or ledger")
	}
	r, err := e.Execute(coreAdmin, c)
	if err != nil || !r.Replay || r.Revision != result.Revision {
		t.Fatal("request idempotency did not survive restart")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "engine.wal"))
	if err != nil || info.Size() != 0 {
		t.Fatal("clean close did not compact WAL")
	}
	e, err = OpenEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if !reflect.DeepEqual(before, coreView(t, e)) {
		t.Fatal("snapshot restart changed state")
	}
}

func TestCoreProcessLockRejectsSecondWriterAndReleases(t *testing.T) {
	dir := t.TempDir()
	e, err := OpenEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := OpenEngine(dir); err == nil {
		second.Close()
		t.Fatal("second engine acquired live lock")
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = OpenEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
}

func TestCoreOnlyIncompleteFinalWALFrameIsTruncated(t *testing.T) {
	for _, tail := range [][]byte{{0, 0}, {0, 0, 0, 100, 1, 2, 3}} {
		t.Run(string(rune(len(tail)+'A')), func(t *testing.T) {
			dir := t.TempDir()
			e, err := OpenEngine(dir)
			if err != nil {
				t.Fatal(err)
			}
			coreExecute(t, e, coreAdmin, "location.create", map[string]string{"code": "TAIL", "name": "Tail test", "kind": "store"}, 0)
			before := coreView(t, e)
			coreCrash(t, e)
			path := filepath.Join(dir, "engine.wal")
			info, _ := os.Stat(path)
			f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.Write(tail); err != nil {
				t.Fatal(err)
			}
			f.Close()
			e, err = OpenEngine(dir)
			if err != nil {
				t.Fatal(err)
			}
			after, _ := os.Stat(path)
			if after.Size() != info.Size() || !reflect.DeepEqual(before, coreView(t, e)) {
				t.Fatal("partial tail was not safely removed")
			}
			e.Close()
		})
	}
}

func TestCoreCompleteWALCorruptionFailsClosed(t *testing.T) {
	dir := t.TempDir()
	e, err := OpenEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	coreSetup(t, e)
	coreCrash(t, e)
	path := filepath.Join(dir, "engine.wal")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	first := 36 + int(binary.BigEndian.Uint32(data[:4]))
	if len(data) < first+40 {
		t.Fatal("expected multiple committed frames")
	}
	data[first+38] ^= 1
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if reopened, err := OpenEngine(dir); err == nil {
		reopened.Close()
		t.Fatal("middle committed corruption was ignored")
	}
	unchanged, _ := os.ReadFile(path)
	if !reflect.DeepEqual(data, unchanged) {
		t.Fatal("corrupt committed frame was silently truncated")
	}
}

func TestCoreSnapshotCorruptionFailsClosed(t *testing.T) {
	dir := t.TempDir()
	e, err := OpenEngine(dir)
	if err != nil {
		t.Fatal(err)
	}
	coreSetup(t, e)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "engine.snapshot")
	data, _ := os.ReadFile(path)
	data[len(data)/2] ^= 1
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if reopened, err := OpenEngine(dir); err == nil {
		reopened.Close()
		t.Fatal("corrupt snapshot was accepted")
	}
}

func TestCoreWALWriteFailureIsFailClosedWithoutStateMutation(t *testing.T) {
	e, err := OpenEngine(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	before := e.state.Revision
	if err := e.store.wal.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = e.Execute(coreAdmin, coreMakeCommand(t, "location.create", map[string]string{"code": "FAIL", "name": "Failed write", "kind": "store"}, 0))
	coreErrorCode(t, err, "unavailable")
	if e.state.Revision != before || len(e.state.Locations) != 0 {
		t.Fatal("uncertain write published memory state")
	}
	_, err = e.View(coreAdmin)
	coreErrorCode(t, err, "unavailable")
	e.Close()
}

func TestCoreRejectsSymlinkDataDirectoryWithoutChangingTarget(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "real-directory")
	if err := os.Mkdir(target, 0750); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "linked-directory")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if e, err := OpenEngine(link); err == nil {
		e.Close()
		t.Fatal("symbolic-link data directory was accepted")
	}
	after, _ := os.Stat(target)
	entries, _ := os.ReadDir(target)
	if before.Mode() != after.Mode() || len(entries) != 0 {
		t.Fatal("rejected directory link changed target permissions or created files")
	}
}

func TestCoreRejectsStorageSymlinksWithoutChangingTarget(t *testing.T) {
	for _, name := range []string{"engine.lock", "engine.wal", "engine.snapshot"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dataDir := filepath.Join(root, "data")
			if err := os.Mkdir(dataDir, 0700); err != nil {
				t.Fatal(err)
			}
			// A three-byte WAL-like target would otherwise enter incomplete-tail
			// recovery and be truncated. It must not even be opened as storage.
			target := filepath.Join(root, "unrelated-file")
			original := []byte{0, 0, 1}
			if err := os.WriteFile(target, original, 0640); err != nil {
				t.Fatal(err)
			}
			before, _ := os.Stat(target)
			if err := os.Symlink(target, filepath.Join(dataDir, name)); err != nil {
				t.Fatal(err)
			}
			if e, err := OpenEngine(dataDir); err == nil {
				e.Close()
				t.Fatal("symbolic-link storage file was accepted")
			}
			content, _ := os.ReadFile(target)
			after, _ := os.Stat(target)
			if !reflect.DeepEqual(content, original) || before.Mode() != after.Mode() {
				t.Fatal("rejected storage link changed the unrelated target")
			}
		})
	}
}
