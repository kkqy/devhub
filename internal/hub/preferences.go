package hub

import (
	"context"
	"database/sql"
	"encoding/json"
)

// 后台只覆盖改过的同名配置。null 表示管理员已移除该项，重启时不再从环境变量恢复。
func overrides[T any](db *sql.DB, kind string) (map[string]*T, error) {
	rows, err := db.Query("SELECT name,body FROM preferences WHERE kind=?", kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]*T{}
	for rows.Next() {
		var name string
		var body []byte
		if err := rows.Scan(&name, &body); err != nil {
			return nil, err
		}
		var item *T
		if err := json.Unmarshal(body, &item); err != nil {
			return nil, err
		}
		result[name] = item
	}
	return result, rows.Err()
}

func (h *Hub) savePreference(ctx context.Context, kind, name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = h.db.ExecContext(ctx, "INSERT OR REPLACE INTO preferences(kind,name,body) VALUES(?,?,?)", kind, name, string(data))
	return err
}
