# Local validation record

Validated on 11 December 2026 using Go 1.24.5 on macOS arm64. Native execution
was tested locally; Linux amd64 was cross-compiled, not executed on a Linux
desktop. These results describe this source edition, not an external program's
acceptance decision or complete parity with earlier service editions.

## Offline build and automated checks

`./scripts/check-offline.sh` passed. Its import-graph check found only the project
root and Go standard-library packages. All 38 Go test functions passed, followed
by native and Linux amd64 builds. Modules, proxies, checksum services, automatic
toolchain downloads, Go workspace files and CGo were disabled. No `go.mod`,
`go.sum`, vendor tree, external helper source or frontend dependency installation
is required. The toolchain must already be installed. A separate standard-library
`go vet ./...` check also passed with downloads and CGo disabled.

The suite exercises atomic stock postings, insufficient-stock rollback, integer
bounds, purchase receipts, transfers and cancellations, original-price returns,
role/location restrictions, request replay, stale versions, concurrent sales,
WAL and snapshot integrity, exclusive writers, login lockouts, account changes,
Host/Origin/CSRF boundaries, strict JSON and safe CSV exports. Test credentials
and command IDs are generated at runtime, not distributed as working accounts.

## Actual process and browser checks

Six checks against the native executable passed: loopback startup and first-run
setup; single-commit HTTP retry with changed-payload rejection; SIGKILL followed
by exact journal recovery and retained accounts; authenticated stock CSV export;
graceful shutdown followed by snapshot recovery; and logout followed by rejection
of protected requests. All test accounts and business data were disposable and
remain outside this source distribution.

Twenty general browser workflow checks passed: setup, optional sample inventory, catalog,
locations/suppliers, adjustments/counts, partial purchase receiving, partial
transfer receiving and cancellation, discounted sales and returns, captured
version conflicts, CSV download, scoped accounts, all pages at a 390-pixel
viewport, lost-response retries without duplicate stock, dirty-dialog keyboard
handling, untrusted text rendering and a forged viewer mutation rejected by the
backend. Five additional targeted browser checks passed for draft/submitted purchase
cancellation, hiding cancellation after a partial receipt, stale cancellation
reload, and preservation of partial-transfer cancellation. Seven JavaScript
files passed syntax checks. No page exceptions or
external browser requests occurred. Expected rejected requests and one simulated
network failure were part of those checks, not successful business operations.
The browser tooling used for validation is not a runtime dependency or bundled
source package.

## Measured ledger component benchmark

Command: `./scripts/bench.sh -transactions 20000000`.

Exactly twenty million atomic two-leg stock transfers completed across five
product-set sizes, using the application's `ApplyPostings` primitive. All exact
final balances and conservation checks passed. Runtime: Go 1.24.5,
`darwin/arm64`, `GOMAXPROCS=4`, `GOMEMLIMIT=512MiB` (a runtime target, not a hard
process cap).

**This is an in-memory ledger component benchmark. It excludes HTTP,
authentication, business command validation, WAL writes, fsync and snapshots. It
does not demonstrate twenty million durable ERP transactions or a durable
workspace containing twenty million records.**

| Products | Transfers | Seconds | Transfers/second | Sampled heap MiB | Exact balances |
| ---: | ---: | ---: | ---: | ---: | --- |
| 64 | 4,000,000 | 1.356 | 2,949,618 | 3.60 | Passed |
| 512 | 4,000,000 | 1.438 | 2,780,691 | 3.78 | Passed |
| 4,096 | 4,000,000 | 1.437 | 2,783,936 | 3.84 | Passed |
| 16,384 | 4,000,000 | 1.587 | 2,520,964 | 6.13 | Passed |
| 65,536 | 4,000,000 | 1.667 | 2,399,838 | 23.41 | Passed |

Timing excludes creation and final validation. Heap is periodically sampled Go
heap, not peak operating-system RSS. Reproduce these measurements on another
machine before drawing performance conclusions. Generated reports belong in
`.local/benchmark/` and are excluded from source archives.

## Source inventory and handover

The edition contains 4,558 nonblank application lines across 27 Go, browser
and shell files, plus 1,322 nonblank test lines across 5 Go files
(5,880 combined). This is a simple nonblank-line inventory, **not** a
comment-stripped source-code metric. Documentation, licenses, dependencies,
cache files, compiled binaries and generated reports are excluded from this count.

Source review found no prior organization/helper identity, personal contact
fixtures, supplied passwords, private settings or copied legacy assets in this
edition. Runtime password handling and request hashes are application logic,
not distributed credentials or device fingerprint records. The source-only ZIP
is created from the reviewed Git tree and excludes local data, installed
packages, caches, generated reports, compiled binaries and repository history.
See [PROVENANCE](PROVENANCE.md) and [LICENSE](LICENSE) for the exact included
source and handover rights. Earlier archives remain separate and their rights
are not changed by this document.
