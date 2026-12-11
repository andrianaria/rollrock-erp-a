package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestLedgerBenchmarkCountsAndOddTransferBalances(t *testing.T) {
	report, err := measureLedger(57, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Rows) != 5 {
		t.Fatalf("expected five datasets, got %d", len(report.Rows))
	}
	var transactions int64
	for _, row := range report.Rows {
		transactions += row.Transactions
		if !row.Conserved || row.PostingLegs != row.Transactions*2 || row.Seconds <= 0 || row.SampledHeap == 0 {
			t.Fatalf("invalid measured row: %+v", row)
		}
	}
	if transactions != report.Transactions || transactions != 57 {
		t.Fatalf("incorrect count %d", transactions)
	}
	if strings.Contains(formatLedgerReport(report), "TODO") {
		t.Fatal("report contains an unfinished measurement")
	}
}

func TestLedgerBenchmarkWritesMachineReadableReport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "results", "report.md")
	var out bytes.Buffer
	if err := runLedgerBenchmark([]string{"-transactions", "20", "-report", path}, &out); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var report ledgerBenchmarkReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if report.Transactions != 20 || len(report.Rows) != 5 {
		t.Fatal("JSON report lost workload measurements")
	}
	markdown, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(markdown, []byte("journaling and disk synchronization are outside")) {
		t.Fatal("measurement scope must be explicit")
	}
}

func TestLedgerBenchmarkRejectsInvalidCounts(t *testing.T) {
	for _, value := range []string{"0", "9", "-1", strconv.FormatInt(1<<30, 10), "invalid"} {
		var out bytes.Buffer
		if err := runLedgerBenchmark([]string{"-transactions", value, "-report", ""}, &out); err == nil {
			t.Errorf("accepted invalid count %s", value)
		}
	}
}

func TestCLIRejectsNonLocalBinding(t *testing.T) {
	for _, address := range []string{":8080", "0.0.0.0:8080", "example.invalid:8080", "127.0.0.1:invalid", "127.0.0.1:999999"} {
		if _, err := loopbackAddress(address); err == nil {
			t.Errorf("accepted unsafe or invalid address %s", address)
		}
	}
	for _, address := range []string{"127.0.0.1:0", "localhost:8080", "[::1]:8080"} {
		if _, err := loopbackAddress(address); err != nil {
			t.Errorf("rejected local address: %v", err)
		}
	}
}
