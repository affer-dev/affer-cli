//go:build windows

package tools

import "testing"

func TestDecodeConsolePreservesUTF8AndConvertsLegacyLines(t *testing.T) {
	for _, cp := range []uint32{437, 1252, 936} {
		text := "café\n"
		if cp == 936 {
			text = "中文\n"
		}
		encoded, err := codePageEncoding(cp).NewEncoder().String(text)
		if err != nil {
			t.Fatal(err)
		}
		if got := decodeWithCodePage("界 UTF-8\n"+encoded, cp); got != "界 UTF-8\n"+text {
			t.Errorf("code page %d corrupted mixed output: %q", cp, got)
		}
	}
	for _, raw := range []string{"\xff\xfeA\x00\r\x00\n\x00", "\xfe\xff\x00A\x00\r\x00\n"} {
		if got := decodeConsoleOutput(raw); got != "A\r\n" {
			t.Errorf("BOM-marked UTF-16 was not decoded: %q", got)
		}
	}
}
