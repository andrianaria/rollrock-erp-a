# Roll&Rock Operations

A local inventory, purchasing, transfer and sales application. One Go process
serves the browser interface and keeps its own durable files on the same device.
This is a new initial offline implementation with a deliberately defined scope;
it does not provide complete feature parity with earlier service editions.

Canonical repository: [andrianaria/rollrock-erp-a](https://github.com/andrianaria/rollrock-erp-a).
See [source and handover information](PROVENANCE.md), the [MIT license](LICENSE),
the detailed [operations guide](docs/OPERATIONS.md), and the measured
[local validation record](VALIDATION.md).

## Requirements and first run

Have Go 1.21 or newer, a POSIX shell, and a modern browser already installed on
Linux or macOS. The browser must support JavaScript modules, native dialogs and
the Web Crypto API. Nothing in the provided scripts installs or downloads tools.

From this source directory:

```sh
./run.sh
```

Open the local workspace URL printed in the terminal. The default address is
`http://127.0.0.1:8080`. On an empty installation the terminal also prints a
process-specific, one-use setup code. Enter that code in the first-run screen,
choose an account code, and create your own administrator password. There are no
preset accounts, passwords or source-defined setup tokens. Keep the terminal
running while using the application.

Account codes contain 3–32 lowercase letters, digits, hyphens or underscores.
Passwords must contain 12–128 bytes. Later starts use the existing accounts and
show the sign-in screen rather than repeating setup.

To select another loopback port or a separate local dataset:

```sh
./run.sh -addr 127.0.0.1:0 -data .local/another-workspace
```

Port `0` selects an available port and prints the resulting URL. Each data
directory is a separate workspace with its own business records and accounts.
Only one process may own a given data directory. Stop the server with Ctrl+C and
allow it to exit before copying or moving its data.

## What is included

- An overview with scoped sales, stock, purchasing and transit summaries.
- Product definitions, warehouse/store locations and suppliers.
- On-hand stock, explained adjustments, physical counts and a movement ledger.
- Purchase drafts, submission, partial receipts and cancellation before receipt.
- Transfer drafts, dispatch, partial receipt and return of cancelled transit stock.
- Outlet supply orders from the POS, warehouse approval and dispatch, and partial or final receipt at the requesting outlet.
- Recipes and subrecipes, ingredient purchase prices, and food cost per batch and portion (HPP). A linked menu item keeps its HPP on each posted sale.
- A sales cart, per-unit discounts, recorded payment methods and partial returns.
- Scoped CSV reports, business activity history and local account administration.

The interface can begin with empty business records. An administrator can use
**Try a sample inventory** only in an empty workspace; it creates generic
business records and opening stock through the ledger, without creating any
accounts or passwords. For your own dataset, start in **Catalog**, then record
opening stock in **Stock & counts**. The [operations guide](docs/OPERATIONS.md)
explains the full workflow and permission boundaries.

## Roles

| Role | Business access | Account administration | Location scope |
| --- | --- | --- | --- |
| Administrator | All supported operations | Yes | All locations |
| Manager | All supported operations | No | All locations |
| Warehouse | Catalog, purchasing, stock transfers and warehouse fulfillment | No | All locations |
| Cashier | Post sales and returns, order supplies and confirm deliveries | No | One required active store |
| Viewer | Read records and download permitted reports | No | All locations or one assigned active location |

Permissions and location scope are enforced on the server, including exports.
Changing a password, role, scope or enabled state invalidates that account's
existing sessions. The last active administrator cannot be disabled or demoted.

## Offline runtime and limits

The application uses Go's standard library and local HTML, CSS, JavaScript and
SVG assets. It requires no Node.js, npm, package installation, database server,
NATS, Redis or external helper service. Scripts disable modules, module proxies,
automatic toolchain downloads and CGo, and keep build caches under `.local/`.
No browser fonts, analytics or interface assets are fetched from an external
service. The server listens only on loopback and is intended for one trusted
local device, not public hosting or access from other machines.

Money is represented as whole-number minor units with no automatic currency
conversion. Quantities are whole numbers in each product's chosen base unit:
use `g` or `ml` when fractional kilograms or litres would otherwise be needed.
Business values and derived totals are restricted to the exact JavaScript
integer range, up to `9,007,199,254,740,991` in magnitude, and stock cannot become
negative. The reusable Go stock-posting primitive separately uses checked
`int64` arithmetic.

Current scope excludes Android clients, hardware integrations, online payment
processing, external accounting integrations, tax automation, cloud sync and
complete parity with prior editions. Recording **Card** as a payment method
records a category; it does not charge a card. The durable engine retains its
working state and history in memory, so durable workspace size is constrained
by available memory and storage. There is no claim of unlimited journal size or
durable transaction throughput.

## Development commands

All commands below use the installed Go toolchain and perform no package downloads.

```sh
./scripts/test.sh
./scripts/check-offline.sh
./scripts/build.sh
```

`test.sh` runs the Go test suite. `check-offline.sh` checks that the import graph
contains only this project and the Go standard library, runs the tests, and
builds native and Linux amd64 binaries with CGo disabled. `build.sh` builds the
native binary at `.local/bin/rollrock`; run it from this directory, or supply an
explicit `-data` directory. Build outputs, local accounts, journals and caches
are excluded by `.gitignore` and do not belong in a source handover.

An optional benchmark exercises the same atomic stock-posting primitive used
by application operations:

```sh
./scripts/bench.sh -transactions 20000000
```

The default is twenty million in-memory, two-leg stock transfers in total across
five dataset sizes. Reports go to `.local/benchmark/report.md` and the adjacent
`.json` file. This measures the stock ledger primitive, not browser actions,
HTTP requests, authentication, command journaling, disk synchronization or full
ERP transaction throughput. The script defaults to `GOMAXPROCS=4` and a
`GOMEMLIMIT=512MiB` runtime target; that target is not a hard process memory cap.
See the [operations guide](docs/OPERATIONS.md#benchmark-scope) before interpreting
results. These instructions describe the commands, rather than reporting a
validation result or promising a throughput figure.

## Local data and backup

Default private state lives in `.local/data`. Commands are acknowledged only
after their checksummed write-ahead record is synchronized to disk. A clean
engine close writes and synchronizes a snapshot before compacting the journal.
Startup checks snapshots, record checksums, sequence continuity and stock-ledger
consistency; invalid committed data fails closed. Only a physically incomplete
final journal frame can be truncated during recovery.

Back up the **entire configured data directory while the server is stopped** to
a private location outside the source checkout. It contains account password
hashes, access history, business records and request history. It is not source
material and must not be committed, published or included in a source ZIP.
Follow the [backup and recovery procedure](docs/OPERATIONS.md#backup-and-recovery)
when restoring or investigating a startup error.
