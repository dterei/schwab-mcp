// Command schwabtx connects to the Charles Schwab Trader API. It prints the
// accounts linked to the login, their positions and balances, and the most
// recent transactions across them, and saves snapshots of their positions
// and balances. It keeps a store of your history, from those snapshots and
// from the exports of schwab.com, which it imports, reports on and exports
// without a login.
//
// Usage:
//
//	schwabtx login           one-time browser login (repeat every 7 days)
//	schwabtx setup           save the app key, secret and paths for the MCP server
//	schwabtx [flags]         print the most recent transactions
//	schwabtx accounts        list the accounts with their nicknames and values
//	schwabtx positions       print each account's positions
//	schwabtx balances        print each account's value, cash and buying power
//	schwabtx snapshot        append today's positions and balances to a file
//	schwabtx import          import snapshots and schwab.com's exports into the store
//	schwabtx status          what the store holds, and what waits for you
//	schwabtx edit            record your decisions about the store's transactions and files
//	schwabtx export          write the store's ledger and views as CSV or JSON Lines
//	schwabtx flows           the cash that came into each account from outside it, or left it
//	schwabtx values          what each account was worth at the end of each day
//	schwabtx perf            each account's return over a period, and the total's
//	schwabtx income          dividends, interest, taxes and fees, by account, month and symbol
//	schwabtx gains           realized gains, by account, term and symbol
//	schwabtx store           check, rebuild, back up or restore the store
//	schwabtx prices          ask Schwab for the daily prices of what the accounts held, into the store
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/dterei/schwab-mcp/internal/mask"
	"github.com/dterei/schwab-mcp/internal/schwab"
)

// maxDays bounds -lookback so it cannot overflow a Duration.
const maxDays = 36500

// maxWindowDays bounds -window to the longest window Schwab serves.
const maxWindowDays = int(schwab.MaxTransactionWindow / (24 * time.Hour))

// timeNow is swapped out in tests.
var timeNow = time.Now

type config struct {
	AppKey      string
	AppSecret   string
	CallbackURL string
	BaseURL     string
	TokenFile   string
}

func loadConfig() (config, error) {
	cfg := config{
		AppKey:      strings.TrimSpace(os.Getenv("SCHWAB_APP_KEY")),
		AppSecret:   strings.TrimSpace(os.Getenv("SCHWAB_APP_SECRET")),
		CallbackURL: strings.TrimSpace(os.Getenv("SCHWAB_CALLBACK_URL")),
		BaseURL:     strings.TrimRight(strings.TrimSpace(os.Getenv("SCHWAB_BASE_URL")), "/"),
		TokenFile:   strings.TrimSpace(os.Getenv("SCHWAB_TOKEN_FILE")),
	}
	if cfg.AppKey == "" || cfg.AppSecret == "" {
		// The key and secret that schwabtx setup saved, in place of those
		// that the environment lacks.
		key, secret, err := savedApp()
		if err != nil {
			return cfg, fmt.Errorf("SCHWAB_APP_KEY and SCHWAB_APP_SECRET must be set, or saved with schwabtx setup (see README.md); %w", err)
		}
		if cfg.AppKey == "" {
			cfg.AppKey = key
		}
		if cfg.AppSecret == "" {
			cfg.AppSecret = secret
		}
	}
	if cfg.AppKey == "" || cfg.AppSecret == "" {
		return cfg, errors.New("SCHWAB_APP_KEY and SCHWAB_APP_SECRET must be set, or saved with schwabtx setup (see README.md)")
	}
	if cfg.CallbackURL == "" {
		cfg.CallbackURL = schwab.DefaultCallbackURL
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = schwab.DefaultBaseURL
	}
	if cfg.TokenFile == "" {
		var err error
		if cfg.TokenFile, err = schwab.DefaultTokenFile(); err != nil {
			return cfg, fmt.Errorf("%w; set SCHWAB_TOKEN_FILE", err)
		}
	}
	return cfg, nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
	case errors.Is(err, context.Canceled):
		os.Exit(130)
	default:
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd := "transactions"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}

	switch cmd {
	case "login":
		// login has no flags, but -h says so, as the usage promises.
		fs := flag.NewFlagSet("schwabtx login", flag.ContinueOnError)
		fs.SetOutput(stderr)
		fs.Usage = func() {
			fmt.Fprint(fs.Output(), "Usage of schwabtx login: it takes no flags. It prints a link to log in at\n"+
				"Schwab and tick the accounts to share, then asks for the address that your\n"+
				"browser lands on.\n")
		}
		if err := parseFlags(fs, args); err != nil {
			return err
		}
		if fs.NArg() > 0 {
			return errors.New("login takes no arguments")
		}
		cfg, err := loadConfig()
		if err != nil {
			return err
		}
		auth, err := newAuth(cfg, stderr)
		if err != nil {
			return err
		}
		if err := login(ctx, cfg, auth, stdin, stdout); err != nil {
			return err
		}
		warnLoginDrift(auth.TokenFile(), stderr)
		return nil
	case "setup":
		return runSetup(ctx, args, stdout, stderr)
	case "transactions":
		return runTransactions(ctx, args, stdout, stderr)
	case "snapshot":
		return runSnapshot(ctx, args, stdout, stderr)
	case "accounts", "balances", "positions":
		return runLookup(ctx, cmd, args, stdout, stderr)
	case "import":
		return runImport(ctx, args, stdout, stderr)
	case "status":
		return runStatus(ctx, args, stdout, stderr)
	case "edit":
		return runEdit(ctx, args, stdout, stderr)
	case "export":
		return runExport(ctx, args, stdout, stderr)
	case "flows":
		return runFlows(ctx, args, stdout, stderr)
	case "values":
		return runValues(ctx, args, stdout, stderr)
	case "perf":
		return runPerf(ctx, args, stdout, stderr)
	case "income":
		return runIncome(ctx, args, stdout, stderr)
	case "gains":
		return runGains(ctx, args, stdout, stderr)
	case "prices":
		return runPrices(ctx, args, stdout, stderr)
	case "store":
		return runStoreCommand(ctx, args, stdout, stderr)
	case "help":
		usage(stdout)
		return nil
	default:
		usage(stderr)
		return fmt.Errorf("unknown command %q", mask.Text(cmd))
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `schwabtx prints your Charles Schwab accounts, positions, balances and most
recent transactions, and saves snapshots of your positions and balances.

  schwabtx login        one-time browser login (Schwab makes you repeat it every 7 days)
  schwabtx setup        save the app key, secret and paths in config.json, for the MCP server
  schwabtx [flags]      print the most recent transactions across all accounts
  schwabtx accounts     list your accounts with their nicknames, types and values
  schwabtx positions    print what each account holds, with cost and open profit or loss
  schwabtx balances     print each account's value, cash and buying power
  schwabtx snapshot     save today's positions and balances of all accounts to a file

It keeps your history in a store, a file on this computer, which these
commands use without a login:

  schwabtx import       import snapshot files and schwab.com's History and Realized exports
  schwabtx status       what the store holds, what waits for you (-review), or one thing (REF)
  schwabtx edit         record your decisions: a category, a match, a file's account
  schwabtx export       write the ledger and the store's other views as CSV or JSON Lines,
                        or for Portfolio Performance or Ghostfolio
  schwabtx flows        the cash that came into each account from outside it, or left it
  schwabtx values       what each account was worth at the end of each day, and why a day
                        has no value
  schwabtx perf         each account's return over a period, and the total's, or why
                        there is none
  schwabtx income       dividends, interest, taxes and fees over a period, by account,
                        month and symbol
  schwabtx gains        realized gains over a period, by account, term and symbol
  schwabtx store        check, rebuild, back up or restore the store

and one that logs in to fill it:

  schwabtx prices       ask Schwab for the daily prices of what your accounts hold and
                        have held, and keep them in the store

Run "schwabtx -h" or "schwabtx <command> -h" for flags. Credentials come from
SCHWAB_APP_KEY and SCHWAB_APP_SECRET, or else from the config.json that
schwabtx setup saves, and the store is SCHWAB_STORE_FILE or -store; see
README.md.
`)
}

func runTransactions(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("schwabtx", flag.ContinueOnError)
	fs.SetOutput(stderr)
	n := fs.Int("n", 100, "how many of the most recent transactions to print")
	lookback := fs.Int("lookback", 365, "how many days back to search")
	window := fs.Int("window", 60, "days per API request, at most 365")
	types := fs.String("types", "", "comma-separated transaction types (default: all)")
	asJSON := fs.Bool("json", false, "print Schwab's raw JSON instead of a table (includes full account numbers)")
	showAccounts := fs.Bool("show-accounts", false, "print full account numbers in the table instead of the last 3 digits")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return unexpectedArgument(fs.Arg(0))
	}
	if *n < 1 || *lookback < 1 || *window < 1 {
		return errors.New("-n, -lookback and -window must be at least 1")
	}
	if *lookback > maxDays {
		return fmt.Errorf("-lookback must be at most %d days", maxDays)
	}
	if *window > maxWindowDays {
		return fmt.Errorf("-window must be at most %d days, the most Schwab serves in one request", maxWindowDays)
	}
	typeList, err := parseTypes(*types)
	if err != nil {
		return err
	}

	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	auth, err := openLogin(cfg, stderr)
	if err != nil {
		return err
	}
	c := newClient(auth)

	accounts, err := c.accountNumbers(ctx)
	if err != nil {
		return fmt.Errorf("listing accounts: %w", err)
	}
	if len(accounts) == 0 {
		return errors.New("Schwab returned no accounts; run `schwabtx login` again and tick the accounts to share")
	}
	numberProblems := make([][]schwab.Problem, len(accounts))
	for i, a := range accounts {
		numberProblems[i] = a.Problems
	}
	if w := problemsWarning("account number", numberProblems); w != "" {
		fmt.Fprintln(stderr, "warning:", w)
	}

	txs, err := fetchRecent(ctx, c, accounts, fetchOptions{
		N:        *n,
		Lookback: time.Duration(*lookback) * 24 * time.Hour,
		Window:   time.Duration(*window) * 24 * time.Hour,
		Types:    typeList,
		Now:      timeNow(),
		Warn:     func(msg string) { fmt.Fprintln(stderr, "warning:", msg) },
	})
	if err != nil {
		return err
	}
	problems := make([][]schwab.Problem, len(txs))
	for i, tx := range txs {
		problems[i] = tx.Problems
	}
	if w := problemsWarning("transaction", problems); w != "" {
		fmt.Fprintln(stderr, "warning:", w+"; the table may not show those fields as Schwab sent them, and -json prints Schwab's own JSON")
	}

	if *asJSON {
		if len(slices.Compact(slices.Sorted(slices.Values(typeList)))) < len(schwab.AllTransactionTypes()) {
			// Nothing in the file says so, and the store would take it for
			// one of every type.
			fmt.Fprintln(stderr, "note: -types: the file holds some types only; after importing it, mark it filtered with "+
				"schwabtx edit F… -completeness filtered, or a valuation would take its days as whole")
		}
		return printJSON(stdout, txs)
	}
	fmt.Fprintf(stderr, "%d transactions from %d accounts (searched the last %d days)\n", len(txs), len(accounts), *lookback)
	return printTable(stdout, txs, *showAccounts)
}

// parseTypes turns the -types flag into a list, defaulting to every type.
func parseTypes(flagValue string) ([]schwab.TransactionType, error) {
	all := schwab.AllTransactionTypes()
	if strings.TrimSpace(flagValue) == "" {
		return all, nil
	}
	var list []schwab.TransactionType
	for t := range strings.SplitSeq(flagValue, ",") {
		t := schwab.TransactionType(strings.ToUpper(strings.TrimSpace(t)))
		if t == "" {
			continue
		}
		if !slices.Contains(all, t) {
			names := make([]string, len(all))
			for i, a := range all {
				names[i] = string(a)
			}
			return nil, fmt.Errorf("unknown transaction type %q in -types; valid types: %s", mask.Text(string(t)), strings.Join(names, ", "))
		}
		list = append(list, t)
	}
	if len(list) == 0 {
		return nil, errors.New("-types has no transaction types in it")
	}
	return list, nil
}
