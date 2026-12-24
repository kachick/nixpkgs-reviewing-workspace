package shellwords

import (
	"errors"
	"slices"
	"testing"
)

func TestSplit(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    []string
		wantErr error
	}{
		{
			name:  "empty string",
			input: "",
			want:  nil,
		},
		{
			name:  "whitespace only",
			input: "   \t\n  ",
			want:  nil,
		},
		{
			name:  "simple flags",
			input: "-p foo -p bar",
			want:  []string{"-p", "foo", "-p", "bar"},
		},
		{
			name:  "single quoted regex",
			input: "--package-regex '^crystal_.*'",
			want:  []string{"--package-regex", "^crystal_.*"},
		},
		{
			name:  "double quoted with escapes",
			input: `--package-regex "foo\"bar\\baz\$qux"`,
			want:  []string{"--package-regex", `foo"bar\baz$qux`},
		},
		{
			name:  "double quoted keeps unknown backslash",
			input: `"a\db"`,
			want:  []string{`a\db`},
		},
		{
			name:  "unquoted backslash escape",
			input: `foo\ bar baz`,
			want:  []string{"foo bar", "baz"},
		},
		{
			name:  "adjacent quoted and unquoted segments",
			input: `--flag='a b'"c d"`,
			want:  []string{"--flag=a bc d"},
		},
		{
			name:  "empty quoted token preserved",
			input: `"" ''`,
			want:  []string{"", ""},
		},
		{
			name:  "line continuation",
			input: "foo\\\nbar",
			want:  []string{"foobar"},
		},
		{
			name:    "unmatched single quote",
			input:   "--package-regex '^foo",
			wantErr: ErrUnmatchedSingleQuote,
		},
		{
			name:    "unmatched double quote",
			input:   `--package-regex "^foo`,
			wantErr: ErrUnmatchedDoubleQuote,
		},
		{
			name:    "trailing backslash",
			input:   `--package-regex \`,
			wantErr: ErrTrailingBackslash,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Split(tt.input)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("Split(%q) error = %v, want %v", tt.input, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Split(%q) unexpected error: %v", tt.input, err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("Split(%q) = %#v, want %#v", tt.input, got, tt.want)
			}
		})
	}
}
