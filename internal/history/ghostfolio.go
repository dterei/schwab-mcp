package history

import "errors"

// The files of -format ghostfolio (docs/store.md "Exports").
const (
	ghostfolioFile        = "ghostfolio.json"
	ghostfolioSkippedFile = "ghostfolio-skipped.txt"
)

// ghostfolioFiles makes the files of -format ghostfolio of what was read.
func ghostfolioFiles(p *portable, o ExportOptions) (portableOut, error) {
	return portableOut{}, errors.New("-format ghostfolio is not written yet")
}
