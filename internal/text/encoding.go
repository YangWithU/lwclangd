package text

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// Encoding names a supported source encoding. The zero value is treated as
// EncodingAuto by Decode.
type Encoding string

const (
	// EncodingAuto selects the encoding from a BOM or from the byte content.
	EncodingAuto Encoding = "auto"
	// EncodingUTF8 decodes UTF-8, with or without a leading BOM.
	EncodingUTF8 Encoding = "utf-8"
	// EncodingGBK decodes GBK/GB2312 (Code Page 936).
	EncodingGBK Encoding = "gbk"
	// EncodingGB18030 decodes GB18030, a superset of GBK.
	EncodingGB18030 Encoding = "gb18030"
	// EncodingUTF16LE decodes UTF-16 little endian, with or without a BOM.
	EncodingUTF16LE Encoding = "utf-16le"
	// EncodingUTF16BE decodes UTF-16 big endian, with or without a BOM.
	EncodingUTF16BE Encoding = "utf-16be"
)

var (
	// ErrInvalidEncoding reports an unsupported encoding name.
	ErrInvalidEncoding = errors.New("text: invalid encoding name")
	// ErrInvalidBytes reports invalid or truncated input byte sequences.
	ErrInvalidBytes = errors.New("text: invalid byte sequence")
)

// ParseEncoding normalizes an encoding name. The empty string, "auto",
// "utf8", "gb2312", "cp936", "utf16le", "utf16be" and the canonical names are
// accepted, case-insensitively with surrounding spaces ignored. Every other
// value returns an error wrapping ErrInvalidEncoding.
func ParseEncoding(name string) (Encoding, error) {
	norm := strings.ToLower(strings.TrimSpace(name))
	switch norm {
	case "", "auto":
		return EncodingAuto, nil
	case "utf-8", "utf8":
		return EncodingUTF8, nil
	case "gbk", "gb2312", "cp936":
		return EncodingGBK, nil
	case "gb18030":
		return EncodingGB18030, nil
	case "utf-16le", "utf16le", "utf-16-le":
		return EncodingUTF16LE, nil
	case "utf-16be", "utf16be", "utf-16-be":
		return EncodingUTF16BE, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalidEncoding, name)
	}
}

// DecodeResult is the output of Decode. Text is always valid UTF-8 and keeps
// CRLF unchanged. Encoding is the concrete encoding that was used and is never
// EncodingAuto. HasBOM reports whether a leading byte order mark was stripped.
// Replaced counts the invalid or truncated sequences that were replaced with
// U+FFFD in Text.
type DecodeResult struct {
	Text     []byte
	Encoding Encoding
	HasBOM   bool
	Replaced int
}

// DecodeError reports that Decode had to replace invalid or truncated input
// sequences. Decode still returns the best-effort decoded text alongside it.
type DecodeError struct {
	Encoding Encoding
	Replaced int
}

// Error implements error.
func (e *DecodeError) Error() string {
	return fmt.Sprintf("text: %s input contains invalid or truncated byte sequences (%d replaced)", e.Encoding, e.Replaced)
}

// Unwrap reports ErrInvalidBytes.
func (e *DecodeError) Unwrap() error { return ErrInvalidBytes }

// DetectEncoding reports the concrete encoding that Decode would select for
// src with EncodingAuto. It never returns EncodingAuto and never fails.
func DetectEncoding(src []byte) Encoding {
	if hasUTF8BOM(src) {
		return EncodingUTF8
	}
	if hasUTF16LEBOM(src) {
		return EncodingUTF16LE
	}
	if hasUTF16BEBOM(src) {
		return EncodingUTF16BE
	}
	if utf8.Valid(src) {
		return EncodingUTF8
	}
	out, err := decodeGB(src, false)
	if err == nil && out.replaced == 0 {
		return EncodingGBK
	}
	return EncodingGB18030
}

// Decode decodes src to UTF-8 bytes. enc may be EncodingAuto or any supported
// encoding; the empty value means EncodingAuto. A leading BOM matching the
// selected encoding is stripped and reported in DecodeResult.HasBOM. Line endings,
// including CRLF, are never rewritten.
//
// Invalid or truncated sequences are replaced with U+FFFD (best effort), and
// Decode returns the usable result together with a *DecodeError wrapping
// ErrInvalidBytes. An unsupported encoding name returns a zero result and an
// error wrapping ErrInvalidEncoding.
func Decode(src []byte, enc Encoding) (DecodeResult, error) {
	if enc == "" {
		enc = EncodingAuto
	}
	resolved, err := ParseEncoding(string(enc))
	if err != nil {
		return DecodeResult{}, err
	}
	if resolved == EncodingAuto {
		resolved = DetectEncoding(src)
	}

	var (
		out    decodeOutcome
		decErr error
	)
	switch resolved {
	case EncodingUTF8:
		out = decodeUTF8(src)
	case EncodingUTF16LE:
		out = decodeUTF16(src, false)
	case EncodingUTF16BE:
		out = decodeUTF16(src, true)
	case EncodingGBK:
		out, decErr = decodeGB(src, false)
	case EncodingGB18030:
		out, decErr = decodeGB(src, true)
	default:
		return DecodeResult{}, fmt.Errorf("%w: %q", ErrInvalidEncoding, string(resolved))
	}

	res := DecodeResult{
		Text:     out.text,
		Encoding: resolved,
		HasBOM:   out.hasBOM,
		Replaced: out.replaced,
	}
	if decErr != nil {
		return res, fmt.Errorf("%w: decode %s: %v", ErrInvalidBytes, resolved, decErr)
	}
	if out.replaced > 0 {
		return res, &DecodeError{Encoding: resolved, Replaced: out.replaced}
	}
	return res, nil
}

type decodeOutcome struct {
	text     []byte
	hasBOM   bool
	replaced int
}

func hasUTF8BOM(b []byte) bool {
	return len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF
}

func hasUTF16LEBOM(b []byte) bool {
	return len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE
}

func hasUTF16BEBOM(b []byte) bool {
	return len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF
}

func decodeUTF8(src []byte) decodeOutcome {
	body := src
	hasBOM := false
	if hasUTF8BOM(body) {
		body = body[3:]
		hasBOM = true
	}
	if utf8.Valid(body) {
		text := make([]byte, len(body))
		copy(text, body)
		return decodeOutcome{text: text, hasBOM: hasBOM}
	}
	out := make([]byte, 0, len(body)+8)
	replaced := 0
	for i := 0; i < len(body); {
		r, sz := utf8.DecodeRune(body[i:])
		if r == utf8.RuneError && sz == 1 {
			out = utf8.AppendRune(out, utf8.RuneError)
			replaced++
			i++
			continue
		}
		out = append(out, body[i:i+sz]...)
		i += sz
	}
	return decodeOutcome{text: out, hasBOM: hasBOM, replaced: replaced}
}

func decodeUTF16(src []byte, bigEndian bool) decodeOutcome {
	body := src
	hasBOM := false
	if bigEndian && hasUTF16BEBOM(body) {
		body = body[2:]
		hasBOM = true
	}
	if !bigEndian && hasUTF16LEBOM(body) {
		body = body[2:]
		hasBOM = true
	}

	out := make([]byte, 0, len(body))
	replaced := 0
	readUnit := func(b []byte) uint16 {
		if bigEndian {
			return uint16(b[0])<<8 | uint16(b[1])
		}
		return uint16(b[0]) | uint16(b[1])<<8
	}

	i := 0
	for i+1 < len(body) {
		u := readUnit(body[i : i+2])
		i += 2
		if u >= 0xD800 && u <= 0xDBFF {
			if i+1 >= len(body) {
				out = utf8.AppendRune(out, utf8.RuneError)
				replaced++
				continue
			}
			v := readUnit(body[i : i+2])
			if v < 0xDC00 || v > 0xDFFF {
				out = utf8.AppendRune(out, utf8.RuneError)
				replaced++
				continue
			}
			r := 0x10000 + (rune(u-0xD800) << 10) + rune(v-0xDC00)
			out = utf8.AppendRune(out, r)
			i += 2
			continue
		}
		if u >= 0xDC00 && u <= 0xDFFF {
			out = utf8.AppendRune(out, utf8.RuneError)
			replaced++
			continue
		}
		out = utf8.AppendRune(out, rune(u))
	}
	if i < len(body) {
		out = utf8.AppendRune(out, utf8.RuneError)
		replaced++
	}
	return decodeOutcome{text: out, hasBOM: hasBOM, replaced: replaced}
}

func decodeGB(src []byte, gb18030 bool) (decodeOutcome, error) {
	enc := simplifiedchinese.GBK
	if gb18030 {
		enc = simplifiedchinese.GB18030
	}
	out, err := enc.NewDecoder().Bytes(src)
	if err != nil {
		return decodeOutcome{text: out}, err
	}
	replaced := countReplacementRunes(out) - legitReplacementCount(src, gb18030)
	if replaced < 0 {
		replaced = 0
	}
	return decodeOutcome{text: out, replaced: replaced}, nil
}

// legitReplacementCount counts occurrences of the input bytes that encode
// U+FFFD itself. GBK cannot encode U+FFFD; GB18030 encodes it as 84 31 A4 37.
func legitReplacementCount(src []byte, gb18030 bool) int {
	if !gb18030 {
		return 0
	}
	return bytes.Count(src, []byte("\x84\x31\xa4\x37"))
}

func countReplacementRunes(utf8Text []byte) int {
	n := 0
	for len(utf8Text) > 0 {
		r, sz := utf8.DecodeRune(utf8Text)
		if r == utf8.RuneError {
			n++
		}
		utf8Text = utf8Text[sz:]
	}
	return n
}
