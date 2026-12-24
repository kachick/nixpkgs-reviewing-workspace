package nixexpr

import "testing"

func TestQuoteString(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{input: "simple", want: `"simple"`},
		{input: `a"b\c`, want: `"a\"b\\c"`},
		{input: "line1\nline2\r\t", want: `"line1\nline2\r\t"`},
		{input: "${builtins.currentSystem}", want: `"\${builtins.currentSystem}"`},
		{input: "$HOME", want: `"$HOME"`},
	}

	for _, tt := range tests {
		got := QuoteString(tt.input)
		if got != tt.want {
			t.Errorf("QuoteString(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}
