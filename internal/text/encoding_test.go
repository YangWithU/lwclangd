package text

import (
	"errors"
	"testing"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func encodeUTF16(t *testing.T, s string, bigEndian, bom bool) []byte {
	t.Helper()
	units := utf16.Encode([]rune(s))
	out := make([]byte, 0, 2*len(units)+2)
	if bom {
		if bigEndian {
			out = append(out, 0xFE, 0xFF)
		} else {
			out = append(out, 0xFF, 0xFE)
		}
	}
	for _, u := range units {
		if bigEndian {
			out = append(out, byte(u>>8), byte(u))
			continue
		}
		out = append(out, byte(u), byte(u>>8))
	}
	return out
}

func encodeGB18030(t *testing.T, s string) []byte {
	t.Helper()
	b, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatalf("encode GB18030 %q: %v", s, err)
	}
	return b
}

func TestDecode(t *testing.T) {
	utf8BOM := []byte{0xEF, 0xBB, 0xBF}
	withUTF8BOM := func(body []byte) []byte {
		out := make([]byte, 0, len(utf8BOM)+len(body))
		out = append(out, utf8BOM...)
		return append(out, body...)
	}
	gbkZhongWen := []byte{0xD6, 0xD0, 0xCE, 0xC4}
	gb18030Emoji := encodeGB18030(t, "\U0001F600")
	gb18030Replacement := []byte{0x84, 0x31, 0xA4, 0x37}

	cases := []struct {
		name         string
		src          []byte
		enc          Encoding
		wantText     string
		wantEnc      Encoding
		wantBOM      bool
		wantReplaced int
		wantErr      bool
	}{
		{
			name:     "empty auto",
			src:      nil,
			enc:      EncodingAuto,
			wantText: "",
			wantEnc:  EncodingUTF8,
		},
		{
			name:     "ascii with crlf",
			src:      []byte("int x;\r\n"),
			enc:      EncodingAuto,
			wantText: "int x;\r\n",
			wantEnc:  EncodingUTF8,
		},
		{
			name:     "utf8 bom auto",
			src:      withUTF8BOM([]byte("int x;")),
			enc:      EncodingAuto,
			wantText: "int x;",
			wantEnc:  EncodingUTF8,
			wantBOM:  true,
		},
		{
			name:     "utf8 bom only",
			src:      append([]byte{}, utf8BOM...),
			enc:      EncodingAuto,
			wantText: "",
			wantEnc:  EncodingUTF8,
			wantBOM:  true,
		},
		{
			name:     "utf8 multibyte explicit",
			src:      []byte("\u00e9\u4e2d\U0001F600"),
			enc:      EncodingUTF8,
			wantText: "\u00e9\u4e2d\U0001F600",
			wantEnc:  EncodingUTF8,
		},
		{
			name:     "mixed line endings preserved",
			src:      []byte("a\r\nb\nc\rd"),
			enc:      EncodingAuto,
			wantText: "a\r\nb\nc\rd",
			wantEnc:  EncodingUTF8,
		},
		{
			name:         "utf8 invalid byte explicit",
			src:          []byte{'a', 0xFF, 'b'},
			enc:          EncodingUTF8,
			wantText:     "a\uFFFDb",
			wantEnc:      EncodingUTF8,
			wantReplaced: 1,
			wantErr:      true,
		},
		{
			name:         "utf8 truncated explicit",
			src:          []byte{0xE4, 0xB8},
			enc:          EncodingUTF8,
			wantText:     "\uFFFD\uFFFD",
			wantEnc:      EncodingUTF8,
			wantReplaced: 2,
			wantErr:      true,
		},
		{
			name:         "utf8 bom with invalid body auto",
			src:          withUTF8BOM([]byte{0xFF}),
			enc:          EncodingAuto,
			wantText:     "\uFFFD",
			wantEnc:      EncodingUTF8,
			wantBOM:      true,
			wantReplaced: 1,
			wantErr:      true,
		},
		{
			name:         "auto invalid bytes fall back to gb18030",
			src:          []byte{'a', 0xFF, 'b'},
			enc:          EncodingAuto,
			wantText:     "a\uFFFDb",
			wantEnc:      EncodingGB18030,
			wantReplaced: 1,
			wantErr:      true,
		},
		{
			name:     "gbk auto",
			src:      gbkZhongWen,
			enc:      EncodingAuto,
			wantText: "\u4e2d\u6587",
			wantEnc:  EncodingGBK,
		},
		{
			name:     "gbk explicit",
			src:      gbkZhongWen,
			enc:      EncodingGBK,
			wantText: "\u4e2d\u6587",
			wantEnc:  EncodingGBK,
		},
		{
			name:     "gbk euro auto",
			src:      []byte{0x80},
			enc:      EncodingAuto,
			wantText: "\u20AC",
			wantEnc:  EncodingGBK,
		},
		{
			name:     "gb18030 four byte auto",
			src:      gb18030Emoji,
			enc:      EncodingAuto,
			wantText: "\U0001F600",
			wantEnc:  EncodingGB18030,
		},
		{
			name:     "gb18030 literal replacement auto",
			src:      gb18030Replacement,
			enc:      EncodingAuto,
			wantText: "\uFFFD",
			wantEnc:  EncodingGB18030,
		},
		{
			name:         "gb18030 literal replacement plus invalid",
			src:          append(append([]byte{}, gb18030Replacement...), 0xFF),
			enc:          EncodingGB18030,
			wantText:     "\uFFFD\uFFFD",
			wantEnc:      EncodingGB18030,
			wantReplaced: 1,
			wantErr:      true,
		},
		{
			name:         "gbk invalid explicit",
			src:          []byte{0xFF},
			enc:          EncodingGBK,
			wantText:     "\uFFFD",
			wantEnc:      EncodingGBK,
			wantReplaced: 1,
			wantErr:      true,
		},
		{
			name:         "gbk truncated explicit",
			src:          []byte{0xD6},
			enc:          EncodingGBK,
			wantText:     "\uFFFD",
			wantEnc:      EncodingGBK,
			wantReplaced: 1,
			wantErr:      true,
		},
		{
			name:         "gb18030 invalid explicit",
			src:          []byte{0xFF, 0xFF},
			enc:          EncodingGB18030,
			wantText:     "\uFFFD\uFFFD",
			wantEnc:      EncodingGB18030,
			wantReplaced: 2,
			wantErr:      true,
		},
		{
			name:     "utf16le bom auto",
			src:      encodeUTF16(t, "hi", false, true),
			enc:      EncodingAuto,
			wantText: "hi",
			wantEnc:  EncodingUTF16LE,
			wantBOM:  true,
		},
		{
			name:     "utf16le bom non bmp crlf auto",
			src:      encodeUTF16(t, "A\r\n\u4e2d\U0001F600", false, true),
			enc:      EncodingAuto,
			wantText: "A\r\n\u4e2d\U0001F600",
			wantEnc:  EncodingUTF16LE,
			wantBOM:  true,
		},
		{
			name:     "utf16be bom auto",
			src:      encodeUTF16(t, "hi", true, true),
			enc:      EncodingAuto,
			wantText: "hi",
			wantEnc:  EncodingUTF16BE,
			wantBOM:  true,
		},
		{
			name:     "utf16be bom non bmp auto",
			src:      encodeUTF16(t, "\U0001F600", true, true),
			enc:      EncodingAuto,
			wantText: "\U0001F600",
			wantEnc:  EncodingUTF16BE,
			wantBOM:  true,
		},
		{
			name:     "utf16le explicit no bom",
			src:      encodeUTF16(t, "hi", false, false),
			enc:      EncodingUTF16LE,
			wantText: "hi",
			wantEnc:  EncodingUTF16LE,
		},
		{
			name:     "utf16be explicit no bom",
			src:      encodeUTF16(t, "hi", true, false),
			enc:      EncodingUTF16BE,
			wantText: "hi",
			wantEnc:  EncodingUTF16BE,
		},
		{
			name:         "utf16le unpaired high surrogate",
			src:          []byte{0xFF, 0xFE, 0x00, 0xD8, 0x61, 0x00},
			enc:          EncodingAuto,
			wantText:     "\uFFFDa",
			wantEnc:      EncodingUTF16LE,
			wantBOM:      true,
			wantReplaced: 1,
			wantErr:      true,
		},
		{
			name:         "utf16le unpaired low surrogate",
			src:          []byte{0xFF, 0xFE, 0x00, 0xDC, 0x61, 0x00},
			enc:          EncodingAuto,
			wantText:     "\uFFFDa",
			wantEnc:      EncodingUTF16LE,
			wantBOM:      true,
			wantReplaced: 1,
			wantErr:      true,
		},
		{
			name:         "utf16be unpaired low surrogate",
			src:          []byte{0xFE, 0xFF, 0xDC, 0x00, 0x00, 0x61},
			enc:          EncodingAuto,
			wantText:     "\uFFFDa",
			wantEnc:      EncodingUTF16BE,
			wantBOM:      true,
			wantReplaced: 1,
			wantErr:      true,
		},
		{
			name:         "utf16le truncated odd byte",
			src:          append(encodeUTF16(t, "a", false, true), 0x41),
			enc:          EncodingAuto,
			wantText:     "a\uFFFD",
			wantEnc:      EncodingUTF16LE,
			wantBOM:      true,
			wantReplaced: 1,
			wantErr:      true,
		},
		{
			name:         "utf16le odd input explicit",
			src:          []byte{0x61},
			enc:          EncodingUTF16LE,
			wantText:     "\uFFFD",
			wantEnc:      EncodingUTF16LE,
			wantReplaced: 1,
			wantErr:      true,
		},
		{
			name:     "utf16le bom only",
			src:      []byte{0xFF, 0xFE},
			enc:      EncodingAuto,
			wantText: "",
			wantEnc:  EncodingUTF16LE,
			wantBOM:  true,
		},
		{
			name:     "utf16be bom only",
			src:      []byte{0xFE, 0xFF},
			enc:      EncodingAuto,
			wantText: "",
			wantEnc:  EncodingUTF16BE,
			wantBOM:  true,
		},
		{
			name:     "explicit gbk overrides utf8 detection",
			src:      []byte("abc"),
			enc:      EncodingGBK,
			wantText: "abc",
			wantEnc:  EncodingGBK,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Decode(tc.src, tc.enc)
			if tc.wantErr && err == nil {
				t.Fatalf("Decode(%q, %s) = nil error, want error", tc.src, tc.enc)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("Decode(%q, %s) error = %v", tc.src, tc.enc, err)
			}
			if tc.wantErr && !errors.Is(err, ErrInvalidBytes) {
				t.Fatalf("Decode error = %v, want ErrInvalidBytes", err)
			}
			if string(got.Text) != tc.wantText {
				t.Errorf("Text = %q, want %q", got.Text, tc.wantText)
			}
			if !utf8.Valid(got.Text) {
				t.Errorf("Text %q is not valid UTF-8", got.Text)
			}
			if got.Encoding != tc.wantEnc {
				t.Errorf("Encoding = %q, want %q", got.Encoding, tc.wantEnc)
			}
			if got.HasBOM != tc.wantBOM {
				t.Errorf("HasBOM = %v, want %v", got.HasBOM, tc.wantBOM)
			}
			if got.Replaced != tc.wantReplaced {
				t.Errorf("Replaced = %d, want %d", got.Replaced, tc.wantReplaced)
			}
			if tc.wantErr {
				var de *DecodeError
				if !errors.As(err, &de) {
					t.Fatalf("error %v is not *DecodeError", err)
				}
				if de.Encoding != tc.wantEnc || de.Replaced != tc.wantReplaced {
					t.Errorf("DecodeError = %+v, want Encoding=%q Replaced=%d", de, tc.wantEnc, tc.wantReplaced)
				}
				if de.Error() == "" {
					t.Error("DecodeError has empty message")
				}
			}
		})
	}
}

func TestDecodeGB18030Fixture(t *testing.T) {
	got := encodeGB18030(t, "\U0001F600")
	if len(got) != 4 {
		t.Fatalf("GB18030 emoji fixture has %d bytes (% x), want 4", len(got), got)
	}
}

func TestDecodeUnknownEncoding(t *testing.T) {
	got, err := Decode([]byte("abc"), Encoding("latin-1"))
	if err == nil {
		t.Fatal("Decode with unknown encoding returned nil error")
	}
	if !errors.Is(err, ErrInvalidEncoding) {
		t.Fatalf("error = %v, want ErrInvalidEncoding", err)
	}
	if got.Text != nil || got.Encoding != "" || got.HasBOM || got.Replaced != 0 {
		t.Fatalf("result = %+v, want zero result", got)
	}
}

func TestParseEncoding(t *testing.T) {
	cases := []struct {
		in      string
		want    Encoding
		wantErr bool
	}{
		{in: "", want: EncodingAuto},
		{in: "auto", want: EncodingAuto},
		{in: "AUTO", want: EncodingAuto},
		{in: "  utf-8  ", want: EncodingUTF8},
		{in: "utf8", want: EncodingUTF8},
		{in: "UTF-8", want: EncodingUTF8},
		{in: "gbk", want: EncodingGBK},
		{in: "gb2312", want: EncodingGBK},
		{in: "cp936", want: EncodingGBK},
		{in: "GB18030", want: EncodingGB18030},
		{in: "utf-16le", want: EncodingUTF16LE},
		{in: "utf16le", want: EncodingUTF16LE},
		{in: "utf-16-le", want: EncodingUTF16LE},
		{in: "utf-16be", want: EncodingUTF16BE},
		{in: "utf16be", want: EncodingUTF16BE},
		{in: "utf-16-be", want: EncodingUTF16BE},
		{in: "latin1", wantErr: true},
		{in: "utf-16", wantErr: true},
		{in: "utf-32", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got, err := ParseEncoding(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseEncoding(%q) = %q, want error", tc.in, got)
				}
				if !errors.Is(err, ErrInvalidEncoding) {
					t.Fatalf("error = %v, want ErrInvalidEncoding", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseEncoding(%q) error = %v", tc.in, err)
			}
			if got != tc.want {
				t.Errorf("ParseEncoding(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestDetectEncoding(t *testing.T) {
	utf8BOM := []byte{0xEF, 0xBB, 0xBF}
	gb18030Emoji := encodeGB18030(t, "\U0001F600")
	cases := []struct {
		name string
		src  []byte
		want Encoding
	}{
		{name: "empty", src: nil, want: EncodingUTF8},
		{name: "ascii", src: []byte("abc"), want: EncodingUTF8},
		{name: "utf8 multibyte", src: []byte("\u4e2d\U0001F600"), want: EncodingUTF8},
		{name: "utf8 bom", src: append(append([]byte{}, utf8BOM...), 'a'), want: EncodingUTF8},
		{name: "utf8 bom invalid body", src: append(append([]byte{}, utf8BOM...), 0xFF), want: EncodingUTF8},
		{name: "utf16le bom", src: []byte{0xFF, 0xFE, 'a', 0}, want: EncodingUTF16LE},
		{name: "utf16le bom only", src: []byte{0xFF, 0xFE}, want: EncodingUTF16LE},
		{name: "utf16be bom", src: []byte{0xFE, 0xFF, 0, 'a'}, want: EncodingUTF16BE},
		{name: "gbk", src: []byte{0xD6, 0xD0}, want: EncodingGBK},
		{name: "gbk euro", src: []byte{0x80}, want: EncodingGBK},
		{name: "gb18030 four byte", src: gb18030Emoji, want: EncodingGB18030},
		{name: "gb18030 literal replacement", src: []byte{0x84, 0x31, 0xA4, 0x37}, want: EncodingGB18030},
		{name: "invalid bytes", src: []byte{0xFF, 0xFF}, want: EncodingGB18030},
		{name: "truncated gbk lead", src: []byte{0xD6}, want: EncodingGB18030},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DetectEncoding(tc.src); got != tc.want {
				t.Errorf("DetectEncoding(% x) = %q, want %q", tc.src, got, tc.want)
			}
		})
	}
}

func TestDecodeDoesNotAliasSource(t *testing.T) {
	src := []byte("abc")
	got, err := Decode(src, EncodingUTF8)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	src[0] = 'z'
	if string(got.Text) != "abc" {
		t.Fatalf("result aliases source: Text = %q, want %q", got.Text, "abc")
	}
}
