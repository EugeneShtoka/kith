//go:build go1.27

package sealeddb

import "database/sql/driver"

// guardRows guards r, keeping its driver.RowsColumnScanner: with it database/sql
// reads rows by NextRow and ScanColumn, and never Next.
func guardRows(r sqliteRows) driver.Rows {
	if s, ok := r.(driver.RowsColumnScanner); ok {
		return guardedScanRows{guardedRows{r}, s}
	}
	return guardedRows{r}
}

type guardedScanRows struct {
	guardedRows
	scan driver.RowsColumnScanner
}

func (r guardedScanRows) NextRow() (err error) {
	defer guard(&err, errOutOfMemory)
	return r.scan.NextRow()
}

func (r guardedScanRows) ScanColumn(ctx driver.ScanContext, index int, dest any) (err error) {
	defer guard(&err, errOutOfMemory)
	return r.scan.ScanColumn(ctx, index, dest)
}
