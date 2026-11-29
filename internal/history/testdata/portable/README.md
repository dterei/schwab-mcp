# The demo store's files

`portableDemo` (portable_test.go) makes the demo store of the portable
exports' design review again from these files, and the fake's fixtures:

- `demo-transactions.json` holds the 18 API transactions that the demo adds
  to the fixtures' `transactions.json`, in Schwab's shapes, as
  `schwabtx transactions -json` writes them: journals of cash and of shares
  between ...135 and ...398, a sweep pair, a journal to an account outside
  the store, an option's expiration (RECEIVE_AND_DELIVER), a short sale and
  its cover, a spread, a MONEY_MARKET row, an ACH and a wire out, a foreign
  tax, an ADR fee, margin interest and a W-8 refund. Their shapes are made
  up, after one example each or none.
- `Individual_XXX783_Transactions_20221101-090000.csv` and
  `Individual_XXX135_Transactions_20221101-090000.csv` are History exports
  of 2022 of ...783, its rows oldest first, unlike Schwab's, and of ...135,
  whose two rows receive ...783's journals.

Every account number, symbol, CUSIP and amount in them is made up, as the
fixtures' are.
