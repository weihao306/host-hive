//go:build linux

package website

import (
	"crypto/md5"
	"crypto/rand"
	"errors"
	"strings"
)

// apr1Magic 是 Apache MD5-crypt 的算法标识；Nginx 的 auth_basic 模块内置该算法
// （见 ngx_crypt_apr1），因此不依赖节点上 libcrypt 的支持情况。
const apr1Magic = "$apr1$"

// apr1SaltCharset 是 MD5-crypt 使用的盐值字符集，同时也是结果的编码表（itoa64）。
const apr1SaltCharset = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// apr1SaltLen 是盐值长度；MD5-crypt 只使用前 8 个字符。
const apr1SaltLen = 8

// HashAPR1 用给定盐值计算 Apache MD5-crypt 哈希，返回 htpasswd 文件中冒号后的内容。
// 盐值取前 8 个字符，超出的部分按算法规则忽略；实现与 Nginx ngx_crypt_apr1 一致。
func HashAPR1(password, salt string) string {
	if index := strings.IndexByte(salt, '$'); index >= 0 {
		salt = salt[:index]
	}
	if len(salt) > apr1SaltLen {
		salt = salt[:apr1SaltLen]
	}
	return apr1Magic + salt + "$" + apr1Digest(password, salt)
}

// GenerateAPR1 生成带随机盐值的 Apache MD5-crypt 哈希，用于保存 HTTP 认证账号密码。
func GenerateAPR1(password string) (string, error) {
	raw := make([]byte, apr1SaltLen)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	salt := make([]byte, 0, apr1SaltLen)
	for _, value := range raw {
		salt = append(salt, apr1SaltCharset[int(value)%len(apr1SaltCharset)])
	}
	return HashAPR1(password, string(salt)), nil
}

// ValidAPR1Hash 判断字符串是否形如 $apr1$<盐>$<22 位结果>，用于拒绝无效或外来的哈希值。
func ValidAPR1Hash(hash string) bool {
	if !strings.HasPrefix(hash, apr1Magic) {
		return false
	}
	rest := strings.TrimPrefix(hash, apr1Magic)
	salt, digest, found := strings.Cut(rest, "$")
	if !found || salt == "" || len(salt) > apr1SaltLen || len(digest) != 22 {
		return false
	}
	return strings.IndexFunc(salt+digest, func(r rune) bool {
		return !strings.ContainsRune(apr1SaltCharset, r)
	}) < 0
}

// apr1Digest 是 MD5-crypt 的核心：先混合口令、标识和盐值，再迭代 1000 次，
// 最后按固定置换顺序把 16 字节摘要编码为 22 个字符。
func apr1Digest(password, salt string) string {
	key, saltBytes := []byte(password), []byte(salt)

	// 备用摘要：口令 + 盐值 + 口令，其结果按 16 字节为单位混入主摘要。
	alt := md5.Sum(append(append(append([]byte{}, key...), saltBytes...), key...))

	ctx := md5.New()
	ctx.Write(key)
	ctx.Write([]byte(apr1Magic))
	ctx.Write(saltBytes)
	for remaining := len(key); remaining > 0; remaining -= len(alt) {
		count := len(alt)
		if remaining < count {
			count = remaining
		}
		ctx.Write(alt[:count])
	}
	// 按口令长度的二进制位混入一个 NUL 字节或口令首字节；Nginx 的 ngx_crypt_apr1
	// 与 openssl passwd -apr1、htpasswd -m 使用同一写法，三者产出的哈希可互相校验。
	for i := len(key); i > 0; i >>= 1 {
		if i&1 == 1 {
			ctx.Write([]byte{0})
		} else {
			ctx.Write(key[:1])
		}
	}
	sum := ctx.Sum(nil)

	for i := 0; i < 1000; i++ {
		ctx := md5.New()
		if i&1 == 1 {
			ctx.Write(key)
		} else {
			ctx.Write(sum)
		}
		if i%3 != 0 {
			ctx.Write(saltBytes)
		}
		if i%7 != 0 {
			ctx.Write(key)
		}
		if i&1 == 1 {
			ctx.Write(sum)
		} else {
			ctx.Write(key)
		}
		sum = ctx.Sum(nil)
	}

	var out strings.Builder
	encode := func(a, b, c int) {
		value := uint(sum[a])<<16 | uint(sum[b])<<8 | uint(sum[c])
		for i := 0; i < 4; i++ {
			out.WriteByte(apr1SaltCharset[value&0x3f])
			value >>= 6
		}
	}
	encode(0, 6, 12)
	encode(1, 7, 13)
	encode(2, 8, 14)
	encode(3, 9, 15)
	encode(4, 10, 5)
	value := uint(sum[11])
	for i := 0; i < 2; i++ {
		out.WriteByte(apr1SaltCharset[value&0x3f])
		value >>= 6
	}
	return out.String()
}

// ErrEmptyPassword 表示 HTTP 认证账号没有可用的密码：既没有明文也没有已保存的哈希。
var ErrEmptyPassword = errors.New("website auth password is empty")
