package format

import "testing"

func TestBytes(t *testing.T) {
	tests := []struct {
		in   int64
		want string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{1024, "1 KB"},
		{1536, "1.5 KB"},
		{142 * 1024, "142 KB"},
		{2 * 1024 * 1024, "2 MB"},
		{2560 * 1024, "2.5 MB"},
		{1 << 30, "1 GB"},
		{3 << 29, "1.5 GB"},
		{1 << 40, "1 TB"},
		{5 << 39, "2.5 TB"},
		{25 << 39, "12 TB"},
		{1 << 50, "1024 TB"},
	}
	for _, tc := range tests {
		if got := Bytes(tc.in); got != tc.want {
			t.Errorf("Bytes(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
