package ui

import "testing"

func TestFirstScreenNumberExtractsCompositeQuoteText(t *testing.T) {
	if got := firstScreenNumber("138.81, 已收盘 -11.76 -7.81%"); got != "138.81" {
		t.Fatalf("firstScreenNumber = %q, want 138.81", got)
	}
	if got := firstScreenNumber("1,234.50 美元"); got != "1234.50" {
		t.Fatalf("firstScreenNumber with comma = %q, want 1234.50", got)
	}
}
