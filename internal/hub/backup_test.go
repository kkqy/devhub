package hub

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestBackupDoesNotRecoverRunningJobs(t *testing.T) {
	dir := t.TempDir()
	h := testPool(t, &demoEngine{}, filepath.Join(dir, "devhub.db"))
	e := Environment{ID: "env-a", Phase: "creating"}
	if err := h.save(e); err != nil {
		t.Fatal(err)
	}
	name, err := Backup(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(name)
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatalf("备份文件权限异常 %v %v", info, err)
	}
	active, err := h.get(e.ID)
	if err != nil || active.Phase != e.Phase {
		t.Fatalf("在线备份影响原任务 %v %v", active, err)
	}
	e.Phase = "active"
	if err = h.save(e); err != nil {
		t.Fatal(err)
	}
	copyDB, err := sql.Open("sqlite", name)
	if err != nil {
		t.Fatal(err)
	}
	defer copyDB.Close()
	var phase, check string
	if err = copyDB.QueryRow("PRAGMA integrity_check").Scan(&check); err != nil || check != "ok" {
		t.Fatalf("备份校验未通过 %s %v", check, err)
	}
	if err = copyDB.QueryRow("SELECT json_extract(body,'$.phase') FROM environments WHERE id=?", e.ID).Scan(&phase); err != nil || phase != "creating" {
		t.Fatalf("备份应保留导出时的记录 %s %v", phase, err)
	}
}
