package main

import (
	"testing"
)

func TestFormatAmount(t *testing.T) {
	for amount, want := range map[float64]string{
		0: "0.0", 12: "12.0", 100: "100.0", 12.3: "12.3", 12.345678: "12.35", 0.004: "0.0", -1.5: "-1.5", 2.675: "2.67",
	} {
		if got := formatAmount(amount); got != want {
			t.Errorf("formatAmount(%v) = %s, want %s", amount, got, want)
		}
	}
}
