//go:build windows

package tools

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/windows"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

// decodeConsoleOutput converts lines that are not valid UTF-8 from the
// console code page. Git Bash tools print UTF-8, while native Windows
// programs print in the console (OEM) or ANSI code page, so one command's
// output can mix both; valid UTF-8 lines are kept as they are.
func decodeConsoleOutput(s string) string {
	if strings.HasPrefix(s, "\xff\xfe") || strings.HasPrefix(s, "\xfe\xff") {
		if decoded, _, err := decodeFileText([]byte(s), "auto"); err == nil {
			return decoded
		}
	}
	if utf8.ValidString(s) {
		return s
	}
	return decodeWithCodePage(s, consoleCodePage())
}

// consoleCodePage returns the console output code page, or the ANSI code page
// when there is no console or the console already uses UTF-8.
func consoleCodePage() uint32 {
	if cp, err := windows.GetConsoleOutputCP(); err == nil && cp != 0 && cp != 65001 {
		return cp
	}
	return windows.GetACP()
}

func decodeWithCodePage(s string, cp uint32) string {
	enc := codePageEncoding(cp)
	if enc == nil {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for len(s) > 0 {
		line := s
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			line = s[:i+1]
		}
		s = s[len(line):]
		if utf8.ValidString(line) {
			b.WriteString(line)
			continue
		}
		if decoded, err := enc.NewDecoder().String(line); err == nil {
			b.WriteString(decoded)
		} else {
			b.WriteString(line)
		}
	}
	return b.String()
}

func codePageEncoding(cp uint32) encoding.Encoding {
	switch cp {
	case 437:
		return charmap.CodePage437
	case 850:
		return charmap.CodePage850
	case 852:
		return charmap.CodePage852
	case 855:
		return charmap.CodePage855
	case 858:
		return charmap.CodePage858
	case 860:
		return charmap.CodePage860
	case 862:
		return charmap.CodePage862
	case 863:
		return charmap.CodePage863
	case 865:
		return charmap.CodePage865
	case 866:
		return charmap.CodePage866
	case 874:
		return charmap.Windows874
	case 932:
		return japanese.ShiftJIS
	case 936:
		return simplifiedchinese.GBK
	case 949:
		return korean.EUCKR
	case 950:
		return traditionalchinese.Big5
	case 1250:
		return charmap.Windows1250
	case 1251:
		return charmap.Windows1251
	case 1252:
		return charmap.Windows1252
	case 1253:
		return charmap.Windows1253
	case 1254:
		return charmap.Windows1254
	case 1255:
		return charmap.Windows1255
	case 1256:
		return charmap.Windows1256
	case 1257:
		return charmap.Windows1257
	case 1258:
		return charmap.Windows1258
	case 20866:
		return charmap.KOI8R
	case 21866:
		return charmap.KOI8U
	case 28591:
		return charmap.ISO8859_1
	case 28592:
		return charmap.ISO8859_2
	case 28595:
		return charmap.ISO8859_5
	case 28597:
		return charmap.ISO8859_7
	case 28605:
		return charmap.ISO8859_15
	case 54936:
		return simplifiedchinese.GB18030
	}
	return nil
}
