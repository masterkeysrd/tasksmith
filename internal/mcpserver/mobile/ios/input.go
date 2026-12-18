package ios

import (
	"encoding/binary"
	"math"
	"strings"
)

func ratio(point, extent float64) float64 {
	if extent <= 0 {
		return 0
	}

	return min(1, max(0, point/extent))
}

func touchMessage(dst, src []byte, x, y float64, timestamp uint64) {
	le := binary.LittleEndian
	le.PutUint32(dst[0x18:], 0x90)
	dst[0x1c] = 2
	le.PutUint32(dst[0x20:], 0x0b)
	le.PutUint64(dst[0x24:], timestamp)
	copy(dst[0x30:0xa0], src[0x30:0xa0])
	le.PutUint64(dst[0x3c:], math.Float64bits(x))
	le.PutUint64(dst[0x44:], math.Float64bits(y))
	copy(dst[0xb0:0x140], dst[0x20:0xb0])
	le.PutUint32(dst[0xc0:], 1)
	le.PutUint32(dst[0xc4:], 2)
}

func asciiKey(r rune) (uint32, bool) {
	const lower = "abcdefghijklmnopqrstuvwxyz1234567890\n\x00\x00\t -=[]\\\x00;'`,./"
	const upper = "ABCDEFGHIJKLMNOPQRSTUVWXYZ!@#$%^&*()\x00\x00\x00\x00\x00_+{}|\x00:\"~<>?"

	if r == 0 {
		return 0, false
	}

	if i := strings.IndexRune(lower, r); i >= 0 {
		return uint32(i + 4), false
	}

	if i := strings.IndexRune(upper, r); i >= 0 {
		return uint32(i + 4), true
	}

	return 0, false
}
