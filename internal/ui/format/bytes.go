package format

import "fmt"

// Bytes formats a byte count concisely (e.g., "512 B", "142 KB", "2.4 MB").
func Bytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}

	units := [...]string{"KB", "MB", "GB", "TB"}
	scale := int64(1024)
	unit := 0

	for unit < len(units)-1 && n >= scale*1024 {
		scale *= 1024
		unit++
	}

	value := float64(n) / float64(scale)
	if value >= 10 || n%scale == 0 {
		return fmt.Sprintf("%.0f %s", value, units[unit])
	}

	return fmt.Sprintf("%.1f %s", value, units[unit])
}
