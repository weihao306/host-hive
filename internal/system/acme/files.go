//go:build linux

package acme

import (
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"host-hive/pkg/types"
)

// ParseCertificateFiles 解析证书目录中的证书文件，返回证书详情。
// fullchain.cer 的第一张证书是终端实体证书；目录内的其他 .cer/.key 文件只统计大小。
func ParseCertificateFiles(certDir string) (types.AgentSSLCertStatus, error) {
	status := types.AgentSSLCertStatus{CertDir: certDir}
	fullchain := filepath.Join(certDir, "fullchain.cer")
	data, err := os.ReadFile(fullchain)
	if err != nil {
		return status, fmt.Errorf("读取证书文件失败：%w", err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return status, errors.New("证书文件不是合法的 PEM 格式")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return status, fmt.Errorf("解析证书失败：%w", err)
	}
	notBefore := cert.NotBefore.UTC()
	notAfter := cert.NotAfter.UTC()
	status.Found = true
	status.NotBefore = &notBefore
	status.NotAfter = &notAfter
	status.Serial = formatCertHex(cert.SerialNumber.Bytes())
	status.Issuer = cert.Issuer.CommonName
	if len(cert.Issuer.Organization) > 0 {
		status.Issuer = strings.Join(cert.Issuer.Organization, ", ") + " · " + cert.Issuer.CommonName
	}
	sum := sha256.Sum256(cert.Raw)
	status.Fingerprint = formatCertHex(sum[:])
	status.PublicKeyAlgo = certPublicKeyAlgo(cert)
	status.KeyType = types.SSLKeyTypeECC
	if _, ok := cert.PublicKey.(*rsa.PublicKey); ok {
		status.KeyType = types.SSLKeyTypeRSA
	}
	// 证书的第一个 SAN 是主域名；泛域名证书目录名经过 acme.sh 转义（* → _），
	// 因此以证书内容为准，不从目录名推导。
	if len(cert.DNSNames) > 1 {
		status.AltDomains = cert.DNSNames[1:]
	}
	status.Files = []types.SSLCertFile{
		{Name: "fullchain.cer", Path: fullchain, Size: int64(len(data))},
	}
	if entries, err := os.ReadDir(certDir); err == nil {
		for _, entry := range entries {
			name := entry.Name()
			// 只登记证书与密钥文件（.cer/.key），conf、csr 等辅助文件不进入列表；
			// fullchain.cer 已在上方单独登记，跳过避免重复。
			if entry.IsDir() || name == "fullchain.cer" ||
				(!strings.HasSuffix(name, ".key") && !strings.HasSuffix(name, ".cer")) {
				continue
			}
			if info, err := entry.Info(); err == nil {
				status.Files = append(status.Files, types.SSLCertFile{Name: name, Path: filepath.Join(certDir, name), Size: info.Size()})
			}
		}
		sort.Slice(status.Files, func(i, j int) bool { return status.Files[i].Name < status.Files[j].Name })
	}
	return status, nil
}

// certPublicKeyAlgo 返回证书的公钥算法描述，例如「ECDSA P-256 · ecdsa-with-SHA384」。
func certPublicKeyAlgo(cert *x509.Certificate) string {
	switch pub := cert.PublicKey.(type) {
	case *ecdsa.PublicKey:
		return "ECDSA " + pub.Curve.Params().Name + " · " + cert.SignatureAlgorithm.String()
	case *rsa.PublicKey:
		return fmt.Sprintf("RSA %d · %s", pub.N.BitLen(), cert.SignatureAlgorithm)
	default:
		return cert.PublicKeyAlgorithm.String()
	}
}

// formatCertHex 把字节序列格式化为冒号分隔的大写十六进制（每字节一组）。
func formatCertHex(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	hexed := make([]string, 0, len(data))
	for _, value := range data {
		hexed = append(hexed, strings.ToUpper(hex.EncodeToString([]byte{value})))
	}
	return strings.Join(hexed, ":")
}
