package history

import (
	"bytes"
	"cmp"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dterei/schwab-mcp/internal/nytime"
	"github.com/dterei/schwab-mcp/internal/schwab"
	"github.com/dterei/schwab-mcp/internal/schwab/schwabtest"
)

// The portable formats' tests read portableStore, which holds the shapes
// that the plan maps (portable_plan.go): its accounts, by the ids the
// store gives them, are individual (A1), options (A2), empty (A3) and
// fileAccount (A4), whose number ends as options's does.

// portableNickname is individual's nickname in portableStore: its number,
// written with a dot, which masking does not join (mask.Text).
const portableNickname = "IRA 2947.0135"

// portableStamp is when portableStore's History exports of 2022 were
// exported, which names their securities.
const portableStamp = "20221101-090000"

// historyName returns the name schwab.com gives a History export in CSV of
// the account whose number ends with last3, exported at stamp
// (YYYYMMDD-HHMMSS).
func historyName(last3, stamp string) string {
	return "Individual_XXX" + last3 + "_Transactions_" + stamp + ".csv"
}

// nyAt returns the time h:m in New York on the day y-mo-d.
func nyAt(y int, mo time.Month, d, h, m int) time.Time {
	return time.Date(y, mo, d, h, m, 0, 0, nytime.NewYork())
}

// usdInstrument is the instrument of a CURRENCY leg.
const usdInstrument = `{"assetType": "CURRENCY", "status": "ACTIVE", "symbol": "CURRENCY_USD", "description": "USD currency",
	"instrumentId": 1, "closingPrice": 0.0}`

// txnRaw returns the raw JSON of an API transaction of the account whose
// number is number, with activity ID id, at at and booked on that New York
// day, of the type typ, with description (none when ""), net amount net
// and legs.
func txnRaw(number string, id int64, at time.Time, typ, description string, net float64, legs ...string) string {
	text := ""
	if description != "" {
		text = fmt.Sprintf(`"description": %q, `, description)
	}
	trade := midnight(nytime.DateOf(at))
	return fmt.Sprintf(`{"activityId": %d, "time": %q, %s"accountNumber": %q, "type": %q, "status": "VALID",
		"subAccount": "CASH", "tradeDate": %q, "netAmount": %v, "transferItems": [%s]}`,
		id, schwabTime(at), text, number, typ, schwabTime(trade), net, strings.Join(legs, ", "))
}

// cashLeg returns a CURRENCY leg of amount, of no cost, as a transaction
// of cash has.
func cashLeg(amount float64) string {
	return fmt.Sprintf(`{"instrument": %s, "amount": %v, "cost": 0.0}`, usdInstrument, amount)
}

// feeLeg returns a trade's CURRENCY leg of a fee of fee, of the type
// feeType (none when ""): its amount the fee, its cost minus the fee; a
// fee below 0 is a credit.
func feeLeg(feeType string, fee float64) string {
	typ := ""
	if feeType != "" {
		typ = fmt.Sprintf(`, "feeType": %q`, feeType)
	}
	return fmt.Sprintf(`{"instrument": %s, "amount": %v, "cost": %v%s}`, usdInstrument, fee, -fee, typ)
}

// stockOf returns the instrument of a stock.
func stockOf(symbol string, id int64) string {
	return fmt.Sprintf(`{"assetType": "EQUITY", "status": "ACTIVE", "symbol": %q, "instrumentId": %d, "closingPrice": 1.0,
		"type": "COMMON_STOCK"}`, symbol, id)
}

// optionOf returns the instrument of an option of the OCC symbol occ, of
// 100 shares a contract.
func optionOf(t *testing.T, occ string, id int64) string {
	t.Helper()
	o, ok := schwab.ParseOCC(occ)
	if !ok {
		t.Fatalf("%q is no OCC symbol", occ)
	}
	return fmt.Sprintf(`{"assetType": "OPTION", "status": "ACTIVE", "symbol": %q, "instrumentId": %d, "closingPrice": 1.0,
		"expirationDate": "%sT04:00:00+0000", "optionPremiumMultiplier": 100, "putCall": %q, "strikePrice": %v,
		"type": "VANILLA", "underlyingSymbol": %q}`,
		occ, id, o.Expiration, o.PutCall, float64(o.StrikeThousandths)/1000, o.Root)
}

// securityLeg returns a leg of quantity of instrument, at cost and price,
// with its position effect (none when "").
func securityLeg(instrument string, quantity, cost, price float64, effect string) string {
	e := "null"
	if effect != "" {
		e = `"` + effect + `"`
	}
	return fmt.Sprintf(`{"instrument": %s, "amount": %v, "cost": %v, "price": %v, "positionEffect": %s}`,
		instrument, quantity, cost, price, e)
}

// The History exports of portableStore, of 2022: empty's, newest first as
// Schwab writes them, of every family of rows; and individual's, oldest
// first, which receives empty's journals of cash and of shares.
var (
	portableEmptyHistory = historyCSV(
		csvRow{"05/17/2022", "Return Of Capital", "VTI", "VANGUARD TOTAL STOCK MARKET ETF", "", "", "", "$2.00"},
		csvRow{"05/16/2022", "Frobnicate", "", "SOMETHING NEW", "", "", "", "$0.50"},
		csvRow{"05/13/2022", "Futures MM Sweep", "", "FUTURES MM SWEEP", "", "", "", "$100.00"},
		csvRow{"05/12/2022", "Cancel Buy", "IWM", "ISHARES RUSSELL 2000 ETF", "3", "$180.00", "", "-$540.00"},
		csvRow{"05/11/2022", "Buy", "IWM", "ISHARES RUSSELL 2000 ETF", "3", "$180.00", "", "-$540.00"},
		csvRow{"05/10/2022", "Cancel Buy", "QQQ", "INVESCO QQQ", "2", "$300.00", "", "$600.00"},
		csvRow{"05/09/2022", "Buy", "QQQ", "INVESCO QQQ", "2", "$300.00", "", "-$600.00"},
		csvRow{"05/06/2022", "Full Redemption Adj", "000000CC1", "US TREASURY BILL 05/05/22 XXX**MATURED**", "", "", "", "$10000.00"},
		csvRow{"05/06/2022", "Full Redemption", "000000CC1", "US TREASURY BILL 05/05/22 XXX**MATURED**", "-10,000", "", "", ""},
		csvRow{"05/05/2022", "Cash Merger", "ACQD", "ACQUIRED CO", "", "", "", "$1200.00"},
		csvRow{"05/05/2022", "Cash Merger Adj", "ACQD", "ACQUIRED CO", "-30", "", "", ""},
		csvRow{"05/04/2022", "Cash In Lieu", "NEWCO", "NEWCO INC", "", "", "", "$3.12"},
		csvRow{"05/03/2022", "Reverse Split", "OLDCO", "OLDCO INC XXXREVERSE SPLIT EFF: 05/03/22", "-100", "", "", ""},
		csvRow{"05/03/2022", "Reverse Split", "NEWCO", "NEWCO INC", "10", "", "", ""},
		csvRow{"05/02/2022 as of 04/29/2022", "Stock Split", "VTI", "VANGUARD TOTAL STOCK MARKET ETF", "5", "", "", ""},
		csvRow{"04/12/2022", "Buy", "912828ZT0", "US TREASURY NOTE 0.25% 05/31/25", "2,000", "$99.50", "", "-$2005.40"},
		csvRow{"04/11/2022", "Security Transfer", "000000DD8", "US TREASURY NOTE 2.5% 05/15/29", "5,000", "$99.00", "", ""},
		csvRow{"04/08/2022", "Security Transfer", "MSFT", "MICROSOFT CORP", "4", "$250.00", "", ""},
		csvRow{"04/08/2022", "Security Transfer", "AAPL", "APPLE INC", "20", "", "", ""},
		csvRow{"04/07/2022", "Journaled Shares", "VTI", "VANGUARD TOTAL STOCK MARKET ETF", "-3", "", "", ""},
		csvRow{"04/06/2022", "Journal", "", "JOURNAL TO ...135", "", "", "", "-$500.00"},
		csvRow{"04/05/2022", "Wire Sent", "", "WIRED FUNDS DISBURSED", "", "", "$15.00", "-$1015.00"},
		csvRow{"04/01/2022", "Service Fee", "", "SERVICE FEE", "", "", "", "-$25.00"},
		csvRow{"03/31/2022", "Margin Interest", "", "MARGIN INTEREST", "", "", "", "-$4.10"},
		csvRow{"03/31/2022", "Credit Interest", "", "SCHWAB1 INT 03/01-03/30", "", "", "", "$0.21"},
		csvRow{"03/21/2022 as of 03/18/2022", "Expired", "ABCD 03/18/2022 25.00 C", "CALL ABCD INC $25 EXP 03/18/22", "1", "", "", ""},
		csvRow{"03/03/2022", "Reinvestment Adj", "VTI", "VANGUARD TOTAL STOCK MARKET ETF", "", "", "", "$0.05"},
		csvRow{"03/03/2022", "Qual Div Reinvest Adj", "VTI", "VANGUARD TOTAL STOCK MARKET ETF", "", "", "", "-$0.05"},
		csvRow{"03/02/2022", "Div Adjustment", "XYZ", "XYZ CORP", "", "", "", "-$0.50"},
		csvRow{"03/02/2022", "Qualified Dividend", "XYZ", "XYZ CORP", "", "", "", "$10.00"},
		csvRow{"03/01/2022", "Reinvest Shares", "VTI", "VANGUARD TOTAL STOCK MARKET ETF", "0.04", "$210.00", "", "-$8.40"},
		csvRow{"03/01/2022", "NRA Withholding", "VTI", "VANGUARD TOTAL STOCK MARKET ETF", "", "", "", "-$3.60"},
		csvRow{"03/01/2022", "Reinvest Dividend", "VTI", "VANGUARD TOTAL STOCK MARKET ETF", "", "", "", "$12.00"},
		csvRow{"02/23/2022", "Buy", "XYZ", "XYZ CORP", "100", "$45.00", "", "-$4500.00"},
		csvRow{"02/22/2022 as of 02/18/2022", "Assigned", "XYZ 02/18/2022 45.00 P", "PUT XYZ CORP $45 EXP 02/18/22", "1", "", "", ""},
		csvRow{"02/22/2022 as of 02/18/2022", "Expired", "XYZ 02/18/2022 40.00 P", "PUT XYZ CORP $40 EXP 02/18/22", "1", "", "", ""},
		csvRow{"02/21/2022", "Buy", "VTI", "VANGUARD TOTAL STOCK MARKET ETF", "1", "$200.00", "", "-$200.00"},
		csvRow{"02/21/2022", "Sell", "VTI", "VANGUARD TOTAL STOCK MARKET ETF", "1", "$201.00", "", "$201.00"},
		csvRow{"02/01/2022", "Buy", "000000CC1", "US TREASURY BILL 05/05/22", "10,000", "$99.75", "", "-$9975.00"},
		csvRow{"01/21/2022", "Buy", "ACQD", "ACQUIRED CO", "30", "$35.00", "", "-$1050.00"},
		csvRow{"01/20/2022", "Buy", "OLDCO", "OLDCO INC", "100", "$1.00", "", "-$100.00"},
		csvRow{"01/18/2022", "Buy to Open", "ABCD 03/18/2022 25.00 C", "CALL ABCD INC $25 EXP 03/18/22", "1", "$0.50", "$0.66", "-$50.66"},
		csvRow{"01/14/2022", "Sell to Open", "XYZ 02/18/2022 45.00 P", "PUT XYZ CORP $45 EXP 02/18/22", "1", "$1.50", "$0.66", "$149.34"},
		csvRow{"01/13/2022", "Sell to Open", "XYZ 02/18/2022 40.00 P", "PUT XYZ CORP $40 EXP 02/18/22", "1", "$1.00", "$0.66", "$99.34"},
		csvRow{"01/12/2022", "Sell to Close", "XYZ 02/18/2022 55.00 C", "CALL XYZ CORP $55 EXP 02/18/22", "1", "$3.00", "$0.66", "$299.34"},
		csvRow{"01/11/2022", "Buy to Open", "XYZ 02/18/2022 55.00 C", "CALL XYZ CORP $55 EXP 02/18/22", "1", "$2.00", "$0.66", "-$200.66"},
		csvRow{"01/10/2022", "Buy to Cover", "ABCD", "ABCD INC", "50", "$18.00", "$0.65", "-$900.65"},
		csvRow{"01/07/2022", "Sell Short", "ABCD", "ABCD INC", "50", "$20.00", "$0.65", "$999.35"},
		csvRow{"01/06/2022", "Buy", "VTI", "VANGUARD TOTAL STOCK MARKET ETF", "1", "$206.00", "", "-$206.00"},
		csvRow{"01/06/2022", "Sell", "VTI", "VANGUARD TOTAL STOCK MARKET ETF", "0.5", "$205.00", "", "$102.50"},
		csvRow{"01/05/2022", "Sell", "XYZ", "XYZ CORP", "40", "$51.00", "$0.05", "$2039.95"},
		csvRow{"01/05/2022", "Buy", "XYZ", "XYZ CORP", "100", "$50.00", "", "-$5000.00"},
		csvRow{"01/04/2022", "Buy", "VTI", "VANGUARD TOTAL STOCK MARKET ETF", "10", "$200.00", "$1.00", "-$2001.00"},
		csvRow{"01/03/2022", "MoneyLink Deposit", "", "TFR FROM BANK", "", "", "", "$20000.00"},
	)
	portableIndividualHistory = historyCSV(
		csvRow{"02/01/2022", "MoneyLink Transfer", "", "Tfr BANK, HOLDER", "", "", "", "$3000.00"},
		csvRow{"02/02/2022", "Buy", "SCHD", "SCHWAB US DIVIDEND EQUITY ETF", "20", "$75.00", "", "-$1500.00"},
		csvRow{"02/15/2022", "Qualified Dividend", "SCHD", "SCHWAB US DIVIDEND EQUITY ETF", "", "", "", "$5.00"},
		csvRow{"03/01/2022", "Buy", "SPY", "SPDR S&P 500 ETF", "1", "$430.00", "", "-$430.00"},
		csvRow{"03/15/2022", "Sell", "SCHD", "SCHWAB US DIVIDEND EQUITY ETF", "5", "$78.00", "$0.01", "$389.99"},
		csvRow{"03/31/2022", "Credit Interest", "", "SCHWAB1 INT 03/01-03/30", "", "", "", "$0.05"},
		csvRow{"04/06/2022", "Journal", "", "JOURNAL FRM ...783", "", "", "", "$500.00"},
		csvRow{"04/07/2022", "Journaled Shares", "VTI", "VANGUARD TOTAL STOCK MARKET ETF", "3", "", "", ""},
		csvRow{"04/20/2022", "Sell", "SPY", "SPDR S&P 500 ETF", "1", "$412.00", "$0.01", "$411.99"},
		csvRow{"04/20/2022", "Buy", "SPY", "SPDR S&P 500 ETF", "2", "$410.00", "", "-$820.00"},
		csvRow{"04/29/2022", "Bank Interest", "", "BANK INT 040122-042922 SCHWAB BANK", "", "", "", "$0.11"},
	)
)

// portableLate is the History export of options of June 2025, inside its
// API rows' days: a buy that no API row is, held out until you say it is
// none of them, which an API row that comes later may be (late_api_row).
var portableLate = historyCSV(csvRow{"06/10/2025", "Buy", "XYZ", "XYZ CORP", "1", "$50.00", "", "-$50.00"})

// portableMade is the store that portableStore copies, made once, by the
// first test that asks for it, in the template's directory, which TestMain
// removes: its making costs a few seconds under -race.
var portableMade struct {
	once sync.Once
	// path is the store's file, "" when it could not be made.
	path string
}

// portableStore returns a copy of the store that fillPortable makes, on a
// clock that moves, an hour after the clock that made it.
func portableStore(t *testing.T) *Store {
	t.Helper()
	portableMade.once.Do(func() {
		path := filepath.Join(filepath.Dir(template), "portable.db")
		b, err := os.ReadFile(template)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := Open(t.Context(), Options{Path: path, Now: tickingNow()})
		if err != nil {
			t.Fatal(err)
		}
		fillPortable(t, s)
		// The last connection to close takes the -wal and -shm with it.
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		portableMade.path = path
	})
	if portableMade.path == "" {
		t.Fatal("the portable store could not be made: see the test that made it")
	}
	var ticks atomic.Int64
	s, err := Open(t.Context(), Options{Path: copyFile(t, portableMade.path), Now: func() time.Time {
		return testNow.Add(time.Hour + time.Duration(ticks.Add(1))*time.Second)
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// fillPortable records into s, on a clock that moves, what portableStore
// holds of four accounts:
//
//   - empty's History export of 2022 (portableEmptyHistory), newest first,
//     and individual's (portableIndividualHistory), oldest first, between
//     which a journal of cash and one of shares pair;
//   - individual's and options's API rows of 2025, each account's as one
//     complete read: trades with and without fees, a spread, a straddle, a
//     futures option and a future, dividends and their withholding, a W-8
//     refund, an ADR fee, interest paid and charged, journals of cash and of
//     shares between the two, one a day apart, a journal to an account
//     outside the store, a sweep pair, a short sale and its cover, a trade
//     with a credit of fees, a RECEIVE_AND_DELIVER and a MONEY_MARKET row;
//   - options's History export of June 2025 (portableLate), whose buy you
//     said is none of the API's, and then a late API row that may be it;
//   - fileAccount's History export of one deposit, whose number ends as
//     options's does;
//   - two snapshots of the fixtures' three accounts, options's MARGIN, of a
//     debit at the first;
//   - the nicknames of user_preference.json, individual's portableNickname.
func fillPortable(t *testing.T, s *Store) {
	t.Helper()
	ctx := t.Context()
	var numbers []schwab.AccountNumber
	if err := json.Unmarshal(schwabtest.Fixture(t, "account_numbers.json"), &numbers); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordAccountNumbers(ctx, readAt(testNow), numbers); err != nil {
		t.Fatal(err)
	}
	var prefs schwab.UserPreference
	if err := json.Unmarshal(schwabtest.Fixture(t, "user_preference.json"), &prefs); err != nil {
		t.Fatal(err)
	}
	for i := range prefs.Accounts {
		if prefs.Accounts[i].AccountNumber == individual {
			prefs.Accounts[i].NickName = portableNickname
		}
	}
	if err := s.RecordPreferences(ctx, readAt(testNow), prefs); err != nil {
		t.Fatal(err)
	}

	importFiles(t, s, ImportOptions{Account: empty, Completeness: "complete"},
		historyName("783", portableStamp), portableEmptyHistory)
	importFiles(t, s, ImportOptions{Account: individual, Completeness: "complete"},
		historyName("135", portableStamp), portableIndividualHistory)

	ny := func(mo time.Month, d, h, m int) time.Time { return nyAt(2025, mo, d, h, m) }
	aapl, bnd, meta, xyz := stockOf("AAPL", 1973757747), stockOf("BND", 4417302), stockOf("META", 1940083512), stockOf("XYZ", 1854092)
	start, end := nyAt(2025, time.January, 1, 0, 0), nyAt(2026, time.January, 1, 0, 0)
	read := func(number string, raws ...string) {
		r := listRead(number, start, end, end)
		for _, raw := range raws {
			r.Rows = append(r.Rows, decodeRow(t, raw))
		}
		record(t, s, r)
	}
	read(individual,
		txnRaw(individual, 101, ny(time.January, 6, 10, 0), "ELECTRONIC_FUND", "ACH Credit Received", 5000, cashLeg(5000)),
		txnRaw(individual, 102, ny(time.January, 7, 10, 0), "TRADE", "", -2000.65,
			feeLeg("COMMISSION", 0.65), securityLeg(aapl, 10, -2000, 200, "OPENING")),
		txnRaw(individual, 103, ny(time.January, 8, 10, 0), "TRADE", "", -3000,
			securityLeg(meta, 5, -3000, 600, "OPENING")),
		txnRaw(individual, 104, ny(time.February, 3, 10, 0), "TRADE", "", 839.98,
			feeLeg("SEC_FEE", 0.02), securityLeg(aapl, -4, 840, 210, "CLOSING")),
		txnRaw(individual, 105, ny(time.February, 10, 10, 0), "TRADE", "", -1440,
			securityLeg(bnd, 20, -1440, 72, "OPENING")),
		txnRaw(individual, 106, ny(time.March, 3, 10, 54), "DIVIDEND_OR_INTEREST", "Ordinary Dividend~BND", 3.86, cashLeg(3.86)),
		txnRaw(individual, 107, ny(time.March, 3, 10, 55), "JOURNAL", "W-8 Withholding~BND", -1.16, cashLeg(-1.16)),
		txnRaw(individual, 108, ny(time.March, 3, 10, 56), "TRADE", "Dividend Reinvest", -2.7,
			securityLeg(bnd, 0.0378, -2.7, 71.42857, "OPENING")),
		txnRaw(individual, 109, ny(time.March, 10, 11, 30), "JOURNAL", "JOURNAL TO ...398", -100, cashLeg(-100)),
		txnRaw(individual, 110, ny(time.March, 11, 11, 30), "JOURNAL", "JOURNAL SHS TO ...398", 0,
			securityLeg(meta, -5, 0, 0, "")),
		txnRaw(individual, 111, ny(time.March, 12, 11, 30), "JOURNAL", "BANK SWEEP TO BROKERAGE", 50, cashLeg(50)),
		txnRaw(individual, 112, ny(time.March, 13, 11, 30), "JOURNAL", "BANK SWEEP FROM BROKERAGE", -50, cashLeg(-50)),
		txnRaw(individual, 113, ny(time.March, 14, 11, 30), "JOURNAL", "JOURNAL TO ...999", -75, cashLeg(-75)),
		txnRaw(individual, 114, ny(time.March, 20, 11, 30), "JOURNAL", "JOURNAL TO ...398", -250, cashLeg(-250)),
		txnRaw(individual, 115, ny(time.March, 24, 10, 0), "JOURNAL", "W-8 Withholding~BND", 0.4, cashLeg(0.4)),
		txnRaw(individual, 116, ny(time.April, 8, 10, 0), "DIVIDEND_OR_INTEREST", "Foreign Tax Withheld~AAPL", -0.5, cashLeg(-0.5)),
		txnRaw(individual, 117, ny(time.April, 8, 10, 1), "DIVIDEND_OR_INTEREST", "ADR Fee~AAPL", -0.1, cashLeg(-0.1)),
		txnRaw(individual, 118, ny(time.April, 30, 17, 0), "DIVIDEND_OR_INTEREST", "Free Balance Interest Adjustment", 0.42, cashLeg(0.42)),
		txnRaw(individual, 119, ny(time.May, 30, 17, 0), "DIVIDEND_OR_INTEREST", "MARGIN INTEREST", -3.21, cashLeg(-3.21)),
	)
	read(options,
		txnRaw(options, 201, ny(time.January, 14, 0, 15), "TRADE", "", -1052.82,
			feeLeg("COMMISSION", 1.5), feeLeg("FUTURES_EXCHANGE_FEE", 1.3), feeLeg("", 0.02),
			securityLeg(`{"assetType": "OPTION", "status": "ACTIVE", "symbol": "/ESH25_P5050:XCME",
				"description": "E-MINI S&P 500 OPTIONS MAR 25 5050 PUT", "instrumentId": 205187341, "closingPrice": 21.0,
				"expirationDate": "2025-03-21T04:00:00+0000", "optionPremiumMultiplier": 50, "putCall": "PUT",
				"strikePrice": 5050, "type": "VANILLA", "underlyingSymbol": ".ESH25:XCME"}`, 1, -1050, 21, "OPENING")),
		txnRaw(options, 202, ny(time.January, 21, 11, 5), "TRADE", "", -400.67,
			feeLeg("COMMISSION", 0.65), feeLeg("OPT_REG_FEE", 0.02),
			securityLeg(optionOf(t, "XYZ   250221P00040000", 219771034), 2, -400, 2, "OPENING")),
		txnRaw(options, 203, ny(time.February, 21, 16, 0), "RECEIVE_AND_DELIVER",
			"Removed due to Expiration XYZ 02/21/2025 40.00 P", 0,
			securityLeg(optionOf(t, "XYZ   250221P00040000", 219771034), -2, 0, 0, "CLOSING")),
		txnRaw(options, 204, ny(time.March, 10, 11, 30), "JOURNAL", "JOURNAL FRM ...135", 100, cashLeg(100)),
		txnRaw(options, 205, ny(time.March, 11, 11, 30), "JOURNAL", "JOURNAL SHS FRM ...135", 0,
			securityLeg(meta, 5, 0, 0, "")),
		txnRaw(options, 206, ny(time.March, 21, 11, 30), "JOURNAL", "JOURNAL FRM ...135", 250, cashLeg(250)),
		txnRaw(options, 207, ny(time.April, 1, 10, 0), "TRADE", "", 499.35,
			feeLeg("COMMISSION", 0.65), securityLeg(xyz, -10, 500, 50, "OPENING")),
		txnRaw(options, 208, ny(time.April, 2, 10, 0), "TRADE", "", -101.3,
			feeLeg("COMMISSION", 1.3),
			securityLeg(optionOf(t, "XYZ   250620C00050000", 300001), 1, -300, 3, "OPENING"),
			securityLeg(optionOf(t, "XYZ   250620C00060000", 300002), -1, 200, 2, "OPENING")),
		txnRaw(options, 209, ny(time.April, 3, 10, 0), "MONEY_MARKET", "MONEY MARKET PURCHASE", 100, cashLeg(100)),
		txnRaw(options, 210, ny(time.April, 9, 10, 0), "TRADE", "", -501.3,
			feeLeg("COMMISSION", 1.3),
			securityLeg(optionOf(t, "XYZ   250620C00055000", 300003), 1, -260, 2.6, "OPENING"),
			securityLeg(optionOf(t, "XYZ   250620P00055000", 300004), 1, -240, 2.4, "OPENING")),
		txnRaw(options, 211, ny(time.April, 15, 10, 0), "TRADE", "", -2.25,
			feeLeg("COMMISSION", 1.5), feeLeg("FUTURES_EXCHANGE_FEE", 0.75),
			securityLeg(`{"assetType": "FUTURE", "status": "ACTIVE", "symbol": "/ESM25", "description": "E-MINI S&P 500 FUTURES JUN 25",
				"instrumentId": 205100001, "closingPrice": 5600.0}`, 1, 0, 5600, "OPENING")),
		txnRaw(options, 212, ny(time.May, 2, 10, 0), "TRADE", "", -500.65,
			feeLeg("COMMISSION", 0.65), securityLeg(xyz, 10, -500, 50, "CLOSING")),
		txnRaw(options, 213, ny(time.May, 5, 10, 0), "TRADE", "", -99.5,
			feeLeg("COMMISSION", -0.5), securityLeg(xyz, 2, -100, 50, "OPENING")),
		txnRaw(options, 214, ny(time.June, 2, 10, 0), "TRADE", "", 1199.98,
			feeLeg("SEC_FEE", 0.02), securityLeg(meta, -2, 1200, 600, "CLOSING")),
		txnRaw(options, 215, ny(time.July, 15, 10, 40), "DIVIDEND_OR_INTEREST", "Ordinary Dividend~XYZ", 25, cashLeg(25)),
	)

	importFiles(t, s, ImportOptions{Account: options}, historyName("398", "20250701-090000"), portableLate)
	decide(t, s, Decision{Kind: "match", Subject: subjectOf(portableLate, 1), Value: "none"})
	importFiles(t, s, ImportOptions{}, "late.json", cliJSON(t,
		txnRaw(options, 216, ny(time.June, 10, 10, 0), "TRADE", "", -50, securityLeg(xyz, 1, -50, 50, "OPENING"))))

	importFiles(t, s, ImportOptions{Account: fileAccount}, exportName(portableStamp, "csv"),
		historyCSV(csvRow{"06/01/2022", "MoneyLink Deposit", "", "TFR FROM BANK", "", "", "", "$700.00"}))

	margin := fixtureAccount(t, options, "\"maintenanceRequirement\": 1081.02,\n        \"marginBalance\": 0.0,",
		"\"maintenanceRequirement\": 1081.02,\n        \"marginBalance\": -1250.5,")
	importFile(t, s, "snapshots.jsonl",
		snapshotLine(t, time.Date(2025, time.June, 30, 22, 0, 0, 0, time.UTC),
			fixtureAccount(t, individual), margin, fixtureAccount(t, empty))+"\n"+
			snapshotLine(t, time.Date(2025, time.December, 31, 22, 0, 0, 0, time.UTC),
				fixtureAccount(t, individual), fixtureAccount(t, options), fixtureAccount(t, empty)))
}

// portableOf reads what a portable format reads of s under o, as Export
// does, with each account's cash.
func portableOf(t *testing.T, s *Store, o ExportOptions) *portable {
	t.Helper()
	var p *portable
	err := s.withRead(t.Context(), func(r *rtx) error {
		var account sql.NullInt64
		if o.Account != "" {
			id, err := selectAccount(&wtx{tx: r.tx, ctx: r.ctx}, o.Account, false)
			if err != nil {
				return err
			}
			account = sql.NullInt64{Int64: id, Valid: true}
		}
		var err error
		p, err = readPortable(r, o, account, true)
		return err
	})
	if err != nil {
		t.Fatalf("reading %+v: %v", o, err)
	}
	return p
}

// planTotals are what a plan's moves come to: each account's cash in
// cents, as the moves change it, and the units of each security that the
// moves bring into each account, less those they take out, by account and
// the security's id (instrument.id).
type planTotals struct {
	cash  map[int64]int64
	units map[unitKey]*big.Rat
}

// A unitKey names a security in an account.
type unitKey struct {
	account int64
	id      string
}

// addUnits adds n units of the security id, times sign, to account's in
// units.
func addUnits(units map[unitKey]*big.Rat, account int64, id string, n *big.Rat, sign int) {
	k := unitKey{account, id}
	if units[k] == nil {
		units[k] = new(big.Rat)
	}
	if sign < 0 {
		units[k].Sub(units[k], n)
	} else {
		units[k].Add(units[k], n)
	}
}

// moveKeys returns the rows that m stands for: its row, the rows of its
// account that its refs join with "+", and the other side of a transfer.
func moveKeys(m move) []portableKey {
	keys := []portableKey{{m.x.AccountID, m.x.Ref}}
	refs, _, _ := strings.Cut(m.refs, " leg ")
	for ref := range strings.SplitSeq(refs, "+") {
		if k := (portableKey{m.x.AccountID, ref}); !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	if m.to != nil {
		keys = append(keys, portableKey{m.to.AccountID, m.to.Ref})
	}
	return keys
}

// rowUnits returns the units of each security that x moves, signed, by the
// security's id: its quantity times its security's multiplier, as the
// plan reads them (instrumentOf); a spread's, which has no quantity, leg
// by leg. It reports false for a row whose shares name no security.
func rowUnits(p *portable, x *LedgerRow) (map[string]*big.Rat, bool) {
	out := map[string]*big.Rat{}
	add := func(key, symbol string, micros int64) bool {
		in, ok := p.instrumentOf(key, symbol)
		if !ok {
			return false
		}
		u := new(big.Rat).SetFrac64(micros, 1e6)
		u.Mul(u, new(big.Rat).SetFloat64(in.multiplier))
		if out[in.id()] == nil {
			out[in.id()] = new(big.Rat)
		}
		out[in.id()].Add(out[in.id()], u)
		return true
	}
	if x.QuantityMicros != nil {
		return out, *x.QuantityMicros == 0 || add(x.SecurityKey, x.Symbol, *x.QuantityMicros)
	}
	for _, l := range p.legs[portableKey{x.AccountID, x.Ref}] {
		if l.AssetType != "CURRENCY" && l.QuantityMicros != nil && *l.QuantityMicros != 0 &&
			!add(l.SecurityKey, l.Symbol, *l.QuantityMicros) {
			return out, false
		}
	}
	return out, true
}

// reconcilePlan checks that pl, the plan of p, accounts for each row that
// p read once: written by its moves, listed, or left out as a row that
// moves nothing in or out of its account (a sweep, a cancel and the trade
// it cancels, a journal within one account, each pair netting to nothing
// there, or a row of nothing). Per account, the cash of the moves
// (deposits, sales, income and refunds in; withdrawals, buys, charges, fees
// and taxes out; a transfer out of the paying account and into the other),
// the amounts of the rows listed and those of the rows left out add up to
// the sum of the amounts of the rows read; and per account and security,
// the units that the moves bring in, less those they take out, are the
// units of the rows not listed. It returns what the moves come to, which
// a format's files hold.
func reconcilePlan(t *testing.T, p *portable, pl *plan) planTotals {
	t.Helper()
	rows := map[portableKey]*LedgerRow{}
	for i := range p.rows {
		rows[portableKey{p.rows[i].AccountID, p.rows[i].Ref}] = &p.rows[i]
	}
	totals := planTotals{cash: map[int64]int64{}, units: map[unitKey]*big.Rat{}}
	written := map[portableKey]bool{}
	for _, m := range pl.moves {
		if m.cents < 0 || m.fees < 0 || m.units != nil && m.units.Sign() < 0 {
			t.Errorf("the move of A%d %s holds %d cents, %d of fees and %v units: none may be negative",
				m.x.AccountID, m.refs, m.cents, m.fees, m.units)
		}
		for _, k := range moveKeys(m) {
			if rows[k] == nil {
				t.Errorf("the move of A%d %s stands for A%d %s, which is not a row read", m.x.AccountID, m.refs, k.account, k.ref)
			}
			written[k] = true
		}
		a := m.x.AccountID
		switch m.kind {
		case moveDeposit, moveSell, moveDividend, moveInterest, moveFeeRefund, moveTaxRefund:
			totals.cash[a] += m.cents
		case moveWithdrawal, moveBuy, moveInterestCharge, moveFee, moveTax:
			totals.cash[a] -= m.cents
		case moveTransfer:
			totals.cash[a] -= m.cents
			totals.cash[m.to.AccountID] += m.cents
		}
		shares := m.kind == moveBuy || m.kind == moveSell || m.kind == moveDeliverIn || m.kind == moveDeliverOut ||
			m.kind == moveShareTransfer
		if shares != (m.sec && m.units != nil) {
			t.Errorf("the move of A%d %s, of kind %d, has a security %t and units %v", a, m.refs, m.kind, m.sec, m.units)
			continue
		}
		switch m.kind {
		case moveBuy, moveDeliverIn:
			addUnits(totals.units, a, m.in.id(), m.units, 1)
		case moveSell, moveDeliverOut:
			addUnits(totals.units, a, m.in.id(), m.units, -1)
		case moveShareTransfer:
			addUnits(totals.units, a, m.in.id(), m.units, -1)
			addUnits(totals.units, m.to.AccountID, m.in.id(), m.units, 1)
		}
	}
	listed := map[portableKey]bool{}
	for _, s := range pl.skips {
		k := portableKey{s.x.AccountID, s.x.Ref}
		switch {
		case rows[k] == nil:
			t.Errorf("A%d %s is listed (%s) but is not a row read", k.account, k.ref, s.reason)
		case listed[k]:
			t.Errorf("A%d %s is listed twice", k.account, k.ref)
		case written[k]:
			t.Errorf("A%d %s is written and listed (%s)", k.account, k.ref, s.reason)
		}
		listed[k] = true
	}

	ledger, listedCash, leftCash := map[int64]int64{}, map[int64]int64{}, map[int64]int64{}
	held, leftUnits := map[unitKey]*big.Rat{}, map[unitKey]*big.Rat{}
	left := 0
	for i := range p.rows {
		x := &p.rows[i]
		k := portableKey{x.AccountID, x.Ref}
		var amount int64
		if x.AmountCents != nil {
			amount = *x.AmountCents
		}
		ledger[x.AccountID] += amount
		switch {
		case listed[k]:
			listedCash[x.AccountID] += amount
			continue
		case !written[k]:
			left++
			leftCash[x.AccountID] += amount
		}
		units, ok := rowUnits(p, x)
		if !ok {
			t.Errorf("A%d %s moves shares of no security, and is not listed", x.AccountID, x.Ref)
		}
		for id, u := range units {
			addUnits(held, x.AccountID, id, u, 1)
			if !written[k] {
				addUnits(leftUnits, x.AccountID, id, u, 1)
			}
		}
	}
	if want := 2*(pl.sweeps+pl.reversed+pl.internal) + pl.zero; left != want {
		t.Errorf("%d rows are neither written nor listed; the plan counts %d sweeps, %d cancels and %d journals within an "+
			"account, two rows each, and %d rows of nothing", left, pl.sweeps, pl.reversed, pl.internal, pl.zero)
	}
	for _, a := range slices.Sorted(maps.Keys(ledger)) {
		if leftCash[a] != 0 {
			t.Errorf("A%d: the rows left out as moving nothing sum to %s, not 0", a, formatCents(leftCash[a]))
		}
		if got := totals.cash[a] + listedCash[a] + leftCash[a]; got != ledger[a] {
			t.Errorf("A%d: the moves' cash %s, the rows listed %s and the rows left out %s make %s; the ledger's rows sum to %s",
				a, formatCents(totals.cash[a]), formatCents(listedCash[a]), formatCents(leftCash[a]), formatCents(got),
				formatCents(ledger[a]))
		}
	}
	for k, u := range leftUnits {
		if u.Sign() != 0 {
			t.Errorf("A%d: the rows left out as moving nothing move %s units of %s", k.account, u.RatString(), k.id)
		}
	}
	keys := map[unitKey]bool{}
	for k := range held {
		keys[k] = true
	}
	for k := range totals.units {
		if _, ok := ledger[k.account]; !ok {
			t.Errorf("the moves bring %s units of %s into A%d, which holds no row read", totals.units[k].RatString(), k.id, k.account)
		}
		keys[k] = true
	}
	for k := range keys {
		got, want := new(big.Rat), new(big.Rat)
		if totals.units[k] != nil {
			got = totals.units[k]
		}
		if held[k] != nil {
			want = held[k]
		}
		if got.Cmp(want) != 0 {
			t.Errorf("A%d: the moves move %s units of %s; the rows not listed, %s", k.account, got.RatString(), k.id, want.RatString())
		}
	}
	return totals
}

// portableVariants are the options under which the plan's tests read
// portableStore: the whole store; each account; days that cut the journal
// of 2025-03-20 and 2025-03-21 in two; and days inside the History exports.
var portableVariants = []ExportOptions{
	{},
	{Account: "A1"},
	{Account: "A2"},
	{Account: "A3"},
	{Account: "A4"},
	{To: "2025-03-20"},
	{From: "2025-03-21"},
	{From: "2022-03-01", To: "2022-04-30"},
}

// variantName names the options o in a test's name: "all", or the
// account and days they select.
func variantName(o ExportOptions) string {
	var parts []string
	if o.Account != "" {
		parts = append(parts, "account "+o.Account)
	}
	if o.From != "" {
		parts = append(parts, "from "+string(o.From))
	}
	if o.To != "" {
		parts = append(parts, "to "+string(o.To))
	}
	if len(parts) == 0 {
		return "all"
	}
	return strings.Join(parts, " ")
}

// planOfStore reads s under o and makes its plan, which it checks with
// reconcilePlan.
func planOfStore(t *testing.T, s *Store, o ExportOptions) (*portable, *plan) {
	t.Helper()
	p, pl, _ := totalsOfStore(t, s, o)
	return p, pl
}

// totalsOfStore reads s under o and makes its plan, which it checks with
// reconcilePlan, and returns what the plan's moves come to.
func totalsOfStore(t *testing.T, s *Store, o ExportOptions) (*portable, *plan, planTotals) {
	t.Helper()
	p := portableOf(t, s, o)
	pl := planRows(p)
	return p, pl, reconcilePlan(t, p, pl)
}

// sameTotals checks that the totals parts add up to whole: each account's
// cash, and its units of each security.
func sameTotals(t *testing.T, what string, whole planTotals, parts ...planTotals) {
	t.Helper()
	cash, units := map[int64]int64{}, map[unitKey]*big.Rat{}
	for _, p := range parts {
		for a, c := range p.cash {
			cash[a] += c
		}
		for k, u := range p.units {
			addUnits(units, k.account, k.id, u, 1)
		}
	}
	accounts := map[int64]bool{}
	for a := range cash {
		accounts[a] = true
	}
	for a := range whole.cash {
		accounts[a] = true
	}
	for _, a := range slices.Sorted(maps.Keys(accounts)) {
		if cash[a] != whole.cash[a] {
			t.Errorf("%s: A%d's moves come to %s, the whole's to %s", what, a, formatCents(cash[a]), formatCents(whole.cash[a]))
		}
	}
	for k, u := range whole.units {
		addUnits(units, k.account, k.id, u, -1)
	}
	for k, u := range units {
		if u.Sign() != 0 {
			t.Errorf("%s: A%d's moves move %s units of %s more than the whole's", what, k.account, u.RatString(), k.id)
		}
	}
}

// The plan of portableStore, under each of portableVariants, writes, lists
// or leaves out as nothing each row read: per account its cash adds up to
// the ledger's, and per account and security its units to the ledger's
// quantities of the rows it does not list (reconcilePlan). Every row of
// the store is read, and every shape the store holds is mapped or listed
// as the plan says.
func TestPortablePlanReconciles(t *testing.T) {
	t.Parallel()
	s := portableStore(t)
	for _, o := range portableVariants {
		t.Run(variantName(o), func(t *testing.T) {
			if p, _ := planOfStore(t, s, o); len(p.rows) == 0 {
				t.Errorf("%+v reads no rows", o)
			}
		})
	}
	p, pl, whole := totalsOfStore(t, s, ExportOptions{})
	if n := storeInt(t, s, "SELECT count(*) FROM ledger"); int(n) != len(p.rows) {
		t.Errorf("the plan reads %d rows; the ledger holds %d", len(p.rows), n)
	}

	// Exports of each account alone, or of the days before a day and of the
	// days from it, come to what the export of the whole does: a journal
	// that they cut in two is cash or shares out of the one and into the
	// other, which add up to the transfer.
	var accounts []planTotals
	for _, a := range p.accounts {
		_, _, part := totalsOfStore(t, s, ExportOptions{Account: fmt.Sprintf("A%d", a.id)})
		accounts = append(accounts, part)
	}
	sameTotals(t, "each account alone", whole, accounts...)
	for _, cut := range [][2]nytime.Date{{"2022-04-06", "2022-04-07"}, {"2025-03-20", "2025-03-21"}} {
		_, _, before := totalsOfStore(t, s, ExportOptions{To: cut[0]})
		_, _, after := totalsOfStore(t, s, ExportOptions{From: cut[1]})
		sameTotals(t, "to "+string(cut[0])+" and from "+string(cut[1]), whole, before, after)
	}
	var listed []string
	for _, sk := range pl.skips {
		listed = append(listed, sk.x.Kind+" "+sk.x.Symbol+": "+sk.reason)
	}
	slices.Sort(listed)
	want := []string{
		"Cancel Buy IWM: reversal_signs",
		"Buy IWM: reversal_signs",
		"Buy XYZ: late_api_row",
		"Cash In Lieu NEWCO: cash_in_lieu",
		"Expired ABCD 03/18/2022 25.00 C: expired_sign",
		"Frobnicate : other",
		"Futures MM Sweep : sweep",
		"MONEY_MARKET : awaits_probe",
		"RECEIVE_AND_DELIVER XYZ   250221P00040000: awaits_probe",
		"Reverse Split NEWCO: corporate_action",
		"Reverse Split OLDCO: corporate_action",
		"Stock Split VTI: corporate_action",
		"TRADE /ESM25: future",
	}
	slices.Sort(want)
	if !slices.Equal(listed, want) {
		t.Errorf("the plan lists\n%q, want\n%q", listed, want)
	}
	if got := []int{pl.sweeps, pl.reversed, pl.internal, pl.zero}; !slices.Equal(got, []int{1, 1, 0, 2}) {
		t.Errorf("the plan leaves out %v sweeps, cancels, journals within an account and rows of nothing, want [1 1 0 2]", got)
	}
	for k, n := range pl.short {
		if n.Sign() != 0 {
			t.Errorf("A%d sells %s units of %s that the export does not hold", k.account, n.RatString(), k.id)
		}
	}
}

// demoMade is the store that portableDemo copies, made once, by the first
// test that asks for it, in the template's directory, which TestMain
// removes: its making costs about 3.5 seconds under -race.
var demoMade struct {
	once sync.Once
	// path is the store's file, "" when it could not be made.
	path string
}

// portableDemo returns a copy of the demo store of the design's review,
// made again from its files (testdata/portable): the fixtures'
// transactions and 18 more of the API's shapes, as `schwabtx transactions
// -json` writes them; History exports of ...783, oldest first, and of
// ...135; and three snapshots of the fixtures' accounts.
func portableDemo(t *testing.T) *Store {
	t.Helper()
	demoMade.once.Do(func() {
		path := filepath.Join(filepath.Dir(template), "demo.db")
		b, err := os.ReadFile(template)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := Open(t.Context(), Options{Path: path, Now: fixedNow})
		if err != nil {
			t.Fatal(err)
		}
		fillDemo(t, s)
		// The last connection to close takes the -wal and -shm with it.
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		demoMade.path = path
	})
	if demoMade.path == "" {
		t.Fatal("the demo store could not be made: see the test that made it")
	}
	return openStoreAt(t, copyFile(t, demoMade.path))
}

// fillDemo records into s what the demo store holds.
func fillDemo(t *testing.T, s *Store) {
	t.Helper()
	var rows []json.RawMessage
	if err := json.Unmarshal(schwabtest.Fixture(t, "transactions.json"), &rows); err != nil {
		t.Fatal(err)
	}
	var more []json.RawMessage
	if err := json.Unmarshal(testdataFile(t, "demo-transactions.json"), &more); err != nil {
		t.Fatal(err)
	}
	raws := make([]string, 0, len(rows)+len(more))
	for _, r := range append(rows, more...) {
		raws = append(raws, string(r))
	}
	importFiles(t, s, ImportOptions{}, "transactions.json", cliJSON(t, raws...))
	for _, f := range []struct{ name, account string }{
		{historyName("783", "20221101-090000"), empty},
		{historyName("135", "20221101-090000"), individual},
	} {
		importFiles(t, s, ImportOptions{Account: f.account, Completeness: "complete"}, f.name, string(testdataFile(t, f.name)))
	}
	accounts := fixtureAccounts(t)
	var lines []string
	for _, at := range []string{"2026-11-06T21:05:00Z", "2026-11-07T05:05:00Z", "2026-11-10T21:05:00Z"} {
		when, err := time.Parse(time.RFC3339, at)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, snapshotLine(t, when, accounts...))
	}
	importFile(t, s, "snapshots.jsonl", strings.Join(lines, "\n"))
}

// testdataFile returns the file name of testdata/portable.
func testdataFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "portable", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The demo store's plan reconciles, whole and by account (reconcilePlan),
// and it lists the shapes the demo holds that neither format takes.
func TestPortableDemoReconciles(t *testing.T) {
	t.Parallel()
	s := portableDemo(t)
	for _, o := range []ExportOptions{{}, {Account: "...135"}, {Account: "...398"}, {Account: "...783"}, {To: "2022-04-06"}} {
		t.Run(variantName(o), func(t *testing.T) { planOfStore(t, s, o) })
	}
	_, pl := planOfStore(t, s, ExportOptions{})
	var listed []string
	for _, sk := range pl.skips {
		listed = append(listed, sk.x.Kind+" "+sk.x.Symbol+": "+sk.reason)
	}
	slices.Sort(listed)
	want := []string{
		"Cash In Lieu NEWCO: cash_in_lieu",
		"Frobnicate : other",
		"Futures MM Sweep : sweep",
		"MONEY_MARKET : awaits_probe",
		"Misc Cash Entry : other",
		"RECEIVE_AND_DELIVER XYZ   250221P00040000: awaits_probe",
		"Reverse Split NEWCO: corporate_action",
		"Reverse Split OLDCO: corporate_action",
		"Spin-off SPIN: corporate_action",
		"Stock Split VTI: corporate_action",
	}
	if !slices.Equal(listed, want) {
		t.Errorf("the demo's plan lists\n%q, want\n%q", listed, want)
	}
}

// storeFile is a store of your own, which TestPortableStoreFile reads a
// copy of.
var storeFile = flag.String("history.store", "", "TestPortableStoreFile: a store (history.db) to read a copy of")

// The plan of a store of your own (-history.store) reconciles, whole and
// by account: the store is copied first, with its -wal, and only the copy
// is opened.
func TestPortableStoreFile(t *testing.T) {
	if *storeFile == "" {
		t.Skip("no -history.store")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "history.db")
	for _, suffix := range []string{"", "-wal"} {
		b, err := os.ReadFile(*storeFile + suffix)
		if errors.Is(err, fs.ErrNotExist) && suffix != "" {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path+suffix, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Open(t.Context(), Options{Path: path, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p, _ := planOfStore(t, s, ExportOptions{})
	for _, a := range p.accounts {
		t.Run(a.label, func(t *testing.T) { planOfStore(t, s, ExportOptions{Account: fmt.Sprintf("A%d", a.id)}) })
	}
}

// rowOf returns the one row of p of the account, day, kind and symbol
// given.
func rowOf(t *testing.T, p *portable, account int64, day nytime.Date, kind, symbol string) *LedgerRow {
	t.Helper()
	var found *LedgerRow
	for i := range p.rows {
		x := &p.rows[i]
		if x.AccountID == account && x.Day == day && x.Kind == kind && x.Symbol == symbol {
			if found != nil {
				t.Fatalf("A%d holds two rows %s %s %q", account, day, kind, symbol)
			}
			found = x
		}
	}
	if found == nil {
		t.Fatalf("A%d holds no row %s %s %q", account, day, kind, symbol)
	}
	return found
}

// refOf returns the row of p of the account and ref given.
func refOf(t *testing.T, p *portable, account int64, ref string) *LedgerRow {
	t.Helper()
	for i := range p.rows {
		if x := &p.rows[i]; x.AccountID == account && x.Ref == ref {
			return x
		}
	}
	t.Fatalf("A%d holds no row %s", account, ref)
	return nil
}

// movesOf returns the moves of pl that stand for x (moveKeys).
func movesOf(pl *plan, x *LedgerRow) []move {
	var out []move
	for _, m := range pl.moves {
		if slices.Contains(moveKeys(m), portableKey{x.AccountID, x.Ref}) {
			out = append(out, m)
		}
	}
	return out
}

// listedAs returns the reasons for which pl lists x.
func listedAs(pl *plan, x *LedgerRow) []string {
	var out []string
	for _, s := range pl.skips {
		if s.x.AccountID == x.AccountID && s.x.Ref == x.Ref {
			out = append(out, s.reason)
		}
	}
	return out
}

// moveText returns m as a line: its kind, its account and refs, the other
// side of a transfer, its cash, fees and gross, its security and units,
// and the value of shares moved without cash.
func moveText(m move) string {
	kinds := map[moveKind]string{
		moveDeposit: "deposit", moveWithdrawal: "withdrawal", moveTransfer: "transfer", moveBuy: "buy", moveSell: "sell",
		moveDeliverIn: "in", moveDeliverOut: "out", moveShareTransfer: "shares", moveDividend: "dividend",
		moveInterest: "interest", moveInterestCharge: "charge", moveFee: "fee", moveFeeRefund: "fee refund", moveTax: "tax",
		moveTaxRefund: "tax refund",
	}
	s := fmt.Sprintf("%s A%d %s", kinds[m.kind], m.x.AccountID, m.refs)
	if m.to != nil {
		s += fmt.Sprintf(" to A%d %s", m.to.AccountID, m.to.Ref)
	}
	s += " " + formatCents(m.cents)
	if m.fees != 0 || m.gross != 0 {
		s += fmt.Sprintf(" fees %s gross %s", formatCents(m.fees), formatCents(m.gross))
	}
	if m.sec {
		s += " " + m.in.id()
	}
	if m.units != nil {
		s += " x" + m.units.RatString()
	}
	if m.value != nil {
		s += " value " + formatCents(*m.value)
	}
	if m.opening {
		s += " opening"
	}
	return s
}

// movesText returns the lines of moves (moveText).
func movesText(moves []move) []string {
	out := make([]string, len(moves))
	for i, m := range moves {
		out[i] = moveText(m)
	}
	return out
}

// Your pair decision may join two rows that do not net: across accounts, a
// journal out of one and a MONEY_MARKET row of another amount into the
// other; within one account, a tax and a fee; and a cancel with a trade
// of another account. The plan maps each side by itself, as the ledger
// books it, rather than writing one transfer of the paying side's amount,
// or leaving out a pair within an account, or a cancel and its trade,
// which would lose what the two do not net.
func TestPortablePairDecisionsThatDoNotNet(t *testing.T) {
	t.Parallel()
	s := portableStore(t)
	decide(t, s, Decision{Kind: "pair", Subject: "a:1:113", Value: "a:2:209"})
	decide(t, s, Decision{Kind: "pair", Subject: "a:1:116", Value: "a:1:117"})
	decide(t, s, Decision{Kind: "pair", Subject: subjectOf(portableEmptyHistory, 6), Value: "a:2:213"})
	p, pl := planOfStore(t, s, ExportOptions{})
	cancel := rowOf(t, p, 3, "2022-05-10", "Cancel Buy", "QQQ")
	for _, c := range []struct {
		x, with *LedgerRow
		kind    string
	}{
		{refOf(t, p, 1, "T113"), refOf(t, p, 2, "T209"), "journal"},
		{refOf(t, p, 1, "T116"), refOf(t, p, 1, "T117"), "journal"},
		{cancel, refOf(t, p, 2, "T213"), "reversal"},
	} {
		for _, pair := range [][2]*LedgerRow{{c.x, c.with}, {c.with, c.x}} {
			if x, o := pair[0], pair[1]; x.PairKind != c.kind || x.PairRef != o.Ref || x.PairAccountID != o.AccountID {
				t.Fatalf("A%d %s is paired %s with A%d %s, want %s with A%d %s",
					x.AccountID, x.Ref, x.PairKind, x.PairAccountID, x.PairRef, c.kind, o.AccountID, o.Ref)
			}
		}
	}
	for _, c := range []struct {
		x    *LedgerRow
		want []string
	}{
		{refOf(t, p, 1, "T113"), []string{"withdrawal A1 T113 75.00"}},
		{refOf(t, p, 2, "T209"), []string{"deposit A2 T209 100.00"}},
		{refOf(t, p, 1, "T116"), []string{"withdrawal A1 T116 0.50"}},
		{refOf(t, p, 1, "T117"), []string{"withdrawal A1 T117 0.10"}},
		{cancel, []string{"sell A3 " + cancel.Ref + " 600.00 fees 0.00 gross 600.00 QQQ x2"}},
		{rowOf(t, p, 3, "2022-05-09", "Buy", "QQQ"), []string{
			"buy A3 " + rowOf(t, p, 3, "2022-05-09", "Buy", "QQQ").Ref + " 600.00 fees 0.00 gross 600.00 QQQ x2",
		}},
		{refOf(t, p, 2, "T213"), []string{"buy A2 T213 99.50 fees 0.00 gross 99.50 XYZ x2"}},
	} {
		if got := movesText(movesOf(pl, c.x)); !slices.Equal(got, c.want) {
			t.Errorf("A%d %s, paired by you, is written %q, want %q", c.x.AccountID, c.x.Ref, got, c.want)
		}
	}
	if pl.reversed != 0 || pl.internal != 0 {
		t.Errorf("the plan leaves out %d cancels and %d journals within an account, want none", pl.reversed, pl.internal)
	}
}

// The plan's rules, each as the design's review asked for it (planRows),
// on portableStore.
func TestPortablePlanRules(t *testing.T) {
	t.Parallel()
	s := portableStore(t)
	p, pl := planOfStore(t, s, ExportOptions{})
	written := func(t *testing.T, x *LedgerRow, want ...string) {
		t.Helper()
		if got := movesText(movesOf(pl, x)); !slices.Equal(got, want) {
			t.Errorf("A%d %s %s %s is written\n%q, want\n%q", x.AccountID, x.Day, x.Kind, x.Symbol, got, want)
		}
		if got := listedAs(pl, x); len(got) > 0 {
			t.Errorf("A%d %s %s %s is listed %q", x.AccountID, x.Day, x.Kind, x.Symbol, got)
		}
	}
	listed := func(t *testing.T, x *LedgerRow, reason string) {
		t.Helper()
		if got := listedAs(pl, x); !slices.Equal(got, []string{reason}) {
			t.Errorf("A%d %s %s %s is listed %q, want %q", x.AccountID, x.Day, x.Kind, x.Symbol, got, reason)
		}
		if got := movesText(movesOf(pl, x)); len(got) > 0 {
			t.Errorf("A%d %s %s %s is written %q", x.AccountID, x.Day, x.Kind, x.Symbol, got)
		}
	}

	// A cancel whose amount has its trade's sign, as Schwab can write one,
	// would count the cash twice: both are listed, rather than written as a
	// buy and a sale.
	t.Run("reversal_signs", func(t *testing.T) {
		listed(t, rowOf(t, p, 3, "2022-05-11", "Buy", "IWM"), "reversal_signs")
		listed(t, rowOf(t, p, 3, "2022-05-12", "Cancel Buy", "IWM"), "reversal_signs")
		for _, x := range []*LedgerRow{rowOf(t, p, 3, "2022-05-09", "Buy", "QQQ"), rowOf(t, p, 3, "2022-05-10", "Cancel Buy", "QQQ")} {
			if got := append(movesText(movesOf(pl, x)), listedAs(pl, x)...); len(got) > 0 {
				t.Errorf("the cancel pair that nets, %s %s, is %q, want left out", x.Day, x.Kind, got)
			}
		}
	})

	// A journal whose other side the days or the account leave out is cash
	// or shares in or out of the account it is read from: each side is
	// written by the export that holds it, and the two add up to the
	// transfer.
	t.Run("journal pair cut", func(t *testing.T) {
		written(t, refOf(t, p, 1, "T114"), "transfer A1 T114 to A2 T206 250.00")
		written(t, refOf(t, p, 2, "T206"), "transfer A1 T114 to A2 T206 250.00")
		for _, c := range []struct {
			o         ExportOptions
			ref       string
			account   int64
			want      string
			notPartOf string
		}{
			{ExportOptions{To: "2025-03-20"}, "T114", 1, "withdrawal A1 T114 250.00", "T206"},
			{ExportOptions{From: "2025-03-21"}, "T206", 2, "deposit A2 T206 250.00", "T114"},
			{ExportOptions{Account: "A1"}, "T114", 1, "withdrawal A1 T114 250.00", "T206"},
			{ExportOptions{Account: "A2"}, "T206", 2, "deposit A2 T206 250.00", "T114"},
			{ExportOptions{Account: "A1"}, "T110", 1, "out A1 T110 0.00 META x5", "T205"},
			{ExportOptions{Account: "A2"}, "T205", 2, "in A2 T205 0.00 META x5", "T110"},
		} {
			p, pl := planOfStore(t, s, c.o)
			if got := movesText(movesOf(pl, refOf(t, p, c.account, c.ref))); !slices.Equal(got, []string{c.want}) {
				t.Errorf("%s: %s is written %q, want %q", variantName(c.o), c.ref, got, c.want)
			}
			for _, x := range p.rows {
				if x.Ref == c.notPartOf {
					t.Errorf("%s reads %s", variantName(c.o), c.notPartOf)
				}
			}
		}
	})

	// Shares moved without cash are valued at the price the row gives, a
	// bond's per 100 of its face, and at none without one.
	t.Run("transfers valued", func(t *testing.T) {
		bond := rowOf(t, p, 3, "2022-04-11", "Security Transfer", "000000DD8")
		written(t, bond, "in A3 "+bond.Ref+" 0.00 000000DD8 x5000 value 4950.00")
		if m := movesOf(pl, bond); len(m) == 1 && (m[0].valuePrice == nil || m[0].valuePrice.Cmp(big.NewRat(99, 100)) != 0) {
			t.Errorf("the bond moves at %v a unit of face, want 99/100", m[0].valuePrice)
		}
		msft := rowOf(t, p, 3, "2022-04-08", "Security Transfer", "MSFT")
		written(t, msft, "in A3 "+msft.Ref+" 0.00 MSFT x4 value 1000.00")
		aapl := rowOf(t, p, 3, "2022-04-08", "Security Transfer", "AAPL")
		written(t, aapl, "in A3 "+aapl.Ref+" 0.00 AAPL x20")
	})

	// A bond's cash holds the interest accrued since its coupon, which is
	// written as its own charge, not as part of its cost.
	t.Run("bond accrued interest", func(t *testing.T) {
		x := rowOf(t, p, 3, "2022-04-12", "Buy", "912828ZT0")
		written(t, x, "buy A3 "+x.Ref+" 1990.00 fees 0.00 gross 1990.00 912828ZT0 x2000", "charge A3 "+x.Ref+" 15.40")
	})

	// A trade of two or more securities in one sign, as a straddle bought,
	// has no quantity of its own: it is written leg by leg, as a spread of
	// mixed signs is, its fees on the buy of the largest cost.
	t.Run("spreads", func(t *testing.T) {
		written(t, refOf(t, p, 2, "T210"),
			"buy A2 T210 leg 1 261.30 fees 1.30 gross 260.00 XYZ250620C00055000 x100",
			"buy A2 T210 leg 2 240.00 fees 0.00 gross 240.00 XYZ250620P00055000 x100")
		written(t, refOf(t, p, 2, "T208"),
			"buy A2 T208 leg 1 301.30 fees 1.30 gross 300.00 XYZ250620C00050000 x100",
			"sell A2 T208 leg 2 200.00 fees 0.00 gross 200.00 XYZ250620C00060000 x100 opening")
	})

	// A credit of fees lowers the price: the trade is written at its cash,
	// with no fees, rather than with fees of the credit's size.
	t.Run("fee credit", func(t *testing.T) {
		written(t, refOf(t, p, 2, "T213"), "buy A2 T213 99.50 fees 0.00 gross 99.50 XYZ x2")
		if m := movesOf(pl, refOf(t, p, 2, "T213")); len(m) != 1 || !strings.Contains(m[0].note, "credit of fees") {
			t.Errorf("the trade with a credit of fees says nothing of it: %+v", m)
		}
	})

	// A row of cash with fees, as a wire sent, is its gross and a fee.
	t.Run("cash with fees", func(t *testing.T) {
		x := rowOf(t, p, 3, "2022-04-05", "Wire Sent", "")
		written(t, x, "withdrawal A3 "+x.Ref+" 1000.00", "fee A3 "+x.Ref+" 15.00")
	})

	// The dividends of one account, day and security are written as their
	// sum: a dividend and its adjustment as one, and an adjustment and its
	// reversal as nothing, rather than a dividend written and a negative one
	// listed.
	t.Run("dividends netted", func(t *testing.T) {
		div, adj := rowOf(t, p, 3, "2022-03-02", "Qualified Dividend", "XYZ"), rowOf(t, p, 3, "2022-03-02", "Div Adjustment", "XYZ")
		// The file lists the adjustment above the dividend: it came after.
		want := "dividend A3 " + div.Ref + "+" + adj.Ref + " 9.50 XYZ"
		written(t, div, want)
		written(t, adj, want)
		for _, kind := range []string{"Qual Div Reinvest Adj", "Reinvestment Adj"} {
			x := rowOf(t, p, 3, "2022-03-03", kind, "VTI")
			if got := append(movesText(movesOf(pl, x)), listedAs(pl, x)...); len(got) > 0 {
				t.Errorf("%s, whose day's dividends sum to 0, is %q, want left out", kind, got)
			}
		}
		x := rowOf(t, p, 3, "2022-03-01", "Reinvest Dividend", "VTI")
		written(t, x, "dividend A3 "+x.Ref+" 12.00 VTI")
		w := rowOf(t, p, 3, "2022-03-01", "NRA Withholding", "VTI")
		written(t, w, "tax A3 "+w.Ref+" 3.60 VTI")
	})

	// A file's row that an API row which came later may be, both counted
	// until you say, is listed; the API row is written.
	t.Run("late_api_row", func(t *testing.T) {
		x := rowOf(t, p, 2, "2025-06-10", "Buy", "XYZ")
		if !slices.Contains(x.Flags, "late_api_row") {
			t.Fatalf("the file's buy is flagged %q", x.Flags)
		}
		listed(t, x, "late_api_row")
		written(t, refOf(t, p, 2, "T216"), "buy A2 T216 50.00 fees 0.00 gross 50.00 XYZ x1")
	})

	// An event whose shares leave in a row of their own, as a cash merger
	// or a bill's redemption, is one sale: the shares of the one row for
	// the cash of the other.
	t.Run("two-row events", func(t *testing.T) {
		cash, shares := rowOf(t, p, 3, "2022-05-05", "Cash Merger", "ACQD"), rowOf(t, p, 3, "2022-05-05", "Cash Merger Adj", "ACQD")
		want := "sell A3 " + cash.Ref + "+" + shares.Ref + " 1200.00 fees 0.00 gross 1200.00 ACQD x30"
		written(t, cash, want)
		written(t, shares, want)
		cash, shares = rowOf(t, p, 3, "2022-05-06", "Full Redemption Adj", "000000CC1"),
			rowOf(t, p, 3, "2022-05-06", "Full Redemption", "000000CC1")
		want = "sell A3 " + cash.Ref + "+" + shares.Ref + " 10000.00 fees 0.00 gross 10000.00 000000CC1 x10000"
		written(t, cash, want)
		written(t, shares, want)
		listed(t, rowOf(t, p, 3, "2022-05-04", "Cash In Lieu", "NEWCO"), "cash_in_lieu")
	})

	// An option's end in a History file is written only when it brings the
	// position the export holds toward 0: a written put's expiration and
	// assignment bring the contracts in at 0; a call bought whose
	// expiration's quantity has the position's sign is listed, rather than
	// doubling the position.
	t.Run("expired sign", func(t *testing.T) {
		x := rowOf(t, p, 3, "2022-02-18", "Expired", "XYZ 02/18/2022 40.00 P")
		written(t, x, "in A3 "+x.Ref+" 0.00 XYZ220218P00040000 x100 value 0.00")
		x = rowOf(t, p, 3, "2022-02-18", "Assigned", "XYZ 02/18/2022 45.00 P")
		written(t, x, "in A3 "+x.Ref+" 0.00 XYZ220218P00045000 x100 value 0.00")
		listed(t, rowOf(t, p, 3, "2022-03-18", "Expired", "ABCD 03/18/2022 25.00 C"), "expired_sign")
	})

	// One day's rows of a History file are written in the order they
	// happened: a file that lists the newest first, as Schwab's do, from its
	// last row up; one that lists the oldest first from its first row down,
	// by the rows' places in it as numbers (.9 before .10); a sale before a
	// buy when the file says so, though rows that bring shares in otherwise
	// come first. The days an export selects do not change a file's order:
	// neither a file's rows "as of" an earlier day than rows it lists below
	// them, nor a day of an oldest-first file read alone.
	t.Run("file order", func(t *testing.T) {
		rows := make([]*LedgerRow, len(p.rows))
		for i := range p.rows {
			rows[i] = &p.rows[i]
		}
		newest := newestFirst(rows)
		for _, c := range []struct {
			account     int64
			day         nytime.Date
			symbol      string
			newestFirst bool
		}{{3, "2022-01-05", "XYZ", true}, {1, "2022-04-20", "SPY", false}} {
			if prefix, _, _ := fileOrdinal(rowOf(t, p, c.account, c.day, "Buy", c.symbol).Ref); newest[prefix] != c.newestFirst {
				t.Errorf("A%d's History export lists the newest first: %t, want %t", c.account, newest[prefix], c.newestFirst)
			}
		}
		for _, c := range []struct {
			o             ExportOptions
			account       int64
			day           nytime.Date
			symbol, first string
		}{
			{ExportOptions{}, 3, "2022-01-05", "XYZ", "Buy"},
			{ExportOptions{}, 3, "2022-01-06", "VTI", "Sell"},
			{ExportOptions{}, 3, "2022-02-21", "VTI", "Sell"},
			{ExportOptions{}, 1, "2022-04-20", "SPY", "Sell"},
			{ExportOptions{From: "2022-02-18", To: "2022-02-21"}, 3, "2022-02-21", "VTI", "Sell"},
			{ExportOptions{From: "2022-04-20", To: "2022-04-20"}, 1, "2022-04-20", "SPY", "Sell"},
		} {
			p, pl := planOfStore(t, s, c.o)
			index := func(x *LedgerRow) int {
				return slices.IndexFunc(pl.moves, func(m move) bool { return m.x == x })
			}
			buy, sell := rowOf(t, p, c.account, c.day, "Buy", c.symbol), rowOf(t, p, c.account, c.day, "Sell", c.symbol)
			first, then := buy, sell
			if c.first == "Sell" {
				first, then = sell, buy
			}
			if f, n := index(first), index(then); f < 0 || n < 0 || f > n {
				t.Errorf("%s: A%d %s: %s %s (%s) is written at %d, %s (%s) at %d: the %s came first", variantName(c.o),
					c.account, c.day, first.Kind, c.symbol, first.Ref, f, then.Kind, then.Ref, n, strings.ToLower(first.Kind))
			}
		}
	})

	// A future's trade is listed: neither format holds its position, and
	// its daily settlement moves its cash. An option on a future is a
	// trade of its multiplier's units.
	t.Run("futures", func(t *testing.T) {
		listed(t, refOf(t, p, 2, "T211"), "future")
		written(t, refOf(t, p, 2, "T201"), "buy A2 T201 1052.82 fees 2.82 gross 1050.00 /ESH25_P5050:XCME x50")
		for _, m := range pl.moves {
			if m.sec && m.in.kind == kindFuture {
				t.Errorf("a future is written: %s", moveText(m))
			}
		}
	})

	// Each account's cash by market date is its latest closed-phase
	// snapshot's, said to leave out a margin debit when the snapshot's
	// marginBalance or shortBalance is not 0; an account whose snapshots
	// send no cashBalance has none.
	t.Run("cash", func(t *testing.T) {
		got := map[int64]string{}
		for id, list := range p.cash {
			for _, c := range list {
				got[id] += fmt.Sprintf("%s %s %t; ", c.day, formatCents(c.cents), c.margin)
			}
		}
		want := map[int64]string{
			1: "2025-06-30 1532.17 false; 2025-12-31 1532.17 false; ",
			2: "2025-06-30 5210.44 true; 2025-12-31 5210.44 false; ",
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("the accounts' cash is %v, want %v", got, want)
		}
	})

	// An account's label is the same whatever the export selects: ...398
	// names two accounts of the store, so the later, A4, is told apart by
	// its ref, even in an export of one, and the first, A2, keeps the label
	// it had before the store learnt of A4.
	t.Run("labels", func(t *testing.T) {
		for _, o := range slices.Concat(portableVariants, []ExportOptions{{Account: "...783"}, {Account: "Contributory"}}) {
			for _, a := range portableOf(t, s, o).accounts {
				if a.label != portableLabels[a.id] {
					t.Errorf("%s labels A%d %q, want %q", variantName(o), a.id, a.label, portableLabels[a.id])
				}
			}
		}
	})
}

// portableLabels are the labels of portableStore's accounts, by id.
var portableLabels = map[int64]string{1: "Schwab ...135", 2: "Schwab ...398", 3: "Schwab ...783", 4: "Schwab ...398 (A4)"}

// portableFiles returns the export of s under o, and what it writes, by
// name: each file that WriteDir writes, read back; the lines of the rows
// it lists, as the command prints them, each after its account's label;
// and its notes.
func portableFiles(t *testing.T, s *Store, o ExportOptions) (*Export, map[string]string) {
	t.Helper()
	e := exportOf(t, s, o)
	dir := filepath.Join(t.TempDir(), "out")
	if err := e.WriteDir(dir); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range entries {
		out[f.Name()] = readOutput(t, filepath.Join(dir, f.Name()))
	}
	if names := slices.Sorted(maps.Keys(out)); !slices.Equal(names, slices.Sorted(slices.Values(e.Files))) {
		t.Errorf("%s writes %q, but names %q", o.Format, names, e.Files)
	}
	var skipped strings.Builder
	for _, sk := range e.Skipped {
		skipped.WriteString(sk.Account + "  " + sk.Line() + "\n")
	}
	out["skipped"], out["notes"] = skipped.String(), strings.Join(e.Notes, "\n")
	return e, out
}

// No byte of either format's files, of the rows it lists or of its notes
// holds an account's number: neither as the store holds it, nor as a
// nickname writes it with a dot (portableNickname), which masking does
// not join, nor with its digits run together across the dots, commas,
// dashes, slashes, colons, underscores and spaces between them. Each
// account has the same label in every export, whatever it selects, and a
// row listed carries its account's: A2's rows keep the bare label of its
// number, which A4, of a higher ref, shares.
func TestPortableHoldsNoAccountNumber(t *testing.T) {
	t.Parallel()
	s := portableStore(t)
	if got := storeStrings(t, s, "SELECT nickname FROM accounts WHERE account_id = 1"); !slices.Equal(got, []string{portableNickname}) {
		t.Fatalf("the store holds individual's nickname as %q, not %q: the test has nothing to find", got, portableNickname)
	}
	numbers := []string{individual, options, empty, fileAccount}
	runs := regexp.MustCompile(`[0-9][0-9 .,/_:-]*`)
	notDigit := regexp.MustCompile(`[^0-9]`)
	for _, format := range []string{"pp", "ghostfolio"} {
		shared := 0
		for _, o := range []ExportOptions{{}, {Account: "A1"}, {Account: "A2"}, {From: "2025-01-01"}} {
			o.Format = format
			e, files := portableFiles(t, s, o)
			labels := 0
			for name, text := range files {
				for _, n := range append(numbers, "2947.0135") {
					if strings.Contains(text, n) {
						t.Errorf("%s %s: %s holds %s", format, variantName(o), name, n)
					}
				}
				for _, run := range runs.FindAllString(text, -1) {
					for _, n := range numbers {
						if strings.Contains(notDigit.ReplaceAllString(run, ""), n) {
							t.Errorf("%s %s: %s holds %s's digits, run together, in %q", format, variantName(o), name, n, run)
						}
					}
				}
				labels += strings.Count(text, "Schwab ...")
			}
			if labels == 0 {
				t.Errorf("%s %s names no account", format, variantName(o))
			}
			for _, sk := range e.Skipped {
				if sk.AccountID == 2 {
					shared++
				}
				if sk.Account != portableLabels[sk.AccountID] {
					t.Errorf("%s %s lists A%d %s as of %q, want %q", format, variantName(o), sk.AccountID, sk.Ref, sk.Account,
						portableLabels[sk.AccountID])
				}
			}
		}
		if shared == 0 {
			t.Errorf("%s lists no row of A2, whose number A4 shares: the test checks no bare label of a shared number", format)
		}
	}
}

// Two exports of one store, in either format, under any options, make the
// same files, byte for byte, and list the same rows with the same notes.
func TestPortableDeterministic(t *testing.T) {
	t.Parallel()
	s := portableStore(t)
	for _, format := range []string{"pp", "ghostfolio"} {
		for _, o := range portableVariants {
			o.Format = format
			a, b := exportOf(t, s, o), exportOf(t, s, o)
			if !reflect.DeepEqual(a.files, b.files) || !slices.Equal(a.Files, b.Files) {
				for i := range min(len(a.files), len(b.files)) {
					if !bytes.Equal(a.files[i].data, b.files[i].data) {
						t.Errorf("%s %s: two exports write %s otherwise", format, variantName(o), a.files[i].name)
					}
				}
				if len(a.files) != len(b.files) {
					t.Errorf("%s %s: two exports write %q and %q", format, variantName(o), a.Files, b.Files)
				}
			}
			if !reflect.DeepEqual(a.Skipped, b.Skipped) || !slices.Equal(a.Notes, b.Notes) {
				t.Errorf("%s %s: two exports list %d and %d rows, with notes %q and %q", format, variantName(o),
					len(a.Skipped), len(b.Skipped), a.Notes, b.Notes)
			}
		}
	}
}

// rowsPortable returns what a portable format would read of rows of one
// account, A1 ...123, whose securities the store does not know: each is
// named by its symbol alone. The rows are all the store holds.
func rowsPortable(rows ...LedgerRow) *portable {
	for i := range rows {
		rows[i].AccountID, rows[i].Account = 1, "...123"
	}
	p := &portable{
		accounts: []portableAccount{{id: 1, masked: "...123", label: "Schwab ...123"}},
		rows:     rows, legs: map[portableKey][]LegRow{}, securities: map[string]portableSecurity{},
		cash: map[int64][]portableCash{},
	}
	for _, x := range rows {
		if !noShares(&x) {
			p.shareRows = append(p.shareRows, x)
		}
	}
	return p
}

// A file's row that an API row which came later may be (late_api_row) is
// listed whatever it sits beside: a dividend so flagged is not summed
// into the dividend of its day before it, which would write it beside the
// API row that may be it; and the cash of a cash merger so flagged is
// listed with the row that takes its shares out, which is not lost. These
// rows are made by hand, in the shapes of the store's (the store's own
// late_api_row needs a matched file row of that shape and an API row of a
// shape not seen).
func TestPortableLateRowsListed(t *testing.T) {
	t.Parallel()
	t.Run("dividend", func(t *testing.T) {
		p := rowsPortable(
			LedgerRow{
				Ref: "Cf.2", Source: "file", Day: "2025-06-12", Kind: "Div Adjustment", Symbol: "XYZ",
				AmountCents: new(int64(-50)), FeesCents: new(int64(0)), GrossCents: new(int64(-50)), Category: "dividend", Rule: "file.income",
			},
			LedgerRow{
				Ref: "Cf.1", Source: "file", Day: "2025-06-12", Kind: "Qualified Dividend", Symbol: "XYZ",
				AmountCents: new(int64(500)), FeesCents: new(int64(0)), GrossCents: new(int64(500)), Category: "dividend", Rule: "file.income",
				Flags: []string{"late_api_row"},
			},
		)
		pl := planRows(p)
		reconcilePlan(t, p, pl)
		late := &p.rows[1]
		if got := listedAs(pl, late); !slices.Equal(got, []string{"late_api_row"}) {
			t.Errorf("the late dividend is listed %q, want late_api_row", got)
		}
		if got := movesText(movesOf(pl, late)); len(got) > 0 {
			t.Errorf("the late dividend is written %q", got)
		}
	})
	t.Run("two-row event", func(t *testing.T) {
		p := rowsPortable(
			LedgerRow{
				Ref: "Cf.1", Source: "file", Day: "2022-05-05", Kind: "Cash Merger", Symbol: "ACQD",
				AmountCents: new(int64(120000)), FeesCents: new(int64(0)), GrossCents: new(int64(120000)), Category: "sell",
				Rule: "file.proceeds", Flags: []string{"two_row_event", "late_api_row"},
			},
			LedgerRow{
				Ref: "Cf.2", Source: "file", Day: "2022-05-05", Kind: "Cash Merger Adj", Symbol: "ACQD",
				AmountCents: new(int64(0)), FeesCents: new(int64(0)), GrossCents: new(int64(0)), QuantityMicros: new(int64(-30_000_000)),
				Category: "other", Rule: "file.holding", Flags: []string{"two_row_event"},
			},
		)
		pl := planRows(p)
		reconcilePlan(t, p, pl)
		for i := range p.rows {
			x := &p.rows[i]
			if got := append(movesText(movesOf(pl, x)), listedAs(pl, x)...); len(got) == 0 {
				t.Errorf("%s %s is neither written nor listed", x.Ref, x.Kind)
			}
		}
	})
}

// Ghostfolio's activities are dated about noon UTC: a row without a time at
// noon, one with a time its New York time of day over 24 after noon, to the
// millisecond, so that rows a second apart keep their order; a time on
// another day than the row's is not used. A server from UTC-11 to UTC+11
// reads each date as the row's day, and one at UTC+12 as the next day, as
// the export's note says.
func TestGhostfolioActivityDates(t *testing.T) {
	t.Parallel()
	ny := nytime.NewYork()
	at := func(day nytime.Date, tm time.Time) *LedgerRow { return &LedgerRow{Day: day, Time: tm} }
	for _, c := range []struct {
		x    *LedgerRow
		want string
	}{
		{at("2024-04-04", time.Time{}), "2024-04-04T12:00:00.000Z"},
		{at("2024-04-04", time.Date(2024, 4, 4, 0, 0, 0, 0, ny)), "2024-04-04T12:00:00.000Z"},
		{at("2024-04-04", time.Date(2024, 4, 4, 11, 54, 14, 0, ny)), "2024-04-04T12:29:45.583Z"},
		{at("2024-04-04", time.Date(2024, 4, 4, 11, 54, 15, 0, ny)), "2024-04-04T12:29:45.625Z"},
		{at("2024-04-04", time.Date(2024, 4, 4, 23, 59, 59, 0, ny)), "2024-04-04T12:59:59.958Z"},
		{at("2024-04-05", time.Date(2024, 4, 4, 20, 0, 0, 0, ny)), "2024-04-05T12:00:00.000Z"},
	} {
		got := gfDateTime(c.x)
		if got != c.want {
			t.Errorf("gfDateTime(%s at %v) = %s, want %s", c.x.Day, c.x.Time, got, c.want)
		}
		when, err := time.Parse(time.RFC3339Nano, got)
		if err != nil {
			t.Fatal(err)
		}
		for _, hours := range []int{-11, 11, 12} {
			want := string(c.x.Day)
			if hours == 12 {
				want = when.AddDate(0, 0, 1).Format(time.DateOnly)
			}
			if day := when.In(time.FixedZone("", hours*3600)).Format(time.DateOnly); day != want {
				t.Errorf("a server at UTC%+d reads %s as %s, want %s", hours, got, day, want)
			}
		}
	}
	out, err := ghostfolioFiles(rowsPortable(), ExportOptions{Format: "ghostfolio"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(out.notes, func(n string) bool {
		return strings.Contains(n, "Activities are dated about noon UTC, which a server from UTC-11 to UTC+11 reads as "+
			"their day; one at UTC+12 or later reads the next day.")
	}) {
		t.Errorf("no note says which servers read an activity's date as its day:\n%s", strings.Join(out.notes, "\n"))
	}
}

// A row of two or more securities moves its shares only in its legs: the
// ledger gives it no quantity. A journal of two securities out of the
// account, a transfer in of two from another broker that you booked
// transfer_in, and a journal of shares both ways, which the store books
// other, are listed, the first two as legs and the third as other, rather
// than left out as rows of nothing, which would lose their shares without
// a word. A pair of journals of opposite cash whose legs also move shares
// is listed side by side, rather than written as a transfer of the cash
// alone. The plan reconciles each.
func TestPortableLegsListed(t *testing.T) {
	t.Parallel()
	t.Run("store", func(t *testing.T) {
		t.Parallel()
		s := newStore(t, Options{})
		ny := func(mo time.Month, d, h int) time.Time { return nyAt(2025, mo, d, h, 0) }
		aapl, msft := stockOf("AAPL", 1973757747), stockOf("MSFT", 1973757748)
		importFiles(t, s, ImportOptions{}, "transactions.json", cliJSON(t,
			txnRaw(individual, 301, ny(time.January, 6, 10), "TRADE", "", -2000, securityLeg(aapl, 10, -2000, 200, "OPENING")),
			txnRaw(individual, 302, ny(time.January, 6, 11), "TRADE", "", -3000, securityLeg(msft, 10, -3000, 300, "OPENING")),
			txnRaw(individual, 303, ny(time.February, 3, 10), "JOURNAL", "JOURNAL SHS TO ...999", 0,
				securityLeg(aapl, -10, 0, 0, ""), securityLeg(msft, -10, 0, 0, "")),
			txnRaw(individual, 304, ny(time.February, 4, 10), "RECEIVE_AND_DELIVER", "TRANSFER OF SECURITY OR OPTION IN", 0,
				securityLeg(aapl, 10, 0, 200, ""), securityLeg(msft, 10, 0, 300, "")),
			txnRaw(individual, 305, ny(time.February, 5, 10), "JOURNAL", "JOURNAL SHS", 0,
				securityLeg(aapl, -10, 0, 200, ""), securityLeg(msft, 7, 0, 300, "")),
		))
		decide(t, s, Decision{Kind: "category", Subject: "a:1:304", Value: "transfer_in"})
		p, pl := planOfStore(t, s, ExportOptions{})
		for _, c := range []struct{ ref, category, reason string }{
			{"T303", "transfer_out", "legs"}, {"T304", "transfer_in", "legs"}, {"T305", "other", "other"},
		} {
			x := refOf(t, p, 1, c.ref)
			if x.Category != c.category || x.QuantityMicros != nil {
				t.Fatalf("the store books %s as %s, of quantity %v, not as %s without one: the test has nothing to find",
					c.ref, x.Category, x.QuantityMicros, c.category)
			}
			if got := listedAs(pl, x); !slices.Equal(got, []string{c.reason}) {
				t.Errorf("%s, of %s, is listed %q, want %s", c.ref, c.category, got, c.reason)
			}
		}
		if pl.zero != 0 {
			t.Errorf("the plan leaves out %d rows of nothing, want none", pl.zero)
		}
	})
	t.Run("pair", func(t *testing.T) {
		t.Parallel()
		legs := func(sign int64) []LegRow {
			return []LegRow{
				{Leg: 1, AssetType: "CURRENCY", Symbol: "CURRENCY_USD", CashCents: new(sign * 10000)},
				{Leg: 2, AssetType: "EQUITY", Symbol: "AAPL", QuantityMicros: new(-sign * 10_000_000)},
				{Leg: 3, AssetType: "EQUITY", Symbol: "MSFT", QuantityMicros: new(-sign * 10_000_000)},
			}
		}
		journal := func(account int64, ref string, sign int64, other string) LedgerRow {
			return LedgerRow{
				Ref: ref, AccountID: account, Source: "api", Day: "2025-03-10", Kind: "JOURNAL", AmountCents: new(sign * 10000),
				FeesCents: new(int64(0)), GrossCents: new(sign * 10000), Category: "journal", PairKind: "journal",
				PairRef: other, PairAccountID: 3 - account,
			}
		}
		p := &portable{
			accounts:   []portableAccount{{id: 1, masked: "...123", label: "Schwab ...123"}, {id: 2, masked: "...456", label: "Schwab ...456"}},
			rows:       []LedgerRow{journal(1, "T1", -1, "T2"), journal(2, "T2", 1, "T1")},
			legs:       map[portableKey][]LegRow{{1, "T1"}: legs(-1), {2, "T2"}: legs(1)},
			securities: map[string]portableSecurity{}, cash: map[int64][]portableCash{},
		}
		pl := planRows(p)
		reconcilePlan(t, p, pl)
		for i := range p.rows {
			if got := listedAs(pl, &p.rows[i]); !slices.Equal(got, []string{"legs"}) {
				t.Errorf("A%d %s is listed %q, want legs", p.rows[i].AccountID, p.rows[i].Ref, got)
			}
		}
	})
}

// csvColumn returns the cells of the column named name of each row of a
// CSV whose first line is its header.
func csvColumn(t *testing.T, data []byte, name string) []string {
	t.Helper()
	rows, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(rows[0], name)
	if i < 0 {
		t.Fatalf("no column %s in %q", name, rows[0])
	}
	var out []string
	for _, r := range rows[1:] {
		out = append(out, r[i])
	}
	return out
}

// outFile returns the file of out named name.
func outFile(t *testing.T, out portableOut, name string) []byte {
	t.Helper()
	for _, f := range out.files {
		if f.name == name {
			return f.data
		}
	}
	t.Fatalf("no file %s", name)
	return nil
}

// An option on a future is written in Portfolio Performance's WKN, which
// it compares whole, and not in its Ticker Symbol, which it cuts at the
// first dot: two strikes of one series, 110.5 and 110.75, which a ticker
// would make one security, stay two.
func TestPPFutureOptionInWKN(t *testing.T) {
	t.Parallel()
	thousand := 1000.0
	p := rowsPortable(
		LedgerRow{
			Ref: "T1", Source: "api", Day: "2025-10-01", Kind: "TRADE", Symbol: "/ZNZ25_C110.5:XCBT", SecurityKey: "i:1",
			AmountCents: new(int64(-50000)), FeesCents: new(int64(0)), GrossCents: new(int64(-50000)),
			QuantityMicros: new(int64(1_000_000)), Category: "buy",
		},
		LedgerRow{
			Ref: "T2", Source: "api", Day: "2025-10-01", Kind: "TRADE", Symbol: "/ZNZ25_C110.75:XCBT", SecurityKey: "i:2",
			AmountCents: new(int64(25000)), FeesCents: new(int64(0)), GrossCents: new(int64(25000)),
			QuantityMicros: new(int64(-1_000_000)), Category: "sell",
		},
	)
	for _, x := range p.rows {
		p.securities[x.SecurityKey] = portableSecurity{key: x.SecurityKey, assetType: "OPTION", symbol: x.Symbol, multiplier: &thousand}
	}
	out, err := ppFiles(p, ExportOptions{Format: "pp"})
	if err != nil {
		t.Fatal(err)
	}
	data := outFile(t, out, ppAccountFile)
	if got, want := csvColumn(t, data, "WKN"), []string{"/ZNZ25_C110.5:XCBT", "/ZNZ25_C110.75:XCBT"}; !slices.Equal(got, want) {
		t.Errorf("the WKNs are %q, want %q", got, want)
	}
	if got := csvColumn(t, data, "Ticker Symbol"); !slices.Equal(got, []string{"", ""}) {
		t.Errorf("the tickers are %q, want none", got)
	}
}

// readSecurities gives what the securities view holds, in which a
// security's symbol, CUSIP and description are each the least of those that
// its keys had last; but it finds them by the security's keys, rather than
// going through every one in the store for each security.
func TestReadSecurities(t *testing.T) {
	t.Parallel()
	s := newStore(t, Options{})
	name := func(kind, value string) nameObservation {
		return nameObservation{kind: kind, value: value, seenIn: "transaction"}
	}
	stock := keyObservation{key: "i:100", assetType: "EQUITY", typ: "COMMON_STOCK"}
	option := keyObservation{
		key: "i:200", assetType: "OPTION", typ: "VANILLA", putCall: "CALL", strike: 52.5, expiration: "2026-09-18",
		multiplier: 100, underlyingSymbol: "NEXTA",
	}
	if err := s.withWrite(t.Context(), "observing keys", func(w *wtx) error {
		return errors.Join(
			// The stock had its latest names from the start, so that those first seen last are others.
			observe(w, day(2026, 1, 1), stock, name("symbol", "FIRST"), name("cusip", "100000000"), name("cusip", "300000000"),
				name("description", "FIRST CORP"), name("symbol", "NEXTA"), name("cusip", "200000000"), name("description", "NEXT CORP A")),
			observe(w, day(2026, 2, 1), stock, name("symbol", "NEXTA"), name("cusip", "200000000"), name("description", "NEXT CORP A")),
			// The stock's other key, its CUSIP's, had other names at that time.
			observe(w, day(2026, 2, 1), keyObservation{key: "c:300000000"}, name("symbol", "NEXTB"), name("cusip", "300000000"),
				name("description", "NEXT CORP B")),
			observe(w, day(2026, 3, 1), stock, name("uniform_symbol", "AAA")),
			// The option's CUSIP and description are its other key's alone.
			observe(w, day(2026, 4, 1), option, name("symbol", "NEXTA 260918C00052500")),
			observe(w, day(2026, 4, 1), keyObservation{key: "c:0NEXT..RI60052500"}, name("symbol", "NEXTA 260918C00052500"),
				name("cusip", "0NEXT..RI60052500"), name("description", "CALL NEXT CORP")),
			observe(w, day(2026, 4, 1), keyObservation{key: "x:9"}, name("description", "A FUND")),
			observe(w, day(2026, 4, 1), keyObservation{key: "s:EQUITY:NONE", assetType: "EQUITY"}),
		)
	}); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"i:100", "EQUITY", "COMMON_STOCK", "NEXTA", "200000000", "NEXT CORP A", "NULL", "NULL", "NULL", "NULL", "NULL"},
		{
			"i:200", "OPTION", "VANILLA", "NEXTA 260918C00052500", "0NEXT..RI60052500", "CALL NEXT CORP",
			"CALL", "52.5", "2026-09-18", "100", "NEXTA",
		},
		{"s:EQUITY:NONE", "EQUITY", "NULL", "NULL", "NULL", "NULL", "NULL", "NULL", "NULL", "NULL", "NULL"},
		{"x:9", "NULL", "NULL", "NULL", "NULL", "A FUND", "NULL", "NULL", "NULL", "NULL", "NULL"},
	}
	if view := storeRows(t, s, `SELECT security_key, asset_type, type, symbol, cusip, description, put_call, strike, expiration_day,
		multiplier, underlying_symbol FROM securities ORDER BY security_key`); !reflect.DeepEqual(view, want) {
		t.Errorf("the securities view holds\n%q\nwant\n%q", view, want)
	}
	plan := strings.Join(planOf(t, &Reader{s: s}, securitiesQuery), "\n")
	if strings.Count(plan, "SEARCH k USING COVERING INDEX instrument_key_security (security_id=?)") != 3 ||
		strings.Count(plan, "SEARCH n USING PRIMARY KEY (key=? AND kind=?)") != 3 {
		t.Errorf("readSecurities does not find each of the three names by the security's keys:\n%s", plan)
	}

	text := func(s string) string { return cmp.Or(s, "NULL") }
	number := func(f *float64) string {
		if f == nil {
			return "NULL"
		}
		return strconv.FormatFloat(*f, 'f', -1, 64)
	}
	var got [][]string
	if err := s.withWrite(t.Context(), "reading without the view", func(w *wtx) error {
		// So that readSecurities cannot read the view.
		if _, err := w.exec("DROP VIEW securities"); err != nil {
			return err
		}
		securities, err := readSecurities(w)
		got = nil
		for _, key := range slices.Sorted(maps.Keys(securities)) {
			x := securities[key]
			got = append(got, []string{
				x.key, text(x.assetType), text(x.typ), text(x.symbol), text(x.cusip), text(x.description), text(x.putCall),
				number(x.strike), text(string(x.expiration)), number(x.multiplier), text(x.underlying),
			})
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("readSecurities gives\n%q\nwant\n%q", got, want)
	}
}

// A security's Security Name in Portfolio Performance is the store's name
// for it, the same in every export, whatever its days: the demo's XYZ,
// which its History file names XYZ CORP by its symbol, and the API XYZ
// CORP COMMON STOCK by its instrument, has the API's name in an export of
// every day, of the file's days only, and of the API's only. A security
// that the store has no name for is named by a History file's row, and
// one that no such row names, by its symbol.
func TestPPSecurityNames(t *testing.T) {
	t.Parallel()
	names := func(t *testing.T, p *portable) map[string][]string {
		t.Helper()
		out, err := ppFiles(p, ExportOptions{Format: "pp"})
		if err != nil {
			t.Fatal(err)
		}
		data := outFile(t, out, ppAccountFile)
		tickers, names := csvColumn(t, data, "Ticker Symbol"), csvColumn(t, data, "Security Name")
		byTicker := map[string][]string{}
		for i, ticker := range tickers {
			byTicker[ticker] = append(byTicker[ticker], names[i])
		}
		return byTicker
	}
	t.Run("store", func(t *testing.T) {
		t.Parallel()
		s := portableDemo(t)
		for _, o := range []ExportOptions{{}, {To: "2022-12-31"}, {From: "2025-01-01"}} {
			got := names(t, portableOf(t, s, o))["XYZ"]
			if len(got) == 0 || slices.ContainsFunc(got, func(n string) bool { return n != "XYZ CORP COMMON STOCK" }) {
				t.Errorf("%s names XYZ %q, want XYZ CORP COMMON STOCK", variantName(o), got)
			}
		}
	})
	t.Run("rows", func(t *testing.T) {
		t.Parallel()
		buy := func(ref, source, symbol, description string) LedgerRow {
			return LedgerRow{
				Ref: ref, Source: source, Day: "2022-01-03", Kind: "Buy", Symbol: symbol, Description: description,
				AmountCents: new(int64(-1000)), FeesCents: new(int64(0)), GrossCents: new(int64(-1000)),
				QuantityMicros: new(int64(1_000_000)), Category: "buy",
			}
		}
		got := names(t, rowsPortable(buy("Cf.1", "file", "ABC", "ABC INC"), buy("T1", "api", "DEF", "")))
		if want := map[string][]string{"ABC": {"ABC INC"}, "DEF": {"DEF"}}; !reflect.DeepEqual(got, want) {
			t.Errorf("the names are %q, want %q", got, want)
		}
	})
}

// A stock whose last move in the store is the removal of its shares by a
// corporate action, as portableStore's ACQD by a cash merger, has the same
// custom profile in every export of the store, whatever its days and
// account: in one that ends before the merger, which holds only its buy,
// as in one of every day. An export whose days begin after the stock's
// first move, and that writes it, says that an earlier export may have
// written it on its Yahoo ticker, and from which day to import it again.
func TestGhostfolioDelistedInEveryExport(t *testing.T) {
	t.Parallel()
	s := portableStore(t)
	profile := uuidV5(gfNamespace, "schwabtx security ACQD")
	for _, c := range []struct {
		o     ExportOptions
		types []string
		note  bool
	}{
		{ExportOptions{}, []string{gfBuy, gfSell}, false},
		{ExportOptions{To: "2022-05-04"}, []string{gfBuy}, false},
		{ExportOptions{Account: "A3", To: "2022-05-04"}, []string{gfBuy}, false},
		{ExportOptions{From: "2022-05-05"}, []string{gfSell}, true},
		{ExportOptions{Account: "A3", From: "2022-05-05"}, []string{gfSell}, true},
		{ExportOptions{From: "2022-05-06"}, nil, false},
	} {
		c.o.Format = "ghostfolio"
		out, err := ghostfolioFiles(portableOf(t, s, c.o), c.o)
		if err != nil {
			t.Fatal(err)
		}
		var f gfFile
		if err := json.Unmarshal(outFile(t, out, ghostfolioFile), &f); err != nil {
			t.Fatal(err)
		}
		var types []string
		for _, a := range f.Activities {
			switch {
			case a.Symbol == "ACQD":
				t.Errorf("%s writes %s %s on Yahoo's ticker", variantName(c.o), a.Comment, a.Type)
			case a.Symbol == profile && a.DataSource == gfManual:
				types = append(types, a.Type)
			}
		}
		if !slices.Equal(types, c.types) {
			t.Errorf("%s writes ACQD's activities %q on its custom profile, want %q", variantName(c.o), types, c.types)
		}
		note := slices.ContainsFunc(out.notes, func(n string) bool {
			return strings.HasPrefix(n, "ACQD is written on a custom profile") && strings.Contains(n, " from 2022-01-21, ") &&
				strings.Contains(n, "its Yahoo ticker, ACQD, stay there in Ghostfolio")
		})
		if note != c.note {
			t.Errorf("%s says ACQD may be on its Yahoo ticker from an earlier export: %t, want %t; the notes:\n%s",
				variantName(c.o), note, c.note, strings.Join(out.notes, "\n"))
		}
	}
}

// Both formats write a return of capital as a dividend, and say so.
// Portfolio Performance's note says that the rows' notes tell which, as
// each such row's does; a Ghostfolio activity has no note but its
// comment, which names only its rows, so Ghostfolio's note names them by
// their comments.
func TestPortableReturnOfCapitalNamed(t *testing.T) {
	t.Parallel()
	s := portableStore(t)
	p := portableOf(t, s, ExportOptions{})
	comment := "schwabtx A3 " + rowOf(t, p, 3, "2022-05-17", "Return Of Capital", "VTI").Ref
	gf, err := ghostfolioFiles(p, ExportOptions{Format: "ghostfolio"})
	if err != nil {
		t.Fatal(err)
	}
	var f gfFile
	if err := json.Unmarshal(outFile(t, gf, ghostfolioFile), &f); err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(f.Activities, func(a gfActivity) bool { return a.Comment == comment }); i < 0 || f.Activities[i].Type != gfDividend {
		t.Errorf("Ghostfolio has no dividend commented %s", comment)
	}
	ppNote := "Returns of capital are written as dividends, as income: neither tool takes an activity that lowers a " +
		"holding's cost. Their notes say which."
	gfNote := "Returns of capital are written as dividends, as income: neither tool takes an activity that lowers a " +
		"holding's cost. They are the dividends commented " + comment + "."
	if !slices.Contains(gf.notes, gfNote) || slices.Contains(gf.notes, ppNote) {
		t.Errorf("Ghostfolio's notes do not name the return of capital by its comment:\n%s", strings.Join(gf.notes, "\n"))
	}
	pp, err := ppFiles(p, ExportOptions{Format: "pp"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(pp.notes, ppNote) || slices.Contains(pp.notes, gfNote) {
		t.Errorf("Portfolio Performance's notes do not say that the rows' notes tell the returns of capital:\n%s",
			strings.Join(pp.notes, "\n"))
	}
	if notes := csvColumn(t, outFile(t, pp, ppAccountFile), "Note"); !slices.ContainsFunc(notes, func(n string) bool {
		return strings.HasPrefix(n, comment+":") && strings.HasSuffix(n, " [a return of capital]")
	}) {
		t.Errorf("no row of Portfolio Performance's notes %s as a return of capital", comment)
	}
}

// Shares moved without cash and without a price in the store are written
// to Ghostfolio at a price of 0, and listed with what that does there:
// shares in come at a cost of 0, and shares out are a sale for nothing,
// which Ghostfolio books as a loss of their whole cost.
func TestGhostfolioUnpricedShares(t *testing.T) {
	t.Parallel()
	move := func(ref string, day nytime.Date, quantity int64, category string) LedgerRow {
		return LedgerRow{
			Ref: ref, Source: "file", Day: day, Kind: "Security Transfer", Symbol: "AAPL", AmountCents: new(int64(0)),
			FeesCents: new(int64(0)), GrossCents: new(int64(0)), QuantityMicros: new(quantity), Category: category,
			Rule: "file.holding",
		}
	}
	p := rowsPortable(move("Ct.1", "2024-01-10", 20_000_000, "transfer_in"), move("Ct.2", "2024-06-10", -20_000_000, "transfer_out"))
	out, err := ghostfolioFiles(p, ExportOptions{Format: "ghostfolio"})
	if err != nil {
		t.Fatal(err)
	}
	var f gfFile
	if err := json.Unmarshal(outFile(t, out, ghostfolioFile), &f); err != nil {
		t.Fatal(err)
	}
	var activities []string
	for _, a := range f.Activities {
		activities = append(activities, strings.Join([]string{a.Type, a.Symbol, a.Quantity.String(), a.UnitPrice.String()}, " "))
	}
	if want := []string{"BUY AAPL 20 0", "SELL AAPL 20 0"}; !slices.Equal(activities, want) {
		t.Errorf("the activities are %q, want %q", activities, want)
	}
	hints := map[string]string{}
	for _, sk := range out.skipped {
		if sk.Reason != "needs_value" || !sk.Written {
			t.Errorf("%s is listed as %s, written %t, want needs_value, written", sk.Ref, sk.Reason, sk.Written)
		}
		hints[sk.Ref] = sk.Hint
	}
	edited := ". An edited activity is no longer found again by a later import"
	if want := map[string]string{
		"Ct.1": "written at a price of 0, as Ghostfolio counts the shares' cost: edit it there" + edited,
		"Ct.2": "written as a sale at a price of 0, which Ghostfolio books as a loss of the shares' whole cost: edit the " +
			"price there" + edited,
	}; !reflect.DeepEqual(hints, want) {
		t.Errorf("the rows are listed with\n%q, want\n%q", hints, want)
	}
}

// An account keeps its label when the store learns of another whose number
// ends the same way: the account of the lowest ref keeps the bare label,
// and only a later one is told apart by its ref, since refs only grow.
func TestPortableLabelsKeepTheFirst(t *testing.T) {
	t.Parallel()
	labels := func(accounts ...portableAccount) []string {
		labelAccounts(accounts)
		var out []string
		for _, a := range accounts {
			out = append(out, a.label)
		}
		return out
	}
	before := []portableAccount{{id: 1, masked: "...135"}, {id: 2, masked: "...398"}}
	if got, want := labels(before...), []string{"Schwab ...135", "Schwab ...398"}; !slices.Equal(got, want) {
		t.Errorf("the labels are %q, want %q", got, want)
	}
	after := append(slices.Clone(before), portableAccount{id: 3, masked: "...398"}, portableAccount{id: 4, masked: "...135"})
	if got, want := labels(after...), []string{"Schwab ...135", "Schwab ...398", "Schwab ...398 (A3)", "Schwab ...135 (A4)"}; !slices.Equal(got, want) {
		t.Errorf("once the store learns A3 and A4, the labels are %q, want %q", got, want)
	}
}
