package util

import (
	"encoding/base64"
	"strings"
	"unicode/utf8"
)

// Function to return decoded bytes if a string is Base64 encoded
func StrOrBase64Encoded(str string) string {
	trimmed := strings.TrimSpace(str)
	if trimmed == "" {
		return str
	}
	decoded, err := B64StrToByte(trimmed)
	if err == nil && utf8.Valid(decoded) {
		return string(decoded)
	}
	return str
}

func B64StrToByte(str string) ([]byte, error) {
	cleaned := strings.NewReplacer("\r", "", "\n", "").Replace(strings.TrimSpace(str))
	var lastErr error
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		decoded, err := enc.DecodeString(cleaned)
		if err == nil {
			return decoded, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func ByteToB64Str(b []byte) string {
	return base64.StdEncoding.EncodeToString(b)
}
