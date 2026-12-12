package app

import "testing"

// Ids made of digits must survive --set: YAML would read 012345678901 as a
// float (AWS account ids can start with 0).
func TestParseSpecValueKeepsDigitIds(t *testing.T) {
	for _, s := range []string{"012345678901", "000123456789", "123456789012345678901"} {
		if got, ok := ParseSpecValue(s).(string); !ok || got != s {
			t.Errorf("ParseSpecValue(%q) = %#v, want the string", s, ParseSpecValue(s))
		}
	}
	if got, ok := ParseSpecValue("3600").(int); !ok || got != 3600 {
		t.Errorf("ParseSpecValue(3600) = %#v", ParseSpecValue("3600"))
	}
	if got, ok := ParseSpecValue("0").(int); !ok || got != 0 {
		t.Errorf("ParseSpecValue(0) = %#v", ParseSpecValue("0"))
	}
	if got, ok := ParseSpecValue("123456789012").(int); !ok || got != 123456789012 {
		t.Errorf("ParseSpecValue(123456789012) = %#v", ParseSpecValue("123456789012"))
	}
}

// Pin what ParseSpecValue does with other numeric-looking input.
func TestParseSpecValueTable(t *testing.T) {
	for in, want := range map[string]any{
		"0":                   0,
		"00":                  "00",
		"010":                 "010",
		"-012":                -10, // YAML octal
		"0x1F":                31,
		"1e5":                 float64(100000),
		"007.5":               7.5,
		"123456789012345678":  123456789012345678,    // 18 digits: int
		"1234567890123456789": "1234567890123456789", // 19 digits: string
		"  012345678901 ":     "012345678901",
	} {
		if got := ParseSpecValue(in); got != want {
			t.Errorf("ParseSpecValue(%q) = %#v (%T), want %#v", in, got, got, want)
		}
	}
}
