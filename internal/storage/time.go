package storage

import (
	"database/sql/driver"
	"fmt"
	"time"
)

// Timestamp 以 RFC3339 文本保存时间。SQLite 没有原生时间类型，使用统一文本
// 既便于阅读，也能兼容 Host Hive 早期数据库中的时间格式。
type Timestamp struct {
	time.Time
}

var timestampLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05-07:00",
	"2006-01-02 15:04:05",
}

// Scan 实现 sql.Scanner，兼容字符串、字节和 time.Time 三种驱动返回值。
func (t *Timestamp) Scan(value any) error {
	switch v := value.(type) {
	case nil:
		t.Time = time.Time{}
		return nil
	case time.Time:
		t.Time = v
		return nil
	case string:
		return t.parse(v)
	case []byte:
		return t.parse(string(v))
	default:
		return fmt.Errorf("storage: cannot scan %T into Timestamp", value)
	}
}

// Value 实现 driver.Valuer，始终以 UTC 写入。
func (t Timestamp) Value() (driver.Value, error) {
	return t.UTC().Format(time.RFC3339Nano), nil
}

func (t *Timestamp) parse(value string) error {
	for _, layout := range timestampLayouts {
		if parsed, err := time.Parse(layout, value); err == nil {
			t.Time = parsed
			return nil
		}
	}
	return fmt.Errorf("storage: cannot parse timestamp %q", value)
}
