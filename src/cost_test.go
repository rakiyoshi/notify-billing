package main

import (
	"testing"
	"time"
)

func TestBillingPeriod(t *testing.T) {
	tests := []struct{ name, now, start, end string }{
		{"mid month", "2024-05-20", "2024-05-01", "2024-05-20"},
		{"second of month", "2024-05-02", "2024-05-01", "2024-05-02"},
		{"first of month", "2024-07-01", "2024-06-01", "2024-07-01"},
		{"first of March in a leap year", "2024-03-01", "2024-02-01", "2024-03-01"},
		{"first of January", "2024-01-01", "2023-12-01", "2024-01-01"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now, err := time.Parse(time.DateOnly, tt.now)
			if err != nil {
				t.Fatal(err)
			}
			start, end := billingPeriod(now.Add(9 * time.Hour))
			if got := start.Format(time.DateOnly); got != tt.start {
				t.Errorf("start = %s, want %s", got, tt.start)
			}
			if got := end.Format(time.DateOnly); got != tt.end {
				t.Errorf("end = %s, want %s", got, tt.end)
			}
		})
	}
}
