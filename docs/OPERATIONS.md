# Operating a local workspace

This guide covers the workflows available in this initial offline edition.
See the [README](../README.md) for prerequisites and commands, the
[source scope](../PROVENANCE.md) for handover information, and [LICENSE](../LICENSE)
for the included source's MIT terms. The canonical source repository is
[andrianaria/rollrock-erp-a](https://github.com/andrianaria/rollrock-erp-a).

## Start, set up and sign in

Run `./run.sh` from the project directory with an already installed Go 1.21+
toolchain. Open the loopback URL printed in the terminal using an installed
modern browser. The application does not install a browser or any dependencies.
The shell scripts turn off modules, module proxies, automatic toolchain
downloads and CGo. No Node.js, npm, separate database, broker, cache or external
helper service is part of the runtime.

On a workspace with no accounts, the running process prints a one-use setup
code. Enter it in **First-time setup**, choose your own account code and password,
and confirm the password to create the first administrator. No predefined
credentials are supplied. A setup code belongs to its running process; after a
restart use the new code printed by that process if setup is still incomplete.

An account code uses 3–32 lowercase letters, digits, hyphens or underscores.
Passwords use 12–128 bytes; a non-ASCII character can occupy multiple bytes.
Later launches use **Sign in** with an account created for that same data
directory. **Sign out** revokes the current session. Accounts are local codes,
not email identities, and this edition has no email password-reset service.

The default URL is `http://127.0.0.1:8080`, with private data in `.local/data`.
Use `./run.sh -addr 127.0.0.1:0 -data .local/another-workspace` to select an
available loopback port and a different workspace. The server is local-only;
opening it to a LAN or deploying it publicly is outside the supported scope.

## Prepare the business records

1. In **Catalog**, create products with unique SKUs, names and base units. Enter
   whole-number selling prices, costs and reorder points. Product editing uses
   the version present when the edit form was opened; SKU remains fixed.
2. Add **Warehouse** or **Store** locations. A cashier must be assigned an active
   store, and sales are posted at stores.
3. Add suppliers before creating purchase orders. This edition stores business
   codes and names without requiring contact, address or banking details.
4. In **Stock & counts**, use a physical count or an explained adjustment to
   establish opening stock. Creating a product or location alone does not create
   stock.
5. An administrator can create additional local accounts after the locations
   they need are available.

For exploration, an administrator can choose **Try a sample inventory** in a
completely empty workspace. Its generic products, locations, supplier and stock
movements are ordinary business records. It creates no accounts or passwords.
Use a separate data directory when you want a separate sample workspace.

## Quantities and amounts

All business quantities and monetary amounts are integers. Amounts represent
minor units consistently within a workspace; this edition does not select a
currency, apply exchange rates or infer decimal precision. A price of `1200`,
for example, is stored as `1200` minor units.

Choose a base unit that permits whole-number quantities. Stock tracked in grams
can represent `500 g` without entering `0.5 kg`. Discounts are an amount **per
unit**, not a percentage. Counts, line quantities and costs must fit the exact
JavaScript integer range, and the server checks derived totals as well as input
fields. Values outside `-9,007,199,254,740,991` to `9,007,199,254,740,991` are
rejected; most business fields also require zero or positive values. Adjustments
alone accept a signed, nonzero quantity change. No operation may leave negative
stock.

Stock value uses the current product cost. This is a stock carrying-value guide,
not a complete financial ledger or a FIFO/weighted-average costing system.
Sales retain their posting-time price, discount and cost snapshots.

## Stock and physical counts

**Stock & counts** lists permitted stock positions and their reorder indicators.
Filter by location or stock level; the movement ledger explains committed
quantity changes and their references. On-hand stock excludes dispatched stock
that has not reached its destination.

- **Adjust stock** records a positive or negative change for one product at one
  location. Enter a reason. An invalid or insufficient-stock adjustment leaves
  balances, ledger and revision unchanged.
- **Physical count** records absolute quantities for the selected location.
  Enter a reference or reason, then fill the products actually counted. A blank
  quantity skips that product; an explicit `0` records zero on hand.

A count captures the global revision when its form opens. Any intervening
business command can make that count stale, even at another location. On a
conflict, the entered values remain visible. Use **Reload this form**, confirm
discarding the old form, and check the physical quantities against fresh records
before posting again.

## Purchasing and partial delivery

Create a **Purchase order** with a supplier, receiving location and product
lines. Each product appears once, with an ordered quantity and unit cost.

1. **Draft** records the plan without changing stock.
2. Open the document and **Submit order** to authorize receiving.
3. **Receive delivery** accepts the quantities delivered now. Enter zero for a
   line not delivered in this receipt. At least one line must be positive, and
   no line may exceed its remaining ordered quantity.
4. A partial receipt leaves the order **Partial**. Repeat receiving as needed;
   the final receipt marks it **Received**.

Each receipt updates quantities, stock and history atomically. A draft or
submitted order can be cancelled with a reason before its first receipt. Once
any quantity has been received, purchase cancellation is unavailable; continue
receiving the remaining quantities. Draft line editing, supplier editing and
location editing are not provided in this initial interface; do not treat a
draft as already received stock.

## Transfers and transit

Create a **Stock transfer** between two different active locations and select
the product quantities to move.

1. **Draft** changes no stock.
2. **Dispatch stock** removes the entire transfer quantity from the source's
   on-hand balance and records it in transit. Insufficient source stock rejects
   the whole operation.
3. At the destination, **Receive delivery** credits only the quantities actually
   received. Multiple partial receipts are supported.
4. When all quantities arrive, the document becomes **Received**.

Cancelling a draft changes no stock. Cancelling a dispatched or partially
received transfer returns only its unreceived in-transit remainder to the
source. Quantities already received remain at the destination. Dispatch,
receipt and cancellation each preserve the combined source, destination and
transit quantities; they do not manufacture stock or duplicate receipts.

## Order supplies from an outlet

1. In **Sales & returns**, select **Order supplies**. The cashier orders for their assigned store. Select the source warehouse, products and quantities, then submit the request. No stock moves on submission.
2. In **Outlet supply orders**, the warehouse approves the request, then dispatches the linked transfer. Dispatch checks on-hand stock at the source and moves the shipment into transit.
3. The outlet opens the same order and records the quantities that arrived. A partial receipt credits only those quantities. Further receipts can clear the remainder. Check the status and received quantities before retrying an interrupted operation.
4. A cancellation after dispatch returns any outstanding transit balance to the warehouse. Quantities that already arrived stay at the outlet. The linked transfer is visible in **Transfers**. Manage its fulfillment through the supply order.

## Recipes and portion cost (HPP)

An administrator or manager opens **Recipes & HPP** and enters the ingredients needed for one batch plus its yield in portions. Use quantities in each ingredient's catalog base unit, such as grams. Once a product is referenced by a supply order or recipe, use a new SKU to introduce a different base unit. A component may also be a number of portions from a subrecipe. Link a recipe to a menu product to record its HPP when a sale is posted.

Ingredients use the latest received purchase unit price across the workspace. The catalog unit cost supplies the starting price for ingredients that have never been received. A purchase draft or submission has no pricing effect. The receipt updates estimated recipe costs, including recipes that contain a repriced subrecipe. Calculation preserves fractions within nested recipes and rounds the final monetary values to the nearest minor unit, with halves rounded up.

For a batch costing 48,000 and yielding 12 portions, HPP is 4,000 per portion. At a new batch cost of 54,000 it becomes 4,500. Open a posted sale in **Sales & returns** with access to costs to see its original HPP and margin per unit after discounts. Recipe costing tracks ingredient costs. POS stock continues to track quantities of the sold menu item.

## Sales, discounts and item returns

In **Sales & returns**, select the selling store and add active products to the
cart. Enter whole-number quantities and any per-unit discount, then choose
**Cash**, **Card** or **Other** as the recorded payment method. The cart shows an
estimate. **Review sale** opens the confirmation, and **Post sale** asks the
server to check current products, current prices, discounts and available stock.
It records the sale and deducts stock together, or rejects the whole sale.

A payment-method selection does not contact a bank or payment processor. The
current cart is an unsaved in-memory browser draft. Changing pages or refreshing
workspace data preserves that cart; reloading the browser tab or signing out can
discard it. A saved sale is a separate durable record.

To return items, open the posted sale and choose **Return items**. Supply a
reason and only the quantities being returned now. Partial returns are allowed
up to each line's remaining returnable quantity. The server refunds the original
net unit price and restores stock at the original store. For example, a line
posted at `1200` with a `100` per-unit discount refunds `1100` for one returned
unit, even if the product price changes later. This records a refund; it does not
send money to an external account.

## Versions, retries and conflicts

State transitions, product editing and returns use the entity version captured
when their forms opened. Physical counts instead use a captured global
revision. A conflicting action leaves local input intact, explains the server's
reason and offers a refresh. Explicitly reloading a versioned form asks before
discarding input; a general records refresh does not silently replace the form's
base version. Check fresh records before attempting the operation again.

Each business command receives a new cryptographically random request ID at
runtime. When a response is lost, retry the unchanged action in the current
browser session. The interface reuses that command ID for the same action,
payload and version, including when the form is reopened. The server replays a
previously committed result instead of applying its stock change twice. Editing
the payload or version creates a different command attempt. Reusing an ID with
different content is rejected.

The browser's retry cache does not survive a tab reload or sign-out. If a request
was interrupted and the tab has since been reloaded, inspect the stock ledger,
document and activity history before submitting a new action. Command
idempotency is not a blanket promise that separately created requests are the
same business event.

## Roles and local accounts

Administrators manage accounts and every business workflow. Managers operate
all business workflows without account management. Warehouse operators manage
catalog, purchasing, stock and transfers but cannot post sales or returns.
Cashiers post sales and returns, submit supply orders, and confirm receipts at their assigned store. Supplier purchasing and ingredient costs are restricted to other roles. Viewers read permitted records and
download scoped reports without mutating business data. A viewer can have all
locations or one assigned active location.

Use **Local accounts** to create an account, change its role or scope, disable it,
or set a new password. Leave the optional new-password field blank to retain the
existing password. Permissions and scope are checked by the backend on every
request; hiding a control is only a convenience. Password or access changes
invalidate the affected sessions, including your own session if you change your
own account. The final active administrator cannot be demoted or disabled.
Keep administrator credentials available; there is no external identity or
password-recovery provider.

Local sessions use an HttpOnly cookie and per-session CSRF tokens. Same-origin
write requests are required. This protects browser request boundaries, but it
does not turn this local tool into a hardened multi-tenant public service.
Account files and password hashes require the same private handling as the
business data.

## Reports and activity

**Reports** downloads CSV snapshots of stock, sales, purchases, stock movements
and the business audit, subject to the current account's role and location
scope. Cashiers cannot export purchase costs. The server protects spreadsheet
text fields against formula interpretation. Numeric amounts remain integer
strings; no export changes the underlying records.

**Activity** lists committed business actions. Account administration has a
separate access audit visible to administrators in **Local accounts**. A rejected
business command does not add a stock movement or advance the business revision.
Authentication attempts and account changes follow their separate access audit.

## Backup and recovery

The durable engine writes sequenced, checksummed command records to its local
write-ahead log and synchronizes them before acknowledging a successful command.
A clean close writes a synchronized snapshot, atomically replaces the snapshot
file, synchronizes the directory and compacts the journal. Account records are
stored separately with salted password hashes and private access history.

To make a consistent backup:

1. Stop the server with Ctrl+C and wait for it to exit. Do not copy a live
   workspace or run two processes against the same data directory.
2. Copy the **entire** directory specified by `-data`, default `.local/data`, to
   a private backup location outside the source checkout. Preserve permissions;
   keep the backup restricted to its owner. Do not select just the snapshot,
   journal or account file.
3. Restore a complete backup only while the server is stopped, into a separate
   private data directory if possible. Start with `./run.sh -data` pointing to
   that directory and check the resulting records before resuming work.

The data directory includes business history, request IDs, account hashes and
access history. Never put it, its backups, exports or logs into the source
repository or source archive. The provided `.gitignore` excludes `.local/`,
common databases, journals, exports, caches, archives and credentials.

After an interrupted process, startup verifies the snapshot and replays valid
committed journal records deterministically. Only a physically incomplete final
frame is eligible for truncation. A complete record with a bad checksum, a
sequence gap, malformed committed data or inconsistent recovered balances fails
closed. Write uncertainty also makes the current engine unavailable rather than
silently accepting further writes. Stop and preserve the whole directory for
investigation or restore a complete known-good backup. Do not edit records or
delete a journal to bypass an integrity error. A local disk failure can still
require restoration; synchronized files are not a substitute for a private
backup.

## Benchmark scope

Run the optional benchmark with:

```sh
./scripts/bench.sh -transactions 20000000
```

The count is the total across five product-set sizes: 64, 512, 4096, 16384 and
65536. Each measured transaction is an atomic, two-leg in-memory stock transfer
through the same `ApplyPostings` primitive used by the application. Forward and
reverse transfers exercise stock changes; final quantities and conservation are
checked. The report includes elapsed time, transfer rate, sampled heap,
allocation and garbage-collection measurements for each dataset.

This does **not** execute twenty million durable sales, browser actions or HTTP
requests. Authentication, business command validation, write-ahead journaling,
disk synchronization and snapshots are outside the timing. It does not establish
the capacity of a twenty-million-record durable workspace. Reproduce a result
on the intended machine and interpret it only within that measured scope.

Reports default to `.local/benchmark/report.md` and
`.local/benchmark/report.md.json`; `-report` selects a different report filename.
The script defaults to four Go processors and a `512MiB` runtime memory target,
which is not a hard operating-system memory limit. No benchmark output or
performance claim is required to use the ordinary application workflows.

## Scope of this edition

This implementation joins the listed local workflows in one process, using
local files rather than separate infrastructure. It has no Android client,
external payment connector, email service, cloud synchronization, general
accounting ledger or full feature parity with earlier editions. Its entire
working business state and retained history are held in memory while running.
Changes needed for remote hosting, large durable datasets, external integrations
or additional operational modules are further engineering work, not completed
features of this source package.
