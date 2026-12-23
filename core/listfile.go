package core

import (
	"encoding/binary"
	"errors"
	"os"
	"unicode/utf16"
	"unicode/utf8"
)

// ReadListFile reads UTF-8, UTF-16 (with BOM) and Latin-1.
func ReadListFile(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if fi.Size() > 10<<20 {
		return "", errors.New("The file is larger than 10 MB")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return decodeText(b), nil
}

func decodeText(b []byte) string {
	if len(b) >= 2 && (b[0] == 0xff && b[1] == 0xfe || b[0] == 0xfe && b[1] == 0xff) {
		var o binary.ByteOrder = binary.LittleEndian
		if b[0] == 0xfe {
			o = binary.BigEndian
		}
		var u []uint16
		for i := 2; i+1 < len(b); i += 2 {
			u = append(u, o.Uint16(b[i:]))
		}
		return string(utf16.Decode(u))
	}
	if utf8.Valid(b) {
		return string(b)
	}
	r := make([]rune, len(b))
	for i, c := range b {
		r[i] = rune(c)
	}
	return string(r)
}
