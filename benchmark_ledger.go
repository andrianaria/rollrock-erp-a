package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

type ledgerMeasurement struct {
	Dataset         string  `json:"dataset"`
	Products        int     `json:"products"`
	Transactions    int64   `json:"transactions"`
	PostingLegs     int64   `json:"postingLegs"`
	Seconds         float64 `json:"seconds"`
	TransactionsSec float64 `json:"transactionsPerSecond"`
	SampledHeap     uint64  `json:"sampledHeapBytes"`
	AllocatedBytes  uint64  `json:"allocatedBytes"`
	Collections     uint32  `json:"collections"`
	Conserved       bool    `json:"stockConserved"`
}

type ledgerBenchmarkReport struct {
	Scope        string              `json:"scope"`
	GoVersion    string              `json:"goVersion"`
	Platform     string              `json:"platform"`
	Parallelism  int                 `json:"gomaxprocs"`
	Transactions int64               `json:"transactions"`
	Rows         []ledgerMeasurement `json:"rows"`
}

func runLedgerBenchmark(args []string, output io.Writer) error {
	flags := flag.NewFlagSet("bench", flag.ContinueOnError)
	flags.SetOutput(output)
	count := flags.Int64("transactions", 20_000_000, "Total atomic inventory transfers across all five datasets")
	reportPath := flags.String("report", filepath.Join(".local", "benchmark", "report.md"), "Markdown report path; adjacent JSON is also written")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || *count < 10 || *count > 200_000_000 {
		return errors.New("benchmark transactions must be between ten and two hundred million, without positional arguments")
	}
	report, err := measureLedger(*count, func(name string, completed int64) {
		fmt.Fprintf(output, "Completed %s: %d atomic inventory transfers\n", name, completed)
	})
	if err != nil {
		return err
	}
	markdown := formatLedgerReport(report)
	if *reportPath != "" {
		if err := os.MkdirAll(filepath.Dir(*reportPath), 0700); err != nil {
			return err
		}
		encoded, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(*reportPath, []byte(markdown), 0600); err != nil {
			return err
		}
		jsonPath := *reportPath + ".json"
		if err := os.WriteFile(jsonPath, append(encoded, '\n'), 0600); err != nil {
			return err
		}
		fmt.Fprintln(output, "Reports:", *reportPath, "and", jsonPath)
	}
	_, err = io.WriteString(output, markdown)
	return err
}

func measureLedger(total int64, progress func(string, int64)) (ledgerBenchmarkReport, error) {
	sizes := []int{64, 512, 4096, 16384, 65536}
	names := []string{"compact", "small", "medium", "wide", "dense"}
	report := ledgerBenchmarkReport{
		Scope:     "In-memory atomic two-leg stock transfers through the same ApplyPostings primitive used by the application; HTTP, account authentication, journaling and disk synchronization are outside this measurement.",
		GoVersion: runtime.Version(), Platform: runtime.GOOS + "/" + runtime.GOARCH,
		Parallelism: runtime.GOMAXPROCS(0), Transactions: total,
		Rows: make([]ledgerMeasurement, 0, len(sizes)),
	}
	if total < int64(len(sizes))*2 {
		return report, errors.New("at least two transfers per dataset are required")
	}
	remaining := total
	for index, size := range sizes {
		n := total / int64(len(sizes))
		if index == len(sizes)-1 {
			n = remaining
		}
		remaining -= n
		row, err := measureLedgerDataset(names[index], size, n)
		if err != nil {
			return report, err
		}
		report.Rows = append(report.Rows, row)
		if progress != nil {
			progress(row.Dataset, row.Transactions)
		}
	}
	return report, nil
}

func measureLedgerDataset(name string, products int, transactions int64) (ledgerMeasurement, error) {
	row := ledgerMeasurement{Dataset: name, Products: products, Transactions: transactions, PostingLegs: transactions * 2}
	book := make(map[string]int64, products*2)
	productIDs := make([]string, products)
	for index := range productIDs {
		productIDs[index] = "item-" + strconv.Itoa(index)
		book[StockKey("source", productIDs[index])] = 1000
		book[StockKey("target", productIDs[index])] = 1000
	}
	runtime.GC()
	var before, current runtime.MemStats
	runtime.ReadMemStats(&before)
	row.SampledHeap = before.HeapAlloc
	start := time.Now()
	var postings [2]Posting
	for index := int64(0); index < transactions; index++ {
		// Consecutive forward/reverse pairs use the same product. An odd final
		// transfer is intentionally checked as one unit still at the target.
		product := productIDs[(index/2)%int64(products)]
		from, to := "source", "target"
		if index%2 == 1 {
			from, to = to, from
		}
		postings[0] = Posting{LocationID: from, ProductID: product, Delta: -1}
		postings[1] = Posting{LocationID: to, ProductID: product, Delta: 1}
		if err := ApplyPostings(book, postings[:]); err != nil {
			return row, fmt.Errorf("dataset %s transfer %d: %w", name, index, err)
		}
		if index&65535 == 0 {
			runtime.ReadMemStats(&current)
			if current.HeapAlloc > row.SampledHeap {
				row.SampledHeap = current.HeapAlloc
			}
		}
	}
	row.Seconds = time.Since(start).Seconds()
	runtime.ReadMemStats(&current)
	if current.HeapAlloc > row.SampledHeap {
		row.SampledHeap = current.HeapAlloc
	}
	row.AllocatedBytes = current.TotalAlloc - before.TotalAlloc
	row.Collections = current.NumGC - before.NumGC
	if row.Seconds > 0 {
		row.TransactionsSec = float64(transactions) / row.Seconds
	}
	for index, product := range productIDs {
		wantSource, wantTarget := int64(1000), int64(1000)
		if transactions%2 == 1 && int64(index) == (transactions/2)%int64(products) {
			wantSource--
			wantTarget++
		}
		a, b := book[StockKey("source", product)], book[StockKey("target", product)]
		if a != wantSource || b != wantTarget || a+b != 2000 || a < 0 || b < 0 {
			return row, fmt.Errorf("dataset %s failed exact final balance and conservation checks for item %d", name, index)
		}
	}
	row.Conserved = true
	return row, nil
}

func formatLedgerReport(report ledgerBenchmarkReport) string {
	text := "# Inventory ledger core benchmark\n\n"
	text += report.Scope + "\n\n"
	text += fmt.Sprintf("Runtime: %s on %s; GOMAXPROCS=%d. Total completed transfers: %d. Each transfer has two stock-posting legs.\n\n", report.GoVersion, report.Platform, report.Parallelism, report.Transactions)
	text += "| Dataset | Products | Transfers | Posting legs | Seconds | Transfers/second | Sampled heap MiB | Allocated MiB | Collections | Exact balances and conservation |\n"
	text += "| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |\n"
	for _, row := range report.Rows {
		text += fmt.Sprintf("| %s | %d | %d | %d | %.3f | %.0f | %.2f | %.2f | %d | %t |\n", row.Dataset, row.Products, row.Transactions, row.PostingLegs, row.Seconds, row.TransactionsSec, float64(row.SampledHeap)/(1<<20), float64(row.AllocatedBytes)/(1<<20), row.Collections, row.Conserved)
	}
	text += "\nTiming excludes dataset creation and final invariant checks. Heap is sampled periodically, not an operating-system RSS measurement. Results describe this machine and workload, not a desktop-wide performance guarantee.\n"
	return text
}
