//go:build !go1.27

package sealeddb

import "database/sql/driver"

// guardRows guards r; before Go 1.27 database/sql reads rows only by Next.
func guardRows(r sqliteRows) driver.Rows { return guardedRows{r} }
