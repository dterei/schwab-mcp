# The store

`schwabtx` keeps your history in a store: one SQLite file on your computer.
It holds what Schwab's API returned, the snapshots that `schwabtx snapshot`
takes, the files you export from schwab.com, and your decisions about them,
and it never deletes any of them. From those it derives, by rules with a
version, what a calculator reads: each transaction once, with a category,
whether it counts, and why.

This page is the reference: what the store holds and where, how it is
opened and written, the commands with what they print, importing
schwab.com's files and the snapshot file, counting each transaction once and
settling what the store flags, exports, Schwab's daily prices, each day's
value, the income and the realized gains of a period, backups, privacy, the
views that later milestones read, and the tests' time. The
commands' flags are in the [CLI's README](../cmd/schwabtx/README.md#the-store),
and what schwab.com's exports hold is in [Schwab's exports](schwab-exports.md).

None of the store's commands logs in or reaches the network but
`schwabtx prices`, which asks Schwab for the daily prices of what your
accounts hold and have held, and records them
([Fetching prices](#fetching-prices)); no other reads `SCHWAB_APP_KEY` or
the token file.

Each command shown after a `$` is followed by what it printed, on the store
of the [walk-through](#a-walk-through); the messages quoted without a
command name the store's file as `PATH`.

## Where it lives

The store is the file that `-store PATH` names, else `SCHWAB_STORE_FILE`,
else `history.db` in a folder `schwabtx` of your user config directory:

| System | Default |
| --- | --- |
| Linux | `~/.config/schwabtx/history.db` (or under `$XDG_CONFIG_HOME`) |
| macOS | `~/Library/Application Support/schwabtx/history.db` |
| Windows | `%LocalAppData%\schwabtx\history.db` |

On Windows it is in `%LocalAppData%`, not in `%AppData%` beside the token
file, because `%AppData%` roams: a roaming profile copies its files when you
sign in and out, a scheduled run can overlap that, and copying an SQLite
file while it is in use, with its `-wal`, can leave a damaged copy. On
Linux and macOS it is never in the cache directory, which those systems may
empty: the store holds history that Schwab no longer serves, the files you
imported and your decisions.

**Permissions.** On Linux and macOS the store is made readable only by you,
before SQLite opens it, so that its `-wal` and `-shm` are private too, and a
folder it makes for it can be entered only by you. A store that others
could read is made private once it has been read as a schwabtx store, with
a warning:

```
warning: PATH could be read by others; it is now readable only by you
```

On Windows the files take their folder's permissions, which at the default
location means only you; keep a store you name with `-store` inside your
user profile.

**Local disks only.** SQLite's write-ahead log, which the store uses so that
a sync, a scheduled snapshot import and the MCP server can share it, needs
shared memory and file locks that network file systems do not give. A store
on NFS, SMB, AFP, WebDAV, 9P (WSL's `/mnt/c`) or a FUSE mount of a network
(sshfs, rclone and the like) is refused:

```
error: the store must be on a local disk: PATH is on a network file system (nfs), where SQLite's WAL mode can damage it; put it on a local disk with -store PATH or SCHWAB_STORE_FILE
```

A store on another FUSE file system, or in a folder that a sync service
copies (Dropbox, OneDrive, Google Drive, iCloud Drive), is opened with a
warning. Keep it out of them: a sync service that copies the store while it
is open can leave a damaged copy, and two computers that each open their
copy make two histories that cannot be merged.

## Its files are one thing

The store is three files: `history.db`, `history.db-wal` and
`history.db-shm`. A writer that is killed can leave committed changes only
in `history.db-wal`, which the next process to open the store moves into
`history.db`. So:

- Never copy, move or delete one of the three without the others, and never
  copy any of them while `schwabtx` (or the MCP server, later) has the store
  open.
- Copy the store with `schwabtx store backup FILE`, which makes a
  consistent, private copy while others go on using the store.
- Put a backup back with `schwabtx store restore BACKUP`, which writes it
  into the store through SQLite, never by copying a file over
  `history.db`. A file copied over `history.db` beside a `-wal` left by a
  killed writer is read with that `-wal`, which turns it into neither the
  backup nor the store.

Beside them are the store's other files: `history.db.migrate.lock`, which a
change of schema takes, `history.db.sync.lock`, which `schwabtx prices`
takes while it runs and the sync will take, so that only one of them asks
Schwab at a time, and `history.db.schema<N>.<time>.bak`, a backup made
before a newer `schwabtx` changes the schema. Leave the lock files in
place; they stay empty.

**An orphan journal.** If `history.db` is missing, or empty, but
`history.db-wal` or `history.db-shm` is there, the store refuses to open
rather than adopt a journal that belongs to another store:

```
error: PATH is missing but PATH-wal is here: the journal of an earlier store whose database was moved or deleted; move history.db-wal and history.db-shm to where history.db went, or remove them if you mean to discard that store
```

Put the database back beside its journal, or, if you mean to start again,
remove the two journal files.

**The store's files are never inputs or outputs.** On Linux and macOS,
closing any descriptor of a file drops every lock that a process holds on
it, so a process that read the store's own files by path while it had the
store open could lose another process's commits. `schwabtx import` checks
every file it is given before it reads any, reads them all before it opens
the store, and refuses the store's files; `export -o`, `export -dir` and
`store backup` refuse to write over them, by name, so that a file that does
not exist yet is refused too:

```
$ schwabtx import .config/schwabtx/history.db-wal
error: .config/schwabtx/history.db-wal is the store itself (or one of its files: history.db-wal); nothing was imported
$ schwabtx export -o .config/schwabtx/history.db-wal
error: -o .config/schwabtx/history.db-wal would replace the store itself (or one of its files); choose another name
```

So `schwabtx import ~/.config/schwabtx/*` is safe while a sync runs: it
refuses, and imports nothing.

## Opening and writing

`schwabtx import` and `schwabtx store restore` make the store when it is
missing, and say so (`new store at PATH`); their dry runs (`-dry-run`) do
not, nor does an import of a file it refuses. Every other command refuses a
missing store and makes nothing:

```
$ schwabtx status -store nothing.db
error: no store at /home/you/nothing.db yet; schwabtx import makes one
```

Before anything can change a file, the store reads it through a connection
that cannot write: a file that is not a schwabtx store, such as another
program's SQLite database named by mistake, is refused and left exactly as
it was (`PATH is not a schwabtx store (it is another program's SQLite file);
nothing in it was changed`), and a file that SQLite cannot read is reported
damaged, with what to do (see [Backup and restore](#backup-and-restore)).

**Writes.** Each command's writes are one transaction: an import of several
files saves all of them or none, and a refused file leaves the store as it
was. A write takes the store's write lock as it starts, so that it never
reads and then fails to write. SQLite does not queue processes that wait for
the lock, so a write that finds it taken is rolled back and tried again,
after a pause that grows, for up to two minutes. Once it has waited a few
seconds (SQLite's own wait for the lock, five seconds, comes first) it says
so:

```
waiting for another schwabtx process that is writing to the store...
```

and after two minutes it gives up and saves nothing:

```
error: the store at PATH stayed locked by another process for 2m0s while importing 2 files; nothing was saved; is a sync or an import running?
```

Reads never wait for writes: they see the store as of the last commit.

**Versions.** The store records three versions: of its schema, of the rules
it derives with, and of the NYSE calendar. A `schwabtx` that finds an older
store brings it up to its own: before it changes the schema it backs the
store up beside it (`backed the store up to FILE before updating its
schema`), and when its rules or calendar are newer it derives again (`updated
the store's derived data for this schwabtx (rules 1 -> 2)`, `recomputed
market dates for calendar 2`). A store written by a newer `schwabtx` is
refused, and so is every write of an older process that is still running
when a newer one has changed the store:

```
error: the store at PATH was written by a newer schwabtx (schema N, rules R, calendar C); update this schwabtx, and the one your scheduled task runs
```

Update every `schwabtx` that uses the store, the one your scheduled task
runs included. There are no downgrades: to go back to an older `schwabtx`,
restore with it a backup made before the newer one changed the store, such
as the `history.db.schema<N>.<time>.bak` it made.

**Reading without writing.** A program that must never change the store,
such as the MCP server, opens it with `history.OpenReader`. That never
makes a store or its folder, never writes a row, never changes the store's
schema, derived data or journal mode, never changes a file's permissions
itself, and reads only through connections that refuse a write and never
create the store's database, so that a store moved aside while it reads is
not made again empty. SQLite makes the `-wal` and `-shm` beside the
database while it reads, as it does for any reader of a store in WAL mode,
so the store's folder must be writable; it gives an empty `-wal` or `-shm`
the database's permissions when it opens one; and the last connection to
close, of whichever process, copies the `-wal`'s committed pages into the
database, which changes no row. It refuses a missing store, and a store that
a newer `schwabtx` wrote, as above. A store that an older `schwabtx` last
wrote, or one not in WAL mode, it refuses until a `schwabtx` of this version
opens it, which brings it up to date:

```
error: the store at PATH was last brought up to date by an older schwabtx (schema N, rules R, calendar C); any schwabtx command of this version that opens it, such as schwabtx status, brings it up to date
```

A store that a newer `schwabtx` derived with newer rules or a newer calendar
it reads as it is. A store that others can read it reports, and never makes
private itself; any `schwabtx` command that opens it makes it readable only
by you. An empty `-wal` that others could read beside a private database is
not reported: SQLite makes it private as it opens it, as above, and it holds
nothing.

## A walk-through

These are the commands as a first session uses them, with what they printed
on a store made for this page from the project's test fixtures: three
accounts ending in 135, 398 and 783, the snapshots of six evenings, the
output of `schwabtx transactions -json`, and a History export, its CSV twin
and a Realized Gain/Loss export of the account ending in 135. Every account
number, amount and file in it is made up. The store is in its default place
for a user whose home is `/home/you`, on Linux.

### Snapshots

`schwabtx import` with no file imports the snapshot file that `schwabtx
snapshot` writes:

```
$ schwabtx import
snapshots.jsonl: snapshot file, 6 lines: 18 new snapshots, 0 already held
new store at /home/you/.config/schwabtx/history.db
1 file imported into /home/you/.config/schwabtx/history.db
```

A snapshot file only grows, so import it as often as you like: lines the
store holds are known, and only new ones are added. A scheduled script can
run `schwabtx import` after `schwabtx snapshot`; the scheduler scripts in
[`cmd/schwabtx/schedule`](../cmd/schwabtx/schedule) do not, so that the
snapshot, which cannot be taken again later, never waits for the store.

Each snapshot stands for the last NYSE session that had closed when it was
taken: an evening snapshot stands for that day's close, one taken after
midnight in New York still for the day before, one on a weekend or a
holiday for the last session before it, from a calendar with the early
closes. A snapshot taken while the market is open stands for the session
before and is marked `in_session`; it fills no gap. The sessions between an
account's first and last snapshot that no snapshot stands for are gaps,
which `status` counts and `export -what gaps` lists.

### API rows, until the sync exists

`schwabtx sync`, which will read your transactions from Schwab's API into
the store, waits for the live probes (see the
[roadmap](ROADMAP.md#m2-full-transaction-history-stored-locally)). Until
then, the output of `schwabtx transactions -json` gives the store Schwab's
own rows:

```sh
schwabtx transactions -json -n 100000 -lookback 3650 > ~/Downloads/transactions.json
```

```
$ schwabtx import Downloads/transactions.json
transactions.json: schwabtx transactions -json output, 14 rows
  A2 ...398: 5 rows, 5 new to the store, 0 already held
  A1 ...135: 9 rows, 9 new to the store, 0 already held
1 file imported into /home/you/.config/schwabtx/history.db
```

Such a file only adds: a transaction the store holds stays as it is. Its
rows give their account weaker coverage than the sync will, `api_file`: the
days strictly inside the span of the rows of each account. Its first and
last days are left out, since `-n` may have cut the oldest day and the
newest may have gained rows since. A file made with `-types` that leaves
out a type holds some types only, and nothing in it says so, so
`schwabtx transactions` says it on stderr: after importing such a file,
mark it filtered with `schwabtx edit F… -completeness filtered`, which
withdraws its `api_file` coverage, or a valuation would take its days as
whole.

### History exports

Export History from schwab.com (Accounts > History, Export) as JSON, which
states its dates and a total, for every type and no symbol (see
[Schwab's exports](schwab-exports.md)). `-dry-run` shows what an import
would do and saves nothing:

```
$ schwabtx import -dry-run Downloads/Individual_XXX135_Transactions_20240601-090000.json
Individual_XXX135_Transactions_20240601-090000.json: History export (JSON) of A1 ...135,
    2023-02-01 to 2024-05-31 (as the file states), 11 rows
  11 transactions new to the store, 0 already held (another file had them)
  linked to Schwab's API rows: 8; uncertain: 0; held out (inside the API's dates, no API row): 1;
    outside the API's dates (counted from the file): 2
  completeness: unknown; if you exported every type and no symbol, say so: schwabtx edit Fe7a63ed0 -completeness complete
nothing was saved (-dry-run)
```

The account comes from the file's name, which holds the last three digits of
its number (`XXX135`); give `-account` when the name has none, or when two of
your accounts end in the same digits. Several files go in one command, all
or none:

```
$ schwabtx import Downloads/Individual_XXX135_Transactions_20240601-090000.json Downloads/Individual_XXX135_Transactions_20240601-090000.csv Downloads/XXXX0135_GainLoss_Realized_Details_20240601-090000.csv
Individual_XXX135_Transactions_20240601-090000.json: History export (JSON) of A1 ...135,
    2023-02-01 to 2024-05-31 (as the file states), 11 rows
  11 transactions new to the store, 0 already held (another file had them)
  linked to Schwab's API rows: 8; uncertain: 0; held out (inside the API's dates, no API row): 1;
    outside the API's dates (counted from the file): 2
  completeness: unknown; if you exported every type and no symbol, say so: schwabtx edit Fe7a63ed0 -completeness complete
Individual_XXX135_Transactions_20240601-090000.csv: History export (CSV) of A1 ...135,
    2023-02-01 to 2024-05-01 (from its rows), 11 rows
  0 transactions new to the store, 11 already held (another file had them)
  linked to Schwab's API rows: 8; uncertain: 0; held out (inside the API's dates, no API row): 1;
    outside the API's dates (counted from the file): 2
  warning: coverage_from_rows: it states no range, and none was given: its range is its rows', 2023-02-01 to 2024-05-01
  completeness: unknown; if you exported every type and no symbol, say so: schwabtx edit F0869ae0a -completeness complete
XXXX0135_GainLoss_Realized_Details_20240601-090000.csv: Realized Gain/Loss export (Lot Details) of A1 ...135,
    2024-01-01 to 2024-05-31 (as the file states), 1 lot
  1 lot new to the store, 0 already held (another file had them)
3 files imported into /home/you/.config/schwabtx/history.db; 1 item waits for you: schwabtx status -review
```

The CSV is the same export as the JSON, so its 11 rows are the JSON's 11
transactions and add none. Of the 11, 8 are rows the API holds, which the
API's record stands for; 2 are older than the API's history, so the file is
their record; and one, a Bank Interest row, has no API row although the
API's rows cover its day, so it is held out until you say what it is. A file
imported again adds nothing:

```
$ schwabtx import Downloads/Individual_XXX135_Transactions_20240601-090000.json
Individual_XXX135_Transactions_20240601-090000.json: History export (JSON)
  warning: already imported as Fe7a63ed0 for A1 ...135; if it is for another account: schwabtx edit Fe7a63ed0 -account ACCOUNT
0 files imported (1 already held) into /home/you/.config/schwabtx/history.db; 1 item waits for you: schwabtx status -review
```

A file that is none of these is refused by what it is, and then nothing is
imported:

```
$ schwabtx import Downloads/notes.txt
error: notes.txt is not a file schwabtx knows how to import; nothing was imported
```

### Status

```
$ schwabtx status
store     /home/you/.config/schwabtx/history.db (639.0 kB), schema 2, rules 1, calendar 1 (checked to 2028)
ACCOUNT    API DATES                 FILE DATES                SNAPSHOTS                 GAPS
A1 ...135  2023-06-13 to 2025-06-01  2023-02-01 to 2024-05-31  2026-11-02 to 2026-11-10  1, and 1 session since
A2 ...398  2025-01-15 to 2026-08-03  -                         2026-11-02 to 2026-11-10  1, and 1 session since
A3 ...783  -                         -                         2026-11-02 to 2026-11-10  1, and 1 session since
ledger: 14 from the API, 2 from files only; 8 file transactions linked to API rows
to review: 1 held out
  (schwabtx status -review)
```

API DATES are the days the API's rows cover (here, the `api_file` days of the
`-json` file), FILE DATES those of History files, SNAPSHOTS the first and
last market dates of the account's snapshots, and GAPS the sessions between
them without a snapshot, and those that have closed since the last one.
`-account` limits it to one account, and `-show-accounts` prints full
account numbers.

`status -review` lists what waits for you, each with the command that
settles it; `-all` adds what is flagged for information only:

```
$ schwabtx status -review
Held out: Bank Interest (1): no API transaction is these, though the API's dates hold them; not counted until you say
  Ce7a63ed0.6  A1 ...135  2024-03-14  Bank Interest  0.37
      api_file: the API's dates here are those of a schwabtx transactions -json file
      if no API row is it: schwabtx edit Ce7a63ed0.6 -link none
  if the API never shows such rows: schwabtx edit -action 'Bank Interest' -policy count
Snapshot gaps (3): market sessions that no snapshot taken after their close stands for
  A1 ...135
      1 session without a snapshot: 2026-11-04
      1 session has closed since the last snapshot, of 2026-11-10; schwabtx snapshot takes one
  A2 ...398
      1 session without a snapshot: 2026-11-04
      1 session has closed since the last snapshot, of 2026-11-10; schwabtx snapshot takes one
  A3 ...783
      1 session without a snapshot: 2026-11-04
      1 session has closed since the last snapshot, of 2026-11-10; schwabtx snapshot takes one
```

A gap cannot be filled: Schwab reports positions and balances only as of
now. It is listed so that you know which days milestone 4 will have to
rebuild rather than read.

`status REF` prints one thing in full: an entry with its flags, revisions,
match and rows; a file with its coverage and what became of its rows; a lot,
a snapshot, a security's key or an account:

```
$ schwabtx status Ce7a63ed0.6
Ce7a63ed0.6: file transaction of A1 ...135
  source          file
  day             2024-03-14
  posted_date     2024-03-15
  kind            Bank Interest
  description     BANK INT ...424 SCHWAB BANK
  amount          0.37
  fees            0.00
  gross           0.37
  quantity_as_of  2024-06-01
  category        interest
  category_rule   file.income
  counted         0
  counted_why     held_out
  flags           held_out
Flags:
  held_out: api_file
Rows:
  Fe7a63ed0 row 6  line 66  2024-03-15  Bank Interest  BANK INT ...424 SCHWAB BANK  0.37
  F0869ae0a row 6  line 7  2024-03-15  Bank Interest  BANK INT ...424 SCHWAB BANK  0.37  (shown)
```

```
$ schwabtx status T73508261946
T73508261946: API transaction of A1 ...135
  source          api
  day             2024-04-04
  time            2024-04-04T15:56:07Z
  kind            TRADE
  description     Dividend Reinvest
  amount          -2.70
  fees            0.00
  gross           -2.70
  quantity        0.0378
  price           71.42857
  symbol          BND
  security_key    i:4417302
  category        buy
  category_rule   trade.reinvest
  counted         1
  counted_why     api
  matched_with    Ce7a63ed0.2
  activity_id     73508261946
  trade_day       2024-04-04
  settlement_day  2024-04-08
  status          VALID
  sub_account     CASH
  position_id     3926184811
  revisions       1
  first_seen_at   2026-11-12T12:40:42.617Z
  first_seen_by   file
  latest_seen_at  2026-11-12T12:40:42.617Z
Revisions:
  revision 1  first seen 2026-11-12T12:40:42.617Z by file  last seen 2026-11-12T12:40:42.617Z
Matched with:
  Ce7a63ed0.2  unique  score 95.0
```

### Refs

Commands print and take refs, in any case; none starts with `#`, which a
shell reads as a comment:

| Ref | Names | Stable because |
| --- | --- | --- |
| `A3` | an account, by its number in the store | accounts are never deleted |
| `T73508261941` | an API transaction, by Schwab's activity ID (with `-account` when two accounts share one) | it is Schwab's id |
| `T~20260302T143027.1f2e3d4c5b6a` | an API transaction without an activity ID: its time and the start of its digest | while the row is unchanged |
| `C3a9e21b0.17` | a transaction of History files: the start of the SHA-256 of the file whose row opened it, and that row's number | while that file is imported and the row opens it |
| `F3a9e21b0` | an imported file: the start of its SHA-256 | the file's bytes |
| `L5c1d2e3f.4` | a closed lot of Realized Gain/Loss files, as for `C` | as for `C` |
| `S812` | a snapshot | snapshots are never deleted |
| `K:i:1973757747` | a security's key: `i:` Schwab's instrument ID, `c:` a CUSIP, `x:` a History export's `ItemIssueId`, `s:EQUITY:XYZ` a symbol of a position, `s:FILE:XYZ@2026-11-11` a symbol of a file exported that day | Schwab's ids, or the symbol |

The hex of `F`, `C` and `L` refs is the shortest start of 8 digits or more
that no other file shares, and any start that names one thing will do
(`C3a9e.17`); one that names several is an error that lists them. Your
decisions do not depend on `C` and `L` refs: a decision names a row of a
file and follows the transaction that holds it (see [Your
decisions](#your-decisions)).

### Edit

`schwabtx edit REF OPTION...` records your decisions, which the store
applies after its own rules, and prints what each changed:

```
$ schwabtx edit Ce7a63ed0.6 -link none -note "Bank Interest is not in the API"
Ce7a63ed0.6 -link none: recorded
  Ce7a63ed0.6: not counted (held out: the API covers its dates) -> counted (your decision)
$ schwabtx edit Fe7a63ed0 -completeness complete -note "every type, no symbol"
Fe7a63ed0 -completeness complete: recorded; no transaction is booked otherwise
$ schwabtx edit T73508261949 -category fee
T73508261949 -category fee: recorded
  T73508261949: interest -> fee (yours; the rule said doi.interest)
$ schwabtx edit T73508261949 -category auto
T73508261949 -category auto: recorded
  T73508261949: fee -> interest (the rule doi.interest)
$ schwabtx edit -action "Bank Interest" -policy count
held-out rows of "Bank Interest": count: recorded; no transaction is booked otherwise
$ schwabtx edit A2 -start 2025-01-13
A2 -start 2025-01-13: recorded; no transaction is booked otherwise
  A2 ...398 started on 2025-01-13: each day before it is worth 0
$ schwabtx edit K:c:00507V109 -worthless 2026-11-06
K:c:00507V109 -worthless 2026-11-06: recorded; no transaction is booked otherwise
  K:c:00507V109: its security is worth 0 on each day from 2026-11-06, in every account, unless a mark or a trade's price from that day is not 0
```

`auto` withdraws a decision; `-note` says why, and is kept with it. Commands
that `status` prints for you to copy are quoted for your shell where a ref
needs it.

### Export

`schwabtx export` writes the ledger, the counted transactions, as CSV to
stdout, or to a file with `-o`; a summary goes to stderr:

```
$ schwabtx export -o ledger.csv
wrote 17 rows ledger to ledger.csv
  A1 ...135: api_file 2023-06-13 to 2025-06-01; file 2023-02-01 to 2024-05-31; realized 2024-01-01 to 2024-05-31; snapshot 2026-11-02 to 2026-11-10
  A2 ...398: api_file 2025-01-15 to 2026-08-03; snapshot 2026-11-02 to 2026-11-10
  A3 ...783: snapshot 2026-11-02 to 2026-11-10
```

`ledger.csv` then holds:

```
ref,account_id,account,source,day,time,kind,description,amount,fees,gross,quantity,quantity_as_of,price,symbol,security_key,category,pair_kind,pair_ref,pair_account_id,flags
Ce7a63ed0.11,1,...135,file,2023-02-01,,MoneyLink Transfer,"Tfr EXAMPLE BANK, N, HOLDER NAME",500.00,0.00,500.00,,2024-06-01,,,,deposit,,,,
Ce7a63ed0.10,1,...135,file,2023-03-10,,Buy,VANGUARD SMALL CAP VALUE ETF,-320.00,0.00,-320.00,2,2024-06-01,160,VBR,x:66000002,buy,,,,
T73508261953,1,...135,api,2023-06-12,2023-06-12T14:20:31Z,CASH_RECEIPT,Funds Received,150.00,0.00,150.00,,,,,,deposit,,,,
T73508261952,1,...135,api,2023-07-19,2023-07-19T07:32:10Z,ELECTRONIC_FUND,ACH Credit Received,2500.00,0.00,2500.00,,,,,,deposit,,,,
T73508261951,1,...135,api,2023-12-15,2023-12-15T16:02:55Z,WIRE_IN,Wire Incoming,10000.00,0.00,10000.00,,,,,,deposit,,,,
Ce7a63ed0.6,1,...135,file,2024-03-14,,Bank Interest,BANK INT ...424 SCHWAB BANK,0.37,0.00,0.37,,2024-06-01,,,,interest,,,,
T73508261947,1,...135,api,2024-03-15,2024-03-15T23:36:04Z,TRADE,Sell Trade,83.27,0.00,83.27,-0.4513,,184.51,VBR,i:4417355,sell,,,,
T73508261950,1,...135,api,2024-04-04,2024-04-04T15:54:14Z,DIVIDEND_OR_INTEREST,Ordinary Dividend~BND,3.86,0.00,3.86,,,,BND,i:4417302,dividend,,,,
T73508261954,1,...135,api,2024-04-04,2024-04-04T15:54:15Z,JOURNAL,W-8 Withholding~BND,-1.16,0.00,-1.16,,,,BND,i:4417302,tax,,,,
T73508261946,1,...135,api,2024-04-04,2024-04-04T15:56:07Z,TRADE,Dividend Reinvest,-2.70,0.00,-2.70,0.0378,,71.42857,BND,i:4417302,buy,,,,
T73508261949,1,...135,api,2024-04-30,2024-05-01T01:18:44Z,DIVIDEND_OR_INTEREST,Free Balance Interest Adjustment,0.42,0.00,0.42,,,,,,interest,,,,
T73508261945,2,...398,api,2025-01-14,2025-01-14T05:15:12Z,TRADE,,-1052.82,2.82,-1050.00,1,,21,/ESH25_P5050:XCME,i:205187341,buy,,,,
T73508261944,2,...398,api,2025-01-21,2025-01-21T16:05:12Z,TRADE,,-400.67,0.67,-400.00,2,,2,XYZ   250221P00040000,i:219771034,buy,,,,
T73508261943,1,...135,api,2025-06-02,2025-06-02T14:30:27Z,TRADE,,-605.46,0.00,-605.46,3,,201.82,AAPL,i:1973757747,buy,,,,
T73508261942,2,...398,api,2026-03-13,2026-03-13T13:55:09Z,TRADE,,603.36,0.04,603.40,-1,,603.4,META,i:1940083512,sell,,,,
T73508261948,2,...398,api,2026-07-15,2026-07-15T14:40:03Z,DIVIDEND_OR_INTEREST,Ordinary Dividend~XYZ,25.00,0.00,25.00,,,,XYZ,i:1854092,dividend,,,,security_by_name
T73508261941,2,...398,api,2026-08-04,2026-08-04T15:22:41Z,TRADE,,311.31,0.69,312.00,-1,,3.12,XYZ   260918C00050000,i:219834765,sell,,,,
```

`-account`, `-from` and `-to` select rows, and `-format jsonl` writes JSON
Lines:

```
$ schwabtx export -account A1 -from 2024-04-01 -to 2024-04-30 -format jsonl
{"ref":"T73508261950","account_id":1,"account":"...135","source":"api","day":"2024-04-04","time":"2024-04-04T15:54:14Z","kind":"DIVIDEND_OR_INTEREST","description":"Ordinary Dividend~BND","amount":3.86,"fees":0.00,"gross":3.86,"quantity":null,"quantity_as_of":null,"price":null,"symbol":"BND","security_key":"i:4417302","category":"dividend","pair_kind":null,"pair_ref":null,"pair_account_id":null,"flags":null}
{"ref":"T73508261954","account_id":1,"account":"...135","source":"api","day":"2024-04-04","time":"2024-04-04T15:54:15Z","kind":"JOURNAL","description":"W-8 Withholding~BND","amount":-1.16,"fees":0.00,"gross":-1.16,"quantity":null,"quantity_as_of":null,"price":null,"symbol":"BND","security_key":"i:4417302","category":"tax","pair_kind":null,"pair_ref":null,"pair_account_id":null,"flags":null}
{"ref":"T73508261946","account_id":1,"account":"...135","source":"api","day":"2024-04-04","time":"2024-04-04T15:56:07Z","kind":"TRADE","description":"Dividend Reinvest","amount":-2.70,"fees":0.00,"gross":-2.70,"quantity":0.0378,"quantity_as_of":null,"price":71.42857,"symbol":"BND","security_key":"i:4417302","category":"buy","pair_kind":null,"pair_ref":null,"pair_account_id":null,"flags":null}
{"ref":"T73508261949","account_id":1,"account":"...135","source":"api","day":"2024-04-30","time":"2024-05-01T01:18:44Z","kind":"DIVIDEND_OR_INTEREST","description":"Free Balance Interest Adjustment","amount":0.42,"fees":0.00,"gross":0.42,"quantity":null,"quantity_as_of":null,"price":null,"symbol":null,"security_key":null,"category":"interest","pair_kind":null,"pair_ref":null,"pair_account_id":null,"flags":null}
wrote 4 rows ledger
  A1 ...135: api_file 2023-06-13 to 2025-06-01; file 2023-02-01 to 2024-05-31; realized 2024-01-01 to 2024-05-31; snapshot 2026-11-02 to 2026-11-10
```

`-what` names another table, or with `-dir` several, or `all`:

```
$ schwabtx export -what all -dir export
wrote 17 rows ledger, 25 rows entries, 14 rows transactions, 41 rows legs, 11 rows file-transactions, 4 rows imports, 18 rows snapshots, 36 rows positions, 1050 rows balances, 1 row lots, 3 rows gaps, 3 rows flags, 7 rows coverage, 14 rows securities, 0 rows prices, 0 rows price-reads to export
  A1 ...135: api_file 2023-06-13 to 2025-06-01; file 2023-02-01 to 2024-05-31; realized 2024-01-01 to 2024-05-31; snapshot 2026-11-02 to 2026-11-10
  A2 ...398: api_file 2025-01-15 to 2026-08-03; snapshot 2026-11-02 to 2026-11-10
  A3 ...783: snapshot 2026-11-02 to 2026-11-10
$ schwabtx export -what ledger,snapshots
error: -what ledger,snapshots needs -dir
```

[Exports](#exports) has the tables, their columns and formats, and how
`-format pp` and `-format ghostfolio` write the ledger for [Portfolio
Performance and Ghostfolio](#portfolio-performance-and-ghostfolio) to
import.

### Upkeep

```
$ schwabtx store check
the store is sound: /home/you/.config/schwabtx/history.db
$ schwabtx store rebuild
derived everything in /home/you/.config/schwabtx/history.db again from the evidence
$ schwabtx store backup history-backup.db
backed the store up to /home/you/history-backup.db; schwabtx store restore /home/you/history-backup.db puts it back
$ schwabtx store backup history-backup.db
error: backing the store up: /home/you/history-backup.db exists; choose a new name
```

`store check` runs SQLite's integrity and foreign key checks and checks
what the derived data must hold (no transaction counted twice, every match
with both sides in one account, pairs that agree), and exits 1 on any
problem. `store rebuild` derives everything again from the evidence: what
the derivation at the end of each write gives, so it changes nothing unless
something is wrong. A command that schwabtx prints for you to copy, such as
the restore after a backup, or one in a flag's detail, a review item, a
warning or a refusal, names the store with `-store` when it is not the one a
command opens without it (an export, which is data, keeps a flag's detail as
the store holds it). `-forget` sets an imported file aside, and `-undo` brings
it back:

```
$ schwabtx import -forget F0869ae0a
set aside F0869ae0a (Individual_XXX135_Transactions_20240601-090000.csv): 0 transactions that no other file holds were set aside, 11 stay (also in Fe7a63ed0), and your decisions on them follow them
bring it back with: schwabtx import -forget F0869ae0a -undo
$ schwabtx import -forget F0869ae0a -undo
brought back F0869ae0a (Individual_XXX135_Transactions_20240601-090000.csv): 0 transactions that no other file holds are back, 11 stay (also in Fe7a63ed0)
```

A file set aside stays in the store, bytes and all: setting aside is a
decision, which `-undo` withdraws. Imported again, it is refused, with the
command that brings it back, and nothing is imported.

## Importing files

`schwabtx import FILE...` tells each file by its content, never its name or
extension:

| File | What the store takes from it |
| --- | --- |
| a snapshot file of `schwabtx snapshot` | each account's snapshot, once whatever file or sync brings it; its accounts |
| `schwabtx transactions -json` output | Schwab's API rows, attributed by each row's account number (or `-account`), and `api_file` coverage |
| a History export of schwab.com, CSV (every layout since 2014) or JSON | its rows, each transaction once across files, matched to the API's |
| a Realized Gain/Loss export's Lot Details (CSV) | each closed lot once across files, with its versions |

Anything else, Schwab's other exports included (Positions, Equity Awards,
Schwab Bank, the open lots' details, the Realized Gain/Loss summary, the XML
History export), is refused with what it is, and then nothing is imported.
[Schwab's exports](schwab-exports.md) says how to export each file, and what
the import reads and checks.

- **The account.** A History file's name holds the account's last three
  digits (`Individual_XXX135_...`), a Realized file's its last four
  (`XXXX0135_...`), and older files say it in their first line. `-account`
  names it when the file does not, or settles digits that two accounts
  share (`A1`, more digits, or the nickname); a file whose digits are not its
  account's is refused unless you say `-force`, as for a renamed file. A file
  imported for the wrong account is moved with `schwabtx edit F… -account
  A2`.
- **Its dates.** A History JSON states its range, and so do the CSVs of
  2021 and before. The current CSV states none: give it with `-from` and
  `-to`, or later with `edit F… -from DATE -to DATE`; else its rows' oldest
  and newest dates stand for it, with a warning. See [Coverage](#coverage).
- **Its completeness.** Nothing in an export says whether you filtered it by
  type or symbol. `-all-types` says you did not, `-filtered` that you did;
  else the store establishes it, or leaves it `unknown`. See
  [Completeness](#completeness).
- **Each file once.** The store knows a file by its SHA-256: the same bytes
  again add nothing, whatever the file's name.

The file's name is kept as Schwab wrote it, its stamp
(`_20240601-090000`) and masked digits included; only free text in it that
holds 8 digits or more, a nickname say, is masked.

## Evidence and what is derived

Everything the store holds is one of two things:

- **Evidence**: what Schwab, a file or you gave. Each API read (what it
  asked, when, and what came back), each transaction's first and latest raw
  JSON and the first raw JSON of each revision, what a complete read did not
  return, each snapshot element as the file held it, each imported file's
  bytes, each of your decisions, and each read of price history with each
  set of figures a candle has had and the days a read left out
  ([Prices](#prices)). Evidence is never deleted, and SQLite triggers
  refuse to change it, but for what only moves forward, such as a
  transaction's latest raw JSON.
- **Derived data**: what versioned rules make of the evidence, in tables of
  its own: each transaction's columns and legs, revisions' changed paths,
  securities, each file's rows, transactions and lots, coverage,
  completeness, entries with their categories, pairs, matches, counting and
  flags, each snapshot's balances, positions and market date.

What one piece of evidence gives by itself is derived when it arrives. What
relates the evidence of an account (which rows are one transaction, what is
covered, what is matched and counted) is derived again from scratch for each
account a write touched, at the end of that write; so are the securities and
the journal pairs across accounts when they may have changed. A rebuild
(`schwabtx store rebuild`) derives everything from the evidence alone, which
gives the same as those derivations: a property test runs random sequences
of imports, decisions and set-asides and checks that the derived data after
each sequence is what a rebuild derives.

So an answer to one of the [open questions](ROADMAP.md#open-questions) is a
new version of the rules and a rebuild, never a loss: the raw JSON, the
reads and the files are all still there.

**Revisions.** Schwab's transactions change: a status, a new key. The store
compares a re-read row with what it holds in a cut form: the row's JSON with
each instrument cut to its asset type and instrument ID (an instrument is
reference data as of the request: its `closingPrice` moves, and a delisted
equity comes back under its CUSIP), keys sorted, and numbers compared by
the value they denote (`0` and `0.0` are one value). A row whose cut form
differs is a new revision, with the key paths that changed; one that only
moves back and forth makes a run of revisions, each keeping its first raw
JSON. A later version of the cut form may only merge runs, never split them,
since a run keeps only its first raw JSON.

**Gone.** A transaction that a complete read did not return is gone: a read
of every type and no symbol, answered with fewer than 3000 rows, made after
the last read that returned it, whose window holds both its time and its
trade date with a second to spare on each side (the window's end taken as
no later than when the request was sent). A gone transaction is kept,
flagged `gone` and not counted unless you say; one that a later read
returns again counts again by itself. What each complete read did not return
is kept as evidence, so a narrower rule, once the probes settle how Schwab
bounds a window, is a rebuild. A transaction whose time changes in a later
revision keeps the absences recorded under its old time; the next complete
read records them under the new one.

## Units and times

- **Money** is integer cents (`*_cents` in the views) and **quantities**
  integer millionths (`*_micros`): a transaction's net amount and each leg's
  cost, a cash leg's amount, a security leg's quantity, positions'
  quantities, the liquidation values and cash of a snapshot, and every money
  and quantity column of a file. A file's numbers are read exactly from their
  text. Schwab's are doubles, converted when exact: a double whose value
  times 100 (or a million) is a whole number below 2^51.
- A value within a ten-thousandth of a step of that grid, binary noise from
  Schwab's own arithmetic such as `0.30000000000000004` or
  `-236.999999999999`, is stored rounded and flagged `rounded` (info), with
  the field and the literal.
- Anything else, such as `81.29223999999999` in cents, is left empty and
  flagged `inexact`, with the field and the literal; the raw JSON keeps it.
  `status -review` lists counted entries whose amount is empty.
- Prices, positions' averages, profit and loss, market values and strikes
  stay floating point (`REAL`): they carry fractions of a cent.
- **Signs** are Schwab's: cash into the account is positive, a quantity
  bought is positive. A History export writes trades' quantities unsigned;
  the store signs them by the action.
- **Instants** (`*_at`, `time`, `fetched_at`) are UTC, written
  `2026-11-03T02:05:00.000Z` in the store and `2026-11-03T02:05:00Z` in an
  export when the milliseconds are 0. **Days** (`day`, `*_date`, `*_day`)
  are New York calendar dates, `2026-11-02`. An API transaction's day is the
  New York date of its trade date; a file transaction's is its "as of" date
  when the row has one, else its posted date.

## Counting each transaction once

Several sources can hold one transaction: the API's rows, a History export,
its CSV or JSON twin, a later export that overlaps it, a `-json` file. The
store counts each transaction once, by three rules.

**Within History files, the most that one file holds.** Rows of one account
with the same posted date, as-of date, action, fees and amount are one
group. A file's rows of a group are each a transaction, so two identical
trades in one file stay two. Across files, the group holds as many
transactions as the most rows of it that any one file holds; each
transaction takes one row from each file that has it, the best fitting by
symbol, quantity, price and description. So a re-import, an overlapping
export or a JSON and CSV of one export add nothing, and a later export that
restates a ticker or, after a split, a quantity adds nothing either: it
joins the transaction it restates, flagged `restated` (or
`restated_quantity`). The count is raised only where rows are known to be of
different securities: different Schwab ids that existed at once, different
option contracts, different CUSIPs, or your `-differ`. Two tickers that
nothing in the store resolves are counted once and flagged `symbol_unsure`,
with the command that splits them if they are two securities; a count raised
because securities differ is flagged `split_by_security`, with the command
that joins them back.

**Where the API covers, it is the record.** A file transaction that is an
API transaction (by family, day, amount and symbol, or by your `-link`) is
linked to it, and only the API's record counts. One that several API
transactions could be is uncertain, flagged `uncertain_match`, and not
counted until you say which. One inside the API's coverage that no API
transaction is, is held out (`held_out`): not counted until you say, so that
a miss of the matcher can never count one transaction twice. Outside the
API's coverage, a file transaction counts: it is history the API does not
serve. One exception: a row of TD Ameritrade's history (its description
starts `TDA TRAN`) inside the coverage that matches nothing counts, flagged
`tda_history`, since the API probably does not serve that history.

**Your decisions come last.** `edit C… -link T…` links, `-link none` counts
from the file, `-reject T…` keeps a pair from forming, `-count yes|no`
overrides the rest, and `edit -action LABEL -policy count` counts every
held-out row of an action, such as Bank Interest, that the API turns out not
to show. `-link none`, and `-count yes`, also say that the row is none of the
API rows the store holds then: one that may be it and comes later, as a row
the API serves late does, flags the file row `late_api_row`, and both count
until you say which it is.

An entry's `counted_why` says which rule decided:

| `counted_why` | Counted | Why |
| --- | --- | --- |
| `api` | yes | an API transaction |
| `gone` | no | a complete read left it out |
| `invalid` | no | Schwab's status says INVALID |
| `linked` | no | a file transaction linked to API transactions, which count in its place |
| `uncertain` | no | several API transactions could be it |
| `held_out` | no | inside the API's coverage, and no API transaction is it |
| `tda` | yes | of TD Ameritrade's history, inside the coverage, unmatched |
| `policy` | yes | inside the API's coverage, unmatched, of an action that your `edit -action LABEL -policy count` counts |
| `file` | yes | outside the API's coverage: history the API does not serve |
| `user` | as you said | your `-count`, or your `-link none`, which counts it from the file |

Before the sync, the API's coverage is the `-json` files' `api_file` days. On
their end days, and outside them, a row that the matcher misses counts beside
the API row it missed; the sync's coverage will close that gap.

`store check` verifies that no counted file transaction is in a match and
that every match has both sides in one account.

### Coverage

The `coverages` view, `status` and every export's summary say which days
each source covers, per account:

| Source | Days |
| --- | --- |
| `api` | the days that complete reads of the API covered, from the account's oldest API row on (an empty window does not show that history has ended) |
| `api_file` | the days strictly inside the span of a `-json` file's rows of the account |
| `file` | the coverage of History files established complete |
| `file_unknown` | the coverage of History files whose completeness nothing established |
| `file_filtered` | the coverage of History files filtered by type or symbol |
| `realized` | the ranges of Realized Gain/Loss files |
| `snapshot` | the first to the last market date of the account's snapshots |

Only `api` and `file` are days whose history is whole.

A History file's coverage is its range, clipped by what its warnings show:
the range it states, else what you gave with `-from` and `-to`, else its
rows' oldest to newest date (`coverage_from_rows`); widened by rows outside
it (`rows_outside_coverage`). Then: an empty file covers nothing (`empty`),
since an export over a limit is reported to come back empty, until you say
it is complete (`import -all-types`, or `edit F… -completeness complete`); a
file at a row cap, or whose oldest row is long after its start (`at_cap`,
`late_start`, `two_years`), starts the day after its oldest row, since rows
come newest first and a cut loses the oldest; and a range that ends on the
day of the export ends the day before, which was not over. Each clipping is
in the `coverage_clipped` flag's detail.

### Completeness

A filtered export looks like any other: nothing in it records the filter. So
a file's completeness is established, never assumed:

1. Your word: `-all-types` or `-filtered` at import, or `edit F…
   -completeness complete|filtered`.
2. Else, if the file lacks rows that another source of the account holds in
   its dates, and the lack has a filter's shape (it holds no row of that
   family at all, or every row it holds is of one other symbol), it is
   `filtered`, with `lacks_rows` saying what it lacks.
3. Else, if every one of more than 20 rows over more than 60 days is of one
   family or one symbol, it stays `unknown`, flagged `looks_filtered`.
4. Else, if its dates share days with the API's coverage, or with a file
   already established complete, and it lacks nothing that source holds on
   those days, it is `complete`, by `api` or by `file`. A `-json` file can
   show a file filtered but never complete, since it may have been filtered
   by `-types` the same way.
5. Else `unknown` (`completeness_unknown`), with the command that says it is
   complete.

A file that lacks one row while holding the rows of its family around it
looks like a correction, not a filter: it stays complete, and the
transaction is flagged `missing_from_later` (or `counts_differ`). In the
walk-through, the JSON was made complete by your word, and its CSV twin then
by agreeing with it (`complete_by` `file`).

Completeness changes flags and coverage, never a count.

### Settling what the store flags

`status -review` lists everything of severity `attention`, grouped, each
with the command that settles it where an edit does (a file's missing dates
need another export), and `-all` adds the `info` flags; neither lists those
of a file that you set aside (`import -forget F…`). The usual ones:

| Flag | What to do |
| --- | --- |
| `uncertain_match` | `edit C… -link T…` the one it is, or `-link none` |
| `held_out` | `edit C… -link T…` if an API row is it, else `-link none`; or `edit -action LABEL -policy count` for every such row of an action |
| `linked_api_uncounted` | the API row it is linked to does not count; `edit C… -link none` counts it from the file |
| `late_api_row` | `edit C… -link T…` if the API row that came is it (`-count auto`, if you gave `-count yes`), else `edit C… -reject T…`, one edit for each it names; only an API row first seen after your decision is flagged, since one the store held then is one you said it is not |
| `symbol_unsure` | nothing if one security changed its ticker; else `edit K:… -differ K:…` |
| `split_by_security` | nothing if they are different securities; else `edit K:… -same K:…` |
| `near_duplicate` | `edit C… -count no` on the one Schwab corrected |
| `missing_from_later`, `counts_differ` | `edit C… -count no` if the later export is right |
| `gone` | nothing if it was cancelled; `edit T… -count yes` if it stands |
| `absent_earlier` | nothing if it came late; `edit T… -count no` if it was cancelled |
| `awaits_probe`, `unknown_type`, `unknown_action`, `zero_amount` | `edit REF -category C` |
| `unpaired_journal`, `ambiguous_journal` | `edit REF -pair REF2`, or `-category` |
| `completeness_unknown`, `looks_filtered`, `lacks_rows` | `edit F… -completeness complete` or `filtered` |
| `stale_decision` | decide again (the same command), or withdraw it with `auto` |
| `empty` | if its dates had activity, export them again as shorter ranges and import those, then `import -forget F…`; if they had none, `edit F… -completeness complete`, which `-all-types` at the import does not replace, or for a Realized export `import -forget F…`. Nothing settles that of a `-json` file |
| `at_cap`, `late_start`, `two_years` | export the missing dates again, as a shorter range; a late start of a file filtered by type or symbol is no gap: `edit F… -completeness filtered`, and it waits no more |
| snapshot gaps | none: a missed session cannot be taken later; keep the scheduled snapshot running |

## Your decisions

Your decisions are a log that is never changed: a new decision on the same
thing replaces the old one for the derivation, and `auto` withdraws it, but
both stay in the log. Each names what it is about by a subject that does not
depend on the derivation: an API transaction by its account and activity ID
(`a:1:73508261941`), a file transaction by a row of a file
(`c:<sha256>:<row>`), a file by its SHA-256 (`f:<sha256>`), a key
(`k:i:1973757747`; the day from which its security was worth nothing
`worthless:k:i:1973757747`, which comes before the key's subject, since a
key may hold colons and so end as another key's subject would), an account
(`acct:1`; its start and end `acct:1:start` and `acct:1:end`) or an action
(`action:bank interest`). Every decision takes `-note`.

| Kind | Subject | Values | What it does | `schwabtx edit` |
| --- | --- | --- | --- | --- |
| `category` | an entry | a category, `auto` | books the entry in that category, after every rule and pair | `REF -category C` |
| `count` | an entry | `yes`, `no`, `auto` | counts it or not, whatever the rules say | `REF -count yes\|no` |
| `pair` | an entry | another entry, `none`, `auto` | pairs it with another as a journal, sweep or reversal, or forbids a pair | `REF -pair REF2\|none` |
| `entry_security` | an entry | a key, `auto` | its security, in place of what its symbol gave | `REF -security K:…` |
| `match` | a file transaction | API transactions, `none`, `auto` | links it to those API transactions, or says no API row is it | `C… -link T…[,T…]\|none` |
| `reject` | a file transaction | an API transaction, `auto` | keeps that link from forming | `C… -reject T…` |
| `action` | an action | `count`, `hold`, `auto` | whether held-out rows of that action count | `-action LABEL -policy count\|hold` |
| `security` | a key; the day from which its security was worth nothing (`worthless:k:…`) | `same` or `differ` another key, `auto`; a day, `auto` | that two keys are one security, or two; the day from which the key's security was worth nothing, as a delisted one that Schwab values at 0, which a valuation of every account's days takes, the security's whatever key of it is decided, and the derivation does not read | `K:… -same K:…`, `-differ K:…`, `-auto`; `K:… -worthless DATE` |
| `account` | an account; its start (`acct:1:start`) and its end (`acct:1:end`) | its kind, `auto`; a day, `auto` | the account's kind (taxable, ira, roth, ...); the day it started, before which it held nothing, and the day, after its start, that it emptied, from which every day is worth 0, which a valuation of its days, `schwabtx income` and `gains` take and the derivation does not read | `A… -kind TEXT`, `-start DATE`, `-end DATE` |
| `completeness` | a file | `complete`, `filtered`, `auto` | the file's completeness; `filtered` on a `-json` file withdraws its `api_file` coverage; refused for a Realized export, of which it is not said | `F… -completeness complete\|filtered` |
| `file_account` | a file | an account, `auto` | the account the file is for, in place of the one at import; both accounts are derived again | `F… -account ACCOUNT` |
| `file_range` | a file | a range, `auto` | the dates the file covers, for a file that states none (refused for one that states its own) | `F… -from DATE -to DATE`, `F… -range auto` |
| `forget` | a file | `yes`, `no` | sets the file aside, or brings it back | `schwabtx import -forget F… [-undo]` |

**A category you set is applied last**, after every rule and automatic pair,
and nothing after it changes it (`category_rule` `user`). A journal you
booked as a deposit (to a spouse's account, say) stays a deposit and takes
no part in automatic pairing.

**A decision follows its transaction.** A decision on a file transaction
names one of its rows, and applies to whatever transaction holds that row
now, whichever file opened it. When that row's file is set aside, the
decision applies to the transaction that holds the row's twins in other
files; only when no other file has the transaction does it wait, never
applied elsewhere, until the file comes back. `import -forget` says how many
wait.

**Stale decisions.** A decision on an entry records what it was made
against. When what the rules read of the transaction changes (its type,
status, wording, amount, the signs and kinds of its legs; for a file
transaction its action, quantity and amount), the decision still applies,
and the entry is flagged `stale_decision`. A key that Schwab adds to every
row, a moved `closingPrice` or a later export's restated ticker stales
nothing. Deciding again confirms the decision against what is there now.

## Categories

Each entry is booked as one of: `deposit`, `withdrawal`, `transfer_in`,
`transfer_out`, `journal`, `buy`, `sell`, `dividend`, `interest`, `fee`,
`tax`, `other`. The rule that booked it is its `category_rule`: for an API
transaction by its type, description and legs (`trade.buy`,
`doi.dividend`, `journal.sweep`, `cash.in`, ...), for a file transaction by
its action's family (`file.buy`, `file.income`, `file.cash`, ...), and
`user` for yours. A trade's fees are all its cash legs, named or not; a
dividend's or withholding's security is the symbol after `~` in its
description. Sweeps between your brokerage cash and the bank are pairs
within an account, booked `other`, never deposits. A journal between two of
your accounts is paired with its counterpart and booked `journal`, which is
external to each account and internal to the whole; one without a
counterpart is booked by its sign, and flagged. A cancel (Cancel Buy, Cancel
Sell) is paired with the trade it cancels. Kinds of row that the probes have
not settled, such as RECEIVE_AND_DELIVER, are `other`, flagged
`awaits_probe`, until you set a category.

## Flags

Each flag has a code, what it can be on (`entry`, `snapshot`, `file` or
`lot`), a severity (`attention` for what needs you, `info` for the rest) and
a meaning; the `flags` view adds a detail, composed of masked text and
identifiers: the literal, the paths that changed, the files that disagree, a
command to copy. Every code:

| Code | On | Severity | Meaning |
| --- | --- | --- | --- |
| `problems` | entry, snapshot | attention | Schwab sent something the records could not read |
| `inexact` | entry, lot, snapshot | attention | a money or quantity value off the cent or millionth grid; its column is empty |
| `rounded` | entry, snapshot, lot | info | a value within a ten-thousandth of a step of the grid (binary noise), stored rounded |
| `no_activity_id` | entry | attention | Schwab sent no activity ID: the row is known by its time and content |
| `activity_id_text` | entry | info | Schwab sent the activity ID as text |
| `account_mismatch` | entry | attention | the row names another account than the one read |
| `duplicate_in_answer` | entry | info | one answer held the row twice |
| `unknown_type` | entry | attention | a transaction type outside Schwab's 15 |
| `unknown_wording` | entry | info | a description not seen in Schwab's answers before |
| `awaits_probe` | entry | attention | a kind the probes have not settled; other until you set a category |
| `unexpected_sign` | entry | attention | a deposit or withdrawal type with the other sign |
| `mixed_legs` | entry | info | a trade with legs bought and sold |
| `no_security_leg` | entry | attention | a trade without a security |
| `zero_quantity` | entry | attention | a trade whose security leg moved nothing |
| `zero_amount` | entry | attention | a cash movement or journal of 0.00: booked as other |
| `legs_mismatch` | entry | attention | the legs' cash does not add up to the net amount |
| `no_legs` | entry | attention | the row has no legs, so its cash cannot be checked |
| `status` | entry | attention | a status other than VALID; INVALID is not counted |
| `revised` | entry | info | Schwab's record changed since first seen |
| `gone` | entry | attention | a complete re-read left it out; not counted unless you say |
| `absent_earlier` | entry | attention | first met in a -json file, and a complete read made before you imported it did not return it: it came late, or it was cancelled |
| `unpaired_sweep` | entry | info | a sweep without its opposite |
| `unpaired_journal` | entry | attention | a journal without a counterpart in your other accounts; booked by sign |
| `ambiguous_journal` | entry | attention | a journal with several possible counterparts in your other accounts; booked by sign |
| `unresolved_security` | entry, lot | info | the symbol names no one security in the store near the row's date |
| `security_by_name` | entry | info | the symbol was attached to the one security that has had the name, seen within a year but not within a week of the row |
| `stale_decision` | entry, file | attention | your decision was made when what the rules read of the row was different, or the transaction it named now holds other rows |
| `category_disagrees` | entry | info | the linked file row's action suggests another category |
| `not_in_files` | entry | info | inside a complete History file's dates, with no file row |
| `unknown_action` | entry | attention | an Action not known |
| `other_action` | entry | info | an Action booked as other |
| `return_of_capital` | entry | info | a return of capital, booked as a dividend |
| `two_row_event` | entry | info | one of the two rows that a file writes for one event |
| `tda_history` | entry | info | a row from TD Ameritrade's history, which the API probably does not serve |
| `uncertain_match` | entry | attention | several API rows could be it; not counted until you say |
| `held_out` | entry | attention | no API row although the API covers its dates; not counted until you say |
| `linked_api_uncounted` | entry | attention | the API row it is linked to is gone, INVALID or not counted by you, so neither counts |
| `late_api_row` | entry | attention | you said it counts from the file, and an API row that may be it has come since: both count until you say |
| `merged_fills` | entry | info | linked to several fills of one order |
| `merged_rows` | entry | info | one of several file rows linked to one API transaction |
| `differs_from_api` | entry | info | linked, with another quantity, price, fees or day |
| `restated` | entry, lot | info | another export shows it with another symbol, description or price |
| `restated_quantity` | entry | attention | another export shows a row that moves holdings with another quantity (a split restatement?) |
| `symbol_unsure` | entry, lot | attention | rows in different exports of one day, action and amount name different symbols that nothing in the store resolves |
| `split_by_security` | entry, lot | attention | counted apart from a row of another file because their securities differ |
| `near_duplicate` | entry | attention | another transaction of the same day, action and symbol, never in the same file, differs in amount |
| `missing_from_later` | entry | attention | a later complete export of its day does not have it, though it holds the rows around it |
| `counts_differ` | entry | attention | complete exports of its day hold different numbers of it |
| `unpaired_reversal` | entry | attention | a Cancel Buy or Cancel Sell without its original |
| `reversal_signs` | entry | attention | a Cancel Buy or Cancel Sell whose Amount has the original's sign, so its cash counts twice |
| `no_account_number` | snapshot | attention | no readable account number |
| `snapshot_conflict` | snapshot | attention | two different snapshots of one account at one time |
| `in_session` | snapshot | info | taken during a session |
| `before_calendar` | snapshot | info | taken before 2000, where the calendar starts |
| `calendar_unverified` | snapshot | info | past the years the calendar was checked against NYSE's published dates |
| `empty` | file | attention | the file holds no transactions |
| `at_cap` | file | attention | the file holds as many rows as an export can, so its oldest days may be missing |
| `two_years` | file | attention | a range of more than two years whose oldest row is near its two-year limit |
| `late_start` | file | attention | the oldest row is more than a week after the range's start |
| `total_mismatch` | file | attention | the stated total is not the rows' sum |
| `lacks_rows` | file | attention | it lacks, in a filter's shape, rows that other sources of the account hold in its dates |
| `looks_filtered` | file | attention | every row is of one family or one symbol over a long span: an export filtered by type or symbol? |
| `completeness_unknown` | file | info | nothing yet shows that the file holds every type and symbol |
| `coverage_clipped` | file | info | its coverage is narrower than its stated range |
| `encoding_fallback` | file | info | the file is not UTF-8 and was read as Windows-1252 |
| `lazy_quotes` | file | info | the file's quotes were read leniently |
| `rows_after_total` | file | info | rows after the file's total, which were not read |
| `coverage_from_rows` | file | info | the file states no range, so its rows' dates give it |
| `rows_outside_coverage` | file | info | rows lie outside the stated range, which they widen |
| `undated_rows` | file | attention | rows without a date, which make no transaction |
| `unknown_actions` | file | info | rows with actions schwabtx does not know |
| `name_mismatch` | file | attention | the digits in the file's name are not those of its account |
| `columns_disagree` | lot | info | the gain or loss is not proceeds less cost basis, with or without the disallowed loss |
| `placeholder` | lot | info | a money column holds a placeholder such as -- |
| `lot_revised` | lot | info | exports show the lot in more than one version |

The flags on files are the import's warnings: `import` prints each with its
detail, as `warning: code: detail`.

## Exports

```
schwabtx export [-store PATH] [-what WHAT] [-format csv|jsonl|pp|ghostfolio] [-account ACCOUNT]
                [-from DATE] [-to DATE] [-all] [-raw] [-show-accounts] [-o FILE | -dir DIR]
                [-ghostfolio-manual SYMBOLS]
```

`-format csv`, the default, and `-format jsonl` write the store's tables, as
this section says; `-format pp` and `-format ghostfolio` write the ledger as
Portfolio Performance and Ghostfolio import it ([Portfolio Performance and
Ghostfolio](#portfolio-performance-and-ghostfolio)).

`-what` names one of these tables, a comma-separated list of them, or
`all`; a list and `all` need `-dir`:

| Name | View | What it holds | Takes `-raw` |
| --- | --- | --- | --- |
| `ledger` | `ledger` | counted entries, from the API and from files: what a calculator reads | yes |
| `entries` | `entries` | every entry, with whether it is counted and why | yes |
| `transactions` | `transactions` | Schwab's API transactions, one row each | yes |
| `legs` | `legs` | one row per leg, the API's and those made for file transactions; of counted entries unless -all |  |
| `file-transactions` | `file_transactions` | the transactions of History files, each once | yes |
| `imports` | `files` | the files imported from schwab.com and schwabtx |  |
| `snapshots` | `snapshots` | snapshots of the accounts, with the market date each stands for | yes |
| `positions` | `positions` | the positions of each snapshot |  |
| `balances` | `balances` | every balance figure of each snapshot |  |
| `lots` | `realized_lots` | closed lots from Realized Gain/Loss files, each once | yes |
| `gaps` | `snapshot_gaps` | market sessions that no snapshot of an account stands for |  |
| `flags` | `flags` | what the store flagged, with why |  |
| `coverage` | `coverages` | the days each source covers, per account |  |
| `securities` | `securities` | the securities, with their latest symbol, CUSIP and name |  |
| `prices` | `prices` | each symbol's daily candles, as its latest answered read that kept candles served them |  |
| `price-reads` | `price_reads` | the reads of daily price history, and what came of each |  |

With `-all`, `ledger` is `entries`, and `legs` holds the legs of every
entry, counted or not.

- **Columns** are the view's, in its order (see [The views](#the-views)). A
  `*_cents` column is written as dollars with two places and named without
  the suffix (`amount_cents` is `amount`, `-605.46`), a `*_micros` column as
  a decimal without trailing zeros (`quantity_micros` is `quantity`,
  `0.0378`, `3`), both formatted from the store's integers, so exactly.
  Other numbers are written as briefly as they read back
  (`71.42857`), dates as they are, and instants in UTC in RFC 3339, with
  milliseconds only when there are any. An empty value is an empty CSV cell
  and JSON `null`.
- **CSV** is UTF-8 without a byte order mark, with a header row, quoted as
  RFC 4180 says, lines ending in LF. **JSON Lines** (`-format jsonl`) is one
  object per row, its keys the CSV header, amounts as JSON numbers written
  from the decimal text.
- **Order.** The ledger and entries by day, time, account and ref;
  transactions by time and activity ID; legs by day, ref and leg; file
  transactions by posted date and ref; imports by when they were imported;
  snapshots, positions and balances by when they were taken, account and
  snapshot; lots by closed date and ref; prices by symbol and day; price
  reads by when they were answered and ref. An export of a store that has
  not changed is the same bytes.
- **Filters.** `-account` keeps one account's rows; `-from` and `-to` keep
  rows whose day (a transaction's trade day, a file transaction's day, a
  snapshot's market date, a lot's closed date, a candle's day) falls
  inside, and coverage and price reads whose days meet them. Imports, flags
  and securities have no day, and securities, prices and price reads no
  account.
- **`-raw`** adds a column `raw`, and for API rows `first_raw`: Schwab's
  JSON as it sent it, a History JSON element or a CSV row as the file had
  it, a snapshot element as the snapshot file held it; inserted as it is in
  JSON Lines, never re-encoded, and as text in CSV. **`-show-accounts`** adds
  `account_number`. Both hold full account numbers, and `export` then says
  so on stderr (`warning: this export holds full account numbers`).
  Without them no exported cell holds one, but for a file's symbol, which
  is kept as the file writes it (see [Privacy](#privacy)).
- **Where.** stdout by default. `-o FILE`, and each file of `-dir DIR` (made
  readable only by you), is written to a temporary file beside it, readable
  only by you, synced, and then renamed over it, so an export that fails
  leaves no half file and never one that others can read. `-dir` also writes
  `manifest.json`: when, the store's versions, the filters, each table's file
  and rows, the units, and each account's coverage by source.
- **The summary** on stderr gives the rows written and each account's
  coverage by source, and says what an export of counted rows (the ledger
  and the legs, without `-all`) leaves out: file transactions that wait for
  you to resolve them.
- **One read.** An export reads every table it writes in one read
  transaction, so they agree with one another, into memory, and only then
  writes them, so that a slow reader of its output (`| less`) keeps no
  transaction open.

### Portfolio Performance and Ghostfolio

`-format pp` writes the ledger as [Portfolio
Performance](https://www.portfolio-performance.info)'s CSV import reads it,
and `-format ghostfolio` as [Ghostfolio](https://ghostfol.io)'s JSON import
reads it. Both map the ledger's counted rows, the rows of `-what ledger`, by
the same rules, and take `-account`, `-from` and `-to` as the ledger does.
What does not apply is refused, and nothing is written; `-format pp` without
`-dir`, and `-ghostfolio-manual` without `-format ghostfolio`, before the
store is opened:

```
$ schwabtx export -format pp
error: -format pp writes 5 files; give -dir
$ schwabtx export -format pp -dir pp -what transactions
error: -format pp maps the ledger; -what transactions does not apply
$ schwabtx export -format ghostfolio -all
error: -format ghostfolio maps the ledger's counted rows; -all does not apply
$ schwabtx export -format ghostfolio -show-accounts
error: -format ghostfolio writes no account numbers; -raw and -show-accounts do not apply
$ schwabtx export -ghostfolio-manual XYZ
error: -ghostfolio-manual is for -format ghostfolio
```

- **Files.** `-format pp` writes five files into `-dir DIR`:
  `pp-account-transactions.csv`, Portfolio Performance's Account
  Transactions, which holds every move of cash, trades included;
  `pp-portfolio-transactions.csv`, its Portfolio Transactions, which holds
  the shares moved without cash, and only its header when there are none;
  `pp-account-transactions.json` and `pp-portfolio-transactions.json`, an
  import template ("CSV configuration") for each, labelled `schwabtx v1:
  account transactions` and `schwabtx v1: portfolio transactions`; and
  `pp-setup.txt`, which names the accounts to make, gives the steps of the
  import, the notes, and lists the rows left out or written without a value.
  `-format ghostfolio` writes `ghostfolio.json` to stdout, to `-o FILE`, or
  into `-dir DIR` with `ghostfolio-skipped.txt` beside it, which gives the
  steps of the import, the accounts, the Yahoo tickers the file holds and the
  notes, and lists the rows left out or written at a price of 0. Each file is
  written as the other exports' are, readable only by you; neither format
  writes `manifest.json`. An export of a store that has not changed is the
  same bytes.
- **The summary** on stderr names the files written (`ghostfolio.json`
  alone without `-dir`, whatever `-o` names it), gives each account's
  coverage by source and the file transactions that wait for you, as for the
  ledger, then counts the rows left out by their reason, and the rows written
  without a value, and names the file that lists them:

  ```
  left out 2 rows (listed in pp/pp-setup.txt): 1 corporate_action, 1 other
  wrote 1 row of shares moved without cash at a value of 0, which the store does not know (listed in pp/pp-setup.txt)
  ```

  Without `-dir` it lists the rows themselves, each on a line indented by
  two spaces. Then come the notes, each after `note: `. A listed row is its
  day, account, ref and category, and its kind, symbol, amount and quantity
  when it has them, two spaces apart, then its reason and what you can do:

  ```
  2026-09-09  Schwab ...398  Cbe0aaf75.1  other  Misc Cash Entry  amount 1.00: other: booked other: set its category with schwabtx edit, or book it by hand
  ```

**Importing into Portfolio Performance.** `pp-setup.txt` gives these steps,
read against Portfolio Performance 0.90:

1. Open or make a Portfolio Performance file, in USD or another base
   currency.
2. Make the accounts that `pp-setup.txt` names, with exactly those names:
   for each account, a deposit account in USD, `Schwab ...135 Cash`, then a
   securities account, `Schwab ...135`, with that deposit account as its
   reference account. A row whose account Portfolio Performance does not
   find goes, without a word, to the account its import page shows.
3. Once, add the templates: File > Import > CSV files, choose
   `pp-account-transactions.csv`, then the gear button > Import
   configuration..., once for each `.json` file. They then sit in File >
   Import > Templates. Portfolio Performance keeps them only once it has
   been closed normally: close it, and open it again.
4. Import `pp-account-transactions.csv` with File > Import > Templates >
   "schwabtx v1: account transactions", then
   `pp-portfolio-transactions.csv` with "schwabtx v1: portfolio
   transactions". The templates give the columns by position, dates as
   `yyyy-MM-dd`, numbers as `0,000.00` and the types' names, so Portfolio
   Performance reads the files alike in every language and locale. The
   portfolio file's types (Shares In, Shares Out, Shares Transfer) are known
   only to its template: imported without it, or as account transactions,
   the file fails rather than book shares as cash. If the import page shows
   another type than the template's, or a Value other than the file's,
   cancel.
5. On the review page, leave "Convert buy/sell transactions into
   deliveries" unticked and "Import notes" ticked, leave unticked the rows
   marked "Transaction does already exist", and check the account columns
   before Finish. When Portfolio Performance then offers quote providers
   for the new securities, choose "Do not change configuration": a provider
   it picks may change a ticker, and the next import would then make the
   security again. Until both files are in, it may warn that an account
   holds fewer shares than it sells.
6. Book by hand, or with Portfolio Performance's own tools, the rows that
   `pp-setup.txt` lists.

**Importing into Ghostfolio.** `ghostfolio-skipped.txt` gives these steps:

1. Open Portfolio > Activities > Import and choose `ghostfolio.json`. Its
   first step checks the file without importing it; the import then makes
   the accounts, with their cash, and the custom asset profiles.
2. Ghostfolio asks Yahoo for each ticker the file holds, which
   `ghostfolio-skipped.txt` lists, and refuses the whole file if Yahoo does
   not know one, saying `activities.N.symbol ("X") cannot be resolved`.
   Export again with `-ghostfolio-manual X`, or `-ghostfolio-manual all`, to
   give it a custom profile instead.
3. Add by hand the rows that `ghostfolio-skipped.txt` lists.

**Accounts** are named by their masked number, never by their nicknames,
which you can change at Schwab and which would then name an account
otherwise from one export to the next: `Schwab ...135`, and `Schwab ...135
(A4)` when an account of a lower ref, such as A1, ends in the same three
digits. The account of the lowest ref keeps the bare name, and refs only
grow, so an account that the store learns later never renames one it knew
before. The names are made over every account of the store, so an account
has the same name in every export, whatever `-account`, `-from` and `-to`
select.

- In Portfolio Performance an account is a securities account, `Schwab
  ...135`, and a deposit account, `Schwab ...135 Cash`. Every row names its
  accounts: a row of the account file its deposit account in Cash Account,
  and a trade its securities account too; a row of the portfolio file its
  securities account. A transfer names the other account in Offset Account
  (cash) or Offset securities account (shares). `pp-setup.txt` names the
  accounts that the export's rows are of, and the account that `-account`
  names.
- In Ghostfolio an account is `Schwab ...135 (schwabtx)`, so that it is not
  taken for one you made; its id is a UUID (version 5) made from its ref and
  masked number, the same in every export, and its comment is `schwabtx A1
  ...135`. `ghostfolio.json` holds the accounts that the export's rows are
  of, the account that `-account` names, and the accounts whose snapshots
  give their cash in the export's days.

A nickname is shown beside the name, in `pp-setup.txt` and
`ghostfolio-skipped.txt` as `(at Schwab: Joint)` and in a Ghostfolio
account's comment as `, at Schwab Joint`, each run of spaces and control
characters in it made one space; not at all when it holds 8 digits or
more once its other characters are taken out, since they could be an
account number that masking missed, written `2947.0135`. No file holds a
full account number.

**Securities.** A row's security is the store's ([`securities`](#securities)),
by its latest symbol, CUSIP and name, else the row's symbol:

| Security | Portfolio Performance | Ghostfolio |
| --- | --- | --- |
| A stock, an ETF or a fund (asset type `EQUITY`, `COLLECTIVE_INVESTMENT`, `MUTUAL_FUND`, `ETF`, or none, as in a History file) whose symbol is a plain ticker: a letter, up to five letters or digits, and a class of up to three letters after `.` or `/` | Ticker Symbol, as Yahoo writes it, a class after a dash: `BRK-B` for `BRK/B` and `BRK.B`, since Portfolio Performance cuts a ticker at its first dot | the same ticker, data source `YAHOO`; a custom profile when the store's last move of its shares, of any day and account, is their removal by a corporate action (a cash merger's, or a reverse split's old shares), since Yahoo may no longer know it, so that every export of the store gives it the same profile; or when `-ghostfolio-manual` names it |
| An option, by its OCC symbol, a History file's symbol, or the store's contract | Ticker Symbol: its OCC symbol without padding, `XYZ260918C00050000` | a custom profile, asset class `EQUITY` |
| An option on a future | WKN: its symbol as Schwab writes it, `/ESH25_P5050:XCME`, since Portfolio Performance would cut a ticker at the dot of a strike such as `110.5` | a custom profile |
| A bond (asset type `FIXED_INCOME`, or a History file's symbol that is a CUSIP with its check digit right), or another security known only by its CUSIP | WKN: its CUSIP | a custom profile with its CUSIP; a bond's of asset class `FIXED_INCOME`, sub-class `BOND` |
| Anything else | WKN: its symbol | a custom profile |

- **Portfolio Performance** leaves ISIN empty: a CUSIP is no ISIN, and
  Portfolio Performance takes WKN as it is written, so a later import finds
  the security by it, which a note says. Security Name is one name for each
  security, on every row, so that whichever row makes the security in
  Portfolio Performance names it: its name in the store, the same in every
  export; else the description of a History file's row of a trade, a
  journal, a transfer or booked `other` that names it; else its OCC symbol
  or symbol.
- **Ghostfolio**'s custom profile (data source `MANUAL`) has as its symbol a
  UUID (version 5) made from the security, the same in every export, and as
  its name its OCC symbol, CUSIP or symbol and ` (schwabtx)`. A stock gets
  one in place of Yahoo's as the table says, and when `-ghostfolio-manual`
  names it: symbols, comma-separated and in any case, each a symbol or a
  Yahoo ticker, or `all` for every stock. Interest, fees and taxes are
  written on three custom profiles of their own, `Interest (schwabtx)`,
  `Fees (schwabtx)` and `Taxes (schwabtx)`, without an asset class.
  Ghostfolio values a custom profile at its last trade's price, which a note
  says.
- **Units.** A row's shares are its quantity; an option's, its contracts
  times its multiplier, which is 100, with a note, when the store does not
  know it. A bond's are its face value, so a price you give it in Portfolio
  Performance is per 1 of face, its percent price over 100, which a note
  says. A future is listed, since neither tool holds its position; so is an
  option on a future whose multiplier the store does not know.

**Rows.** Each row is mapped by what it moves and by its signs, then by its
category:

| Ledger row | Portfolio Performance | Ghostfolio |
| --- | --- | --- |
| Cash in: a `deposit`, `withdrawal`, `journal`, `transfer_in` or `transfer_out` without shares, its amount above 0 | Deposit | nothing: an account's cash is its balances |
| Cash out: the same, its amount below 0 | Withdrawal | nothing |
| Cash between two of your accounts: a pair of journals, both in the export, of opposite amounts and no shares | one Transfer (Outbound), from the account that pays, Offset Account the other | nothing |
| A trade: shares in for cash out, or out for cash in, of a `buy` or `sell`, or of a `transfer_in`, `transfer_out`, `journal`, `deposit` or `withdrawal` | Buy or Sell: Value the cash paid or received, after fees; Fees; Shares | BUY or SELL: quantity; unit price, its gross (its cash before fees) over the quantity; fee |
| A spread: a `buy` or `sell` without a quantity, of two or more legs of securities | a Buy or Sell of each leg | a BUY or SELL of each leg |
| A `buy` or `sell` of shares for 0.00 | Shares In or Shares Out, of value 0 | BUY or SELL at 0 |
| Shares in or out without cash: a `transfer_in`, `transfer_out`, `journal`, `deposit` or `withdrawal` | Shares In or Shares Out, valued at the row's price | BUY or SELL at the row's price, fee 0 |
| Shares between two of your accounts: a pair of journals, both in the export, of opposite quantities of one security and no cash | one Shares Transfer, from the account they leave, Offset securities account the other, valued at either row's price | a SELL from the account they leave and a BUY into the other, at either row's price |
| A `dividend`, summed with the others of its account, day and security | Dividend | DIVIDEND: quantity 1, unit price the amount, fee 0 |
| An `interest` of a bond, its amount above 0 | Dividend of the bond | DIVIDEND of the bond |
| Any other `interest` above 0 | Interest | INTEREST on `Interest (schwabtx)`: quantity 1, unit price the amount |
| An `interest` below 0, such as margin interest | Interest Charge | FEE on `Fees (schwabtx)` |
| A `fee` below 0 | Fees, with the security it names | FEE on `Fees (schwabtx)`: quantity 0, unit price 0, fee the amount |
| A `fee` above 0, a refund | Fees Refund, with the security it names | listed, as `refund` |
| A `tax` below 0 | Taxes, with the security it names | FEE on `Taxes (schwabtx)` |
| A `tax` above 0, a refund | Tax Refund, with the security it names | listed, as `refund` |
| A History file's Cash Merger or Full Redemption Adj, with the row of its account, day and symbol that takes the shares out | one Sell: the shares of the one, for the cash of the other | one SELL |
| A History file's end of an option (Expired, Assigned, Exercised, Exchange or Exercise), without cash | Shares Out at 0, or Shares In for a written option | SELL at 0, or BUY |

- **Signs, not names.** A row that moves shares and cash is a trade when
  they move opposite ways, whatever its category: a `transfer_in` that pays
  cash for shares is a Buy. A row whose shares and cash move the same way is
  listed, and so is a `dividend`, `interest`, `fee` or `tax` that moves
  shares.
- **Fees.** A trade's fees are its Fees in Portfolio Performance, and its
  fee in Ghostfolio, whose unit price leaves them out. A credit of fees,
  below 0, is left in the price, and the row's note says so. A row of cash
  with fees of its own, such as a wire's, is written at its gross, and its
  fees as Fees, or a FEE, of their own.
- **Spreads.** Each leg is written at its cost, and the trade's fees on one
  leg, the buy of the largest cost, else the sale of the largest, so that
  the legs' cash adds up to the trade's. Each leg is named by the trade's
  ref and its number, `REF leg 2`.
- **Bonds.** A bond's shares moved without cash are valued at its price over
  100, a percent of face. The interest accrued since a bond's last coupon,
  which the cash of its trade holds, is a row of its own: what the trade's
  gross is over face times price over 100, when the store knows the
  security is a bond, the row has a price, and the difference is above 0 and
  below a tenth of face times price over 100. It is an Interest Charge, or a
  FEE, on a buy, and Interest, or INTEREST, on a sale.
- **Dividends** of one account, day and security, such as a dividend and its
  adjustment, are written once, as their sum, and the note names them. A sum
  of 0 is nothing; a negative sum, a dividend taken back, is listed. A
  return of capital is written as a dividend, as income, since neither tool
  takes an activity that lowers a holding's cost; a note says so.
- **Pairs.** A pair is honoured only when it nets as the store's rules make
  it: a sweep and its opposite in one account, of opposite amounts and no
  shares; a cancel and the trade it cancels in one account, of opposite
  amounts and quantities; two journals of opposite amounts and no shares, or
  of opposite quantities of one security and no cash. A sweep pair, a cancel
  pair and two journals of one account move nothing in or out of it, and are
  left out; `pp-setup.txt` counts them. Any other pair, such as one your
  decision made of rows that do not net, or one whose other row is outside
  the export's days or account, is mapped row by row: two journals that
  `-from`, `-to` or `-account` cut apart are cash or shares out of one
  account and into the other, which add up to the transfer. A cancel with the
  sign of the trade it cancels (flag `reversal_signs`) is listed, and so is
  the trade.
- **Rows of nothing**, without cash or shares, are left out, and
  `pp-setup.txt` counts them.
- **Option ends.** Only a History file's end of an option, without cash, is
  written. It closes the contracts that the export holds of the option in
  the account, at 0. The signs of such rows are not settled, so the row is
  written only when the export's own rows hold the contracts the other way,
  at least as many as it ends; otherwise it is listed, as when the option
  was opened before `-from`. Its premium is not carried into the trade of
  the stock, which is a row of its own.
- **Short sales.** A short sale or a written option is a plain sale, and its
  cover a buy; the tools show a negative holding between the two, which a
  note says.
- **What the export holds.** The tools learn your holdings only from the
  export's rows. A sale, a delivery or a transfer out of more than the
  export's own rows hold, but for a short sale or a written option, is
  written as it is, and a note names the account, the security and how
  much: the tool will show a short position. Export from an earlier day.

**Listed.** A row that neither format can map exactly is left out and
listed, with its reason and what you can do:

- `no_date`: Schwab sent no date for it.
- `inexact`: the store could not read its amount, its fees, or a spread
  leg's quantity or cost exactly.
- `late_api_row`: you said it counts from the file, and an API row that may
  be the same transaction has come since; settle which with `schwabtx edit`.
- `reversal_signs`: a cancel with the sign of the trade it cancels, so that
  the cash counts twice.
- `shape`: a `dividend`, `interest`, `fee` or `tax` that moves shares.
- `legs`: a row of several securities, which moves their shares in its
  legs, other than a `buy` or `sell` (a spread) or a row booked `other`;
  neither format maps it, so book it by hand.
- `sign_mismatch`: shares and cash that move the same way, or fees more
  than the cash they are taken from.
- `zero_quantity`: a `buy` or `sell` of cash that names no shares and is
  no spread.
- `legs_mismatch`: a spread whose legs' cash does not add up to its amount.
- `no_security`: the store names no security for a row that needs one, a
  spread's leg included.
- `future`: a future, a spread's leg included, whose position neither tool
  holds; its daily settlement moves cash.
- `no_multiplier`: an option on a future whose multiplier the store does not
  know.
- `negative_dividend`: dividends that sum to below 0.
- `two_row_event`: the cash of an event whose shares leave in another row,
  which the export could not pair with exactly one such row.
- `cash_in_lieu`: cash for shares that the row does not name, such as cash
  in lieu of a fraction of a share; book it with its corporate action.
- `corporate_action`: a row booked `other` of a split, a merger, a
  spin-off, a stock dividend, a name change, a conversion, a redemption, an
  exchange, a reorganization or a tender, which neither tool imports; apply
  it there by hand. A History
  file may already show quantities as after a split (flag
  `restated_quantity`).
- `option_event`: a row booked `other` of an expiration, an assignment or
  an exercise that is not a History file's end of an option without cash.
- `expired_sign`: a History file's end of an option whose contracts the
  export does not hold, or holds the other way.
- `awaits_probe`: a kind of row the probes have not settled; set its
  category with `schwabtx edit`.
- `sweep`: a sweep without its opposite, which the export cannot tell from
  cash in or out.
- `other`: any other row booked `other`; set its category with `schwabtx
  edit`, or book it by hand.
- `refund`, in Ghostfolio: a fee or a tax refunded, since Ghostfolio takes
  no negative fee.
- `needs_value`, in Ghostfolio: shares moved between two of your accounts
  without a price in the store, which Ghostfolio needs for the sale and the
  buy; both rows are listed.

Shares moved without cash that the store has no price for are written all
the same, since leaving them out would leave the holding wrong, and listed
apart, as `needs_value`: in Portfolio Performance at a value of 0, which you
set there, a transfer between your accounts included; in Ghostfolio, but for
such a transfer, at a price of 0: shares in at a cost of 0, and shares out
as a sale for nothing, which it books as a loss of their whole cost. You
edit the price there, though an activity you edited is not found again by a
later import.

**Notes** say, where it applies: that options whose multiplier the store
does not know are written as 100 units a contract; that returns of capital
are written as dividends, which in Portfolio Performance their notes say,
and in Ghostfolio the note lists by their comments; how much of which
security an account sells or moves out beyond what the export holds; that
short sales and written options are plain sales; in Portfolio Performance,
that a CUSIP is in WKN and that a bond's shares are its face value; in
Ghostfolio, that custom profiles are valued at their last trade's price,
that shares moved between your accounts are a sale and a buy, which
restarts their cost, which stocks that left the market an earlier export
may have written on their Yahoo ticker (see Re-imports below), which
accounts have no cash in the export's days, which dates of an account's
cash are left out because of a margin or short balance, that its cash comes
only from snapshots, that its balances are dated midnight UTC and its
activities about noon UTC, which a server at UTC+12 or later reads as the
next day, that a later import adds activities but not cash, that its Import
dividends would add each dividend again, and that the file is over the
10 MB that Ghostfolio takes, when it is.

**Order, dates and times.** Rows are written in the order they happened, as
far as the store knows: by day, then by account, by its name; an account's
rows of a day with a time, the API's, before those without, a History
file's, and by their time; a History file's rows of a day in the file's
order, read backwards when it lists the newest first, as Schwab's do; then
shares in before shares out, then by ref. Ghostfolio's activities are in the
same order, its accounts by ref, its custom profiles by symbol. A row's date
is its day, the trade day in New York:

- Portfolio Performance writes Date as `yyyy-MM-dd`, and Time as the row's
  time of day in New York, `HH:mm`, when it has one on its day; else Time is
  empty.
- Ghostfolio writes an activity's date as its day at noon UTC, and a row
  with a time on its day its New York time of day over 24 after noon, to
  the millisecond: 11:54:14 is `2024-04-04T12:29:45.583Z`. Ghostfolio gives
  an activity the day its server's time zone reads, and an hour about noon
  UTC is the same day from UTC−11 to UTC+11, and the next day at UTC+12 or
  later, where midnight would be the day before on a server behind UTC; a
  note says so. The time keeps one day's activities in their order, which
  Ghostfolio would otherwise draw by lot. A balance's date is its market
  date at `T00:00:00.000Z`, as Ghostfolio writes them, so a server behind
  UTC shows it a day early; a note says so.

A row's amounts are dollars with two places, without grouping, and never
negative: its type says which way they go. Shares have up to six places, and
Ghostfolio's unit prices of trades and dividends up to ten, without trailing
zeros. The currency is USD.
Portfolio Performance's ISIN and Taxes are always empty: a withholding is a
Taxes row of its own.

**Notes on rows.** Each row of Portfolio Performance has as its Note
`schwabtx`, the account's ref and the row's (`schwabtx A1 T73508261950`),
with `+` between the refs of rows written as one, a spread's leg as `REF
leg 2`, and for a transfer the other row's after ` / `; then the
row's description; what the export says of it, in brackets, such as `[the
fees of REF]`, `[the sum of REF, REF]`, `[a return of capital]`, `[a credit
of fees, in the price]` or `[the option's end (expired); its premium is not
carried into a trade of the stock]`; and its flags that need attention,
`[flags: unpaired_journal]`. Each activity of Ghostfolio has as its comment
`schwabtx`, the account's ref and its rows' refs, the same, and nothing that
a later export could write otherwise, so that Ghostfolio finds it again. For
the walk-through's dividend of BND, its withholding and its reinvestment,
`pp-account-transactions.csv` holds:

```
2024-04-04,11:54,Dividend,3.86,USD,,,,,,BND,VANGUARD TOTAL BOND MARKET ETF,Schwab ...135 Cash,,,schwabtx A1 T73508261950: Ordinary Dividend~BND
2024-04-04,11:54,Taxes,1.16,USD,,,,,,BND,VANGUARD TOTAL BOND MARKET ETF,Schwab ...135 Cash,,,schwabtx A1 T73508261954: W-8 Withholding~BND
2024-04-04,11:56,Buy,2.70,USD,0.00,,0.0378,,,BND,VANGUARD TOTAL BOND MARKET ETF,Schwab ...135 Cash,,Schwab ...135,schwabtx A1 T73508261946: Dividend Reinvest
```

and `ghostfolio.json` the three activities:

```json
{
  "accountId": "7356f0cc-13b9-5571-8ab1-b953af2dd24b",
  "comment": "schwabtx A1 T73508261950",
  "currency": "USD",
  "dataSource": "YAHOO",
  "date": "2024-04-04T12:29:45.583Z",
  "fee": 0.00,
  "quantity": 1,
  "symbol": "BND",
  "type": "DIVIDEND",
  "unitPrice": 3.86
},
{
  "accountId": "7356f0cc-13b9-5571-8ab1-b953af2dd24b",
  "comment": "schwabtx A1 T73508261954",
  "currency": "USD",
  "dataSource": "MANUAL",
  "date": "2024-04-04T12:29:45.625Z",
  "fee": 1.16,
  "quantity": 0,
  "symbol": "864c0603-a50c-5292-8578-cea571fb0156",
  "type": "FEE",
  "unitPrice": 0
},
{
  "accountId": "7356f0cc-13b9-5571-8ab1-b953af2dd24b",
  "comment": "schwabtx A1 T73508261946",
  "currency": "USD",
  "dataSource": "YAHOO",
  "date": "2024-04-04T12:29:50.291Z",
  "fee": 0.00,
  "quantity": 0.0378,
  "symbol": "BND",
  "type": "BUY",
  "unitPrice": 71.4285714286
}
```

**Cash in Ghostfolio.** Ghostfolio takes no activity for cash in or out: an
account's cash is its balances. `ghostfolio.json` gives an account's cash,
the `cash_cents` of [`snapshots`](#snapshots), at each market date of the
export's days that a snapshot of it not taken during a session stands for,
the latest of the date. A date whose snapshot holds a current
`marginBalance` or `shortBalance` other than 0 is left out, since its cash
figure leaves them out, and a note names it.

**Limits.**

- **Cash in Ghostfolio** is right only at the snapshots' dates: there is
  none before the first, and between two it is off by the trades between
  them, until the next. A snapshot every day ([`schwabtx
  snapshot`](../cmd/schwabtx/README.md#snapshots)) keeps it close.
- **Splits** and the other corporate actions are listed, for you to apply in
  each tool by hand; neither format writes them.
- **Shares without a price** are written at 0, and listed, for you to value
  in each tool, except that Ghostfolio leaves out a transfer of them between
  your accounts, and lists both rows.
- **Re-imports.** Export only the days after the last import (`-from`), and
  import each day once. Portfolio Performance marks a row as a possible
  duplicate when it already holds one of the same day, amount, shares,
  security and type, and imports it only if you tick it; it does not compare
  the rows of one file with each other. Ghostfolio skips an activity when it
  holds one with the same comment, date, type, symbol, quantity, unit price
  and fee, and an account it already holds, with its balances: a later
  import adds activities, not cash, so update the balances in Ghostfolio, or
  delete the account's activities and the account before importing it again.
  An activity you edited there, or one whose row the store has restated
  since, is not found again. A stock that leaves the market by a corporate
  action, such as a cash merger, is written on a custom profile by every
  export once the store holds its removal, but an export made before then
  wrote it on its Yahoo ticker, and those activities stay there in
  Ghostfolio. When an export writes such a stock and the store holds moves
  of its shares before the export's first day, a note names it and its first
  day: delete its activities on the Yahoo ticker in Ghostfolio, and import
  an export from that day, which writes them on the custom profile.
- **Ghostfolio takes up to 10 MB** in one file; a note says when the file is
  over, and `-from` and `-to` make it smaller.

## Cash flows

`schwabtx flows` (and `Store.Flows`) reads the external cash flows of a set
of accounts over days, from the ledger's counted rows, for the returns of
milestone 4: what came into an account from outside it, or left it.

- **Flows of an account**: rows of category `deposit`, `withdrawal`,
  `transfer_in`, `transfer_out` and `journal`, positive into the account.
  A cash row's flow is its `gross`, its amount before its own fees, which
  are part of the return. Shares moved in or out are a flow of their value
  at the row's price, or at its journal partner's, a bond's in percent of
  its face, with the cash the row moved besides them before its own fees (a
  History file row's Fees & Comm, an API row's legs of a fee type), and of
  unknown value without a price or of a quantity off the grid. An API row
  of several securities, which the ledger keeps without a quantity, moves
  the shares of each of its legs of a security, each at its leg's price or
  at its partner's for that security; its value is unknown when one of
  them has no price, or a quantity off the grid. A journal that your
  decision paired within one account, and that nets, is none; one whose
  other side `-from` or `-to` cuts off is a flow on its side inside the
  days, as the exports map it (see [Portfolio Performance and
  Ghostfolio](#portfolio-performance-and-ghostfolio)).
- **Flows of the set**: those of its accounts, less the pairs of journals
  between two of them on one day that net, of opposite cash and no shares
  or of opposite shares of one security and no cash, which cancel
  (`Internal`). A pair that your decision made of rows that do not net, or
  of shares of several securities, stays a flow at both ends, as the
  exports map it row by row. A journal whose two sides are a day apart
  stays a flow at both ends, which keeps a daily return neutral; one whose
  other account is outside the set, or whose other side is outside the
  days, is a flow of the set.
- **No flows**: trades, those the rules could not read and booked `other`
  among them, dividends, interest, fees and taxes, which are the return;
  sweeps, a History file's holdings and corporate actions, cancels.
- **Warnings**: `unvalued_shares` (shares moved without a price, or of a
  quantity off the grid), `shares_with_cash` (cash besides the row's own
  fees), `unknown_amount` (an amount off the grid), `unclassified_shares` (a
  row booked `other` that moves shares, by its quantity or a leg's: if it
  is a transfer, set its category; or a journal or transfer of shares of a
  quantity off the grid, over whose day a return is not to be trusted),
  `unclassified_cash` (cash booked `other` that nothing classifies, counted
  as return), `unexpected_sign`, `unpaired_journal` (a journal you booked
  without its other side), `late_api_row` (a file row that may count
  twice), and `not_whole`: days from the account's first row, or `-from`,
  to its last, or `-to`, that neither the API nor a complete History file
  covers. File transactions waiting for you are counted, and hold no flow.

Each flow also says the cash it moved besides its shares, before its own
fees: all of a cash row's flow, and the cash that came or went with shares,
so that a flow of shares can be valued at another price of them; `-json`
writes it as `cash`, null when the row's amount is not known. Each of its
shares says the id of its instrument, the same however a row or a position
names the security: a ticker, an option's OCC symbol or a CUSIP, as the
exports name them, which they give even a security that the store knows by
no symbol when it is a bond with a CUSIP or an option whose fields give its
contract; for any other security that the store knows by no symbol, which
the exports name by nothing, its CUSIP, or its key, such as `i:…`, when it
has no CUSIP either; `-json` writes it as `instrument`. The table does not
change.

The return math itself is `internal/returns`: the time-weighted return,
daily as Portfolio Performance's TTWROR, `(V_t + O_t) / (V_{t−1} + I_t)` with
flows in from the day's start and out from its end, bridged by Modified
Dietz over days without a value; the money-weighted return, the XIRR of the
investor's cash; and annualized rates only over a year or more, as GIPS
asks. Each day's value is [Values](#values), and `Series.Returns` gives
the math the values and these flows of a period, of an account or of the
set, but each flow of shares at the price that values the holdings on its
day, not at the row's, so that a transfer in or out is neither gain nor
loss; it refuses a period whose flows these warnings leave in doubt,
naming the edit that settles each, as [Returns over the
days](#returns-over-the-days) says. `schwabtx values` prints the gain
that it gives over the series' days, and the MCP tool
`get_value_history` gives the same; `schwabtx perf` prints the returns
themselves over a period, of each account and of the total, as
[Performance](#performance) says, and the MCP tool `get_performance`
gives the same.

## Prices

The store keeps Schwab's daily price history, for valuing each day: each
read of a symbol's daily candles (`GET /marketdata/v1/pricehistory`), and
each set of figures a candle has had. Prices are public, and they are
evidence like the rest: nothing about them is derived, and SQLite triggers
refuse to change or delete any of it. `Store.RecordPriceHistory` records a
read, and what came of it, in one write.

- **What is asked.** A ticker as Schwab writes a stock's, a fund's or an
  index's (the exports' ticker rule: `AAPL`, `BRK.B`, `BRK/B`), with a `$`
  before an index's (`$SPX`). Never a CUSIP, an option's or a future's
  symbol, or anything that masking reads as an account number: the store
  refuses to record a read of any other, and records nothing.
- **What a read keeps.** The read itself, whatever came of it: `answered`;
  `refused`, a 4xx from Schwab; or `failed`; with when it was sent and
  answered, the New York days it asked for, its window as sent, Schwab's
  status and correlation ID, and its error masked, as an API read's. Of an
  answer, the SHA-256 of its JSON, whether Schwab said it was `empty`, its
  symbol when it is not the one asked for, and its problems; its JSON
  itself only when it has problems or a key that the records do not read,
  since a long history is about a megabyte. A refused or failed read keeps
  nothing more.
- **Candles by session.** A candle is keyed by the day of its session, the
  New York date of its stamp six hours on, never by its stamp: Schwab
  stamps a settled daily candle at midnight in Chicago, and the newest one
  read on its own evening at midnight in New York. Only candles of the days
  asked for are kept, since Schwab serves a neighbouring day's too
  (`outside`), and never one of a session that had not closed when Schwab
  answered (`unclosed`); a second candle of a day in one answer is a
  problem, and not kept.
- **Each set of figures once.** A candle whose open, high, low, close,
  volume and stamp are, exactly, the latest that the store holds of its day
  writes nothing; one whose figures differ is kept beside them, with the
  read that first served it. So a refetch that serves every day the store
  holds, at the figures it holds, adds one row, its read; each of those
  days that it leaves out adds one more. A figure that Schwab sent as
  null, or not as a number, is kept as none, and so is a volume that is no
  whole number, a problem of its read.
- **Left out.** A day that the store holds figures of, inside the days a
  read asked for, whose session had closed when Schwab answered, and of
  which the answer held no candle, is recorded as left out by that read,
  and again by each later read that leaves it out. An empty answer leaves
  out every such day.
- **Provisional candles.** A candle stamped at midnight in New York, or
  read before 06:00 in New York on the day after its session, may yet
  change: by then Schwab has stamped it again at midnight in Chicago, with
  more volume. The store keeps it as it came, and what reads it takes it as
  provisional (`PriceBar.Provisional`) until a later read serves the day
  again.
- **The basis read.** Daily candles are adjusted for splits, not for
  dividends, as of the day they are read: a split divides every earlier
  price, and multiplies every earlier volume, by its ratio. So a symbol's
  candles are read from one read, its basis: its latest answered read that
  kept candles, by when Schwab answered it and then by its number. The
  `prices` view gives each day that read asked for and did not leave out,
  at the latest figures recorded up to it; older figures stay as evidence.
  A read answered before the basis but recorded after it, a refused read
  and an empty answer leave the basis where it was.
- **What changed.** `RecordPriceHistory` says how a read's closes differ
  from those of the symbol's previous answered read that kept candles, on
  the days both served (`CompareCloses`). When every common day before a
  day changed by one factor, to within 1e-5, that is a `split` when the
  factor is q/p of whole p and q up to 50, a `dividend` when it is no such
  ratio and lies between 0.9 and 1, and else a `revision` of that factor;
  any other change is a `revision`. None of it is stored: the evidence
  gives it again.

The views [`prices`](#prices-1) and [`price_reads`](#price_reads) show them,
and `export` writes them as `prices` and `price-reads`.

### Fetching prices

`schwabtx prices` asks Schwab for the daily candles of what your accounts
hold and have held, and records each answer. It is the one store command
that logs in and reaches the network. It:

1. takes the sync's lock, `history.db.sync.lock`, as the sync will, so that
   two runs never ask at once; while another process holds it, it waits up
   to two minutes and then gives up (`another process kept the sync's lock
   of the store at PATH for 2m0s; is a sync running?`);
2. works out what to ask in one read of the store (`Store.PriceWants`);
3. when anything is to be asked, logs in as `schwabtx snapshot` does, and
   for each symbol makes one request, with no transaction of the store
   open, and records what came of it, whatever it was, in a write of its
   own (`Store.RecordPriceHistory`).

A run with nothing to ask logs in to nothing.

- **What it asks for.** The tickers of the stocks, ETFs and funds that a
  position of any snapshot, a security leg of a counted row, or one of a
  file row that waits for you names, each by the id that the exports give
  it, so that the keys that `edit K:… -same` joins are one ticker; and
  those that `-symbols` names, as benchmarks (`-symbols SPY,$SPX`). A
  benchmark that `perf -benchmark` compares with, and that no position or
  row names, such as SPY when no account has held it, is read only when
  `-symbols` names it, and a run that leaves it out leaves its closes as
  they were, so name it on each run that should keep it current. Funds
  are asked too, so that the store learns whether Schwab serves them.
  Options, futures, bonds and securities known only by their CUSIP have no
  price history at Schwab, and are counted and never asked for; nor is
  anything but a ticker or a `$` index that masking leaves as it is.
- **The window.** Each request asks for every day from the start, in New
  York, of a symbol's first day to now. The first day is ten days before
  the store's earliest needed day, the least of the first days that the
  API, an `api_file` or a complete History file covers
  ([Coverage](#coverage)), the first snapshot's market date and the first
  counted row's day, and never before 2000-01-01, where the NYSE's
  calendar starts; `-from` makes it earlier, and so does the first day of
  an earlier read of the symbol that kept candles, so that a symbol's
  window never shrinks and its basis read covers every day that an earlier
  one did. A whole window each time, rather than the days since the last
  read, shows a split that Schwab applied to past prices: a long history
  is about a megabyte, and a refetch that serves every day the store
  holds, at the figures it holds, adds one row, its read, and one more for
  each of those days that it leaves out.
- **What it asks again.** A symbol is asked when `-symbols` names it, when
  no read of it has kept candles, when its window now starts before its
  basis read's, or when it may be held after its basis read: a position of
  it in an account's latest snapshot, a row of it dated after the basis
  read's last day less ten days, a split or a share event among them, or
  an account's counted rows of it that do not net to 0, or of a quantity
  that the store could not read exactly. Any other symbol has every price
  that a value can need, and is not asked (`not held since P12
  (2024-03-01)`).
- **Refusals.** A symbol whose latest read Schwab refused for the symbol,
  with a 4xx other than 401, 403 and 429, which answer for the app, the
  network and the rate of requests, or answered without a candle that the
  store kept, is asked again only when `-symbols` names it, when an
  account's latest snapshot taken since holds it, or when a row of it
  dated after that read's last day less ten days comes (`refused at P40
  (HTTP 400); asked again when a new row or snapshot names it`).
- **What it prints.** A line for each symbol asked: the days whose candles
  it kept, how many, and how many of them are new, changed or the same,
  left out, of a session still open, or provisional; a line for each way
  its closes changed since its basis read (`CompareCloses`); that Schwab
  has no price history of it; or that its read failed, and why, with
  Schwab's own words masked as free text and its correlation ID and
  reference as sent, for you to quote to Schwab. Then each symbol not
  asked, with why, and how many instruments of each kind Schwab has no
  price history of. It names symbols, refs and days, never an account
  number. `-dry-run` prints what it would ask, and why, and takes no lock,
  logs in to nothing and asks nothing; `-json` prints the same as JSON,
  with what the store made of each answer.
- **Exit status.** A refusal of a symbol, or an empty answer, is no
  failure. Two failures stop the run, saying what to do, with the error
  that stops it shown as a symbol's line shows it, Schwab's own words
  masked. A login that fails records nothing, since no request reached
  Schwab's market data.
  Schwab's 401 with a login that works, which is its answer to an app
  without the Market Data product (`add the Market Data Production product
  to it on developer.schwab.com`), is recorded, `refused`, with its status
  and correlation ID, and its line printed, before the run stops; it is no
  refusal of the symbol, and the next run asks it again. Any other
  failure, of the network, a 403 or a 5xx, or 429s that outlast the
  client's tries, is recorded, and the run goes on and exits 1 at its end;
  the next run asks for what it still needs.
- **When.** In the morning, after 06:00 New York time: a candle read on
  its session's evening is provisional until Schwab stamps it again
  overnight. [Scheduled snapshots](../cmd/schwabtx/schedule/README.md)
  proposes a run.

On a store whose account holds AAPL, the fund SWPPX, an option, a bond and
a stock known only by its CUSIP, and whose History buys XYZ, buys and sells
VBR, and moves in shares of a security named by 8 digits,
`schwabtx prices -symbols SPY,$SPX`, run on the morning after XYZ's split
reached Schwab's prices, printed (from `TestPrices`):

```
$SPX   2026-08-24 to 2026-10-07: 32 kept, 32 new
AAPL   2026-08-24 to 2026-10-07: 32 kept, 32 the same
SPY    2026-08-24 to 2026-10-07: 32 kept, 32 new
XYZ    2026-08-24 to 2026-10-07: 32 kept, 19 changed, 13 the same
       closes before 2026-09-21 by 1/2, a 2-for-1 split Schwab applied between P6 (2026-10-09) and P10 (2026-10-10)
SWPPX  not asked: refused at P2 (HTTP 400); asked again when a new row or snapshot names it
VBR    not asked: not held since P3 (2026-10-08)
not asked: 1 option, 1 bond, 1 security known only by its CUSIP, 1 security of another kind (no price history at Schwab)
```

## Values

`schwabtx values` prints what each account was worth at the end of each
calendar day, in New York, and the total of the accounts it values: its
cash and what it held, at the day's prices. It values every account of the
store, or, with `-account`, only those it names, comma-separated, each as
A and its number in the store, the last digits of its number, or its
nickname, and the total is theirs. `internal/valuation` works it
out from one read of the store (`Store.ValuationInput`) each time it runs.
Nothing of it is stored, so a new import, read of prices or decision
changes it, and so does a change of its rules, whose version `-json`
writes as `rules`. It opens the store as `flows` does, checking its
versions, never writes it, and never reaches the network: it prices a day
only by what [`schwabtx prices`](#fetching-prices) and the snapshots keep.

### What a day rests on

- **Anchors.** A snapshot anchors its account when Schwab's own figures
  prove it: each position is read whole, the positions' market values sum
  to Schwab's holding figures within a cent a position, and its liquidation
  value is on the cent grid. Its cash is its `cashBalance` when that is
  within a cent a position of its liquidation value less its positions'
  market values, and else that difference (`cash_from_liquidation`). Any
  other snapshot is refused, with why: `no_liquidation_value`,
  `positions_incomplete`, `positions_unchecked`, `position_unread`,
  `no_account_number`, `before_calendar`, or `conflict` with another
  snapshot of the account. A snapshot holds the holdings of its market
  date, the last session closed when it was fetched; one fetched after a
  session's close stands for the days from that session to the next, so
  that a Friday evening's stands for the weekend. One fetched in session
  anchors holdings and stands for no day.
- **Carriers.** A day is covered when its rows are known whole: by the
  API's coverage, a `transactions -json` file's (`api_file`, the days
  strictly inside the span of its rows of the account), or a History export
  established complete ([Coverage](#coverage)). A `transactions -json` file
  made with `-types` holds some types only, and nothing in it says so:
  until `schwabtx edit F… -completeness filtered` withdraws its `api_file`
  coverage, `values` takes its days as whole
  ([API rows](#api-rows-until-the-sync-exists)).
- **Paths.** A day's holdings come from a snapshot that stands for it
  (`at`); else along the counted rows from the snapshot after it (`back`)
  or before it (`forward`), across covered days only. A row of the API is
  placed at its time, any other at its posted date, inside a window that a
  snapshot's fetch can fall in, and then by assumption
  (`posting_assumed`). So interest posted on a Friday evening after the
  snapshot belongs to Friday, and so does a dividend posted on Monday
  morning as of Friday.
- **Stretches.** Between two consecutive anchors of an account, what the
  rows posted between their fetches do not explain is the stretch's Δ, of
  cash and of each instrument. The stretch agrees when Δ is 0, within a
  cent a position of an anchor whose cash is its liquidation value less its
  positions' market values, and within 50 millionths of a share for each
  History row of an instrument. It is crossable when every day of it is
  covered, no counted row of unknown amount or quantity was posted between
  its anchors, and its account has no counted row of unknown day. A
  crossable stretch that does not agree leaves its days to no path
  (`disagrees`), and lists the rows that may explain it, each with the
  command that settles it.
- **Your decisions.** `schwabtx edit A… -start DATE` values every day
  before DATE at exactly 0 (`account_start`), and `-end DATE` every day from
  it, once a path reaches 0 by it (`account_end`; else `end_not_empty`).
  The rows between your start and the snapshot after it are those booked
  from DATE, whenever they were posted, so that a deposit booked on DATE
  and timed the evening before counts from DATE, and so do its doubts.
  `schwabtx edit K:… -worthless DATE` prices a security at 0 from DATE, in
  every account (`worthless`).

### How a holding is priced

A holding is priced by an observation of its day, and by nothing else:

- **close**: the close of the day's last session, from the basis read of
  its daily prices (`P` and its number), times the ratio of the splits that
  the read and the account's rows place on either side of the day; a
  fund's, only once its trades and its snapshots' marks are within half a
  cent a share of its closes (`fund_unverified` until then);
- **mark**: on a day that a snapshot stands for, the snapshot's market
  value of the position over its quantity (`S` and its number), which
  prices an option, a bond, a security known by its CUSIP alone, and a
  stock of a session that its read served no candle of;
- **unit**: 1.00 a share of a money market fund that its snapshots value at
  its quantity (`S` and its number); or 0, from your worthless decision
  (`K:` and the key).

A market value of 0 is no price (`zero_mark`), no trade's price is ever
one, and a future is never priced. Every trade's price and every
snapshot's mark of an instrument with closes is checked against its close,
from 0.8 to 1.25 times it, which catches a split that the store holds no
row of.

A dividend counts on the day that its row is booked, its pay date, as the
cash that it paid: the values are on a cash basis for dividends, since the
store keeps no ex-dates. From a dividend's ex-date, on which the close
drops by it, to its pay date, a day's value is short of it, and a period
that ends between the two has a gain short of it, which the next period's
holds.

### Marks

| Mark | The day |
| --- | --- |
| `exact` | a snapshot that is an anchor stands for it, and every holding is priced; noted `unconfirmed` when nothing confirms the rows posted between the snapshot's fetch and the day's end: no carrier covers the day to its end, and no later snapshot is reached through stretches that agree |
| `rebuilt` | the rows rebuild its holdings from an anchor across covered days, with nothing in doubt on the way, and every holding is priced; noted `one_sided` when only one anchor's path reaches it, and `history_not_established` when its path crosses days that only `api_file` covers |
| `missing` | anything else: no value, written `-`, never 0, with every reason, and its known part, the cash and the holdings priced, which is shown and is never a value |

The total of a day is the sum of its accounts' values: `exact` when every
account is, `rebuilt` when none is missing, and else `missing`
(`account_missing`, naming the accounts). A day that no path reaches is
never priced, so filling what keeps a path from it may show other reasons
of the day.

Notes never change a mark. Beside `unconfirmed`, `one_sided` and
`history_not_established`, they are `posting_assumed` and
`cash_from_liquidation`, of an anchor, and `prev_session_differs`, of a
snapshot whose quantities of the session before its market date, as Schwab
sent them, are not those that the rows rebuild back from it at the end of
that session's day, within 50 millionths of a share for each History row
of an instrument on the way, which `-json` gives as `prev_session_agrees`
([open question S13](ROADMAP.md#open-questions)); `close_provisional`, a
close read before Schwab settled it overnight; `joined_by_id`, two keys of
the store that the series takes as one security by their id; `worthless`,
`account_start`, `account_end` and `cash_rounding`, of your decisions;
`dust`, a holding within History's places of 0, taken as 0;
`empty_before_history`; and `negative_cash`, of a cash account.

### Reasons and their fixes

`-gaps` groups each account's reasons by cause into issues, each with its
runs of days, how many days it keeps missing and how many it alone does,
and its fix, which names only commands that exist, or says that there is
none yet, and why: a rule that a later version of the series adds, or an
[open question](ROADMAP.md#open-questions) that the series names by its
label, as `open question S7`, which the roadmap states with what the series
does until it is settled and what would settle it. A label is no
snapshot's ref.

| Code | Its fix |
| --- | --- |
| `no_anchor` | a snapshot with current balances: `schwabtx snapshot`, then `schwabtx import` |
| `not_whole` | a History export of the days that no carrier covers, of every type and no symbol, imported with `-all-types`; or a `transactions -json` file whose rows reach back before them |
| `before_history` | an older History export; or `schwabtx edit A… -start DATE`, when the account held nothing before DATE |
| `start_contradicted`, `end_not_empty` | `schwabtx edit A… -start DATE` or `-end DATE` of another day, or `auto`, which withdraws your decision; of an end, the issues beside it |
| `before_calendar` | none: no session prices a day before 2000-01-03 |
| `future` | none: the series does not value a future, or an option on one |
| `disagrees` | the commands of the stretch's candidates, such as `schwabtx edit C… -link none`, `-count yes` or `-count no`; of a stretch from your start, `schwabtx edit A… -start auto` too |
| `unknown_row` | `schwabtx edit REF -count no`, if it moved nothing; else none yet: open question U10 |
| `waiting_row`, `linked_api_uncounted` | `schwabtx edit REF -link T…` with the API row that is it, or `-link none`, which counts it from the file; of a linked row, `schwabtx edit T… -count yes` of the API row, if that stands |
| `doubtful_row`, `tda_trade` | `schwabtx status -review -all`, then the edit of the row that the issue's text names; none yet for the shares that a TDA trade moved: open question S12 |
| `pending_row` | `schwabtx edit REF -count no`, if Schwab did not book it; else a stretch over it whose snapshots agree |
| `sweep_unpaired` | `schwabtx edit REF -pair REF2`, REF2 its opposite; else none yet: open question S7 |
| `symbol_unsure` | `schwabtx edit K:… -same K:…`, if one security changed its ticker; else `-differ` |
| `posting_assumed` | none: only a stretch from the snapshot whose snapshots agree shows when the row was posted |
| `option_end_sign` | a History export of the days of the option's opening trade; else none yet: open question S3 |
| `negative_holding`, `option_without_end`, `split_without_row`, `split_ratio_unknown` | a History export of the days, of every type and no symbol, with the row that the store lacks; of a holding below 0, `schwabtx edit K:… -same K:…` when a row moves another key of the security; else none yet, as the fix says: of an option without its end, open question S10 |
| `no_price_read`, `no_candle`, `split_not_in_prices` | `schwabtx prices -symbols SYM -from DATE`; of a split, run after the fifth session after its credit; none for a halt |
| `basis_mismatch`, `price_check_failed` | a History export with the split's row; or `schwabtx edit K:… -differ K:…`, for a ticker that two companies used |
| `unpriced`, `fund_unverified` | none for the days past; a snapshot of each day from now on prices it by its mark |
| `zero_mark` | `schwabtx edit K:… -worthless DATE`, when the security was worth nothing from DATE |
| `worthless_contradicted` | `schwabtx edit K:… -worthless DATE` of a later day, or `auto` |
| `id_conflict` | `schwabtx edit K:… -same K:…`, of two keys that are one security; of two securities, none yet: open question U3 |
| `share_event` | `schwabtx edit REF -category transfer_in` or `transfer_out`, when the row is a transfer of shares; else none yet: a decision of its basis, or open question S6 |
| `quantity_basis_unknown`, `adjustment_unknown`, `spin_off_parent`, `spin_off_window`, `assignment_unaligned`, `sweep_split`, `money_market_cash` | none yet: a decision that a later version of the rules adds, or open question Q8, S4, S6, S7 or S8, as the fix says |

A command that a fix, a candidate or the table prints acts on the store
that `values` read: with `-store PATH`, of a store other than the one that
a command opens without it, it names that store too, in the text and in
`-json`.

### What it prints

The table has a row for each day of up to 62 days, else for each month's
last day, and the first and last day always; `-every day`, `week` (each
Sunday) or `month` chooses. Each row has each account's value and mark,
then the total's. Then come each account's runs of marks, and the
total's; the days on which the total is missing though an account has a
value, which `-account` of fewer accounts may value; then, of each
account and of the total, the value and mark of the first and the last
day, what flowed in and what flowed out between them, `-` unless every
flow of those days is known, and the gain, or no gain, with each refusal
and its fix, and its notes (see [Returns over the
days](#returns-over-the-days)); and how many gaps there are, with the
command that lists them, which names the accounts that `-account` gave by
their refs, A and their numbers in the store. `-from` defaults to the
first day that a snapshot's holdings reach, and `-to` to the last day that
has ended: today in New York once its session has closed, or when it has
none, else yesterday.

`-on DAY` prints one day in full. Of each account: its value and mark, the
snapshot its holdings come from and the path, and, on an exact or rebuilt
day, what confirms it, which the series says of no other day; its known
part, on a missing day; its cash; each holding, with its quantity, price,
written with its basis when that is not 1, where the price comes from and
of which session, value, and, on a snapshot's own day, Schwab's market
value; Schwab's liquidation value, and, on an exact day, our value less
it, which is the closes against Schwab's marks, an instrument at a time
and the cash, plus what the rows posted after the snapshot and booked on
the day moved, each named, which add up to the cent; the next snapshot's
initial liquidation value, when it was fetched before the next session
opened; and the reasons and notes. Then the total. An instrument's part of
the closes against Schwab's marks is what the snapshot held of it, times
its basis, at the day's price, as the day's holding is valued, less
Schwab's market value; it is taken at its mark, and adds 0, when nothing of
the day prices it, and its price is written - when its positions net to 0,
which are worth 0. Of ...135 on Friday 2026-11-06, whose snapshot was
fetched at 16:05, before the interest of 0.42 was posted that evening
(from `TestValues`):

```
Schwab ...135: 6994.25, exact, at S1, fetched 2026-11-06 16:05 New York, which stands for the day; confirmed
  cash 1532.59
  holding  quantity   price  source  session     from    value  Schwab's
  AAPL       2.1788  228.00  close   2026-11-06  P1     496.77    495.70
  SWVXX     1220.89    1.00  unit    2026-11-06  S1    1220.89   1220.89
  VTI            12  312.00  close   2026-11-06  P4    3744.00   3748.92
  Schwab's liquidation value at S1, fetched 2026-11-06 16:05 New York: 6997.68
  ours less Schwab's: -3.43 = -3.85 of the prices + 0.42 of the rows of the window
    the prices     held      at     ours  Schwab's  difference
    AAPL         2.1788  228.00   496.77    495.70        1.07
    SWVXX       1220.89    1.00  1220.89   1220.89        0.00
    VTI              12  312.00  3744.00   3748.92       -4.92
    cash                                                  0.00
    the rows of the window, T9100004: 0.42
  the next snapshot's initial liquidation value, before the next session opened: 6998.10
```

`-gaps` prints every issue: the account, the code, how many days and how
many it alone keeps missing, its runs of days, its text, instruments and
refs, and its fix; then each stretch of the days that does not agree, with
Δ and its candidates, each with why it may explain Δ, whether it does,
alone or with one other, and the command that settles it; then each
snapshot of the days refused, with why. Of a store whose last snapshot of
...135 holds 250.00 more cash than its rows explain, and a History export
that holds out a deposit of 250.00 on a day of the API's rows:

```
Schwab ...135: disagrees, 4 days, 4 with no other reason found: 2026-11-06 to 2026-11-09
  S4 to S7 does not agree: the rows posted between them leave 250.00 of cash unexplained, which its candidates may explain
  refs: S4, S7
  fix: schwabtx edit Cb51d23a9.1 -link none, if no API row is it

1 stretch between two snapshots does not agree:
Schwab ...135: S4 to S7, crossable; the rows do not explain cash 250.00
  candidate    why       explains  settle
  Cb51d23a9.1  held_out  yes       schwabtx edit Cb51d23a9.1 -link none, if no API row is it
```

It names accounts by their labels, and snapshots, rows, reads and keys by
their refs, never by an account number.

### Returns over the days

`Series.Returns` gives `internal/returns` what a return of an account, or
of the total of the accounts, over a period needs, and the gain over it,
to the cent: the last day's value less the first's, less what flowed in
net of what flowed out. The table prints it below the runs of marks, of
each account and of the total over the series' days.

- **Values**: the exact and rebuilt days of the period, in dollars. The
  math bridges a missing day inside it, by Modified Dietz, which costs
  nothing when the day's flows are known and the values either side of it
  agree with them. Either side of a stretch that does not agree they need
  not: the values differ by what the stretch's rows do not explain, such
  as a deposit that the store holds out, and the flows, which are those
  rows', do not, so that a return across it would count that as gain or
  loss. That holds whether or not a rebuild can cross the stretch: when a
  row of unknown amount or quantity, or a day that no carrier covers,
  keeps one from crossing it, the days before that row or day may be
  rebuilt forward and those after it back, none of them missing because
  the stretch does not agree, and their values may differ by more than
  the flows say. A period is refused (`values_unexplained`) until the
  stretch is settled when its values come from either side of such a
  stretch, or when a day of it after the first is missing because one
  does not agree.
- **Flows**: those of [Cash flows](#cash-flows) after the first day,
  through the last: of an account, all of its own, journals to the other
  accounts included; of the total, those not internal to the accounts.
  Shares moved in or out count at the price that values the holdings on
  their day, the same close or mark, and not at the row's, so that the
  return counts no difference of the two as gain or loss (`flow_valued`).
  What flowed in and what flowed out print as `-`, and are null in
  `-json`, as `get_value_history` gives them, unless every flow of the
  period is known: a refusal other than `period_end_missing` says that a
  flow may be missing from them, or not counted at its value.
- **Refused**, with no gain, when a return over the period would not be
  sound. Each refusal says why in a text that is the same for the same
  cause, and its fix names only commands that exist:

| Code | When | Its fix |
| --- | --- | --- |
| `period_end_missing` | the first or the last day has no value; it names the nearest days of the series either side that have one, and, of the total, the accounts that have none on the day, or that the set holds none | what `schwabtx values -from DAY -to DAY -gaps` names, which lists what keeps the day missing whatever days and accounts the run took; or a period whose end has a value, `-from` or `-to` of the nearest such day inside the period, else of the nearest outside it, never one past its other end; of the total, `-account` of fewer accounts when an account of the set has a value on the day; of a set of no account, `schwabtx import FILE` alone |
| `flows_unknown` | a day after the first that no carrier covers, of the account or of an account of the total, whose flows are not known | the fix of `not_whole`: a History export of the days, of every type and no symbol, imported with `-all-types`, or a `transactions -json` file whose rows reach back before them; or `schwabtx edit F… -completeness complete`, of a History file of the days that holds every type and symbol |
| `values_unexplained` | of the account or of an account of the total, values from either side of a stretch that does not agree, whether or not a rebuild can cross it, or a day after the first missing because one does not agree (`disagrees`); it names the stretch's two snapshots and what its rows do not explain, and what keeps a rebuild from crossing it, a row of unknown amount or quantity, whose unknown part it takes as none, or a day that no carrier covers | the fix of `disagrees`: the commands of the stretch's candidates that explain it, else of each, as `-gaps` lists them, such as `schwabtx edit C… -link none` of a deposit held out |
| `flow_unvalued` | a flow of the period of no known value: of an amount or a quantity off the grid, or of shares that nothing of the day prices; or flows whose sum does not fit in cents | of an amount or a quantity, `schwabtx edit REF -count no`, if it moved nothing, else none yet; of a price, the fix of the day's reason, such as `schwabtx prices -symbols SYM -from DATE` |
| `flows_unclassified` | a row of the period that may be a flow that the flows do not count: booked `other` and moving shares (`unclassified_shares`) or cash (`unclassified_cash`), or moving an amount off the grid (`unknown_amount`); or a file row that may count twice (`late_api_row`) | `schwabtx edit REF -category transfer_in` or `transfer_out`, of shares, or `deposit` or `withdrawal`, of cash, else the category that it is; of a late row, `-link T…` with the API row that is it, else `-reject T…`; of an amount, `-count no`, if it moved nothing |

The total's refusal that is an account's, as when the account's flows of a
day are not known, prints as that account's. A refusal of more than three
rows (`flows_unclassified`), whose text says how many and names the first
and the last, lists them all on a `refs:` line under it, as `-json` does
in `refs`; any other's text names what each of its refs is, as the
accounts that have no value on an end day of the total. The notes
refuse nothing:
`flow_valued`; `history_not_established`, the days that only
`transactions -json` files cover, which the sync has not established
whole; and, passed on from the flows, `unexpected_sign`, flows of a sign
that their category does not have, and `unpaired_journal`, journals you
booked without their other side, each counted by its sign, of the total
leaving out those internal to the accounts. The returns change no day's
value, mark or reason, and so not the version of the rules. Of ...135 and
...398 from 2026-11-05, ...398 having no value that day and no carrier
(from `TestValues`):

```
from 2026-11-05 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 6986.41 rebuilt to 7003.69 exact, in 0.00, out 0.00, gain 17.28
  notes:
    history_not_established: Schwab ...135: the flows of 2026-11-06 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
Schwab ...398: from - missing to 5505.94 exact, in -, out -, no gain
  refused:
    period_end_missing: Schwab ...398 has no value on 2026-11-05, the period's first day: the nearest day of the series that has one is 2026-11-06, after it; none before it has one
      fix: what schwabtx values -from 2026-11-05 -to 2026-11-05 -gaps names, which fills the day; or a period whose first day has a value, such as -from 2026-11-06
    flows_unknown: Schwab ...398: no carrier covers 2026-11-06 to 2026-11-10 of the period, so the flows of those days are not known
      fix: export the account's History of those days on schwab.com, of every type and no symbol, then schwabtx import -all-types FILE; or schwabtx transactions -json -n 100000 -lookback N > FILE.json, then schwabtx import FILE.json, N enough days back that the file holds a row of the account from before 2026-11-06: such a file covers only the days strictly between its oldest row's day and its newest's; or schwabtx edit F… -completeness complete, of a History file of those days whose completeness nothing established, if it holds every type and symbol
total: from - missing to 12509.63 exact, in -, out -, no gain
  refused:
    period_end_missing: the set's total has no value on 2026-11-05, the period's first day: the nearest day of the series that has one is 2026-11-06, after it; none before it has one; Schwab ...398 has no value on the day, which the set's total needs
      fix: what schwabtx values -from 2026-11-05 -to 2026-11-05 -gaps names, which fills the day; or a period whose first day has a value, such as -from 2026-11-06; or fewer accounts, those that have a value on the day: -account
    flows_unknown: as Schwab ...398's above
  notes:
    history_not_established: Schwab ...135: the flows of 2026-11-06 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
```

### `-json`

`-json` prints the series: money as dollars with two places, as
`flows -json` writes it, and null where there is none; quantities and
prices per unit as decimal numbers, a price with two places when it is a
whole number of cents, else with up to six, or with every place it needs
when six would write it as a whole number, as they would a mark of a cent
over 100,000 shares; days as `YYYY-MM-DD`, and times in UTC,
in RFC 3339. A list with nothing in it is `[]`, never null. With `-on`, it
prints that day with its holdings.

- `rules`, the version of the rules; `from` and `to`, the first and last
  days;
- `accounts`, each with `account_id`, `account` (its masked number),
  `label`, `type` (`CASH` or `MARGIN`, left out when no snapshot gives it),
  and:
  - `anchors`: each snapshot, by fetch, and the zero anchor of your start:
    `kind` (`snapshot` or `start`), `snapshot` (its ref), `fetched_at`,
    `market_date`, `in_session`, `admitted`, `refused` (reasons), `cash`
    (null unless admitted), `cash_from` (`cash_balance` or `liquidation`;
    left out of a zero anchor), `prev_session_agrees` (of an admitted
    snapshot, whether its positions' quantities of the session before its
    market date are those that the rows rebuild back from it, as
    `prev_session_differs` notes; null of a zero anchor, of a snapshot
    refused or with no position, of one with a position that carries none,
    when something breaks the path back to that session's day, as a day
    that no carrier covers or a row of unknown amount, quantity or day
    does, and when a crossable stretch that does not agree lies on that
    path or holds that day in doubt, which shows that the rows do not
    explain what the snapshots held on the way) and `notes`;
  - `splits`: `instrument`, `ex` and `credit` (left out when not known),
    `ratio` (`p/q`, null when not known), `from` (`revision`, `credit` or
    `decision`), `refs` and `applied`, whether the basis read of its prices
    holds it;
  - `days`: every day from `from` to `to`;
- `total`: every day of the total;
- each day: `day`, `mark`, `value`, `known` (of a missing day), `cash`,
  `anchor` and `path` (`at`, `back`, `forward`, `start` or `end`; both
  left out when no path reaches the day, and `anchor` left out too on a day
  from the account's end, whose path is `end`), `covered` (its flows are
  known), `holdings` (with `-on`; left out otherwise, and when the day has
  none), `reasons`, `notes` and `schwab` (on a snapshot's own day; left out
  otherwise);
  - a holding: `instrument`, `symbol`, `kind`, `quantity`, `basis` (`p/q`,
    by which its quantity is multiplied for its close), `price` (`source`,
    `session`, `per_unit` and `from`; null when not priced), `value` and
    `schwab_value`;
  - `schwab`: `snapshot`, `fetched_at`, `liquidation_value`, `difference`
    (our value less it; null unless the day is exact at it), `of_prices`
    and `of_window`, which add up to it, `prices` (each `instrument`,
    `quantity`, `basis`, `price`, `value`, which is its quantity times its
    basis at its price, and `schwab_value`), `cash` (the cash's part of
    `of_prices`), `window_refs` and `next_initial_value`;
  - a reason or a note: `code`, `instruments`, `refs` and `text`;
- `summary`: of each account, then of the total (`account_id` 0, `label`
  `total`), what the table prints below the runs: `account_id`, `label`,
  `start` and `end` (each `day`, `mark` and `value`), `inflow` and
  `outflow` (null unless every flow of the period is known), `unknown` (how
  many flows are of no known value), `gain` (null when refused), `refused`
  (each `code`, `instruments`, `refs`, `text` and `fix`) and `notes`;
- `stretches`: `account_id`, `from` and `to` (the two snapshots),
  `crossable`, `agrees`, `cash` and `quantities` (Δ, by instrument), and
  `candidates` (each `ref`, `why`, `settle` and `explains`);
- `issues`: `account_id`, `code`, `instruments`, `refs`, `runs` (each
  `[first, last]`), `days`, `recovers` (the days it alone keeps missing),
  `text` and `fix`.

## Performance

`schwabtx perf` prints the return of each account over a period, and of
the total of the accounts that it values: time-weighted, which leaves aside
when money came in or went out, and money-weighted, which counts it; each
with its rate a year, or why it has none; and the gain. It values every
account of the store, or, with `-account`, only those it names, as
[`schwabtx values`](#values) does, from one read of the store, which it
never writes, and never reaches the network; `-store` names the store, as
it does of every store command. `Series.Returns` gives each row what a
return over the period needs, or refuses it (see [Returns over the
days](#returns-over-the-days)), and `internal/perf` works out the returns
from that, so that the MCP server, when it gives them, says the same.
With `-benchmark SYM`, it sets beside them a benchmark's price return,
from the closes that `schwabtx prices -symbols SYM` keeps (Benchmark
below). With `-json`, it prints them as JSON (`perf -json` below).

### What perf prints

A period is (From, To]: its return runs from the value at the end of From,
which holds that day's flows, to the value at the end of To. So `-from`
names the base day, not the first day that the return counts. An end that
`-from` or `-to` gives is kept as it is given. An end left to its default
is:

- with neither, the first and the last day on which the total has a value;
  but when it has a value on fewer than two days, the series' own ends, the
  first day that a snapshot's holdings reach and the last day that has
  ended;
- with `-from` alone, the last day after it on which the total has a
  value, else the last day that has ended;
- with `-to` alone, the first day before it on which the total has a value,
  else the first day that a snapshot's holdings reach.

The total has a value only on a day on which every account of the set has
one, so that a period whose ends the total has a value on gives each
account's row a value at both ends. Of a set with an account whose
snapshots start later, that period is shorter than values' default. An end
left to its default never falls on the other end, so that a period has no
days only when `-from` and `-to` give one day, or when the series itself is
one day: `-from` is the last day that has ended, or no snapshot's holdings
reach a day before its last, as when no snapshot of the set's accounts is
admitted, or none reaches a day before `-to`. The first line says the
period, its days, and which rule chose its ends, such as `the first and
the last day that the total has a value` or `as -from and -to ask`.

Before it opens the store, it refuses, in values' order and with why, an
argument that is no flag, a day that is not one, written masked when it
holds a number, `-from` after `-to`, and a `-from` or a `-to` that has not
ended: `-to 2026-11-12 has not ended yet: the last day that has is
2026-11-10`; then a `-benchmark` given empty, as a shell gives
`-benchmark "$SPX"` or `-benchmark=$SPX`, with how to quote it, and one
that, upper-cased, is neither a ticker nor a `$` index, as two symbols
are not, written masked. An end that is given is never moved, since a
return to another day is of another period. An `-account` that names no
account of the store, or more than one, is refused as values refuses it.
A row that is refused is an answer, and the run exits 0; Ctrl-C ends it
with exit code 130. A store that holds no account says so, as values
does.

Under the first line, the basis of the returns, and a table: of each
account and of the total, the time-weighted return over the period and its
rate a year, the money-weighted return and its rate a year, each a percent
with two places, and the gain. A cell is a figure, `~` and a figure, or
`-`: a time-weighted return that bridges days without a value is written
`~` and its figure, and so is its rate a year when one is given, and a
cell with no figure is `-`, as is a time-weighted return that would bridge
a large run of them. Every `-` has a line that says why. Under the
table come, of a period of 1 to 364 days, `no rate a year over N days`,
and, of a period of no days, `no return:` and why, unless every row is
refused, whose refusals say why. Then values' summary of each row over the
period (see [Returns over the days](#returns-over-the-days)), with these
lines under each row's sentence, before its refusals and its notes, each
when it applies, in this order:

- `no time-weighted return:` or `no money-weighted return:` and why, of a
  measure that has no number and is not refused; of a time-weighted return
  that would bridge a large run of days without a value, the days of each
  large run, up to three, and past three how many there are, which need a
  value, with the `schwabtx values -from DATE -to DATE -gaps` that says what
  fills them, from the first large run's `from` to the last one's `to`, and
  `-account` as the line below gives it, but when the one rate loses more
  than all of the capital over a large run, the return stops at that run,
  and the line names only the large runs up to and including that one,
  and those after it once its days have a value; of a money-weighted return
  that several rates fit, the rates over its days, and a year when a rate a
  year would be given, when each of them is in range;
- the days of a measure's figure, when they are not the period's: of a
  time-weighted return, when the account held nothing before them or after
  them; of a money-weighted return, the first and the last day of its cash;
- each run of days without a value whose days, or the day of the value
  after it, hold a flow, which the time-weighted return's figure bridges,
  none of them large, with the `schwabtx values -from DATE -to DATE -gaps`
  that says what fills it, which names the account of a row by its ref, A
  and its number in the store, and the accounts of the total by theirs
  when `-account` chose them; past three runs, one line that counts them;
- over a period of 365 days or more, why a measure that has a figure has no
  rate a year;
- of a row that has a figure, what its first and last days rest on that may
  yet change it, under `the start rests on:` and `the end rests on:`:
  `close_provisional`, a close read before Schwab settled its candle, which
  `schwabtx prices -symbols SYM` reads again; and `unconfirmed`, an exact
  day whose snapshot was fetched before the day's end, with nothing to
  confirm the rows posted after it. The total's are those of its accounts.
  A row that is refused has no figure for them to qualify, and leaves them
  out.

Of ...135 alone (from `TestValues`), whose total is its own, over the days
on which it has a value:

```
from the end of 2026-10-26 to the end of 2026-11-10, 15 days: the first and the last day that the total has a value
returns after the fees and taxes the accounts paid, with dividends and interest counted when paid; time-weighted leaves aside when money came in or went out, money-weighted counts it

account        time-weighted  a year  money-weighted  a year   gain
Schwab ...135          1.31%       -           1.40%       -  91.36
total                  1.31%       -           1.40%       -  91.36
no rate a year over 15 days: a rate a year needs 365 days or more

from 2026-10-26 to 2026-11-10, the gain is the last day's value less the first's, less what flowed in net of what flowed out:
Schwab ...135: from 4912.33 rebuilt to 7003.69 exact, in 2000.00, out 0.00, gain 91.36
  notes:
    history_not_established: Schwab ...135: the flows of 2026-10-27 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
total: from 4912.33 rebuilt to 7003.69 exact, in 2000.00, out 0.00, gain 91.36
  notes:
    history_not_established: Schwab ...135: the flows of 2026-10-27 to 2026-11-10 are those that only schwabtx transactions -json files give, which the sync has not established whole
```

With `-benchmark`, a block sits between the table's lines and the summary,
the table as it is without one:

- `SYM over the period:` and its price return over the period, with the
  two closes it runs between and the read that served them, and over 365
  days or more `, a year` and its rate a year; or `-`;
- what kind of return it is: of a ticker, a price return, taking Schwab's
  daily closes to be adjusted for splits alone (open question Q8), its
  dividends not counted; of a `$` index, a price return of its level,
  which counts no dividends;
- a table of its price return and its rate a year beside each row, over
  the days of the row's time-weighted return, each a percent with two
  places or `-`, never `~`;
- under it, each once, in this order: `no SYM price return:` and why, of a
  `-` that neither its row's own line nor the line under the table says,
  since a row whose time-weighted return has none has none beside it, for
  the same reason; over 365 days or more, `no SYM rate a year:` and why, of
  a rate a year that has none beside a figure, but when its row's own has
  none for the same reason; when a row that held nothing on some of its
  days has a figure beside it, that the benchmark counts no growth on those
  days, as the time-weighted return does; and under `SYM's closes rest
  on:`, what the closes of its figures rest on, as `close_provisional`.

Every `-` of the block has a line that says why. Of ...135 alone beside
VTI (`-benchmark VTI`), the block between the table and the summary above:

```
VTI over the period: 2.59%, from its close of 2026-10-26, 305.10, to that of 2026-11-10, 313.00, as P4 served them
a price return, taking Schwab's daily closes to be adjusted for splits alone (open question Q8): VTI's dividends are not counted, while the accounts' returns count theirs
beside each row, over the days of its time-weighted return:
account        VTI price return  a year
Schwab ...135             2.59%       -
total                     2.59%       -
```

### The rules of a return

Which to read: the time-weighted return judges the investments, whatever
you put in or took out and when; the money-weighted return is what your own
money earned, its timing included. They are worked out as
`internal/returns` and `internal/perf` say, and claim no compliance with
GIPS.

- **Time-weighted.** The chain of each day's `(V_t + O_t) / (V_{t−1} +
  I_t)`, of [Cash flows](#cash-flows), with flows in from the day's start
  and out from its end. Over a run of days without a value whose days, or
  the day of the value after it, hold a flow, Modified Dietz bridges the
  run and that day with one rate, and the return and its rate a year are
  approximate, written `~`; a run with no flow on its days or on that day
  costs nothing. A run is large when such a flow is 10% or more of its
  capital, at which GIPS would ask for a value, and then the one rate may
  be far from the true time-weighted return: the research's MD-C, 1,000.00
  for 29 days without a value, then 100,000.00 put in and 0.495% earned on
  the last day, which has one, bridges to 11.54% against 0.495% with every
  day valued, and over 400 days to 10.48% a year against 0.45%. The one rate
  may even lose more than all of the capital, which no chain of valued days
  does while no value is below 0: of 1,000.00 to which 100,000.00 is put in
  on the 29th day, worth 90,000.00 on the 30th, a gain of -11,000.00, it
  makes a loss of 143.48%. So a time-weighted return that would bridge a
  large run has no figure, `large_gap`, until its days have a value, whether
  the one rate gives a figure or a loss of more than all, which is then not
  `lost_all`; a loss of more than all on other days keeps `lost_all`,
  whatever large runs come before it, and capital of 0 or less over any days
  `no_capital`. The money-weighted return, which needs no value between the
  first and the last, keeps its own. The time-weighted return's days are the
  period's, but from the day before the first flow of an account that held
  nothing at the end of From, and to the last day on which one that held
  nothing at the end of To held anything: the day its value came to 0,
  whether a flow emptied it or not, or, when the last flow since the value
  before that day is out and falls on a day without a value, that flow's
  day.
- **Money-weighted.** The XIRR of your cash: the start value put in, each
  flow, and the end value taken out, over the first and the last day of
  that cash, its rate a year, and the return over those days that the rate
  compounds to.
- **A first deposit into nothing.** The time-weighted return counts it from
  the start of its day, and the XIRR from its day, as Portfolio Performance
  counts them, so that the two measures' days may start a day apart, as
  their lines show, and their figures differ by a little: a year from the
  eve of a deposit of 1000.00 that grows to 1100.00 reads 10.000000% a year
  time-weighted and 10.028806% money-weighted, and a day longer 9.971359%
  and 10.000000%.
- **The gain** is values' own: the last day's value less the first's, less
  what flowed in net of what flowed out.
- **Three outcomes.** Each measure of each row is refused, when
  `Series.Returns` refuses the period, and then the math is never run; or
  has no number, for a reason; or has a number. The two measures of a row
  are decided apart, so that a loss of more than all of the capital, which
  has no time-weighted return, has a money-weighted one.

| Code | Of | When |
| --- | --- | --- |
| `refused` | both | the store does not support a return over the period, for what its refusals say |
| `no_days` | both | the period has no days |
| `too_large` | both | the gain does not fit in cents, or the figure is not finite or not under 1e7 as a fraction; of a rate a year, that rate alone, its measure's figure kept |
| `no_capital` | time-weighted | the capital invested over some of its days is 0 or less |
| `lost_all` | time-weighted | some of its days lost more than all of the capital, but for a large run of days without a value, which is `large_gap` |
| `nothing_held` | time-weighted | nothing was held over the period |
| `large_gap` | time-weighted | a run of days without a value, or the day of the value after it, holds a flow of 10% or more of its capital, whether Modified Dietz bridges it to a figure or to a loss of more than all: its text names the days, which need a value, and the command that says what fills them |
| `no_sign_change` | money-weighted | the cash is all of one sign, so that no rate fits it |
| `no_cash` | money-weighted | the period starts from 0, and each day's flows, with the end value, net to 0 |
| `no_root` | money-weighted | no rate fits the cash |
| `multiple_roots` | money-weighted | several rates fit the cash, which its line gives when each is in range |
| `under_a_year` | a rate a year | the measure's days are under 365 |
| `held_nothing` | a time-weighted rate a year, and a benchmark's beside it | nothing was held on some of its days, which the rate would count |
| `fund_unverified` | a benchmark's figures | the store knows the symbol as a mutual fund, whose closes the series takes only once trades and marks verify them |
| `no_price_read` | a benchmark's figure | no read of the symbol served candles, or a close's session lies outside its basis read's days: its text names the `schwabtx prices -symbols SYM` that reads it, with `-from DAY` for a day before them |
| `no_candle` | a benchmark's figure | its basis read served no candle of a close's session, or none with a close above 0, and no other session's close stands for it |
| `before_calendar` | a benchmark's figure | a close's day is before 2000-01-03, the NYSE calendar's first session |
| `adjustment_unknown` | a benchmark's figure | a change of a ticker's closes between two reads lowers them, as an adjustment for a dividend could, by one factor that is no split of 0.8 or less, or 1.25 or more, or by more than one, each between 0.9 and 1, which withholds every figure over two sessions or more; a change that raises them by one factor and is no such split, or one of an index's by one factor, may have taken effect within its days; or it is over two sessions or more and starts before the last of the days that a change of an index's closes by more than one factor, each between 0.9 and 1, took effect within |
| `close_jump` | a benchmark's figure | between its two closes, a ticker's close is 0.8 or less, or 1.25 or more, times the session before's, and the basis read was answered before the close of the tenth session after it |

- **A rate a year** is given only over 365 days or more of the measure's
  own days, and of a time-weighted return only when something was held on
  every one of them, since a short period's rate a year is noise. A
  money-weighted return's days count the day of its first deposit, when the
  period starts from 0, as the time-weighted return counts it. A year is 365
  days, as the XIRR counts it, so that 10% over a leap year reads 9.971359%
  a year.
- **Rounding.** Perf gives a rate as a percent rounded to 6 places, and the
  table writes that figure rounded half away from zero to 2, from the
  integer that it rounds to, never from the binary fraction: 1.305% is
  1.31%. The sixth place may differ from one machine to another, as the
  math's last bit may where a processor fuses a multiply and an add.
- **The total** is one portfolio: the set's total value, and the flows that
  are not internal to the set, never an average of the accounts'. The
  accounts' gains add up to the total's only when every row is answered and
  no shares moved between two accounts of the set, since each side of a
  journal of shares is valued at its own account's price of the day; what
  flowed in and out does not, since a journal between two of them cancels
  in the total.
- **The basis.** The returns are after the fees and taxes the accounts
  paid, with dividends and interest counted when paid, as [Cash
  flows](#cash-flows) counts them: none of them is a flow.
- **Benchmark.** A ticker or a `$` index whose daily closes `schwabtx
  prices -symbols SYM` keeps; perf never fetches them. The close of a day
  is that of its last NYSE session, from the symbol's basis read, by the
  rule of a held ticker's close: a Saturday, a Sunday or a holiday takes
  the session before, and a session that the read served no candle of has
  none, never another session's close. The figure over the period is the
  close of To over that of From, less 1. Beside a row, it runs over the
  days of the row's time-weighted return, chained over the runs on which
  the row held something, with no growth on the days it held nothing, and
  its rate a year follows the row's rules; a row whose time-weighted return
  has none has none beside it, for the same reason. A change of a ticker's
  closes between reads that lowers them, as an adjustment for a dividend
  could, by one factor that is no split of a ratio of 0.8 or less, or 1.25
  or more, or by more than one factor, each between 0.9 and 1, withholds
  every figure of the symbol over two sessions or more,
  `adjustment_unknown`: if Schwab adjusts its closes so, each read holds
  every dividend paid before it was answered, on days the store does not
  know. A change that raises a ticker's closes by one factor and is no
  such split, or that changes an index's by one factor, of any kind,
  withholds a figure across the days it took effect within; one that
  changes an index's by more than one factor, each between 0.9 and 1,
  withholds any figure over two sessions or more that starts before the
  last of those days. A ticker's split of 0.8 or less, or 1.25 or more,
  and a correction of some days withhold nothing, as the basis read holds
  them. A ticker's close of 0.8 or less, or 1.25 or more, times that of
  the session before withholds a figure across it, `close_jump`, while the
  basis read was answered before the close of the tenth session after it:
  a split's shares may be credited up to five sessions after it, and
  Schwab may apply it to past closes up to five sessions after the credit.
  An index never splits, and has none. A split of a ratio strictly between
  0.8 and 1.25, as 6-for-5, that the basis read lacks looks like an
  ordinary day: a figure across it is off by its ratio, with no note,
  until a later read shows the change, which then withholds the figures.
  The figure is a price return, taking Schwab's daily closes to be
  adjusted for splits alone, which is [open question
  Q8](ROADMAP.md#open-questions); an index's level counts no dividends
  whatever its answer. So it is not like for like: the accounts' returns
  count their dividends when paid, and the benchmark counts none, which
  favours the accounts by about its dividend yield. Name an ETF, such as
  SPY or VTI, or a `$` index, not a mutual fund: the series takes a fund's
  closes only once its trades and the snapshots' marks verify them, which
  a benchmark has none of, so a symbol that the store knows as a mutual
  fund has no figure, `fund_unverified`, and one it does not know is
  priced by its closes.

### `perf -json`

`-json` prints the returns as JSON, as `values -json` prints the series:
money as dollars with two places; days as `YYYY-MM-DD`; a list with
nothing in it `[]`; and a figure that there is none of null, never 0. No
field is ever left out. A rate is a percent rounded to 6 places, as the
table's are rounded to 2 from it, written with no exponent: `1.305218` is
1.305218%, which the table writes 1.31%. A command in a text names the
store with `-store` when it is not the one a command opens without it, as
the table's texts do. A store that holds no account has no account and no
result, not even the total's, and its `benchmark` is null.

- `rules`, the version of the valuation's rules, as values' `rules`, and
  `return_rules`, the version of the rules by which perf works out the
  returns from the series, which changes with any rule that changes a
  figure, a code or the days that a figure is over;
- `from`, `to` and `days`, the period; `from_is` and `to_is`, the rule that
  chose each end: of `from`, `asked`, `first_valued` (the first day that
  the total has a value, or the first before `-to`) or `first_reached` (the
  first day that a snapshot's holdings reach), and of `to`, `asked`,
  `last_valued` (the last day that the total has a value, or the last after
  `-from`) or `last_ended`; and `last_ended`, the last day that has ended;
- `accounts`, each with `account_id`, `account` (its masked number) and
  `label`;
- `results`: of each account, then of the total (`account_id` 0, `label`
  `total`), the fields of values' `summary`, `account_id`, `label`,
  `start`, `end`, `inflow`, `outflow`, `unknown`, `gain`, `refused` and
  `notes`, as `values -json` writes them over the period; `start_notes` and
  `end_notes`, the notes of its first and last day that may yet change its
  figures, `close_provisional` and `unconfirmed`, each `code`,
  `instruments`, `refs` and `text`, the total's those of its accounts, on
  every result, a refused one too; `time_weighted` and `money_weighted`;
  and `benchmark`;
- `time_weighted`: `cumulative_pct`, the return over its days, and
  `annual_pct`, its rate a year; `none` and `annual_none`, each `code` and
  `text`, which say why the figure beside each is null, and are null when
  it is not, the same code in both when the return has no figure; `from`,
  `to`, `days` and `held_days`, the days it is over and how many of them it
  counts, null when it has no figure; `approximate`, which covers both
  `cumulative_pct` and `annual_pct`, true when it has a figure and `gaps`
  holds any; and `gaps`, each run of days without a value that it bridges
  by Modified Dietz, because a flow fell in the run or on the day of the
  value after it, or, of `large_gap`, would bridge, up to and including a
  large run over which the one rate loses more than all of the capital,
  when it does, at which the return stops;
  - a gap: `from`, `to` and `large`. It is the run as (`from`, `to`]:
    `to` is the day of the value after the run, whose flows the gap holds,
    and `from` the day of the value before the run, or, when nothing was
    held on that day, the day before the run's first flow, so that the days
    without a value that the gap bridges are those between `from` and `to`.
    `large` is true when one of its flows was 10% or more of its capital,
    and then the time-weighted return has no figure, `large_gap`. Of a row
    that has a figure, with three runs or fewer, the table writes a line of
    each, `the days between FROM and TO have no value`, and of a row with
    more, one line that counts them, `N runs of days, from FROM to TO, have
    no value`, FROM the first run's `from` and TO the last run's `to`;
- `money_weighted`: `cumulative_pct`, the return over the days of its cash,
  and `annual_pct`, its rate a year, the XIRR; `none` and `annual_none`, as
  the time-weighted return's; `from`, `to` and `days`, the first and the
  last day of its cash and the days between, null when it has no figure,
  but of `no_root` and `multiple_roots`, whose texts name those days; and
  `roots_cumulative_pct` and `roots_annual_pct`, of `multiple_roots`, the
  rates that fit the cash, over its days and a year, from the lowest: `[]`
  unless every figure of them is under 1e7 as a fraction, and
  `roots_annual_pct` `[]` too when no rate a year would be given over its
  days.
- a result's `benchmark`: null when `-benchmark` asks none; else
  `price_return`, the benchmark's beside the row, over the days of its
  `time_weighted`, `from` to `to`, counting `held_days` of them, and
  `notes`, what the closes that it rests on note that may yet change it,
  `close_provisional`, each `code`, `instruments`, `refs` and `text`, apart
  from the row's own `start_notes` and `end_notes`;
- `benchmark`, after `results`: null when `-benchmark` asks none; else
  `symbol`, upper-cased; `read`, the basis read that served its closes,
  null when the store holds none; `start` and `end`, the closes that its
  figure over the period runs between, each `session` and `close`, written
  as values' `per_unit`, null when that end has none, or the period has no
  days; `start_notes` and `end_notes`, their notes, as a result's `notes`;
  and `price_return`, over the period;
  - `price_return`: `cumulative_pct` and `annual_pct`, and `none` and
    `annual_none`, each `code` and `text`, as the time-weighted return's.
    It is a price return, taking Schwab's daily closes to be adjusted for
    splits alone (open question Q8), so that the benchmark's dividends are
    not counted, and of a `$` index, a return of its level, which counts
    none. A figure that has none may still have both closes, as when a
    change of the closes, or a jump, lies between them.

The codes are those of [The rules of a return](#the-rules-of-a-return). Of
...135 alone, as above, its result's two returns are:

```json
"time_weighted": {
  "cumulative_pct": 1.305218,
  "annual_pct": null,
  "none": null,
  "annual_none": {
    "code": "under_a_year",
    "text": "over 15 days: a rate a year needs 365 days or more"
  },
  "from": "2026-10-26",
  "to": "2026-11-10",
  "days": 15,
  "held_days": 15,
  "approximate": false,
  "gaps": []
},
"money_weighted": {
  "cumulative_pct": 1.403358,
  "annual_pct": null,
  "none": null,
  "annual_none": {
    "code": "under_a_year",
    "text": "over 15 days: a rate a year needs 365 days or more"
  },
  "from": "2026-10-26",
  "to": "2026-11-10",
  "days": 15,
  "roots_cumulative_pct": [],
  "roots_annual_pct": []
}
```

With `-benchmark vti`, its report's benchmark is:

```json
"benchmark": {
  "symbol": "VTI",
  "read": "P4",
  "start": {
    "session": "2026-10-26",
    "close": 305.10
  },
  "end": {
    "session": "2026-11-10",
    "close": 313.00
  },
  "start_notes": [],
  "end_notes": [],
  "price_return": {
    "cumulative_pct": 2.589315,
    "annual_pct": null,
    "none": null,
    "annual_none": {
      "code": "under_a_year",
      "text": "over 15 days: a rate a year needs 365 days or more"
    }
  }
}
```

and its result's:

```json
"benchmark": {
  "price_return": {
    "cumulative_pct": 2.589315,
    "annual_pct": null,
    "none": null,
    "annual_none": {
      "code": "under_a_year",
      "text": "over 15 days: a rate a year needs 365 days or more"
    }
  },
  "notes": []
}
```

Of an account worth 1,000.00 at the end of 2026-03-01 and 1,060.00 at the
end of 2026-03-10, with no value between, that put 50.00 in on 2026-03-05,
too little to be large (from `TestPerfJSONGaps`), the time-weighted return
bridges the days from 2026-03-02 to 2026-03-09:

```json
"approximate": true,
"gaps": [
  {
    "from": "2026-03-01",
    "to": "2026-03-10",
    "large": false
  }
]
```

## Income

`schwabtx income` prints the dividends and interest that your accounts
received over a period, and the interest, taxes and fees that they paid: by
account, by month, by symbol, the largest net first, whatever its sign, and in
total. It adds up the ledger's counted rows, each on the day it is booked, a
dividend's pay date. The period ends yesterday in New York, or on an earlier
`-to`, since no export covers its own day, and starts on 1 January of that
year, or on `-from`. Money received is positive, and money paid negative:

| Column | What adds to it |
| --- | --- |
| dividends | each `dividend` row's amount, before a fee of its own, distributions of capital gains too; a reinvested one counts once, as its purchase is a `buy` |
| interest, interest paid | each `interest` row's: Margin Interest is paid, and Credit, Bank and Bond Interest received, corrections of them too; any other goes by its sign |
| tax | each `tax` row's: withheld is negative, refunded positive |
| fees | each `fee` row's, and a History row's own fee when it is no trade, such as a wire's |
| trade fees | the commissions and fees of buys, sells and rows booked `other`, such as an assignment, but not of a trade that was cancelled |
| net | the known figures before it; a closed lot's proceeds and cost are after its trade fees already, so net and realized gains, added up, count those twice |
| return of capital | the `dividend` rows whose Action, or that of the History row linked to them, is Return Of Capital: no income, so in no other column; left out when there is none |

An option goes under its underlying, and what names no security, as most
interest does, under `no symbol`. A figure is `-`, never 0.00, when it is not
known: when an amount in it could not be read exactly, or when no row counts
in it, but one waits for you or may be missing. No row of a day is missing
when Schwab's API or a complete History export covers it and the 5 days after
it, as far as yesterday, since Schwab posts some rows late; nor before the
day you said the account started, or after the day it ended. An account goes
by its own days, a month by its days in every account, and a symbol and the
total by all days. So beside a warning of missing days, a figure is the sum
of the rows that the store holds. Of ...135, whose History export ends on
2026-07-05, June is whole, and July is not (from `TestIncome`):

```
income from 2026-06-01 to 2026-07-31; money received is positive, money paid negative

               dividends  interest  interest paid     tax  fees  trade fees    net
Schwab ...135      70.00      0.50              -  -21.00     -       -0.65  48.85

2026-06            70.00      0.50           0.00  -21.00  0.00       -0.65  48.85
2026-07                -         -              -       -     -           -      -

VTI                70.00         -              -  -21.00     -       -0.65  48.35
no symbol              -      0.50              -       -     -           -   0.50

total              70.00      0.50              -  -21.00     -       -0.65  48.85

net is the sum of the known figures before it
- means not known; the warnings say why

warnings (1)
  Schwab ...135: no complete History export covers 2026-07-06 to 2026-08-05, so rows of those days, or late ones of the 5 days before, may be missing: export as JSON from the last transaction before them on, every type and no symbol, then schwabtx import -all-types FILE
```

A warning names the days, or the rows with their sums and first five refs:

| Code | What it says | What settles it |
| --- | --- | --- |
| `not_whole` | days that may lack rows | a History export as JSON of every type and no symbol from the last transaction before them on; of an account opened in the period, from its first, and `schwabtx edit A3 -start DATE`; or, of days that an export covers, `schwabtx edit F… -completeness complete`, when it holds every type and symbol |
| `undated_rows` | an export has rows without a date, which are in no figure | another export of its days, then `schwabtx import -forget F…` of the first |
| `unknown_amount` | the store could not read an amount or a fee exactly | `schwabtx edit C… -link T…`, if Schwab's API has the row too; else nothing: it says why a figure is `-` |
| `waiting_row` | rows that are in no figure until you decide | `schwabtx status -review` |
| `sources_differ` | rows that count, though another source lacks them, or has them twice or otherwise | `schwabtx status -review -all`, or `schwabtx edit REF -count yes` on a row that is right |
| `unknown_wording` | API rows booked by a guess at Schwab's wording, with no History row linked to them | a History export of their days, or `schwabtx edit REF -category NAME` |
| `unclassified_cash` | cash booked `other`, in no figure | `schwabtx edit REF -category NAME`, with `other` for what is no income, tax or fee |
| `no_account` | the store holds no account | `schwabtx import` |

`-json` gives `from`, `to`, `total`, `accounts` (each `account_id`, `account`,
its masked number, and `label`), `months` (each `month`), `symbols` (each
`symbol`, null for `no symbol`) and `warnings` (each `account_id`, but for
`no_account`, `code`, `from` and `to` when it is of days, `refs`, every one,
and `text`). The total and each account, month and symbol have every column,
such as `return_of_capital`: dollars with two places, null for `-`. The MCP
tool [`get_income`](mcp.md#the-tools) gives the same figures and warnings.

What could mislead: rows of the last days can still come, so export a closed
account once more some weeks later. `export` and `get_transactions` write
fees as positive, and a return of capital as a `dividend`. A security goes
by its ticker, or else its CUSIP or the store's key: BRK.B and BRK/B are two
lines, two companies that had one ticker are one, and an option on a future,
or on a symbol such as BRK.B, can have a line of its own.

## Realized gains

`schwabtx gains` prints the gains that your accounts realized on the lots
closed over a period: by account, by term, by symbol, the largest gain first,
whatever its sign, and in total. It adds up the lots of your Realized
Gain/Loss exports, each once, as the newest export that has it shows it. The
period, and an option's line, are as in [Income](#income).

A lot's gain is its proceeds less its cost, both after trade fees, plus the
loss that a wash sale disallows, as on Form 8949: the same whether the export
writes a wash sale's own gain with that loss or without it. Its term is the
export's word. A lot without proceeds or a cost, as for shares moved in, or a
wash sale at a loss that does not say how much is disallowed, or says more
than the loss, has no known gain: it is counted, but in no sum.

A newer export of a lot's day may lack it. If that one has as many shares of
its symbol closed on the day as the lot's own export, as after a wash sale
split the lot, its lots stand for it; if not, the lot counts, and a warning
names it.

A sum is `-`, never 0.00, when no lot adds to it, but one is not known or may
be missing. Lots may be missing from days that no Realized Gain/Loss export
covers, unless the ledger holds them whole, as Income asks, and no row of it
closes a holding on them. Of ...398, after a newer export split its lot of 10
ABCD into a wash sale of 4 and a lot of 6 (from `TestGainsTakenBack`):

```
realized gains of the lots closed from 2026-01-01 to 2026-10-07

               lots  not known  proceeds     cost  disallowed    gain
Schwab ...398     4          0   1000.00  1071.30       60.00  -11.30

short term        4          0   1000.00  1071.30       60.00  -11.30

ABCD              3          0    800.00   920.00       60.00  -60.00
XYZ               1          0    200.00   151.30        0.00   48.70

total             4          0   1000.00  1071.30       60.00  -11.30

gain is proceeds less cost, plus the loss that wash sales disallow; a lot not known is in no sum
```

A warning names the days, or the lots with their sums and first five refs:

| Code | What it says | What settles it |
| --- | --- | --- |
| `not_whole` | days that may lack lots | an export of their Lot Details, or of a longer period if they have none, since an export without a lot covers no day; or, if no holding closed on them, a complete History export from the last transaction before them on |
| `undated_rows` | an export has lots without a date, which are in no figure | another export of its days, then `schwabtx import -forget F…` of the first |
| `no_gain` | lots whose gain is not known | another export of their days, if Schwab has since filled in what this one lacks; else nothing |
| `not_in_newer` | lots that count, though a newer export of their day lacks them | an export of the days of each file that has the lot, which `schwabtx status L…` names; if it lacks the lot too, `schwabtx import -forget F…` of each of those files |
| `sources_differ` | lots that count, though your exports disagree about what they are lots of | `schwabtx edit K:… -same K:…`, if they are one security, as after a change of ticker; else `-differ`, which counts each and leaves the warning; `schwabtx status L…` shows how they disagree |
| `gain_differs` | lots whose export gives another gain | nothing: ours counts |
| `no_account` | the store holds no account | `schwabtx import` |

`-json` is as Income's, but with `terms` (each `term`: `short`, `long` or
`not_said`) for `months`, and with the figures `lots`, `lots_not_known`,
`proceeds`, `cost`, `disallowed_loss` and `gain`. The MCP tool
[`get_realized_gains`](mcp.md#the-tools) gives the same figures and warnings.

What could mislead: a day that an export covers is taken to have all its
lots. A loss closed in the 30 days before its export can still be disallowed,
so export those days again later. Income's net takes trade fees too, so net
and gains, added up, count them twice; that proceeds and cost are after them
in every export rests on [one sample](schwab-exports.md#the-realized-gainloss-export).
Cash in lieu that the API words as a dividend is in both reports until
`schwabtx edit T… -category sell`. The open profit or loss of what you hold
now is in `schwabtx positions`: do not add the two, which are of different
moments. For a tax return, Schwab's Form 1099-B counts, not this.

## Backup and restore

`schwabtx store backup FILE` copies the store, as of its last commit, to a
new file readable only by you, while other processes go on reading and
writing it. FILE must not exist, and must not be one of the store's files.

`schwabtx store restore BACKUP` replaces what the store holds with what the
backup holds:

```
$ schwabtx store restore -dry-run history-backup.db
the store held 3 accounts, 14 API transactions, 18 snapshots, 4 imported files, 7 decisions, 12 price reads
the backup holds 3 accounts, 14 API transactions, 18 snapshots, 4 imported files, 5 decisions, 8 price reads
nothing was changed (-dry-run)
$ schwabtx store restore history-backup.db
warning: restored the store from /home/you/history-backup.db (taken 2026-11-12T12:40:43.143Z); what was recorded since is gone
the store held 3 accounts, 14 API transactions, 18 snapshots, 4 imported files, 7 decisions, 12 price reads
it now holds 3 accounts, 14 API transactions, 18 snapshots, 4 imported files, 5 decisions, 8 price reads
```

The counts are of the evidence that a restore replaces: the accounts,
Schwab's transactions, the snapshots, the imported files, your decisions
and the reads of price history, whose candles Schwab may not serve again
as they were once it adjusts its history.

The backup is read first: it must be a schwabtx store, sound, and not
written by a newer `schwabtx`; one of an older schema or rules is brought up
to date in a private copy first. Then SQLite's backup interface copies it
into the store in one write: SQLite first takes in whatever the store's own
`-wal` holds, then replaces the content, and other processes' connections
stay valid and see the restored content. `restore` makes the store when it
is missing.

**A damaged store.** A store that SQLite cannot read is refused with what to
do:

```
error: PATH is damaged or not an SQLite file: move history.db, history.db-wal and history.db-shm aside together (never the first alone: the others may hold its last changes), then schwabtx store restore BACKUP (PATH.schema*.bak, or one from schwabtx store backup), or start a new store
```

Move the three files aside together, into a folder of their own, then
`schwabtx store restore BACKUP`, which makes a new store and fills it.

## Privacy

The store holds full account numbers and your whole history: it is made
readable only by you, and so is every export and backup. What it shows is
masked:

- **Account numbers** show as `...` and their last three digits, as Schwab
  shows them (`...135`), in every command's output, every view and every
  export, and the full number only with `-show-accounts` (`status`,
  `export`) or `-raw`.
- **Free text** that Schwab, a file or you wrote (descriptions, nicknames,
  security names from files and positions, a file's name, notes, Schwab's
  error text) is masked by pattern when it is stored: every run of 8 or more
  digits, with up to three spaces or one dash between groups of them,
  becomes `...` and its last three digits. `JOURNAL TO 12345678` reads
  `JOURNAL TO ...678`, and a check number of six digits stays. A date
  written with dashes holds 8 digits and is masked too: Bank Interest's
  period `021524-031424` reads `...424`, as in the walk-through; the
  transaction's own day, and its raw JSON, keep it.
- **Identifiers** are never masked, and none can be an account number:
  refs, Schwab's activity, order, position and instrument IDs, CUSIPs,
  `ItemIssueId`s, hashes, dates, amounts, and numbers from Schwab's JSON.
  A Realized lot's Opened Date and Term as the file writes them are free
  text, masked.
- **A file's symbols** are kept as the file writes them, in every column
  that shows a symbol and in the `s:FILE:SYMBOL@DATE` key made from one,
  since a symbol may be a CUSIP of 9 digits that matching and grouping
  read. Schwab writes no account number there; one a file wrote there
  would show in full.
- **`schwabtx prices`** sends Schwab only tickers and `$` indexes that
  masking leaves as they are, never a CUSIP, an option's symbol or a file's
  symbol of digits, and its output holds no account number.
- **No view** reads an account number, raw JSON, a file's name or its bytes.
  Every view column is free text or an identifier ([The views](#the-views)
  says which). The tests hold every view to it: SQLite's authorizer shows
  that no view reads those columns, and a store filled from every source,
  with numbers planted in every kind of free text, holds none of them in
  any cell of any view.

Schwab's account numbers have 8 digits. `store check` and `status` warn of
one that does not (`A3's number has 7 digits: text that holds it is not
masked; please report it`), since the pattern would miss it.

## The views

The views are what milestones 3 and 4 read, and what `export` writes. They
use the units above. `account` is the masked number; join accounts on
`account_id`, never on a label, since nicknames and last digits need not be
unique. Entries are named by `ref` and snapshots by `snapshot_id`, which
derivations and rebuilds keep. A security is named by its `security_key`,
its least key, which stays the same while the evidence does but changes
when new evidence joins two securities (a position's CUSIP key meets a
transaction's instrument ID); join on keys through `security_keys`, which
maps every key ever seen to today's `security_key`.

Each column is `free`, text masked when it was stored, or `id`, which cannot
hold an account number.

A `history.Reader` reads these views and, beside them, only columns of the
tables that hold no account number: the store's versions, which files are set
aside, when you said that one is complete, each entry's
status, which files are filtered; for `Reader.Income`, `Reader.Gains` and
`Reader.ValuationInput`, your decisions and the securities with their keys
and names; for `Reader.Gains`, the closed lots, their flags and the exports
that hold them; and for `Reader.ValuationInput`, the entries' flags and
quantities, the snapshots' fields and positions, and the price evidence. It
reads the accounts' full numbers in one read of its own, for a program that
masks them.
`Reader.Ledger` is the paged read of the ledger: newest first, by day, time,
ref and account, which is a total order, since a ref is unique within an
account only, so that a page that starts after the last row of the one
before repeats and skips no row.
It chooses in the same read transaction which accounts it reads: one
marked `IfWhole` only when its `api` and `file` coverage, merged where runs
meet or overlap, holds every day asked, and any other whatever its
coverage. It gives the totals per category of the counted rows that the
query matches in the accounts it reads, over every page, and, of every
account that the query lists, read or not, its coverage of the days asked,
its last read and what waits for you.
`history.DeriveAPIEntries` derives, by the ledger's own rules, what the store
would derive of a read of transactions that it has not recorded: each row's
ref, category, amount, fees, quantity, price, symbol and the rules' flags,
before pairing, matching and your decisions.

### `accounts`

One row per account.

| Column | Kind | What it holds |
| --- | --- | --- |
| `account_id` | id | the account's number in the store |
| `ref` | id | `A` and `account_id` |
| `account` | id | the masked number |
| `nickname` | free | its nickname on schwab.com, from your preferences |
| `account_type` | id | CASH or MARGIN, from its latest snapshot |
| `kind` | free | your `-kind` (taxable, ira, roth, ...) |
| `primary_account` | id | 1 for the primary account of your preferences |
| `lot_method` | id | its lot selection method, from your preferences |
| `hash` | id | its latest account hash |
| `first_seen_at` | id | when the store first met it |
| `last_seen_at` | id | when the store last met it |
| `not_shared_since` | id | when Schwab stopped listing it |
| `used` | id | 1 when anything of it is in the store (transactions, snapshots, a file not set aside, hashes) |

### `securities`

One row per security.

| Column | Kind | What it holds |
| --- | --- | --- |
| `security_key` | id | its least key |
| `definite` | id | 1 when one of its keys is Schwab's id (`i:`, `c:` or `x:`) |
| `asset_type` | id | EQUITY, OPTION, COLLECTIVE_INVESTMENT, ... |
| `type` | id | Schwab's finer type (COMMON_STOCK, VANILLA, ...) |
| `symbol` | id | its latest symbol |
| `cusip` | id | its latest CUSIP |
| `description` | free | its latest name |
| `put_call` | id | an option's PUT or CALL |
| `strike` | id | an option's strike |
| `expiration_day` | id | an option's expiration |
| `multiplier` | id | an option's multiplier |
| `underlying_symbol` | id | an option's underlying |
| `underlying_key` | id | the underlying's `security_key` |
| `first_seen_at` | id | when one of its keys was first seen |
| `last_seen_at` | id | when one of its keys was last seen |

### `security_names`

One row per name a key of a security has had: a symbol, a CUSIP or a
description.

| Column | Kind | What it holds |
| --- | --- | --- |
| `security_key` | id | the security's key |
| `key` | id | the key that had the name |
| `kind` | id | `symbol`, `cusip` or `description` |
| `value` | free | the name: free text when `kind` is `description` |
| `seen_in` | id | where it was seen: an API transaction, a position or a file |
| `first_seen_at` | id | when it was first seen |
| `last_seen_at` | id | when it was last seen |

### `security_keys`

One row per key ever seen.

| Column | Kind | What it holds |
| --- | --- | --- |
| `key` | id | the key |
| `security_key` | id | the security that holds it now |

### `entries`

One row per entry: each API transaction, and each transaction of History
files, counted or not.

| Column | Kind | What it holds |
| --- | --- | --- |
| `ref` | id | `T…` or `C…` |
| `account_id` | id | its account |
| `account` | id | the account's masked number |
| `source` | id | `api` or `file` |
| `day` | id | the day it happened on |
| `posted_date` | id | a file transaction's posted date |
| `time` | id | an API transaction's time |
| `kind` | free | Schwab's type, or the file's Action: free text when `source` is `file` |
| `description` | free | Schwab's description, or the file's |
| `amount_cents` | id | the net amount: cash in positive |
| `fees_cents` | id | the fees, positive |
| `gross_cents` | id | the amount before fees (amount plus fees) |
| `quantity_micros` | id | shares or contracts, positive when bought |
| `quantity_as_of` | id | the export date of the row whose quantity is shown, for a file transaction |
| `price` | id | the price per share |
| `symbol` | id | its symbol (a dividend's is after `~`) |
| `security_key` | id | its security |
| `category` | id | its category |
| `category_rule` | id | the rule that booked it, or `user` |
| `pair_kind` | id | `journal`, `sweep` or `reversal` when paired |
| `pair_ref` | id | the entry it is paired with |
| `pair_account_id` | id | that entry's account |
| `counted` | id | 1 when it counts |
| `counted_why` | id | why (see [Counting](#counting-each-transaction-once)) |
| `flags` | id | its flags' codes, comma-separated |
| `matched_with` | id | the refs it is linked to, comma-separated |

### `ledger`

The counted entries, with the columns a calculator reads.

| Column | Kind | What it holds |
| --- | --- | --- |
| `ref` | id | as in `entries` |
| `account_id` | id | as in `entries` |
| `account` | id | as in `entries` |
| `source` | id | as in `entries` |
| `day` | id | as in `entries` |
| `time` | id | as in `entries` |
| `kind` | free | as in `entries`: free text when `source` is `file` |
| `description` | free | as in `entries` |
| `amount_cents` | id | as in `entries` |
| `fees_cents` | id | as in `entries` |
| `gross_cents` | id | as in `entries` |
| `quantity_micros` | id | as in `entries` |
| `quantity_as_of` | id | as in `entries` |
| `price` | id | as in `entries` |
| `symbol` | id | as in `entries` |
| `security_key` | id | as in `entries` |
| `category` | id | as in `entries` |
| `pair_kind` | id | as in `entries` |
| `pair_ref` | id | as in `entries` |
| `pair_account_id` | id | as in `entries` |
| `flags` | id | as in `entries` |

### `transactions`

One row per API transaction.

| Column | Kind | What it holds |
| --- | --- | --- |
| `ref` | id | `T…` |
| `account_id` | id | its account |
| `account` | id | the account's masked number |
| `activity_id` | id | Schwab's activity ID |
| `time` | id | Schwab's `time` |
| `trade_day` | id | the New York date of its trade date |
| `settlement_day` | id | its settlement date |
| `type` | id | Schwab's type |
| `status` | id | Schwab's status |
| `sub_account` | id | CASH or MARGIN |
| `description` | free | Schwab's description |
| `net_cents` | id | its net amount |
| `order_id` | id | Schwab's order ID |
| `position_id` | id | Schwab's position ID |
| `qualified_dividend` | id | Schwab's `qualifiedDividend` |
| `category` | id | its category |
| `category_rule` | id | the rule that booked it |
| `symbol` | id | its symbol |
| `security_key` | id | its security |
| `quantity_micros` | id | its security legs' quantity |
| `price` | id | its price |
| `gross_cents` | id | its amount before fees |
| `fees_cents` | id | its fees |
| `revisions` | id | how many revisions it has had |
| `gone_since` | id | when a complete read first left it out, while it is gone |
| `first_seen_at` | id | when the store first met it |
| `first_seen_by` | id | `api`, or `file` for a `-json` file, whose `first_seen_at` is when you imported it |
| `latest_seen_at` | id | when a read last returned it |
| `counted` | id | 1 when it counts |
| `counted_why` | id | why |
| `flags` | id | its flags' codes |

### `revisions`

One row per revision of an API transaction.

| Column | Kind | What it holds |
| --- | --- | --- |
| `ref` | id | the transaction's ref |
| `account_id` | id | its account |
| `seq` | id | the revision's number, from 1 |
| `first_seen_at` | id | when it was first seen |
| `last_seen_at` | id | when it was last seen |
| `first_seen_by` | id | `api` or `file` |
| `changed` | id | the key paths that changed from the revision before, as JSON |

### `legs`

One row per leg: each API leg, and the legs made for file transactions. A
file transaction with a quantity has its security as leg 0 and its fees, if
any, as leg 1; one without has one cash leg holding its amount, as an API
cash row does. The legs add up to the transaction's net amount in two ways:
on a transaction with a security leg, the legs' `cost_cents` sum to it; on
a cash-only one (a dividend, interest, a deposit, a wire, a journal), every
`cost_cents` is 0 and the CURRENCY legs' `cash_cents` sum to it.

| Column | Kind | What it holds |
| --- | --- | --- |
| `ref` | id | the transaction's ref |
| `account_id` | id | its account |
| `account` | id | the account's masked number |
| `day` | id | the transaction's day |
| `time` | id | the transaction's time |
| `source` | id | `api` or `file` |
| `leg` | id | the leg's number |
| `asset_type` | id | its instrument's asset type; CURRENCY for cash |
| `symbol` | id | its instrument's symbol |
| `security_key` | id | its security |
| `instrument_id` | id | Schwab's instrument ID |
| `item_issue_id` | id | a History JSON row's `ItemIssueId` |
| `quantity_micros` | id | a security leg's shares or contracts |
| `cash_cents` | id | a cash leg's amount |
| `cost_cents` | id | the leg's cost: on a transaction with a security leg, the legs' `cost_cents` sum to the net amount; on a cash-only transaction it is 0, and the CURRENCY legs' `cash_cents` sum to it |
| `price` | id | a security leg's price |
| `fee_type` | id | a fee leg's type |
| `position_effect` | id | OPENING or CLOSING |
| `put_call` | id | an option's PUT or CALL |
| `strike` | id | an option's strike |
| `expiration_day` | id | an option's expiration |
| `multiplier` | id | an option's multiplier |
| `underlying_symbol` | id | an option's underlying |
| `txn_symbol` | id | the transaction's symbol, which no cash leg carries |
| `txn_security_key` | id | the transaction's security |
| `quantity_as_of` | id | as in `entries` |
| `category` | id | the transaction's category |
| `counted` | id | 1 when the transaction counts |

### `file_transactions`

One row per transaction of History files, shown as the newest export that
holds it writes it.

| Column | Kind | What it holds |
| --- | --- | --- |
| `ref` | id | `C…` |
| `account_id` | id | its account |
| `account` | id | the account's masked number |
| `posted_date` | id | the date the row was posted |
| `asof_date` | id | its "as of" date |
| `event_date` | id | the as-of date, else the posted date |
| `action` | free | the Action |
| `symbol` | id | the Symbol |
| `description` | free | the Description |
| `quantity_micros` | id | the Quantity, signed |
| `quantity_as_of` | id | the export date of the row shown |
| `price` | id | the Price |
| `fees_cents` | id | Fees & Comm |
| `amount_cents` | id | the Amount |
| `item_issue_id` | id | a JSON row's `ItemIssueId` |
| `acctg_rule_cd` | id | a JSON row's `AcctgRuleCd` |
| `files` | id | how many files hold it |
| `security_key` | id | its security |
| `category` | id | its category |
| `category_rule` | id | the rule that booked it |
| `counted` | id | 1 when it counts |
| `counted_why` | id | why |
| `flags` | id | its flags' codes |

### `matches`

One row per file transaction and API transaction linked as one.

| Column | Kind | What it holds |
| --- | --- | --- |
| `file_ref` | id | the file transaction |
| `api_ref` | id | the API transaction |
| `account_id` | id | their account |
| `account` | id | the account's masked number |
| `method` | id | how: `exact`, `unique`, `fills`, `legs` or `user` |
| `score` | id | the score of a `unique` match |

### `snapshots`

One row per snapshot of an account.

| Column | Kind | What it holds |
| --- | --- | --- |
| `snapshot_id` | id | the snapshot's number |
| `ref` | id | `S` and `snapshot_id` |
| `account_id` | id | its account |
| `account` | id | the account's masked number |
| `fetched_at` | id | when Schwab's answer arrived |
| `market_date` | id | the session it stands for: the last closed when it was taken |
| `in_session_date` | id | the session it was taken during, if any |
| `source` | id | `file` (a snapshot file) or `sync` |
| `account_type` | id | CASH or MARGIN |
| `current_liquidation_cents` | id | the current liquidation value |
| `initial_liquidation_cents` | id | the initial liquidation value: the session's start |
| `aggregated_liquidation_cents` | id | `aggregatedBalance`'s liquidation value |
| `cash_cents` | id | the current cash balance |
| `positions` | id | how many positions |
| `flags` | id | its flags' codes |

### `balances`

One row per balance figure of a snapshot.

| Column | Kind | What it holds |
| --- | --- | --- |
| `snapshot_id` | id | the snapshot |
| `account_id` | id | its account |
| `account` | id | the account's masked number |
| `fetched_at` | id | when it was taken |
| `market_date` | id | the session it stands for |
| `in_session_date` | id | the session it was taken during, if any |
| `balance_set` | id | `initial`, `current`, `projected` or `aggregated` |
| `figure` | id | Schwab's name of the figure |
| `value_as_sent` | id | the value as Schwab sent it |
| `value_cents` | id | the value in cents, when exact or rounded |

### `positions`

One row per position of a snapshot.

| Column | Kind | What it holds |
| --- | --- | --- |
| `snapshot_id` | id | the snapshot |
| `account_id` | id | its account |
| `account` | id | the account's masked number |
| `fetched_at` | id | when it was taken |
| `market_date` | id | the session it stands for |
| `in_session_date` | id | the session it was taken during, if any |
| `position` | id | the position's place in Schwab's answer, from 0 |
| `security_key` | id | its security |
| `asset_type` | id | its asset type |
| `symbol` | id | its symbol |
| `cusip` | id | its CUSIP |
| `description` | free | its description |
| `long_micros` | id | the long quantity |
| `short_micros` | id | the short quantity |
| `settled_long_micros` | id | the settled long quantity |
| `settled_short_micros` | id | the settled short quantity |
| `average_price` | id | Schwab's average price |
| `market_value` | id | its market value |
| `long_open_pl` | id | Schwab's open profit or loss of a long position |
| `short_open_pl` | id | Schwab's open profit or loss of a short position |
| `cost_basis` | id | its cost: market value less open profit, or for a short position its proceeds |
| `maintenance` | id | Schwab's maintenance requirement |
| `day_pl` | id | Schwab's profit or loss of the day, which is not to be trusted (see [the API notes](schwab-api.md#positions-and-balances)) |

### `sessions`

One row per NYSE session in the span of the snapshots.

| Column | Kind | What it holds |
| --- | --- | --- |
| `date` | id | the session's date |
| `open_at` | id | when it opened |
| `close_at` | id | when it closed |
| `early` | id | 1 for an early close |
| `verified` | id | 1 when its year has been checked against NYSE's published calendar |

### `snapshot_gaps`

One row per session between an account's first and last snapshot that no
snapshot taken after its close stands for.

| Column | Kind | What it holds |
| --- | --- | --- |
| `account_id` | id | the account |
| `account` | id | its masked number |
| `market_date` | id | the session |

### `coverages`

One row per run of days that a source covers for an account (see
[Coverage](#coverage)).

| Column | Kind | What it holds |
| --- | --- | --- |
| `account_id` | id | the account |
| `account` | id | its masked number |
| `source` | id | `api`, `api_file`, `file`, `file_unknown`, `file_filtered`, `realized` or `snapshot` |
| `from_date` | id | the first day |
| `to_date` | id | the last day |

### `files`

One row per imported file.

| Column | Kind | What it holds |
| --- | --- | --- |
| `ref` | id | `F…` |
| `account_id` | id | the account it is for; none for a `-json` file, whose rows name theirs |
| `account` | id | the account's masked number |
| `kind` | id | `history_csv`, `history_json`, `realized_csv` or `api_json` |
| `label` | free | its name, masked |
| `layout` | id | the layout it was read as |
| `imported_at` | id | when it was imported |
| `exported_at` | id | when schwab.com exported it, from its content or its name |
| `covers_from` | id | the first day it covers |
| `covers_to` | id | the last day it covers |
| `coverage_source` | id | where its range came from: `stated`, `user`, `rows` or, for a `-json` file, `api_rows` |
| `completeness` | id | `complete`, `filtered` or `unknown` |
| `complete_by` | id | what established it: `you`, `api` or `file` |
| `lacks_rows` | id | how many rows it lacks in a filter's shape |
| `row_count` | id | how many rows it holds |
| `forgotten` | id | 1 when it is set aside |
| `warnings` | id | its flags' codes |

### `realized_lots`

One row per closed lot of Realized Gain/Loss files, shown as the newest
export writes it.

| Column | Kind | What it holds |
| --- | --- | --- |
| `ref` | id | `L…` |
| `account_id` | id | its account |
| `account` | id | the account's masked number |
| `symbol` | id | Symbol |
| `name` | free | Name |
| `security_key` | id | its security |
| `closed_date` | id | Closed Date |
| `opened_date` | id | Opened Date, when it is a date |
| `opened_text` | free | Opened Date as written, masked |
| `quantity_micros` | id | Quantity |
| `proceeds_cents` | id | Proceeds |
| `cost_basis_cents` | id | Cost Basis (CB) |
| `gain_cents` | id | Gain/Loss ($) |
| `lt_gain_cents` | id | Long Term Gain/Loss |
| `st_gain_cents` | id | Short Term Gain/Loss |
| `term` | free | Term, masked |
| `wash_sale` | id | Wash Sale?, as 1 or 0 |
| `disallowed_loss_cents` | id | Disallowed Loss |
| `unadjusted_cost_cents` | id | Unadjusted Cost Basis |
| `txn_cost_basis_cents` | id | Transaction Cost Basis |
| `txn_gain_cents` | id | Total Transaction Gain/Loss ($) |
| `versions` | id | how many versions the exports show |
| `files` | id | how many files hold it |
| `flags` | id | its flags' codes |

### `flags`

One row per flag raised.

| Column | Kind | What it holds |
| --- | --- | --- |
| `code` | id | its code (see [Flags](#flags)) |
| `severity` | id | `attention` or `info` |
| `meaning` | id | what the code means |
| `detail` | free | what in particular |
| `subject_ref` | id | what it is on |
| `account_id` | id | that thing's account |

### `reads`

One row per read of Schwab's API, or of a `-json` file, without its error
text.

| Column | Kind | What it holds |
| --- | --- | --- |
| `read_id` | id | the read's number |
| `endpoint` | id | what it read, or `file` |
| `account_id` | id | the account read |
| `window_start` | id | the window's start, as sent |
| `window_end` | id | the window's end, as sent |
| `all_types` | id | 1 when it asked for every type |
| `symbol` | id | the symbol it asked for |
| `sent_at` | id | when the request was sent |
| `answered_at` | id | when the answer came |
| `outcome` | id | how it ended |
| `http_status` | id | the HTTP status |
| `row_count` | id | how many rows came back |
| `capped` | id | 1 when it came back with 3000 rows |
| `complete` | id | 1 when it can show a row gone |

### `prices`

One row per candle of each symbol as its basis read served it (see
[Prices](#prices)): each day that read asked for and did not leave out, at
the latest figures recorded up to it.

| Column | Kind | What it holds |
| --- | --- | --- |
| `symbol` | id | the symbol asked for |
| `day` | id | the day of the candle's session |
| `open` | id | its open, as Schwab sent it; none where it sent none |
| `high` | id | its high |
| `low` | id | its low |
| `close` | id | its close, adjusted for every split Schwab had applied when it answered the basis read |
| `volume` | id | its volume |
| `stamp_ms` | id | its datetime as Schwab sent it, in Unix milliseconds |
| `basis_read` | id | `P…`, the symbol's basis read |
| `basis_at` | id | when Schwab answered the basis read |
| `first_served_by` | id | `P…`, the first read that served these figures |

### `price_reads`

One row per read of a symbol's daily price history, without its error
text.

| Column | Kind | What it holds |
| --- | --- | --- |
| `ref` | id | `P…` |
| `symbol` | id | the symbol asked for |
| `first_day` | id | the first day asked for |
| `last_day` | id | the last day asked for |
| `sent_at` | id | when the request was sent |
| `answered_at` | id | when the answer came |
| `outcome` | id | `answered`, `refused` or `failed` |
| `http_status` | id | the HTTP status |
| `answered_symbol` | id | the answer's symbol, when it is not the one asked for |
| `empty` | id | 1 when Schwab said the answer is empty |
| `candles` | id | how many candles it kept |
| `unclosed` | id | how many of its candles were of sessions not closed when Schwab answered |
| `outside` | id | how many were of days it did not ask for |
| `problems` | id | how many problems its answer had |

## How the open questions stay open

The [open questions](ROADMAP.md#open-questions) do not block the store:
whichever way each falls, what it holds now stays right, and an answer is a
new version of the rules and a rebuild.

| Question | Why nothing is lost or wrong now |
| --- | --- |
| how far back the API serves; old windows refused or empty | every read and its outcome is kept; the API's coverage starts at the oldest row, not at an empty window |
| evening and overnight fills' trade date | time and trade date are kept as sent; matching allows a day either way |
| whether `symbol=` keeps dividends | a read with a symbol is never complete; a dividend's symbol is taken from after its `~` |
| whether account hashes are stable | the account number is the key; hashes are kept with their times |
| how expirations, assignments and corporate actions show up | such rows are `other`, flagged `awaits_probe`, with overrides; file actions are hints |
| whether rows change, go or come late | revisions with their raw JSON and changed paths; absences kept as evidence; lateness is first seen less time, over rows an API read saw first |
| how windows' bounds work | windows are stored as sent; the gone rule's margins are wide and versioned |
| cancellations: a status, a gone row or a reversing row | all three are kept apart: a revision, `gone` (not counted), a `reversal` pair |
| whether an export merges an order's fills | the matcher links one row to several fills (`fills`) or one to one |
| which date the API gives rows "as of" in an export | matching allows days either way |
| whether `ItemIssueId` is the API's instrument ID | each is a key of its own; they join only through symbols |
| export caps and empty files | warnings that clip coverage; counts unaffected |
| filtered exports | counts unaffected; completeness established, never assumed |
| TD Ameritrade-era rows in the API | they link if there; else they count from the file, flagged `tda_history` |
| quantities restated after splits | linked on amount and day, flagged `differs_from_api` |
| whether, and when, price history is adjusted for splits and dividends | each set of figures a candle has had is kept, with the read that first served it; how two reads' closes differ is worked out, never stored |

## Rules for future migrations

The store has had two schemas. Schema 2 adds the evidence of
[prices](#prices), three tables and two views, and changes nothing else,
so nothing is derived again. A `schwabtx` of schema 2 backs a store of
schema 1 up and brings it to schema 2 the first time it opens it (see
[Opening and writing](#opening-and-writing)); until then the MCP server,
which reads with `history.OpenReader`, refuses the store as one that an
older `schwabtx` last brought up to date, and an older `schwabtx` refuses a
store of schema 2. Update every `schwabtx` that uses the store, the one
your scheduled task runs included.

- The schema's version is SQLite's `user_version`; migrations are numbered
  SQL files, each with an optional Go step, applied in one write after a
  backup beside the store.
- Evidence tables change only by adding a column, or by a copy that keeps
  every row. Derived tables may be dropped and made again, which makes the
  next open rebuild.
- A table that must be rebuilt follows SQLite's twelve steps, with foreign
  keys off on the writer connection outside the transaction and a
  `foreign_key_check` before the commit.
- A new version of the cut form may only merge runs of revisions, never
  split them: a run keeps only its first raw JSON.
- No downgrades: restore the backup made before the migration.

## Tests and their time

The store's tests run on copies of a store made once per test binary, each
in its own folder, in parallel: an empty one; for the `Reader`'s tests one
of 28 entries, which the first of them makes; and the demo store of the
exports' review, which the first test that reads it makes. Most of the
derivation is a pure function and is tested without SQLite. SQLite is about
20 to 40 times slower under the race detector, so the tests are held to a
budget on CI's 4-CPU runners, under `-race`. Each figure of the table was
measured on 2026-12-03, unless its row gives another day, on one 4-vCPU
Linux machine, under `-race` with go1.26.0, one `go test` at a time. A range
of 2026-12-03 holds the runs of that day, at the code of that day, that were
taken to time it, for the table or in a review of it, not those that only
tested a change of the code, and says how many runs it covers; and a figure
"before the series" is of the code before schema 2's prices and the
valuation's series came in, measured in turn with some of the rest. A figure
of a later day, which its row gives, is of the code at the commit that added
the tests or the runs that it times, in turn with the code before that
commit where the row gives a figure against it: a test that a later commit
changed may take another time here. The whole run was taken with
`-shuffle=on`, as CI and `make check` take it, and `internal/history` under
`ulimit -v 9000000` in the runs that its row says. Other work on the machine
moved each figure from run to run, the longer ones by several seconds, so
that runs an hour apart may differ by more than the code does: a range is
what those runs gave, not a bound. A package's figure is the time that `go
test` gives it, and a test's the time that `go test -v` gives it; but `-v`
gives a test whose subtests run side by side without them, so the figure of
such a test is that of its test binary, run with that test alone, less the
binary's time with no test to run, about 1.06 s, most of it the race
detector's wait as the binary exits. A test run alone also makes the stores
that, in its package, it shares with the other tests that read them.

| Package | Budget | Measured (2026-12-03 unless the row says, 4 vCPU, `-race`, go1.26.0) |
| --- | --- | --- |
| `internal/history` | 45 s of wall time | 44.9 to 54.1 s, 18 runs, over the budget in 17 of them; before the series, 43.9 to 52.1 s, 5 runs in turn with 9 of the 18, over it in 3. Of those 9, the first 4 took 45.9 to 47.8 s, against 43.9 to 46.2 s before the series, 3 runs, about 2 s more; the other 5, an hour and a half later, 49.1 to 53.0 s, against 50.9 to 52.1 s, 2 runs, where a difference of 2 s would not show, as the machine then gave each run more CPU time, 140 to 149 s of `go test` and the test binary together against 131 to 136 s, and 141 to 142 s against 124 to 127 s before the series. The other 9 were taken under `ulimit -v 9000000`, as those 9 were not: 5 took 45.8 to 54.1 s, and 4 later still 44.9, 47.3, 49.0 and 53.6 s, of which 44.9 s is the one run under 45 s. Its tests of prices, of schema 2's migration and of `ValuationInput`, and `TestDecide`'s cases of an account's start and end and of a key's worthless day, came in between. Until the package is back under 45 s, a store test added to it must save as much time elsewhere in it. Each alone, 2 runs: `TestDecide` 1.39 to 1.43 s, `TestMigrateToSchema2` 2.28 to 2.34 s, `TestValuationInput` 2.36 to 2.49 s, and `TestValuationInputJoinsByID` 3.69 to 3.96 s, past 3 s, since alone it makes the demo store that it reads. A benchmark's read added to `TestValuationInput` a read of the prices of a symbol that no row names, a benchmark in its four reads of the input, and two refused calls, which read nothing. Measured on 2026-12-24 on another machine of 4 vCPU, with go1.27.5, while its load average was 0.8 to 1.0, in turn with the code before it, 6 runs of each, the test took 2.63 to 3.43 s alone, against 2.52 to 3.42 s, past 3 s in 3 runs of each, as alone it makes the store that it reads; and the package, under `ulimit -v 9000000`, 45.66 and 47.22 s, against 52.19 and 44.83 s, 2 runs of each in turn. The review of that read added to the test a fifth read of the input, of ...783 with the benchmark VTI, after one write of a position's asset type: on that machine the same day, while its load average was 1.5 to 2.6, in turn with the code before it, the test took 2.99 to 3.40 s alone, against 2.61 to 3.30 s, 6 runs of each, past 3 s in 5 runs and in 3; and the package, under `ulimit -v 9000000`, 47.00 and 46.02 s, against 50.50 and 46.09 s, 2 runs of each |
| `internal/history`'s `Reader` tests (`reader_test.go`, and the `Reader`'s reads in `TestViewsHoldNoAccountNumber`) | within the package's 45 s | over the budget, as the package with them, the 18 runs of the row above, took 44.9 to 54.1 s, over its 45 s in 17 of them; without them it took 43.5 to 47.4 s, 8 runs, over 45 s in 4 of them, each under `ulimit -v 9000000`. They add a few seconds of wall time and of CPU time on average. In three sets of runs taken close together, with them and without, the package took on average 46.98 s against 44.23 s, 4 runs and 3, 51.12 s against 45.97 s, 4 runs of each under `ulimit -v 9000000`, and 47.06 s against 45.99 s, 3 runs and 1, under it as well: 2.75, 5.15 and 1.07 s more with them. In the two sets that measured it, `go test` and the test binary together took 7.1 and 15.3 s more CPU time with them on average, 131 to 136 s against 124 to 128 s, 3 runs of each, and 133 to 151 s against 126 to 131 s, 4 of each. The runs without them skipped `reader_test.go`'s 19 tests; `TestViewsHoldNoAccountNumber`, whose reads of the `Reader` cannot be skipped apart from the rest of it, ran in both |
| `cmd/schwabtx`, the store's commands' tests | 15 s, run one after another, and under 3 s more for the commands that value each day (`TestPrices`, `TestValues` and `TestValuesDemo`) | The store's commands' tests, those of `store_test.go`, `flows_test.go` and `export_test.go`, which run one after another, took 19.97 to 20.33 s, 5 runs: over the budget, as they were before the series, 16.89 to 17.35 s, 2 runs in turn with 3 of the 5; of the 2.6 to 3.4 s that they grew by, 1.1 to 1.5 s is `TestStoreCommandsMaskNumbers`' and 0.6 to 1.0 s `TestClassifyOverride`'s, whose five runs of `edit -start` and `-end` came in with the series. `TestPrices`, `TestValues` and `TestValuesDemo`, run one after another without the rest, took 9.2 to 10.5 s, 7 runs: over the 3 s more. Each alone: `TestPrices` 2.08 to 2.27 s, 6 runs; `TestValues` 4.16 to 4.78 s, 8 runs, of which `-v` gives only the part before its subtests, 1.3 to 1.9 s in the 18 runs whose `-v` output was kept; and `TestValuesDemo` 3.65 to 4.08 s, 6 runs: the two over the 3 s of one test as well. Building the stores is a part of it, in two of those runs, which timed each run of `schwabtx`: `TestValues`' two stores, through `import` and `prices`, 1.35 to 1.39 s, and the demo store, with a key decided worthless, 2.34 to 2.47 s; the rest is the runs of `values`, 28 in `TestValues` and 6 in `TestValuesDemo`, side by side, each a check of what one form of the command prints. One store for the two tests would save at most the 1.4 s of building `TestValues`' two, and leave the three at about 8 to 9 s, over the 3 s still, while it changed what each holds, the consistent store's rebuilt and exact days and the demo store's; and cutting runs would cut checks. So each builds its own and keeps its runs, and the two stay over. `TestStoreCommandsMaskNumbers` took 3.65 to 4.07 s in the package, 5 runs, and 3.81 to 4.54 s alone, 12 runs, against 2.55 to 2.56 s in it, 2 runs, and 2.82 to 3.19 s alone, 4 runs, before the series, taken in turn with some of those, past 3 s alone in 2 of the 4: over the 3 s of one test. The series added to it seven runs of `schwabtx` that open the store, the four of `values`, the two of `edit -worthless` and the refused `edit K:`…, 1.07 to 1.16 s together, and `-start` and `-end` to its `edit A1`. Each run of a store command takes 0.08 to 0.36 s under `-race`, most of it opening the store, as a run refused once it has opened the store shows at 0.08 to 0.14 s; and each run is a check that what one command prints holds no account number. The ten runs that then only read the store, run side by side, saved only about 0.5 s, 3.58 to 3.73 s alone, 3 runs, since each took about three times as long beside the others; so the test keeps its runs, one after another, and stays over. The package without `TestSnapshotScripts` took 40.51 to 44.61 s, 7 runs, against 31.31 to 31.61 s before the series, 2 runs in turn with 3 of the 7; `TestSnapshotScripts` fails on that machine, whose first `rm` on PATH is a wrapper that does not run in the scripts' environment. `schwabtx perf` added 8 runs of `perf` to `TestValues`, side by side with its 28 of `values`, and 2 to `TestStoreCommandsMaskNumbers`: `perf -from`, which makes eleven runs of it that only read the store, and `perf -to` with an account number, refused before it opens the store. Each is a check, of what one form of `perf` prints or that what it prints holds no account number, so each stays, and the two tests stay over. Measured on 2026-12-14, while the machine's load average was 0.6 to 1.4, in turn with the code before those runs, 3 runs of each unless the figure says: `TestValues` alone, with the first 6 of its runs of `perf`, 4.59 to 4.69 s, against 3.91 to 4.14 s, 0.5 to 0.7 s more, each less the binary's 1.06 s with no test to run, and its runs of `perf`, alone in it, 0.25 to 0.55 s each, side by side; `TestPrices`, `TestValues` and `TestValuesDemo`, one after another, 11.26 to 11.35 s, against 10.59 to 10.77 s; `TestStoreCommandsMaskNumbers` alone 4.36 to 4.49 s, against 4.15 to 4.16 s, 0.2 to 0.3 s more, and 4.19 s in the package, 1 run; the store's commands' tests 22.09 to 22.18 s, against 21.95 to 22.45 s, 2 runs of each, where the difference does not show; and the package without `TestSnapshotScripts` 45.55 to 45.59 s, against 44.53 to 44.68 s, 2 runs of each, about 1 s more. `TestPerfFlags`, which runs `perf` with no store and on an empty one, took 0.47 s alone and 0.18 s in the package, and `TestPerfWriters`, which writes reports built by hand, 0.01 s. The last 2 runs of `TestValues`, `perf -to 2026-10-26` of every account and of ...135 given by its full number, which hold the accounts that the command of a period of no days names, came in after the rest: later the same day, while the load average was 1.4 to 1.9, `TestValues` alone took 4.88 to 5.08 s with them, against 4.69 to 4.90 s without, 5 runs of each in turn, 0.15 to 0.34 s more, each less the binary's 1.06 s; and `TestPerfWriters`, with its ninth report, still 0.01 s. `perf -json` added 4 runs of `perf` to `TestValues`, the golden of ...135 and 3 whose JSON is checked against what `perf.Of` gives of the store, each of which opens the store again to work that out, and 1 to `TestStoreCommandsMaskNumbers`, which makes twelve runs of it that only read the store; each is a check, so each stays, and the two tests stay over. Measured on 2026-12-14, while the machine's load average was 0.9 to 2.0, in turn with the code before them, 3 runs of each unless the figure says: `TestValues` alone 5.70 to 5.86 s, against 4.83 to 4.98 s, 5 runs of each, 0.7 to 1.0 s more, each less the binary's 1.06 s, of which its 3 runs checked against `perf.Of` took 0.68 to 0.84 s each, side by side, in 1 run with `-v`; `TestPrices`, `TestValues` and `TestValuesDemo`, one after another, 12.29 to 12.84 s, against 11.59 to 11.71 s; `TestStoreCommandsMaskNumbers` alone 4.62 to 4.66 s, against 4.39 to 4.52 s, 0.1 to 0.3 s more; the store's commands' tests 22.11 to 22.57 s, against 21.99 to 22.34 s, 2 runs of each, where the difference does not show; the package without `TestSnapshotScripts` 47.70 to 48.19 s, against 46.10 to 46.79 s, 2 runs of each, about 1.5 s more; and, 2 runs of each, `TestPerfFlags`, with `perf -json` on an empty store, 0.64 to 0.65 s alone, against 0.45 to 0.47 s, and `TestPerfWriters`, which writes each report as JSON too, 0.10 s, against 0.01 s. The final review of perf added to `TestPerfWriters` a tenth report, over exactly 365 days, and changed only the words of the other goldens; measured on 2026-12-14, while the machine's load average was 0.8 to 1.7, `TestPerfWriters` alone took 0.11 s, against 0.10 s at the code before it, 3 runs of each in turn, and the package without `TestSnapshotScripts` 45.12 to 45.84 s, 2 runs. `perf -benchmark` added 3 runs of `perf` to `TestValues`: VTI's block beside ...135; its `-json`, checked against what `perf.Of` gives, which opens the store again, and against docs/store.md; and SPY's, which the store never read. It added 1 run to `TestStoreCommandsMaskNumbers`, refused before it opens the store; to `TestPerfFlags` 6 refusals, which open no store, `perf -h` and a run on the empty store; and to `TestPerfWriters` six reports built by hand, each as JSON too. Each is a check, so each stays, and `TestValues` and `TestStoreCommandsMaskNumbers` stay over. Measured on 2026-12-24 on a machine of 4 vCPU, with go1.27.5, while its load average was 0.9 to 1.3, in turn with the code before them, each test binary run with only the tests named, under `ulimit -v 9000000`, and timed whole, 1.06 s of it the binary's with no test to run, 5 runs of each unless the figure says: `TestValues` 6.99 to 7.47 s, against 6.54 to 6.87 s, about 0.4 to 0.6 s more; `TestStoreCommandsMaskNumbers` 5.33 to 5.63 s, against 5.38 to 5.49 s, where the difference does not show; `TestPerfFlags` 1.82 to 1.95 s, against 1.67 to 1.68 s; `TestPerfWriters` 1.32 to 1.36 s, against 1.21 to 1.23 s; `TestPrices`, `TestValues` and `TestValuesDemo`, one after another, 12.31 to 14.10 s, against 11.98 to 12.90 s, 3 runs of each; the store's commands' tests 21.56 to 23.11 s, against 20.86 to 22.89 s, 3 runs of each, where the difference does not show; and the package without `TestSnapshotScripts` 47.94 and 51.84 s, against 46.20 and 48.44 s, 2 runs of each. Its review added two reports to `TestPerfWriters`, and no run to `TestValues`: measured the same day on a machine of 4 vCPU, with go1.27.5, while its load average was 1.4 to 1.8, in turn with the code before, timed as above, 5 runs of each, `TestPerfWriters` 1.34 to 1.38 s, against 1.29 to 1.39 s, and `TestValues` 6.89 to 7.75 s, against 6.83 to 7.47 s, where neither difference shows. Its final review added three reports to `TestPerfWriters`, over exactly 365 days and over 364: measured the same day, while the load average was 1.7 to 2.2, in turn with the code before, timed as above, 5 runs of each, `TestPerfWriters` 1.42 to 1.47 s, against 1.37 to 1.42 s |
| `internal/nytime`, `internal/nyse`, `internal/mask`, `internal/history/schwabfile` | 5 s together | 7.3 to 8.1 s together, 10 runs, over the budget in each: 9 of them run side by side, in 2.7 to 3.1 s of wall time, 7 of those 1.1 to 2.7 s each; and 1 run one package after another, 7.29 s. Before the series, 7.2 to 7.8 s, 7 runs in turn with 7 of the 10, over it as well, and the series changes none of the four |
| `internal/valuation`, whose tests are pure | 5 s | 4.43 to 5.18 s, median 4.77 s, 18 runs: over the budget in 4; earlier the same day, while the machine's load average was 1.9 to 3.5, 4.71 and 4.81 s, and its test binary, run by itself, 4.55 to 5.09 s, 8 runs, over it in 2; and 8.16 s for 2 runs in one test binary, with `-count=2`. Of it, 1.05 s is the test binary's time with no test to run, and `TestSoundness`'s 4 seeds took 3.28 to 3.68 s in the 3 runs with `-v`, since its truths draw every kind of instrument that the engine prices, splits, sweeps and exercises, and its perturbations the errors that its inventory lists, while every other test of the package runs beside it, on the CPUs that its last seeds leave idle; `TestSoundness` alone took 3.21 to 3.37 s, 3 runs, and the package 0.91 to 1.09 s without `-race`, 7 runs |
| `internal/perf`, whose tests are pure | 2 s | measured on 2026-12-14, while the machine's load average was 1.0 to 2.9: 1.30 to 1.40 s, 35 runs, 8 when the package came in, 7 with the cases that the review of it added, 1.33 to 1.40 s, 5 with those of `large_gap`, 1.30 to 1.34 s, 5 with those that the review of `large_gap` added, 1.33 to 1.34 s, 5 with those that its second review added, 1.34 to 1.37 s, and 5 with the two cases of a time-weighted return's last day that the final review of perf added, 1.33 to 1.36 s; of it, 1.05 s is the test binary's time with no test to run, 3 runs, and the rest its tests, of which `TestPct`, with its 10,000 rates drawn at random, took 0.21 to 0.22 s in the 4 runs with `-v`; and 0.05 to 0.06 s without `-race`, 6 runs. A benchmark's price return added the pure tests of `benchmark_test.go`, among them an oracle of 50 series held to the engine's time-weighted return: measured on 2026-12-24 on a machine of 4 vCPU, with go1.27.5, while its load average was 0.7 to 0.9, in turn with the code before it, 5 runs of each, 1.39 to 1.49 s, against 1.30 to 1.39 s, within the budget |
| `internal/mcpserver` | none of its own; it counts in the whole run's | 89.2 to 97.2 s, 7 runs, against 98.7 to 100.2 s before the series, 3 runs in turn with 3 of the 7. The series made the scan of its tests' output for account numbers run its patterns only over the lines that hold a planted number's digits, and the package, its new tests and all, takes less CPU time than before, of `go test` and the test binary together: 322 to 339 s, 4 runs, against 355 to 361 s, 3 runs. `TestNoAccountNumberLeaks`' cases with the backstop off, which run beside the rest of the package, took 8.8 to 49.7 s in it, 5 runs, against 12.1 to 50.9 s before the series, 3 runs, as the tests beside them left them the CPUs or not. Its slowest tests, each alone: `TestSizeCap` 13.9 to 14.5 s, 2 runs, of whose subtests, side by side in the package, `get_value_history` over 26 accounts and nine months took 3.23 to 3.63 s and in detail over 25 accounts 2.55 to 2.95 s, 5 runs; `TestNoAccountNumberLeaks` 8.2 to 10.4 s, 3 runs; `TestInstrumentSearchRefuses` 8.0 to 8.1 s, 2 runs; `TestMarketHoursPageAsksOneMore` 7.9 to 8.3 s, 2 runs; `TestValueHistoryIsSchwabtxValues` 6.3 to 7.6 s, 4 runs, of which, in the 2 runs of 7.33 to 7.56 s that timed them, making its three stores took 3.35 to 3.37 s; `TestCursorsAcrossANewHash` 5.8 s, 2 runs; `TestLoginErrors` 5.2 s, 2 runs; and `TestValueHistoryManyAccounts` 3.0 to 3.3 s, 4 runs, and 3.88 to 4.42 s in the package, 5 runs: each past 3 s. The series added `TestValueHistoryIsSchwabtxValues`, `TestValueHistoryManyAccounts` and those two subtests of `TestSizeCap`; alone, each of the two tests also makes the stores that it reads, which in the package the first test to read each makes. The others are older, and in the 3 runs of the package before the series each of them, or a subtest of it, took more than 3 s as well. `get_performance`, measured on 2026-12-23 on another machine of 4 vCPU, with go1.27.5, on which the package before it took 102.8 to 106.1 s, 3 runs, made it 122.2 to 127.9 s, 3 runs in turn with them, the third of each with `-v`, and its CPU time 447 to 465 s against 371 s, 2 runs of each; in the whole run, where it ran beside `internal/schwab`, it took 198.8 to 213.1 s against 193.4 to 199.9 s, 2 runs of each. Its tests, each alone there: `TestPerformanceIsSchwabtxPerf` 7.38 to 8.91 s, 3 runs, which makes the four stores that its 16 cases read and gives each case a server of its own, as `TestValueHistoryIsSchwabtxValues` does; `TestPerformanceAccounts` 3.83 to 3.96 s and `TestPerformanceArguments` 3.39 to 3.65 s, 3 runs, whose subtests run side by side, each with a server of its own, and of which, alone, making the full store and the first server takes about 2.5 to 2.8 s; `TestPerformanceOutlastsItsBudget` 3.16 to 3.28 s, 3 runs, as long as `TestValueHistoryOutlastsItsBudget`, whose body it shares, 3.24 to 3.79 s in turn with it, and 3.03 to 3.29 s, 2 runs, before; `TestPerformanceStopsAtEachStep` 2.79 to 3.04 s, 3 runs, over 3 s in 1, as `TestValueHistoryStopsAtEachStep`, whose body it shares, 2.70 to 2.79 s in turn with it, and 2.67 to 3.01 s, 2 runs, before; `TestPerformanceStoreGrows` 2.15 to 2.40 s and `TestPerformanceRowOf` 0.07 to 0.09 s, 3 runs each. In the package each of their subtests, and each of their tests that has none, took 0.07 to 2.22 s, 1 run with `-v`. It made `TestServerNeverWritesTheStore`, of the shared store, 3.87 to 4.05 s against 3.33 to 3.69 s, by one call of the tool over every account, and `TestStoreToolsPickAccounts` 2.07 to 2.26 s against 1.81 to 2.18 s, 3 runs each in turn. With the fixes of its review, timed on such a machine while it ran nothing else, each test alone, less the test binary's 1.06 to 1.12 s with no test to run, in turn with the build before them: `TestPerformanceCuts`, whose shapes they cut to 200 gaps or notes and 20 accounts, 2.22 to 2.62 s, 8 runs, against 3.25 to 4.03 s, 6 runs; `TestPerformanceArguments`, to which they added days that break two rules and a server with no store, which starts while the full store is made, 2.36 to 4.24 s, 18 runs, over 3 s in 3, against 3.26 to 4.14 s, 13 runs; `TestPerformanceOutlastsItsBudget` 3.42 to 3.69 s, 3 runs, and `TestPerformanceStopsAtEachStep` 2.60 to 3.30 s, 8 runs, over 3 s in 3; and the package's test binary, run whole, 133.4 and 133.8 s against 139.4 and 143.4 s, 2 runs each. Against the build before `get_performance` there, 3 runs each in turn, `TestServerNeverWritesTheStore` took 4.20 to 4.60 s against 3.90 to 4.02 s, `TestValueHistoryOutlastsItsBudget` 3.52 to 3.79 s against 3.38 to 3.47 s and `TestValueHistoryStopsAtEachStep` 3.18 to 3.30 s against 2.98 to 3.10 s: with the tool, each server starts 30 to 60 ms later, 20 timed in turn, and the first of a test binary up to 0.2 s later. With it and the shared pick of accounts that it builds on, in turn with the code before both, 4 runs of each, the package took 139.8 to 148.5 s against 115.7 to 126.3 s, 18 to 30 s longer, and its CPU time was 506 to 541 s against 416 to 453 s. A benchmark in `get_performance` added to `TestPerformanceIsSchwabtxPerf` 8 cases, 7 of them on the bench store, a copy of the full store's file with a read of SPY's closes added, and 1 on the empty store; to `TestPerformanceArguments` 3 calls and 11 refusals; to `TestPerformanceRowOf` 10 reports built by hand; a golden to `TestToolsEmptyAndFull`; a case to `TestSizeCap`; and 3 calls to `TestNoAccountNumberLeaks`. Each is a check, so each stays. Measured on 2026-12-24 on a machine of 4 vCPU, with go1.27.5, while it ran nothing else, its load average, of the runs themselves, 2.3 to 4.1, in turn with the code before it, each test binary run with only the tests named, under `ulimit -v 9000000`, and timed whole, 1.09 to 1.11 s of it the binary's with no test to run, 3 runs of each: `TestPerformanceIsSchwabtxPerf` 15.65 to 18.50 s, against 12.08 to 14.42 s, about 2 to 4 s more, and 18.26 to 19.35 s, against 14.00 to 15.56 s, with the bench store built afresh, not copied; `TestPerformanceArguments` 6.10 to 6.58 s, against 5.19 to 7.19 s; `TestSizeCap` 30.12 to 31.15 s, against 32.12 to 36.65 s; `TestNoAccountNumberLeaks` 16.93 to 19.20 s, against 15.80 to 17.62 s; `TestToolsEmptyAndFull` 72.84 to 74.71 s, against 66.51 to 73.67 s; and `TestPerformanceRowOf` 1.17 to 1.20 s, against 1.15 to 1.18 s: of the last five the difference does not show, though in 4 more runs of each in turn, on a quieter machine, `TestPerformanceArguments` took 4.13 to 4.35 s against 3.34 to 3.73 s, as its subtest below shows. In the package, run whole with `-v`, each of the new cases and subtests took 0.72 to 1.70 s, 2 runs, and the subtest of `TestPerformanceArguments` that its 3 calls joined 2.00 to 2.06 s, against 1.22 s, 1 run; and the package took 123.6 to 131.5 s, 3 runs, against 115.0 and 131.0 s, 2 runs, where the difference does not show. Its review added to `TestPerformanceIsSchwabtxPerf` 1 case on the bench store, from a Saturday to a Sunday, and, in 4 reports of `TestPerformanceRowOf`, closes of a session before their day and texts that the answer masks: measured the same day on a machine of 4 vCPU, with go1.27.5, while its load average was 1.9 to 2.7, in turn with the code before, timed as above, 1.06 to 1.08 s of it the binary's with no test to run, `TestPerformanceIsSchwabtxPerf` 11.89 to 13.66 s, against 11.84 to 14.46 s, 5 runs of each, and `TestPerformanceRowOf` 1.13 to 1.15 s, against 1.13 to 1.15 s, 3 runs of each, where neither difference shows; in the package, run whole with `-v`, the new case took 1.15 s and the package 136.0 s, 1 run |
| the whole `go test -race ./...` | no more than 20 s longer than before | with `-shuffle=on`, as CI runs it, about 292 to 347 s, 4 runs: 305 to 347 s in 2 with `-skip TestSnapshotScripts`, and 340 s and about 292 to 295 s in 2 that ran it and saw it fail, the second inside `make check`; against 337 to 351 s before the series, 2 runs in turn with the first 2, with `-skip TestSnapshotScripts`: within the budget. `internal/schwab`, the longest, took 288 to 328 s of it, 4 runs, and 241.8 to 266.0 s with no other package beside it, 5 runs, as long as before the series, 246.5 to 257.8 s, 2 runs in turn with 2 of the 5: 254.1 to 266.0 s in 4 runs of it alone, with `-v`, and 241.8 s in a `go test -p 1` that ran the ten other packages, 1.0 to 7.1 s each, one after another. In the 4 runs with `-v` its `TestEveryMemberMutated` took 112.6 to 117.8 s and `TestDropAnyAlwaysPresentKey` 20.00 to 21.25 s. The series changes in it only `errors.go` and its test, and in `schwabtest`, the fake that its tests run against, only the price history; so its growth past the 93 to 113 s that this row once gave came before the series. With `get_performance`, on the machine of the `internal/mcpserver` row's figures of it, where `internal/schwab` took 412.1 to 442.0 s of it: 433.9 and 435.4 s, 2 runs, against 433.9 and 462.9 s before it, 2 runs in turn, each with `-skip TestSnapshotScripts`, which fails on that machine for want of `rm` on its scripts' path: within the budget. Its CPU time, of `go test` and the test binaries together, was 1,212 to 1,222 s against 1,151 to 1,235 s. With it and the shared pick of accounts, 431.7 and 502.0 s against 534.0 and 467.0 s before both, 2 runs in turn, while `internal/schwab`, which neither changes, took 406.5 and 478.9 s against 511.0 and 443.1 s: the whole run ends 23 to 25 s after that package, whose own time varies by more than the budget from run to run, and is within the budget. With a benchmark, measured on 2026-12-24 on a machine of 4 vCPU, with go1.27.5, 395.6 and 350.4 s against 446.4 and 364.4 s before it, 2 runs in turn, while `internal/schwab`, which it does not change, took 372.1 and 328.4 s against 423.0 and 341.6 s: the whole run ends 22.0 and 23.5 s after that package, as it did before it, 22.7 and 23.4 s, and is within the budget |

A test that grows past 3 s under `-race` is cut down, but for
`TestIncrementalEqualsRebuild`, the only check that each write derives what a
rebuild does, which runs in CI with 4 seeds of 8 operations under `-race`
(30 without). `make volume` runs it with 50 seeds of 30 operations, by
hand, and `TestVolume` (behind `-history.volume`): a year of History exports
of 3,000 rows a quarter and five years of snapshots, imported, rebuilt,
checked and exported, and a year of daily candles of the 100 tickers that
its rows trade, read twice, and then the valuation's input of every account
read, with its 12,000 rows, 5,478 snapshots of 10,956 positions and 26,100
candles (45.3 to 48.7 s, without `-race`, 3 runs on the table's machine,
1.05 to 1.19 s of it the input's read). The same flag runs
`TestPricesViewOneBasis` at the scale of 30 symbols of every weekday from
2000, 210,600 candles, read twice and then in the `prices` view (7.6 to
8.1 s, without `-race`, 3 runs on the table's machine); in CI it reads a few
candles of three symbols. The valuation's `TestSoundness`, which checks the
engine against histories drawn at random, every day of them valued, draws 4
in CI and 1,000 under `make volume` (155.7 to 165.7 s, without `-race`, 3
runs on the table's machine; about 155 s where it was measured before, and
147 s on that machine before an account's start and end and their draws came
in; about 130 s before them on another; 46 s before the basis of a price and
its perturbations came in, 80 s before the doubts of rows and the checks of
holdings and theirs did, 88 s before every kind of instrument and the rest
of the rules' perturbations did, 126 s before the rows that the store holds
wrongly, the guards of a fund's price and the pairs that each seed draws
apart did, and about 150 s with them, before the engine stepped through a
month's days without parsing a date and each seed checked what draws nothing
from its random stream beside the rest). With an account's start and end,
3,000 seeds pass, in 460.7 to 470.9 s, 2 runs on the table's machine, and in
about 7 minutes on the machine where 1,000 took about 155 s; before the
surfaces, in about 6 there.

Past 3 s under `-race` and not yet cut down, as the table gives them, are:
in `internal/history`, `TestValuationInputJoinsByID`, run alone, and
`TestValuationInput`, run alone on the machine of its later figures, before
a benchmark's read as after it; in
`cmd/schwabtx`, `TestValues`, `TestValuesDemo` and
`TestStoreCommandsMaskNumbers`; in `internal/valuation`, `TestSoundness`; in
`internal/mcpserver`, `TestSizeCap`, `TestNoAccountNumberLeaks`,
`TestInstrumentSearchRefuses`, `TestMarketHoursPageAsksOneMore`,
`TestValueHistoryIsSchwabtxValues`, `TestCursorsAcrossANewHash`,
`TestLoginErrors`, `TestValueHistoryManyAccounts`,
`TestServerNeverWritesTheStore`, `TestValueHistoryOutlastsItsBudget`,
`TestValueHistoryStopsAtEachStep`, `TestPerformanceIsSchwabtxPerf`,
`TestPerformanceAccounts`, `TestPerformanceArguments`,
`TestPerformanceOutlastsItsBudget` and `TestPerformanceStopsAtEachStep`;
and in `internal/schwab`, `TestEveryMemberMutated` and
`TestDropAnyAlwaysPresentKey`. Of these the series added
`TestValuationInput`, `TestValuationInputJoinsByID`, `TestValues`,
`TestValuesDemo`, `TestSoundness`, `TestValueHistoryIsSchwabtxValues`,
`TestValueHistoryManyAccounts`, `TestValueHistoryOutlastsItsBudget` and
`TestValueHistoryStopsAtEachStep`, and took `TestStoreCommandsMaskNumbers`
past 3 s in every run, where before it was past 3 s alone in 2 runs of 4;
the others, but those named below, were past 3 s before the series,
`TestSizeCap` among them, to which the series added two subtests.
`schwabtx perf` made `TestValues` longer by 0.5 to 0.7 s, its last 2 runs of
`perf` by 0.15 to 0.34 s more and its runs of `perf -json` by 0.7 to 1.0 s
more, and `TestStoreCommandsMaskNumbers` by 0.2 to 0.3 s and its run of
`perf -json` by 0.1 to 0.3 s more, each run alone, as the table says.
`perf -benchmark` made `TestValues` about 0.4 to 0.6 s longer still, and
`TestStoreCommandsMaskNumbers` longer by less than its runs vary, each
run alone, as the table says.
`get_performance` added `TestPerformanceIsSchwabtxPerf`, which holds 16
cases to `perf`'s figures, each on a server of its own, and
`TestPerformanceAccounts`, `TestPerformanceArguments`,
`TestPerformanceOutlastsItsBudget` and `TestPerformanceStopsAtEachStep`, of
which, alone, making the full store and the first server takes about 2.5 to
2.8 s; in the package, where other tests make those, each of them, or of
their subtests, took under 3 s. On the machines of the table's figures of
it, `TestServerNeverWritesTheStore`, which alone makes the shared store,
then calls the tool over every account of it, and
`TestValueHistoryOutlastsItsBudget` and `TestValueHistoryStopsAtEachStep`,
whose bodies its budget tests share, pass 3 s alone as well, and passed it
there before it, the first two in every run and the third in some; it took
each of them longer, as the table says. A benchmark in `get_performance`
made `TestPerformanceIsSchwabtxPerf` about 2 to 4 s longer alone, by 8
cases, to which its review added 1, each under 1.4 s in the package, and
took no other test or subtest past 3 s, as the table says.
