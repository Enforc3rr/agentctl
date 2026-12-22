package tui

import (
	"math"
	"strconv"
	"testing"
)

func lum(hex string) float64 {
	ch := func(s string) float64 {
		v, _ := strconv.ParseUint(s, 16, 8)
		c := float64(v) / 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(hex[1:3]) + 0.7152*ch(hex[3:5]) + 0.0722*ch(hex[5:7])
}

func ratio(a, b string) float64 {
	la, lb := lum(a), lum(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// Faint text carries column headers, placeholders and hints: it must stay
// readable on the canvas and on the keycap surface in both themes.
func TestFaintContrast(t *testing.T) {
	check := func(theme, fg, bg string, min float64) {
		if r := ratio(fg, bg); r < min {
			t.Errorf("%s: faint %s on %s is %.2f:1, want at least %.1f", theme, fg, bg, r, min)
		}
	}
	check("dark canvas", faint.Dark, canvas.Dark, 4.5)
	check("light canvas", faint.Light, canvas.Light, 4.5)
	check("dark surface", faint.Dark, surface.Dark, 4.0)
	check("light surface", faint.Light, surface.Light, 4.0)
	check("dark select", faint.Dark, selBg.Dark, 3.5)
	check("light select", faint.Light, selBg.Light, 3.5)
}
