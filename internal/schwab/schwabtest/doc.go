// Package schwabtest is a fake of Charles Schwab's Trader API for tests: a
// server that imitates Schwab's token endpoint, its authorize page and the
// account and order endpoints behind them, with Schwab's rules for tokens,
// and the fixtures it serves, which are answers in the shape Schwab sends
// them, with an index that says what request each file answers and where
// it came from.
//
// It does not import package schwab, so that package's own tests can use
// it as well as everyone else's. It is for tests only. go build would
// compile it into a program without complaint, so a lint rule in
// .golangci.yml refuses an import of it from any file but a test's.
//
// # Using it
//
// New starts a fake over HTTP and NewTLS one over HTTPS, which speaks
// HTTP/2. A client logs in to URL with AppKey, AppSecret, CallbackURL and
// Code, or through the authorize page, as a browser would. LoadFixtures
// gives the fake the fixtures' three accounts, with their transactions and
// orders, and AddAccount, AddRow and AddOrders give it others. Script, Queue, Override and OverridePath make the API
// answer as a test needs, with a handler of the test's or a canned answer,
// such as TooMany or AccessDenied, each of which says whether Schwab was
// seen sending it; FailTokens does the same for the token endpoint.
// Requests, APICalls, TokenRequests and Grants say what the fake was sent.
//
// # What it imitates
//
// The token endpoint takes the app's key and secret by Basic auth and a
// form. A login ends every earlier login's refresh tokens, since Schwab
// allows one login at a time. A refresh gives a new access token and the
// same refresh token, leaves the older access tokens working, and does not
// extend the login's 7 days. An access token lapses expires_in seconds
// after it is issued, 1800 unless SetExpiresIn says otherwise. A refresh
// token that no longer works is refused with Refusal2026, every time. The
// tokens hold ".", "-", "_", "=" and "@", as Schwab's do; see AccessToken.
//
// The authorize page sends the browser to CallbackURL with a code, which
// works once within 30 seconds, a session ID, and the state it was sent.
//
// The API answers a request only with a working access token. Without
// one it answers Schwab's 401, NotAuthorized's body with an ID of its own.
// Each answer the fake builds itself carries a correlation ID and a
// request ID, UUIDs from a counter (00000000-0000-4000-8000-000000000001,
// and so on), the first spelled as Schwab's spec spells it:
// Schwab-Client-CorrelId on a success and Schwab-Client-CorrelID on an
// error.
//
// The account endpoints answer from the fake's accounts, each with its
// rows of transactions, as the bytes a test or a fixture gave: a list is
// its elements as given, joined, and nothing is encoded again, so a
// client meets Schwab's escapes, numbers and repeated keys as they are.
// The accounts are listed in the order they were added; GET /accounts
// sends them without positions unless fields=positions asks for them; an
// account number or hash the fake does not know gets Schwab's 400
// Invalid account number. A window of transactions gets the account's
// rows in it, [] past its history, as TransactionRules says: by default
// at most MaxTransactions, the newest kept, grouped by type in the spec's
// order and newest first within each type. An account's orders, and every
// account's, are those entered in the window, both ends included, newest
// first by entry and a larger orderId first at one time, of status= only
// when it is set, and at most maxResults, MaxOrders by default; an order is
// found by its orderId in its own account only. GET /userPreference sends
// what SetUserPreference set, or one built from the accounts. GET
// /marketdata/v1/quotes sends the quote of each symbol asked that SetQuotes
// or LoadFixtures set, in the order asked and each once, a future's root
// asking for its contract, and lists the others in an errors entry, last;
// GET /marketdata/v1/pricehistory makes up candles from a stock's, fund's
// or index's last price on the NYSE's sessions of the window asked, up to
// the fake's clock, as priceHistoryAnswer says, and sends none for any
// other symbol; SetDailyBars sets a symbol's daily candles exactly,
// SetPriceHistoryAnswer what a kind of symbol gets, and SetDayPhases the
// phases of a day's candle. GET /marketdata/v1/chains filters the chain
// that SetChains or LoadFixtures set for the symbol by the request's side,
// dates, month, strike count about the price or strike, range, option type
// and underlying's quote, from the fake's New York date on, its days
// counted from that date, as chainsAnswer says; it answers a stock, fund
// or index that the world quotes without a chain with a chain without
// contracts, and any other symbol with Schwab's 400. GET
// /marketdata/v1/expirationchain sends the expirations that
// SetExpirationChain or LoadFixtures set for the symbol, or else the dates
// of its chain, from the fake's New York date on, or else an empty list.
// GET /marketdata/v1/instruments searches the instruments that
// SetInstruments or LoadFixtures set, by each of Schwab's projections, as
// instrumentsAnswer says: exact symbols in the order asked, a future's root
// finding a contract, with each one's fundamental block for the
// fundamental projection, or a regular expression or a word over symbols
// or descriptions, in the world's order; {} when nothing is found. GET
// /marketdata/v1/instruments/{cusip} sends the instrument of that CUSIP,
// and answers any other with 400 and an error whose status is "404", as
// Schwab is reported to. GET /marketdata/v1/markets, and
// /marketdata/v1/markets/{market_id} for one market, send the hours of the
// markets asked on the date asked, or the fake's New York date, from the
// NYSE's calendar (package nyse) in Schwab's windows of 2026, as
// MarketHoursBody says, and refuse a date more than 7 days before the
// fake's date or more than a year after it with Schwab's 400s. GET
// /marketdata/v1/movers/{symbol_id} sends the movers that SetMovers or
// LoadFixtures set for the index on a date of the fake's clock with a
// session, and none on a date without one, as moversAnswer says. A path
// under /trader/v1/ or /marketdata/v1/ that no Route serves and nothing
// else answers gets a 404 that says it is the fake's.
//
// # How it reads a row
//
// A Row's JSON is any JSON object. Its activityId, if it is an integer or
// a string holding one, is the row's id, which transactions/{id} finds it
// by; a row with any other activityId, or none, has no id, and is served
// in lists only, after the rows with ids at the same time. Its time is
// Row.Time, or else its JSON's, in Schwab's form (2026-08-04T15:22:41+0000)
// or RFC 3339's, with or without a fraction; a row without one is refused,
// since windows need it. Its type is Row.Type, or else its JSON's, if a
// string. Its tradeDate, its legs' symbols and the ~SYM that ends its
// description are read once, leniently, for FilterOnTradeDate and symbol=.
//
// # How it answers an API request
//
//  1. OnAPI's hook sees the request, once it is routed.
//  2. The request is counted, in APICalls; AllRequests counts every
//     request of any kind.
//  3. Without a working access token it gets the 401, and nothing below
//     happens.
//  4. It is recorded, in Requests.
//  5. A method other than GET or HEAD gets a 405, a guess that says so,
//     and nothing below happens: the fake serves GET and HEAD alone,
//     though Schwab takes POST, PUT and DELETE on the paths of orders, so
//     a test that scripts its answers still sees a request sent with
//     another method fail.
//  6. The answer is the first of: the next Script entry; the route's next
//     Queue entry; the route's Override, or, for a path that no Route
//     serves, OverridePath's handler for it; the answer LoadRecording
//     loaded for exactly this method, path and query; the fake's own. A
//     nil Script or Queue entry is taken from its list but answers
//     nothing, so the request goes on down the list.
//
// Steps 2 to 6 are one step under the fake's lock, and every handler runs
// after the lock is released, so a handler may call the Server's methods.
// So may OnAPI's and OnToken's hooks, which run without the lock. OnGrant's
// hook, the clock given to SetNow and TransactionRules.MaxWindow run under
// the lock, and must not. A method that is given bad input fails the test
// with Errorf, since it may be called on one of the server's goroutines,
// and changes nothing; only New, NewTLS, Fixture, LoadFixtures and
// LoadRecording, which a test calls on its own goroutine, use Fatalf.
//
// # What is a guess, and where the fake departs from Schwab
//
//   - Code works any number of times and never lapses, so that tests can
//     log in again and again; Schwab's codes, and the authorize page's,
//     work once within 30 seconds.
//   - The authorize page leaves every access token working, though
//     Schwab's guide says that a login started there and then abandoned
//     ends the current one; RevokeAccess, which ends them all, can stand
//     in for that.
//   - A wrong app key or secret gets invalid_client with 401, a status
//     never recorded.
//   - The token endpoint's answers are application/json and carry no
//     correlation headers; whether Schwab's do is not known.
//   - A refresh keeps the refresh token and leaves the older access tokens
//     working. Clients suggest the first and nothing shows the second (the
//     roadmap's Q15); SetRotate and SetRevokeOlder give the other answers.
//   - Every body that is a guess says so in its own text, such as the
//     token endpoint's answer to a bad code, the authorize page's errors,
//     the 400s for a query the fake refuses, the 405 for a method other
//     than GET and the 404 for an unknown id, so that no output can pass
//     one off as Schwab's. Two answers that hold Schwab's words are
//     guesses in part and do not say so: the 401 to a request without any
//     token sends NotAuthorized's body, though of Schwab's answer to such
//     a request only the status was kept; and a query date alone gets the
//     wording Schwab was reported to send, in a body and with a status
//     that are guesses.
//   - A stale hash gets Invalid account number, as an account number does;
//     that is inferred, not seen.
//   - How the cap meets a request for several types, whether a window's
//     bounds are inclusive and keep their milliseconds, whether it takes
//     rows by time or by tradeDate, whether it serves the part of a window
//     after the request, and which rows symbol= keeps are not known. The
//     defaults are guesses, each settable in TransactionRules, as is the
//     longest window, one calendar year. By default symbol= keeps the rows
//     with a leg whose instrument.symbol or underlyingSymbol is the symbol.
//   - Query dates are taken as RFC 3339 instants with Z or an offset and a
//     fraction of up to 9 digits, or none; only a fraction of 3 digits
//     with Z was seen taken.
//   - Of orders, Schwab's answer to a window over a year, to a query
//     without either time, and to an id it does not know are not
//     recorded, nor how it orders a list, nor which orders maxResults
//     keeps; nor whether it serves an account's orders for a year or for 60
//     days, or every account's from 60 days back only, as its spec says.
//     The fake serves a year of either and refuses the rest with 400s and
//     a 404 that say they are guesses.
//   - Price history is made up, on Schwab's grid and hours: a minute bar
//     for every step, though Schwab sends none for a minute without trades;
//     the minute bar in progress with a finished bar's figures, though
//     Schwab's are partial; and a candle of the day in progress, which the
//     week's and the month's hold too, even before the session opens, when
//     Schwab has been seen to send none. With extended hours, a window's
//     first session has its bars from 20:00 the evening before; whether
//     Schwab sends them for a window that starts on the session's day is
//     not known. SetDayPhases gives a day's candle the phases that
//     Schwab's has been seen in, in part: none before the open, as at
//     09:00 on 2026-11-12, and none during the session either, though
//     whether Schwab serves a forming daily candle then is not known; from
//     the close, stamped at midnight in New York with 88.6% of its volume
//     and the same prices, as one capture of SPY's had that evening, though
//     how its volume grows and whether its close can change is not known;
//     and from 06:00 in New York the next calendar day, stamped at midnight
//     in Chicago with its whole volume, though when Schwab restamps it is
//     not known, only that it had by 05:57.
//   - A fund's price history, a MUTUAL_FUND quote's, is made up as a
//     stock's is, though whether Schwab serves a fund's, or a money-market
//     fund's, is not known.
//   - A symbol that the world does not quote, an option, a future and a
//     currency pair get 200 with no candles and empty true, as Schwab
//     answers a window without candles, though its answer to each is not
//     recorded and may be a 400 or a 404. SetPriceHistoryAnswer gives any
//     kind of symbol any of these answers.
//   - Of instruments, the order of a regular expression's matches, whether
//     a symbol is found in another case, how desc-search splits words,
//     whether the 4-character floor holds for the projections but
//     symbol-regex, how many symbols one request takes, what the
//     fundamental projection sends of an index, a fund, an option, a
//     future or a pair, and the exchanges of those kinds are not known:
//     the fake finds matches in its world's order and symbols in their
//     case, splits words at spaces and commas, holds no floor but
//     symbol-regex's and no bound, and sends a block only where one was
//     given. Schwab's refusals of an empty symbol, of a projection not its
//     own and of a short pattern carry its words as a client's tests keep
//     them, in a body whose title is a guess; the 400 to an unknown CUSIP
//     and to a pattern that is no regular expression say they are guesses.
//   - Of market hours, the options' pre-market from 07:30 to 09:25 and
//     equity options' post-market of 15 minutes are as Schwab served them
//     in each answer of its own date from 2026-10-20 on; the fake serves
//     them on every date, though no answer read since then of a later
//     date is known, and on an early close too, after its close at 13:00,
//     which no answer shows;
//     bond and future are closed on every date, as forex is reported to
//     be, though no answer of either on a date with a session is known;
//     the markets come option first, then equity, then the rest, in no
//     order Schwab is known to keep. Schwab's calendar of 2027, read in
//     October 2026, held none of the NYSE's holidays; the fake's follows
//     the NYSE's (markets_2027_holiday.json keeps Schwab's answer). Its
//     answers to a market it does not know, to one asked twice, to a date
//     not written 2006-01-02 and to a path of a market it does not know
//     are not recorded, and the fake's say they are guesses.
//   - Of movers, Schwab is reported to ignore the sort and the frequency,
//     and the fake does too; it sends an index's movers at every hour of a
//     date with a session, though what Schwab sends before the open or
//     after the close in 2026 is not known, and in 2024 it sent rows whose
//     change was their last price then. Its answers to an index, a sort or
//     a frequency that is none of the spec's are not recorded, and the
//     fake's say they are guesses.
package schwabtest
