package mysqldump

import (
	"bytes"
)

var unescapeMap = map[byte]byte{
	'0':  0,
	'n':  '\n',
	'r':  '\r',
	'\\': '\\',
	'\'': '\'',
	'"':  '"',
	'Z':  '\032',
}

func appendEscaped(dst, value []byte) []byte {
	start := 0
	for i, c := range value {
		switch c {
		case 0:
			c = '0'
		case '\n':
			c = 'n'
		case '\r':
			c = 'r'
		case '\032':
			c = 'Z'
		case '\\', '\'', '"':
			// Prefix the original byte with a backslash.
		default:
			continue
		}
		dst = append(dst, value[start:i]...)
		dst = append(dst, '\\', c)
		start = i + 1
	}
	return append(dst, value[start:]...)
}

func unescape(str string) string {
	var buf bytes.Buffer
	for i := 0; i < len(str); i++ {
		if str[i] == '\\' && i+1 < len(str) {
			if unescaped, ok := unescapeMap[str[i+1]]; ok {
				buf.WriteByte(unescaped)
				i++
				continue
			}
		}
		buf.WriteByte(str[i])
	}
	return buf.String()
}
