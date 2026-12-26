package usage

import "testing"

func TestCostMicros(t *testing.T) {
	// 10k input, 4k output on V4 Pro: 10000*1.32 + 4000*3.96 = 29040 micro-dollars.
	if got := CostMicros("deepseek-v4-pro", 10000, 0, 4000); got != 29040 {
		t.Errorf("got %d", got)
	}
	// Cache hits: 100k at $0.044.
	if got := CostMicros("deepseek-v4-pro", 0, 100000, 0); got != 4400 {
		t.Errorf("cache: got %d", got)
	}
	if CostMicros("deepseek-flash", 1000000, 0, 0) != 300000 {
		t.Error("flash input should be $0.30 per million")
	}
	if CostMicros("some-future-model", 1000, 0, 0) != CostMicros("deepseek-v4-pro", 1000, 0, 0) {
		t.Error("unknown models should be priced like V4 Pro")
	}
}
