// Package diagnostics formats internal failures without copying request data into logs.
package diagnostics

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"

	"modernc.org/sqlite"
)

func Error(err error) slog.Attr {
	if db, ok := errors.AsType[*sqlite.Error](err); ok {
		return slog.Group("error", "type", "sqlite", "code", db.Code(), "reason", sqlite.ErrorCodeString[db.Code()&0xff])
	}
	reason := "internal_error"
	switch {
	case errors.Is(err, context.Canceled):
		reason = "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		reason = "timeout"
	case errors.Is(err, sql.ErrConnDone), err.Error() == "sql: database is closed":
		reason = "database_closed"
	case errors.Is(err, fs.ErrPermission):
		reason = "permission_denied"
	case errors.Is(err, fs.ErrNotExist):
		reason = "file_not_found"
	}
	return slog.Group("error", "type", fmt.Sprintf("%T", err), "reason", reason)
}
