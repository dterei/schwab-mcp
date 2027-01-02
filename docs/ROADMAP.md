# Roadmap

Where this project is going and in what order. It draws on
[notes on the Schwab API](schwab-api.md) and a
[survey of existing Schwab clients and MCP servers](prior-art.md), both
current as of October 2026.

## Goals

1. **Own your data.** Pull your complete transaction history, positions and
   balances out of Schwab into a local store and plain files that your own
   return calculators and performance dashboards can read.
2. **A complete MCP server for Schwab retail accounts.** Let an AI assistant
   answer questions about your accounts, holdings, history, performance and
   the market, and, only when you switch it on, place orders.

## Non-goals, for now

- **Other brokers and banks.** Schwab Bank checking, Plaid and other
  aggregators are a different project.
- **A hosted, multi-user service.** Schwab's Individual tier is for your own
  accounts, and brokerage tokens should not live on someone else's server.
  Remote access, if it comes, is for your own devices.
- **Automating the weekly browser login, or schwab.com.** Schwab requires a
  human login every 7 days, and it blocks agents that sign in with a client's
  password. The tools make the login quick rather than remove it, and they
  never sign in to or scrape schwab.com: CSV exports are files you download
  yourself.
- **An algorithmic trading engine.** Trading support is for orders you ask
  for, one at a time.

## Design principles

- **Read-only by default.** Tools that preview, place, replace or cancel
  orders do not exist until trading is switched on. Every order is previewed
  first and needs your confirmation.
- **Schwab is the only network peer.** The CLI and the server connect to
  Schwab and nothing else, and your history is stored on your machine. Tokens
  are stored owner-only, and secrets never appear in logs, errors or tool
  output.
- **Private by default.** What an MCP tool returns goes to the model your
  client uses. For most clients that model runs on the provider's servers;
  only a local model keeps the data on your machine.
  So account numbers are masked in all tool and resource output, Schwab's raw
  JSON and SQL results included, and tools refer to accounts by nickname or
  Schwab's account hash.
- **Lossless and lenient.** Schwab's raw JSON is kept next to every typed or
  normalized form, so a calculation can always be checked against the source.
  Live responses differ from Schwab's spec, so decoding tolerates missing and
  unknown fields and keeps enums as open strings.
- **Orders are never retried automatically.** A retried order request can be
  a second order.
- **Few dependencies.** The standard library and golang.org/x/sys, for file
  locks on Windows, an MCP SDK and, from milestone 2, SQLite through
  modernc.org/sqlite, a pure-Go driver that needs x/sys too and brings a few
  small modules of its own. Each new dependency has to earn its place.
- **Tested against a fake Schwab.** Every endpoint the code uses is imitated by
  an in-process fake server, `internal/schwab/schwabtest`, that enforces
  Schwab's auth rules and says which of its answers are guesses. The tests of
  the client and the CLI share it. Nothing in CI talks to the real API; the
  [live mode](live.md), which does, runs only by hand, and only reads.

## Where this fits

- **Schwab's own MCP servers.** Schwab already runs a read-only MCP connector
  for advisors. In October 2026 it started a pilot that lets retail traders
  connect an LLM to its own "MCP layer", for balances and
  research but not money movement. At the same time it is blocking outside
  agents that sign in with a client's password. A general official server
  would overlap with milestone 3. It is unlikely to keep your full history
  locally, compute your returns, or let you script against your own data,
  which are the core of this project. This project uses the route Schwab
  provides for your own accounts: its public API, your own developer app and
  your own login.
- **Existing community servers** (see [prior art](prior-art.md)) mostly map
  API endpoints to tools one for one, in Python or TypeScript. One is in Go,
  itsmostafa/schwab-mcp, but it has no reusable client. None of them keeps a
  persistent local history or computes portfolio returns. The best,
  jkoelker/schwab-mcp, has an order-safety design that milestone 5 borrows.
- **No mature, maintained Go client library** for Schwab's API exists, so
  milestones 1 and 3 build one.

## Architecture

```
cmd/schwabtx/            CLI: login, snapshot, import, sync, status, edit,
                         export, flows, prices, values, income, gains, quick
                         lookups
cmd/schwab-mcp/          MCP server (stdio; streamable HTTP later)

internal/filelock/       file locks across processes, for the token file
                         and the rate limit
internal/schwab/         Schwab API client: OAuth, token store, HTTP with
                         retries and rate limiting, typed models + raw JSON
internal/schwab/schwabtest/
                         the fake Schwab server that the tests run against,
                         and its fixtures
internal/history/        local SQLite store, sync, cash-flow classification,
                         income, realized gains, CSV import, export
internal/nyse/           the NYSE's sessions, for the market date of each
                         snapshot
internal/valuation/      each account's value at the end of each day, exact,
                         rebuilt or missing, worked out from the store
internal/perf/           TWR, MWR/IRR
internal/mcpserver/      MCP tools, resources and prompts over the above
```

`internal/schwab` becomes a public package once its API settles, since Go
has no mature, maintained Schwab client library today.

The CLI and the server share one token file. A file lock keeps them from
refreshing at the same time, and each re-reads the file before refreshing,
because another process may have refreshed meanwhile, or logged in again,
which ends the earlier login's refresh token. They share the rate limit too,
which Schwab counts by app key, through a small file that each request locks,
reads and rewrites. Schwab's single streamer connection (milestone 6) is
shared the same way.

## Milestones

Milestones 1 and 2 serve the immediate goal of getting all your transactions
into your own calculators, so they come first. Most of milestone 3 needs only
milestone 1 and can be built in parallel with milestone 2; its store-backed
parts land once milestone 2 does. Milestone 4 needs milestones 1 and 2; only
its MCP tools need milestone 3.

### M0. Project foundation (done)

- [x] Single Go module, CLI under `cmd/schwabtx`
- [x] golangci-lint with gofumpt and goimports, `make check`
- [x] CI on Linux, macOS and Windows, govulncheck, Dependabot
- [x] READMEs, security policy, `.env.example`

### M1. Snapshots, and a Schwab client for history

Start recording positions and balances right away, then move the CLI's auth
and HTTP code into `internal/schwab` with what the history store needs.

- [x] `schwabtx snapshot`, built on the CLI's current code so it does not
      wait for the rest: it appends the raw `GET /accounts?fields=positions`
      response and its fetch time to an owner-only JSON Lines file. Schwab
      reports positions and balances only as of now. Milestone 4 can rebuild
      past holdings from transactions, but not the values of holdings that
      price history does not cover (mutual funds, money-market funds,
      options, bonds) or Schwab's own balance figures, so those are lost for
      every day without a snapshot
- [x] A daily scheduled run of it after the market close
      ([`cmd/schwabtx/schedule`](../cmd/schwabtx/schedule)): scripts that set
      up a launchd agent on macOS and a Task Scheduler task on Windows, and a
      cron line, each running a script that tries a failed run twice more, a
      minute apart, and passes on any warning or error, as a notification on
      macOS and Windows and through cron's mail elsewhere. The expiry warning
      now starts two days before the weekly login lapses, so that a daily run
      gives at least a day's notice
- [x] OAuth login, refresh and token store extracted from the CLI into
      `internal/schwab`, with a file lock (`internal/filelock`) and refresh
      coordination between processes. A process re-reads the token file
      under the lock before it refreshes, and takes a token that another
      process saved meanwhile, after a 401 too. A token request runs to its
      end even if the caller gives up, so that a grant is not lost unsaved.
      The token file keeps its format, now with a version, and keeps fields
      that a newer version adds; `Status` reads it without a request, for
      the M3 `auth_status` tool
- [x] A client-side rate limit, retries, and Schwab's errors read in full.
      Schwab counts 120 requests a minute for each app key, orders apart, so
      every process on the computer that uses the key keeps one limit
      together, 100 a minute with bursts of 5, through a small file in the
      user cache directory that each request locks, reads and rewrites. A
      429 holds all of them back. Reads are tried again after a 429, a 5xx
      or a failure of the network, up to four times, and so is a token
      refresh, which lets go of the token file's lock while it waits and
      re-reads the file after, since another process may have refreshed in
      between; goroutines that refresh at once share one refresh. Errors read
      each of Schwab's error formats, the gateway's faults and the edge
      network's pages included, and carry the correlation ID, or the edge's
      reference number, for support requests
- [x] Typed records with the raw JSON kept, for account numbers, accounts
      with balances and positions, transactions and user preferences, and
      the Client methods that fetch them. Written by hand from real answers
      that other projects keep, since the spec is wrong in places (see
      [the API notes](schwab-api.md#where-the-spec-is-wrong)). They decode
      leniently and never fail: a value of the wrong type, or a missing key
      that Schwab sends on every record of its kind, is named in the
      record's Problems, at its key path, and costs only its field, and a
      balance or flag that Schwab sends only sometimes is nil when absent.
      Transactions give their trade day as a New York date, through the
      system's time zone or an embedded copy of New York's
- [x] `internal/schwab/schwabtest`: the fake Schwab server for those
      endpoints, which the tests of the client and the CLI share. It
      imitates the token endpoint, the authorize page and the six account
      endpoints, with Schwab's rules for tokens. It serves its fixtures byte
      for byte: answers made by hand in the shape Schwab sends them, and
      Schwab's error bodies and pages, rebuilt from community logs and the
      gateway's documentation, each indexed with where it came from. Several
      things not known about Schwab, such as how the 3000-row cap meets a
      request for several types, are settings, whose defaults are labeled
      guesses. A lint rule keeps it out of the programs
- [ ] Scrubbed recordings of real responses as fixtures, beside the
      hand-made ones. The tools are built: a live run's `-live.record` keeps
      each answer raw (see [the live mode](live.md#recording)), and a
      scrubber turns a recording into candidate fixtures, splicing fakes
      into Schwab's bytes and writing nothing that fails its checks (see
      [scrubbing](live.md#scrubbing-a-recording-into-fixtures)). This waits
      for a first recording of a real account, and for the owner's choice of
      what to do with its amounts
- [x] Fuzz tests for the parsers (Schwab timestamps, pasted redirect
      addresses, transaction JSON) and every other record. `make fuzz` runs
      each target in turn, and CI runs their seeds. A table test also changes
      the member at each key path of the fixture records in each way that
      Schwab could, and checks that the record's problems say exactly what
      changed
- [x] A manual `-live` test mode for probing the real API, never run in CI,
      that also checks each real answer against the records: no record with
      problems, no key that no field takes, and no key repeated in an object.
      It only reads, and writes a report without account numbers, hashes,
      IDs or balances, for you to read and then share (see
      [the live mode](live.md)). CI runs its harness and every probe against
      the fake
- [ ] Answer the open questions below that a probe can settle, starting with
      how far back transactions go and what Schwab returns past that point.
      The probes are built, and each question names its own; a question
      stays open until a run against a real account settles it. For the
      default probes, export the app's key and secret, run `schwabtx login`,
      then `go test ./internal/schwab -run '^TestLive$' -live -v`; the
      watches and the rate probe each run alone (see
      [the live mode](live.md#running-it))

### M2. Full transaction history, stored locally

The data your return calculators need, kept complete and current.

- [x] SQLite store, through modernc.org/sqlite (pure Go, so cross-compiling
      stays easy, and it runs SQLite's own file locking on every system),
      in STRICT tables (see [the store](store.md)). It keeps the evidence,
      what Schwab and your files gave and your decisions, and never deletes
      it: each API read, transactions with their first and latest raw JSON,
      snapshots, imported files' bytes. Beside it, in tables of their own,
      it keeps what versioned rules derive, so that new rules derive it all
      again (`schwabtx store rebuild`). Every process shares the one store,
      in WAL mode: a writer takes the write lock as its transaction starts,
      and one that finds it taken is tried again, for up to two minutes; no
      transaction stays open across a request to Schwab, and a newer
      `schwabtx`'s store stops an older one. The store, its `-wal` and its
      `-shm` are one thing: it is refused on a network file system, copied
      only by `store backup` and put back only by `store restore`, through
      SQLite. Two-decimal money (balances, transaction amounts) as integer
      cents and quantities in millionths, from the records' float64s, which
      is exact while the value times its scale stays under 2^51, with binary
      noise rounded and flagged and anything else left empty and flagged;
      prices, averages and positions' profit/loss figures, which carry
      fractions of a cent, stay REAL. Accounts keyed by account number
      behind a local id, never by hash, which may change between logins:
      hashes are kept with their times. The masked number has a column of
      its own, Schwab's own form, `...` and the last three digits, which the
      CLI's tables use too; free text is masked by pattern as it is stored,
      every run of 8 digits or more becoming `...` and its last three, so
      that no view, which is what the model will see, reads a full number,
      raw JSON or a file's bytes. What the sync adds: its own state per
      account, and its handling of a 400 "Invalid account number"
      (`schwab.ErrInvalidAccount`), which means Schwab refused the account
      in the path: seen for a plain account number, and possible for a
      changed hash or an account no longer shared. Look the hashes up again
      and retry once if the account is still listed, else record it as no
      longer shared (the store's `SetNotShared`); never take it for a
      refused window
- [ ] `schwabtx sync`: first a backfill that walks back in windows of at most
      365 days (see [the API notes](schwab-api.md#transactions)), splitting
      any window that returns 3000 transactions. It stops when Schwab refuses
      a window, at a start date you set (such as when the account opened), or
      after several empty years in a row, and records the range it covered
      and why it stopped: an empty window does not prove there is no older
      history. Afterwards incremental syncs re-read a trailing overlap to
      catch transactions that change status. Each sync also takes a
      snapshot, and the daily scheduled run becomes `schwabtx sync`. What is
      left is the command itself: the store already takes everything it
      will hand over (`RecordTransactions`, `RecordAccounts`,
      `RecordAccountNumbers`, `RecordPreferences`, and the sync's lock), and
      each is tested without it. It waits for the live probes: how far back
      Schwab serves (Q1), whether and how long rows change (Q12) and how a
      window's bounds work decide its stop, its overlap and its gone rule.
      Until then, `schwabtx transactions -json` output imports into the store
      as Schwab's own rows
- [x] Idempotent upserts by account and Schwab's activity ID, with status
      changes and cancellations recorded rather than lost. An instrument in
      a transaction is Schwab's reference data as of the request, not the
      trade's: `closingPrice` is a price as of the request, at the leg and in
      an option's deliverable, and a delisted equity comes back under its
      CUSIP. So a re-read row is a revision only if it differs once each
      instrument is cut to its asset type and `instrumentId`; the first raw
      JSON seen is kept beside the latest, each revision keeps its first and
      the key paths that changed, and instruments go in a table of
      securities with the symbols and CUSIPs each has had. A row without an
      activity ID is kept and flagged, never keyed by its bytes, and a row
      missing from a later complete re-read (every type, no symbol, fewer
      than 3000 rows) is recorded as gone, never deleted, from what each
      complete read did not return, which is kept, so that the rule can
      change. The sync will call them; `-json` imports call them today
- [x] Snapshots imported from the files of `schwabtx snapshot` (and, from
      the sync, each answer), each kept once with its time and the market
      date it stands for; days without one are recorded as gaps. A snapshot
      taken after a close stands for the last session that closed at or
      before its time, from an NYSE calendar from 2000 with the early
      closes, checked against NYSE's published dates through 2028, not for
      the New York date of its time: the scheduled 9:05 PM run is past
      midnight in New York for a user in Pacific time. One taken during a
      session is marked and fills no gap. Its initial balances are the start
      of the session, while its current ones keep moving in the evening and
      on Sunday, so both liquidation values are kept, and every balance
      figure. Snapshots are Schwab's own record of each day's holdings and
      values: a check on what milestone 4 rebuilds from transactions, and
      for mutual funds, options and bonds, which price history does not
      cover, the only source of past values
- [x] Every transaction classified (deposit or withdrawal, in-kind transfer in
      or out, journal between your own accounts, buy, sell, dividend,
      interest, fee, tax, other), with overrides you can edit
      (`schwabtx edit`), by the conventions in
      [the API notes](schwab-api.md#transactions): a trade's fees are all its
      CURRENCY legs, named or not; a cash row carries its cash in the leg's
      amount; a dividend's or withholding's security is after the `~` in
      its description; and sweep journals are not deposits. A row whose
      legs' cash does not add up to `netAmount`, or that has problems, is
      flagged, and so is a kind of row the probes have not settled, which is
      `other` until you set a category. Your category is applied after
      every rule and pair, and flagged stale when what the rules read of the
      row changes
- [x] CSV import of the History and Realized Gain/Loss exports you download
      from schwab.com, for history the API does not serve (schwab.com shows
      four years) and for the cost basis of each closed lot: History in
      every CSV layout since 2014 and in JSON, which states its range and a
      total, and the Realized Gain/Loss Lot Details (see
      [Schwab's exports](schwab-exports.md)). Each file is known by its
      content, Schwab's other exports are refused as what they are, and an import of
      several files saves all or none. An account's history can take several
      files, since exports may be capped (third parties report 1,500 or
      10,000 rows, or two years, per file; Schwab states no limit), so the
      import lists the dates each file covers and warns about a file that is
      empty or stops at exactly a reported cap, which then covers less.
      Nothing in an export says it was filtered by type or symbol, so a
      file's completeness is established, by you or by its agreeing with the
      API's rows or a complete file, never assumed
- [x] Each transaction counted once. Re-importing a file, or importing exports
      whose dates overlap, or the JSON and CSV of one export, adds nothing
      twice, and a later export that restates a ticker or a quantity adds
      nothing either. A History row that matches an API transaction is
      linked to it, and calculations use the API's record. Rows pair one to
      one, so two identical trades on the same day stay two, and an
      uncertain match is flagged for you to resolve. Inside the API's dates,
      a file row that no API row matches is held out until you say, so
      that a miss never counts a transaction twice
- [x] `schwabtx export`: normalized CSV and JSON Lines, one row per
      transaction or per leg with its category, plus the snapshots, their
      positions and balances, closed lots, coverage, gaps and flags, with
      raw JSON optional. Each account's coverage by source is printed with
      it, and an export of an unchanged store is the same bytes
- [x] Export formats for existing tools: Portfolio Performance and
      Ghostfolio. `schwabtx export -format pp` writes the ledger as
      Portfolio Performance's CSV import reads it, its account and its
      portfolio transactions, with a template to import each through, which
      reads them alike in every language and locale, and a setup text that
      names the accounts to make; `-format ghostfolio` writes it as
      Ghostfolio's JSON import reads it, the accounts with their cash from
      the snapshots, the activities, and a custom profile for each security
      that Yahoo would not find. One plan of the counted rows serves both: a
      row is mapped by what it moves and its signs; a pair counts as one only
      when it nets, so a journal that the export's days cut in two is cash
      out of one account and into the other; one day's dividends of a
      security are written as their sum, a spread leg by leg, a cash
      merger's two rows as one sale, a bond's accrued interest as a row of
      its own; and a History file's end of an option closes the position the
      export holds. A row that neither tool can hold exactly, such as a
      split, is left out and listed, with why and what to do, never guessed;
      shares without a price are written at 0 and listed, except that
      Ghostfolio leaves out a transfer of them between your accounts and
      lists both rows. Accounts are named by their masked number, the same
      in every export, and no file holds a full account number (see
      [the store](store.md#portfolio-performance-and-ghostfolio))
- [x] `schwabtx accounts`, `positions` and `balances` for quick lookups:
      each account's nickname, type and value; its positions, with
      quantity, average cost, value, cost basis and open profit or loss,
      signed so that a short position's are negative and a gain is
      positive; and its cash and buying power, with totals. One request for
      the accounts, with their positions for `positions`, and one for the
      nicknames where a table shows them. A figure that Schwab did not send,
      or that could not be read, is `-`, never 0, and so is a cash that is
      not what the value leaves once the holdings are taken out. `-account`
      picks one account by the last digits of its number or by its
      nickname, account numbers are masked unless asked for, and `-json`
      prints Schwab's own JSON

### M3. MCP server, read-only

The server serves accounts, balances, positions, transactions, orders,
quotes, price history, option chains and expirations, instruments, market
hours and movers today (see [the MCP server](mcp.md)); `sync_history`
comes once `schwabtx sync` exists.

- [x] `cmd/schwab-mcp` on the official Go MCP SDK, stdio transport first:
      over stdio every MCP protocol version works, including the elicitation
      that milestone 5 uses for confirmations. It reads its paths, key and
      secret from the `config.json` that `schwabtx setup` saves, so a
      client's configuration holds no secret
- [x] Typed models and fake-server endpoints for orders, the three read
      endpoints, with fixtures modeled on captured orders
- [x] Typed models and fake-server endpoints for quotes and price
      history, with fixtures modeled on captured answers
- [x] Typed models and fake-server endpoints for option chains and
      expirations, with fixtures modeled on captured answers: a chain's
      maps, keyed by expiration and strike, read in order into lists
- [x] Typed models and fake-server endpoints for instruments, by symbol,
      pattern, description or CUSIP, with their fundamentals, with
      fixtures modeled on captured answers: the instruments' days read by
      hand
- [x] Typed models and fake-server endpoints for market hours and
      movers, with fixtures modeled on captured answers: hours read two
      objects deep, by market and product, their sessions' ends read by
      hand, and the fake's hours made up from the NYSE's calendar
- [x] The read-only tools for accounts, balances, positions and
      transactions: `auth_status`, `list_accounts`, `get_balances`,
      `get_positions`, `get_transactions` and `get_transaction`, each with
      the figures `schwabtx` prints, and a CI job that compiles every schema
      with Ajv as clients on the TypeScript MCP SDK do
- [x] The read-only tools for orders, `get_orders` and `get_order`: the
      orders an order holds, such as a bracket's, listed flat under it,
      and its tag shown only as where it came from
- [x] The read-only tools for quotes and price history, `get_quotes` and
      `get_price_history`, and the error `market_data_not_enabled` for an
      app without the Market Data product
- [x] The read-only tools for option chains and expirations,
      `get_option_chain`, always bounded by a strike count or one strike
      and a window of dates, and paged by expiration, and
      `get_option_expirations`
- [x] The read-only tool for instruments, `search_instruments`: by exact
      symbols, with fundamentals, paged as `get_quotes` is; by a regular
      expression or a word, its matches sorted and paged; or by CUSIP; no
      pattern or CUSIP that holds an account number the server knows is
      sent
- [x] The read-only tools for market hours and movers,
      `get_market_hours`, paged by date beside the NYSE calendar's
      sessions, with a warning where Schwab's calendar differs, and
      `get_movers`, sorted by the sort asked though Schwab ranks by volume
- [x] The read-only tools for the rest of market data in the
      [tool catalog](#mcp-tool-catalog), with
      input and output schemas, structured results and `readOnlyHint`. The
      SDK checks every result against its tool's output schema, and the
      schemas it infers describe `json.RawMessage` and `json.Number` wrongly,
      so those types get schema overrides or hand-written schemas. The
      records of `internal/schwab` infer cleanly as they are: no custom
      marshalers, maps, enum lists or recursive types, `Raw` left out, and
      `Problems` carried along. Build output types around a record with a
      named field, never by embedding it, since its UnmarshalJSON would come
      along
- [x] Compact results by default with a `detail` option; pagination for
      transactions; option chains always bounded: answers stop at about
      20,000 bytes a page and 24,000 in all
- [x] Account numbers masked everywhere a tool or resource returns data,
      Schwab's JSON included: inside each handler, before the result is
      returned, since the SDK checks results and quotes a failing value in
      its error. Mask deep copies of the records, and Schwab's JSON token
      by token; in the records, replace only string values, whole or in
      part, and never change a value's type or delete a key, which would
      break the listed schema. In Schwab's JSON, which the schema lists only
      as an object, a number that is or may be an account number becomes
      its masked string, as an account number that orders send as a number
      does, and a withheld number becomes null. Masked numbers take
      Schwab's own form, `...` and the last three digits. `StreamerInfo` is
      never returned. Encode Schwab's JSON with HTML escaping off, since
      `json.Marshal` escapes `&`. Every string
      the server sends or logs also passes a last check that replaces any
      account number it has seen, and the key, the secret and the tokens
- [x] Transactions served from the local store where it holds every asked
      day of an account, from the API otherwise, never one account's days
      from both; results say where each account's rows came from and which
      dates they cover
- [x] Clear tool errors when the login has expired or is about to, telling
      you to run `schwabtx login`; an `auth_status` tool
- [x] Resources: account list, positions per account, and reference pages
      for Schwab's enums (transaction types, order types and statuses)
- [x] A prompt for a portfolio review
- [x] Setup docs for the common MCP clients, desktop and command-line
- [x] Tests through the SDK's in-memory transport against the fake Schwab
      that call every tool with empty and with full responses, so the SDK's
      output check covers every schema, and that fail if a full account
      number appears in any result or error; each tool's cases run in a
      2026-07-28 session and in a 2025-06-18 one
- [ ] Tried against a real account and from a real MCP client

### M4. Returns and performance

- [x] Per-account and whole-portfolio views of the cash flows classified in
      milestone 2 (a journal between two of your accounts is external to each
      but internal to the total): `schwabtx flows`, with what a return over
      them should warn of
- [x] Valuation series: exact from snapshots where they exist. Before the
      first snapshot, holdings and cash are rebuilt backwards from it by
      undoing each transaction, so positions bought or transferred in before
      history starts still count, and priced with daily closes from price
      history on the same split basis as the quantities. Where the rebuild
      disagrees with a later snapshot, or prices are missing (mutual funds,
      options, bonds), the gap is reported rather than guessed
- [x] Time-weighted return (daily chain-linked, Modified Dietz where daily
      values are missing) and money-weighted return (XIRR), per account and
      in total, over any period. The math is `internal/returns`, with
      Portfolio Performance's, Excel's and LibreOffice's examples as tests,
      and its input is the valuation series, which gives it each period's
      values and flows, or refuses the period. `schwabtx values` prints the
      gain over the series' days, and `schwabtx perf` prints the two returns
      per account and in total over one period, with no time-weighted return
      across missing days when they, or the day of the value after them,
      hold a flow of 10% or more of the capital
- [x] A benchmark's price return from price history, such as an S&P 500
      ETF's (`schwabtx perf -benchmark`, `get_performance`'s `benchmark`),
      over the period and beside each row's time-weighted return
- [ ] A benchmark's total return. It needs the benchmark's dividends, which
      the API does not keep: price bars carry none and a quote shows only the
      latest one. Unless daily bars turn out to be dividend-adjusted,
      dividends come from quotes recorded at each sync or from a file you
      import, and a comparison without them is labeled price return
- [x] Income (dividends and interest by month and symbol), fees and
      commissions (`schwabtx income`, `get_income`), realized gains from
      imported lot data (`schwabtx gains`, `get_realized_gains`), unrealized
      gains from positions (`schwabtx positions`, `get_positions`)
- [ ] `schwabtx perf` and MCP tools for all of the above, with prompts for an
      income report and a performance report; CSV and JSON output for
      external dashboards. `get_value_history` serves the valuation series
      and the gain over its days, as `schwabtx values` prints them.
      `get_performance` serves the returns of a period, as `schwabtx perf`
      prints them, `get_income` its income and fees, as `schwabtx income`
      does, and `get_realized_gains` its realized gains, as `schwabtx gains`
      does
- [ ] Read-only SQL over the local store, for the CLI and as an MCP tool. The
      MCP tool's SQL runs in a private in-memory database holding copies of
      views that leave out the raw JSON and show accounts by nickname, hash
      or masked number. The server copies the views' rows from a read-only
      connection in one transaction, and detaches the store, before the
      model's statement runs under an authorizer that allows only reads (no
      attaching, `VACUUM INTO`, pragmas, temporary objects or extensions),
      with no database attachable and a time limit. The copy is rebuilt when
      another process has written to the store. The database enforces this,
      not an inspection of the query, and an authorizer over the store itself
      could not: it is told which view a read is made for, but a CTE given an
      allowed view's name is reported the same way, so a query that defines
      one over the accounts table reads full account numbers; and a
      read-only connection can still write a copy of the whole store with
      `VACUUM INTO`

### M5. Trading, opt-in

Copies the safety design of jkoelker/schwab-mcp and adds limits.

- [ ] Off unless the server starts with trading enabled; order tools are not
      registered otherwise, and over stdio only until confirmation over HTTP
      is designed (an elicitation goes to whichever client is connected)
- [ ] Every order, replacements included, is previewed first. The server keeps
      the exact order under a single-use preview ID that expires after a few
      minutes and is bound to the account and, for a replacement, to the
      order it replaces. Placing or replacing takes only that ID, so what gets
      placed is exactly what was previewed. The preview includes Schwab's own
      `previewOrder` checks and fees where that endpoint works for the
      account (one community server says it fails on live accounts)
- [ ] Confirmation by you, not the model, through an MCP elicitation. On the
      2026-07-28 protocol the SDK's older elicitation call fails, so the tool
      returns an input request and runs twice: the first call only asks, with
      a nonce tying the answer to the question; the second consumes the
      preview ID whatever the answer, and places the order only if you
      accepted. A client that cannot elicit needs an approval channel the
      assistant has no tool for, such as the Discord or Signal approvers of
      jkoelker/schwab-mcp; until one exists, order tools stay off for that
      client. A flag the model can set, or a command it could run in a shell,
      is not a confirmation
- [ ] Limits you set: which accounts may trade, maximum order value, allowed
      asset types (equities and options are all Schwab's API supports)
- [ ] Order builders for equities (market, limit, stop, stop-limit, trailing
      stop) and options (single legs, verticals and other spreads), plus OCO,
      trigger and bracket orders; replace and cancel
- [ ] `readOnlyHint` on `preview_order` and `destructiveHint` on
      `place_order`, `replace_order` and `cancel_order`; an append-only local
      audit log of every preview, order, replacement and cancellation
- [ ] An order goes out only with an access token that has at least five
      minutes left, refreshed first if need be, since a 401 would call for a
      retry, which orders never get
- [ ] Order requests wait their turn under the order limit set for the app,
      which Schwab counts for each account and only for PUT, POST and DELETE;
      reading orders shares the limit for reads. An order refused with 429
      never reached the order engine, so it is reported as not placed. The
      request is built so that Go's HTTP/2 transport cannot send it again
      by itself either: without a GetBody

### M6. Streaming

- [ ] A client for Schwab's WebSocket streamer. Schwab allows one streamer
      connection per user, not per process, and closes a second one with
      code 12. The CLI and every server process (each MCP client starts its
      own) share your login, so one process at a time holds the stream, under
      a lock next to the token file like the refresh lock, and shares it among
      its subscribers; the others use the REST API. With the lock in place,
      code 12 means a program outside this project has the stream, so back
      off rather than reconnect in a loop
- [ ] Order and fill events from the account activity stream trigger an
      incremental sync, so new trades are picked up between regular syncs.
      The stream is only known to report orders, so dividends, interest,
      transfers, journals and fees still wait for the next sync
- [ ] Live quotes for an MCP resource or a dashboard, with REST quotes in the
      processes that do not hold the stream

### M7. Packaging and releases

Release automation can come forward as soon as there is an MCP binary worth
installing.

- [ ] GoReleaser builds for macOS, Linux and Windows on amd64 and arm64, with
      checksums, an SBOM and GitHub artifact attestations
- [ ] A Homebrew tap
- [ ] An entry in the official MCP Registry (with "schwab" in the name, since
      the registry's search matches names only), and an MCP Bundle for
      one-click install in desktop clients that support bundles
- [ ] Streamable HTTP transport for clients that cannot launch a subprocess,
      bound to `127.0.0.1`, with a bearer token required on every request and
      requests from a foreign `Origin` refused: binding to loopback alone
      still lets any local process or user call the tools. The server
      generates the token on first run and stores it owner-only next to the
      Schwab token
- [ ] GitHub Actions pinned to commit SHAs once a workflow can write to the
      repository or holds secrets, as a release workflow will (CI today has a
      read-only token and no secrets)

### Later

- Automatic login: a listener on the second, high-port callback URL
  (`https://127.0.0.1:8182`, registered during setup), bound to `127.0.0.1`
  with a self-signed certificate, catches the redirect so there is nothing to
  paste. The browser shows a certificate warning to click through. Pasting
  stays as the fallback, and is what an app with only a port-less callback
  gets
- OS keychain storage for the token (macOS Keychain, Windows Credential
  Manager, Secret Service)
- A small local dashboard, if exporting to existing tools turns out not to be
  enough
- Tax-year reports (realized gains, income, fees) for checking a 1099
- Beancount or Ledger export

## MCP tool catalog

The tools planned for the MCP server. They are designed for an assistant to
use rather than mirroring Schwab's endpoints one for one: accounts are
addressed by nickname or hash, results are compact, and the local store is
used where it is better than the API.

| Tool | What it returns | Schwab API | Milestone |
| --- | --- | --- | --- |
| `list_accounts` | Accounts with nickname, type, masked number, hash and headline balances | accountNumbers, userPreference, accounts | M3 |
| `get_balances` | Cash, buying power, market value, per account and in total | accounts | M3 |
| `get_positions` | Holdings with quantity, value, cost, open P/L and portfolio weight | accounts?fields=positions | M3 |
| `get_transactions` | Transactions filtered by account, dates, type and symbol, paged | transactions, or the store | M3 |
| `get_transaction` | One transaction with every leg and Schwab's JSON, account numbers masked | transactions/{id} | M3 |
| `get_orders`, `get_order` | Orders by status and date, or one order | orders | M3 |
| `get_quotes` | Quotes and fundamentals for up to 500 symbols | quotes | M3 |
| `get_price_history` | Candles for a symbol and period | pricehistory | M3 |
| `get_option_chain`, `get_option_expirations` | Option chains by expiration and strike, always bounded by a strike count or one strike and a window of dates, and paged; expiration dates | chains, expirationchain | M3 |
| `search_instruments` | Instruments by exact symbols, with fundamentals; by a regular expression over symbols or names, or a word of a name, paged; or by CUSIP | instruments | M3 |
| `get_market_hours`, `get_movers` | Market hours by date, top movers by index | markets, movers | M3 |
| `auth_status` | Whether you are logged in and when the login expires | none | M3 |
| `sync_history` | Brings the local store up to date and says what it covers | transactions, accounts | M3, after M2 |
| `get_value_history` | Daily value per account and in total, each day marked exact, rebuilt or missing | the store | M4 |
| `get_performance` | TWR and MWR per account and in total, against a benchmark | the store | M4 |
| `get_cash_flows` | Deposits and withdrawals, classified | the store | M4 |
| `get_income` | Dividends, interest, fees and commissions by period and symbol | the store | M4 |
| `get_realized_gains` | Realized gains from imported lot data | the store | M4 |
| `query_history` | Read-only SQL over views of the local store | the store | M4 |
| `preview_order` | A new order, or a replacement for an open order, as it will be placed, with Schwab's checks and fees where available, and a preview ID | previewOrder | M5 |
| `place_order` | Places a previewed order after your confirmation | orders (POST) | M5 |
| `replace_order` | Replaces an open order with a previewed replacement after your confirmation | orders/{id} (PUT) | M5 |
| `cancel_order` | Cancels an open order after your confirmation | orders/{id} (DELETE) | M5 |

## Feature list

Everything planned, by area.

| Area | Feature | Milestone |
| --- | --- | --- |
| Login | Browser login with paste-back of the redirect | done |
| Login | Expiry warning two days before the weekly login lapses | done |
| Login | Token shared safely between the CLI and the server | done |
| Login | Automatic redirect capture on `127.0.0.1` | Later |
| Login | Token in the OS keychain | Later |
| Client | Accounts, balances, positions, transactions and preferences, typed, raw JSON kept | done |
| Client | Rate limiting, retries for reads, correlation IDs in errors | done |
| Client | Orders' read endpoints, typed, raw JSON kept | done |
| Client | Every Market Data endpoint, typed, raw JSON kept; one symbol's quotes and one market's hours through `/quotes` and `/markets`, which answer the same | done |
| History | Recent transactions across all accounts (`schwabtx`) | done |
| History | Position and balance snapshots (`schwabtx snapshot`) | done |
| History | Snapshots on a daily schedule, with sample scheduler entries | done |
| History | Full backfill as far as Schwab serves, then incremental sync | M2 |
| History | Every transaction classified, with overrides | done |
| History | Local store of transactions, snapshots and schwab.com's files, with backups | done |
| History | Import of schwab.com History and Realized Gain/Loss CSVs, each transaction counted once | done |
| History | CSV and JSON Lines export | done |
| History | Portfolio Performance and Ghostfolio export | done |
| Lookups | Accounts, positions and balances at a glance (`schwabtx accounts`, `positions`, `balances`) | done |
| MCP | Read-only tools for accounts, balances, positions and transactions | done |
| MCP | Read-only tools for orders | done |
| MCP | Read-only tools for market data | done |
| MCP | Resources, a prompt, structured output, tool annotations, masked account numbers | done |
| MCP | Streamable HTTP on `127.0.0.1`, with a token and an `Origin` check | M7 |
| Returns | Per-account and whole-portfolio cash flows | done |
| Returns | Daily valuation series, exact or rebuilt, with gaps reported | done |
| Returns | TWR, MWR/XIRR, Modified Dietz, per account and in total | M4 |
| Returns | Income, fees, realized and unrealized gains | done |
| Returns | Benchmarks | M4 |
| Returns | Read-only SQL over the store | M4 |
| Trading | Preview-then-place with single-use preview IDs, replacements included | M5 |
| Trading | Your confirmation for every order; account, value and asset limits | M5 |
| Trading | Equity, option, spread, OCO, trigger and bracket orders; replace, cancel | M5 |
| Trading | Audit log | M5 |
| Streaming | One shared stream, order events triggering syncs, live quotes | M6 |
| Releases | Binaries, Homebrew, MCP Registry, MCP Bundle | M7 |

## Open questions

Most of these can be settled with a probe against a real account. Each has
the label that [the live mode](live.md#the-probes) gives it, Q1 to Q15, and
each one that can be settled so names its probe there, of the same label,
and the run it takes: the default run, or a watch or the rate probe, each
of which runs alone. CI runs every probe against the fake, which settles
nothing about Schwab, so a question stays open until a run against a real
account answers it.

- **Q1. How far back do transactions go, and what does Schwab return for a
  window older than that (an error or an empty list)?** Schwab documents at
  most a year per request but not how far back history reaches. One report
  ([regress#125](https://github.com/ssandy33/regress/issues/125)) quotes
  Schwab saying it starts when the account was enabled for thinkorswim.
  Another, in 2026, got empty lists for windows past an account's history
  ([schwab-cli](https://github.com/piekstra/schwab-cli/blob/main/docs/api.md)),
  so an empty window does not show that the history has ended. Probe: Q1, in
  the default run.
- **Q2. Does a fill between 6 PM and midnight in New York, in the futures or
  overnight sessions, carry its instant in `tradeDate`, or the next day's
  midnight?** A futures-option fill at 00:15 carried its instant. It decides
  which day such a fill is booked on. Probe: Q2, in the default run, which
  needs such a fill in your history.
- **Q3. When do initial balances move to the new session**, and do they then
  hold the close? A snapshot taken after that could stand for the close. The
  store keeps every snapshot, with both liquidation values and every balance
  figure, and the session each stands for, so which one stands for a close is
  a choice that milestone 4 makes when it reads them. Probe: Q3, a watch of
  balances (`-live.watch=balances`) from 15:45 in New York to 10:00 the next
  day, which needs holdings with prices.
- **Q4. Does the transactions `symbol` filter keep dividends and
  withholdings**, which name their security only in their description? Probe:
  Q4, in the default run, which needs a symbol in your history, other than
  SPY, VTI or one of a single character, with both a trade and a dividend or a
  W-8 withholding.
- **Q5. Does the per-account orders endpoint serve a year or only 60 days?**
  The spec and community clients disagree. Probe: Q5, in the default run,
  which needs an order that filled more than 67 days ago, within the year.
- **Q6. Does `scope=readonly` give a token that cannot trade?** It appears in
  Schwab's own spec. Most community clients send no scope, and the one project
  known to send `readonly` has reported no effect. If it works,
  `schwabtx login` should request it unless asked for trading, and the token
  file should record which kind of login it holds, so the server registers
  order tools only when trading is enabled and the token allows it. Switching
  trading on then takes one new login. Probe: Q6, in the default run after a
  login with `&scope=readonly` added to the login link. It reports the scope
  Schwab granted, but whether the token cannot trade stays open: only an order
  could show it, and the live mode sends none.
- **Q7. Does `previewOrder` work on live accounts?** One community server says
  it returns 404 there; others use it. No probe: it would need a POST, and the
  live mode only reads.
- **Q8. Are daily price bars adjusted for dividends, or only for splits?** If
  only for splits, the API has no record of a benchmark's past dividends, so
  total return before the first recorded dividend needs a file you import.
  Probe: Q8, over two default runs, one before the last close ahead of an
  ex-date of SPY or VTI and one after the ex-date; it needs the Market Data
  product.
- **Q9. How do you confirm an order in a client that cannot elicit?**
  jkoelker/schwab-mcp sends each order to Discord or Signal for approval. A
  command in your own terminal is simpler, but an assistant that can run shell
  commands, as coding agents can, could run it itself. No probe: it is a
  question of design, not of Schwab's API.
- **Q10. Are account hashes stable across logins and across developer apps?**
  Schwabdev's maintainer believes a new login changes them; other clients
  treat them as stable. The store keeps data by account number either way.
  Probe: Q10, over default runs either side of a new login, or with another
  app's key.
- **Q11. How do option expirations and assignments, transfers in kind,
  corporate actions, money market sweeps and other transfers show up in
  transactions?** No public sample shows an expiration, an assignment, a
  transfer in kind or a corporate action; those are probably
  RECEIVE_AND_DELIVER rows. This decides the classification rules in
  milestone 2. Until then the store books such rows `other`, flagged
  `awaits_probe` for you to set a category, and links them to History rows,
  whose actions say what they were; an answer is new rules and a rebuild.
  Probe: Q11, in the default run, which counts the shapes of the rows in your
  history, and so shows only the kinds of event your accounts have had.
- **Q12. Do transactions change after they post (pending to valid,
  cancellations), and how long after?** This decides the overlap for
  incremental syncs. The store records a changed row as a revision, with its
  raw JSON and the key paths that changed, a row that a complete read leaves
  out as gone, never deleted, and when each row was first seen, so whichever
  way the answer falls, nothing has been lost. Probe: Q12, over two default
  runs or more.
- **Q13. How soon after a fill does the trade appear in transactions?** This
  decides whether a sync triggered by a stream event needs a delayed re-check.
  Probe: Q13, a watch of fills (`-live.watch=fills`) for half an hour, during
  which you place a trade by hand.
- **Q14. How far under 120 a minute does Schwab refuse requests, and are
  bursts what it refuses?** It answers 429 with no Retry-After, and has done
  so to a client sending 19 a minute (see [the API
  notes](schwab-api.md#rate-limits)). This decides the limit's rate and burst.
  Probe: Q14, the rate probe (`-live.rate`), about ten minutes while nothing
  else uses the app key.
- **Q15. Does a refresh end the older access tokens, and does it ever change
  the refresh token?** Community clients suggest that it does not change the
  refresh token. The login code copes either way, but each answer saves
  requests. Probe: Q15, in the default run.

The valuation series of milestone 4 (`schwabtx values`) waits on the
questions below as well, which have no probe of their own yet. Each says
what would settle it, which for S4, S8 and S10 is a probe above, Q11, run
over the events that it asks about. Until one is settled, the series
leaves missing the days that its answer could change, unless a stretch
between two snapshots that agree settles them, and its reasons and fixes
name it by its label, as "open question S7": a label, not a snapshot's
ref.

- **S2. Does Schwab restate a trade's quantity after a later split, in the
  API's rows or in a later History export?** The series takes an API row's
  quantity as of its day, and holds a History row whose quantity another
  export gives otherwise in doubt (`quantity_basis_unknown`) until its own
  price or such a stretch settles it. A `transactions -json` read and a
  History export of the same trades, either side of a split, would settle
  it.
- **S3. Which sign does a History export give an option's Expired,
  Assigned and Exercised rows, of a long and of a short?** The series takes
  the sign that brings the contract to 0 from its opening row, or from a
  snapshot that holds it before its expiration, and holds a row that
  neither settles in doubt (`option_end_sign`). One real export with the end
  of a long option and of a short one would settle it.
- **S4. On which day do History and the API book the stock trade of an
  assignment or an exercise?** When it is booked on a later day than the
  option's end, the days between, on which the account holds neither, are
  missing (`assignment_unaligned`). The same export, and probe Q11, would
  settle it.
- **S6. Do Schwab's daily closes adjust for a stock dividend or a spin-off,
  as they do for a split?** A check of a price before a stock dividend
  settles which basis its closes are on when one basis alone fits, and else
  the days to five sessions after it are not priced (`share_event`); a
  spin-off's parent is not priced before it (`spin_off_parent`), nor are the
  new shares on the days within five sessions either side of it
  (`spin_off_window`). The daily bars of AMC around 2022-08-22 and of MMM
  around 2024-04-01, against the closes published then, would settle it.
- **S7. Where does a bank sweep's balance sit in a snapshot (in `savings`,
  in a position of the sweep's fund, or outside the account), and do sweep
  rows move `cashBalance`?** The series nets a sweep with its opposite,
  leaves the days between them missing when they are booked on two days
  (`sweep_split`), and holds a sweep without its opposite in doubt
  (`sweep_unpaired`). A snapshot and the transactions of an account with a
  bank sweep would settle it.
- **S8. Does a MONEY_MARKET row carry the fund's shares that it moves, and
  is the purchase of a money market fund a TRADE row of a MUTUAL_FUND?** The
  series holds a MONEY_MARKET row of cash and no shares in doubt
  (`money_market_cash`), since it may have moved as many shares of such a
  fund. Probe Q11, on an account that buys a money market fund, would
  settle it.
- **S10. Does every option that expires get a row of its end, in the API
  and in History, or can a position just vanish?** A path that holds an
  option after its expiration leaves its days missing
  (`option_without_end`). Probe Q11 over the expiration of an option held,
  with a snapshot before it and one after, would settle it.
- **S12. Does a TD Ameritrade account's trade in History carry a symbol and
  a quantity, or only its description?** The series holds such a row that
  moves no shares in doubt (`tda_trade`), since the shares it traded may be
  in no row of the store. One History export of an account converted from
  TD Ameritrade would settle it.
- **S13. Is a position's quantity of the session before, as a snapshot
  gives it (`previousSessionLongQuantity` and
  `previousSessionShortQuantity`), what the account held at the close of
  that session?** The series values no day by it, so that it leaves no day
  missing: of each snapshot that anchors its account, it compares those
  quantities with what the rows rebuild back from the snapshot at the end
  of the session before its market date, and notes a difference
  (`prev_session_differs`), as `prev_session_agrees` of `schwabtx values
  -json` says. It does not compare them where something breaks the path
  back to that session, as a day that no carrier covers or a row of
  unknown amount, quantity or day does, nor where a crossable stretch that
  does not agree lies on the way back to that session or holds it in
  doubt, which shows that the rows do not explain what the snapshots held
  on the way. A stretch is crossable when every day of it is covered, no
  counted row of unknown amount or quantity was posted between its
  anchors, and its account has no counted row of unknown day; one that is
  not crossable, which a day that no carrier covers or such a row may
  explain, keeps a snapshot from the comparison only when that day or row
  breaks the snapshot's own path back. Of the snapshots the series
  compares, one holding a position whose quantity changed after the close
  of the session before, though no row moved it, differs as an answer of
  no would. Snapshots fetched after the close of a session in which the
  account traded, before the next session opens and after it opens, would
  settle it, and with it when such a quantity moves to the next session,
  as Q3 asks of the initial balances.
- **U3. Should the series join the store's securities by their ids, the
  ticker, OCC symbol or CUSIP that the exports give, or by the store's own
  keys?** It joins them by their ids, noting it (`joined_by_id`), and never
  prices an id that two securities may share (`id_conflict`), as a ticker
  that two companies used: when they are one, `schwabtx edit K:… -same K:…`
  says so, and when they are two, the series cannot yet tell what an
  account held of each. No probe: it is a question of design.
- **U10. Should a row whose amount or quantity the store could not read
  break the paths across it, or count at the figure its source gave,
  rounded, with a note?** It breaks them (`unknown_row`), unless you say
  that the row moved nothing (`schwabtx edit REF -count no`). Such rows are
  rare: the store reads every figure that is exact, or within binary noise
  of it (see [the store's units](store.md#units-and-times)). No probe: it is
  a question of design.

## Risks

- **Schwab changes the rules.** It could restrict API access for AI agents or
  change the Individual tier. The project stays on documented endpoints and
  your own developer app, the route Schwab provides for reaching your own
  accounts.
- **Schwab's retail MCP pilot** may grow into a general official server that
  makes parts of milestone 3 redundant. The local history and the return
  calculations are the parts it is least likely to cover. That is why the
  history comes first (milestone 2), and why the client, the store and the
  calculations do not depend on this project's MCP server. If such a server
  appears before milestone 3 is done, the calculations and `schwabtx perf`
  from milestone 4 can go ahead of it; only their MCP tools need the server.
- **Trading mistakes are costly.** Hence opt-in, preview-then-place, your
  confirmation, limits and an audit log, and why trading waits until the
  read-only server has been in use for a while.
- **The weekly login** is a fixed cost of Schwab's API. The tools warn early,
  the scheduled snapshot tells you at least a day before the login lapses
  and again once it has, and the login itself takes a minute.
