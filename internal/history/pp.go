package history

import "errors"

// The files of -format pp (docs/store.md "Exports").
const (
	ppAccountFile       = "pp-account-transactions.csv"
	ppPortfolioFile     = "pp-portfolio-transactions.csv"
	ppAccountTemplate   = "pp-account-transactions.json"
	ppPortfolioTemplate = "pp-portfolio-transactions.json"
	ppSetupFile         = "pp-setup.txt"
)

// ppFiles makes the files of -format pp of what was read.
func ppFiles(p *portable, o ExportOptions) (portableOut, error) {
	return portableOut{}, errors.New("-format pp is not written yet")
}
