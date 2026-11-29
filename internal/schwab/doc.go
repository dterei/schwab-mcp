// Package schwab is a client for the Charles Schwab Trader API: the browser
// login, the refresh of the access token, the token file that every process
// using the login shares, a Client that reads from the API, trying again
// after a failure where that is safe, under a rate limit that every process
// using the app key shares, and the records that the account and order
// endpoints, and Market Data's quote, price history, option chain,
// expiration chain, instrument, market hours and movers endpoints, return.
//
// Processes share the login through the token file. A lock file next to it
// lets one process at a time decide whether to refresh, refresh, or replace
// the login, and a process re-reads the file under the lock first, because
// another process may have refreshed the token, or logged in again, since it
// last looked. The lock is held for a file read, at most one token request
// and a file write, and nothing else is locked while it is held.
//
// They share the rate limit through a small file of its own, which each
// request locks, reads and rewrites; see ClientConfig.
//
// # Records
//
// AccountNumber, Account, Position, Transaction, Order and UserPreference,
// of the trader API, and Quote, with its Fundamental block, PriceHistory,
// OptionChain, with its OptionContracts, ExpirationChain,
// InstrumentAnswer, with its MarketInstruments and their
// InstrumentFundamental blocks, MarketHours, with its sessions' Intervals,
// and Movers, with its Movers, of Market Data, are written by hand, since
// Schwab's answers differ from its spec, and they decode leniently, so
// that a change at Schwab costs a field rather than an answer:
//
//   - Keys that the types do not know are ignored. A record's Raw keeps the
//     exact bytes that Schwab sent for it, unknown keys included. One key
//     is a problem as well: a session of market hours that SessionHours
//     has no field for, since a session dropped would change when a market
//     trades.
//   - A value of the wrong JSON type leaves its field zero, or nil, and is
//     named in the record's Problems, as is a key that every record of its
//     kind has and this one lacks. A record that is null, or not an object,
//     decodes to its zero value, with a problem. Decoding a record never
//     fails, so one odd record costs only itself.
//   - A field that Schwab sends on every record of its kind is a plain
//     value. A balance, or a flag that Schwab sends only on some records, is
//     a pointer, nil when Schwab did not send it, since 0 and false are real
//     values there. Any other field that Schwab sends only on some records
//     reads as its zero value when absent, and is left out of the record's
//     encoding, so that an encoded record holds only what Schwab sent.
//   - Times that Schwab sends as text, as the trader API sends all of its
//     own, are read by hand into a time.Time, in UTC. Market Data sends
//     most of its instants as Unix milliseconds, which its records keep as
//     the numbers sent; MillisTime reads one, but the ends of a session of
//     market hours, which come as text in New York's time with its offset,
//     are read by hand. The days of an instrument's fundamentals, which
//     come as midnight with a tenth of a second, and the date of market
//     hours, are read by hand into a Date.
//   - Where a key appears twice in an object, the last copy counts. An
//     object or array sent twice is also a problem, since encoding/json may
//     combine the copies into a value that Schwab did not send; one whose
//     last copy is null is absent, whatever its earlier copies held.
//   - No record holds a map. Where Schwab keys an object by data, as an
//     option chain keys its contracts by expiration and strike, the record
//     reads it by hand, in the order sent, into a list of its own shape
//     that keeps each key as sent, so that no key is lost or merged; a key
//     sent twice keeps its last copy, in that copy's place, with a problem.
//
// A record's Problems cover its own JSON and the objects nested in it, at
// every depth, but not the Positions inside an Account, the
// MarketInstruments of an InstrumentAnswer, nor the Movers of an answer of
// movers, which have their own. The orders that an Order holds have their
// own too, which its Problems also hold, under the key that holds them. A Quote's Problems
// hold its fundamental block's, under "fundamental", and a PriceHistory's
// its candles', under "candles". An OptionChain's hold its underlying's,
// under "underlying", and its contracts', under "callExpDateMap" or
// "putExpDateMap", the expiration and strike keys left out as array
// indexes are, with what is wrong with a map, a key or a contract that
// disagrees with its keys at the map's key; an ExpirationChain's hold its
// expirations', under "expirationList". QuoteAnswer, the answer to a
// request for quotes, is not a record: its Problems are the answer's own,
// such as a key sent twice or a value that is not an object, and each of
// its Quotes has its own. A MarketInstrument's Problems hold its
// fundamental block's, under "fundamental", and a MarketHours' its
// intervals', under their session's key, such as
// "sessionHours.regularMarket". MarketHoursAnswer, the answer to a request
// for market hours, an object keyed by market and then by product, is not
// a record either: its Problems are the answer's own, at a market's key or
// at a market's and a product's joined by a dot, and each MarketHours has
// its own.
//
// To build a type around a record, give it the record as a named field. A
// record embedded in a struct brings its UnmarshalJSON along, which would
// then decode the whole struct as the record.
package schwab
