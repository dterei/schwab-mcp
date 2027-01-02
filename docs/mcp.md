# The MCP server

`schwab-mcp` is an [MCP](https://modelcontextprotocol.io) server that lets
a model read your Charles Schwab accounts: their balances, positions,
transactions and orders, and what they were worth each day, their
returns, income and realized gains, from Schwab's Trader API and from
the local history that `schwabtx` keeps. A client starts it on your
computer and speaks the protocol on its stdin and stdout: a desktop
client, a command-line agent or an editor extension.

It only reads. It never places, changes or cancels an order, never writes
the local history, and never logs in: you log in with `schwabtx login` in
your own terminal, and the server reads the login that saved. When the
login is missing or has lapsed, every tool that reads Schwab says so and
asks the model to ask you to run `schwabtx login`; the model must not run
it itself, since it needs your browser.

This page covers setting it up for each kind of client, the tools, the
resources and the prompt, the errors and warnings that answers carry, what
reaches the model, the limits, and what to do when something fails. The
command's flags, config file, exit codes and logs are in its
[README](../cmd/schwab-mcp/README.md). The market data tools need the
Market Data product on the Schwab app; updating the local history comes
later (see [Later](#later)).

## Set up

Install both commands from one checkout, the same version, so that they
agree on the store:

```sh
go install ./cmd/schwab-mcp ./cmd/schwabtx
```

Then, once, in the terminal where `schwabtx` works, with `SCHWAB_APP_KEY`
and `SCHWAB_APP_SECRET` loaded as the [quick start](../README.md#quick-start)
loads them:

```sh
schwabtx setup     # add -store PATH if your store commands take one
schwabtx login
```

`schwabtx setup` saves `config.json`, readable only by you, with the app
key and secret and the absolute paths of the token file, the store and the
rate-limit file as `schwabtx` finds them in that terminal. The server reads
everything from there, so a client's configuration holds no secret, and the
server uses the files that `schwabtx` uses whatever folder and environment
the client starts it in. Setup then prints, for each kind of client, the
server's command and arguments; the [CLI's
README](../cmd/schwabtx/README.md#schwabtx-setup) shows all of its output.

Run `schwabtx setup` again in that terminal whenever you move the token
file or the store, with the same `-store` the store commands take.

## Add it to a client

Give the client the command and arguments that `schwabtx setup` printed,
in the form it takes for your kind of client. The examples here are of
macOS, whose user config directory, `~/Library/Application Support`, holds
a space; on Windows, setup writes each path's backslashes escaped in JSON
and the path in double quotes in the add command.

- Use the absolute paths that setup prints: a client may start the server
  in any folder, `/` included, and a desktop app's `PATH` often lacks
  `~/go/bin`.
- Name the server `schwab`, or another name under 20 characters: some
  clients join the server's name and a tool's into one name of limited
  length.
- Never put the app key or secret in a client's configuration, which
  clients keep in plain text, nor `SCHWAB_BASE_URL`, which the server
  ignores: it takes the API's address from `config.json` alone.
- Never add the server to a project's configuration that version control
  shares: add it for your user.

### A desktop client

A desktop client takes the server in its JSON configuration, under
`"mcpServers"`, with each path one element of `args`. Restart the client
after you change it.

```json
{
  "mcpServers": {
    "schwab": {
      "command": "/Users/you/go/bin/schwab-mcp",
      "args": ["--config", "/Users/you/Library/Application Support/schwabtx/config.json"]
    }
  }
}
```

### A command-line agent

A command-line agent takes the server through its add command. Put the
agent's own command in place of `<agent>`, and keep each path in quotes,
as setup prints it: unquoted, the path splits at its space into a
`--config` that names no file and an argument the server does not take.
If the agent asks for a scope, choose one that version control does not
share.

```sh
<agent> mcp add schwab -- '/Users/you/go/bin/schwab-mcp' --config '/Users/you/Library/Application Support/schwabtx/config.json'
```

### An editor extension

An editor extension takes the server under `"servers"` in its MCP
configuration, with `"type": "stdio"`. Use your user's configuration, not
a workspace's.

```json
{
  "servers": {
    "schwab": {
      "type": "stdio",
      "command": "/Users/you/go/bin/schwab-mcp",
      "args": ["--config", "/Users/you/Library/Application Support/schwabtx/config.json"]
    }
  }
}
```

### Check it

`schwab-mcp --check` prints what the `auth_status` tool answers, for a
person, and sends nothing to Schwab:

```
$ schwab-mcp --config '~/Library/Application Support/schwabtx/config.json' --check
schwab-mcp (devel)
Reading ~/Library/Application Support/schwabtx/config.json:
  app key      set (config file)
  API          api.schwabapi.com
  token file   ~/Library/Application Support/schwabtx/token.json (config file)
  rate file    ~/Library/Caches/schwabtx/rate-47c1c724e6b8353a (config file)
  store        ~/Library/Application Support/schwabtx/history.db (config file), usable; 9 waiting for you in schwabtx status
  login        made 2026-11-14 19:05 ET, lapses 2026-11-21 19:05 ET, in 168 hours
Nothing to do: the server can read Schwab.
```

`--config` takes a leading `~/` as your home folder, quoted or not.

Then ask the model to call `auth_status`, which answers the same in the
client. Every tool is read-only and declares a closed world: it reads only
Schwab's API for your accounts, and the local files. So an editor client
does not ask you to review each result before the model may use it, though
a client may still ask before each call until you allow the server's tools.

Schwab ends a login after 7 days. Within 48 hours of the end, every answer
that reads Schwab carries the warning `login_expires_soon`; run
`schwabtx login` again in your terminal. The server reads the new login at
its next call, with no restart.

## The tools

| Tool | What it answers | Ask it |
| --- | --- | --- |
| `auth_status` | Whether the server can read Schwab: the login and when it lapses, the config, token, rate-limit and store files it uses, and how many items of the local history wait for you. It sends nothing to Schwab. | "Is my Schwab login still good?" |
| `list_accounts` | The accounts the login shares: masked number, account hash, nickname, CASH or MARGIN, whether it is the primary account, the kind you gave it in the local history, and its value and cash, with totals. | "Which accounts do I have, and what are they worth?" |
| `get_balances` | Each account's value, cash and buying power, the figures of `schwabtx balances`, with the totals of value and cash; `detail: "full"` adds each current balance figure that Schwab sent and `schwabtx` reads, by Schwab's name. | "How much cash can I trade with in my IRA?" |
| `get_positions` | What each account holds, the figures of `schwabtx positions`: quantity, average price, market value, cost, open profit or loss, and each position's share of its account and of every account, with totals. `symbol` keeps one symbol and its options. | "What do I hold, and what is my largest position?" |
| `get_transactions` | The transactions between two New York dates, the last 90 days unless asked, newest first, with totals per category over every page, and a coverage row per account that says where its rows came from and which days they cover. Filters: account, categories, Schwab's types, symbol. | "How much did I get in dividends this year?" |
| `get_transaction` | One transaction in full: every leg, the settlement date, the order ID, what the local history says of it (counted or not and why, its pair, its matches and its flags), and with `include_raw` Schwab's JSON of it. | "What were the fees on that trade?" |
| `get_orders` | The orders entered between two New York dates, the last 60 days unless asked, newest first: status, and whether the order is open, its type, prices, quantities ordered, filled and remaining, and each leg's instruction, symbol, quantity and average fill price; the orders it holds, such as a bracket's, in `held`. Filters: account, Schwab's statuses, open, symbol. `detail: "full"` adds each fill, the venue and where the order came from. | "Which orders do I have open?" |
| `get_order` | One order in full, by Schwab's order ID: each leg and fill, the orders it holds, and with `include_raw` Schwab's JSON of it. | "At what price did my META sale fill?" |
| `get_quotes` | Quotes of up to 500 symbols, in the order asked: last price, change, bid, ask, the day's range, the previous close, volume and the last trade's time, and an option's strike, expiration, greeks, implied volatility and open interest. Symbols Schwab does not know are listed in `invalid`. `detail: "full"` adds sizes, times, the 52-week range, the regular and extended sessions, fundamentals and reference data. | "How is NVDA doing today?" |
| `get_price_history` | One symbol's bars between two New York dates, 1 to 30 minutes, a day, a week or a month each, oldest first, with a summary of the whole window on every page: its open, high, low and close, the close before it, the change and the volume. | "How has SPY done over the last three months?" |
| `get_option_chain` | One underlying's options, by expiration date and root, then strike: each row a call and a put with bid, ask, last, mark, volume, open interest, implied volatility, delta, gamma, theta, vega and whether it is in the money, and each expiration's days and kind. Always bounded: `strike_count` strikes about the price, 10 unless asked, or one `strike`, over expirations from `from` to `to`, today and the next 30 days unless asked. `detail: "full"` adds sizes, the day's range, changes, rho, model, intrinsic and time values, break-even, times, each expiration's terms and the underlying's quote. | "What do AAPL's calls for next month cost?" |
| `get_option_expirations` | The expiration dates of one underlying's options, soonest first, from today unless asked: each date's days to expiration, kind (monthly, weekly, quarterly or end of month), settlement (PM or AM), option roots and whether the series is standard. | "When do SPX options expire this month?" |
| `search_instruments` | Instruments in Schwab's reference data, each with its symbol, name, asset type (`ETF` for a fund that trades), exchange and CUSIP: by up to 50 exact symbols, with `fundamentals` adding each one's P/E, EPS, dividends and their dates, market cap, shares, beta, 52-week range and average volumes; by a regular expression over symbols, names or either, or a word of the name; or by a CUSIP. `detail: "full"` adds the ratios, margins, returns and debt of the fundamentals, and each row's problems. | "What is AAPL's dividend yield and when is its next ex-date?" |
| `get_market_hours` | Schwab's trading hours by New York date, from 7 days back to a year ahead, today unless asked: for each market and product (equity's `EQ`; option's `EQO`, stock and ETF options, and `IND`, index options; bond, future, forex), whether it has a session that date and its pre-market, regular and post-market intervals, and for today which session is on now, beside the NYSE calendar's session. `detail: "full"` adds Schwab's product name and type. | "Is the market open on the day after Thanksgiving, and until when?" |
| `get_movers` | The top movers of an index (`$DJI`, `$COMPX`, `$SPX`), an exchange (`NYSE`, `NASDAQ`, `OTCBB`) or all of a kind, at most ten: each one's symbol, name, last price, change and change in percent from the previous close, volume, trades and share of the index's volume, an option's contract, and the index's total volume. `sort` orders them by volume, trades or change. | "Which Dow stocks are trading the most today?" |
| `get_value_history` | Each calendar day's value of each account and of their total, from the local history alone, at each day's closing prices: each day exact (a snapshot stands for it), rebuilt (from a snapshot through the transactions between) or missing, null, with why and what fills it in `gaps`. `summary` gives each account's and the total's value at either end of the days, the deposits and withdrawals between and the gain, or why a gain would be refused. `every` picks the rows; `detail: "full"` adds each day's cash, the snapshot and path its holdings come from, its notes, Schwab's own figures beside it and its holdings, each with its price. | "How much did my accounts gain this year, net of what I put in?" |
| `get_performance` | Each account's and the total's time-weighted and money-weighted return over one period, from the local history alone, as `schwabtx perf -json` gives them: each a percent rounded to 6 places, with its rate a year over 365 days or more, or null with a code and a text that say why, beside the values at either end, the flows between, the gain and, asked, a benchmark's price return. `from` and `to`, left out, are the first and the last day on which the total has a value, or else the series' own ends, as `from_is` and `to_is` say. | "What did my accounts return this year, time-weighted and money-weighted?" |
| `get_income` | The dividends and interest that each account received over a period, and the interest, taxes, fees and trade commissions it paid, by account, month and symbol and in total, from the local history alone, as `schwabtx income -json` gives them: each figure null, never 0, when it is not known. | "What did my accounts earn each month this year, and which symbols paid the most?" |
| `get_realized_gains` | The gains that each account realized on the lots closed over a period, by account, term and symbol and in total, from the Realized Gain/Loss exports in the local history alone, as `schwabtx gains -json` gives them: how many lots, how many of them are not known, and the proceeds, cost, disallowed loss and gain of the others, each null, never 0, when it is not known. | "How much did I realize in short-term and in long-term gains this year?" |

`get_transactions` reads each account from the local history when the
history holds every asked day of it whole, and else from Schwab, but never
one account's days from both: only the history's matcher can tell a
History row from Schwab's row of the same trade a day apart, and a mix
would count it twice. Until `schwabtx sync` exists, the whole days are
those of schwab.com's History exports that you said hold every
transaction, with the `schwabtx edit F... -completeness complete` that
`schwabtx import` prints for each; so a call for an account's older years
can read them from the history, while one for its recent days reads
Schwab. When Schwab cannot be read for an account, as without a login or
while Schwab fails, `auto` reads the account from the history as far as
the history holds the days, and the warning `api_unavailable` says why.
`source` can ask for `store` or `schwab` instead of `auto`. One call reads
at most 724 days of an account from Schwab; for older years, import
schwab.com's History exports with `schwabtx import` and ask with
`source: "store"`.

`get_orders` and `get_order` read Schwab alone, since the local history
keeps no orders: one request for each account's orders entered in the
asked days, or for the order. An order of Schwab's TRIGGER strategy, such
as a bracket, holds the orders it places once it fills, and an OCO holds
two orders, one of which cancels the other; `held` lists them flat, each
with `parent_id`, the order that holds it, and so the orders that
replaced an order. Schwab's spec serves an account's orders for a year,
but it is reported to serve 60 days only; one call asks for at most 364
days, 52 weeks, which stay within the year past a change of the clocks. `open` is true for an order that may still fill or change, in any
status but FILLED, CANCELED, REJECTED, EXPIRED and REPLACED. `get_order`
needs `account` when the login shares several accounts: each order of
`get_orders` names its `account_hash`. The reference pages say what each
order type and status means.

`get_quotes`, `get_price_history`, `get_option_chain`,
`get_option_expirations`, `search_instruments`, `get_market_hours` and
`get_movers` read Schwab's Market Data API, which an app has only once
Schwab approves its Market Data Production product; without it every call
answers `market_data_not_enabled`. Those that check what they send or show
against the account numbers, below, read them as the account tools do, at
most every 5 minutes; while Schwab fails to send them, they read them
again at most once a minute, and the account tools at every call.

`get_quotes` asks Schwab once a page, for as many symbols as a page shows,
50, or 12 with `detail: "full"`, and shows those that fit the page's
bytes; the next page asks again from the first symbol not shown, so each
page is as of its own call. A symbol is upper-cased; it must have a
letter, and may not hold 8 or more digits, in a row or in groups, but in
an option's OCC strike, which may not be an account number of Schwab's or
of the local history; so no account number is sent as a symbol or
echoed. What Schwab sends is checked as the other market data tools check
it: its symbol that could hold an account number gives way to the one
asked, an underlying or a future's root that could is null, and so is a
code that holds 6 or more digits; with `detail: "full"`, a CUSIP that
holds a number the server knows is null, the numbers read first, even on
a session's first call; and a `problems` warning names a key of Schwab's
answer that could hold one as `?`. Schwab answers a future's root, such
as `/ES`, under a contract, such as `/ESZ26`, and `asked` names the root.
Schwab sends 0 for a price that it has none of, as for a contract that
has not traded, a session that has not opened or a market that is
closed, -999 for a greek it has none of, and -999 or -1 for an option's
model value; all are null. A stock's `last`, `change` and `trade_time`
are of its last trade at any hour: after a pre- or post-market trade
they are at an extended-hours price, as the warning `extended_hours`
says, and `detail.regular` holds the last regular session's. An option's
last trade can be weeks old, so its `change` is its mark's, from the
previous close, and null without one, as for a new strike, where
Schwab's change is the whole mark. A fund's fundamentals, an ETF's or a
mutual fund's, are the fund's as a whole, as the warning `fund_figures`
says. Bid and ask sizes are shares; Schwab sent lots of 100 before late
2025.

`get_price_history` asks Schwab for the whole window on every page, and
keeps the bars that started by the first page's `as_of`, so the summary is
the same on every page but for the newest bar while it is still forming,
as the warning `forming_bar` says. A day's bar is the regular session, a
week's is dated its Monday and a month's its first day. With
`extended_hours`, Schwab sends minute bars round the clock from Sunday
20:00 to Friday 20:00 New York time, but the day in progress only from
07:00. Schwab keeps 1-minute bars about 48 days and 5- to 30-minute bars
about 9 months, and has none of options or futures; a window that starts
earlier is `partial`. An index's bars have no volume.

`get_option_chain` always bounds what it asks Schwab for, since Schwab
answers a whole chain of a busy underlying, such as `$SPX` or SPY, as too
big to send: `strike_count` strikes of each expiration, about half below
the underlying's price and half above, 1 to 40, or 1 to 12 with
`detail: "full"`; or one `strike`, exactly as listed; over expiration
dates from `from`, which may not be before today, to `to`, at most
1550 / `strike_count` days (155 at 10 strikes), or 1,100 days of one
strike. Should Schwab still find the chain too big, the call asks again
for half the days, twice at most, and the next page goes on from there;
then it is `too_big`. Each page asks Schwab once and holds whole
expirations, one per date and option root, so `$SPX`'s SPX and SPXW of a
date are two; the next page asks again from the last one's date, so each
page is as of its own call, and the strikes nearest the price may move
between pages. Each row pairs a strike's call and put, either null when
not asked for or not listed. Schwab sends 0 for a price it has none of,
as for a contract never traded or never quoted, and -999 for a greek or
implied volatility it has none of; both are null, while a greek of 0 is
real. A contract's or a root's symbol that could hold an account number
is null; the symbol asked passes the checks of `get_quotes`, and an
option's symbol is no underlying. A symbol that Schwab does not know is
`bad_argument`, as a future or a currency pair is. One without options,
a window without expirations, and a strike not listed give an empty list
with the warning `no_contracts`; Schwab's empty chain does not say which,
and its underlying price, 0, is null. An index's underlying, as `$SPX`'s
with `detail: "full"`, has no bid, ask, mark, mark change or sizes, as in
`get_quotes`: Schwab's are no market. Each contract's previous close, and
the underlying's, is `prev_close`, as in `get_quotes`.
`get_option_expirations` asks Schwab once and lists every date from
`from`, today unless asked, to `to`; a symbol without options, or that
Schwab does not know, has none, with the warning `no_expirations`. Both
tools send a share class with a slash, `BRK/B`, as Schwab takes it, for
`BRK.B` too.

`search_instruments` searches one of three ways, as `by` says. By
`symbol`, the default, `query` takes up to 50 exact symbols,
comma-separated, checked as `get_quotes` checks them, and pages as it
does: each page asks Schwab for its own symbols, in the order asked, and
lists those Schwab does not know in `invalid`; a future's root, such as
`/ES`, is answered by a contract, `/ESZ26:XCME`, and `asked` names the
root; `get_quotes` and `get_price_history` take the contract so, and ask
Schwab for `/ESZ26`, as quotes take it. Schwab finds a future by its
root alone: a contract named by its month, as a quote names it, `/ESZ26`,
is in `invalid`, with the warning `no_instruments`. Only this way takes
`fundamentals`, which asks Schwab's fundamental projection: a stock's or
a fund's figures as of a recent close, not live, P/E on trailing
earnings, and P/B, P/S and P/CF at an older price; a fund's company
figures are the fund's as a whole, as the warning `fund_figures` says;
`fundamentals` is null where Schwab sends no block. Schwab sends 0 for a figure it has none of, which is null, but for a
stock without dividends, whose dividend amounts and yield are 0;
`div_amount` is the last payment times the payments a year, and the next
dividend's dates are Schwab's estimates. By `symbol_regex`,
`description_regex` or `symbol_or_description`, `query` is a regular
expression of at most 64 characters that must match the whole symbol, the
whole name in its case, or either; `symbol_regex` takes 4 characters or
more, as Schwab does, and an index's `$` in brackets, as `[$]SPX`, since a
bare `$` is an anchor. By `description` it is one word of the name, in any
case. Each page of a pattern asks Schwab again for every match, a broad
one over a thousand, mostly structured notes, and sorts them by symbol, so
a page goes on after the last row sent; `total` counts them,
`asset_types` keeps some asset types, and over 200 the first page warns
`narrow_search`. By `cusip`, `query` is a CUSIP, nine digits and letters,
in any case, the last its check digit, asked in one call; Schwab serves no
bond's. A pattern, a word or a CUSIP that finds nothing warns
`no_instruments`. A pattern may hold no run of 8 or more digits, in a row
or in groups, and neither a pattern nor a CUSIP, which is often nine
digits, may hold a number that the server knows from Schwab or the local
history, which it reads first, even on a session's first call; so no
account number it knows is sent or echoed. A CUSIP asked is never
echoed; a row's symbol that could hold an account number, and its CUSIP
when it holds one the server knows, are null.

`get_market_hours` asks Schwab once for each date, since Schwab answers
one date at a time, and pages by date: 7 a page unless `limit` says
otherwise, at most 14, and fewer when a page reaches its bytes; when the
call's time runs short first, or Schwab fails a date after the page's
first, the page holds the dates read, `complete` is false and the warning
`partial` says so, naming the failed date and its error; a failure of the
page's first date is the call's error. The next page asks again from the
date after the page's last, so each page is as of its own call. `markets`
takes `equity`, `option`, `bond`, `future` and `forex`, equity and option
unless asked; `from` takes a New York date, today unless asked, and `to`
the last, included, `from` unless asked; both from 7 days before today to
a year after it, at most 31 dates, as Schwab serves; Schwab counts the
window from its own date, which need not be New York's near midnight, and
refuses a date outside it, which is `bad_argument`, or, after a page's
first date, ends the page. On a date with a session, equity has `EQ` and
option `EQO`, stock and ETF options, and `IND`, index options, each with
the intervals of its sessions, Schwab's own windows rather than the
exchanges': equity's pre-market from 07:00, options' from 07:30 to
09:25, five minutes before the regular session, and equity options'
post-market to 16:15. On a date without one a market has one product, of
its own name, with no session. `has_session` says whether a product
trades at all that date, and `now`, on today's date only, which session
is on at `as_of`. Each date shows the NYSE's session from the server's
own calendar, the one `schwabtx` counts sessions with, beside Schwab's:
the two can differ, since Schwab's calendar of the next year, read in
October 2026, had none of the NYSE's holidays, each answered open with a
full session; and Schwab has changed a date's hours after first serving
them, as it added the options' pre- and post-market in October 2026. The
warning `calendar_differs` names each date where Schwab's stock session,
equity's `EQ` or option's `EQO`, is not the NYSE's; trust `nyse` for a
holiday. Forex has been reported closed on every date, and no answer of
bond or future on a date with a session is known. A product's code, or
its market type, that is not letters and underscores alone, which could
hold an account number, is null.

`get_movers` asks Schwab once: at most ten movers, which Schwab ranks by
volume whatever `sort` asks; the rows are sorted by `sort` here, and the
warning `sort_ignored` says when Schwab's order was not it, since the
ten Schwab chose by volume may leave out the biggest movers by change. A
date without a session gets none, with the warning `no_movers`. The
movers carry no time: they are as of the call. `change_pct` is in
percent, as `get_quotes`' is, though Schwab sends a fraction; Schwab has
sent, after the close, a change equal to the last price, as though the
previous close were 0, and then `change` and `change_pct` are null, with
the warning `figures_missing`. `total_volume` is the index's volume for
the day, the same on every row as Schwab sends it, null when the rows
disagree or Schwab sends 0, and `share_pct` each mover's percent of it,
null when Schwab's share is not that. A mover of an option index has its
contract, read from its OCC symbol, in `option`, since masking can cut
the dates and strike that Schwab's description spells out. Its `root` is
the OCC root, not the underlying: an index option's chain is asked of
the index, `$SPX` for SPXW. A symbol that could hold an account number
is null, and so is an option's whose strike is one that the server knows
from Schwab or the local history, which it reads first, even on a
session's first call; its `option` still names the contract, the strike
a price, as `get_option_chain` lists such a contract's strike.

`get_value_history` values the days from the local history alone: it
asks Schwab only for the accounts' hashes and nicknames, as
`list_accounts` does, so that it takes and names the accounts as that
does, and never for values or prices. It works the days out by the rules
of `schwabtx values`, from one read of the store, so the two give the
same values, marks, summary and gaps of the same store, and `rules` names
the rules' version. Each account, in each row, gap and summary, has its
store ref, `store_ref`, beside its masked number, which two accounts can
share; a warning names such an account with its store ref, as `...000
(A1)`. A day's value is its cash and each holding at the close of the
day's last session, or, on a day that a snapshot stands for, at the
snapshot's mark of what has no close, such as an option; a missing day's
value is null, never 0, and the total is missing on any day that an
account is, `missing_accounts` naming them by their store refs. A
dividend counts on the day that its row is booked, its pay date, as the
cash that it paid, since the store keeps no ex-dates: from its ex-date,
on which the close drops by it, to its pay date, a day's value is short
of it, and a gain over days that end between the two is short of it,
which the gain over the days after holds.
[Values](store.md#values)
says what a day rests on. A close that the store does not keep leaves
its days missing, and the warning `prices_missing` names the symbols and
`schwabtx prices`, which fetches them; a call never fetches them itself,
so that two calls agree with each other and with `schwabtx values`.
`accounts` takes the accounts of the local history, every one unless
asked. The totals leave out an account of the login that the local
history does not know: with no accounts asked, the warning
`store_coverage_partial` names it and its hash, if Schwab's account list
can be read. `to` is the last day that has ended unless asked, and never
later, and `from` 365 days before it; one call values at most 7,320
days. `every` picks the rows: `day`, `week` (each Sunday) or `month`
(each month's last day), `from` and `to` always rows; left out, `day` up
to 62 days and else `month`. `summary` is of every day from `from` to
`to`, whatever the rows: each account's value, and the total's, on the
first and the last, what the flows between moved in and out, those whose
value is not known, and the gain, null with each reason in `refused` and
the command that settles it, as `schwabtx values` prints them; what
flowed in and out is null, never 0, unless every flow of those days is
known, where `schwabtx values` prints `-`, and the warning `flows_unknown`
names the accounts of which it is not. `detail: "full"` shows at most 25
accounts. `gaps` lists each cause of an account's missing days, with its
runs of days and the command that fills them, as `schwabtx values -gaps`
does. Each page reads the store and works the days out again; the summary
and the gaps come on the first page only, and a later page keeps the
first page's `from` and `to`, though a day ends between them. A call
whose 45 seconds end before its answer is ready fails with `timed_out`
then, whatever step its work is at, and the work stops at its next step;
the failure says that the local history took the time. Until its work
stops, the call keeps its turn among the calls that run at once.

`get_performance` gives the returns of one period from the local history
alone, asking Schwab only for the accounts' hashes and nicknames, as
`get_value_history` does. It works them out by the rules of `schwabtx
perf`, from one read of the store, so the two give the same figures of
the same store; `rules` and `return_rules` name the rules' versions. A
return runs from the value at the end of `from`, the base day, to the
value at the end of `to`, so this year's has `from` the last day of last
year. Left out, `from` and `to` are the first and the last day on which
the total has a value, before `to` or after `from` when the other is
given; or else, when there is no such day, or when neither is given and
the total has a value on fewer than two days, the first day that a
snapshot's holdings reach and the last day that has ended; `from_is` and
`to_is` say which. An end that is given is never moved: one that has not
ended, or a `from` after `to`, is refused, and days are from 2000-01-01
on. With `from` equal to `to`, a row that has no value on that day is
refused, and the returns of a row that nothing refuses are `no_days`.
Each row, each account's and the total's, holds `get_value_history`'s
summary over the period, then `time_weighted` and `money_weighted` as
`perf -json` writes them: each a percent rounded to 6 places, or null,
never 0, with a code in `none` and a text that say why ([The rules of a
return](store.md#the-rules-of-a-return)); `large_gap` withholds the
time-weighted figure alone, and its `gaps` give the days without a
value. A text's `schwabtx values -account A1 -from F -to T -gaps` is
`get_value_history` with `accounts` `["A1"]`, `from` F and `to` T, whose
`gaps` say what fills those days, and a text's `-from` and `-to` are
this tool's `from` and `to`, but in a `schwabtx prices` command (below).
A call that runs out of time fails with `timed_out`, as
`get_value_history`'s does. The total leaves out the accounts that the
warning `store_coverage_partial` names, as `get_value_history`'s totals
do.

`benchmark`, one ticker or a `$` index in any case, such as SPY or
`$SPX`, sets a benchmark's price return beside the returns, as
`perf -benchmark` does (Benchmark in [the rules of a
return](store.md#the-rules-of-a-return)): beside each row, over the days
of its time-weighted return, in the row's `benchmark`, with the notes of
the closes it rests on; and over the period, in the answer's
`benchmark`, with the closes of `from` and `to`, each of its session,
the read that served them and their notes. The closes are those that the
user's `schwabtx prices -symbols SYM` keeps in the local history; the
tool never fetches them, and a text's
`schwabtx prices -symbols SYM -from DAY` is the user's to run, whose
`-from` is that command's own. Name an ETF or an index, not a mutual
fund, whose closes are not verified. The figure is a price return,
taking Schwab's daily closes to be adjusted for splits alone, which is
open question Q8 of the roadmap, so it counts no dividends, while the
accounts' returns count theirs; an index's level counts none whatever
Q8's answer. A figure that the history does not support is null, never
0, with a code and a text, and a `benchmark` that is no ticker or index
is refused without being quoted.

`get_income` adds up a period's dividends, interest, taxes and fees by
the rules of `schwabtx income` ([Income](store.md#income)), from one read
of the store, so the two give the same figures of the same store. Money
received is positive, and money paid negative. `to`, left out or later
than yesterday, is yesterday, and `from`, left out, is 1 January of
`to`'s year. A figure adds up the rows that the local history holds, so
it can fall short beside the warning `store_coverage_partial`, which
names the days that may lack rows; `get_transactions` can read those from
Schwab. It is null when an amount in it cannot be read, or when it has no
row while one waits for you or may be missing; `net` adds the known
figures before it. `symbols` has the largest net first, whatever its
sign, and null for the rows that name none. The commands that a warning
names are for you to run in your terminal.

`get_realized_gains` adds up the lots closed over a period, with
`get_income`'s `from` and `to`, by the rules of `schwabtx gains`
([Realized gains](store.md#realized-gains)), and gives the same figures.
`gain` is `proceeds` less `cost`, both after trade fees, plus
`disallowed_loss`, the loss that wash sales disallow. `lots` counts every
lot, and `lots_not_known` those that are in no sum, such as one without a
cost. `terms` has `short`, `long` or `not_said`, by the export's word, and
`symbols` the largest gain first, whatever its sign.
`store_coverage_partial` names the days that may lack lots: only an export
that you import fills them, as Schwab's API gives no lots. `get_positions`
gives the open profit or loss of what is held now: do not add the two.

## Arguments and answers

- **Accounts.** `account` takes an account's `account_hash`, from
  `list_accounts`, or 12 or more of its first characters; the last 3 or
  more digits of its number (`135` or `...135`); its store ref (`A1`); or
  its nickname. Left out, a tool reads every account. An account is never
  guessed: an argument that matches none is `account_not_found`, which
  lists the accounts, and one that matches several is
  `account_ambiguous`. `get_value_history`, `get_performance`,
  `get_income` and `get_realized_gains` take a list, `accounts`, of the
  local history's accounts, each as `account` takes one, and name them by
  their store refs, when one matches none or several: two accounts whose
  numbers end in the same digits are told apart by those.
- **Detail.** Answers are compact; `detail: "full"` adds fields.
- **Pages.** `get_positions`, `get_transactions`, `get_orders`,
  `get_quotes`, `get_price_history`, `get_option_chain`,
  `search_instruments`, `get_market_hours` and `get_value_history` answer
  a page at a time: pass `next_cursor` back as `cursor`, with the same
  other arguments, until it is null. `limit` caps a page's rows, or of
  `get_market_hours` its dates, but for `get_option_chain` and
  `get_value_history`, which take none: the first's pages hold whole
  expirations, the second's whole days; a search by CUSIP is one page.
  A page also stops at about 20,000 bytes. When the time of a call of
  `get_transactions` runs out before Schwab answered for every asked day,
  the page holds what came, `complete` is false, the totals are null, the
  warning `partial` says so, and `next_cursor` goes on from there.
  `get_orders` reads each account in one request: an account it had no
  time left for, or that failed, has the error's code in its row, and
  `complete` is false when time ran out. A page of `get_orders` on which
  an account could not be read ends the answer, with `next_cursor` null
  and the warning `partial`, since a later page that could read the
  account would miss its orders newer than the cursor's: call again for
  the rest.

  A cursor names the account it reads, or, of `get_transactions` over
  every account, the account of the last row sent, as the server named it
  when it wrote the cursor: by its `account_hash`, or by its store ref for
  an account only the local history knows, and for every account while
  the server cannot read Schwab's account list. Those names can change
  between two pages: a new `schwabtx login` can give the accounts new
  hashes, and Schwab's account list can be read for one page and not for
  the other (Schwab failing, or a login that lapsed or came back), with
  `source` `store` too. A cursor whose account is named otherwise now is
  `bad_cursor`: call again without it. So is one whose next page learns
  new hashes as it reads and would end at the instant of the last row
  sent, among rows of several accounts there, such as a transfer's two
  sides, that the new hashes put in another order. When only another
  account's name changed, the cursor is answered, and a row of that
  account at the instant of the last row sent, such as the other side of
  a transfer, can come twice or not at all. The totals, over every page,
  stay right.
- **Cuts.** An answer that would pass the 24,000-byte cap on its own has
  its longest lists cut, halved until it fits: `get_balances`' figures,
  the legs of `get_transactions` and `get_transaction`, the fills and
  held orders of `get_orders` and `get_order`, and, should Schwab send
  more than its bounds let through, the strikes of an expiration of
  `get_option_chain`, the dates of `get_option_expirations`, a date's
  products of `get_market_hours`, the movers of `get_movers`, and the
  gaps of `get_value_history`, each gap's runs and refs, its summary's
  accounts, refusals and notes, and each refusal's refs, and with
  `detail: "full"` each account's holdings, notes and `window_refs` of a
  day; the accounts of `get_performance`, each one's and the total's
  refusals, notes, start and end notes and `time_weighted` gaps, and each
  refusal's refs; and the symbols of `get_income` and
  `get_realized_gains`, the smallest net or gain, or one that is not
  known, first. A list whose items hold lists is measured by its items
  alone, so that a gap of many runs has its runs cut, not the other gaps.
  `cut` names each list, with how many items it shows of how many, and
  the warning `list_cut` says so. The accounts but `get_performance`'s,
  the coverage, the totals, the days of `get_value_history`, the months of
  `get_income` and the terms of `get_realized_gains` are never cut;
  `get_performance`'s total, period and benchmark never are.
- **Missing figures.** A figure Schwab did not send is null, never 0, and
  a total with a missing part is null, but for those of `get_income` and
  `get_realized_gains`, which add up the rows, or the lots, that the local
  history holds; a warning says which.
- **Times and money.** Times are New York time with their offset; dates
  are New York dates. Money is in dollars, positive into the account.
- **Warnings.** Every answer has a list of warnings, empty when there are
  none (see [Warnings](#warnings)).

## Resources

| URI | What it holds |
| --- | --- |
| `schwab://accounts` | What `list_accounts` answers. |
| `schwab://accounts/{account}/positions` | The first page of `get_positions` for one account, where `{account}` is its `account_hash` or 12 or more of its first characters, its store ref (`A1`), or the last 3 or more digits of its number; not a nickname. `get_positions` gives the rest. |
| `schwab://reference/transaction-types` | Schwab's transaction types, what a transaction row holds, and the local history's categories, as Markdown. |
| `schwab://reference/order-types` | Schwab's order types, strategies, sessions, durations and leg instructions, and what an order's figures mean, as Markdown. |
| `schwab://reference/order-statuses` | Schwab's order statuses, what each means and which are final, as Markdown. |

The answers of the account resources are private to you, and are not to
be kept; the reference pages are fixed text, which a client may keep for
a day. Nothing a model needs exists only as a resource, since some clients
show resources only when you attach them.

## The prompt

### `portfolio_review`

A review of your accounts: their values and cash, the largest positions
and their share of the portfolio, open profit or loss, and the last 90
days' deposits, withdrawals, dividends, interest and fees, with the tools
to call for each. Both arguments are one word, and may be left empty:

| Argument | What it takes |
| --- | --- |
| `account` | One account: the last 3 or more digits of its number, its store ref (`A1`) or its `account_hash`; every account when empty. |
| `focus` | One of `allocation`, `risk`, `income`, `activity` or `cash`. |

## Errors

A tool that fails answers an error result, never a protocol error: one
text block that starts with its code in brackets, then what happened and
what to do, as in `[busy] 4 calls are already running; try again in a
moment.`, and Schwab's own words after `Detail:` when it sent some. The
codes are fixed; their sentences may change.

| Code | What it means, and what to do |
| --- | --- |
| `not_configured` | The server has no app key and secret: run `schwabtx setup`, and start the server with `--config` and the path it prints. |
| `config_unreadable` | The server cannot use its config: the file is missing, cannot be read, is not a config file, or was written by a newer `schwabtx`; it names a path the server may not use, or a token file's path that it cannot follow, as when a link leads back to itself; or it names an API address that the server may not send the login to. Or the client started the server with an argument or a flag's value it does not take, usually a path with a space that was not quoted. Run `schwabtx setup` again, mend the path, or quote it. |
| `not_logged_in` | No login is saved at the token file the server reads. Run `schwabtx login` in your terminal; if `schwabtx` works there already, run `schwabtx setup` there too, and restart the server. |
| `login_expired` | The login has ended, after its 7 days, or because a login elsewhere replaced it. Run `schwabtx login` in your terminal. |
| `app_rejected` | Schwab refused the app key or secret. Check them, run `schwabtx setup` again, and check that the app says Ready For Use on developer.schwab.com. |
| `app_not_ready` | Schwab answers so until the app says Ready For Use, and for an account type its API does not serve. |
| `market_data_not_enabled` | Schwab refused market data to the app while the login works: add the Market Data Production product to the app on developer.schwab.com, and once Schwab has approved it run `schwabtx login` again. The account tools work without it. |
| `token_refused` | Schwab refused a token it had just issued. |
| `rate_limited` | Schwab is limiting the app key's requests, which every program that uses the key shares. Try again in a minute. |
| `edge_refused` | Schwab's network turned the request away; that usually passes within hours. |
| `timed_out` | The call's time, 45 seconds unless `--call-timeout` says otherwise, ran out. Try again, or ask for less. |
| `busy` | As many calls are running as the server takes at once, 4 unless `--max-calls` says otherwise. Try again in a moment. |
| `schwab_unavailable` | Schwab could not be reached, or did not answer properly. Try again later. |
| `schwab_refused` | Schwab refused the request; `Detail:` says what Schwab said. |
| `too_big` | The answer is too big even cut, or the login shares more accounts than the 50 that `list_accounts` lists, or Schwab found an option chain too big to send even over a few days, or too many instruments to send. Ask for less: one account, a shorter period, fewer strikes, or a narrower pattern. |
| `account_not_found` | No account matches the `account` argument; the error lists the accounts. |
| `account_ambiguous` | The `account` argument matches several accounts; give more of the last digits, or the `account_hash`. |
| `account_not_shared` | Schwab no longer shares the account, or a tool that reads Schwab was given one that only the local history knows: run `schwabtx login` and tick it; `get_transactions` with `source` `store` reads its local history. |
| `not_found` | Schwab or the local history has no transaction or order of that ID, or Schwab does not know the symbol. |
| `bad_argument` | An argument is not one the tool takes; the error says what it takes. Schwab's refusal of an option chain's symbol or date, of a search's pattern, or of a date of market hours, is one too. |
| `bad_cursor` | The cursor belongs to other arguments or another tool, or the accounts' names changed under it: a new login, or Schwab's account list read for one page and not the other (see [Pages](#arguments-and-answers)). Call again without it. |
| `no_store` | There is no local history yet; `schwabtx import` makes one. |
| `store_newer` | A newer `schwabtx` wrote the local history: install `schwab-mcp` of the same version, and restart it. |
| `store_needs_update` | An older `schwabtx` last wrote the local history: run `schwabtx status` once in your terminal, which brings it up to date; the server never changes it. |
| `store_busy` | Another `schwabtx` kept the local history locked, or added an account while `get_performance`, `get_income` or `get_realized_gains` read it. Try again shortly. |
| `store_unusable` | The local history cannot be read: it is damaged, on a network drive, or not a `schwabtx` store; `schwabtx status` says what to do. |
| `internal` | A bug of the server's; it is still running. |

When `get_transactions` or `get_orders` reads several accounts and some of
them fail, it answers with the others: each that failed has the error's
code in its coverage or account row, and the warning `account_failed`
says why. A page of `get_orders` with such an account is its last (see
[Pages](#arguments-and-answers)). When every account fails, the call
answers the first one's error.

## Warnings

| Code | When |
| --- | --- |
| `login_expires_soon` | The login lapses within 48 hours: run `schwabtx login` before then. |
| `nicknames_missing` | Schwab's preferences, which hold the nicknames, could not be read, so every nickname is null. |
| `extended_hours` | The values are as of now, outside the regular session, at extended-hours prices; or, of `get_quotes`, the last price and change of the stocks named are of a trade outside the regular session, and `detail.regular` holds the last regular session's. |
| `figures_missing` | Schwab sent no value of a figure, so it is null, and so is any total that needs it; or, of `get_movers`, a change equal to the last price, as though the previous close were 0, or a share that is not of the volume, which is null too. |
| `cash_differs` | Schwab's cash for an account is not its value less its holdings, so it is null. |
| `problems` | Records differed from what Schwab has sent before; a figure that could not be read is null. |
| `api_unavailable` | Schwab could not be read, so the answer comes from the local history; the reason follows. |
| `store_unavailable` | The local history could not be read, so what the answer would take from it is left out, or read from Schwab; the reason follows. |
| `store_newer_rules` | A newer `schwabtx` derived the local history: install `schwab-mcp` of the same version. |
| `store_waiting` | Rows of the local history in these days wait for your decision in `schwabtx status`, and are not counted. |
| `rows_to_check` | Rows of the local history that `get_income` counts though your sources disagree about them or their category is a guess; that it leaves out, as they have no date or nothing classifies their cash; or whose amount or fee it cannot read, so that their figures are null. Lots that `get_realized_gains` counts though a newer export lacks them, your exports disagree about them, or their export gives another gain; or that are in no sum, as they have no date or no known gain. The message names the rows or lots, or their file, and says why. |
| `store_coverage_partial` | The local history does not hold every asked day of an account whole, or does not know the account at all, so rows of those days may be missing. `get_income` asks the same of the 5 days after, on which Schwab may still post their rows. Of `get_realized_gains`: no Realized Gain/Loss export covers days on which a holding may have closed, so lots of those days may be missing. Of `get_value_history` and `get_performance`: the login shares an account that the local history does not know, so the totals leave it out. |
| `store_covers_some` | An account was read from Schwab: the local history holds some of the asked days, but not every one whole. |
| `before_decisions` | Rows read from Schwab carry the rules' category, before your decisions and the local history's pairing. |
| `empty_not_proof` | Schwab refused an older window as too old, or sent nothing for it, which does not show that there is nothing older. |
| `delayed` | Schwab sent delayed quotes, not real-time ones, of the symbols named, or of an option chain. |
| `not_answered` | Schwab neither quoted nor named invalid the symbols named, which are listed in `invalid`; or sent no hours of the markets named on the dates named. |
| `calendar_differs` | Schwab's stock session on the dates named is not the NYSE calendar's: Schwab's calendar of the next year has been seen without the NYSE's holidays; `nyse` shows the NYSE's. |
| `no_movers` | Schwab sent no movers of the index, which it has done on dates without a session. |
| `sort_ignored` | Schwab's movers did not come in the order asked, so they are sorted by it; they are still the ten Schwab chose by volume. |
| `no_bars` | There are no bars for the asked days: they hold no NYSE session, or Schwab keeps minute bars only so long, has none of options, futures or symbols it does not know, or the session has not opened. |
| `forming_bar` | The newest bar's period had not ended at `as_of`, so its close and volume, and the summary's, may still change. |
| `no_contracts` | Schwab sent no contract of the option chain: the symbol has no options, no expiration falls in the asked days, or, for one `strike`, no expiration lists it. Schwab's answer does not say which. |
| `no_expirations` | Schwab lists no options on the symbol: it has none, or Schwab does not know it; an index takes a `$`, as `$SPX`, and a share class a slash, as `BRK/B`. |
| `no_instruments` | Schwab found no instrument for the pattern, the word or the CUSIP, or for a future's contract named by its month, which it finds only by its root; the warning says what the search matches. |
| `narrow_search` | Schwab found over 200 instruments for the pattern; a narrower one, or `asset_types`, finds fewer. |
| `fund_figures` | The fundamentals of the funds named are Schwab's figures for the fund as a whole: their P/E, EPS, margins and market cap are not a company's. |
| `partial` | The call's time ran out before every asked day was read, or every date of a page of `get_market_hours`, or Schwab failed a date of `get_market_hours` after the page's first, and `next_cursor` goes on from there; or Schwab sent its most rows, or its most orders, 3000, for part of a window, so some may be missing; or a page of `get_orders` on which an account could not be read ends the answer; or Schwab sent about its most bars, 40,000, or minute bars only from a later day than the window's first, as it keeps them only so long, so the oldest of the window are missing. Totals are null, but for `get_price_history`'s summary, which covers the bars sent. |
| `values_missing` | The values of the accounts named are missing on some of the days, and so the total's, which needs every account's: a missing value is null, never 0, and `gaps` says why and what fills it; or the local history holds no account yet. |
| `prices_missing` | The local history holds no daily close of the symbols named on days that need one, which are missing: `schwabtx prices` fetches them, and each gap gives its command. |
| `prices_provisional` | The closes of the symbols named were read before Schwab settled their candles, which it does by 06:00 New York the next day, so they may yet change: `schwabtx prices` reads them again. |
| `history_not_established` | Days of the accounts named are rebuilt across days whose transactions only `schwabtx transactions -json` files give, which nothing has established whole: a file made with `-types` holds some types only, and would leave them wrong. |
| `flows_unvalued` | The value of some flows of the accounts named is not known, so the gain over the days is null; `summary`'s `refused` names each flow and what would value it. |
| `flows_unknown` | Not every flow of the accounts named, or of the total, over the days is known: no carrier covers some of their days, their values either side of a stretch that does not agree differ by what its rows do not explain, a row may be a flow that the flows do not count, a flow's value is not known, or a sum does not fit. What flowed in and out of each, `summary`'s `inflow` and `outflow`, is null, never 0, and `refused` says why. |
| `account_failed` | One account could not be read; its row has the error's code. |
| `types_filter` | `types` leaves out the local history's rows of History exports, which have no Schwab type. |
| `raw_omitted` | Schwab's JSON was left out to stay under the size cap. |
| `list_cut` | Lists were cut to stay under the size cap; `cut` names each. |
| `value_withheld` | The server withheld a value it should not show: a bug of the server's. |

## Privacy

What reaches the model: account numbers masked as `...` and the last three
digits, Schwab's account hashes, your nicknames and the kinds you gave
accounts, figures, symbols, Schwab's descriptions of transactions, its
sentences about rejected orders, dates, and paths, with your home folder written `~`, each run of 8 or more digits
and each account number the server has seen in a path's names masked, and
a path outside your home folder shown by its file name alone; the name
that `schwabtx setup` gives the rate-limit file, `rate-` and 16 hex digits
of a hash of the app key, is shown whole. Descriptions and nicknames are
data, which the server's instructions tell the model not to take as
instructions.

What never does: a full account number, the `user` details that Schwab's
spec puts on a transaction (a person's name and login), an order's tag
beyond where the order came from (`API_TOS:TRADE_ALL` for thinkorswim,
`TA_...` for an app, whose tag may hold its developer's email address,
`[withheld]` for anything else), the app key and secret, and the login's
tokens. `include_raw` withholds a value of
Schwab's JSON under a key the server does not know, unless it is a time,
a code, a number that cannot be an account number or a number already
masked. A last pass over every string the server sends replaces any
account number it has seen, written whole or in groups such as 1234 5678
or 1234-5678, and the key, the secret and the tokens; the tests fail if it
ever finds one. A date written 2026-11-13, alone or in a time, is kept
whole, even when its digits are those of an account number.

A transaction that Schwab sends without an activity ID has a ref of its
time and the start of a digest of the row, such as
`T~20260302T143027.1f2e3d4c5b6a` (see the [store's refs](store.md#refs)).
That digest is of the whole row, its account number included, and with
the row's other fields it would give the number away, so the server never
shows it: it shows each such ref with the digest scrambled under a key of
its own, which it derives from the app secret (or, without one, makes
anew each time it starts), and `get_transaction` takes the ref as the
server shows it. So a `T~` ref in an answer is not the one that
`schwabtx` prints for the same row; `schwabtx status -review` lists the
rows that wait for you.

The server reads the local history with a reader that cannot write: it
never creates, changes or upgrades the store.

It logs to stderr, never to stdout, which carries the protocol alone. Some
desktop clients keep each server's stderr in a file. Every line has the
account numbers the server has seen, whole or in groups, the key, the
secret and the tokens replaced, and your home folder written `~`; text
from outside, such as an error's message, has every number of 8 or more
digits masked too. A line can still hold symbols, dates, masked numbers
and paths outside your home folder: read a log before you attach it to a
bug report.

## Limits

- A page of `get_positions`, `get_transactions`, `get_orders`, `get_quotes`,
  `get_price_history`, `get_option_chain`, `search_instruments`,
  `get_market_hours` or `get_value_history` stops at about 20,000 bytes, and no answer passes 24,000 bytes; one that would is cut (see
  [Cuts](#arguments-and-answers)) or, with nothing left to cut, is
  `too_big`.
- Each call has 45 seconds (`--call-timeout`, 5 s to 240 s); a walk over
  Schwab's windows that runs short answers with what it has.
- 4 calls run at once (`--max-calls`, 1 to 16); a call waits at most 10
  seconds for its turn, then answers `busy`. `auth_status` never waits. A
  call of `get_value_history` or `get_performance` that answered
  `timed_out` keeps its turn until its work stops, at the work's next
  step.
- Schwab ends a login after 7 days.
- One call reads at most 724 days of an account's transactions from
  Schwab, and asks for at most 364 days of orders.
- One call of `get_option_chain` asks for at most 40 strikes of each
  expiration, 12 with `detail: "full"`, over at most 1550 / `strike_count`
  days of expirations.
- One call of `get_market_hours` asks Schwab once for each date of its
  page, at most 14, of at most 31 dates from 7 days back to a year ahead.
- One call of `get_value_history` values at most 7,320 days, twenty
  years, and `accounts` names at most 50; `detail: "full"` shows at most
  25 accounts.
- One call of `get_performance` values days from 2000-01-01 on, and
  `accounts` names at most 50.
- One call of `get_income` has room for the months of about ten years,
  fewer with many warnings, and `accounts` names at most 50.
- One call of `get_realized_gains` takes a period of any length, unless
  many warnings fill the answer, and `accounts` names at most 50.

## Troubleshooting

- **"There is no Schwab login" though `schwabtx` works in your
  terminal.** The server reads the token file that `config.json` names,
  and `schwabtx` there uses another, from `SCHWAB_TOKEN_FILE` or the
  default. Run `schwabtx setup` in that terminal, which saves the paths it
  uses, and restart the server.
- **The client shows only "failed", or the server has no tools.** The
  client could not start the command: check that its path is absolute and
  right, and run it with `--check` in a terminal.
- **`config_unreadable`, saying the server was started with an argument
  it does not take.** A path with a space was not quoted, so it split into
  a `--config` of its first part and a stray argument. Quote it in a shell
  line, or give it as one element of `args`, as `schwabtx setup` prints
  it; `auth_status` lists every problem:

  ```
  [config_unreadable] The server was started with an argument it does not take; a path that holds a space must be quoted in a shell line, or be one element of a JSON `args` list, as `schwabtx setup` prints it.
  ```

- **The store "was last written by an older schwabtx"
  (`store_needs_update`).** Run `schwabtx status` once in your terminal;
  the server never changes the store.
- **The store "was written by a newer schwabtx" (`store_newer`).** Install
  `schwab-mcp` from the same checkout as `schwabtx`, with the `go install`
  line above, and restart it.
- **Where the logs are.** On the server's stderr, which the client keeps:
  a desktop client usually in a log file of each server's, which its
  documentation names. `--log-level info` adds a line as the server starts
  and one per call.

## Running the server

The client runs the command with these flags; no flag takes a secret, and
only `--config` takes a path. The [command's
README](../cmd/schwab-mcp/README.md) has the config file, the exit codes
and the logs.

```
--config PATH      the config file that schwabtx setup saved
--call-timeout D   each call's budget, from 5s to 240s (default 45s)
--max-calls N      how many calls may run at once, from 1 to 16 (default 4)
--log-level L      debug, info, warn or error (default warn)
--check            print what auth_status would say, for a person, and exit
--version          print the version and exit
```

## Later

This comes with a later stage of milestone 3 and is not served yet; its
name is fixed now.

- **Updating the local history**: `sync_history`, once `schwabtx sync`
  exists.
