package usage

import "testing"

func TestCostMicros(t *testing.T) {
	// 10k input, 4k output on Opus 5.5: 10000*4 + 4000*20 = 120000 micro-dollars ($0.12).
	if got := CostMicros("claude-opus-5-5", 10000, 0, 0, 4000, false); got != 120000 {
		t.Errorf("got %d", got)
	}
	if got := CostMicros("claude-opus-5-5", 10000, 0, 0, 4000, true); got != 60000 {
		t.Errorf("batch should halve: got %d", got)
	}
	// Cache: 2k written at $5, 6k read at $0.20.
	if got := CostMicros("claude-opus-5-5", 0, 2000, 6000, 0, false); got != 11200 {
		t.Errorf("cache: got %d", got)
	}
	if CostMicros("claude-haiku-5-5", 1000000, 0, 0, 0, false) != 100000 {
		t.Error("haiku input should be $0.10 per million")
	}
	if CostMicros("some-future-model", 1000, 0, 0, 0, false) != CostMicros("claude-opus-5-5", 1000, 0, 0, 0, false) {
		t.Error("unknown models should be priced like the default")
	}
}
