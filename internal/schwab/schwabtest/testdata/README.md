# The fake Schwab's fixtures

These files are answers in the shape Schwab sends them. They are embedded in
package schwabtest, which serves them byte for byte: `Fixture` reads one,
the canned answers send the bodies under `errors/`, and `LoadRecording`
sends a recording's files. `LoadFixtures` gives the fake the hand-made
accounts, and serves each element of a list byte for byte, but joins the
elements with commas alone, without the spacing between them in the file.
`.gitattributes` keeps their bytes, line endings included, in every
checkout.

## What each file is

`index.json` has one entry per file, but itself and this README: the request
the file answers, the answer's status and headers, and where the file came
from. `Index` reads it.

Every file here today is made by hand; none is a recording.

- `account_numbers.json`, `accounts.json`, `transactions.json`,
  `transaction.json` and `user_preference.json` are answers of the account
  endpoints, written for three accounts. They are modeled on the public
  captures that docs/schwab-api.md cites, with every key Schwab is known to
  send, so that tests of the records see each one. `transactions.json`
  holds rows of two accounts over three years, which no one request
  returns. `transaction.json` sends `assetType` twice in one instrument, as
  a capture of 2024 does.
- `orders.json` and `order.json` are answers of the order endpoints, of the
  same accounts, modeled on the captures of orders that z-Wind/schwab_api
  and jwplatta/schwab_rb keep. `orders.json` holds orders of two accounts
  over two years, which no one request returns: filled ones, whose
  executions are rows of `transactions.json`, a working one, a rejected
  one, a canceled spread, and a bracket, a TRIGGER holding an OCO of two
  orders, which follows Schwab's spec, since no capture holds one.
  `order.json` is one of them with the keys of an execution's leg in
  another order, as captures of both orders are known.
- `quotes.json` and `pricehistory.json` are answers of Market Data, modeled
  on the captures of z-Wind/schwab_api, jwplatta/schwab_rb,
  2020dataanalysis/2024schwab, dshipe/maximum-pain-public and
  evargas963/Ed-s-Console-App. `quotes.json` holds a quote of each asset
  type, keyed by symbol, with every block that its type has, and the errors
  entry last; a future's `futureTradingHours` is left out, since its codes
  hold runs of eight digits. `pricehistory.json` holds five daily candles,
  stamped at midnight in Chicago, with the previous close, whose date comes
  as a float. `LoadFixtures` serves the quotes, and makes up the candles of
  any window from each quote's last price.
- `chains.json` and `expirationchain.json` are AAPL's option chain and
  expiration chain as of the close of 2026-11-13, modeled on the captures
  of z-Wind/schwab_api, dshipe/maximum-pain-public, jwplatta/schwab_rb,
  camfruss/noopt and evargas963/Ed-s-Console-App. `chains.json` holds the
  calls and puts of the six expirations to 2026-12-18 that
  `expirationchain.json` lists, and none later, so a window past that day
  finds no contracts in the fake; keyed by expiration and strike with
  a list of one contract under each strike, as Schwab sends them, and the
  underlying's quote; one contract on its last day has no volatility, one
  new strike never traded, and one listed contract was never quoted, with
  Schwab's zeros, -999 and -1 for what it has none of. `LoadFixtures`
  serves the chain, filtered by each request, and the expirations, each
  from the fake's day on, with their days counted from it.
- `instruments.json` and `instruments_fundamental.json` are answers of
  `GET /marketdata/v1/instruments`, modeled on the captures of
  z-Wind/schwab_api, owen-gordon/schwab-api-wrapper, Schwabdev and
  major/schwab-go, and on what schwab-py's live tests of 2026 report.
  `instruments.json` holds one instrument of each of `quotes.json`'s
  symbols, by symbol, each with the name, exchange and CUSIP of its
  quote's reference, an ETF as `ETF`, and a future's root answered by its
  contract, `/ESZ26:XCME`; the option's, the index's, the future's and the
  pair's have no CUSIP, which no capture shows them with.
  `instruments_fundamental.json` holds AAPL's and SPY's with their
  fundamental blocks, as of the close of 2026-11-13, figures that agree
  with `quotes.json`'s: dates as midnight with a tenth of a second, the
  twelve figures that Schwab sends as 0, whole doubles written without
  `.0` in one block and with it in the other, AAPL's market cap with an
  exponent, and SPY's company figures a fund's, as VTI's are.
  `LoadFixtures` serves both, each search finding its instruments in the
  world, and each one's CUSIP finding it.
- `markets.json`, `markets_early_close.json`, `markets_closed.json`,
  `markets_equity.json` and `markets_2027_holiday.json` are answers of
  `GET /marketdata/v1/markets` and `/markets/{market_id}`, modeled on the
  383 answers that evargas963/Ed-s-Console-App kept from 2026-10-07 to
  2026-11-19, and on those of jwplatta/schwab_rb and z-Wind/schwab_api: an
  object keyed by market, each keyed by product, option before equity.
  The first four are what the fake makes up from the NYSE's calendar for
  their requests: equity's and option's hours of 2026-11-13 in the windows
  Schwab has served since 2026-10-20, the early close of 2026-11-27, the
  five markets closed on a Sunday, one record each named by its market,
  and equity's alone by its path. `markets_2027_holiday.json` keeps what
  Schwab answered on 2026-10-07 for New Year's Day of 2027, open, with the
  options' regular session alone, which the fake, by the NYSE's calendar,
  answers closed. The fake refuses a date more than 7 days before its date
  or more than a year after it with Schwab's 400s, in the words that
  evargas963/Ed-s-Console-App's capture of 2026-10-07 keeps.
- `movers.json` and `movers_closed.json` are answers of
  `GET /marketdata/v1/movers/{symbol_id}`, modeled on the captures of
  z-Wind/schwab_api, 2020dataanalysis/2024schwab and jwplatta/schwab_rb,
  and on schwab-py's live tests of 2026: ten of the Dow's members by
  volume as of the close of 2026-11-13, AAPL's figures its quote's, and no
  movers, as Schwab sends on a date without a session. `LoadFixtures`
  serves `movers.json` as `$DJI`'s on a date with a session.
- `errors/` holds Schwab's error bodies and pages, rebuilt from community
  logs and from the gateway's documented faults. Each entry's `source` says
  which, and whether Schwab has been seen sending it. The refusals of the
  token endpoint are among them.

Every identifier in them is a fake: account numbers are
`FixtureAccounts`' or `SpareAccountNumbers`, a hash is `HashFor` of an
account number, the streamer's IDs are `StreamerCustomerID` and
`StreamerCorrelID`, an ID in an error body or a correlation header is a UUID
of the form `00000000-0000-4000-8000-NNNNNNNNNNNN` or a canned answer's
fixed ID (`corr-<status>`, `req-429`), and the one Akamai Reference is
`AkamaiReference`.

## Rules

schwabtest's tests check that:

- the files on disk are the embedded ones, and no name starts with `.` or
  `_` (`go:embed` would leave such a file out without `all:`, though git
  commits it);
- every file but this README and `index.json` has one entry, and every entry
  a file and a source;
- each file holds as many carriage returns as its entry's `cr` says;
- each file's name ends in the extension that `ExtensionFor` gives its
  bytes, whatever the answer's `Content-Type` said: `.json` for JSON,
  `.html` for a page that a browser would take for HTML, and `.txt` for
  anything else, such as a 429's white space, so that a test can pick the
  JSON files by their names;
- an entry's `headers` hold only headers whose values `KeptHeader` keeps,
  but `Content-Length`, whose name goes in `otherHeaders` with the names of
  all the rest, and every correlation ID is a fake, or empty.

## Recordings

A recording of Schwab's real answers may join these files, but only once it
is scrubbed:

- Every identifier is replaced by a fake, consistently across the
  recording, by its place and never by its value: account numbers by
  `FixtureAccounts`' and then the spares', in the order of the account
  numbers' answer, hashes by their `HashFor`, masked numbers by their
  fakes' digits in the same form, activity, order and position IDs by fakes
  of the same length in the same order, nicknames by `Account N`, the
  streamer's and the correlation IDs, errors' IDs and Akamai's Reference by
  the fakes above. They are replaced wherever they are: in a body as a
  string or a number, inside other text, in a path, a query or a header's
  value.
- Every value at every key path is classified: mapped to a fake, kept when
  it matches its grammar (an enum, a symbol, a time), or replaced by a
  placeholder (`DESCRIPTION N`, `MESSAGE N`) unless it is wording known to
  be Schwab's. A value nothing classifies refuses the file, as does an
  answer of a kind the policy does not cover, such as market data. Orders
  are left out too: the policy covers them, and holds `orders.json` and
  `order.json` to it, but no recording of real orders has been read yet.
- Amounts are refused unless the owner chooses to keep them or to scale
  them; scaling hides little, so that choice is the owner's alone.
- The scrubbed bytes are spliced, never re-encoded, so that key order,
  repeated keys, number literals and escapes stay as Schwab sent them.

The scrubber is `TestScrub` in package schwab, which reads the raw folder
that the live mode's `-live.record` keeps and writes, to a folder outside
this module, the candidate files under `recorded/<date>/`, their entries in
`entries.json`, and `review.txt`, which says what was mapped, replaced and
left out, which values it kept but for an identifier inside them, such as
a nickname in a security's name, and which rows of W-8 withholding to
decide on, without a value of the recording. It checks its output against
the recording before it writes any of it, and leaves out a file that the
tests CI runs over the files here would fail on. docs/live.md says how to
run it.

To add a recording, the owner:

1. reads `review.txt` and the candidate files;
2. copies `recorded/<date>/` here, the day it was recorded, beside the
   hand-made files and never over them, and only for a day not here yet:
   a day keeps one recording, scrubbed whole so that its fakes agree, and
   the scrubber refuses a day that is here already;
3. adds the entries of `entries.json` to `index.json`, each with source
   `recorded`, its date in `recorded` and the scrubber's version and
   amounts policy in `scrub`;
4. runs `go test ./...`, whose census, value hygiene and record checks read
   every indexed file, and commits only what passes.

The hand-made set stays as it is for `LoadFixtures` and the tests that pin
its values, and `LoadRecording` replays a day's recording. Each file of a
recording ends in the extension `ExtensionFor` gives it.

Nothing raw or partly scrubbed may be committed here, not even for a moment:
a file once pushed stays in the history and in every module download.
