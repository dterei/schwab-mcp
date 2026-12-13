-- The schwabtx store, schema 2: Schwab's daily price history, as each read served it.
--
-- Evidence only: rows are inserted once, and never changed or deleted. Prices are public; a
-- symbol is a ticker or a $ index (history.RecordPriceHistory records no other), and the one
-- free text, a read's error, is stored through mask.Text. Nothing is derived: what a read
-- served is the days it asked for, less those price_absent says it left out, each at the
-- latest figures recorded up to it.

-- ---------------------------------------------------------------- price history (evidence)

CREATE TABLE price_read (                         -- one request of a symbol's daily candles
  price_read_id   INTEGER PRIMARY KEY,
  symbol          TEXT NOT NULL CHECK (symbol <> '' AND length(symbol) <= 12
                    AND symbol NOT GLOB '*[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]*'),
  first_day       TEXT NOT NULL CHECK (DAY(first_day)),                       -- the New York days asked
  last_day        TEXT NOT NULL CHECK (DAY(last_day) AND last_day >= first_day),
  window_start    TEXT NOT NULL CHECK (INSTANT(window_start)),                -- startDate as sent
  window_end      TEXT NOT NULL CHECK (INSTANT(window_end) AND window_end >= window_start),
  sent_at         TEXT NOT NULL CHECK (INSTANT(sent_at)),
  answered_at     TEXT NOT NULL CHECK (INSTANT(answered_at) AND answered_at >= sent_at),
  outcome         TEXT NOT NULL CHECK (outcome IN ('answered','refused','failed')),
  http_status     INTEGER,
  correlation_id  TEXT,
  error           TEXT,                              -- through mask.Text, as api_read.error
  answered_symbol TEXT,                              -- the answer's symbol when not the one sent
  empty           INTEGER CHECK (empty IN (0, 1)),   -- as sent
  candles         INTEGER NOT NULL DEFAULT 0 CHECK (candles >= 0),   -- kept
  unclosed        INTEGER NOT NULL DEFAULT 0 CHECK (unclosed >= 0),  -- of sessions not closed at answered_at: not kept
  outside         INTEGER NOT NULL DEFAULT 0 CHECK (outside >= 0),   -- of days outside first_day..last_day: not kept
  digest          BLOB CHECK (digest IS NULL OR length(digest) = 32),   -- SHA-256 of the body
  problems        TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(problems)),
  raw             TEXT,                              -- the body, only when it has problems or unknown keys
  CHECK ((outcome = 'answered') = (empty IS NOT NULL))
) STRICT;
CREATE INDEX price_read_symbol ON price_read (symbol, price_read_id);

CREATE TABLE price_bar (                          -- each set of figures a candle has had
  symbol    TEXT NOT NULL,
  day       TEXT NOT NULL CHECK (DAY(day)),          -- Candle.SessionDay(), never the stamp
  read_id   INTEGER NOT NULL REFERENCES price_read,  -- the first read that served these figures
  open REAL, high REAL, low REAL, close REAL,        -- float64 as sent; NULL where none was
  volume    INTEGER,                                 -- as sent; NULL where it was no whole number
  stamp_ms  INTEGER NOT NULL,                        -- the candle's datetime as sent
  PRIMARY KEY (symbol, day, read_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE price_absent (                       -- a stored day inside a read's days that it did not serve
  symbol  TEXT NOT NULL,
  day     TEXT NOT NULL CHECK (DAY(day)),
  read_id INTEGER NOT NULL REFERENCES price_read,
  PRIMARY KEY (symbol, day, read_id)
) STRICT, WITHOUT ROWID;

-- ---------------------------------------------------------------- what never changes

CREATE TRIGGER price_read_fixed BEFORE UPDATE ON price_read
BEGIN SELECT RAISE(ABORT, 'store: a price read is recorded once'); END;
CREATE TRIGGER price_read_kept BEFORE DELETE ON price_read
BEGIN SELECT RAISE(ABORT, 'store: price reads are never deleted'); END;
CREATE TRIGGER price_bar_fixed BEFORE UPDATE ON price_bar
BEGIN SELECT RAISE(ABORT, 'store: a candle''s figures are recorded once'); END;
CREATE TRIGGER price_bar_kept BEFORE DELETE ON price_bar
BEGIN SELECT RAISE(ABORT, 'store: candles are never deleted'); END;
CREATE TRIGGER price_absent_fixed BEFORE UPDATE ON price_absent
BEGIN SELECT RAISE(ABORT, 'store: an absence is recorded once'); END;
CREATE TRIGGER price_absent_kept BEFORE DELETE ON price_absent
BEGIN SELECT RAISE(ABORT, 'store: absences are never deleted'); END;

-- ---------------------------------------------------------------- views

-- Each symbol's candles as its basis read served them: one split basis. The basis read is the
-- symbol's latest answered read that kept candles, by when it was answered and then by its
-- number; a candle is the latest figures of its day recorded up to that read, on a day the
-- read asked for and did not leave out.
CREATE VIEW prices AS
WITH basis AS (
  SELECT symbol, read_id, first_day, last_day, answered_at
  FROM (SELECT r.symbol, r.price_read_id AS read_id, r.first_day, r.last_day, r.answered_at,
               row_number() OVER (PARTITION BY r.symbol ORDER BY r.answered_at DESC, r.price_read_id DESC) AS n
        FROM price_read r WHERE r.outcome = 'answered' AND r.candles > 0)
  WHERE n = 1
)
SELECT b.symbol, v.day, v.open, v.high, v.low, v.close, v.volume, v.stamp_ms,
       'P' || b.read_id AS basis_read, b.answered_at AS basis_at, 'P' || v.read_id AS first_served_by
FROM basis b
JOIN price_bar v ON v.symbol = b.symbol AND v.day BETWEEN b.first_day AND b.last_day
 AND v.read_id = (SELECT max(w.read_id) FROM price_bar w
                   WHERE w.symbol = v.symbol AND w.day = v.day AND w.read_id <= b.read_id)
WHERE NOT EXISTS (SELECT 1 FROM price_absent a
                   WHERE a.symbol = v.symbol AND a.day = v.day AND a.read_id = b.read_id);

-- What was asked, when, and what came of it; without Schwab's error text, as the reads view.
CREATE VIEW price_reads AS
SELECT 'P' || price_read_id AS ref, symbol, first_day, last_day, sent_at, answered_at, outcome,
       http_status, answered_symbol, empty, candles, unclosed, outside,
       json_array_length(problems) AS problems
FROM price_read;
