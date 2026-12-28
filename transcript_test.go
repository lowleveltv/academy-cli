package main

import (
	"math/rand/v2"
	"regexp"
	"testing"
	"unsafe"
)

// refTerminalEscapes is the original regular expression that cleanTerminal
// replaced; tests verify exact byte-for-byte equivalence against it.
var refTerminalEscapes = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]|\r`)

var criticalBytes = []byte{
	0x00, 0x07, '\r', '\n', 0x1b,
	' ', '/', '0', '?', '@', 'Z', '[', '\\', ']', '^', '_', 'a', '~',
	0x7f, 0x80, 0xc2, 0xff,
}

func TestCleanTerminalEdgeCases(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "plain_ascii", in: "hello world\nline 2\n", want: "hello world\nline 2\n"},
		{name: "cr_only_single", in: "\r", want: ""},
		{name: "cr_only_multi", in: "\r\r\r", want: ""},
		{name: "crlf", in: "line1\r\nline2\r\nline3\r", want: "line1\nline2\nline3"},
		{name: "csi_empty_params", in: "\x1b[m", want: ""},
		{name: "csi_sgr", in: "\x1b[0;1;31mhello\x1b[0m", want: "hello"},
		{name: "csi_all_ranges_boundaries", in: "a\x1b[0? /@b\x1b[0123456789:;<=>? !\"#$%&'()*+,-./~c", want: "abc"},
		{name: "csi_intermediates_only", in: "x\x1b[ /my", want: "xy"},
		{name: "csi_private_mode", in: "\x1b[?25hprompt\x1b[?25l", want: "prompt"},
		{name: "csi_incomplete_bare", in: "\x1b[", want: "\x1b["},
		{name: "csi_incomplete_digits", in: "\x1b[123", want: "\x1b[123"},
		{name: "csi_incomplete_before_valid", in: "\x1b[0\x1b[1m", want: "\x1b[0"},
		{name: "csi_param_after_intermediate", in: "\x1b[ 0m", want: "\x1b[ 0m"},
		{name: "csi_final_out_of_range_high", in: "\x1b[0\x7f", want: "\x1b[0\x7f"},
		{name: "csi_intermediate_out_of_range_low", in: "\x1b[0\x1f", want: "\x1b[0\x1f"},
		{name: "csi_incomplete_with_cr", in: "\x1b[123\r\n", want: "\x1b[123\n"},
		{name: "osc_bel_empty", in: "\x1b]\x07", want: ""},
		{name: "osc_bel", in: "\x1b]0;window title\x07hello", want: "hello"},
		{name: "osc_bel_hyperlinks", in: "pre\x1b]8;;https://example.com\x07link\x1b]8;;\x07post", want: "prelinkpost"},
		{name: "osc_st_empty", in: "\x1b]\x1b\\", want: ""},
		{name: "osc_st", in: "\x1b]0;title\x1b\\hello", want: "hello"},
		{name: "osc_st_clipboard", in: "a\x1b]52;c;dGVzdA==\x1b\\b", want: "ab"},
		{name: "osc_unterminated_bare", in: "\x1b]", want: ""},
		{name: "osc_unterminated_text", in: "\x1b]hello", want: "hello"},
		{name: "osc_unterminated_before_csi", in: "\x1b]hello\x1b[31mred\x1b[0m", want: "hellored"},
		{name: "osc_unterminated_trailing_esc", in: "\x1b]hello\x1b", want: "hello\x1b"},
		{name: "osc_unterminated_double_esc_st", in: "\x1b]foo\x1b\x1b\\bar", want: "foo\x1bbar"},
		{name: "osc_unterminated_before_esc2", in: "\x1b]foo\x1bXbar", want: "foobar"},
		{name: "osc_unterminated_before_unmatched_esc", in: "\x1b]foo\x1b!bar", want: "foo\x1b!bar"},
		{name: "osc_containing_cr_bel", in: "\x1b]title\rwith\rcr\x07ok", want: "ok"},
		{name: "osc_containing_cr_st", in: "\x1b]title\rwith\rcr\x1b\\ok", want: "ok"},
		{name: "osc_unterminated_containing_cr", in: "\x1b]unterminated\rwith\rcr", want: "unterminatedwithcr"},
		{name: "osc_and_surrounding_crlf", in: "before\r\n\x1b]title\r\x07after\r\n", want: "before\nafter\n"},
		{name: "esc2_below_at", in: "\x1b?", want: "\x1b?"},
		{name: "esc2_at", in: "a\x1b@b", want: "ab"},
		{name: "esc2_M", in: "a\x1bMb", want: "ab"},
		{name: "esc2_Z", in: "a\x1bZb", want: "ab"},
		{name: "esc2_gap_lbracket", in: "a\x1b[\nb", want: "a\x1b[\nb"},
		{name: "esc2_backslash", in: "a\x1b\\b", want: "ab"},
		{name: "esc2_rbracket", in: "a\x1b]b", want: "ab"},
		{name: "esc2_caret", in: "a\x1b^b", want: "ab"},
		{name: "esc2_underscore", in: "a\x1b_b", want: "ab"},
		{name: "esc2_above_underscore", in: "a\x1b`b", want: "a\x1b`b"},
		{name: "trailing_esc_only", in: "\x1b", want: "\x1b"},
		{name: "trailing_esc_after_plain", in: "hello\x1b", want: "hello\x1b"},
		{name: "trailing_esc_after_crlf", in: "hello\r\n\x1b", want: "hello\n\x1b"},
		{name: "trailing_esc_after_csi", in: "\x1b[31mred\x1b", want: "red\x1b"},
		{name: "nul_plain", in: "a\x00b", want: "a\x00b"},
		{name: "nul_with_csi_and_cr", in: "\x00\x1b[31m\x00\r\x00", want: "\x00\x00\x00"},
		{name: "nul_inside_osc", in: "\x1b]a\x00b\x07c", want: "c"},
		{name: "nul_breaks_csi", in: "\x1b[\x00m", want: "\x1b[\x00m"},
		{name: "valid_utf8_plain", in: "héllo 🚀 日本語\n", want: "héllo 🚀 日本語\n"},
		{name: "valid_utf8_with_csi_crlf", in: "\x1b[32mhéllo 🚀\x1b[0m\r\n", want: "héllo 🚀\n"},
		{name: "valid_utf8_inside_osc", in: "\x1b]0;日本語 🚀\x07ok", want: "ok"},
		{name: "invalid_utf8_plain", in: "\x80\xc2\xff", want: "\x80\xc2\xff"},
		{name: "invalid_utf8_with_csi_cr", in: "\x80\x1b[31m\xc2\r\xff\x1b[0m", want: "\x80\xc2\xff"},
		{name: "invalid_utf8_inside_osc_bel", in: "\x1b]\x80\xc2\xff\x07tail", want: "tail"},
		{name: "invalid_utf8_inside_osc_st", in: "\x1b]\x80\xc2\xff\x1b\\tail", want: "tail"},
		{name: "invalid_utf8_after_esc", in: "\x1b\x80\x1b\xc2\x1b\xff", want: "\x1b\x80\x1b\xc2\x1b\xff"},
		{name: "cr_before_esc", in: "a\rb\x1b[31mc\x1b[0md", want: "abcd"},
		{name: "esc_before_cr", in: "\x1b[31ma\x1b[0mb\rc", want: "abc"},
		{name: "unmatched_esc_with_cr_before", in: "a\rb\x1b!c", want: "ab\x1b!c"},
		{name: "unmatched_esc_with_cr_after", in: "a\x1b!b\rc", want: "a\x1b!bc"},
		{name: "entire_input_stripped", in: "\x1b[31m\r\x1b]x\x07\x1bM", want: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ref := refTerminalEscapes.ReplaceAllString(tc.in, "")
			if ref != tc.want {
				t.Fatalf("test table mismatch against regex for %q: ref=%q want=%q", tc.in, ref, tc.want)
			}
			got := cleanTerminal(tc.in)
			if got != tc.want {
				t.Fatalf("cleanTerminal(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestCleanTerminalNoAllocFastPaths(t *testing.T) {
	noAllocInputs := []string{
		"",
		"plain ASCII terminal output\nsecond line\n",
		"héllo 🚀 日本語\n",
		"unmatched\x1b!escape",
		"incomplete\x1b[123",
		"trailing\x1b",
	}

	for _, in := range noAllocInputs {
		got := cleanTerminal(in)
		if got != in {
			t.Fatalf("cleanTerminal(%q) = %q, want identity", in, got)
		}
		if len(in) > 0 && unsafe.StringData(got) != unsafe.StringData(in) {
			t.Fatalf("cleanTerminal(%q) did not return original string backing storage", in)
		}
		allocs := testing.AllocsPerRun(100, func() {
			if cleanTerminal(in) != in {
				t.Fatal("unexpected mismatch")
			}
		})
		if allocs != 0 {
			t.Fatalf("cleanTerminal(%q) allocated %.1f times, want 0", in, allocs)
		}
	}
}

func TestCleanTerminalAll256EscSecondBytes(t *testing.T) {
	for b := range 256 {
		ch := byte(b)
		inputs := []string{
			string([]byte{0x1b, ch}),
			string([]byte{'a', 0x1b, ch, 'z'}),
			string([]byte{'a', 0x1b, ch, '\r', 'z'}),
			string([]byte{'a', 0x1b, ch, 0x07, 'z'}),
			string([]byte{'a', 0x1b, ch, 0x1b, '\\', 'z'}),
		}
		for _, in := range inputs {
			want := refTerminalEscapes.ReplaceAllString(in, "")
			if got := cleanTerminal(in); got != want {
				t.Fatalf("byte 0x%02x input %q: got %q, want %q", b, in, got, want)
			}
		}
	}
}

func TestCleanTerminalCriticalAlphabetCombinations(t *testing.T) {
	buf2 := make([]byte, 2)
	for _, a := range criticalBytes {
		buf2[0] = a
		for _, b := range criticalBytes {
			buf2[1] = b
			in := string(buf2)
			want := refTerminalEscapes.ReplaceAllString(in, "")
			if got := cleanTerminal(in); got != want {
				t.Fatalf("2-byte %q: got %q, want %q", in, got, want)
			}
		}
	}

	buf3 := make([]byte, 3)
	buf4 := make([]byte, 4)
	buf4[0] = 0x1b
	for _, a := range criticalBytes {
		buf3[0] = a
		buf4[1] = a
		for _, b := range criticalBytes {
			buf3[1] = b
			buf4[2] = b
			for _, c := range criticalBytes {
				buf3[2] = c
				buf4[3] = c

				in3 := string(buf3)
				if got, want := cleanTerminal(in3), refTerminalEscapes.ReplaceAllString(in3, ""); got != want {
					t.Fatalf("3-byte %q: got %q, want %q", in3, got, want)
				}
				in4 := string(buf4)
				if got, want := cleanTerminal(in4), refTerminalEscapes.ReplaceAllString(in4, ""); got != want {
					t.Fatalf("esc+3-byte %q: got %q, want %q", in4, got, want)
				}
			}
		}
	}
}

func TestCleanTerminalRandomDifferential(t *testing.T) {
	const totalCases = 50_000
	rng := rand.New(rand.NewPCG(0x123456789abcdef0, 0xfedcba9876543210))

	fragments := []string{
		"hello", "world", "\n", "\r", "\r\n", "\x00", "\x07", "\x1b",
		"\x1b[", "\x1b[m", "\x1b[0m", "\x1b[1;31m", "\x1b[0? /@", "\x1b[123", "\x1b[ 0m", "\x1b[0\x7f",
		"\x1b]", "\x1b]\x07", "\x1b]0;title\x07", "\x1b]0;title\x1b\\", "\x1b]unterm", "\x1b]a\rb\x07",
		"\x1b@", "\x1bZ", "\x1b\\", "\x1b^", "\x1b_", "\x1b?", "\x1b`", "\x1b!",
		"é", "🚀", "日本語", "\x80", "\xc2", "\xff",
	}

	var buf []byte
	for i := range totalCases {
		buf = buf[:0]
		switch i % 10 {
		case 0, 1, 2, 3:
			// Critical byte alphabet strings.
			n := rng.IntN(48)
			for range n {
				buf = append(buf, criticalBytes[rng.IntN(len(criticalBytes))])
			}
		case 4, 5, 6:
			// Structured terminal escape + text + UTF-8 fragments.
			parts := rng.IntN(12)
			for range parts {
				buf = append(buf, fragments[rng.IntN(len(fragments))]...)
			}
		default:
			// Arbitrary bytes 0x00..0xff biased toward ESC/CR/BEL.
			n := rng.IntN(48)
			for range n {
				switch r := rng.IntN(16); r {
				case 0, 1:
					buf = append(buf, 0x1b)
				case 2:
					buf = append(buf, '\r')
				case 3:
					buf = append(buf, 0x07)
				default:
					buf = append(buf, byte(rng.IntN(256)))
				}
			}
		}

		in := string(buf)
		want := refTerminalEscapes.ReplaceAllString(in, "")
		if got := cleanTerminal(in); got != want {
			t.Fatalf("case %d input %q: got %q, want %q", i, in, got, want)
		}
	}
}
