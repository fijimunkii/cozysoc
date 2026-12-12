package domain

import (
	"strings"
	"testing"
)

func TestValidIDMatchesPattern(t *testing.T) {
	cases := []string{
		"", "a", "z", "A", "0", "-", "a0", "a.b_c:d-e", "aB", "a b", "a\n", "\na",
		"é", "aé", "a\x00", "a/", "a+", "device.dw.0dc17ffc976d97123721c88d97276603",
		"a" + strings.Repeat("b", 127), "a" + strings.Repeat("b", 128), strings.Repeat("a", 129),
		"a" + strings.Repeat("é", 63), "aK", "K",
	}
	for c := 0; c < 256; c++ {
		cases = append(cases, string(rune(c)), "a"+string(rune(c)), "a"+string([]byte{byte(c)}), string([]byte{byte(c)}))
	}
	for _, value := range cases {
		if got, want := validID(value), idPattern.MatchString(value); got != want {
			t.Errorf("validID(%q) = %v, pattern = %v", value, got, want)
		}
	}
}

func FuzzValidIDMatchesPattern(f *testing.F) {
	f.Add("a.b_c:d-e")
	f.Add("aB")
	f.Fuzz(func(t *testing.T, value string) {
		if got, want := validID(value), idPattern.MatchString(value); got != want {
			t.Fatalf("validID(%q) = %v, pattern = %v", value, got, want)
		}
	})
}
