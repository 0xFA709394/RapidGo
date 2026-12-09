package orm

import "strings"

// RedactSQL 将 SQL 单引号和 PostgreSQL dollar-quoted 字符串字面量统一替换为
// [REDACTED]，保留表名、操作和结构，避免密码、Token 等参数进入数据库日志。
func RedactSQL(query string) string {
	var output strings.Builder
	output.Grow(len(query))
	for i := 0; i < len(query); {
		switch query[i] {
		case '\'':
			output.WriteString("[REDACTED]")
			i = skipSingleQuoted(query, i+1)
		case '$':
			end := dollarQuoteEnd(query, i)
			if end > i {
				output.WriteString("[REDACTED]")
				i = end
			} else {
				output.WriteByte(query[i])
				i++
			}
		default:
			output.WriteByte(query[i])
			i++
		}
	}
	return output.String()
}

func skipSingleQuoted(query string, index int) int {
	for index < len(query) {
		switch query[index] {
		case '\\':
			if index+1 < len(query) {
				return skipSingleQuoted(query, index+2)
			}
			return len(query)
		case '\'':
			if index+1 < len(query) && query[index+1] == '\'' {
				return skipSingleQuoted(query, index+2)
			}
			return index + 1
		default:
			index++
		}
	}
	return len(query)
}

func dollarQuoteEnd(query string, start int) int {
	if start >= len(query) || query[start] != '$' {
		return -1
	}
	for end := start + 1; end < len(query); end++ {
		if query[end] != '$' {
			continue
		}
		delimiter := query[start : end+1]
		closing := strings.Index(query[end+1:], delimiter)
		if closing < 0 {
			return len(query)
		}
		return end + 1 + closing + len(delimiter)
	}
	return -1
}
