package nginx

import (
	"path/filepath"
	"regexp"
)

var (
	nginxConfPathPattern     = regexp.MustCompile(`--conf-path=(\S+)`)
	nginxPrefixPattern       = regexp.MustCompile(`--prefix=(\S+)`)
	nginxHTTPLogPathPattern  = regexp.MustCompile(`--http-log-path=(\S+)`)
	nginxErrorLogPathPattern = regexp.MustCompile(`--error-log-path=(\S+)`)
)

func LogDir(output string) string {
	for _, pattern := range []*regexp.Regexp{nginxHTTPLogPathPattern, nginxErrorLogPathPattern} {
		if match := pattern.FindStringSubmatch(output); len(match) == 2 && filepath.IsAbs(match[1]) {
			return filepath.Dir(match[1])
		}
	}
	if match := nginxPrefixPattern.FindStringSubmatch(output); len(match) == 2 && filepath.IsAbs(match[1]) {
		return filepath.Join(match[1], "logs")
	}
	return ""
}

func BuildConfig(output string) (confPath, prefix string) {
	if match := nginxConfPathPattern.FindStringSubmatch(output); len(match) == 2 {
		confPath = match[1]
	}
	if match := nginxPrefixPattern.FindStringSubmatch(output); len(match) == 2 {
		prefix = match[1]
	}
	return confPath, prefix
}
