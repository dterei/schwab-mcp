package mcpserver

import (
	"context"

	"github.com/dterei/schwab-mcp/internal/history"
	"github.com/dterei/schwab-mcp/internal/lookup"
)

// get_realized_gains gives the realized gains of a period as schwabtx gains
// adds them up.

// registerGains registers get_realized_gains.
func (s *Server) registerGains() {
	addTool(s, getRealizedGainsDef, getRealizedGains)
}

// getRealizedGainsDef is get_realized_gains' definition.
var getRealizedGainsDef = toolDef{
	name:  "get_realized_gains",
	title: "Schwab realized gains",
	description: "The gains that the accounts realized on the lots closed over a period, by account, term and symbol, from the " +
		"Realized Gain/Loss exports in the local history alone, as schwabtx gains gives them. gain is proceeds less cost plus " +
		"the loss that wash sales disallow, after trade fees. lots counts every lot; the lots_not_known of them, such as one " +
		"without a cost, are in no sum. Where a warning names missing days, a figure counts only the lots held. get_positions " +
		"gives the open profit or loss of what is held now: do not add the two.",
	slot: true,
	args: reportArgs,
}

// getRealizedGainsOut is get_realized_gains' answer: the days and the
// figures of schwabtx gains -json.
type getRealizedGainsOut struct {
	envelope
	cuts                    // the symbols
	From     Date           `json:"from"`
	To       Date           `json:"to"`
	Total    gainsFigures   `json:"total"`
	Accounts []gainsAccount `json:"accounts"`
	Terms    []gainsTerm    `json:"terms"`
	Symbols  []gainsSymbol  `json:"symbols"` // the largest gain first, whatever its sign
}

// dropRaw holds no raw JSON: get_realized_gains sends none.
func (o *getRealizedGainsOut) dropRaw() bool { return false }

// lists returns the one list that may be cut, the symbols.
func (o *getRealizedGainsOut) lists() []cuttable { return symbolsCut(&o.Symbols) }

// cutHint says what the cut left out, and how to see more.
func (o *getRealizedGainsOut) cutHint() string {
	return "The symbols left out have the smallest gain or loss, or one that is not known; every other figure counts them. Fewer " +
		"accounts, or a shorter period, shows more."
}

// gainsFigures are the figures of a line, the sums null, never 0, when not
// known.
type gainsFigures struct {
	Lots           int          `json:"lots"`
	NotKnown       int          `json:"lots_not_known"`
	Proceeds       lookup.Money `json:"proceeds"`
	Cost           lookup.Money `json:"cost"`
	DisallowedLoss lookup.Money `json:"disallowed_loss"`
	Gain           lookup.Money `json:"gain"`
}

// A gainsAccount is an account's line, named as get_value_history names it.
type gainsAccount struct {
	accountRef
	StoreRef Ident `json:"store_ref"`
	gainsFigures
}

// A gainsTerm is the line of a term: short, long or not_said.
type gainsTerm struct {
	Term Ident `json:"term"`
	gainsFigures
}

// A gainsSymbol is a symbol's line, an option's under its underlying; null
// is that of the lots that name none.
type gainsSymbol struct {
	Symbol *Ident `json:"symbol"`
	gainsFigures
}

// getRealizedGains answers get_realized_gains.
func getRealizedGains(ctx context.Context, c *call, in reportIn) (getRealizedGainsOut, error) {
	r, picked, err := readReport(ctx, c, in, (*history.Reader).Gains)
	if err != nil {
		return getRealizedGainsOut{}, err
	}
	out := getRealizedGainsOut{
		envelope: envelope{Source: sourceStore}, From: Date(r.From), To: Date(r.To), Total: gainsFiguresOf(r.Total),
		Accounts: []gainsAccount{}, Terms: []gainsTerm{}, Symbols: []gainsSymbol{},
	}
	for _, a := range r.Accounts {
		d, err := c.reportAccount(picked, a.ID)
		if err != nil {
			return getRealizedGainsOut{}, err
		}
		out.Accounts = append(out.Accounts, gainsAccount{c.ref(d), Ident(d.storeRef), gainsFiguresOf(a.Gains)})
	}
	for _, g := range r.Terms {
		out.Terms = append(out.Terms, gainsTerm{Ident(g.Name), gainsFiguresOf(g.Gains)})
	}
	for _, g := range r.Symbols {
		out.Symbols = append(out.Symbols, gainsSymbol{identPtr(g.Name), gainsFiguresOf(g.Gains)})
	}
	c.warnReport(r.Warnings)
	return out, nil
}

// gainsFiguresOf returns g as the figures of a line.
func gainsFiguresOf(g history.Gains) gainsFigures {
	return gainsFigures{
		Lots: g.Lots, NotKnown: g.NotKnown, Proceeds: moneyCents(g.Proceeds.Value()), Cost: moneyCents(g.Cost.Value()),
		DisallowedLoss: moneyCents(g.DisallowedLoss.Value()), Gain: moneyCents(g.Gain.Value()),
	}
}
