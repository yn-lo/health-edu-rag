package tokenbudget

import "testing"

func TestInputLimit(t *testing.T) {
	for _, tc := range []struct {
		total, input, reserve any
		expected              int
	}{
		{131072., 130048., 32768., 98304}, {262144., 130048., 32768., 130048},
		{16384., 8192., 8192., 8192}, {nil, 8192., 4096., -1}, {"131072", 8192., 4096., -1},
		{8192., 8192., 4096., -1}, {131072., 262144., 8192., -1}, {131072., 8192., 0., -1},
		{131072., 8192.5, 32768., -1}, {131072., 8192., -1., -1},
	} {
		params := map[string]any{"context_window": tc.total, "input_token_limit": tc.input, "output_token_reserve": tc.reserve}
		got, err := InputLimit(params)
		if (tc.expected < 0) != (err != nil) || err == nil && got != tc.expected {
			t.Error(tc, got, err)
		}
	}
	for _, p := range []map[string]any{nil, {"max_tokens": 2000.}} {
		if got, err := InputLimit(p); got != 0 || err != nil {
			t.Fatal(p, got, err)
		}
	}
}
