package model

import "testing"

func TestValidNameRejectsDoubleDash(t *testing.T) {
	if err := ValidName("a--b"); err == nil {
		t.Fatal("a--b accepted")
	}
	if err := ValidName("a-b"); err != nil {
		t.Fatal(err)
	}
}
