# schwab-mcp

[![ci](https://github.com/dterei/schwab-mcp/actions/workflows/ci.yml/badge.svg)](https://github.com/dterei/schwab-mcp/actions/workflows/ci.yml)

Go tools for getting your own data out of a Charles Schwab brokerage account
through Schwab's official Trader API.

The first goal is your complete transaction history, positions and balances
in a local store and plain files that your own return calculators and
performance dashboards can read. The longer-term goal is a full
[MCP](https://modelcontextprotocol.io) server for Schwab retail accounts that
lets an AI assistant look up your accounts, positions, transactions and market
data. Today it is a small CLI that logs in, prints your recent transactions,
looks up your accounts, positions and balances, saves snapshots of your
positions and balances, and keeps your history in a local store, from those
snapshots, Schwab's own transactions and the files you export from
schwab.com, each transaction counted once, which it exports for your
calculators and values at the end of each day, and whose income, taxes, fees
and realized gains it adds up; and a read-only MCP server that answers an AI
assistant about your accounts, balances, positions, transactions and orders,
and what they were worth each day, their returns, income and realized gains,
from Schwab and from that store.

This project is not affiliated with, endorsed by or supported by Charles
Schwab & Co.

## Status

| Piece | State |
| --- | --- |
| [`schwabtx`](cmd/schwabtx): log in and print recent transactions across all accounts | Works |
| [`schwabtx accounts`, `positions` and `balances`](cmd/schwabtx/README.md#accounts-positions-and-balances): look up your accounts, holdings, cash and buying power, account numbers masked | Works |
| [`schwabtx snapshot`](cmd/schwabtx/README.md#snapshots): save your current positions and balances; [run it daily](cmd/schwabtx/schedule) with launchd, cron or Task Scheduler | Works |
| [The store](docs/store.md) (milestone 2): `schwabtx import` of snapshots, of `schwabtx transactions -json` and of [schwab.com's History and Realized Gain/Loss exports](docs/schwab-exports.md), each transaction counted once and classified; `status`, `edit` to settle what it flags; `export` as CSV or JSON Lines; backups | Works |
| `schwabtx sync`: your whole history from Schwab's API into the store, kept current (milestone 2) | Waits for the live probes |
| [Export formats for Portfolio Performance and Ghostfolio](docs/store.md#portfolio-performance-and-ghostfolio) (milestone 2): `schwabtx export -format pp` and `-format ghostfolio` write the ledger for each to import, and list what neither can hold | Works, not yet imported into either tool |
| Go client for Schwab's API (milestone 1): the login, retries under a shared rate limit, and the account records | In progress, internal for now |
| [`schwab-mcp`](docs/mcp.md) (milestone 3): a read-only MCP server over stdio for your accounts, balances, positions, transactions and orders, from Schwab and the store, and what your accounts were worth each day, and their returns, income and realized gains over a period (`get_value_history`, `get_performance`, `get_income` and `get_realized_gains`, milestone 4), from the store, account numbers masked; `schwabtx setup` saves its config | Works, not yet tried against a real account |
| Market data in the MCP server (milestone 3): quotes, price history, option chains and expirations, instrument search and fundamentals, market hours, movers | Works, not yet tried against a real account |
| [`schwabtx flows`](docs/store.md#cash-flows), [`prices`](docs/store.md#prices) and [`values`](docs/store.md#values) (milestone 4): the cash flows into and out of your accounts; Schwab's daily prices, kept in the store; and what each account and their total was worth at the end of each day, exact from a snapshot, rebuilt through the transactions, or missing with why and what fills it, with the gain over the days | Works, not yet tried against a real account |
| [`schwabtx perf`](docs/store.md#performance) (milestone 4): each account's time-weighted and money-weighted return over a period, and their total's, each with its rate a year over a year or more, or why it has none and what fixes it, beside a benchmark's price return | Works, not yet tried against a real account |
| [`schwabtx income`](docs/store.md#income) (milestone 4): the dividends and interest that your accounts received over a period, and the interest, taxes and fees they paid, by account, month and symbol, or why a figure is not known and what settles it | Works, not yet tried against a real account |
| [`schwabtx gains`](docs/store.md#realized-gains) (milestone 4): the gains that your accounts realized over a period, by account, term and symbol, from the lots of your Realized Gain/Loss exports, each counted once, or why a figure is not known and what settles it | Works, not yet tried against a real account |

The [roadmap](docs/ROADMAP.md) has the plan and the full feature list,
[docs/store.md](docs/store.md) describes the store and its commands,
[docs/mcp.md](docs/mcp.md) the MCP server and how to add it to a client,
[docs/schwab-api.md](docs/schwab-api.md) has notes on the API itself,
[docs/schwab-exports.md](docs/schwab-exports.md) on schwab.com's exports, and
[docs/prior-art.md](docs/prior-art.md) surveys existing Schwab MCP servers and
client libraries.

## Why the Schwab Trader API

| Option | Verdict |
| --- | --- |
| **Schwab Trader API** (developer.schwab.com, "Individual Developer") | **Picked.** Free, first-party, nobody else holds your data, and it returns the most detail per transaction (each fee, the security leg, order ids). |
| Plaid | Works for personal use and would also cover Schwab Bank checking and other institutions, but it puts a third party in the middle, flattens the data, refreshes overnight, and needs a web page (Plaid Link) just to log in. Worth revisiting if you want non-Schwab accounts. |
| SnapTrade and other aggregators | Same trade-offs as Plaid. |
| CSV export from schwab.com | Zero setup and reaches further back, but manual. A good way to backfill history later. |

The API covers **brokerage accounts**, not Schwab Bank checking or savings,
and Schwab makes you log in through the browser again **every 7 days**.

## One-time setup

You need a Schwab self-directed brokerage account; the Individual tier is free
and only for accessing your own accounts. These steps come from community
guides, so menu names on the portal may differ slightly.

1. Enable thinkorswim on every brokerage account you want to read (on
   schwab.com: Trade > Trading Platforms). The request can take about a day,
   so start it first. Schwab's API team, as relayed in one report
   ([regress#125](https://github.com/ssandy33/regress/issues/125)), says an
   account without it has no transaction or order history through the API,
   and that once it is enabled, transaction data can be retrieved "from that
   day forward". Whether older history then appears is unconfirmed;
   schwab.com's CSV exports can fill the gap. Without thinkorswim nothing
   fails: login and positions work, but transactions come back empty.
2. Go to <https://developer.schwab.com>, click Register and create a developer
   account (a separate login from your brokerage one; using the same email is
   the safe choice). Pick the **Individual Developer** profile.
3. On the API Products page open **Trader API - Individual** and click Request
   Access if it asks.
4. Dashboard > Apps > Create App. Add both API products, **Accounts and
   Trading Production** and **Market Data Production**: the CLI and the MCP
   server need the first, `schwabtx prices` and the server's market-data
   tools the second, and calls to a product the app lacks fail with "Client
   not authorized". Set the callback URLs to
   `https://127.0.0.1,https://127.0.0.1:8182`: two URLs, comma-separated,
   with no trailing slashes. The CLI uses the first. The second is for an
   automatic login planned for later, which needs a port that does not
   require root. Changing the app later sends it back to "Approved - Pending"
   for a few days, so set both now.
5. Wait for the app status to change from "Approved - Pending" to
   **"Ready For Use"**. Usually a few days, sometimes longer; login fails until
   then.
6. Copy `.env.example` to `.env` and fill in the App Key and Secret. `.env` is
   git-ignored; never commit it or paste the values anywhere.

## Quick start

```sh
git clone https://github.com/dterei/schwab-mcp
cd schwab-mcp
cp .env.example .env          # then fill in your app key and secret
chmod 600 .env                # and keep them to yourself
set -a; . ./.env; set +a      # load it into the environment

go run ./cmd/schwabtx login      # follow the printed steps
go run ./cmd/schwabtx            # your 100 most recent transactions
go run ./cmd/schwabtx positions  # what your accounts hold now
go run ./cmd/schwabtx snapshot   # save today's positions and balances
```

Then build your history in the store, which needs no login:

```sh
go run ./cmd/schwabtx transactions -json -n 100000 -lookback 3650 > transactions.json
go run ./cmd/schwabtx import                     # the snapshots saved so far
go run ./cmd/schwabtx import transactions.json   # Schwab's own rows, until sync exists
go run ./cmd/schwabtx import ~/Downloads/*_Transactions_*.json   # schwab.com's History exports
go run ./cmd/schwabtx status -review             # what waits for you, and how to settle it
go run ./cmd/schwabtx export -o ledger.csv       # each transaction once, for your calculator
```

[docs/schwab-exports.md](docs/schwab-exports.md) says how to export History
from schwab.com, and [docs/store.md](docs/store.md) walks through what each
command prints.

On Windows, where `chmod` does not apply, keep the clone inside your user
profile, which other users cannot read, and load `.env` in PowerShell
instead:

```powershell
Get-Content -Encoding UTF8 .env | ForEach-Object { if ($_ -match '^\s*([A-Za-z_]\w*)=(.*)$') { Set-Item "Env:$($Matches[1])" ($Matches[2] -replace '^(["''])(.*)\1$', '$2') } }
```

See [cmd/schwabtx](cmd/schwabtx/README.md) for flags and troubleshooting.

## Privacy and security

- The tools talk only to Schwab (`api.schwabapi.com`). No third party sees your
  credentials or data.
- The saved login is a file readable only by you, in your user config
  directory. Treat it like a password: the login is not read-only, so the file
  lets whoever has it act on your accounts, trading included.
- `-json`, on any command, prints Schwab's raw data, which includes full
  account numbers; the tables show the last 3 digits unless you ask for
  more with `-show-accounts`. `schwabtx snapshot` saves the same kind of
  data, in a file readable only by you.
- The store, `history.db` beside the token file (on Windows in
  `%LocalAppData%\schwabtx`), holds your account numbers and whole history,
  readable only by you, and so are its exports and backups. What its
  commands print and export shows account numbers as `...` and their last
  3 digits, and masks any run of 8 digits in the free text it keeps (a
  file's symbols are kept as written), unless you ask for them with
  `-show-accounts` or `-raw`. See
  [docs/store.md](docs/store.md#privacy).
- What the MCP server's tools return goes to your AI assistant's model,
  which for most assistants runs on the provider's servers rather than your
  machine. The server masks account numbers in everything it returns and
  logs, Schwab's JSON included, and never returns the app key, the secret
  or the tokens. See [docs/mcp.md](docs/mcp.md#privacy).

Please report vulnerabilities privately; see [SECURITY.md](SECURITY.md).

## Development

You need Go 1.26 or newer.

```sh
make check   # everything CI runs: go.mod tidiness, libc, lint, schemas, tests, govulncheck
make test    # tests with the race detector
make fuzz    # fuzz each target in turn (needs Go 1.27)
make lint    # golangci-lint, with go vet and the format check, and ShellCheck
make libc    # check that modernc.org/libc is the one modernc.org/sqlite requires
make schemas # compile the MCP server's schemas with Ajv (needs npm)
make fmt     # format the code
make help    # all targets
```

`make lint` and `make fmt` run the pinned golangci-lint version through
`go run`, so there is nothing to install; `make lint` skips ShellCheck if it
is not installed. The race detector in `make test` and `make check` needs
`gcc` on Linux and Windows (or `CC` set to another C compiler); without one,
run `make test RACE=`.

To get the same formatting on save, set up gopls in your editor with
`"formatting.gofumpt": true` and
`"formatting.local": "github.com/dterei/schwab-mcp"`.

```
cmd/schwabtx/   the CLI and its tests, which run it against a fake Schwab server
cmd/schwabtx/schedule/
                scripts and steps for running snapshots daily
cmd/schwab-mcp/ the MCP server's command: its flags, config and logs
internal/mcpserver/
                the MCP server's tools, resources and prompt, and the last
                check that masks every string it sends or logs
internal/schwab/
                the Schwab client: the login, its refresh and the token file
                that every process using the login shares, reads that are
                tried again after a failure, under a rate limit that every
                process using the app key shares, and the accounts,
                positions, transactions, orders and preferences they return,
                with Schwab's JSON kept
internal/schwab/schwabtest/
                a fake Schwab for the tests, kept out of the programs: its
                token endpoint, authorize page, and account and order
                endpoints, with Schwab's rules for tokens and its error
                answers, and fixtures in the shape Schwab sends them
internal/filelock/
                file locks across processes, which keep two processes from
                refreshing the login at once, or from going over the rate
                limit together
internal/history/
                the store: one SQLite file that keeps what Schwab, schwab.com's
                exports and you gave it, and derives from it each
                transaction once, classified, and the views that exports
                and the MCP server read
internal/history/schwabfile/
                the readers of schwab.com's exports and of schwabtx's own files
internal/valuation/
                what each account was worth at the end of each day, exact,
                rebuilt or missing, a pure function of what internal/history
                reads of the store for it, never stored
internal/returns/
                the return math: time-weighted returns bridged by Modified
                Dietz, and money-weighted returns (XIRR)
internal/perf/  the returns of a period, per account and in total: what is
                refused, what has no number and why, and how a rate is
                rounded, a pure function of the valuation's series
internal/nyse/, internal/nytime/
                the NYSE's sessions since 2000, and New York's time zone
internal/mask/  account numbers and free text masked to the last 3 digits
internal/lookup/
                the accounts, balances and positions that the CLI prints and
                the MCP server returns
internal/config/
                config.json, which schwabtx setup saves and the MCP server
                reads
scripts/ajvcheck/
                compiles the MCP server's schemas as the TypeScript MCP SDK's
                clients do
docs/           roadmap, the store, notes on the Schwab API and schwab.com's
                exports, the live mode and a survey of prior art
.github/        CI and Dependabot
```

What runs where:

- **Linting** ([`.golangci.yml`](.golangci.yml)): golangci-lint v2 with its
  standard linters (go vet, staticcheck, errcheck, ineffassign, unused) plus
  ones for error wrapping, HTTP bodies and contexts, security (gosec) and
  modern Go idioms; a rule that keeps the fake Schwab out of the programs,
  one that keeps the network out of the store, the calendar, the masking,
  the valuation and the returns of a period (`internal/history`,
  `internal/nyse`, `internal/nytime`, `internal/mask`, `internal/perf`,
  `internal/valuation`), one that keeps the valuation and the returns of a
  period from reading the store themselves, which `internal/history` reads
  for the valuation, and one that keeps `internal/history` from opening
  files by path. Code is formatted with gofumpt and goimports. ShellCheck
  checks the shell scripts.
- **Tests** run against the fake Schwab, `internal/schwab/schwabtest`, a
  server that each test starts for itself; only the live mode, below,
  reaches Schwab. They include each fuzz target's seeds, and the live mode's
  harness run against the fake, every probe included.
- **CI** ([`.github/workflows/ci.yml`](.github/workflows/ci.yml)), on pull
  requests, pushes to `main` and weekly: tests with the race detector on
  Linux, macOS and Windows with the latest Go, and on Linux with the oldest
  supported Go; golangci-lint, ShellCheck, a `go mod tidy` check and
  `make libc`, which checks that `modernc.org/libc` is the version that
  `modernc.org/sqlite` requires; the MCP server's schemas compiled with
  Ajv; govulncheck.
- **Dependabot** ([`.github/dependabot.yml`](.github/dependabot.yml)): weekly
  grouped updates for Go modules, GitHub Actions and the schemas check's
  Ajv, each release left to age a week first, but for `modernc.org/libc`,
  which moves only with `modernc.org/sqlite`. Actions are referenced by
  major version (`@v7`), so their minor and patch releases arrive without
  Dependabot and without the wait.
- **Fuzzing**, by hand: `make fuzz` fuzzes each target in `internal/schwab`,
  `internal/mask` and `internal/history/schwabfile` in turn, 30 seconds each
  unless `FUZZTIME` says otherwise, and stops at the first that fails. It
  needs Go 1.27. A failing input is saved under the package's
  `testdata/fuzz`, to commit with the fix.
- **The live mode** ([docs/live.md](docs/live.md)), by hand and never in CI:
  `go test ./internal/schwab -run '^TestLive$' -live -v` probes Schwab's real
  API with your saved login, checks each answer against the records, and
  runs the default probes of the roadmap's
  [open questions](docs/ROADMAP.md#open-questions); the watches and the rate
  probe each run alone, with a flag of their own and `-timeout 0`. It only
  reads, and its report leaves out account numbers, hashes, IDs and balances,
  each line checked for what the run has seen before it is written, so that
  you can share it once you have read it.

## License

[MIT](LICENSE)
