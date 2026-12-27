package hub

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Backup 单独连接现有数据库，不启动调度器，也不触发启动时的中断恢复。
func Backup(ctx context.Context, dir string) (string, error) {
	source := filepath.Join(dir, "devhub.db")
	if _, err := os.Stat(source); err != nil {
		return "", err
	}
	db, err := sql.Open("sqlite", source)
	if err != nil {
		return "", err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, "PRAGMA busy_timeout=5000"); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, "backups")
	if err = os.MkdirAll(dst, 0700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dst, "devhub-"+time.Now().UTC().Format("20060102T150405Z")+"-*.db")
	if err != nil {
		return "", err
	}
	if _, err = db.ExecContext(ctx, "VACUUM INTO ?", f.Name()); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
