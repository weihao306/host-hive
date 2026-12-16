// 本文件生成文件操作使用的随机标识。
package files

import (
	"crypto/rand"
	"encoding/hex"
)

func newFileID() (string, error) {
	data := make([]byte, 16)
	if _, err := rand.Read(data); err != nil {
		return "", err
	}
	return hex.EncodeToString(data), nil
}
